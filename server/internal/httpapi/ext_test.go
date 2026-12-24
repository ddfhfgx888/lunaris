package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// extUser 注册一个普通用户（在自己的个人空间里），返回其访问令牌。
func extUser(t *testing.T, e *env, adminTok, email string) string {
	t.Helper()
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password1"})
	if code != 201 {
		t.Fatalf("注册 %s: %d %s", email, code, b)
	}
	return jsonOf[tokenPair](b).AccessToken
}

// extMember 把管理员的空间当作团队，经邀请注册一位普通成员（令牌里的组织与管理员相同）。
func extMember(t *testing.T, e *env, adminTok, email string) string {
	t.Helper()
	org := jsonOf[struct{ OrgID string }](mustBody(e.call("GET", api5+"/me", adminTok, nil))).OrgID
	if e.num(t, `SELECT count(*) FROM organizations WHERE id=$1 AND type='team'`, org) == 0 {
		e.sql(t, `UPDATE organizations SET type='team' WHERE id=$1`, org)
		e.giveTeam(t, org, 50, 30)
	}
	inv := jsonOf[struct{ Token string }](mustBody(e.call("POST", api5+"/console/invitations", adminTok, map[string]any{})))
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": email, "password": "password1", "inviteToken": inv.Token})
	if code != 201 {
		t.Fatalf("注册 %s: %d %s", email, code, b)
	}
	return jsonOf[tokenPair](b).AccessToken
}

func extInsertAssistant(t *testing.T, e *env, chatID, text string) {
	t.Helper()
	if _, err := e.s.DB.Exec(context.Background(),
		`INSERT INTO messages (chat_id, role, content, status) VALUES ($1,'assistant',jsonb_build_object('text',$2::text),'done')`, chatID, text); err != nil {
		t.Fatal(err)
	}
}

var pngBytes = avatarTestPNG(40, 30, false)

// ---------- 账户资料 ----------

func TestExtProfile(t *testing.T) {
	e, _, tok := m5Setup(t)
	me := func(tk string) map[string]any {
		return jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", tk, nil)))
	}

	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{"displayName": ""}); c != 400 {
		t.Fatalf("空显示名应 400，得到 %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{"displayName": strings.Repeat("字", 41)}); c != 400 {
		t.Fatalf("超长显示名应 400，得到 %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{}); c != 400 {
		t.Fatalf("空请求应 400，得到 %d", c)
	}
	if c, b := e.call("PATCH", api5+"/me", tok, map[string]any{"displayName": "  小明 "}); c != 200 || !strings.Contains(string(b), `"displayName":"小明"`) {
		t.Fatalf("改名: %d %s", c, b)
	}
	if m := me(tok); m["displayName"] != "小明" || m["avatarUrl"] != nil {
		t.Fatalf("GET /me: %+v", m)
	}

	// 头像：自己上传的图片
	c, b := e.upload(api5+"/files", tok, "a.png", "image/png", pngBytes)
	if c != 201 {
		t.Fatalf("上传: %d %s", c, b)
	}
	fid := jsonOf[struct{ ID string }](b).ID
	// 第 75 节起：avatarFileId 设置后服务端转换成重编码头像，地址为公开的 /api/v1/avatars/{随机ID}
	c, b = e.call("PATCH", api5+"/me", tok, map[string]any{"avatarFileId": fid})
	if c != 200 || !strings.Contains(string(b), "/api/v1/avatars/") {
		t.Fatalf("设头像: %d %s", c, b)
	}
	avURL := jsonOf[struct{ AvatarURL string }](b).AvatarURL
	if m := me(tok); m["avatarUrl"] != avURL || m["displayName"] != "小明" {
		t.Fatalf("GET /me 应带头像: %+v", m)
	}
	// 别人的文件、非图片、SVG、不存在的文件都不行
	other := extUser(t, e, tok, "b@x.com")
	if c, _ := e.call("PATCH", api5+"/me", other, map[string]any{"avatarFileId": fid}); c != 400 {
		t.Fatalf("别人的文件不能当头像，得到 %d", c)
	}
	_, b = e.upload(api5+"/files", tok, "a.txt", "text/plain", []byte("hi"))
	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{"avatarFileId": jsonOf[struct{ ID string }](b).ID}); c != 400 {
		t.Fatalf("非图片应 400，得到 %d", c)
	}
	_, b = e.upload(api5+"/files", tok, "a.svg", "image/svg+xml", []byte("<svg/>"))
	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{"avatarFileId": jsonOf[struct{ ID string }](b).ID}); c != 400 {
		t.Fatalf("SVG 应 400，得到 %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{"avatarFileId": "not-a-uuid"}); c != 400 {
		t.Fatalf("无效 ID 应 400，得到 %d", c)
	}
	// 只改显示名不影响头像；null 清除头像
	e.call("PATCH", api5+"/me", tok, map[string]any{"displayName": "小红"})
	if m := me(tok); m["avatarUrl"] != avURL {
		t.Fatalf("改名不应清掉头像: %+v", m)
	}
	if c, _ := e.call("PATCH", api5+"/me", tok, map[string]any{"avatarFileId": nil}); c != 200 {
		t.Fatalf("清除头像: %d", c)
	}
	if m := me(tok); m["avatarUrl"] != nil {
		t.Fatalf("头像应已清除: %+v", m)
	}
}

