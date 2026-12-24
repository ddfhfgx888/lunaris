package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

const api5 = "/api/v1"

// m5Setup：注册管理员，配置渠道，创建三个模型：demo（无能力）、think（reasoning）、whisper 另行创建。
func m5Setup(t *testing.T) (*env, string, string) {
	e, upstream := newEnv(t)
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register %d %s", code, b)
	}
	tok := jsonOf[tokenPair](b).AccessToken
	ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": "t", "baseUrl": upstream, "keys": []string{"sk"}})))
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "think", "channelId": ch.ID, "upstreamName": "up-think", "capabilities": []string{"reasoning"}})
	return e, ch.ID, tok
}

func (e *env) addSearch(t *testing.T, tok string) *httptest.Server {
	tav := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tvly-key" {
			http.Error(w, "bad", 401)
			return
		}
		writeJSON(w, 200, map[string]any{"results": []any{map[string]any{"title": "Cats", "url": "https://example.com/cats", "content": "Cats are animals"}}})
	}))
	t.Cleanup(tav.Close)
	if code, b := e.call("POST", api5+"/platform/search-providers", tok, map[string]any{"type": "tavily", "baseUrl": tav.URL, "keys": []string{"tvly-key"}}); code != 201 {
		t.Fatalf("搜索服务: %d %s", code, b)
	}
	return tav
}

func newChat5(e *env, tok string) string {
	return jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
}

func bootstrapOf(e *env) map[string]any {
	return jsonOf[map[string]any](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))
}

// ---------- 思考强度 ----------

