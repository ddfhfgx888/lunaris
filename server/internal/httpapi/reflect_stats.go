package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"
)

// 回顾统计：纯规则计算，不调用模型。GET /me/reflect/stats?range=7d|30d|90d|all&tz=Asia/Shanghai

const (
	statGapMinutes = 10   // 相邻消息间隔小于该值才计入使用时长
	statAllMaxDays = 1825 // range=all 最多回溯 5 年
	quietWindow    = 6    // 安静时段长度（小时）
)

type statMsg struct {
	ChatID   string
	At       time.Time
	Role     string // user | assistant
	Text     string // 只需要开头一小段
	Practice bool   // 含代码块或工具调用
}

type statTopic struct {
	Label string  `json:"label"`
	Share float64 `json:"share"`
	Count int     `json:"count"`
}

type statProfile struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Score int    `json:"score"`
	Hint  string `json:"hint"`
}

var statRanges = map[string]int{"7d": 7, "30d": 30, "90d": 90}

func startOfDay(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// statWindow 返回范围起点（用于查询）与天数。all 的起点在查询后按最早一条消息确定，这里先给出上限。
func statWindow(key string, now time.Time, loc *time.Location) (start time.Time, days int) {
	today := startOfDay(now.In(loc))
	n, ok := statRanges[key]
	if !ok {
		n = statAllMaxDays
	}
	return today.AddDate(0, 0, -(n - 1)), n
}

var weekdayZh = []string{"日", "一", "二", "三", "四", "五", "六"}

func dayPeriod(h int) string {
	switch {
	case h < 6:
		return "凌晨"
	case h < 12:
		return "上午"
	case h < 18:
		return "下午"
	}
	return "晚上"
}

// computeStats 由已排序（按 ChatID、时间）的消息与对话标题算出全部统计。
func computeStats(key string, msgs []statMsg, titles map[string]string, loc *time.Location, now time.Time) map[string]any {
	start, days := statWindow(key, now, loc)
	today := startOfDay(now.In(loc))
	var in []statMsg
	for _, m := range msgs {
		if !m.At.Before(start) && !m.At.After(now.Add(time.Minute)) {
			in = append(in, m)
		}
	}
	if key == "all" {
		first := today
		for _, m := range in {
			if d := startOfDay(m.At.In(loc)); d.Before(first) {
				first = d
			}
		}
		days = int(math.Round(today.Sub(first).Hours()/24)) + 1
		start = today.AddDate(0, 0, -(days - 1))
	}
	dateOf := func(t time.Time) string { return t.In(loc).Format("2006-01-02") }

	type dayAgg struct {
		chats map[string]bool
		secs  float64
	}
	perDay := map[string]*dayAgg{}
	get := func(d string) *dayAgg {
		a := perDay[d]
		if a == nil {
			a = &dayAgg{chats: map[string]bool{}}
			perDay[d] = a
		}
		return a
	}
	var hours [24]int
	var weekdays [7]int
	var periods = map[string]int{}
	chatSet := map[string]bool{}
	practice := map[string]bool{}
	firstUser := map[string]string{}
	userMsgs, uniq := 0, map[string]bool{}
	totalSecs := 0.0
	for i, m := range in {
		lt := m.At.In(loc)
		chatSet[m.ChatID] = true
		get(dateOf(m.At)).chats[m.ChatID] = true
		if m.Practice {
			practice[m.ChatID] = true
		}
		if m.Role == "user" {
			hours[lt.Hour()]++
			weekdays[lt.Weekday()]++
			periods[dayPeriod(lt.Hour())]++
			userMsgs++
			t := strings.ToLower(strings.TrimSpace(m.Text))
			uniq[truncRunes(t, 20)] = true
			if _, ok := firstUser[m.ChatID]; !ok {
				firstUser[m.ChatID] = m.Text
			}
		}
		if i > 0 && in[i-1].ChatID == m.ChatID {
			if gap := m.At.Sub(in[i-1].At); gap > 0 && gap < statGapMinutes*time.Minute {
				totalSecs += gap.Seconds()
				get(dateOf(m.At)).secs += gap.Seconds()
			}
		}
	}

	daily := make([]map[string]any, 0, days)
	activeDays, busiest, busiestN := 0, "", 0
	for i := 0; i < days; i++ {
		d := start.AddDate(0, 0, i).Format("2006-01-02")
		n, mins := 0, 0
		if a := perDay[d]; a != nil {
			n, mins = len(a.chats), int(math.Round(a.secs/60))
			if n > 0 {
				activeDays++
			}
		}
		if n > busiestN {
			busiest, busiestN = d, n
		}
		daily = append(daily, map[string]any{"date": d, "chats": n, "minutes": mins})
	}
	peak := make([]map[string]int, 24)
	for h := range peak {
		peak[h] = map[string]int{"hour": h, "count": hours[h]}
	}

	// 最安静的连续 quietWindow 小时（环绕午夜）
	qStart, qMin := 0, math.MaxInt
	for s := 0; s < 24; s++ {
		sum := 0
		for k := 0; k < quietWindow; k++ {
			sum += hours[(s+k)%24]
		}
		if sum < qMin {
			qStart, qMin = s, sum
		}
	}
	quiet := map[string]any{"start": qStart, "end": (qStart + quietWindow) % 24, "suggestion": ""}
	if userMsgs > 0 {
		quiet["suggestion"] = fmt.Sprintf("每天 %02d:00 到 %02d:00 你几乎不使用，适合留给休息或不被打扰的时间。", qStart, (qStart+quietWindow)%24)
	}

	// 话题
	counts := map[string]int{}
	for id := range chatSet {
		t := titles[id]
		if strings.TrimSpace(t) == "" {
			t = firstUser[id]
		}
		counts[classifyTopic(t)]++
	}
	topics := []statTopic{}
	for _, l := range topicOrder {
		if c := counts[l]; c > 0 {
			topics = append(topics, statTopic{l, math.Round(float64(c)/float64(len(chatSet))*10000) / 10000, c})
		}
	}
	sort.SliceStable(topics, func(i, j int) bool { return topics[i].Count > topics[j].Count })

	// 能力画像
	nChats := len(chatSet)
	uniqRatio := 0.0
	if userMsgs > 0 {
		uniqRatio = float64(len(uniq)) / float64(userMsgs)
	}
	spread := math.Min(1, float64(len(counts))/4)
	curiosity, depth, persist, prac := 0, 0, 0, 0
	if nChats > 0 {
		curiosity = clamp100(100 * (0.5*uniqRatio + 0.5*spread))
		depth = clamp100(float64(len(in)) / float64(nChats) / 20 * 100)
		prac = clamp100(float64(len(practice)) / float64(nChats) * 100)
	}
	persist = clamp100(float64(activeDays) / float64(days) * 100)
	profile := []statProfile{
		{"curiosity", "好奇心", curiosity, profileHint("curiosity", curiosity)},
		{"depth", "深度", depth, profileHint("depth", depth)},
		{"persistence", "坚持", persist, profileHint("persistence", persist)},
		{"practice", "实践", prac, profileHint("practice", prac)},
	}

	// 一句话总结
	label := map[string]string{"7d": "在近 7 天里", "30d": "在近 30 天里", "90d": "在近 90 天里", "all": "至今"}[key]
	summary := fmt.Sprintf("你%s还没有对话", label)
	if nChats > 0 {
		wd, wdN := 0, -1
		for i, n := range weekdays {
			if n > wdN {
				wd, wdN = i, n
			}
		}
		pd, pdN := "", -1
		for _, p := range []string{"凌晨", "上午", "下午", "晚上"} {
			if periods[p] > pdN {
				pd, pdN = p, periods[p]
			}
		}
		summary = fmt.Sprintf("你%s进行了 %d 次对话，最常在周%s的%s使用", label, nChats, weekdayZh[wd], pd)
	}

	return map[string]any{
		"range": key, "summary": summary,
		"totals":     map[string]any{"chats": nChats, "messages": len(in), "activeDays": activeDays, "minutes": int(math.Round(totalSecs / 60))},
		"busiestDay": map[string]any{"date": busiest, "chats": busiestN},
		"peakHours":  peak, "daily": daily, "quietHours": quiet, "topics": topics, "profile": profile,
	}
}

func clamp100(v float64) int {
	return int(math.Max(0, math.Min(100, math.Round(v))))
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

func profileHint(key string, score int) string {
	level := 0
	if score >= 70 {
		level = 2
	} else if score >= 40 {
		level = 1
	}
	hints := map[string][3]string{
		"curiosity":   {"提问比较集中，可以试试聊聊新的领域", "话题有一定广度", "你的问题多样，涉猎很广"},
		"depth":       {"多是简短问答，可以试着追问几轮", "对话有来有回", "常常把一个问题聊得很深入"},
		"persistence": {"使用比较零散，固定一个时间会更容易坚持", "保持着不错的使用节奏", "几乎每天都在使用，很有毅力"},
		"practice":    {"多以讨论为主，可以试试让它写代码或动手做点什么", "有一部分对话落到了实际操作", "经常把想法变成代码和成果"},
	}
	return hints[key][level]
}

// ---------- 话题规则 ----------

var topicOrder = []string{"编程", "写作", "学习", "分析", "日常", "其他"}

var topicRules = []struct {
	label string
	re    *regexp.Regexp
}{
	{"编程", regexp.MustCompile(`(?i)代码|编程|程序|报错|函数|接口|算法|前端|后端|部署|数据库|脚本|调试|重构|开发|编译|\b(bug|debug|api|sql|git|docker|python|golang|java|javascript|typescript|css|html|rust|linux|npm|kotlin|react|vue)\b`)},
	{"写作", regexp.MustCompile(`(?i)写|文章|文案|润色|翻译|邮件|作文|小说|稿|大纲|总结|摘要|诗|演讲|简历|\b(essay|blog|email|translate)\b`)},
	{"学习", regexp.MustCompile(`(?i)学习|复习|考试|解释|理解|什么是|原理|课程|知识|练习|单词|英语|语法|教程|入门|概念|\b(learn|study|exam)\b`)},
	{"分析", regexp.MustCompile(`(?i)分析|对比|比较|数据|报告|调研|研究|评估|趋势|方案|策略|预测|统计|市场|\b(analy[sz]e|compare|report)\b`)},
	{"日常", regexp.MustCompile(`(?i)天气|美食|食谱|做菜|旅行|旅游|推荐|电影|健身|生活|购物|周末|聊天|计划|音乐|游戏|宠物|礼物|穿搭|旅`)},
}

// classifyTopic 按固定顺序匹配关键词规则，都不命中则归为“其他”。
func classifyTopic(text string) string {
	for _, r := range topicRules {
		if r.re.MatchString(text) {
			return r.label
		}
	}
	return "其他"
}

// ---------- 处理器 ----------

func (s *Server) reflectStats(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("range")
	if key == "" {
		key = "30d"
	}
	if _, ok := statRanges[key]; !ok && key != "all" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "range 只能是 7d、30d、90d 或 all")
		return
	}
	loc := time.UTC
	if tz := r.URL.Query().Get("tz"); tz != "" {
		l, err := time.LoadLocation(tz)
		if err != nil || len(tz) > 64 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "tz 不是有效的时区名，如 Asia/Shanghai")
			return
		}
		loc = l
	}
	c := claimsOf(r)
	now := time.Now()
	start, _ := statWindow(key, now, loc)
	msgs, titles, err := s.loadStatMsgs(r.Context(), c.UserID, c.OrgID, start)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, computeStats(key, msgs, titles, loc, now))
}