// orphans 统计所有以该用户 / 该组织为外键的数据行（除审计日志的 org_id 外）。
func orphans(t *testing.T, e *env, uid, orgID string) map[string]int {
	t.Helper()
	ctx := context.Background()
	rows, err := e.s.DB.Query(ctx,
		`SELECT table_name, column_name FROM information_schema.columns WHERE table_schema='public'
		 AND column_name IN ('user_id','owner_id','from_user_id','to_user_id','actor_id','created_by','avatar_file_id','org_id')
		 AND table_name NOT IN ('goose_db_version') AND table_name <> 'audit_logs'`)
	if err != nil {
		t.Fatal(err)
	}
	type tc struct{ tbl, col string }
	var cols []tc
	for rows.Next() {
		var x tc
		_ = rows.Scan(&x.tbl, &x.col)
		cols = append(cols, x)
	}
	rows.Close()
	out := map[string]int{}
	for _, x := range cols {
		val := uid
		if x.col == "org_id" {
			val = orgID
		}
		var n int
		if err := e.s.DB.QueryRow(ctx, `SELECT count(*) FROM `+x.tbl+` WHERE `+x.col+`::text=$1`, val).Scan(&n); err != nil {
			t.Fatalf("%s.%s: %v", x.tbl, x.col, err)
		}
		if n > 0 {
			out[x.tbl+"."+x.col] = n
		}
	}
	var n int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE actor_id::text=$1`, uid).Scan(&n)
	if n > 0 {
		out["audit_logs.actor_id"] = n
	}
	return out
}

func TestExtDeleteAccount(t *testing.T) {
	e, _, admin := m5Setup(t)
	e.call("PUT", api5+"/platform/settings/registration", admin, "open")

	// 唯一的管理员不能删
	if c, b := e.call("DELETE", api5+"/me", admin, map[string]string{"password": "password1"}); c != 409 || jsonOf[apiError](b).Code != "account.last_admin" {
		t.Fatalf("唯一管理员应 409 account.last_admin: %d %s", c, b)
	}
	// 普通用户（自己注册，独立的个人组织）带上各种数据
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register %d %s", code, b)
	}
	tok := jsonOf[tokenPair](b).AccessToken
	bystander := jsonOf[tokenPair](mustBody(e.call("POST", api5+"/auth/register", "", map[string]string{"email": "v@x.com", "password": "password1"}))).AccessToken
	bchat := newChat5(e, bystander)
	e.call("POST", api5+"/memories", bystander, map[string]string{"content": "别人的记忆"})

	m := jsonOf[struct{ ID, OrgID string }](mustBody(e.call("GET", api5+"/me", tok, nil)))
	chat := newChat5(e, tok)
	if c, b := e.call("POST", api5+"/chats/"+chat+"/messages", tok, map[string]any{"text": "hi", "model": "demo"}); c != 200 {
		t.Fatalf("send %d %s", c, b)
	}
	e.call("POST", api5+"/memories", tok, map[string]string{"content": "喜欢茶"})
	pid := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/projects", tok, map[string]any{"name": "p"}))).ID
	e.upload(api5+"/projects/"+pid+"/files", tok, "n.txt", "text/plain", []byte("hello"))
	e.call("POST", api5+"/assistants", tok, map[string]any{"name": "助手"})
	e.call("POST", api5+"/api-keys", tok, map[string]any{"name": "k"})
	e.call("POST", api5+"/mcp", tok, map[string]any{"name": "m1", "url": "http://127.0.0.1:1/mcp"})
	e.call("POST", api5+"/tasks", tok, map[string]any{"name": "t", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "08:00", "tz": "UTC"}})
	e.call("POST", api5+"/design-systems", tok, map[string]any{"name": "d"})
	_, fb := e.upload(api5+"/files", tok, "a.png", "image/png", pngBytes)
	e.call("PATCH", api5+"/me", tok, map[string]any{"avatarFileId": jsonOf[struct{ ID string }](fb).ID})
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"locale": "zh-CN"})
	code, b = e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "t", "type": "credits", "credits": 10, "count": 1, "prefix": "DEL"})
	e.call("POST", api5+"/redeem", tok, map[string]string{"code": jsonOf[struct{ Codes []string }](b).Codes[0]})
	// 他还是管理员团队里的成员：删除后要一并清掉
	team := jsonOf[idOnly](mustBody(e.call("POST", api5+"/orgs", admin, map[string]string{"name": "T"}))).ID
	e.sql(t, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, team, m.ID, roleMember)
	if before := orphans(t, e, m.ID, m.OrgID); len(before) < 8 {
		t.Fatalf("准备的数据太少，测试没有意义: %v", before)
	}

	if c, b := e.call("DELETE", api5+"/me", tok, map[string]string{"password": "wrong-password"}); c != 403 || jsonOf[apiError](b).Code != "account.wrong_password" {
		t.Fatalf("密码错误应 403: %d %s", c, b)
	}
	if c, _ := e.call("DELETE", api5+"/me", "", map[string]string{"password": "password1"}); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}
	if c, b := e.call("DELETE", api5+"/me", tok, map[string]string{"password": "password1"}); c != 204 {
		t.Fatalf("删除账号: %d %s", c, b)
	}
	if left := orphans(t, e, m.ID, m.OrgID); len(left) != 0 {
		t.Fatalf("删除后不应残留数据: %v", left)
	}
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM organizations WHERE id::text=$1`, m.OrgID).Scan(&n)
	if n != 0 {
		t.Fatal("个人组织应一并删除")
	}
	if c, _ := e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1"}); c != 401 {
		t.Fatalf("删除后不能再登录，得到 %d", c)
	}
	// 其他用户的数据不受影响
	if c, _ := e.call("GET", api5+"/chats/"+bchat, bystander, nil); c != 200 {
		t.Fatalf("别人的对话应还在，得到 %d", c)
	}
	if l := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/memories", bystander, nil))); len(l.Data) != 1 {
		t.Fatalf("别人的记忆应还在: %+v", l)
	}
}

// ---------- 导出 / 清空 ----------

func TestExtExportAndClear(t *testing.T) {
	e, _, admin := m5Setup(t)
	other := extUser(t, e, admin, "b@x.com")
	mkChat := func(tk string, text string) string {
		id := newChat5(e, tk)
		if c, b := e.call("POST", api5+"/chats/"+id+"/messages", tk, map[string]any{"text": text, "model": "demo"}); c != 200 {
			t.Fatalf("send %d %s", c, b)
		}
		return id
	}
	c1, c2 := mkChat(admin, "第一个"), mkChat(admin, "第二个")
	oc := mkChat(other, "别人的秘密")
	e.call("POST", api5+"/memories", admin, map[string]string{"content": "我的记忆"})
	e.call("POST", api5+"/memories", other, map[string]string{"content": "别人的记忆"})
	e.call("POST", api5+"/projects", admin, map[string]any{"name": "我的项目"})
	e.call("POST", api5+"/assistants", admin, map[string]any{"name": "我的助手"})
	e.call("PUT", api5+"/me/preferences", admin, map[string]any{"locale": "en"})

	code, zb := e.call("GET", api5+"/me/export", admin, nil)
	if code != 200 {
		t.Fatalf("export %d", code)
	}
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		t.Fatalf("不是合法 zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		rc, _ := f.Open()
		b, _ := io.ReadAll(rc)
		rc.Close()
		files[f.Name] = string(b)
		if !json.Valid(b) {
			t.Fatalf("%s 不是合法 JSON", f.Name)
		}
	}
	for _, n := range []string{"profile.json", "memories.json", "projects.json", "assistants.json", "chats/" + c1 + ".json", "chats/" + c2 + ".json"} {
		if _, ok := files[n]; !ok {
			t.Fatalf("缺少 %s，已有 %v", n, keys(files))
		}
	}
	if _, ok := files["chats/"+oc+".json"]; ok {
		t.Fatal("不应包含别人的对话")
	}
	all := strings.Join(values(files), "\n")
	for _, bad := range []string{"别人的秘密", "别人的记忆", "password_hash", "$argon2", "b@x.com"} {
		if strings.Contains(all, bad) {
			t.Fatalf("导出里不应出现 %q", bad)
		}
	}
	if !strings.Contains(files["profile.json"], "a@x.com") || !strings.Contains(files["profile.json"], `"locale": "en"`) ||
		!strings.Contains(files["memories.json"], "我的记忆") || !strings.Contains(files["projects.json"], "我的项目") || !strings.Contains(files["assistants.json"], "我的助手") {
		t.Fatalf("内容不全: %v", files["profile.json"])
	}
	chat := jsonOf[struct {
		Messages []struct{ Role string }
	}](([]byte)(files["chats/"+c1+".json"]))
	if len(chat.Messages) != 2 || chat.Messages[0].Role != "user" {
		t.Fatalf("对话应含消息树: %s", files["chats/"+c1+".json"])
	}
	if c, _ := e.call("GET", api5+"/me/export", "", nil); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}

	// 一键清空对话，保留置顶
	e.call("PATCH", api5+"/chats/"+c1, admin, map[string]any{"pinned": true})
	if c, _ := e.call("DELETE", api5+"/chats?mode=bogus", admin, nil); c != 400 {
		t.Fatalf("非法 mode 应 400，得到 %d", c)
	}
	c, b := e.call("DELETE", api5+"/chats?keepPinned=true", admin, nil)
	if c != 200 || jsonOf[struct{ Deleted int }](b).Deleted != 1 {
		t.Fatalf("keepPinned: %d %s", c, b)
	}
	if c, _ := e.call("GET", api5+"/chats/"+c1, admin, nil); c != 200 {
		t.Fatal("置顶对话应保留")
	}
	if c, _ := e.call("GET", api5+"/chats/"+c2, admin, nil); c != 404 {
		t.Fatal("未置顶对话应被删除")
	}
	c, b = e.call("DELETE", api5+"/chats", admin, nil)
	if c != 200 || jsonOf[struct{ Deleted int }](b).Deleted != 1 {
		t.Fatalf("清空: %d %s", c, b)
	}
	if c, _ := e.call("GET", api5+"/chats/"+oc, other, nil); c != 200 {
		t.Fatal("别人的对话不应被删")
	}

	// 清空记忆
	if c, _ := e.call("DELETE", api5+"/memories", admin, nil); c != 204 {
		t.Fatalf("清空记忆: %d", c)
	}
	if l := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/memories", admin, nil))); len(l.Data) != 0 {
		t.Fatalf("记忆应为空: %+v", l)
	}
	if l := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/memories", other, nil))); len(l.Data) != 1 {
		t.Fatalf("别人的记忆应还在: %+v", l)
	}
}

