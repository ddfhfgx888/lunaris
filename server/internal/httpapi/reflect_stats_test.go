package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"strings"
	"testing"
	"time"
)

func TestClassifyTopic(t *testing.T) {
	cases := map[string]string{
		"帮我写一段 Python 代码": "编程", "修复这个 bug": "编程", "docker 部署报错": "编程",
		"润色这封邮件": "写作", "翻译成英文": "写作",
		"什么是量子纠缠": "学习", "复习英语单词": "学习",
		"分析一下销售数据": "分析", "对比两个方案": "分析",
		"周末去哪里旅行": "日常", "推荐一部电影": "日常",
		"hello": "其他", "": "其他",
	}
	for in, want := range cases {
		if got := classifyTopic(in); got != want {
			t.Errorf("classifyTopic(%q)=%s，期望 %s", in, got, want)
		}
	}
}

func TestComputeStatsPure(t *testing.T) {
	loc := time.UTC
	now := time.Date(2026, 10, 25, 12, 0, 0, 0, loc)
	at := func(dayOffset, h, m int) time.Time { return time.Date(2026, 10, 25+dayOffset, h, m, 0, 0, loc) }
	msgs := []statMsg{
		{"a", at(-2, 23, 0), "user", "写代码", false},
		{"a", at(-2, 23, 4), "assistant", "好", true},
		{"a", at(-2, 23, 40), "user", "再来", false},
		{"b", at(0, 8, 0), "user", "旅行", false},
		{"c", at(-40, 8, 0), "user", "太久以前", false}, // 超出 7d
	}
	st := computeStats("7d", msgs, map[string]string{"a": "写代码", "b": "旅行"}, loc, now)
	tot := st["totals"].(map[string]any)
	if tot["chats"] != 2 || tot["messages"] != 4 || tot["activeDays"] != 2 || tot["minutes"] != 4 {
		t.Fatalf("totals: %+v", tot)
	}
	if d := st["daily"].([]map[string]any); len(d) != 7 || d[6]["date"] != "2026-10-25" || d[4]["minutes"] != 4 || d[5]["chats"] != 0 {
		t.Fatalf("daily: %+v", d)
	}
	q := st["quietHours"].(map[string]any)
	// 活跃小时 8 与 23：长 6 的窗口里最早无活动的是 0 到 6
	if q["start"] != 0 || q["end"] != 6 || q["suggestion"] == "" {
		t.Fatalf("quiet: %+v", q)
	}
	if all := computeStats("all", msgs, map[string]string{}, loc, now); len(all["daily"].([]map[string]any)) != 41 {
		t.Fatalf("all 应覆盖到最早一天: %d", len(all["daily"].([]map[string]any)))
	}
	empty := computeStats("30d", nil, nil, loc, now)
	if !strings.Contains(empty["summary"].(string), "还没有对话") || len(empty["daily"].([]map[string]any)) != 30 || empty["quietHours"].(map[string]any)["suggestion"] != "" {
		t.Fatalf("空数据: %+v", empty)
	}
}