func (s *Server) loadStatMsgs(ctx context.Context, uid, orgID string, since time.Time) ([]statMsg, map[string]string, error) {
	rows, err := s.DB.Query(ctx,
		`SELECT m.chat_id::text, c.title, m.created_at, m.role, left(COALESCE(m.content->>'text',''), 80),
		        COALESCE(position('`+"```"+`' in COALESCE(m.content->>'text','')) > 0
		         OR (jsonb_typeof(m.content->'steps')='array' AND jsonb_array_length(m.content->'steps') > 0), false)
		 FROM messages m JOIN chats c ON c.id=m.chat_id
		 WHERE c.user_id=$1 AND c.org_id=$2 AND c.mode='chat' AND NOT c.is_temporary
		   AND m.role IN ('user','assistant') AND m.status IN ('done','stopped') AND m.created_at>=$3
		 ORDER BY m.chat_id, m.created_at LIMIT 200000`, uid, orgID, since)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []statMsg
	titles := map[string]string{}
	for rows.Next() {
		var m statMsg
		var title string
		if err := rows.Scan(&m.ChatID, &title, &m.At, &m.Role, &m.Text, &m.Practice); err != nil {
			return nil, nil, err
		}
		titles[m.ChatID] = title
		out = append(out, m)
	}
	return out, titles, rows.Err()
}