func keys(m map[string]string) []string {
	var o []string
	for k := range m {
		o = append(o, k)
	}
	return o
}

func values(m map[string]string) []string {
	var o []string
	for _, v := range m {
		o = append(o, v)
	}
	return o
}

// ---------- 账单与用量 ----------

func TestExtBillingAndUsage(t *testing.T) {
	e, _, admin := m5Setup(t)
	other := extUser(t, e, admin, "b@x.com")

	// 给 demo 定价，兑换 100 积分，聊两次
	chs := jsonOf[struct {
		Data []struct{ Models []struct{ ID, Slug string } }
	}](mustBody(e.call("GET", api5+"/platform/channels", admin, nil)))
	for _, m := range chs.Data[0].Models {
		if m.Slug == "demo" {
			e.call("PATCH", api5+"/platform/models/"+m.ID, admin, map[string]any{"inputPrice": 200, "outputPrice": 200})
		}
	}
	b := mustBody(e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "春季", "type": "credits", "credits": 100, "count": 1, "prefix": "BH"}))
	code := jsonOf[struct{ Codes []string }](b).Codes[0]
	if c, b := e.call("POST", api5+"/redeem", admin, map[string]string{"code": code}); c != 200 {
		t.Fatalf("redeem %d %s", c, b)
	}
	for i := 0; i < 3; i++ {
		e.call("POST", api5+"/chats/"+newChat5(e, admin)+"/messages", admin, map[string]any{"text": "hi", "model": "demo"})
	}

	h := jsonOf[struct {
		Ledger []struct {
			ID           int64
			Delta        int64
			BalanceAfter int64
			Reason       string
		}
		Redemptions []struct {
			BatchName string
			Type      string
			Credits   int64
			Code      string `json:"codePrefix"`
		}
		NextCursor *string
		Balance    int64
	}](mustBody(e.call("GET", api5+"/billing/history", admin, nil)))
	if len(h.Ledger) != 4 || h.Ledger[0].Reason != "usage" || h.Ledger[3].Reason != "redeem" || h.Ledger[3].Delta != 100 || h.NextCursor != nil {
		t.Fatalf("流水不对: %+v", h)
	}
	if len(h.Redemptions) != 1 || h.Redemptions[0].BatchName != "春季" || h.Redemptions[0].Credits != 100 || h.Balance != h.Ledger[0].BalanceAfter {
		t.Fatalf("兑换记录不对: %+v", h)
	}
	// 分页
	p1 := jsonOf[struct {
		Ledger      []struct{ ID int64 }
		Redemptions []any
		NextCursor  *string
	}](mustBody(e.call("GET", api5+"/billing/history?limit=2", admin, nil)))
	if len(p1.Ledger) != 2 || p1.NextCursor == nil || len(p1.Redemptions) != 1 {
		t.Fatalf("第一页: %+v", p1)
	}
	p2 := jsonOf[struct {
		Ledger      []struct{ ID int64 }
		Redemptions []any
		NextCursor  *string
	}](mustBody(e.call("GET", api5+"/billing/history?limit=2&cursor="+*p1.NextCursor, admin, nil)))
	if len(p2.Ledger) != 2 || p2.NextCursor != nil || len(p2.Redemptions) != 0 || p2.Ledger[0].ID >= p1.Ledger[1].ID {
		t.Fatalf("第二页: %+v", p2)
	}
	if c, _ := e.call("GET", api5+"/billing/history?cursor=abc", admin, nil); c != 400 {
		t.Fatalf("坏 cursor 应 400，得到 %d", c)
	}
	if o := jsonOf[struct{ Ledger, Redemptions []any }](mustBody(e.call("GET", api5+"/billing/history", other, nil))); len(o.Ledger) != 0 || len(o.Redemptions) != 0 {
		t.Fatalf("别人看不到: %+v", o)
	}

	// 用量汇总
	u := jsonOf[struct {
		Days   int
		Totals struct{ Credits, Requests, InputTokens int64 }
		Daily  []struct {
			Date     string
			Credits  int64
			Requests int64
			Models   []struct {
				Model    string
				Credits  int64
				Requests int64
			}
		}
	}](mustBody(e.call("GET", api5+"/usage/summary?days=7", admin, nil)))
	if u.Days != 7 || len(u.Daily) != 7 || u.Totals.Requests != 3 || u.Totals.Credits != 3 || u.Totals.InputTokens != 9 {
		t.Fatalf("汇总不对: %+v", u)
	}
	last := u.Daily[6]
	if last.Requests != 3 || len(last.Models) != 1 || last.Models[0].Model != "demo" || last.Models[0].Requests != 3 || last.Models[0].Credits != 3 {
		t.Fatalf("今天的明细不对: %+v", last)
	}
	if def := jsonOf[struct{ Daily []any }](mustBody(e.call("GET", api5+"/usage/summary", admin, nil))); len(def.Daily) != 30 {
		t.Fatalf("默认 30 天: %d", len(def.Daily))
	}
	for _, bad := range []string{"days=0", "days=400", "days=x", "tz=Mars/Base"} {
		if c, _ := e.call("GET", api5+"/usage/summary?"+bad, admin, nil); c != 400 {
			t.Fatalf("%s 应 400，得到 %d", bad, c)
		}
	}
	if c, _ := e.call("GET", api5+"/usage/summary?tz=Asia/Shanghai", admin, nil); c != 200 {
		t.Fatalf("时区应可用，得到 %d", c)
	}
	if o := jsonOf[struct{ Totals struct{ Requests int64 } }](mustBody(e.call("GET", api5+"/usage/summary", other, nil))); o.Totals.Requests != 0 {
		t.Fatalf("别人的用量不应混入: %+v", o)
	}
}