func TestM5Effort(t *testing.T) {
	e, _, tok := m5Setup(t)
	send := func(model, effort string) (int, []byte) {
		body := map[string]any{"text": "hi", "model": model}
		if effort != "" {
			body["effort"] = effort
		}
		return e.call("POST", api5+"/chats/"+newChat5(e, tok)+"/messages", tok, body)
	}

	if c, b := send("think", "high"); c != 200 {
		t.Fatalf("send: %d %s", c, b)
	}
	if got := e.last()["reasoning_effort"]; got != "high" {
		t.Fatalf("具备 reasoning 的模型应收到 reasoning_effort=high，得到 %v", got)
	}
	send("think", "low")
	if got := e.last()["reasoning_effort"]; got != "low" {
		t.Fatalf("得到 %v", got)
	}
	// 没传 effort = auto（默认思考强度改为自动）：与显式传 auto 的结果一致
	send("think", "")
	unset := e.last()["reasoning_effort"]
	send("think", "auto")
	if auto := e.last()["reasoning_effort"]; unset != auto {
		t.Fatalf("没传 effort 应与 auto 一致：%v vs %v", unset, auto)
	}
	// 关闭自动判断后，没传 effort 回到“不指定”
	e.call("PUT", api5+"/platform/settings/auto_effort", tok, map[string]any{"enabled": false})
	send("think", "")
	if _, ok := e.last()["reasoning_effort"]; ok {
		t.Fatal("关闭自动判断后没传 effort 不应带 reasoning_effort")
	}
	e.call("PUT", api5+"/platform/settings/auto_effort", tok, map[string]any{"enabled": true})
	send("demo", "high")
	if _, ok := e.last()["reasoning_effort"]; ok {
		t.Fatal("不具备 reasoning 能力的模型应忽略 effort")
	}
	c, b := send("think", "extreme")
	if e2 := jsonOf[apiError](b); c != 400 || e2.Code != "request.invalid" {
		t.Fatalf("非法 effort 应 400 request.invalid: %d %s", c, b)
	}
	if c, _ := send("demo", "extreme"); c != 400 {
		t.Fatalf("即使模型不支持，非法值也应 400，得到 %d", c)
	}

	// /models efforts
	models := jsonOf[struct {
		Data []struct {
			ID           string
			Capabilities []string
			Efforts      []string
		}
	}](mustBody(e.call("GET", api5+"/models", tok, nil)))
	efforts := map[string][]string{}
	for _, m := range models.Data {
		efforts[m.ID] = m.Efforts
	}
	if strings.Join(efforts["think"], ",") != "low,medium,high" || efforts["demo"] == nil || len(efforts["demo"]) != 0 {
		t.Fatalf("efforts 不对: %+v", efforts)
	}
	if !strings.Contains(string(mustBody(e.call("GET", api5+"/models", tok, nil))), `"efforts":[]`) {
		t.Fatal("无 reasoning 能力时 efforts 应为 []（不是 null）")
	}

	// PATCH capabilities
	chs := func() []struct {
		ID           string
		Slug         string
		Capabilities []string
		InputPrice   float64
	} {
		d := jsonOf[struct {
			Data []struct {
				Models []struct {
					ID           string
					Slug         string
					Capabilities []string
					InputPrice   float64
				}
			}
		}](mustBody(e.call("GET", api5+"/platform/channels", tok, nil)))
		return d.Data[0].Models
	}
	var demoID string
	for _, m := range chs() {
		if m.Slug == "demo" {
			demoID = m.ID
		}
	}
	if c, _ := e.call("PATCH", api5+"/platform/models/"+demoID, tok, map[string]any{"capabilities": []string{"vision", "magic"}}); c != 400 {
		t.Fatalf("非法能力应 400，得到 %d", c)
	}
	if c, b := e.call("PATCH", api5+"/platform/models/"+demoID, tok, map[string]any{"capabilities": []string{"reasoning", "vision", "reasoning"}}); c != 204 {
		t.Fatalf("patch: %d %s", c, b)
	}
	// 不带 capabilities 的 PATCH 不改变能力
	e.call("PATCH", api5+"/platform/models/"+demoID, tok, map[string]any{"inputPrice": 0})
	for _, m := range chs() {
		if m.Slug == "demo" && strings.Join(m.Capabilities, ",") != "reasoning,vision" {
			t.Fatalf("能力应为去重后的 reasoning,vision: %v", m.Capabilities)
		}
	}
	send("demo", "medium")
	if got := e.last()["reasoning_effort"]; got != "medium" {
		t.Fatalf("改为 reasoning 后应带 effort，得到 %v", got)
	}
	// 清空能力
	if c, _ := e.call("PATCH", api5+"/platform/models/"+demoID, tok, map[string]any{"capabilities": []string{}}); c != 204 {
		t.Fatal("应允许清空能力")
	}
	send("demo", "medium")
	if _, ok := e.last()["reasoning_effort"]; ok {
		t.Fatal("清空后不应再带 effort")
	}
	var detail string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT detail::text FROM audit_logs WHERE action='model.update' AND detail::text LIKE '%apabilities%' ORDER BY id LIMIT 1`).Scan(&detail)
	if !strings.Contains(detail, "vision") {
		t.Fatalf("审计应记录 capabilities，得到 %q", detail)
	}
}

// ---------- 语音听写 ----------

func postAudio(e *env, token string, field string, data []byte, language string) (int, []byte) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if data != nil {
		pw, _ := mw.CreateFormFile(field, "rec.webm")
		_, _ = pw.Write(data)
	}
	if language != "" {
		_ = mw.WriteField("language", language)
	}
	mw.Close()
	return e.raw("POST", api5+"/transcribe", token, &buf, mw.FormDataContentType())
}

func TestM5Transcribe(t *testing.T) {
	e, chID, tok := m5Setup(t)
	ctx := context.Background()
	if bootstrapOf(e)["transcribeConfigured"] != false {
		t.Fatalf("未配置听写模型时 transcribeConfigured 应为 false: %v", bootstrapOf(e))
	}
	if c, _ := postAudio(e, "", "file", []byte("x"), ""); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}
	if c, b := postAudio(e, tok, "file", []byte("audio"), ""); c != 404 || jsonOf[apiError](b).Code != "transcribe.unavailable" {
		t.Fatalf("没有听写模型应 404 transcribe.unavailable: %d %s", c, b)
	}

	// think/demo 没有 transcription 能力，不应被选中
	code, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper", "channelId": chID, "upstreamName": "whisper-up", "capabilities": []string{"transcription"}})
	if code != 201 {
		t.Fatalf("model: %d %s", code, b)
	}
	wid := jsonOf[struct{ ID string }](b).ID
	if bootstrapOf(e)["transcribeConfigured"] != true {
		t.Fatalf("transcribeConfigured 应为 true: %v", bootstrapOf(e))
	}
	if c, b := postAudio(e, tok, "file", nil, ""); c != 400 {
		t.Fatalf("缺少 file 应 400，得到 %d %s", c, b)
	}
	if c, _ := postAudio(e, tok, "file", []byte("audio"), "zh_CN!!"); c != 400 {
		t.Fatalf("非法 language 应 400，得到 %d", c)
	}

	// 免费：成功，转发 file/model/language，并记一条用量
	code, b = postAudio(e, tok, "file", []byte("hello-audio"), "zh")
	if code != 200 || jsonOf[struct{ Text string }](b).Text != "你好，世界" {
		t.Fatalf("听写: %d %s", code, b)
	}
	e.mu.Lock()
	a := e.audio
	e.mu.Unlock()
	if a["model"] != "whisper-up" || a["language"] != "zh" || a["size"] != 11 || a["filename"] != "rec.webm" {
		t.Fatalf("上游收到的内容不对: %v", a)
	}
	var n int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM usage_records WHERE model_slug='whisper' AND credits=0`).Scan(&n)
	if n != 1 {
		t.Fatalf("应记录一条 0 积分的用量，得到 %d", n)
	}

	// 计价：每次请求 3 积分；余额不足 402
	e.call("PATCH", api5+"/platform/models/"+wid, tok, map[string]any{"inputPrice": 3})
	if c, b := postAudio(e, tok, "file", []byte("hello"), ""); c != 402 || jsonOf[apiError](b).Code != "billing.insufficient" {
		t.Fatalf("余额不足应 402: %d %s", c, b)
	}
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance, balance_micro) VALUES ($1, 100, 1000000)`, uid)
	if c, b := postAudio(e, tok, "file", []byte("hello"), ""); c != 200 {
		t.Fatalf("听写: %d %s", c, b)
	}
	if bal := e.s.balance(ctx, uid); bal != 97 {
		t.Fatalf("应扣 3 积分，余额 %d", bal)
	}
	// 新口径：按金额计价（币种单位 / 次），0.002 = 2000 微单位
	e.call("PATCH", api5+"/platform/models/"+wid, tok, map[string]any{"pricePerCall": 0.002})
	postAudio(e, tok, "file", []byte("hello"), "")
	if bal := e.s.balanceMicro(ctx, uid); bal != 968000 {
		t.Fatalf("应再扣 2000 微单位，余额 %d", bal)
	}
	// 上游失败 → 502，不扣费
	if c, b := postAudio(e, tok, "file", []byte("bad"), ""); c != 503 || jsonOf[apiError](b).Code != "transcribe.unavailable" || strings.Contains(string(b), "boom") {
		t.Fatalf("上游错误应 503 transcribe.unavailable 且不含上游原文: %d %s", c, b)
	}
	if bal := e.s.balanceMicro(ctx, uid); bal != 968000 {
		t.Fatalf("失败不应扣费，余额 %d", bal)
	}
	// 套餐不包含该模型 → 403
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO plans (name, allowed_models) VALUES ('only-demo', ARRAY['demo'])`)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) SELECT $1, id, now()+interval '1 day' FROM plans WHERE name='only-demo'`, uid)
	if c, _ := postAudio(e, tok, "file", []byte("hello"), ""); c != 403 {
		t.Fatalf("套餐不含听写模型应 403，得到 %d", c)
	}
	// 限频：套餐每分钟 1 次
	_, _ = e.s.DB.Exec(ctx, `UPDATE plans SET allowed_models='{}', rate_limit_rpm=1 WHERE name='only-demo'`)
	if c, _ := postAudio(e, tok, "file", []byte("hello"), ""); c != 200 {
		t.Fatalf("第一次应成功，得到 %d", c)
	}
	if c, _ := postAudio(e, tok, "file", []byte("hello"), ""); c != 429 {
		t.Fatalf("超过限频应 429，得到 %d", c)
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM subscriptions`)
	// 超过 25MB
	if c, b := postAudio(e, tok, "file", bytes.Repeat([]byte("a"), 25<<20+1), ""); c != 413 {
		t.Fatalf("超过 25MB 应 413，得到 %d %s", c, b)
	}
	// 停用后不可用
	e.call("PATCH", api5+"/platform/models/"+wid, tok, map[string]any{"enabled": false})
	if c, _ := postAudio(e, tok, "file", []byte("hello"), ""); c != 404 {
		t.Fatalf("停用后应 404，得到 %d", c)
	}
	if bootstrapOf(e)["transcribeConfigured"] != false {
		t.Fatal("停用后 transcribeConfigured 应为 false")
	}
}

// ---------- 研究模式与 web_fetch ----------

