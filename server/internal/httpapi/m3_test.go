package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/db"
)

type env struct {
	t        *testing.T
	s        *Server
	srv      *httptest.Server
	mu       sync.Mutex
	lastBody map[string]any
	reqs     int            // 收到的对话请求数（流式）
	audio    map[string]any // 最近一次 /audio/transcriptions 收到的内容
	gate     chan struct{}  // 非 nil 时，用户消息含 blocktask 的请求会一直等到它被关闭
	hook     func(w http.ResponseWriter, r *http.Request, body map[string]any) bool // 非 nil 时先于默认逻辑处理对话请求；返回 true 表示已处理
}

func (e *env) last() map[string]any {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.lastBody
}

func (e *env) call(method, path, token string, body any) (int, []byte) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	return e.raw(method, path, token, rd, "application/json")
}

func (e *env) raw(method, path, token string, rd io.Reader, ct string) (int, []byte) {
	req, _ := http.NewRequest(method, e.srv.URL+path, rd)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Content-Type", ct)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

func (e *env) upload(path, token, name, mime string, data []byte) (int, []byte) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := make(map[string][]string)
	h["Content-Disposition"] = []string{fmt.Sprintf(`form-data; name="file"; filename="%s"`, name)}
	h["Content-Type"] = []string{mime}
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(data)
	mw.Close()
	return e.raw("POST", path, token, &buf, mw.FormDataContentType())
}

func jsonOf[T any](b []byte) T {
	var v T
	_ = json.Unmarshal(b, &v)
	return v
}