func TestExtReflectStats(t *testing.T) {
	e, _, admin := m5Setup(t)
	other := extUser(t, e, admin, "b@x.com")
	ctx := context.Background()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Now().In(loc)
	// “今天”的排除项都放在 00:00：任何时刻运行都不在未来
	at := func(daysAgo, h, m int) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day()-daysAgo, h, m, 0, 0, loc)
	}
	me := func(tok string) (uid, org string) {
		v := jsonOf[struct{ ID, OrgID string }](mustBody(e.call("GET", api5+"/me", tok, nil)))
		return v.ID, v.OrgID
	}
	uid, org := me(admin)
	mkChat := func(uid, org, title, mode string, temp bool) string {
		var id string
		if err := e.s.DB.QueryRow(ctx, `INSERT INTO chats (org_id,user_id,title,mode,is_temporary) VALUES ($1,$2,$3,$4,$5) RETURNING id`, org, uid, title, mode, temp).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	mkMsg := func(chat, role, text string, when time.Time) {
		if _, err := e.s.DB.Exec(ctx, `INSERT INTO messages (chat_id, role, content, status, created_at) VALUES ($1,$2,jsonb_build_object('text',$3::text),'done',$4)`, chat, role, text, when); err != nil {
			t.Fatal(err)
		}
	}
	a := mkChat(uid, org, "帮我写一段 Python 代码", "chat", false)
	mkMsg(a, "user", "帮我写一段 Python 代码", at(3, 21, 0))
	mkMsg(a, "assistant", "好的", at(3, 21, 5))
	mkMsg(a, "user", "再加上注释", at(3, 21, 30))
	b := mkChat(uid, org, "周末去哪里旅行", "chat", false)
	mkMsg(b, "user", "周末去哪里旅行", at(1, 9, 0))
	mkMsg(b, "assistant", "```\n路线\n```", at(1, 9, 3))
	// 临时对话与 Code 会话、别人的对话都不计入
	tmp := mkChat(uid, org, "临时", "chat", true)
	mkMsg(tmp, "user", "临时的话", at(0, 0, 0))
	cd := mkChat(uid, org, "代码会话", "code", false)
	mkMsg(cd, "user", "code", at(0, 0, 0))
	ouid, oorg := me(other)
	oc := mkChat(ouid, oorg, "别人的", "chat", false)
	mkMsg(oc, "user", "别人的消息", at(0, 0, 0))

	get := func(tok, q string) (int, map[string]any, []byte) {
		c, body := e.call("GET", api5+"/me/reflect/stats"+q, tok, nil)
		var m map[string]any
		_ = json.Unmarshal(body, &m)
		return c, m, body
	}
	c, st, raw := get(admin, "?range=7d&tz=Asia/Shanghai")
	if c != 200 {
		t.Fatalf("stats: %d %s", c, raw)
	}
	type totals struct{ Chats, Messages, ActiveDays, Minutes int }
	st2 := jsonOf[struct {
		Range, Summary string
		Totals         totals
		BusiestDay     struct {
			Date  string
			Chats int
		}
		PeakHours []struct{ Hour, Count int }
		Daily     []struct {
			Date           string
			Chats, Minutes int
		}
		QuietHours struct {
			Start, End int
			Suggestion string
		}
		Topics []struct {
			Label string
			Share float64
			Count int
		}
		Profile []struct {
			Key, Label, Hint string
			Score            int
		}
	}](raw)
	if st2.Range != "7d" || st2.Totals != (totals{2, 5, 2, 8}) {
		t.Fatalf("totals: %s", raw)
	}
	day3 := at(3, 0, 0).Format("2006-01-02")
	if st2.BusiestDay.Date != day3 || st2.BusiestDay.Chats != 1 {
		t.Fatalf("busiest: %+v", st2.BusiestDay)
	}
	if len(st2.PeakHours) != 24 || st2.PeakHours[21].Count != 2 || st2.PeakHours[9].Count != 1 || st2.PeakHours[3].Count != 0 {
		t.Fatalf("peak: %+v", st2.PeakHours)
	}
	if len(st2.Daily) != 7 || st2.Daily[3].Date != day3 || st2.Daily[3].Chats != 1 || st2.Daily[3].Minutes != 5 || st2.Daily[5].Minutes != 3 || st2.Daily[0].Chats != 0 {
		t.Fatalf("daily: %+v", st2.Daily)
	}
	if st2.QuietHours.Start != 0 || st2.QuietHours.End != 6 || st2.QuietHours.Suggestion == "" {
		t.Fatalf("quiet: %+v", st2.QuietHours)
	}
	if len(st2.Topics) != 2 || st2.Topics[0].Count != 1 || st2.Topics[0].Share != 0.5 {
		t.Fatalf("topics: %+v", st2.Topics)
	}
	score := map[string]int{}
	for _, p := range st2.Profile {
		if p.Label == "" || p.Hint == "" {
			t.Fatalf("画像缺字段: %+v", p)
		}
		score[p.Key] = p.Score
	}
	if len(st2.Profile) != 4 || score["depth"] != 13 || score["persistence"] != 29 || score["practice"] != 50 || score["curiosity"] != 75 {
		t.Fatalf("profile: %+v", st2.Profile)
	}
	wd := "日一二三四五六"
	want := "你在近 7 天里进行了 2 次对话，最常在周" + string([]rune(wd)[at(3, 0, 0).Weekday()]) + "的晚上使用"
	if st2.Summary != want {
		t.Fatalf("summary: %q，期望 %q", st2.Summary, want)
	}
	_ = st

	// 别人只看到自己的；其他范围；非法参数
	if _, om, _ := get(other, "?range=all"); om["totals"].(map[string]any)["chats"] != float64(1) {
		t.Fatalf("别人的统计: %+v", om["totals"])
	}
	if c, m, _ := get(admin, ""); c != 200 || m["range"] != "30d" || len(m["daily"].([]any)) != 30 {
		t.Fatalf("默认 30d: %v", m["range"])
	}
	if c, m, _ := get(admin, "?range=all&tz=Asia/Shanghai"); c != 200 || len(m["daily"].([]any)) != 4 {
		t.Fatalf("all 应从最早一天起: %d", len(m["daily"].([]any)))
	}
	for _, q := range []string{"?range=1y", "?tz=Mars/Base"} {
		if c, _, b := get(admin, q); c != 400 {
			t.Fatalf("%s 应 400: %d %s", q, c, b)
		}
	}
	if c, _, _ := get("", ""); c != 401 {
		t.Fatalf("未登录: %d", c)
	}
}

func zipFiles(t *testing.T, b []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		data, _ := io.ReadAll(rc)
		rc.Close()
		out[f.Name] = string(data)
	}
	return out
}