func fakePages(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/page":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<html><head><title>猫的百科</title><style>p{}</style><script>evil()</script></head><body><h1>猫</h1><p>猫是   一种动物。</p></body></html>`)
		case "/big":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, "<html><body><p>"+strings.Repeat("字", 30000)+"</p></body></html>")
		case "/text":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "纯文本内容")
		case "/pdf":
			w.Header().Set("Content-Type", "application/pdf")
			fmt.Fprint(w, "%PDF-1.4")
		case "/redirect":
			http.Redirect(w, r, "/page", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestM5Research(t *testing.T) {
	e, _, tok := m5Setup(t)
	pages := fakePages(t)
	base := useFakePages(t, pages)
	chat := newChat5(e, tok)

	// 没有搜索服务：研究模式不可用
	c, b := e.call("POST", api5+"/chats/"+chat+"/messages", tok, map[string]any{"text": "research cats", "model": "demo", "research": true})
	if c != 400 || jsonOf[apiError](b).Code != "research.unavailable" {
		t.Fatalf("未配置搜索应 400 research.unavailable: %d %s", c, b)
	}
	if bs := bootstrapOf(e); bs["researchConfigured"] != false || bs["searchConfigured"] != false {
		t.Fatalf("bootstrap: %v", bs)
	}

	e.addSearch(t, tok)
	if bs := bootstrapOf(e); bs["researchConfigured"] != true || bs["searchConfigured"] != true {
		t.Fatalf("bootstrap: %v", bs)
	}
	s := e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "research cats " + base + "/page", "model": "demo", "research": true}, nil)
	for _, want := range []string{`"name":"web_search"`, `"name":"web_fetch"`, "[2] 猫的百科", "event: citation", base + "/page", "REPORT [1][2]"} {
		if !strings.Contains(s, want) {
			t.Fatalf("研究流程缺少 %q:\n%s", want, s)
		}
	}
	names := toolNames(e.last())
	if !contains(names, "web_search") || !contains(names, "web_fetch") {
		t.Fatalf("研究模式应提供 web_search 与 web_fetch: %v", names)
	}
	if sp := systemOf(e.last()); !strings.Contains(sp, "研究模式") || !strings.Contains(sp, "[编号]") || !strings.Contains(sp, "当前日期") {
		t.Fatalf("系统提示应包含研究指引与搜索说明: %q", sp)
	}
	// 引用：搜索结果 [1]，抓取的页面 [2]
	chatID := newChat5(e, tok)
	e.streamChat(tok, chatID, map[string]any{"text": "research cats " + base + "/page", "model": "demo", "research": true}, nil)
	got := jsonOf[struct {
		Messages []struct {
			Content struct {
				Citations []struct {
					N     int
					Title string
					URL   string
				}
				Steps []struct{ Name string }
			}
		}
	}](mustBody(e.call("GET", api5+"/chats/"+chatID, tok, nil)))
	cit := got.Messages[len(got.Messages)-1].Content.Citations
	if len(cit) != 2 || cit[0].N != 1 || cit[1].N != 2 || cit[1].Title != "猫的百科" || cit[1].URL != base+"/page" {
		t.Fatalf("引用不对: %+v", cit)
	}

	// 轮数上限：研究 14 轮，普通联网 6 轮（最后一轮不给工具）
	count := func(body map[string]any) int {
		e.mu.Lock()
		e.reqs = 0
		e.mu.Unlock()
		e.streamChat(tok, newChat5(e, tok), body, nil)
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.reqs
	}
	if n := count(map[string]any{"text": "loop", "model": "demo", "research": true}); n != 14 {
		t.Fatalf("研究模式应最多 14 轮，得到 %d", n)
	}
	if n := count(map[string]any{"text": "loop", "model": "demo", "tools": []string{"web_search"}}); n != 6 {
		t.Fatalf("普通联网应最多 6 轮，得到 %d", n)
	}
	if names := toolNames(e.last()); len(names) != 0 {
		t.Fatalf("最后一轮不应再提供工具: %v", names)
	}
	// 普通联网也提供 web_fetch，且不含研究指引
	s = e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "fetch page " + base + "/page", "model": "demo", "tools": []string{"web_search"}}, nil)
	if !contains(toolNames(e.last()), "web_fetch") && !strings.Contains(s, "猫的百科") {
		t.Fatal("勾选联网搜索时应能使用 web_fetch")
	}
	if !strings.Contains(s, "[2] 猫的百科") || strings.Contains(systemOf(e.last()), "研究模式") {
		t.Fatalf("web_fetch 结果或系统提示不对:\n%s\n%s", s, systemOf(e.last()))
	}
	// 没勾选联网搜索：没有 web_search，但 web_fetch 默认可用
	e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "hello", "model": "demo", "search": "off"}, nil)
	if n := toolNames(e.last()); contains(n, "web_search") || !contains(n, "web_fetch") {
		t.Fatalf("未勾选联网时应只有 web_fetch: %v", n)
	}

	// web_fetch 本身（页面服务器通过注入的网络环境以“公网域名”访问）
	ctx := context.Background()
	fe := webFetchEnv
	if r, err := fe.fetchPage(ctx, base+"/page", fetchDefaultChars); err != nil || strings.Contains(r.Text, "evil") || !strings.Contains(r.Text, "猫是 一种动物。") {
		t.Fatalf("抓取 HTML: %+v %v", r, err)
	}
	if r, err := fe.fetchPage(ctx, base+"/big", fetchDefaultChars); err != nil || len([]rune(r.Text)) != fetchDefaultChars || !r.Truncated {
		t.Fatalf("正文应截断到 %d 字符: %+v %v", fetchDefaultChars, r, err)
	}
	if r, err := fe.fetchPage(ctx, base+"/text", fetchDefaultChars); err != nil || r.Text != "纯文本内容" {
		t.Fatalf("纯文本: %+v %v", r, err)
	}
	if r, err := fe.fetchPage(ctx, base+"/redirect", fetchDefaultChars); err != nil || r.Title != "猫的百科" {
		t.Fatalf("应跟随重定向: %+v %v", r, err)
	}
	for _, bad := range []string{base + "/pdf", base + "/missing", "ftp://example.com/x", "file:///etc/passwd", "javascript:alert(1)", "not a url", ""} {
		if _, err := fe.fetchPage(ctx, bad, fetchDefaultChars); err == nil {
			t.Errorf("应拒绝 %q", bad)
		}
	}
	// 即使服务器开了 LUNARIS_ALLOW_PRIVATE_NET（e.s.AllowPrivateNet == true），默认网络环境仍拒绝内网
	if !e.s.AllowPrivateNet {
		t.Fatal("测试前提：服务器应开着 AllowPrivateNet")
	}
	if _, err := defaultFetchEnv().fetchPage(ctx, pages.URL+"/page", fetchDefaultChars); err == nil {
		t.Fatal("web_fetch 不应受 AllowPrivateNet 影响，必须拒绝抓取内网/回环地址")
	}
	// 工具层面：失败返回错误、重复抓取同一页面复用编号
	env := &toolEnv{s: e.s}
	r1, err := webFetchTool.run(ctx, env, json.RawMessage(`{"url":"`+base+`/page"}`))
	r2, _ := webFetchTool.run(ctx, env, json.RawMessage(`{"url":"`+base+`/page"}`))
	if err != nil || !strings.HasPrefix(r1, fetchUntrustedPrefix+"[1] 猫的百科") || !strings.HasPrefix(r2, fetchUntrustedPrefix+"[1] ") || len(env.citations) != 1 {
		t.Fatalf("重复抓取应复用编号: %q %q %+v", r1, r2, env.citations)
	}
	if _, err := webFetchTool.run(ctx, env, json.RawMessage(`{}`)); err == nil {
		t.Fatal("缺少 url 应报错")
	}
}