func newEnv(t *testing.T) (*env, string) {
	url := os.Getenv("LUNARIS_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("未设置 LUNARIS_TEST_DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := db.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err := db.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	_, _ = pool.Exec(ctx, `TRUNCATE support_email_webhook_events, support_messages, support_tickets, hosted_site_shares, hosted_sites, site_nodes, server_instances, operator_actions, operator_runs, org_order_grants, generation_shares, generation_outputs, generations, route_group_bindings, route_group_members, route_groups, invitations, audit_logs, usage_records, redemptions, redeem_codes, redeem_batches, credit_ledger, credit_accounts, subscriptions, plans,
		skill_installs, skills, mcp_installs, sandboxes, sandbox_nodes, api_keys, files, memories, assistants, projects, search_providers, messages, chats, models, channels, settings, user_sessions, org_members, users CASCADE`)
	_, _ = pool.Exec(ctx, `DELETE FROM organizations`)
	invalidatePriceTable() // 官方价格表的进程内缓存随 settings 一起清掉
	// 视频生成总开关默认关闭；多数测试需要它开着，专门的“关闭”用例（video_switch_test.go）自己改回去
	_, _ = pool.Exec(ctx, `INSERT INTO settings (key,value) VALUES ('video_generation', '{"enabled": true}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)

	e := &env{t: t}
	up := httptest.NewServer(http.HandlerFunc(e.fakeUpstream))
	t.Cleanup(up.Close)
	vault, _ := auth.NewVault(strings.Repeat("ab", 32))
	s, h, _ := buildServer(Deps{Version: "t", DB: pool, Signer: auth.NewSigner([]byte(strings.Repeat("s", 32))), Vault: vault, AllowPrivateNet: true})
	e.s = s
	e.srv = httptest.NewServer(h)
	t.Cleanup(e.srv.Close)
	return e, up.URL
}

// cacheUsage：带缓存字段的用量（1000 输入，其中 600 命中缓存、100 写入缓存；100 输出）。
var cacheUsage = map[string]any{"prompt_tokens": 1000, "completion_tokens": 100, "prompt_tokens_details": map[string]any{"cached_tokens": 600}, "cache_creation_input_tokens": 100}

func (e *env) fakeUpstream(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
		e.fakeTranscribe(w, r)
		return
	}
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)
	e.mu.Lock()
	e.lastBody = body
	hook := e.hook
	e.mu.Unlock()
	if hook != nil && hook(w, r, body) {
		return
	}
	hasTool := func(name string) bool {
		ts, _ := body["tools"].([]any)
		for _, t := range ts {
			if f, _ := t.(map[string]any)["function"].(map[string]any); f != nil && f["name"] == name {
				return true
			}
		}
		return false
	}
	lastUser, hasToolMsg, lastTool, nTool, hasPre := "", false, "", 0, false
	for _, m := range body["messages"].([]any) {
		mm := m.(map[string]any)
		if c, _ := mm["content"].(string); mm["role"] == "system" && strings.Contains(c, "服务端联网搜索结果") {
			hasPre = true // 服务端预搜索已把结果放进系统提示
		}
		if mm["role"] == "tool" {
			nTool++
			hasToolMsg = true
			lastTool, _ = mm["content"].(string)
		}
		if mm["role"] == "user" {
			nTool, hasToolMsg, lastTool = 0, false, "" // 只看最后一条用户消息之后的 tool 结果（历史里会回放上一轮的工具调用）
			switch c := mm["content"].(type) {
			case string:
				lastUser = c
			case []any:
				lastUser = c[0].(map[string]any)["text"].(string)
			}
		}
	}
	if stream, _ := body["stream"].(bool); !stream {
		usage := map[string]any{"prompt_tokens": 3, "completion_tokens": 2}
		if strings.Contains(lastUser, "cachecase") {
			usage = cacheUsage
		}
		writeJSON(w, 200, map[string]any{"model": "up", "choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "pong"}}}, "usage": usage})
		return
	}
	e.mu.Lock()
	e.reqs++
	e.mu.Unlock()
	pageURL := regexp.MustCompile(`https?://\S+`).FindString(lastUser)
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
	call := func(name, a1, a2 string) {
		send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"%s","arguments":%q}}]}}]}`, name, a1))
		send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":%q}}]}}]}`, a2))
		send(`{"choices":[],"usage":{"prompt_tokens":4,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
	if strings.Contains(lastUser, "blocktask") {
		e.mu.Lock()
		g := e.gate
		e.mu.Unlock()
		if g != nil {
			select {
			case <-g:
			case <-r.Context().Done():
				return
			}
		}
	}
	switch {
	case !hasToolMsg && hasTool("spawn_thread") && strings.Contains(lastUser, "spawnit"):
		call("spawn_thread", `{"title":"子任务",`, `"task":"blocktask 调研一下"}`)
	case !hasToolMsg && hasTool("list_threads") && strings.Contains(lastUser, "listit"):
		call("list_threads", `{`, `}`)
	case !hasToolMsg && hasTool("thread_result") && strings.Contains(lastUser, "resultit"):
		call("thread_result", `{"threadId":"`, regexp.MustCompile(`[0-9a-f-]{36}`).FindString(lastUser)+`"}`)
	case !hasToolMsg && hasTool("request_decision") && strings.Contains(lastUser, "decideit"):
		call("request_decision", `{"question":"用A还是B?",`, `"options":["A","B"]}`)
	case !hasToolMsg && hasTool("save_to_library") && strings.Contains(lastUser, "savefirst"):
		call("save_to_library", `{"path":"notes/a.md",`, `"content":"v1"}`)
	case !hasToolMsg && hasTool("save_to_library") && strings.Contains(lastUser, "savesecond"):
		call("save_to_library", `{"path":"notes/a.md",`, `"content":"v2"}`)
	case !hasToolMsg && hasTool("save_to_library") && strings.Contains(lastUser, "savebad"):
		call("save_to_library", `{"path":"../x.md",`, `"content":"evil"}`)
	case strings.Contains(lastUser, "cachecase"):
		send(`{"choices":[{"delta":{"content":"ok"}}]}`)
		ub, _ := json.Marshal(map[string]any{"choices": []any{}, "usage": cacheUsage})
		send(string(ub))
		fmt.Fprint(w, "data: [DONE]\n\n")
	case strings.Contains(lastUser, "makeart"):
		send(`{"choices":[{"delta":{"content":"<artifact identifier=\"a1\" type=\"html\" title=\"Demo/Page\">hello</artifact>"}}]}`)
		send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	case strings.Contains(lastUser, "fetchloop") && hasTool("web_fetch"): // 一直抓取网页，直到不再提供工具
		call("web_fetch", `{"url":"`, pageURL+`"}`)
	case strings.Contains(lastUser, "loop") && hasTool("web_search"): // 一直调用工具，直到不再提供工具
		call("web_search", `{"que`, `ry":"cats"}`)
	case strings.Contains(lastUser, "research") && hasTool("web_search") && nTool == 0:
		call("web_search", `{"que`, `ry":"cats"}`)
	case strings.Contains(lastUser, "research") && hasTool("web_fetch") && nTool == 1:
		call("web_fetch", `{"url":"`, pageURL+`"}`)
	case strings.Contains(lastUser, "research") && nTool >= 2:
		send(`{"choices":[{"delta":{"content":"REPORT [1][2]"}}]}`)
		send(`{"choices":[],"usage":{"prompt_tokens":6,"completion_tokens":3}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	case !hasToolMsg && hasTool("web_fetch") && strings.Contains(lastUser, "fetch page"):
		call("web_fetch", `{"url":"`, pageURL+`"}`)
	case !hasToolMsg && !hasPre && hasTool("web_search") && strings.Contains(lastUser, "search"):
		call("web_search", `{"que`, `ry":"cats"}`)
	case !hasToolMsg && strings.Contains(lastUser, "claimit"): // 声称查过却没调用工具
		send(`{"choices":[{"delta":{"content":"我查了一下，结果如下。"}}]}`)
		send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	case hasPre && !hasToolMsg:
		send(`{"choices":[{"delta":{"content":"PRE 根据结果 [1]。"}}]}`)
		send(`{"choices":[],"usage":{"prompt_tokens":6,"completion_tokens":3}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	case !hasToolMsg && hasTool("memory_save") && strings.Contains(lastUser, "remember"):
		call("memory_save", `{"content":"Us`, `er likes tea"}`)
	case !hasToolMsg && hasTool("mcp__demo__echo") && strings.Contains(lastUser, "use mcp"):
		call("mcp__demo__echo", `{"ms`, `g":"hi"}`)
	case !hasToolMsg && hasTool("sandbox_export_file") && strings.Contains(lastUser, "export page"):
		call("sandbox_export_file", `{"path":"out/page.html",`, `"as":"artifact"}`)
	case !hasToolMsg && hasTool("sandbox_export_file") && strings.Contains(lastUser, "export it"):
		call("sandbox_export_file", `{"path":"out/report.txt",`, `"name":"报告.txt"}`)
	case !hasToolMsg && hasTool("code_run") && strings.Contains(lastUser, "run code"):
		call("code_run", `{"language":"python",`, `"code":"print(42)"}`)
	case !hasToolMsg && hasTool("local__fs_read") && strings.Contains(lastUser, "use desktop"):
		call("local__fs_read", `{"pa`, `th":"C:/a.txt"}`)
	case !hasToolMsg && hasTool("load_skill") && strings.Contains(lastUser, "use skill"):
		call("load_skill", `{"na`, `me":"pdf-helper"}`)
	case hasToolMsg:
		send(fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, "TOOLRESULT:"+lastTool+" 根据结果 [1]。"))
		send(`{"choices":[],"usage":{"prompt_tokens":6,"completion_tokens":3}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	default:
		send(`{"choices":[{"delta":{"content":"ok"}}]}`)
		send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
	}
}

// fakeTranscribe 模拟 /audio/transcriptions：校验密钥，记录收到的字段，内容为 bad 时返回 500。
func (e *env) fakeTranscribe(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer sk" {
		http.Error(w, "bad key", 401)
		return
	}
	if err := r.ParseMultipartForm(32 << 20); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	f, hdr, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "no file", 400)
		return
	}
	data, _ := io.ReadAll(f)
	e.mu.Lock()
	e.audio = map[string]any{"model": r.FormValue("model"), "language": r.FormValue("language"), "filename": hdr.Filename, "size": len(data)}
	e.mu.Unlock()
	if string(data) == "bad" {
		http.Error(w, "boom", 500)
		return
	}
	writeJSON(w, 200, map[string]string{"text": " 你好，世界 "})
}