// ---------- 语音朗读 ----------

func TestExtSpeech(t *testing.T) {
	e, _, admin := m5Setup(t)
	if bootstrapOf(e)["speechConfigured"] != false {
		t.Fatalf("未配置时 speechConfigured 应为 false: %v", bootstrapOf(e))
	}
	if c, b := e.call("POST", api5+"/speech", admin, map[string]string{"text": "你好"}); c != 503 || jsonOf[apiError](b).Code != "speech.not_configured" {
		t.Fatalf("未配置应 503: %d %s", c, b)
	}

	var mu sync.Mutex
	var got map[string]any
	var auth string
	mp3 := append([]byte{0xff, 0xfb, 0x90, 0x64}, make([]byte, 100)...)
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/audio/speech") {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		auth = r.Header.Get("Authorization")
		got = nil
		_ = json.NewDecoder(r.Body).Decode(&got)
		if got["input"] == "boom" {
			http.Error(w, "上游炸了", 500)
			return
		}
		w.Header().Set("Content-Type", "audio/mpeg")
		_, _ = w.Write(mp3)
	}))
	defer up.Close()
	ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "tts", "baseUrl": up.URL, "keys": []string{"sk-tts"}})))
	code, b := e.call("POST", api5+"/platform/models", admin, map[string]any{"slug": "voice", "channelId": ch.ID, "upstreamName": "tts-1", "capabilities": []string{"tts"}})
	if code != 201 {
		t.Fatalf("建模型: %d %s", code, b)
	}
	mid := jsonOf[struct{ ID string }](b).ID

	if bootstrapOf(e)["speechConfigured"] != true {
		t.Fatal("配置后 speechConfigured 应为 true")
	}
	if strings.Contains(string(mustBody(e.call("GET", api5+"/models", admin, nil))), `"voice"`) {
		t.Fatal("tts 专用模型不应出现在 /models")
	}
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"capabilities": []string{"tts", "nope"}}); c != 400 {
		t.Fatalf("非法能力应 400: %d %s", c, b)
	}

	// 正常朗读：音频流 + 透传 voice
	req, _ := http.NewRequest("POST", e.srv.URL+api5+"/speech", strings.NewReader(`{"text":"你好，世界","voice":"nova"}`))
	req.Header.Set("Authorization", "Bearer "+admin)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "audio/mpeg" || !bytes.Equal(body, mp3) {
		t.Fatalf("朗读: %d %s %d 字节", resp.StatusCode, resp.Header.Get("Content-Type"), len(body))
	}
	mu.Lock()
	if got["model"] != "tts-1" || got["input"] != "你好，世界" || got["voice"] != "nova" || auth != "Bearer sk-tts" {
		t.Fatalf("上游收到: %v %s", got, auth)
	}
	mu.Unlock()

	// 校验
	if c, _ := e.call("POST", api5+"/speech", admin, map[string]string{"text": "  "}); c != 400 {
		t.Fatalf("空文本应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/speech", admin, map[string]string{"text": strings.Repeat("字", 4001)}); c != 400 {
		t.Fatalf("超长应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/speech", admin, map[string]string{"text": strings.Repeat("字", 4000)}); c != 200 {
		t.Fatalf("4000 字应可以，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/speech", admin, map[string]string{"text": "x", "voice": "bad voice!"}); c != 400 {
		t.Fatalf("非法 voice 应 400，得到 %d", c)
	}
	if c, b := e.call("POST", api5+"/speech", admin, map[string]string{"text": "boom"}); c != 503 || jsonOf[apiError](b).Code != "speech.unavailable" || strings.Contains(string(b), "上游炸了") {
		t.Fatalf("上游失败应 502: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/speech", "", map[string]string{"text": "x"}); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}

	// 计费：每次 2 积分；不足 402；成功后扣减
	e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"inputPrice": 2})
	if c, b := e.call("POST", api5+"/speech", admin, map[string]string{"text": "x"}); c != 402 {
		t.Fatalf("积分不足应 402: %d %s", c, b)
	}
	cb := jsonOf[struct{ Codes []string }](mustBody(e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "t", "type": "credits", "credits": 5, "count": 1, "prefix": "SP"})))
	e.call("POST", api5+"/redeem", admin, map[string]string{"code": cb.Codes[0]})
	if c, _ := e.call("POST", api5+"/speech", admin, map[string]string{"text": "x"}); c != 200 {
		t.Fatalf("应成功，得到 %d", c)
	}
	if bal := jsonOf[struct{ Balance int64 }](mustBody(e.call("GET", api5+"/me", admin, nil))).Balance; bal != 3 {
		t.Fatalf("应扣 2 积分，余额 %d", bal)
	}
	// 失败不扣费
	e.call("POST", api5+"/speech", admin, map[string]string{"text": "boom"})
	if bal := jsonOf[struct{ Balance int64 }](mustBody(e.call("GET", api5+"/me", admin, nil))).Balance; bal != 3 {
		t.Fatalf("失败不应扣费，余额 %d", bal)
	}
}

// ---------- 产物分享 ----------

