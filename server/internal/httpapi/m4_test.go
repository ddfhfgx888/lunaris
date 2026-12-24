package httpapi

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

// ---------- 假的 MCP 服务器 ----------

func fakeMCP(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mcp-secret" {
			http.Error(w, "unauthorized", 401)
			return
		}
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		reply := func(result any) {
			b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
			if req.Method == "tools/call" { // 工具调用走 SSE 分支
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprintf(w, "event: message\ndata: %s\n\n", b)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(b)
		}
		switch req.Method {
		case "initialize":
			w.Header().Set("Mcp-Session-Id", "sess-1")
			reply(map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "fake", "version": "1"}})
		case "notifications/initialized":
			w.WriteHeader(http.StatusAccepted)
		case "tools/list":
			reply(map[string]any{"tools": []any{
				map[string]any{"name": "echo", "description": "回显", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"msg": map[string]any{"type": "string"}}}},
				map[string]any{"name": "danger", "description": "危险操作", "inputSchema": map[string]any{"type": "object"}},
			}})
		case "tools/call":
			if r.Header.Get("Mcp-Session-Id") != "sess-1" {
				t.Errorf("tools/call 应带会话 ID")
			}
			var p struct {
				Name      string
				Arguments map[string]any
			}
			_ = json.Unmarshal(req.Params, &p)
			reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("echo: %v", p.Arguments["msg"])}}})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

// ---------- 假的容器运行时 ----------

type fakeRT struct {
	mu      sync.Mutex
	files   map[string]string
	ensured []sandbox.Spec
	stopped []string
	removed []string
	cmds    []string // 执行过的所有命令（按顺序）
	// cloneErr 非空时，git clone 命令以退出码 128 失败并返回该 stderr
	cloneErr string
	// tarErr 非空时，tar -xzf 命令以退出码 2 失败并返回该 stderr
	tarErr string
	// sandbox_export_file：links 模拟符号链接（路径 → 真实位置）；catMax>0 模拟旧版 agent 读文件截断；zipOut 非空时打包脚本直接输出它并以 3 退出
	links  map[string]string
	catMax int
	zipOut string
}

var (
	probePathRe = regexp.MustCompile(`^p='((?:[^']|'\\'')*)';`)
	quotedRe    = regexp.MustCompile(`'((?:[^']|'\\'')*)'`)
	ddRe        = regexp.MustCompile(`^dd if='((?:[^']|'\\'')*)' bs=(\d+) skip=(\d+) count=1`)
)