// ---------- 工具调用确认模式 ----------

func TestM5ToolApproval(t *testing.T) {
	e, _, tok := m5Setup(t)
	mcpSrv := fakeMCP(t)
	defer mcpSrv.Close()
	code, b := e.call("POST", api5+"/mcp", tok, map[string]any{"name": "demo", "url": mcpSrv.URL, "headers": map[string]string{"Authorization": "Bearer mcp-secret"}})
	if code != 201 {
		t.Fatalf("安装 MCP: %d %s", code, b)
	}
	mcpID := jsonOf[struct{ ID string }](b).ID
	yes := true
	useMCP := func(onConfirm func(string) *bool) string {
		return e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "use mcp", "model": "demo", "mcpIds": []string{mcpID}}, onConfirm)
	}
	prefs := func() map[string]any {
		return jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tok, nil))).Preferences
	}

	if p := prefs(); p["memory"] != true || p["toolApproval"] != "ask" || bootstrapOf(e)["allowAutoApproval"] != true {
		t.Fatalf("默认偏好: %v", p)
	}
	if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"toolApproval": "bogus"}); c != 400 || jsonOf[apiError](b).Code != "request.invalid" {
		t.Fatalf("非法值应 400: %d %s", c, b)
	}
	// ask：需要确认
	asked := 0
	s := useMCP(func(string) *bool { asked++; return &yes })
	if asked != 1 || !strings.Contains(s, "TOOLRESULT:echo: hi") {
		t.Fatalf("ask 模式应弹确认 (%d):\n%s", asked, s)
	}
	// auto：直接放行；不影响 memory 偏好
	if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"toolApproval": "auto"}); c != 204 {
		t.Fatalf("设置 auto: %d %s", c, b)
	}
	if p := prefs(); p["toolApproval"] != "auto" || p["memory"] != true {
		t.Fatalf("偏好: %v", p)
	}
	s = useMCP(func(string) *bool { t.Fatal("auto 模式不应再确认"); return nil })
	if strings.Contains(s, "tool.confirm") || !strings.Contains(s, "TOOLRESULT:echo: hi") {
		t.Fatalf("auto 模式应直接放行:\n%s", s)
	}
	// deny 仍不提供
	e.call("PATCH", api5+"/mcp/"+mcpID, tok, map[string]any{"toolPolicies": map[string]string{"echo": "deny"}})
	useMCP(nil)
	if contains(toolNames(e.last()), "mcp__demo__echo") {
		t.Fatal("deny 的工具即使 auto 也不应提供")
	}
	e.call("PATCH", api5+"/mcp/"+mcpID, tok, map[string]any{"toolPolicies": map[string]string{"echo": "ask"}})
	// 单独设置 memory 不影响 toolApproval
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"memory": false})
	if p := prefs(); p["toolApproval"] != "auto" || p["memory"] != false {
		t.Fatalf("偏好: %v", p)
	}
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"memory": true})

	// 平台禁用自动放行
	if c, _ := e.call("PUT", api5+"/platform/settings/security", tok, "oops"); c != 400 {
		t.Fatalf("security 必须是对象，得到 %d", c)
	}
	if c, b := e.call("PUT", api5+"/platform/settings/security", tok, map[string]any{"allowAutoApproval": false}); c != 204 {
		t.Fatalf("设置 security: %d %s", c, b)
	}
	if bootstrapOf(e)["allowAutoApproval"] != false {
		t.Fatal("bootstrap.allowAutoApproval 应为 false")
	}
	if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"toolApproval": "auto"}); c != 403 || jsonOf[apiError](b).Code != "security.auto_disabled" {
		t.Fatalf("禁用后设置 auto 应 403: %d %s", c, b)
	}
	if p := prefs(); p["toolApproval"] != "ask" {
		t.Fatalf("已存的 auto 在禁用后应按 ask 返回: %v", p)
	}
	asked = 0
	useMCP(func(string) *bool { asked++; return &yes })
	if asked != 1 {
		t.Fatal("平台禁用后即使用户之前选了 auto 也应弹确认")
	}
	if c, _ := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"toolApproval": "ask"}); c != 204 {
		t.Fatal("禁用后仍应允许改回 ask")
	}
	// 缺省为允许
	_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM settings WHERE key='security'`)
	if bootstrapOf(e)["allowAutoApproval"] != true {
		t.Fatal("未设置时 allowAutoApproval 缺省为 true")
	}
	e.call("PUT", api5+"/platform/settings/security", tok, map[string]any{})
	if bootstrapOf(e)["allowAutoApproval"] != true {
		t.Fatal("缺字段时缺省为 true")
	}
}

// ---------- 定时任务 ----------

type taskT struct {
	ID         string
	Name       string
	Prompt     string
	Model      string
	Schedule   Schedule
	Tools      []string
	Enabled    bool
	LastRunAt  *time.Time
	NextRunAt  *time.Time
	LastStatus *string
}

type runT struct {
	ID         string
	Status     string
	ChatID     *string
	StartedAt  time.Time
	FinishedAt *time.Time
	Error      string
}

func TestM5Tasks(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	e.addSearch(t, tok)
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	_, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"})
	tokB := jsonOf[tokenPair](b).AccessToken
	me := jsonOf[struct{ ID, OrgID string }](mustBody(e.call("GET", api5+"/me", tok, nil)))
	meB := jsonOf[struct{ ID, OrgID string }](mustBody(e.call("GET", api5+"/me", tokB, nil)))

	daily := map[string]any{"kind": "daily", "time": "08:00", "tz": "Asia/Shanghai"}
	create := func(token string, body map[string]any) (int, []byte) {
		return e.call("POST", api5+"/tasks", token, body)
	}
	list := func(token string) []taskT {
		return jsonOf[struct{ Data []taskT }](mustBody(e.call("GET", api5+"/tasks", token, nil))).Data
	}
	runs := func(token, id string) []runT {
		return jsonOf[struct{ Data []runT }](mustBody(e.call("GET", api5+"/tasks/"+id+"/runs", token, nil))).Data
	}
	getTask := func(id string) taskT {
		for _, x := range list(tok) {
			if x.ID == id {
				return x
			}
		}
		t.Fatalf("找不到任务 %s", id)
		return taskT{}
	}
	wait := func() { e.s.taskWG.Wait() }

	// ---- 模板 ----
	tpl := jsonOf[struct{ Data []taskTemplate }](mustBody(e.call("GET", api5+"/tasks/templates", tok, nil))).Data
	if len(tpl) != 6 {
		t.Fatalf("应有 6 个模板: %d", len(tpl))
	}
	names, ids := []string{}, []string{}
	for _, x := range tpl {
		names = append(names, x.Name)
		ids = append(ids, x.ID)
		if _, err := normalizeSchedule(x.Schedule); err != nil || x.Prompt == "" || len([]rune(x.Prompt)) > maxTaskPrompt || x.ID == "" || x.Description == "" {
			t.Fatalf("模板无效: %+v %v", x, err)
		}
		if strings.Contains(x.Prompt, "人设") {
			t.Fatalf("模板 %s 不应含人设", x.Name)
		}
		// 需要连接器的模板必须坦率说明，不假装能访问
		if x.NeedsConnector != (x.ID == "inbox-triage" || x.ID == "meeting-prep") || x.NeedsConnector != strings.Contains(x.Prompt, "连接器") {
			t.Fatalf("模板 %s 的 needsConnector 与提示不一致: %+v", x.Name, x)
		}
		for _, tl := range x.Tools {
			if tl != "web_search" {
				t.Fatalf("模板工具只能是 web_search: %v", x.Tools)
			}
		}
	}
	if strings.Join(ids, ",") != "daily-briefing,inbox-triage,meeting-prep,weekly-review,content-ideas,monitor-topic" ||
		strings.Join(names, ",") != "每日简报,收件箱整理,会议准备,每周回顾,内容灵感,主题监控" {
		t.Fatalf("模板: %v %v", ids, names)
	}
	// 排期：工作日 08:00 ×3、周五 16:00、周一 09:00、每天 09:00
	wantSched := []Schedule{{Kind: "weekdays", Time: "08:00"}, {Kind: "weekdays", Time: "08:00"}, {Kind: "weekdays", Time: "08:00"},
		{Kind: "weekly", Time: "16:00", Dow: intp(5)}, {Kind: "weekly", Time: "09:00", Dow: intp(1)}, {Kind: "daily", Time: "09:00"}}
	for i, x := range tpl {
		w := wantSched[i]
		if x.Schedule.Kind != w.Kind || x.Schedule.Time != w.Time || (w.Dow != nil && (x.Schedule.Dow == nil || *x.Schedule.Dow != *w.Dow)) {
			t.Fatalf("模板 %s 排期不对: %+v", x.ID, x.Schedule)
		}
	}
	if raw := string(mustBody(e.call("GET", api5+"/tasks/templates", tok, nil))); !strings.Contains(raw, `"needsConnector":true`) || !strings.Contains(raw, `"needsConnector":false`) {
		t.Fatalf("响应应带 needsConnector: %s", raw)
	}
	if c, _ := e.call("GET", api5+"/tasks/templates", "", nil); c != 401 {
		t.Fatal("模板也需要登录")
	}

	// ---- 校验 ----
	long := strings.Repeat("字", maxTaskPrompt+1)
	bad := []map[string]any{
		{"prompt": "p", "model": "demo", "schedule": daily},                                                                                 // 缺名称
		{"name": "n", "model": "demo", "schedule": daily},                                                                                   // 缺提示词
		{"name": "n", "prompt": long, "model": "demo", "schedule": daily},                                                                   // 提示词过长
		{"name": "n", "prompt": "p", "model": "nope", "schedule": daily},                                                                    // 模型不存在
		{"name": "n", "prompt": "p", "model": "demo", "schedule": daily, "tools": []string{"sandbox"}},                                      // 工具不允许
		{"name": "n", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "monthly", "time": "08:00"}},                       // kind 非法
		{"name": "n", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "8:00"}},                          // time 非法
		{"name": "n", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "08:00", "tz": "Mars/Base"}},      // tz 非法
		{"name": "n", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "weekly", "time": "08:00", "tz": "UTC"}},           // weekly 缺 dow
		{"name": "n", "prompt": "p", "model": "demo", "schedule": map[string]any{"kind": "weekly", "time": "08:00", "dow": 9, "tz": "UTC"}}, // dow 越界
		{"name": "n", "prompt": "p", "model": "demo"},                                                                                       // 缺 schedule
	}
	for i, body := range bad {
		if c, b := create(tok, body); c != 400 {
			t.Errorf("非法请求 #%d 应 400，得到 %d %s", i, c, b)
		}
	}
	if c, _ := e.call("POST", api5+"/tasks", tok, "not json"); c != 400 {
		t.Fatal("非法 JSON 应 400")
	}
	// 模型不在套餐内 → 403
	ctxdb := e.s.DB
	_, _ = ctxdb.Exec(ctx, `INSERT INTO plans (name, allowed_models) VALUES ('other', ARRAY['think'])`)
	_, _ = ctxdb.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) SELECT $1, id, now()+interval '1 day' FROM plans WHERE name='other'`, me.ID)
	if c, b := create(tok, map[string]any{"name": "n", "prompt": "p", "model": "demo", "schedule": daily}); c != 403 || jsonOf[apiError](b).Code != "model.not_in_plan" {
		t.Fatalf("模型不在套餐内应 403: %d %s", c, b)
	}
	_, _ = ctxdb.Exec(ctx, `DELETE FROM subscriptions`)

	// ---- 创建 ----
	before := time.Now()
	code, b := create(tok, map[string]any{"name": "晨报", "prompt": "please search cats", "model": "demo", "schedule": map[string]any{"kind": "daily", "time": "08:00"}, "tools": []string{"web_search", "web_search"}})
	if code != 201 {
		t.Fatalf("创建: %d %s", code, b)
	}
	task := jsonOf[taskT](b)
	if task.ID == "" || !task.Enabled || task.LastRunAt != nil || task.LastStatus != nil || strings.Join(task.Tools, ",") != "web_search" ||
		task.Schedule.Tz != "UTC" || task.NextRunAt == nil || !task.NextRunAt.After(before) || task.NextRunAt.After(before.Add(25*time.Hour)) {
		t.Fatalf("任务字段不对: %+v", task)
	}
	for _, key := range []string{`"id"`, `"name"`, `"prompt"`, `"model"`, `"schedule"`, `"tools"`, `"enabled"`, `"lastRunAt":null`, `"nextRunAt"`, `"lastStatus":null`} {
		if !strings.Contains(string(b), key) {
			t.Fatalf("响应缺少 %s: %s", key, b)
		}
	}
	var orgID string
	_ = ctxdb.QueryRow(ctx, `SELECT org_id FROM scheduled_tasks WHERE id=$1`, task.ID).Scan(&orgID)
	if orgID != me.OrgID {
		t.Fatalf("应按活跃组织记录 org_id: %s != %s", orgID, me.OrgID)
	}
	off := jsonOf[taskT](mustBody(create(tok, map[string]any{"name": "停用的", "prompt": "p", "model": "demo", "schedule": daily, "enabled": false})))
	if off.Enabled || off.NextRunAt != nil || off.Tools == nil {
		t.Fatalf("停用的任务不应有 nextRunAt，tools 应为 []: %+v", off)
	}

	// ---- 隔离 ----
	if l := list(tokB); len(l) != 0 {
		t.Fatalf("其他用户不应看到任务: %+v", l)
	}
	for _, req := range [][2]string{{"PATCH", "/tasks/" + task.ID}, {"POST", "/tasks/" + task.ID + "/run"}, {"GET", "/tasks/" + task.ID + "/runs"}} {
		if c, _ := e.call(req[0], api5+req[1], tokB, map[string]any{"name": "x"}); c != 404 {
			t.Errorf("%s %s 对他人的任务应 404，得到 %d", req[0], req[1], c)
		}
	}
	e.call("DELETE", api5+"/tasks/"+task.ID, tokB, nil)
	if len(list(tok)) != 2 {
		t.Fatal("他人的删除请求不应生效")
	}

	// ---- 更新 ----
	c, b := e.call("PATCH", api5+"/tasks/"+task.ID, tok, map[string]any{"name": "新晨报"})
	up := jsonOf[taskT](b)
	if c != 200 || up.Name != "新晨报" || up.Prompt != task.Prompt || up.Schedule.Time != "08:00" {
		t.Fatalf("局部更新: %d %s", c, b)
	}
	up = jsonOf[taskT](mustBody(e.call("PATCH", api5+"/tasks/"+task.ID, tok, map[string]any{"schedule": map[string]any{"kind": "hourly", "time": "00:30", "tz": "UTC"}})))
	if up.NextRunAt == nil || up.NextRunAt.Minute() != 30 || up.NextRunAt.Sub(before) > 61*time.Minute {
		t.Fatalf("改计划应重算 nextRunAt: %+v", up)
	}
	up = jsonOf[taskT](mustBody(e.call("PATCH", api5+"/tasks/"+task.ID, tok, map[string]any{"enabled": false})))
	if up.Enabled || up.NextRunAt != nil {
		t.Fatalf("停用后 nextRunAt 应为空: %+v", up)
	}
	up = jsonOf[taskT](mustBody(e.call("PATCH", api5+"/tasks/"+task.ID, tok, map[string]any{"enabled": true})))
	if !up.Enabled || up.NextRunAt == nil || !up.NextRunAt.After(before) {
		t.Fatalf("启用后应重算 nextRunAt: %+v", up)
	}
	for _, body := range []map[string]any{{"name": ""}, {"prompt": long}, {"model": "nope"}, {"tools": []string{"x"}}, {"schedule": map[string]any{"kind": "daily", "time": "99:00"}}} {
		if c, _ := e.call("PATCH", api5+"/tasks/"+task.ID, tok, body); c != 400 {
			t.Errorf("非法更新 %v 应 400，得到 %d", body, c)
		}
	}
	if c, _ := e.call("PATCH", api5+"/tasks/00000000-0000-0000-0000-000000000000", tok, map[string]any{"name": "x"}); c != 404 {
		t.Fatal("不存在的任务应 404")
	}
	e.call("PATCH", api5+"/tasks/"+task.ID, tok, map[string]any{"schedule": daily}) // 恢复为每日

	// ---- 上限 20 ----
	for i := len(list(tok)); i < maxTasksPerUser; i++ {
		if c, b := create(tok, map[string]any{"name": fmt.Sprintf("t%d", i), "prompt": "p", "model": "demo", "schedule": daily}); c != 201 {
			t.Fatalf("创建 #%d: %d %s", i, c, b)
		}
	}
	if c, b := create(tok, map[string]any{"name": "overflow", "prompt": "p", "model": "demo", "schedule": daily}); c != 400 || jsonOf[apiError](b).Code != "task.limit_reached" {
		t.Fatalf("第 21 个应被拒绝: %d %s", c, b)
	}
	if c, _ := create(tokB, map[string]any{"name": "b1", "prompt": "p", "model": "demo", "schedule": daily}); c != 201 {
		t.Fatal("上限按用户计，其他用户不受影响")
	}
	for _, x := range list(tok) {
		if x.ID != task.ID {
			if c, _ := e.call("DELETE", api5+"/tasks/"+x.ID, tok, nil); c != 204 {
				t.Fatalf("删除: %d", c)
			}
		}
	}
	if l := list(tok); len(l) != 1 {
		t.Fatalf("应只剩 1 个任务: %d", len(l))
	}

	// ---- 立即运行 ----
	nextBefore := getTask(task.ID).NextRunAt
	code, b = e.call("POST", api5+"/tasks/"+task.ID+"/run", tok, nil)
	runID := jsonOf[struct{ RunID string }](b).RunID
	if code != 202 || runID == "" {
		t.Fatalf("立即运行: %d %s", code, b)
	}
	wait()
	rs := runs(tok, task.ID)
	if len(rs) != 1 || rs[0].ID != runID || rs[0].Status != "ok" || rs[0].ChatID == nil || rs[0].FinishedAt == nil || rs[0].Error != "" {
		t.Fatalf("运行记录: %+v", rs)
	}
	chat := jsonOf[struct {
		Title    string
		Messages []struct {
			Role    string
			Model   string
			Status  string
			Content struct {
				Text      string
				Citations []struct{ URL string }
			}
		}
	}](mustBody(e.call("GET", api5+"/chats/"+*rs[0].ChatID, tok, nil)))
	if chat.Title != "新晨报" || len(chat.Messages) != 2 || chat.Messages[0].Content.Text != "please search cats" ||
		chat.Messages[1].Status != "done" || !strings.Contains(chat.Messages[1].Content.Text, "根据结果 [1]") || len(chat.Messages[1].Content.Citations) != 1 {
		t.Fatalf("任务对话不对: %+v", chat)
	}
	var chatOrg string
	_ = ctxdb.QueryRow(ctx, `SELECT org_id FROM chats WHERE id=$1`, *rs[0].ChatID).Scan(&chatOrg)
	if chatOrg != me.OrgID {
		t.Fatal("对话应记在任务的组织下")
	}
	if !strings.Contains(string(mustBody(e.call("GET", api5+"/chats", tok, nil))), *rs[0].ChatID) {
		t.Fatal("任务产生的对话应出现在对话列表中")
	}
	got := getTask(task.ID)
	if got.LastStatus == nil || *got.LastStatus != "ok" || got.LastRunAt == nil || !got.NextRunAt.Equal(*nextBefore) {
		t.Fatalf("手动运行应更新 lastRunAt/lastStatus 且不改 nextRunAt: %+v", got)
	}
	var usage int
	_ = ctxdb.QueryRow(ctx, `SELECT count(*) FROM usage_records WHERE chat_id=$1`, *rs[0].ChatID).Scan(&usage)
	if usage != 1 {
		t.Fatalf("应记录用量: %d", usage)
	}
	// 同一任务正在运行时不能再触发
	_, _ = ctxdb.Exec(ctx, `INSERT INTO scheduled_runs (task_id) VALUES ($1)`, task.ID)
	if c, b := e.call("POST", api5+"/tasks/"+task.ID+"/run", tok, nil); c != 409 {
		t.Fatalf("运行中应 409: %d %s", c, b)
	}

	// ---- 到点自动运行 ----
	// 仍有一条 running 的记录：到点时跳过本次但推进 next_run_at
	_, _ = ctxdb.Exec(ctx, `UPDATE scheduled_tasks SET next_run_at = now() - interval '1 minute' WHERE id=$1`, task.ID)
	if n := e.s.runDueTasks(ctx); n != 0 {
		t.Fatalf("上次未结束时应跳过，得到 %d", n)
	}
	var future bool
	_ = ctxdb.QueryRow(ctx, `SELECT next_run_at > now() FROM scheduled_tasks WHERE id=$1`, task.ID).Scan(&future)
	if !future {
		t.Fatal("跳过时也要推进 next_run_at")
	}
	_, _ = ctxdb.Exec(ctx, `DELETE FROM scheduled_runs WHERE status='running'`)
	_, _ = ctxdb.Exec(ctx, `UPDATE scheduled_tasks SET next_run_at = now() - interval '1 minute' WHERE id=$1`, task.ID)
	if n := e.s.runDueTasks(ctx); n != 1 {
		t.Fatalf("到点的任务应被认领: %d", n)
	}
	if n := e.s.runDueTasks(ctx); n != 0 {
		t.Fatalf("已认领的任务不应被重复认领: %d", n)
	}
	wait()
	rs = runs(tok, task.ID)
	if len(rs) != 2 || rs[0].Status != "ok" {
		t.Fatalf("自动运行记录: %+v", rs)
	}
	got = getTask(task.ID)
	if !got.NextRunAt.After(time.Now()) || got.LastStatus == nil || *got.LastStatus != "ok" {
		t.Fatalf("next_run_at 应已推进到未来: %+v", got)
	}
	// 停用的任务即使 next_run_at 已过也不运行
	_, _ = ctxdb.Exec(ctx, `UPDATE scheduled_tasks SET enabled=false, next_run_at = now() - interval '1 minute' WHERE id=$1`, task.ID)
	if n := e.s.runDueTasks(ctx); n != 0 {
		t.Fatalf("停用的任务不应运行: %d", n)
	}
	e.call("PATCH", api5+"/tasks/"+task.ID, tok, map[string]any{"enabled": true})

	// ---- 失败场景 ----
	runNow := func(id string) runT {
		c, b := e.call("POST", api5+"/tasks/"+id+"/run", tok, nil)
		if c != 202 {
			t.Fatalf("run: %d %s", c, b)
		}
		wait()
		return runs(tok, id)[0]
	}
	chatsBefore := len(jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/chats", tok, nil))).Data)
	_, _ = ctxdb.Exec(ctx, `UPDATE models SET price_input_per_m=1, price_output_per_m=1`)
	r := runNow(task.ID)
	if r.Status != "error" || !strings.Contains(r.Error, "余额不足") || r.ChatID != nil {
		t.Fatalf("余额不足应记为 error: %+v", r)
	}
	if got := getTask(task.ID); got.LastStatus == nil || *got.LastStatus != "error" {
		t.Fatalf("last_status 应为 error: %+v", got)
	}
	if n := len(jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/chats", tok, nil))).Data); n != chatsBefore {
		t.Fatalf("失败不应留下空对话: %d → %d", chatsBefore, n)
	}
	_, _ = ctxdb.Exec(ctx, `UPDATE models SET price_input_per_m=0, price_output_per_m=0`)
	_, _ = ctxdb.Exec(ctx, `UPDATE models SET enabled=false WHERE slug='demo'`)
	if r := runNow(task.ID); r.Status != "error" || !strings.Contains(r.Error, "不可用") {
		t.Fatalf("模型不可用应记为 error: %+v", r)
	}
	_, _ = ctxdb.Exec(ctx, `UPDATE models SET enabled=true WHERE slug='demo'`)
	// 限频
	_, _ = ctxdb.Exec(ctx, `INSERT INTO plans (name, rate_limit_rpm) VALUES ('rpm1', 1)`)
	_, _ = ctxdb.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) SELECT $1, id, now()+interval '1 day' FROM plans WHERE name='rpm1'`, me.ID)
	if r := runNow(task.ID); r.Status != "ok" {
		t.Fatalf("第一次应成功: %+v", r)
	}
	if r := runNow(task.ID); r.Status != "error" || !strings.Contains(r.Error, "频繁") {
		t.Fatalf("限频应记为 error: %+v", r)
	}
	_, _ = ctxdb.Exec(ctx, `DELETE FROM subscriptions`)
	// 账号被停用
	bt := list(tokB)[0]
	_, _ = ctxdb.Exec(ctx, `UPDATE users SET status='disabled' WHERE id=$1`, meB.ID)
	_, _ = ctxdb.Exec(ctx, `UPDATE scheduled_tasks SET next_run_at = now() - interval '1 minute' WHERE id=$1`, bt.ID)
	if n := e.s.runDueTasks(ctx); n != 1 {
		t.Fatalf("到点: %d", n)
	}
	wait()
	var st, msg string
	_ = ctxdb.QueryRow(ctx, `SELECT status, error FROM scheduled_runs WHERE task_id=$1`, bt.ID).Scan(&st, &msg)
	if st != "error" || !strings.Contains(msg, "账号不可用") {
		t.Fatalf("停用账号的任务应记为 error: %s %s", st, msg)
	}

	// ---- 后台运行的工具限制 ----
	mcpSrv := fakeMCP(t)
	defer mcpSrv.Close()
	code, b = e.call("POST", api5+"/mcp", tok, map[string]any{"name": "demo", "url": mcpSrv.URL, "headers": map[string]string{"Authorization": "Bearer mcp-secret"}})
	if code != 201 {
		t.Fatalf("安装 MCP: %d %s", code, b)
	}
	mcpID := jsonOf[struct{ ID string }](b).ID
	claims := &auth.Claims{UserID: me.ID, OrgID: me.OrgID}
	gen := func(background bool, text string) {
		chatID := newChat5(e, tok)
		_, fail := e.s.generate(ctx, genReq{Claims: claims, ChatID: chatID, Background: background,
			In: sendReq{Text: text, Model: "demo", Tools: []string{"web_search", "sandbox"}, MCPIDs: []string{mcpID}, Desktop: background}}, // 前台不带本机证明的 desktop:true 会被 403（remote.not_allowed）
			func() emitter { return discardSink{} })
		if fail != nil {
			t.Fatalf("generate: %+v", fail)
		}
	}
	e.call("PATCH", api5+"/mcp/"+mcpID, tok, map[string]any{"toolPolicies": map[string]string{"echo": "allow"}}) // allow 的无需确认；danger 缺省为 ask
	gen(false, "hello remember")
	fg := toolNames(e.last())
	if !contains(fg, "mcp__demo__echo") || !contains(fg, "mcp__demo__danger") || !contains(fg, "memory_save") || !contains(fg, "web_search") {
		t.Fatalf("前台应有 MCP 与记忆工具: %v", fg)
	}
	gen(true, "hello remember")
	bg := toolNames(e.last())
	if contains(bg, "mcp__demo__danger") || contains(bg, "memory_save") || !contains(bg, "web_search") {
		t.Fatalf("后台不应提供需要确认的工具与记忆写入: %v", bg)
	}
	for _, n := range bg {
		if strings.HasPrefix(n, "local__") || n == "code_run" || n == "sandbox_exec" {
			t.Fatalf("后台不应提供本机/沙箱工具: %v", bg)
		}
	}
	if !contains(bg, "mcp__demo__echo") { // 策略为 allow 的工具无需确认，后台可用
		t.Fatalf("无需确认的 MCP 工具后台可以使用: %v", bg)
	}

	// ---- 重启中断 ----
	_, _ = ctxdb.Exec(ctx, `INSERT INTO scheduled_runs (task_id) VALUES ($1)`, task.ID)
	e.s.failInterruptedRuns(ctx)
	rs = runs(tok, task.ID)
	if rs[0].Status != "error" || rs[0].Error != "服务重启中断" || rs[0].FinishedAt == nil {
		t.Fatalf("重启后遗留的 running 应标为 error: %+v", rs[0])
	}
	if got := getTask(task.ID); got.LastStatus == nil || *got.LastStatus != "error" {
		t.Fatalf("任务 last_status: %+v", got)
	}

	// ---- 全局并发上限 ----
	if cap(e.s.taskSem) != 3 {
		t.Fatalf("并发上限应为 3，得到 %d", cap(e.s.taskSem))
	}
	for i := 0; i < 3; i++ {
		e.s.taskSem <- struct{}{}
	}
	var rid string
	_ = ctxdb.QueryRow(ctx, `INSERT INTO scheduled_runs (task_id) VALUES ($1) RETURNING id`, task.ID).Scan(&rid)
	e.s.launchRun(ctx, task.ID, rid)
	time.Sleep(300 * time.Millisecond)
	_ = ctxdb.QueryRow(ctx, `SELECT status FROM scheduled_runs WHERE id=$1`, rid).Scan(&st)
	if st != "running" {
		t.Fatalf("名额占满时应排队等待，状态 %s", st)
	}
	<-e.s.taskSem
	wait()
	_ = ctxdb.QueryRow(ctx, `SELECT status FROM scheduled_runs WHERE id=$1`, rid).Scan(&st)
	if st != "ok" {
		t.Fatalf("释放名额后应运行完成，状态 %s", st)
	}
	<-e.s.taskSem
	<-e.s.taskSem

	// ---- 删除与审计 ----
	if c, _ := e.call("DELETE", api5+"/tasks/"+task.ID, tok, nil); c != 204 {
		t.Fatal("删除应 204")
	}
	if c, _ := e.call("DELETE", api5+"/tasks/"+task.ID, tok, nil); c != 204 {
		t.Fatal("重复删除也应 204")
	}
	var nruns int
	_ = ctxdb.QueryRow(ctx, `SELECT count(*) FROM scheduled_runs WHERE task_id=$1`, task.ID).Scan(&nruns)
	if nruns != 0 {
		t.Fatal("删除任务应级联删除运行记录")
	}
	for _, action := range []string{"task.create", "task.update", "task.run", "task.delete"} {
		var n int
		_ = ctxdb.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action=$1 AND target_type='task'`, action).Scan(&n)
		if n == 0 {
			t.Errorf("缺少审计 %s", action)
		}
	}
}

// useFakePages 让 web_fetch 通过注入的网络环境以“公网域名”访问本地页面服务器，返回该域名的基础地址。
func useFakePages(t *testing.T, pages *httptest.Server) string {
	useFetchTestNet(t, pages)
	return pubURL(pages, "")
}