func TestExtShareArtifact(t *testing.T) {
	e, _, admin := m5Setup(t)
	bob := extMember(t, e, admin, "b@x.com")
	// 另一个组织里的人，不能收到分享
	e.call("PUT", api5+"/platform/settings/registration", admin, "open")
	eve := jsonOf[tokenPair](mustBody(e.call("POST", api5+"/auth/register", "", map[string]string{"email": "e@x.com", "password": "password1"}))).AccessToken

	chat := newChat5(e, admin)
	extInsertAssistant(t, e, chat, `<artifact identifier="page" type="html" title="旧版">v1</artifact>`)
	extInsertAssistant(t, e, chat, `<artifact identifier="page" type="html" title="新版">v2</artifact>`)
	share := func(tk, chatID, ident, email string) (int, []byte) {
		return e.call("POST", api5+"/artifacts/"+chatID+"/"+ident+"/share", tk, map[string]string{"email": email})
	}

	if c, b := share(admin, chat, "page", "a@x.com"); c != 400 || jsonOf[apiError](b).Code != "share.self" {
		t.Fatalf("分享给自己: %d %s", c, b)
	}
	if c, b := share(admin, chat, "page", "e@x.com"); c != 404 || jsonOf[apiError](b).Code != "share.user_not_found" {
		t.Fatalf("不同组织: %d %s", c, b)
	}
	if c, b := share(admin, chat, "page", "nobody@x.com"); c != 404 {
		t.Fatalf("不存在: %d %s", c, b)
	}
	if c, b := share(admin, chat, "nope", "b@x.com"); c != 404 || jsonOf[apiError](b).Code != "artifact.not_found" {
		t.Fatalf("产物不存在: %d %s", c, b)
	}
	if c, _ := share(bob, chat, "page", "a@x.com"); c != 404 {
		t.Fatalf("别人的对话不能分享，得到 %d", c)
	}
	if c, b := share(admin, chat, "page", " B@x.com "); c != 201 {
		t.Fatalf("分享: %d %s", c, b)
	}

	type item struct {
		ID, Identifier, Title, Content string
		SharedBy                       struct{ Email string }
	}
	list := func(tk, q string) []item {
		return jsonOf[struct{ Data []item }](mustBody(e.call("GET", api5+"/artifacts"+q, tk, nil))).Data
	}
	got := list(bob, "?scope=shared")
	if len(got) != 1 || got[0].Title != "新版" || got[0].Content != "v2" || got[0].SharedBy.Email != "a@x.com" {
		t.Fatalf("接收方: %+v", got)
	}
	if mine := list(bob, ""); len(mine) != 0 {
		t.Fatalf("默认 scope=mine 不应包含分享来的: %+v", mine)
	}
	if sent := list(admin, "?scope=shared"); len(sent) != 0 {
		t.Fatalf("分享者的 shared 列表应为空: %+v", sent)
	}
	if l := list(eve, "?scope=shared"); len(l) != 0 {
		t.Fatalf("无关的人看不到: %+v", l)
	}
	if mine := list(admin, ""); len(mine) != 1 || mine[0].Content != "v2" {
		t.Fatalf("自己的产物列表保持兼容: %+v", mine)
	}
	if c, _ := e.call("GET", api5+"/artifacts?scope=bogus", admin, nil); c != 400 {
		t.Fatalf("非法 scope 应 400，得到 %d", c)
	}

	// 快照：之后产物改了，接收方仍看到分享时的内容；再分享一次则更新快照而不是新增
	extInsertAssistant(t, e, chat, `<artifact identifier="page" type="html" title="第三版">v3</artifact>`)
	if got = list(bob, "?scope=shared"); got[0].Content != "v2" {
		t.Fatalf("快照不应变: %+v", got)
	}
	share(admin, chat, "page", "b@x.com")
	if got = list(bob, "?scope=shared"); len(got) != 1 || got[0].Content != "v3" || got[0].Title != "第三版" {
		t.Fatalf("重新分享应更新快照: %+v", got)
	}
	// 分享者的 sent 列表；对话被删后快照仍在
	if sent := list(admin, "?scope=sent"); len(sent) != 1 {
		t.Fatalf("sent: %+v", sent)
	}
	e.call("DELETE", api5+"/chats/"+chat, admin, nil)
	if got = list(bob, "?scope=shared"); len(got) != 1 || got[0].Content != "v3" {
		t.Fatalf("对话删除后快照应保留: %+v", got)
	}

	// 删除：无关的人 404，接收方可移除
	id := got[0].ID
	if c, _ := e.call("DELETE", api5+"/artifacts/shared/"+id, eve, nil); c != 404 {
		t.Fatalf("无关的人删除应 404，得到 %d", c)
	}
	if c, _ := e.call("DELETE", api5+"/artifacts/shared/"+id, bob, nil); c != 204 {
		t.Fatalf("接收方移除: %d", c)
	}
	if got = list(bob, "?scope=shared"); len(got) != 0 {
		t.Fatalf("应已移除: %+v", got)
	}
	// 分享者取消分享
	chat2 := newChat5(e, admin)
	extInsertAssistant(t, e, chat2, `<artifact identifier="n" type="markdown" title="笔记">x</artifact>`)
	share(admin, chat2, "n", "b@x.com")
	sent := list(admin, "?scope=sent")
	if c, _ := e.call("DELETE", api5+"/artifacts/shared/"+sent[0].ID, admin, nil); c != 204 {
		t.Fatalf("取消分享: %d", c)
	}
	if got = list(bob, "?scope=shared"); len(got) != 0 {
		t.Fatalf("取消后接收方看不到: %+v", got)
	}
}

// ---------- 插件 ----------