// fakeExport 模拟 sandbox_export_file 用到的命令（路径探测、目录打包、分块读取、删除临时文件）；不认识的命令返回 ok=false。
func (f *fakeRT) fakeExport(cmd string) (sandbox.ExecResult, bool) {
	switch {
	case strings.Contains(cmd, "realpath -e --"):
		p := strings.ReplaceAll(probePathRe.FindStringSubmatch(cmd)[1], `'\''`, "'")
		if t, ok := f.links[p]; ok {
			p = t
		}
		if v, ok := f.files[p]; ok {
			return sandbox.ExecResult{Stdout: fmt.Sprintf("FILE %d %s\n", len(v), p)}, true
		}
		for k := range f.files {
			if strings.HasPrefix(k, strings.TrimSuffix(p, "/")+"/") {
				return sandbox.ExecResult{Stdout: "DIR 0 " + p + "\n"}, true
			}
		}
		return sandbox.ExecResult{Stdout: "NONE\n"}, true
	case strings.HasPrefix(cmd, "python3 ") && strings.Contains(cmd, "lunaris-export-zip.py"):
		if f.zipOut != "" {
			return sandbox.ExecResult{Stdout: f.zipOut + "\n", ExitCode: 3}, true
		}
		q := quotedRe.FindAllStringSubmatch(cmd, -1) // script, dir, out
		dir, out := q[1][1], q[2][1]
		var buf bytes.Buffer
		zw := zip.NewWriter(&buf)
		n, total := 0, 0
		var keys []string
		for k := range f.files {
			if strings.HasPrefix(k, dir+"/") && !exportDenied(k) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, k := range keys {
			w, _ := zw.Create(path.Base(dir) + "/" + strings.TrimPrefix(k, dir+"/"))
			_, _ = w.Write([]byte(f.files[k]))
			n++
			total += len(f.files[k])
		}
		zw.Close()
		if n == 0 {
			return sandbox.ExecResult{Stdout: `{"error": "empty"}` + "\n", ExitCode: 3}, true
		}
		f.files[out] = buf.String()
		return sandbox.ExecResult{Stdout: fmt.Sprintf(`{"ok": true, "entries": %d, "bytes": %d, "zipBytes": %d}`+"\n", n, total, buf.Len())}, true
	case strings.HasPrefix(cmd, "dd if="):
		m := ddRe.FindStringSubmatch(cmd)
		bs, _ := strconv.Atoi(m[2])
		skip, _ := strconv.Atoi(m[3])
		v := f.files[m[1]]
		lo, hi := min(skip*bs, len(v)), min((skip+1)*bs, len(v))
		return sandbox.ExecResult{Stdout: base64.StdEncoding.EncodeToString([]byte(v[lo:hi]))}, true
	case strings.HasPrefix(cmd, "rm -f '"):
		delete(f.files, strings.ReplaceAll(pathArg.FindStringSubmatch(cmd)[1], `'\''`, "'"))
		return sandbox.ExecResult{}, true
	}
	return sandbox.ExecResult{}, false
}

func (f *fakeRT) Ensure(_ context.Context, s sandbox.Spec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ensured = append(f.ensured, s)
	return nil
}

var pathArg = regexp.MustCompile(`'((?:[^']|'\\'')*)'$`)

func (f *fakeRT) Exec(_ context.Context, _ string, cmd string, _ time.Duration, stdin []byte) (sandbox.ExecResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.files == nil {
		f.files = map[string]string{}
	}
	f.cmds = append(f.cmds, cmd)
	if res, ok := f.fakeExport(cmd); ok {
		return res, nil
	}
	switch {
	case strings.Contains(cmd, "git clone") && f.cloneErr != "":
		return sandbox.ExecResult{ExitCode: 128, Stderr: f.cloneErr}, nil
	case strings.Contains(cmd, "tar -xzf") && f.tarErr != "":
		return sandbox.ExecResult{ExitCode: 2, Stderr: f.tarErr}, nil
	case strings.Contains(cmd, "cat > "):
		f.files[pathArg.FindStringSubmatch(cmd)[1]] = string(stdin)
		return sandbox.ExecResult{}, nil
	case strings.HasPrefix(cmd, "cat -- "):
		if v, ok := f.files[pathArg.FindStringSubmatch(cmd)[1]]; ok {
			if f.catMax > 0 && len(v) > f.catMax { // 旧版 agent：Exec 输出上限截断并追加提示
				return sandbox.ExecResult{Stdout: v[:f.catMax] + "\n…（输出已截断）"}, nil
			}
			return sandbox.ExecResult{Stdout: v}, nil
		}
		return sandbox.ExecResult{ExitCode: 1, Stderr: "No such file"}, nil
	case strings.Contains(cmd, "exit 3"):
		return sandbox.ExecResult{ExitCode: 3, Stdout: "partial\n", Stderr: "boom: failed\n"}, nil
	case strings.Contains(cmd, "echo hello-"):
		return sandbox.ExecResult{Stdout: cmd[strings.Index(cmd, "hello-"):] + "\n"}, nil
	case strings.Contains(cmd, "python3"):
		return sandbox.ExecResult{Stdout: "42\n"}, nil
	}
	return sandbox.ExecResult{Stdout: "ok\n"}, nil
}
func (f *fakeRT) Stop(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stopped = append(f.stopped, id)
	return nil
}
func (f *fakeRT) Remove(_ context.Context, id, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.removed = append(f.removed, id)
	return nil
}
func (f *fakeRT) Count(context.Context) (int, error) { return 0, nil }

// ---------- 辅助 ----------

func makeZip(t *testing.T, files map[string]string) []byte {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create(n)
		_, _ = w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

// stream 以流方式读取 SSE，遇到 tool.confirm 时按 allow 回答，返回完整文本。
func (e *env) streamChat(token, chatID string, body map[string]any, onConfirm func(id string) *bool) string {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/v1/chats/"+chatID+"/messages", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var all strings.Builder
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	event := ""
	for sc.Scan() {
		line := sc.Text()
		all.WriteString(line + "\n")
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			event = v
		}
		if v, ok := strings.CutPrefix(line, "data: "); ok && event == "tool.confirm" && onConfirm != nil {
			var d struct{ ID string }
			_ = json.Unmarshal([]byte(v), &d)
			if allow := onConfirm(d.ID); allow != nil {
				if c, b := e.call("POST", "/api/v1/chats/"+chatID+"/approvals", token, map[string]any{"callId": d.ID, "allow": *allow}); c != 204 {
					e.t.Fatalf("approval: %d %s", c, b)
				}
			}
		}
	}
	return all.String()
}

func toolNames(body map[string]any) []string {
	var out []string
	ts, _ := body["tools"].([]any)
	for _, t := range ts {
		out = append(out, t.(map[string]any)["function"].(map[string]any)["name"].(string))
	}
	return out
}

func TestM4McpSkillsSandbox(t *testing.T) {
	e, upstream := newEnv(t)
	api := "/api/v1"
	code, b := e.call("POST", api+"/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register %d %s", code, b)
	}
	tok := jsonOf[tokenPair](b).AccessToken
	ch := jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/platform/channels", tok, map[string]any{"name": "t", "baseUrl": upstream, "keys": []string{"sk"}})))
	e.call("POST", api+"/platform/models", tok, map[string]any{"slug": "demo", "channelId": ch.ID, "upstreamName": "up"})
	newChat := func() string {
		return jsonOf[struct{ ID string }](mustBody(e.call("POST", api+"/chats", tok, map[string]any{}))).ID
	}
	yes, no := true, false

	// ================= MCP =================
	mcpSrv := fakeMCP(t)
	defer mcpSrv.Close()
	if c, _ := e.call("POST", api+"/mcp", tok, map[string]any{"name": "bad name!", "url": mcpSrv.URL}); c != 400 {
		t.Fatalf("非法名称应 400，得到 %d", c)
	}
	code, b = e.call("POST", api+"/mcp", tok, map[string]any{"name": "demo", "url": mcpSrv.URL, "headers": map[string]string{"Authorization": "Bearer mcp-secret"}})
	if code != 201 || bytes.Contains(b, []byte("warning")) {
		t.Fatalf("安装 MCP: %d %s", code, b)
	}
	mcpID := jsonOf[struct{ ID string }](b).ID
	list := string(mustBody(e.call("GET", api+"/mcp", tok, nil)))
	if !strings.Contains(list, `"echo"`) || !strings.Contains(list, `"Authorization"`) || strings.Contains(list, "mcp-secret") {
		t.Fatalf("列表应有工具与请求头名称，且不泄露密钥: %s", list)
	}

	// 默认需要确认：先拒绝
	chat := newChat()
	s := e.streamChat(tok, chat, map[string]any{"text": "use mcp", "model": "demo", "mcpIds": []string{mcpID}}, func(string) *bool { return &no })
	if !strings.Contains(s, "event: tool.confirm") || !strings.Contains(s, "用户拒绝了这次调用") || strings.Contains(s, "echo: hi") {
		t.Fatalf("拒绝流程不对:\n%s", s)
	}
	// 允许一次
	s = e.streamChat(tok, newChat(), map[string]any{"text": "use mcp", "model": "demo", "mcpIds": []string{mcpID}}, func(string) *bool { return &yes })
	if !strings.Contains(s, "TOOLRESULT:echo: hi") {
		t.Fatalf("允许后应拿到工具结果:\n%s", s)
	}
	// 策略 allow：不再确认；deny：不提供该工具
	e.call("PATCH", api+"/mcp/"+mcpID, tok, map[string]any{"toolPolicies": map[string]string{"echo": "allow", "danger": "deny"}})
	s = e.streamChat(tok, newChat(), map[string]any{"text": "use mcp", "model": "demo", "mcpIds": []string{mcpID}}, func(string) *bool { t.Fatal("allow 策略不应再确认"); return nil })
	if strings.Contains(s, "tool.confirm") || !strings.Contains(s, "TOOLRESULT:echo: hi") {
		t.Fatalf("allow 策略流程不对:\n%s", s)
	}
	names := toolNames(e.last())
	if !contains(names, "mcp__demo__echo") || contains(names, "mcp__demo__danger") {
		t.Fatalf("工具列表不对: %v", names)
	}
	// 未选择该连接器、或已停用：不提供
	e.streamChat(tok, newChat(), map[string]any{"text": "hello", "model": "demo"}, nil)
	if contains(toolNames(e.last()), "mcp__demo__echo") {
		t.Fatal("未选择连接器时不应提供其工具")
	}
	// 内网地址在生产配置下必须被拒绝
	prod := &Server{Deps: Deps{AllowPrivateNet: false}}
	if _, _, err := prod.mcpClient(&mcpInstall{URL: mcpSrv.URL}).CallTool(context.Background(), "x", nil); err == nil {
		t.Fatal("生产配置应拒绝连接内网/回环地址")
	}

	// ================= Skills =================
	if c, _ := e.upload(api+"/skills", tok, "bad.zip", "application/zip", makeZip(t, map[string]string{"README.md": "x"})); c != 400 {
		t.Fatalf("缺 SKILL.md 应 400，得到 %d", c)
	}
	if c, _ := e.upload(api+"/skills", tok, "evil.zip", "application/zip", makeZip(t, map[string]string{"SKILL.md": "---\nname: x\ndescription: d\n---\nbody", "../evil.txt": "x"})); c != 400 {
		t.Fatalf("路径穿越应 400，得到 %d", c)
	}
	if c, _ := e.upload(api+"/skills", tok, "bad.zip", "application/zip", makeZip(t, map[string]string{"SKILL.md": "---\nname: Bad Name\ndescription: d\n---\nbody"})); c != 400 {
		t.Fatalf("非法名称应 400，得到 %d", c)
	}
	skillZip := makeZip(t, map[string]string{
		"pdf-helper/SKILL.md":       "---\nname: pdf-helper\ndescription: 处理 PDF 文件时使用\n---\n# PDF 助手\n先运行 scripts/run.py。",
		"pdf-helper/scripts/run.py": "print('hi')",
	})
	code, b = e.upload(api+"/skills", tok, "pdf-helper.zip", "application/zip", skillZip)
	if code != 201 {
		t.Fatalf("上传技能: %d %s", code, b)
	}
	sk := jsonOf[struct{ ID string }](b).ID
	s = e.streamChat(tok, newChat(), map[string]any{"text": "use skill", "model": "demo"}, nil)
	if !strings.Contains(s, "TOOLRESULT:# PDF 助手") || !strings.Contains(s, "scripts/run.py") {
		t.Fatalf("load_skill 应返回正文与文件列表:\n%s", s)
	}
	if !strings.Contains(systemOf(e.last()), "pdf-helper：处理 PDF 文件时使用") {
		t.Fatalf("系统提示应列出技能: %q", systemOf(e.last()))
	}
	// 停用后不再出现
	e.call("PUT", api+"/skills/"+sk+"/enabled", tok, map[string]any{"enabled": false})
	e.streamChat(tok, newChat(), map[string]any{"text": "hello", "model": "demo"}, nil)
	if contains(toolNames(e.last()), "load_skill") {
		t.Fatal("停用的技能不应提供工具")
	}
	e.call("PUT", api+"/skills/"+sk+"/enabled", tok, map[string]any{"enabled": true})
	// 同名再上传 → 版本递增
	e.upload(api+"/skills", tok, "pdf-helper.zip", "application/zip", skillZip)
	if !strings.Contains(string(mustBody(e.call("GET", api+"/skills", tok, nil))), `"version":2`) {
		t.Fatal("同名上传应更新版本")
	}

	// ================= 沙箱 =================
	if c, _ := e.call("POST", api+"/chats/"+newChat()+"/messages", tok, map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}); c != 200 || contains(toolNames(e.last()), "code_run") {
		t.Fatalf("没有节点时不应提供沙箱工具")
	}
	rt := &fakeRT{}
	var agent http.Handler
	var amu sync.Mutex
	agentSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		amu.Lock()
		if agent == nil { // 令牌由后端生成：用第一次请求带来的令牌建立 agent
			agent = sandbox.NewAgentHandler(rt, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		}
		h := agent
		amu.Unlock()
		h.ServeHTTP(w, r)
	}))
	code, b = e.call("POST", api+"/platform/sandbox-nodes", tok, map[string]any{"name": "node-1", "endpoint": agentSrv.URL})
	if code != 201 {
		t.Fatalf("注册节点: %d %s", code, b)
	}
	node := jsonOf[struct{ ID, Token string }](b)
	if len(node.Token) < 32 {
		t.Fatalf("应返回令牌: %s", b)
	}
	if !strings.Contains(string(mustBody(e.call("GET", api+"/platform/sandbox-nodes", tok, nil))), `"status":"ok"`) || strings.Contains(string(mustBody(e.call("GET", api+"/platform/sandbox-nodes", tok, nil))), node.Token) {
		t.Fatal("节点应健康且列表不泄露令牌")
	}

	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api+"/me", tok, nil))).ID
	s = e.streamChat(tok, newChat(), map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if !strings.Contains(s, "退出码：0") || !strings.Contains(s, "42") {
		t.Fatalf("code_run 结果不对:\n%s", s)
	}
	if len(rt.ensured) == 0 || rt.ensured[0].Workspace != uid || !rt.ensured[0].Network {
		t.Fatalf("应以用户 ID 作为工作区且默认允许出网: %+v", rt.ensured)
	}
	// 管理端把 sandbox 设置里的 network 关掉后，新创建 / 唤醒的沙箱应无网络，之后恢复默认
	_, _ = e.s.DB.Exec(context.Background(), `INSERT INTO settings (key,value) VALUES ('sandbox','{"network":false}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)
	e.streamChat(tok, newChat(), map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if last := rt.ensured[len(rt.ensured)-1]; last.Workspace != uid || last.Network {
		t.Fatalf("设置里 network=false 时应无网络: %+v", last)
	}
	_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM settings WHERE key='sandbox'`)
	if rt.files["/workspace/.run/main.py"] != "print(42)" {
		t.Fatalf("代码应写入沙箱: %v", rt.files)
	}
	sbs := string(mustBody(e.call("GET", api+"/platform/sandboxes", tok, nil)))
	if !strings.Contains(sbs, `"status":"running"`) || !strings.Contains(sbs, "a@x.com") {
		t.Fatalf("沙箱列表: %s", sbs)
	}
	if c, b := e.call("GET", api+"/sandbox/files?path=.run/main.py", tok, nil); c != 200 || string(b) != "print(42)" {
		t.Fatalf("下载沙箱文件: %d %q", c, b)
	}
	// load_skill 在有沙箱时会把技能文件推进去
	e.streamChat(tok, newChat(), map[string]any{"text": "use skill", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if rt.files["/workspace/.skills/pdf-helper/scripts/run.py"] != "print('hi')" {
		t.Fatalf("技能文件应推送到沙箱: %v", rt.files)
	}

	ctx := context.Background()
	// 闲置 → 休眠 → 再用时唤醒
	_, _ = e.s.DB.Exec(ctx, `UPDATE sandboxes SET last_used_at=now()-interval '20 minutes'`)
	e.s.sweepSandboxes(ctx)
	if len(rt.stopped) != 1 {
		t.Fatalf("闲置沙箱应被休眠: %v", rt.stopped)
	}
	before := len(rt.ensured)
	e.streamChat(tok, newChat(), map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if len(rt.ensured) <= before || !strings.Contains(string(mustBody(e.call("GET", api+"/platform/sandboxes", tok, nil))), `"status":"running"`) {
		t.Fatal("再次使用应唤醒沙箱")
	}
	// 休眠超过 24 小时 → 回收容器；用户随后得到新沙箱，但工作区标识不变
	_, _ = e.s.DB.Exec(ctx, `UPDATE sandboxes SET status='sleeping', last_used_at=now()-interval '25 hours'`)
	e.s.sweepSandboxes(ctx)
	if len(rt.removed) != 1 {
		t.Fatalf("应回收过期沙箱: %v", rt.removed)
	}
	e.streamChat(tok, newChat(), map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if last := rt.ensured[len(rt.ensured)-1]; last.Workspace != uid || last.ID == rt.removed[0] {
		t.Fatalf("回收后应创建新沙箱并沿用工作区: %+v", last)
	}
	// 管理员强制回收
	id := jsonOf[struct{ Data []struct{ ID string } }](mustBody(e.call("GET", api+"/platform/sandboxes", tok, nil))).Data[0].ID
	if c, _ := e.call("POST", api+"/platform/sandboxes/"+id+"/reclaim", tok, nil); c != 204 || len(rt.removed) != 2 {
		t.Fatalf("强制回收失败: %d %v", c, rt.removed)
	}
	// 套餐关闭沙箱
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO plans (name, features) VALUES ('无沙箱', '{"sandbox": false}')`)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) SELECT $1, id, now()+interval '1 day' FROM plans WHERE name='无沙箱'`, uid)
	e.streamChat(tok, newChat(), map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if contains(toolNames(e.last()), "code_run") {
		t.Fatal("套餐关闭沙箱后不应提供工具")
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM subscriptions`)
	// 节点掉线 → 标记 down，不再提供工具
	agentSrv.Close()
	e.s.checkNode(ctx, node.ID)
	if !strings.Contains(string(mustBody(e.call("GET", api+"/platform/sandbox-nodes", tok, nil))), `"status":"down"`) {
		t.Fatal("掉线节点应标记 down")
	}
	e.streamChat(tok, newChat(), map[string]any{"text": "run code", "model": "demo", "tools": []string{"sandbox"}}, nil)
	if contains(toolNames(e.last()), "code_run") {
		t.Fatal("节点不可用时不应提供沙箱工具")
	}
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}
