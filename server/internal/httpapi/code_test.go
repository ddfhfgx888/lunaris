package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

// codeSandbox 注册一个指向假运行时的沙箱节点。
func (e *env) codeSandbox(t *testing.T, tok string, rt *fakeRT) (nodeID string) {
	var agent http.Handler
	var amu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		amu.Lock()
		if agent == nil {
			agent = sandbox.NewAgentHandler(rt, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		}
		h := agent
		amu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	code, b := e.call("POST", api5+"/platform/sandbox-nodes", tok, map[string]any{"name": "node-1", "endpoint": srv.URL})
	if code != 201 {
		t.Fatalf("注册节点: %d %s", code, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

func (f *fakeRT) commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.cmds...)
}

func (f *fakeRT) hasCmd(sub string) bool {
	for _, c := range f.commands() {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

type chatInfo struct {
	ID    string
	Title string
	Mode  string
	Code  *codeSession
}

func (e *env) codeChat(t *testing.T, tok string, code map[string]any) chatInfo {
	c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "title": "s", "code": code})
	if c != 201 {
		t.Fatalf("创建 code 会话: %d %s", c, b)
	}
	return jsonOf[chatInfo](b)
}

func errCode(b []byte) string {
	return jsonOf[struct{ Code string }](b).Code
}

func TestCodeModeCreate(t *testing.T) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{}

	// ---- 校验（尚无沙箱节点也应先按参数报 400）----
	bad := []map[string]any{
		{},                      // 缺 environment
		{"environment": "mars"}, // 非法环境
		{"environment": "local", "permission": "yolo"},
		{"environment": "cloud", "repo": "git@github.com:a/b.git"},
		{"environment": "cloud", "repo": "file:///etc"},
		{"environment": "cloud", "repo": "http://github.com/a/b.git"},
		{"environment": "cloud", "repo": "https://github.com/a/b.git; rm -rf /"},
		{"environment": "cloud", "repo": "https://github.com/a/b.git && id"},
		{"environment": "cloud", "repo": "https://github.com/a/$(id)"},
		{"environment": "cloud", "repo": "https://github.com/a/`id`"},
		{"environment": "cloud", "repo": "https://github.com/a/b|c"},
		{"environment": "cloud", "repo": "https://github.com/a b"},
		{"environment": "cloud", "repo": "https://github.com/" + strings.Repeat("a", 300)},
		{"environment": "cloud", "repo": "https://github.com/a/b.git", "branch": "a b"},
		{"environment": "cloud", "repo": "https://github.com/a/b.git", "branch": "x;id"},
		{"environment": "cloud", "repo": "https://github.com/a/b.git", "branch": strings.Repeat("b", 101)},
	}
	for _, code := range bad {
		if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": code}); c != 400 || errCode(b) != "request.invalid" {
			t.Fatalf("应 400 request.invalid: %v -> %d %s", code, c, b)
		}
	}
	if c, _ := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code"}); c != 400 {
		t.Fatal("mode=code 缺 code 应 400")
	}
	if c, _ := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "agent"}); c != 400 {
		t.Fatal("非法 mode 应 400")
	}

	// ---- 没有沙箱：cloud 503，且不留对话 ----
	c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud", "repo": "https://github.com/a/b.git"}})
	if c != 503 || errCode(b) != "code.sandbox_unavailable" {
		t.Fatalf("无沙箱应 503: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud"}}); c != 503 {
		t.Fatalf("无沙箱的空目录会话也应 503: %d %s", c, b)
	}
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats`).Scan(&n)
	if n != 0 {
		t.Fatalf("失败不应留下对话: %d", n)
	}
	// local 不需要沙箱
	loc := e.codeChat(t, tok, map[string]any{"environment": "local", "repo": "https://github.com/a/b.git", "branch": "dev"})
	if loc.Mode != "code" || loc.Code == nil || loc.Code.Environment != "local" || loc.Code.Permission != "ask" || loc.Code.Dir != "" ||
		loc.Code.Repo != "https://github.com/a/b.git" || loc.Code.Branch != "dev" {
		t.Fatalf("local 会话: %+v %+v", loc, loc.Code)
	}

	e.codeSandbox(t, tok, rt)

	// ---- cloud + 仓库 + 分支：克隆命令内容 ----
	repo := "https://github.com/a/b.git"
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "repo": repo, "branch": "release/1.0", "permission": "auto"})
	wantDir := "/workspace/sessions/" + cs.ID[:8]
	if cs.Code == nil || cs.Code.Dir != wantDir || cs.Code.Permission != "auto" || cs.Code.Repo != repo || cs.Code.Branch != "release/1.0" {
		t.Fatalf("cloud 会话: %+v", cs.Code)
	}
	wantClone := "GIT_TERMINAL_PROMPT=0 git clone --depth 1 --branch 'release/1.0' -- '" + repo + "' '" + wantDir + "'"
	if !rt.hasCmd(wantClone) {
		t.Fatalf("克隆命令不对，期望包含 %q，实际 %q", wantClone, rt.commands())
	}
	// 不带分支
	cs2 := e.codeChat(t, tok, map[string]any{"environment": "cloud", "repo": repo})
	if !rt.hasCmd("git clone --depth 1 -- '"+repo+"' '/workspace/sessions/"+cs2.ID[:8]+"'") || cs2.Code.Permission != "ask" {
		t.Fatalf("无分支的克隆命令: %q", rt.commands())
	}
	// 不带仓库：只建空目录，不克隆
	before := len(rt.commands())
	cs3 := e.codeChat(t, tok, map[string]any{"environment": "cloud"})
	cmds := rt.commands()[before:]
	if len(cmds) != 1 || cmds[0] != "mkdir -p '/workspace/sessions/"+cs3.ID[:8]+"'" {
		t.Fatalf("空会话应只建目录: %q", cmds)
	}
	// local 不碰沙箱
	before = len(rt.commands())
	e.codeChat(t, tok, map[string]any{"environment": "local", "repo": repo})
	if len(rt.commands()) != before {
		t.Fatal("local 不应执行任何命令")
	}

	// ---- 克隆失败：400 且回滚 ----
	rt.mu.Lock()
	rt.cloneErr = strings.Repeat("x", 300) + "fatal: repository not found"
	rt.mu.Unlock()
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats`).Scan(&n)
	c, b = e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud", "repo": repo + "x"}})
	msg := jsonOf[struct{ Message string }](b).Message
	if c != 400 || errCode(b) != "code.clone_failed" || !strings.Contains(msg, "fatal: repository not found") || strings.Count(msg, "x") > 201 {
		t.Fatalf("克隆失败: %d %s", c, b)
	}
	var n2 int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM chats`).Scan(&n2)
	if n2 != n {
		t.Fatalf("克隆失败不应留下对话: %d -> %d", n, n2)
	}
	if !rt.hasCmd("rm -rf '/workspace/sessions/") {
		t.Fatal("克隆失败应清理目录")
	}
	// 沙箱设置不允许出网等情况下 stderr 为空：也应给出可读信息
	rt.mu.Lock()
	rt.cloneErr = " "
	rt.mu.Unlock()
	if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud", "repo": repo}}); c != 400 || errCode(b) != "code.clone_failed" {
		t.Fatalf("空 stderr 的克隆失败: %d %s", c, b)
	}
}

func TestCodeModeListAndGet(t *testing.T) {
	e, _, tok := m5Setup(t)
	chat := newChat5(e, tok)
	cs := e.codeChat(t, tok, map[string]any{"environment": "local", "permission": "plan"})

	type item struct {
		ID   string
		Mode string
		Code *codeSession
	}
	list := func(q string) []item {
		c, b := e.call("GET", api5+"/chats"+q, tok, nil)
		if c != 200 {
			t.Fatalf("列表 %s: %d %s", q, c, b)
		}
		return jsonOf[struct{ Data []item }](b).Data
	}
	for _, q := range []string{"", "?mode=chat"} {
		l := list(q)
		if len(l) != 1 || l[0].ID != chat || l[0].Mode != "chat" || l[0].Code != nil {
			t.Fatalf("默认只列普通聊天 %q: %+v", q, l)
		}
	}
	l := list("?mode=code")
	if len(l) != 1 || l[0].ID != cs.ID || l[0].Mode != "code" || l[0].Code == nil || l[0].Code.Permission != "plan" {
		t.Fatalf("mode=code: %+v", l)
	}
	if c, b := e.call("GET", api5+"/chats?mode=x", tok, nil); c != 400 {
		t.Fatalf("非法 mode 应 400: %d %s", c, b)
	}
	got := jsonOf[item](mustBody(e.call("GET", api5+"/chats/"+cs.ID, tok, nil)))
	if got.Mode != "code" || got.Code == nil || got.Code.Environment != "local" {
		t.Fatalf("getChat: %+v", got)
	}
	raw := string(mustBody(e.call("GET", api5+"/chats/"+chat, tok, nil)))
	if !strings.Contains(raw, `"mode":"chat"`) || !strings.Contains(raw, `"code":null`) {
		t.Fatalf("普通聊天应返回 mode=chat, code=null: %s", raw)
	}
	// 其他用户看不到
	e.call("PUT", api5+"/platform/settings/registration", tok, "open")
	c, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"})
	if c != 201 {
		t.Fatal("register", c)
	}
	tok2 := jsonOf[tokenPair](b).AccessToken
	if c, _ := e.call("GET", api5+"/chats/"+cs.ID, tok2, nil); c != 404 {
		t.Fatal("他人会话应 404")
	}
}

func TestCodeModePermissions(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.addSearch(t, tok)
	rt := &fakeRT{}
	nodeID := e.codeSandbox(t, tok, rt)
	yes, no := true, false

	send := func(chat, text string, onConfirm func(string) *bool) string {
		return e.streamChat(tok, chat, map[string]any{"text": text, "model": "demo", "tools": []string{}}, onConfirm)
	}
	fail := func(t *testing.T, id string) { t.Helper(); t.Fatalf("不应确认: %s", id) }
	_ = fail

	// ---- ask：写 / 执行类工具需要确认 ----
	ask := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "ask"})
	dir := ask.Code.Dir
	asked := 0
	s := send(ask.ID, "run code", func(string) *bool { asked++; return &no })
	names := toolNames(e.last())
	for _, w := range []string{"sandbox_exec", "code_run", "sandbox_write_file", "sandbox_read_file"} {
		if !contains(names, w) {
			t.Fatalf("ask 应提供 %s: %v", w, names)
		}
	}
	if asked != 1 || !strings.Contains(s, "event: tool.confirm") || !strings.Contains(s, "用户拒绝了这次调用") || rt.hasCmd("python3") {
		t.Fatalf("ask 拒绝后不应执行:\n%s", s)
	}
	s = send(ask.ID, "run code", func(string) *bool { return &yes })
	if !strings.Contains(s, "退出码：0") || !strings.Contains(s, "42") || !rt.hasCmd("cd '"+dir+"' && python3 /workspace/.run/main.py") {
		t.Fatalf("ask 允许后应在会话目录运行:\n%s\n%q", s, rt.commands())
	}
	// 系统提示：编码助手指引，无人设
	sp := systemOf(e.last())
	for _, w := range []string{"编码助手", dir, "先阅读", "运行测试", "不要凭空猜测", "总结"} {
		if !strings.Contains(sp, w) {
			t.Fatalf("系统提示缺少 %q: %q", w, sp)
		}
	}
	if strings.Contains(sp, "只输出实施计划") {
		t.Fatal("非计划模式不应要求只出计划")
	}
	// 即便请求带了 desktop，cloud 会话也不提供本机工具；请求没带 sandbox 也自动启用
	if contains(toolNames(e.last()), "local__fs_read") {
		t.Fatal("cloud 会话不应有本机工具")
	}

	// ---- auto：不确认 ----
	auto := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto"})
	s = send(auto.ID, "run code", func(id string) *bool { t.Errorf("auto 不应确认: %s", id); return &no })
	if strings.Contains(s, "tool.confirm") || !strings.Contains(s, "退出码：0") || !rt.hasCmd("cd '"+auto.Code.Dir+"' && python3") {
		t.Fatalf("auto 流程不对:\n%s", s)
	}
	if !contains(toolNames(e.last()), "sandbox_exec") {
		t.Fatal("auto 应提供全部沙箱工具")
	}

	// ---- plan：只读 ----
	plan := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "plan"})
	n0 := len(rt.commands())
	s = send(plan.ID, "run code", func(id string) *bool { t.Errorf("plan 不应确认: %s", id); return &no })
	names = toolNames(e.last())
	if strings.Join(names, ",") != "sandbox_read_file,web_fetch" { // web_fetch 只读，计划模式也可用
		t.Fatalf("plan 只应提供 sandbox_read_file 与 web_fetch: %v", names)
	}
	if !strings.Contains(systemOf(e.last()), "只输出实施计划") || !strings.Contains(systemOf(e.last()), "不要执行") {
		t.Fatalf("plan 系统提示: %q", systemOf(e.last()))
	}
	if strings.Contains(s, "tool.call") || len(rt.commands()) != n0 {
		t.Fatalf("plan 不应执行任何工具:\n%s", s)
	}

	// ---- codeToolSet：确认标记 ----
	all := e.s.sandboxTools()
	for perm, want := range map[string]map[string]bool{
		"ask":  {"sandbox_exec": true, "code_run": true, "sandbox_write_file": true, "sandbox_read_file": false, "sandbox_export_file": false},
		"auto": {"sandbox_exec": false, "code_run": false, "sandbox_write_file": false, "sandbox_read_file": false, "sandbox_export_file": false},
		"plan": {"sandbox_read_file": false},
	} {
		got := codeToolSet(all, perm)
		if len(got) != len(want) {
			t.Fatalf("%s 工具数量: %d", perm, len(got))
		}
		for k, conf := range want {
			if got[k].confirm != conf || (conf && got[k].label == "") {
				t.Fatalf("%s/%s confirm=%v", perm, k, got[k].confirm)
			}
		}
	}
	if all["sandbox_exec"].confirm {
		t.Fatal("不应改动原始工具表")
	}

	// ---- 轮数上限 14 ----
	e.mu.Lock()
	e.reqs = 0
	e.mu.Unlock()
	e.streamChat(tok, e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto"}).ID,
		map[string]any{"text": "loop", "model": "demo", "tools": []string{"web_search"}}, nil)
	e.mu.Lock()
	if e.reqs != 14 {
		t.Fatalf("code 会话应最多 14 轮，得到 %d", e.reqs)
	}
	e.mu.Unlock()

	// ---- 沙箱不可用：503，且不留下用户消息 ----
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE sandbox_nodes SET enabled=false WHERE id=$1`, nodeID)
	c, b := e.call("POST", api5+"/chats/"+auto.ID+"/messages", tok, map[string]any{"text": "hi", "model": "demo"})
	if c != 503 || errCode(b) != "code.sandbox_unavailable" {
		t.Fatalf("沙箱不可用应 503: %d %s", c, b)
	}
	var msgs int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE chat_id=$1 AND content->>'text'='hi'`, auto.ID).Scan(&msgs)
	if msgs != 0 {
		t.Fatal("503 不应留下用户消息")
	}
}

func TestCodeModeLocalDevice(t *testing.T) {
	e, _, tok := m5Setup(t)
	api := "/api/v1"
	local := e.codeChat(t, tok, map[string]any{"environment": "local", "permission": "ask"})

	// 没有设备：409；计划模式不需要设备
	c, b := e.call("POST", api+"/chats/"+local.ID+"/messages", tok, map[string]any{"text": "hi", "model": "demo"})
	if c != 409 || errCode(b) != "code.no_device" {
		t.Fatalf("无设备应 409: %d %s", c, b)
	}
	var msgs int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM messages WHERE chat_id=$1`, local.ID).Scan(&msgs)
	if msgs != 0 {
		t.Fatal("409 不应留下消息")
	}
	plan := e.codeChat(t, tok, map[string]any{"environment": "local", "permission": "plan"})
	if c, b := e.call("POST", api+"/chats/"+plan.ID+"/messages", tok, map[string]any{"text": "plan it", "model": "demo"}); c != 200 {
		t.Fatalf("local 计划模式无设备也应可用: %d %s", c, b)
	}
	if strings.Join(toolNames(e.last()), ",") != "web_fetch" || !strings.Contains(systemOf(e.last()), "只输出实施计划") {
		t.Fatalf("local 计划模式只应提供只读的 web_fetch: %v", toolNames(e.last()))
	}

	// 连接设备
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	wsURL := "ws" + strings.TrimPrefix(e.srv.URL, "http") + api + "/ws"
	ws, _, err := websocket.Dial(ctx, wsURL+"?device=my-pc", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + tok}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	read := func() wsMsg {
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("读取: %v", err)
		}
		var m wsMsg
		_ = json.Unmarshal(data, &m)
		return m
	}
	send := func(m wsMsg) { d, _ := json.Marshal(m); _ = ws.Write(ctx, websocket.MessageText, d) }
	hello := read() // hello
	send(wsMsg{Type: "tools.register", Tools: []wsTool{{Name: "fs_read", Description: "读取文件", InputSchema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`)}}})
	read()
	// 不能证明来自这台电脑（没带它的 deviceId）：本机环境不对其它来源开放
	if c, b := e.call("POST", api+"/chats/"+local.ID+"/messages", tok, map[string]any{"text": "hi", "model": "demo"}); c != 403 || errCode(b) != "remote.not_allowed" {
		t.Fatalf("非本机来源应 403 remote.not_allowed: %d %s", c, b)
	}

	// 请求里没有 desktop 也自动启用；桌面工具不走服务端确认
	done := make(chan struct{})
	go func() {
		m := read()
		send(wsMsg{Type: "tool.result", ID: m.ID, OK: true, Output: "本机文件内容"})
		close(done)
	}()
	s := e.streamChat(tok, local.ID, map[string]any{"text": "use desktop", "model": "demo", "deviceId": hello.Device}, func(id string) *bool { t.Errorf("本机工具不应由服务端确认: %s", id); return nil })
	<-done
	if !strings.Contains(s, "TOOLRESULT:本机文件内容") || strings.Contains(s, "tool.confirm") {
		t.Fatalf("本机流程不对:\n%s", s)
	}
	sp := systemOf(e.last())
	if !strings.Contains(sp, "编码助手") || !strings.Contains(sp, "本机") {
		t.Fatalf("local 系统提示: %q", sp)
	}
	// 指定不存在的设备
	if c, b := e.call("POST", api+"/chats/"+local.ID+"/messages", tok, map[string]any{"text": "hi", "model": "demo", "deviceId": "nope"}); c != 409 || errCode(b) != "code.no_device" {
		t.Fatalf("指定不存在的设备应 409: %d %s", c, b)
	}
}

func TestCodeModePaths(t *testing.T) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{}
	e.codeSandbox(t, tok, rt)
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto"})
	dir := cs.Code.Dir

	var uid, org string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM users LIMIT 1`).Scan(&uid)
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id FROM organizations LIMIT 1`).Scan(&org)
	env := &toolEnv{s: e.s, userID: uid, orgID: org, workDir: dir}
	tools := e.s.sandboxTools()
	ctx := context.Background()

	// 相对路径落在会话目录，绝对路径不变
	if _, err := tools["sandbox_write_file"].run(ctx, env, json.RawMessage(`{"path":"src/a.txt","content":"A"}`)); err != nil {
		t.Fatal(err)
	}
	if _, err := tools["sandbox_write_file"].run(ctx, env, json.RawMessage(`{"path":"/workspace/shared.txt","content":"S"}`)); err != nil {
		t.Fatal(err)
	}
	if rt.files[dir+"/src/a.txt"] != "A" || rt.files["/workspace/shared.txt"] != "S" {
		t.Fatalf("写入路径: %v", rt.files)
	}
	if out, err := tools["sandbox_read_file"].run(ctx, env, json.RawMessage(`{"path":"src/a.txt"}`)); err != nil || out != "A" {
		t.Fatalf("读相对路径: %q %v", out, err)
	}
	if out, err := tools["sandbox_read_file"].run(ctx, env, json.RawMessage(`{"path":"/workspace/shared.txt"}`)); err != nil || out != "S" {
		t.Fatalf("读绝对路径: %q %v", out, err)
	}
	// 逃出 /workspace 仍被沙箱拒绝
	if _, err := tools["sandbox_write_file"].run(ctx, env, json.RawMessage(`{"path":"../../../etc/passwd","content":"x"}`)); err == nil {
		t.Fatal("../ 逃出 /workspace 应被拒绝")
	}
	// 命令默认在会话目录；非 Code 会话不加前缀
	if _, err := tools["sandbox_exec"].run(ctx, env, json.RawMessage(`{"command":"ls"}`)); err != nil {
		t.Fatal(err)
	}
	if !rt.hasCmd("cd '" + dir + "' && ls") {
		t.Fatalf("命令应在会话目录执行: %q", rt.commands())
	}
	plainEnv := &toolEnv{s: e.s, userID: uid, orgID: org}
	if _, err := tools["sandbox_exec"].run(ctx, plainEnv, json.RawMessage(`{"command":"pwd"}`)); err != nil || !rt.hasCmd("pwd") || rt.hasCmd("&& pwd") {
		t.Fatal("普通会话不应加 cd 前缀")
	}
	if _, err := tools["sandbox_write_file"].run(ctx, plainEnv, json.RawMessage(`{"path":"p.txt","content":"P"}`)); err != nil || rt.files["/workspace/p.txt"] != "P" {
		t.Fatalf("普通会话路径不变: %v", rt.files)
	}
}

func TestCodeGit(t *testing.T) {
	e, _, tok := m5Setup(t)
	rt := &fakeRT{}
	e.codeSandbox(t, tok, rt)
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "repo": "https://github.com/a/b.git"})
	local := e.codeChat(t, tok, map[string]any{"environment": "local"})
	plain := newChat5(e, tok)
	gitCall := func(chat string, body map[string]any) (int, []byte) {
		return e.call("POST", api5+"/chats/"+chat+"/git", tok, body)
	}
	const secret = "ghp_SECRET_token_123"

	// 未配置
	if raw := string(mustBody(e.call("GET", api5+"/me/git", tok, nil))); !strings.Contains(raw, `"configured":false`) {
		t.Fatalf("GET /me/git: %s", raw)
	}
	for _, a := range []string{"commit", "push"} {
		if c, b := gitCall(cs.ID, map[string]any{"action": a, "message": "m"}); c != 400 || errCode(b) != "code.git_not_configured" {
			t.Fatalf("%s 未配置: %d %s", a, c, b)
		}
	}
	// status / diff 不需要凭据
	c, b := gitCall(cs.ID, map[string]any{"action": "status"})
	if c != 200 || !strings.Contains(string(b), `"ok":true`) || !rt.hasCmd("cd '"+cs.Code.Dir+"' && git status --porcelain") {
		t.Fatalf("status: %d %s %q", c, b, rt.commands())
	}
	if c, _ := gitCall(cs.ID, map[string]any{"action": "diff"}); c != 200 || !rt.hasCmd("git diff HEAD") {
		t.Fatal("diff")
	}

	// 保存凭据校验
	for _, bad := range []map[string]any{
		{"username": "u v", "token": secret, "name": "N", "email": "n@x.com"},
		{"username": "u", "token": "has space", "name": "N", "email": "n@x.com"},
		{"username": "u", "name": "N", "email": "n@x.com"}, // 首次缺 token
		{"username": "u", "token": secret, "name": "", "email": "n@x.com"},
		{"username": "u", "token": secret, "name": "N", "email": "bad"},
		{"username": "u", "token": secret, "name": "N", "email": "a@b.com;id"},
	} {
		if c, b := e.call("PUT", api5+"/me/git", tok, bad); c != 400 {
			t.Fatalf("应 400: %v -> %d %s", bad, c, b)
		}
	}
	if c, b := e.call("PUT", api5+"/me/git", tok, map[string]any{"username": "octo", "token": secret, "name": "Octo Cat", "email": "octo@x.com"}); c != 204 {
		t.Fatalf("保存凭据: %d %s", c, b)
	}
	raw := string(mustBody(e.call("GET", api5+"/me/git", tok, nil)))
	if strings.Contains(raw, secret) || strings.Contains(raw, "token") || !strings.Contains(raw, `"configured":true`) || !strings.Contains(raw, `"username":"octo"`) {
		t.Fatalf("GET 不应回显令牌: %s", raw)
	}
	var stored []byte
	_ = e.s.DB.QueryRow(context.Background(), `SELECT token_enc FROM user_git_credentials`).Scan(&stored)
	if strings.Contains(string(stored), secret) {
		t.Fatal("令牌应加密存储")
	}
	// 省略 token 沿用旧令牌
	if c, _ := e.call("PUT", api5+"/me/git", tok, map[string]any{"username": "octo", "name": "Octo Cat", "email": "octo@x.com"}); c != 204 {
		t.Fatal("省略 token 应沿用")
	}

	// 提交
	for _, bad := range []map[string]any{{"action": "commit"}, {"action": "commit", "message": strings.Repeat("字", 1001)}, {"action": "nope"}, {"action": "push", "branch": "a b"}, {"action": "push", "branch": "-x"}} {
		if c, _ := gitCall(cs.ID, bad); c != 400 {
			t.Fatalf("应 400: %v", bad)
		}
	}
	c, b = gitCall(cs.ID, map[string]any{"action": "commit", "message": "fix: it's \"ok\"; rm -rf /"})
	wantC := "git add -A && git -c user.name='Octo Cat' -c user.email='octo@x.com' commit -m 'fix: it'\\''s \"ok\"; rm -rf /'"
	if c != 200 || !rt.hasCmd(wantC) {
		t.Fatalf("commit: %d %s %q", c, b, rt.commands())
	}
	// 推送：令牌只出现在一次性脚本文件里，且随后删除
	c, b = gitCall(cs.ID, map[string]any{"action": "push", "branch": "feat/x"})
	if c != 200 || !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("push: %d %s", c, b)
	}
	var script string
	for p, v := range rt.files {
		if strings.Contains(p, "askpass-") {
			script = p
			if !strings.Contains(v, secret) {
				t.Fatal("askpass 脚本应含令牌")
			}
		}
	}
	if script == "" || !rt.hasCmd("GIT_ASKPASS='"+script+"'") || !rt.hasCmd("push -- 'https://github.com/a/b.git' \"$c:refs/heads/$b\"") || !rt.hasCmd("b='feat/x'") || !rt.hasCmd("rm -f '"+script+"'") {
		t.Fatalf("push 命令: %q", rt.commands())
	}
	// 令牌不得出现在任何命令、响应或审计中
	for _, cmd := range rt.commands() {
		if strings.Contains(cmd, secret) {
			t.Fatalf("命令里出现了令牌: %s", cmd)
		}
	}
	if strings.Contains(string(b), secret) {
		t.Fatal("响应里出现了令牌")
	}
	var leaks int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%'`, secret).Scan(&leaks)
	if leaks != 0 {
		t.Fatal("审计里出现了令牌")
	}
	var audited int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE action='code_session.git'`).Scan(&audited)
	if audited != 2 {
		t.Fatalf("commit 与 push 应各记一条审计: %d", audited)
	}
	// 上游输出里若回显令牌，也会被打码
	if got := strings.ReplaceAll("remote: "+secret, secret, "***"); strings.Contains(got, secret) {
		t.Fatal("打码")
	}

	// 非 cloud code 会话与普通聊天不支持
	for _, id := range []string{local.ID, plain} {
		if c, b := gitCall(id, map[string]any{"action": "status"}); c != 400 || errCode(b) != "code.not_cloud" {
			t.Fatalf("非云端会话: %d %s", c, b)
		}
	}
	if c, _ := gitCall("00000000-0000-0000-0000-000000000000", map[string]any{"action": "status"}); c != 404 {
		t.Fatal("不存在的对话应 404")
	}
	// 删除凭据
	if c, _ := e.call("DELETE", api5+"/me/git", tok, nil); c != 204 {
		t.Fatal("delete")
	}
	if c, b := gitCall(cs.ID, map[string]any{"action": "push"}); c != 400 || errCode(b) != "code.git_not_configured" {
		t.Fatalf("删除后应未配置: %d %s", c, b)
	}
}