func TestExtPlugins(t *testing.T) {
	e, _, admin := m5Setup(t)
	bob := extMember(t, e, admin, "b@x.com") // 同组织的普通成员
	e.call("PUT", api5+"/platform/settings/registration", admin, "open")
	eve := jsonOf[tokenPair](mustBody(e.call("POST", api5+"/auth/register", "", map[string]string{"email": "e@x.com", "password": "password1"}))).AccessToken

	def := map[string]any{"name": "研究套件", "description": "d", "icon": "flask", "mcpServers": []map[string]any{
		{"name": "alpha", "url": "http://127.0.0.1:1/mcp", "headers": map[string]string{"Authorization": "Bearer secret-token"}},
		{"name": "beta", "url": "http://127.0.0.1:1/mcp2"},
	}}
	// 权限：普通成员不能定义
	if c, _ := e.call("POST", api5+"/console/plugins", bob, def); c != 403 {
		t.Fatalf("普通成员应 403，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/console/plugins", admin, map[string]any{"name": "x", "mcpServers": []map[string]any{{"name": "bad name", "url": "http://127.0.0.1:1"}}}); c != 400 {
		t.Fatalf("非法连接器名应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/console/plugins", admin, map[string]any{"name": "x", "mcpServers": []map[string]any{{"name": "ok", "url": "ftp://x"}}}); c != 400 {
		t.Fatalf("非法地址应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/console/plugins", admin, map[string]any{"name": "x", "skillIds": []string{"00000000-0000-0000-0000-000000000001"}}); c != 400 {
		t.Fatalf("不存在的技能应 400，得到 %d", c)
	}
	if c, _ := e.call("POST", api5+"/console/plugins", admin, map[string]any{"scope": "bogus", "name": "x"}); c != 400 {
		t.Fatalf("非法 scope 应 400，得到 %d", c)
	}
	code, b := e.call("POST", api5+"/console/plugins", admin, def)
	if code != 201 {
		t.Fatalf("创建: %d %s", code, b)
	}
	pid := jsonOf[struct{ ID string }](b).ID
	if c, _ := e.call("POST", api5+"/console/plugins", admin, def); c != 409 {
		t.Fatalf("重名应 409，得到 %d", c)
	}
	// 平台级插件
	if c, _ := e.call("POST", api5+"/console/plugins", bob, map[string]any{"scope": "platform", "name": "p"}); c != 403 {
		t.Fatalf("成员建平台插件应 403，得到 %d", c)
	}
	plat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/console/plugins", admin, map[string]any{"scope": "platform", "name": "平台插件", "mcpServers": []map[string]any{{"name": "gamma", "url": "http://127.0.0.1:1/g"}}}))).ID

	// 目录：成员能看到本组织 + 平台；其他组织只能看到平台的；请求头永不回显
	type plug struct {
		ID, Name, Scope string
		Installed       bool
		McpServers      []struct{ Name, URL string }
	}
	catalog := func(tk string) []plug {
		raw := mustBody(e.call("GET", api5+"/plugins", tk, nil))
		if strings.Contains(string(raw), "secret-token") || strings.Contains(string(raw), "headersEnc") {
			t.Fatalf("目录不应回显请求头: %s", raw)
		}
		return jsonOf[struct{ Data []plug }](raw).Data
	}
	if l := catalog(bob); len(l) != 2 {
		t.Fatalf("成员目录: %+v", l)
	}
	if l := catalog(eve); len(l) != 1 || l[0].Scope != "platform" {
		t.Fatalf("其他组织只应看到平台插件: %+v", l)
	}
	if c, _ := e.call("POST", api5+"/plugins/"+pid+"/install", eve, nil); c != 404 {
		t.Fatalf("其他组织不能安装本组织插件，得到 %d", c)
	}
	// 管理端列表带 headerNames
	cl := string(mustBody(e.call("GET", api5+"/console/plugins", admin, nil)))
	if !strings.Contains(cl, `"headerNames":["Authorization"]`) || strings.Contains(cl, "secret-token") {
		t.Fatalf("管理端列表: %s", cl)
	}
	if c, _ := e.call("GET", api5+"/console/plugins", bob, nil); c != 403 {
		t.Fatalf("成员看管理列表应 403，得到 %d", c)
	}

	// 安装：创建连接器（连接失败只给警告）
	code, b = e.call("POST", api5+"/plugins/"+pid+"/install", bob, nil)
	if code != 201 {
		t.Fatalf("安装: %d %s", code, b)
	}
	ins := jsonOf[struct {
		Connectors []struct{ ID, Name string }
		Warnings   []string
	}](b)
	if len(ins.Connectors) != 2 || len(ins.Warnings) != 2 {
		t.Fatalf("安装结果: %s", b)
	}
	mcpList := func(tk string) []struct{ Name string } {
		return jsonOf[struct{ Data []struct{ Name string } }](mustBody(e.call("GET", api5+"/mcp", tk, nil))).Data
	}
	if l := mcpList(bob); len(l) != 2 {
		t.Fatalf("应创建 2 个连接器: %+v", l)
	}
	if l := mcpList(admin); len(l) != 0 {
		t.Fatalf("不应影响其他人: %+v", l)
	}
	var hdr []byte
	_ = e.s.DB.QueryRow(context.Background(), `SELECT headers_enc FROM mcp_installs WHERE name='alpha'`).Scan(&hdr)
	if plain, err := e.s.Vault.Open(hdr); err != nil || !strings.Contains(plain, "secret-token") {
		t.Fatalf("连接器应带上插件定义的请求头: %v %q", err, plain)
	}
	if c, b := e.call("POST", api5+"/plugins/"+pid+"/install", bob, nil); c != 409 || jsonOf[apiError](b).Code != "plugin.already_installed" {
		t.Fatalf("重复安装: %d %s", c, b)
	}
	if l := catalog(bob); !l[0].Installed && !l[1].Installed {
		t.Fatalf("目录应标记已安装: %+v", l)
	}
	// 同名连接器冲突：不留半成品
	e.call("POST", api5+"/mcp", admin, map[string]any{"name": "beta", "url": "http://127.0.0.1:1/x"})
	if c, b := e.call("POST", api5+"/plugins/"+pid+"/install", admin, nil); c != 409 || jsonOf[apiError](b).Code != "plugin.conflict" {
		t.Fatalf("冲突: %d %s", c, b)
	}
	if l := mcpList(admin); len(l) != 1 {
		t.Fatalf("冲突时不应留下 alpha: %+v", l)
	}
	// 卸载：移除它创建的连接器，不动用户自己建的
	if c, _ := e.call("DELETE", api5+"/plugins/"+pid+"/install", bob, nil); c != 204 {
		t.Fatalf("卸载: %d", c)
	}
	if l := mcpList(bob); len(l) != 0 {
		t.Fatalf("卸载后连接器应移除: %+v", l)
	}
	if c, _ := e.call("DELETE", api5+"/plugins/"+pid+"/install", bob, nil); c != 404 {
		t.Fatalf("未安装应 404，得到 %d", c)
	}

	// 更新与删除：平台级只有平台管理员能改；删除插件带走用户的连接器
	if c, _ := e.call("PUT", api5+"/console/plugins/"+plat, bob, map[string]any{"name": "改名"}); c != 403 {
		t.Fatalf("成员改插件应 403，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/console/plugins/"+pid, admin, map[string]any{"description": "新描述", "mcpServers": []map[string]any{{"name": "alpha", "url": "http://127.0.0.1:1/new"}}}); c != 204 {
		t.Fatalf("更新: %d", c)
	}
	if l := catalog(admin); len(l) != 2 {
		t.Fatalf("目录: %+v", l)
	} else {
		for _, p := range l {
			if p.Name == "研究套件" && (len(p.McpServers) != 1 || p.McpServers[0].URL != "http://127.0.0.1:1/new") {
				t.Fatalf("更新未生效: %+v", p)
			}
		}
	}
	e.call("POST", api5+"/plugins/"+pid+"/install", bob, nil)
	if c, _ := e.call("DELETE", api5+"/console/plugins/"+pid, bob, nil); c != 403 {
		t.Fatalf("成员删除应 403，得到 %d", c)
	}
	if c, _ := e.call("DELETE", api5+"/console/plugins/"+pid, admin, nil); c != 204 {
		t.Fatalf("删除: %d", c)
	}
	if l := mcpList(bob); len(l) != 0 {
		t.Fatalf("删除插件应带走连接器: %+v", l)
	}
	if c, _ := e.call("DELETE", api5+"/console/plugins/"+pid, admin, nil); c != 404 {
		t.Fatalf("重复删除应 404，得到 %d", c)
	}
}

// ---------- 设计系统 ----------

func TestExtDesignSystem(t *testing.T) {
	e, _, admin := m5Setup(t)
	other := extUser(t, e, admin, "b@x.com")

	for name, body := range map[string]map[string]any{
		"无名称":  {"colors": map[string]string{"primary": "#fff"}},
		"坏颜色":  {"name": "x", "colors": map[string]string{"primary": "red"}},
		"坏颜色名": {"name": "x", "colors": map[string]string{"pri<>mary": "#fff"}},
		"坏字体键": {"name": "x", "fonts": map[string]string{"weird": "Inter"}},
	} {
		if c, _ := e.call("POST", api5+"/design-systems", admin, body); c != 400 {
			t.Fatalf("%s 应 400，得到 %d", name, c)
		}
	}
	code, b := e.call("POST", api5+"/design-systems", admin, map[string]any{"name": "品牌", "colors": map[string]string{"primary": "#112233", "bg": "#fff"}, "fonts": map[string]string{"heading": "Newsreader", "body": "Inter"}, "notes": "圆角 12px"})
	if code != 201 {
		t.Fatalf("创建: %d %s", code, b)
	}
	id := jsonOf[struct{ ID string }](b).ID
	d := jsonOf[struct {
		Name   string
		Colors map[string]string
		Fonts  map[string]string
		Notes  string
	}](mustBody(e.call("GET", api5+"/design-systems/"+id, admin, nil)))
	if d.Name != "品牌" || d.Colors["primary"] != "#112233" || d.Fonts["body"] != "Inter" || d.Notes != "圆角 12px" {
		t.Fatalf("读取: %+v", d)
	}
	if c, _ := e.call("PATCH", api5+"/design-systems/"+id, admin, map[string]any{"name": "新品牌", "colors": map[string]string{"primary": "#abcdef"}}); c != 204 {
		t.Fatalf("更新: %d", c)
	}
	d = jsonOf[struct {
		Name   string
		Colors map[string]string
		Fonts  map[string]string
		Notes  string
	}](mustBody(e.call("GET", api5+"/design-systems/"+id, admin, nil)))
	if d.Name != "新品牌" || len(d.Colors) != 1 || d.Colors["primary"] != "#abcdef" || d.Fonts["heading"] != "Newsreader" {
		t.Fatalf("更新后: %+v", d)
	}
	// 隔离
	if c, _ := e.call("GET", api5+"/design-systems/"+id, other, nil); c != 404 {
		t.Fatalf("别人读取应 404，得到 %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/design-systems/"+id, other, map[string]any{"name": "抢"}); c != 404 {
		t.Fatalf("别人修改应 404，得到 %d", c)
	}
	if l := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/design-systems", other, nil))); len(l.Data) != 0 {
		t.Fatalf("别人列表应为空: %+v", l)
	}
	if c, _ := e.call("DELETE", api5+"/design-systems/"+id, other, nil); c != 204 {
		t.Fatalf("删除幂等: %d", c)
	}
	if c, _ := e.call("GET", api5+"/design-systems/"+id, admin, nil); c != 200 {
		t.Fatal("别人的删除不应生效")
	}

	// 挂到对话：别人的对话 / 别人的设计系统都不行；生成时拼进系统提示
	chat := newChat5(e, admin)
	otherChat := newChat5(e, other)
	if c, _ := e.call("PUT", api5+"/chats/"+chat+"/design-system", other, map[string]any{"designSystemId": id}); c != 400 {
		t.Fatalf("别人的设计系统不能挂，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/chats/"+otherChat+"/design-system", admin, map[string]any{"designSystemId": id}); c != 404 {
		t.Fatalf("别人的对话不能改，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/chats/"+chat+"/design-system", admin, map[string]any{"designSystemId": id}); c != 204 {
		t.Fatalf("挂到对话: %d", c)
	}
	if g := jsonOf[struct{ DesignSystemID *string }](mustBody(e.call("GET", api5+"/chats/"+chat+"/design-system", admin, nil))); g.DesignSystemID == nil || *g.DesignSystemID != id {
		t.Fatalf("读取: %+v", g)
	}
	sysPrompt := func(chatID string) string {
		if c, b := e.call("POST", api5+"/chats/"+chatID+"/messages", admin, map[string]any{"text": "做个页面", "model": "demo"}); c != 200 {
			t.Fatalf("send %d %s", c, b)
		}
		msgs, _ := e.last()["messages"].([]any)
		if len(msgs) > 0 {
			if m, _ := msgs[0].(map[string]any); m["role"] == "system" {
				s, _ := m["content"].(string)
				return s
			}
		}
		return ""
	}
	sp := sysPrompt(chat)
	if !strings.Contains(sp, "新品牌") || !strings.Contains(sp, "#abcdef") || !strings.Contains(sp, "Newsreader") || !strings.Contains(sp, "圆角 12px") {
		t.Fatalf("系统提示应含设计系统: %q", sp)
	}
	if strings.Contains(sysPrompt(newChat5(e, admin)), "新品牌") {
		t.Fatal("没挂设计系统的对话不应带上")
	}
	// 挂到项目，对话没设时沿用项目的
	pid := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/projects", admin, map[string]any{"name": "p"}))).ID
	if c, _ := e.call("PUT", api5+"/projects/"+pid+"/design-system", admin, map[string]any{"designSystemId": id}); c != 204 {
		t.Fatalf("挂到项目: %d", c)
	}
	pchat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", admin, map[string]any{"projectId": pid}))).ID
	if !strings.Contains(sysPrompt(pchat), "#abcdef") {
		t.Fatal("项目的设计系统应对其下对话生效")
	}
	// 取消
	if c, _ := e.call("PUT", api5+"/chats/"+chat+"/design-system", admin, map[string]any{"designSystemId": nil}); c != 204 {
		t.Fatalf("取消: %d", c)
	}
	if strings.Contains(sysPrompt(chat), "新品牌") {
		t.Fatal("取消后不应再带上")
	}
	// 删除设计系统后，对话引用被置空
	e.call("PUT", api5+"/chats/"+chat+"/design-system", admin, map[string]any{"designSystemId": id})
	if c, _ := e.call("DELETE", api5+"/design-systems/"+id, admin, nil); c != 204 {
		t.Fatalf("删除: %d", c)
	}
	if g := jsonOf[struct{ DesignSystemID *string }](mustBody(e.call("GET", api5+"/chats/"+chat+"/design-system", admin, nil))); g.DesignSystemID != nil {
		t.Fatalf("应置空: %+v", g)
	}
}

// ---------- 回顾 ----------

func TestExtReflect(t *testing.T) {
	e, _, admin := m5Setup(t)
	other := extUser(t, e, admin, "b@x.com")

	if c, _ := e.call("POST", api5+"/me/reflect", admin, map[string]any{"period": "year"}); c != 400 {
		t.Fatalf("非法 period 应 400，得到 %d", c)
	}
	if c, b := e.call("POST", api5+"/me/reflect", admin, map[string]any{"period": "week"}); c != 400 || jsonOf[apiError](b).Code != "reflect.empty" {
		t.Fatalf("没有对话: %d %s", c, b)
	}
	chat := newChat5(e, admin)
	if c, b := e.call("POST", api5+"/chats/"+chat+"/messages", admin, map[string]any{"text": "帮我规划周末的徒步路线", "model": "demo"}); c != 200 {
		t.Fatalf("send %d %s", c, b)
	}
	oc := newChat5(e, other)
	e.call("POST", api5+"/chats/"+oc+"/messages", other, map[string]any{"text": "别人的绝密话题", "model": "demo"})

	code, b := e.call("POST", api5+"/me/reflect", admin, map[string]any{"period": "week"})
	if code != 201 {
		t.Fatalf("回顾: %d %s", code, b)
	}
	r := jsonOf[struct{ ID, Period, Title, Content, Model string }](b)
	if r.ID == "" || r.Period != "week" || r.Content != "ok" || !strings.HasPrefix(r.Title, "本周回顾") || r.Model != "demo" {
		t.Fatalf("回顾内容: %s", b)
	}
	// 发给模型的材料只含自己的对话
	msgs, _ := e.last()["messages"].([]any)
	var sent string
	for _, m := range msgs {
		if c, ok := m.(map[string]any)["content"].(string); ok {
			sent += c
		}
	}
	if !strings.Contains(sent, "帮我规划周末的徒步路线") || strings.Contains(sent, "绝密") {
		t.Fatalf("材料不对: %s", sent)
	}
	if c, _ := e.call("POST", api5+"/me/reflect", admin, map[string]any{"period": "month"}); c != 201 {
		t.Fatalf("按月: %d", c)
	}
	l := jsonOf[struct {
		Data []struct{ ID, Period, Content string }
	}](mustBody(e.call("GET", api5+"/me/reflections", admin, nil)))
	if len(l.Data) != 2 || l.Data[0].Period != "month" || l.Data[1].ID != r.ID {
		t.Fatalf("列表: %+v", l)
	}
	if o := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/me/reflections", other, nil))); len(o.Data) != 0 {
		t.Fatalf("别人看不到: %+v", o)
	}
	// 删除只能删自己的
	if c, _ := e.call("DELETE", api5+"/me/reflections/"+r.ID, other, nil); c != 204 {
		t.Fatalf("幂等删除: %d", c)
	}
	if l := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/me/reflections", admin, nil))); len(l.Data) != 2 {
		t.Fatal("别人删不掉我的回顾")
	}
	e.call("DELETE", api5+"/me/reflections/"+r.ID, admin, nil)
	if l := jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/me/reflections", admin, nil))); len(l.Data) != 1 {
		t.Fatal("应删除一条")
	}

	// 计费：有价格时扣积分，没积分 402；没有模型 503
	chs := jsonOf[struct {
		Data []struct{ Models []struct{ ID, Slug string } }
	}](mustBody(e.call("GET", api5+"/platform/channels", admin, nil)))
	for _, m := range chs.Data[0].Models {
		e.call("PATCH", api5+"/platform/models/"+m.ID, admin, map[string]any{"inputPrice": 1, "outputPrice": 1})
	}
	if c, _ := e.call("POST", api5+"/me/reflect", admin, map[string]any{"period": "week"}); c != 402 {
		t.Fatalf("积分不足应 402，得到 %d", c)
	}
	for _, m := range chs.Data[0].Models {
		e.call("PATCH", api5+"/platform/models/"+m.ID, admin, map[string]any{"enabled": false})
	}
	if c, b := e.call("POST", api5+"/me/reflect", admin, map[string]any{"period": "week"}); c != 503 || jsonOf[apiError](b).Code != "reflect.no_model" {
		t.Fatalf("没模型应 503: %d %s", c, b)
	}
}

// ---------- 偏好 ----------

func TestExtPreferences(t *testing.T) {
	e, _, tok := m5Setup(t)
	prefs := func() map[string]any {
		return jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tok, nil))).Preferences
	}
	p := prefs()
	if p["memory"] != true || p["toolApproval"] != "ask" || p["focus"] != nil {
		t.Fatalf("默认值: %+v", p)
	}
	body := map[string]any{
		"focus":  map[string]any{"enabled": true, "startHour": 9, "endHour": 18, "reminderMinutes": 25, "breakEvery": 50},
		"locale": "zh-CN", "voice": "nova", "dictationLang": "zh", "fontUi": "inter", "fontReply": "newsreader", "motion": "reduced",
	}
	if c, b := e.call("PUT", api5+"/me/preferences", tok, body); c != 204 {
		t.Fatalf("保存: %d %s", c, b)
	}
	p = prefs()
	f, _ := p["focus"].(map[string]any)
	if f["enabled"] != true || f["startHour"] != float64(9) || f["endHour"] != float64(18) || f["reminderMinutes"] != float64(25) || f["breakEvery"] != float64(50) ||
		p["locale"] != "zh-CN" || p["voice"] != "nova" || p["dictationLang"] != "zh" || p["fontUi"] != "inter" || p["fontReply"] != "newsreader" || p["motion"] != "reduced" {
		t.Fatalf("保存后: %+v", p)
	}
	// 局部更新不影响其他项；原有字段仍可用
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"memory": false, "motion": "full"})
	p = prefs()
	if p["memory"] != false || p["motion"] != "full" || p["locale"] != "zh-CN" || p["focus"] == nil {
		t.Fatalf("局部更新: %+v", p)
	}
	// 空串清除
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"voice": "", "locale": ""})
	if p = prefs(); p["voice"] != nil || p["locale"] != nil || p["motion"] != "full" {
		t.Fatalf("清除: %+v", p)
	}
	// 校验：不合法时整个请求都不生效
	bads := []map[string]any{
		{"focus": map[string]any{"startHour": 24}},
		{"focus": map[string]any{"endHour": -1}},
		{"focus": map[string]any{"reminderMinutes": 9999}},
		{"focus": map[string]any{"breakEvery": -5}},
		{"locale": "not a locale!"},
		{"dictationLang": "中文"},
		{"voice": strings.Repeat("a", 33)},
		{"fontUi": "<script>"},
		{"fontReply": strings.Repeat("x", 100)},
		{"motion": "a b"},
		{"memory": true, "motion": "bad value!"},
	}
	for _, bad := range bads {
		if c, _ := e.call("PUT", api5+"/me/preferences", tok, bad); c != 400 {
			t.Fatalf("%v 应 400，得到 %d", bad, c)
		}
	}
	if p = prefs(); p["memory"] != false {
		t.Fatalf("校验失败不应部分生效: %+v", p)
	}
	// 未知字段不会被存下来
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"evil": "x"})
	if _, ok := prefs()["evil"]; ok {
		t.Fatal("白名单之外的字段不应保存")
	}
}