func systemOf(body map[string]any) string {
	for _, m := range body["messages"].([]any) {
		if mm := m.(map[string]any); mm["role"] == "system" {
			return mm["content"].(string)
		}
	}
	return ""
}

func TestM3Features(t *testing.T) {
	e, upstream := newEnv(t)
	api := "/api/v1"

	// 管理员 + 渠道 + 模型
	code, b := e.call("POST", api+"/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register %d %s", code, b)
	}
	tok := jsonOf[tokenPair](b).AccessToken
	ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/platform/channels", tok, map[string]any{"name": "t", "baseUrl": upstream, "keys": []string{"sk"}})))
	e.call("POST", api+"/platform/models", tok, map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})

	send := func(chatID string, body map[string]any) (int, string) {
		c, b := e.call("POST", api+"/chats/"+chatID+"/messages", tok, body)
		return c, string(b)
	}
	newChat := func(body map[string]any) string {
		return jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/chats", tok, body))).ID
	}

	// ---- 联网搜索：先没有服务时工具不可用 ----
	chat := newChat(map[string]any{})
	if _, s := send(chat, map[string]any{"text": "please search cats", "model": "demo", "tools": []string{"web_search"}}); strings.Contains(s, "tool.call") {
		t.Fatalf("没有搜索服务时不应提供 web_search:\n%s", s)
	}
	tav := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tvly-key" {
			http.Error(w, "bad", 401)
			return
		}
		writeJSON(w, 200, map[string]any{"results": []any{map[string]any{"title": "Cats", "url": "https://example.com/cats", "content": "Cats are animals"}}})
	}))
	defer tav.Close()
	if code, b = e.call("POST", api+"/platform/search-providers", tok, map[string]any{"type": "tavily", "baseUrl": tav.URL, "keys": []string{"tvly-key"}, "dailyLimit": 5}); code != 201 {
		t.Fatalf("搜索服务: %d %s", code, b)
	}
	if bytes.Contains(mustBody(e.call("GET", api+"/platform/search-providers", tok, nil)), []byte("tvly-key")) {
		t.Fatal("搜索服务列表泄露 Key")
	}
	chat = newChat(map[string]any{})
	code, s := send(chat, map[string]any{"text": "please search cats", "model": "demo", "tools": []string{"web_search"}})
	for _, want := range []string{"event: tool.call", `"name":"web_search"`, "event: tool.result", "找到 1 条结果", "event: citation", "example.com/cats", "根据结果 [1]"} {
		if !strings.Contains(s, want) {
			t.Fatalf("搜索流程缺少 %q (code %d):\n%s", want, code, s)
		}
	}
	got := jsonOf[struct {
		Messages []struct {
			Role    string
			Content struct {
				Text      string
				Citations []struct{ URL string }
				Steps     []struct{ Name string }
			}
		}
	}](mustBody(e.call("GET", api+"/chats/"+chat, tok, nil)))
	last := got.Messages[len(got.Messages)-1]
	if len(last.Content.Citations) != 1 || len(last.Content.Steps) != 1 || !strings.Contains(last.Content.Text, "[1]") {
		t.Fatalf("消息未保存引用/步骤: %+v", last)
	}
	// 服务端预搜索已先于模型完成，只有一轮模型调用：6 输入，3 输出
	if !strings.Contains(s, `"inputTokens":6`) || !strings.Contains(s, `"outputTokens":3`) {
		t.Fatalf("多轮用量应累计:\n%s", s)
	}

	// ---- 记忆 ----
	chat = newChat(map[string]any{})
	_, s = send(chat, map[string]any{"text": "please remember my taste", "model": "demo"})
	if !strings.Contains(s, "memory_save") {
		t.Fatalf("应调用 memory_save:\n%s", s)
	}
	mem := jsonOf[struct {
		Data    []struct{ ID, Content string }
		Enabled bool
	}](mustBody(e.call("GET", api+"/memories", tok, nil)))
	if len(mem.Data) != 1 || mem.Data[0].Content != "User likes tea" || !mem.Enabled {
		t.Fatalf("记忆未保存: %+v", mem)
	}
	chat2 := newChat(map[string]any{})
	send(chat2, map[string]any{"text": "hello", "model": "demo"})
	if !strings.Contains(systemOf(e.last()), "User likes tea") {
		t.Fatalf("记忆未注入系统提示: %q", systemOf(e.last()))
	}
	// 临时对话不读写记忆
	tmp := newChat(map[string]any{"isTemporary": true})
	send(tmp, map[string]any{"text": "hello", "model": "demo", "search": "off"})
	if strings.Contains(systemOf(e.last()), "User likes tea") || strings.Join(toolNames(e.last()), ",") != "web_fetch" {
		t.Fatalf("临时对话不应带记忆，工具只有 web_fetch: %v", e.last())
	}
	// 关闭记忆
	e.call("PUT", api+"/me/preferences", tok, map[string]any{"memory": false})
	send(newChat(map[string]any{}), map[string]any{"text": "hello", "model": "demo", "search": "off"})
	if strings.Contains(systemOf(e.last()), "User likes tea") || contains(toolNames(e.last()), "memory_save") || contains(toolNames(e.last()), "web_search") {
		t.Fatalf("关闭记忆后不应注入记忆或 memory_save: %v", e.last())
	}
	e.call("PUT", api+"/me/preferences", tok, map[string]any{"memory": true})
	if c, _ := e.call("DELETE", api+"/memories/"+mem.Data[0].ID, tok, nil); c != 204 {
		t.Fatalf("删除记忆 %d", c)
	}

	// ---- 项目：指令 + 文本资料 ----
	proj := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/projects", tok, map[string]any{"name": "P", "instructions": "只用中文回答"})))
	if c, b := e.upload(api+"/projects/"+proj.ID+"/files", tok, "notes.md", "text/markdown", []byte("# 资料\n项目代号是 Zeta")); c != 201 {
		t.Fatalf("上传项目文件 %d %s", c, b)
	}
	pc := newChat(map[string]any{"projectId": proj.ID})
	send(pc, map[string]any{"text": "hi", "model": "demo"})
	sys := systemOf(e.last())
	if !strings.Contains(sys, "只用中文回答") || !strings.Contains(sys, "项目代号是 Zeta") {
		t.Fatalf("项目指令或资料未注入: %q", sys)
	}
	// 别人的项目不能用
	e.call("PUT", api+"/platform/settings/registration", tok, "open")
	other := jsonOf[tokenPair](mustBody(e.call("POST", api+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"}))).AccessToken
	if c, _ := e.call("GET", api+"/projects/"+proj.ID, other, nil); c != 404 {
		t.Fatalf("他人项目应 404，得到 %d", c)
	}

	// ---- 助手 ----
	as := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/assistants", tok, map[string]any{"name": "翻译", "instructions": "把用户输入翻译成英文", "visibility": "org"})))
	ac := newChat(map[string]any{"assistantId": as.ID})
	send(ac, map[string]any{"text": "你好", "model": "demo"})
	if !strings.Contains(systemOf(e.last()), "翻译成英文") {
		t.Fatalf("助手指令未注入")
	}
	if c, _ := e.call("PATCH", api+"/assistants/"+as.ID, other, map[string]any{"name": "x"}); c != 404 {
		t.Fatalf("他人不能改助手，得到 %d", c)
	}

	// ---- 附件：图片走多模态，文本内联 ----
	png := []byte("\x89PNG\r\n\x1a\n0000")
	img := jsonOf[struct{ ID string }](mustBody(e.upload(api+"/files", tok, "a.png", "image/png", png)))
	txt := jsonOf[struct{ ID string }](mustBody(e.upload(api+"/files", tok, "data.csv", "text/csv", []byte("a,b\n1,2"))))
	send(newChat(map[string]any{}), map[string]any{"text": "看看", "model": "demo", "fileIds": []string{img.ID, txt.ID}})
	lastMsgs := e.last()["messages"].([]any)
	um := lastMsgs[len(lastMsgs)-1].(map[string]any)
	parts, _ := um["content"].([]any)
	if len(parts) != 2 || !strings.Contains(parts[0].(map[string]any)["text"].(string), "a,b") || !strings.HasPrefix(parts[1].(map[string]any)["image_url"].(map[string]any)["url"].(string), "data:image/png;base64,") {
		t.Fatalf("附件未正确组装: %v", um)
	}
	if c, _ := e.call("GET", api+"/files/"+img.ID, other, nil); c != 404 {
		t.Fatalf("他人不能下载文件，得到 %d", c)
	}

	// ---- 开放 API ----
	if c, _ := e.call("GET", "/v1/models", "lx-bogus", nil); c != 401 {
		t.Fatalf("无效 Key 应 401，得到 %d", c)
	}
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api+"/api-keys", tok, map[string]any{"name": "cli"}))).Key
	if !strings.HasPrefix(key, "lx-") {
		t.Fatalf("Key 格式: %s", key)
	}
	if c, b := e.call("GET", "/v1/models", key, nil); c != 200 || !bytes.Contains(b, []byte(`"demo"`)) {
		t.Fatalf("v1/models: %d %s", c, b)
	}
	code, b = e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "ping"}}})
	if code != 200 || !bytes.Contains(b, []byte("pong")) || !bytes.Contains(b, []byte(`"model":"demo"`)) {
		t.Fatalf("v1 非流式: %d %s", code, b)
	}
	code, b = e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "stream": true, "messages": []any{map[string]any{"role": "user", "content": "ping"}}})
	if code != 200 || !bytes.Contains(b, []byte(`"content":"ok"`)) || !bytes.Contains(b, []byte("[DONE]")) {
		t.Fatalf("v1 流式: %d %s", code, b)
	}
	if e.last()["stream_options"] == nil || e.last()["model"] != "up" {
		t.Fatalf("应强制 include_usage 并映射上游模型名: %v", e.last())
	}
	// 用量记在 key 的主人名下；撤销后失效
	if !bytes.Contains(mustBody(e.call("GET", api+"/usage", tok, nil)), []byte(`"demo"`)) {
		t.Fatal("开放 API 用量未记录")
	}
	id := jsonOf[struct{ Data []struct{ ID string } }](mustBody(e.call("GET", api+"/api-keys", tok, nil))).Data[0].ID
	e.call("DELETE", api+"/api-keys/"+id, tok, nil)
	if c, _ := e.call("GET", "/v1/models", key, nil); c != 401 {
		t.Fatalf("撤销后应 401，得到 %d", c)
	}
}

func mustBody(_ int, b []byte) []byte { return b }
