package httpapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

// 云端高级编码（engine = pi）的端到端测试：没有真实的 Pi，用“假 Pi”——按 Pi RPC 协议（stdin 收 JSONL 命令、stdout 出 JSONL 事件）
// 吐事件的 Go 函数——经 sandbox agent 的会话进程接口跑完整链路：后端启动进程 → 送 prompt → 事件映射成 SSE → 权限确认 → 落库。
// 假 Pi 还会用注入的代理令牌经 LUNARIS_GATEWAY_URL 真实调用一次 /v1，验证用量记到 source=agent 与会话上。

// fakePiProc 是 fakeRT 的会话进程（管道 + 一个 Go 函数）。
type fakePiProc struct {
	inR, outR, errR *io.PipeReader
	inW, outW, errW *io.PipeWriter
	done            chan struct{}
	code            int
	once            sync.Once
}

func (p *fakePiProc) Stdin() io.WriteCloser { return p.inW }
func (p *fakePiProc) Stdout() io.Reader     { return p.outR }
func (p *fakePiProc) Stderr() io.Reader     { return p.errR }
func (p *fakePiProc) Signal(sig string) error {
	if sig == "TERM" || sig == "KILL" {
		p.once.Do(func() { _ = p.inR.CloseWithError(io.EOF) })
	}
	return nil
}
func (p *fakePiProc) Wait() int { <-p.done; return p.code }

// fakePiRun 由测试设置：假 Pi 的行为。
var (
	fakePiMu    sync.Mutex
	fakePiRun   func(spec sandbox.ProcSpec, in *bufio.Scanner, out func(any), errw io.Writer) int
	fakePiSpecs []sandbox.ProcSpec
)

func (f *fakeRT) StartProc(_ context.Context, _ string, spec sandbox.ProcSpec) (sandbox.Proc, error) {
	fakePiMu.Lock()
	run := fakePiRun
	fakePiSpecs = append(fakePiSpecs, spec)
	fakePiMu.Unlock()
	p := &fakePiProc{done: make(chan struct{})}
	p.inR, p.inW = io.Pipe()
	p.outR, p.outW = io.Pipe()
	p.errR, p.errW = io.Pipe()
	go func() {
		var mu sync.Mutex
		out := func(v any) {
			b, _ := json.Marshal(v)
			mu.Lock()
			_, _ = p.outW.Write(append(b, '\n'))
			mu.Unlock()
		}
		sc := bufio.NewScanner(p.inR)
		sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
		p.code = run(spec, sc, out, p.errW)
		p.outW.Close()
		p.errW.Close()
		close(p.done)
	}()
	return p, nil
}

type obj = map[string]any

// standardFakePi：一轮 prompt → 文本 → bash 工具（ask 档先请求确认）→ edit 工具（带 patch）→ 文本 → agent_end → agent_settled（与真实 Pi 1.5.0 的顺序一致）。
// hang：等 abort，按真实 Pi 回 message_end{stopReason:aborted} → agent_end → agent_settled{aborted:true} → abort 的 response；
// retry：agent_end 之后还有自动重试与新的正文，最后才 agent_settled；nosettle：只有 agent_end（走兜底超时）。
// 消息为 hang 时只发 agent_start，等 abort；为 crash 时写 stderr 后退出码 1。
func standardFakePi(t *testing.T) func(spec sandbox.ProcSpec, in *bufio.Scanner, out func(any), errw io.Writer) int {
	return func(spec sandbox.ProcSpec, in *bufio.Scanner, out func(any), errw io.Writer) int {
		next := func() obj {
			if !in.Scan() {
				return nil
			}
			var m obj
			_ = json.Unmarshal(in.Bytes(), &m)
			return m
		}
		cmd := next()
		if cmd == nil || cmd["type"] != "prompt" {
			return 2
		}
		msg, _ := cmd["message"].(string)
		out(obj{"type": "response", "command": "prompt", "success": true})
		out(obj{"type": "agent_start"})
		switch msg {
		case "hang":
			out(obj{"type": "message_start", "message": obj{"role": "assistant"}})
			out(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "开始…"}})
			for c := next(); c != nil; c = next() {
				if c["type"] == "abort" {
					out(obj{"type": "message_end", "message": obj{"role": "assistant", "stopReason": "aborted", "errorMessage": "Request was aborted"}})
					out(obj{"type": "agent_end"})
					out(obj{"type": "agent_settled", "aborted": true})
					out(obj{"type": "response", "command": "abort", "success": true})
					break
				}
			}
			next() // 等关闭
			return 0
		case "retry", "nosettle":
			out(obj{"type": "message_start", "message": obj{"role": "assistant"}})
			out(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "第一次"}})
			out(obj{"type": "agent_end"})
			if msg == "retry" {
				time.Sleep(30 * time.Millisecond)
				out(obj{"type": "auto_retry_start", "attempt": 1})
				out(obj{"type": "agent_start"})
				out(obj{"type": "message_start", "message": obj{"role": "assistant"}})
				out(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "重试成功"}})
				out(obj{"type": "message_end", "message": obj{"role": "assistant", "stopReason": "stop"}})
				out(obj{"type": "auto_retry_end"})
				out(obj{"type": "agent_end"})
				out(obj{"type": "agent_settled", "aborted": false})
			}
			next()
			return 0
		case "crash":
			_, _ = io.WriteString(errw, "boom: segfault\n")
			return 1
		}
		// 用本轮代理令牌经转发地址真实调用一次 /v1（模型调用都经 Lunaris 网关）
		body, _ := json.Marshal(obj{"model": "gp", "messages": []obj{{"role": "user", "content": "hi"}}})
		req, _ := http.NewRequest("POST", spec.Env["LUNARIS_GATEWAY_URL"]+"/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+spec.Env["LUNARIS_AGENT_TOKEN"])
		req.Header.Set("Content-Type", "application/json")
		if resp, err := http.DefaultClient.Do(req); err != nil || resp.StatusCode != 200 {
			t.Errorf("假 Pi 用代理令牌调用 /v1 失败: %v %v", err, resp)
		} else {
			resp.Body.Close()
		}
		out(obj{"type": "turn_start"})
		out(obj{"type": "message_start", "message": obj{"role": "assistant"}})
		out(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "thinking_delta", "delta": "想一下"}})
		out(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "我先看看。"}})
		out(obj{"type": "message_end", "message": obj{"role": "assistant", "usage": obj{"input": 10, "output": 3, "cacheRead": 4}}})
		out(obj{"type": "tool_execution_start", "toolCallId": "t1", "toolName": "bash", "args": obj{"command": "rm -rf build"}})
		denied := false
		if spec.Env["LUNARIS_PERMISSION"] == "ask" {
			out(obj{"type": "extension_ui_request", "id": "ui1", "method": "confirm", "title": "bash", "message": `{"command":"rm -rf build"}`})
			for c := next(); c != nil; c = next() {
				if c["type"] == "extension_ui_response" && c["id"] == "ui1" {
					denied = c["confirmed"] != true
					break
				}
			}
		}
		if denied {
			out(obj{"type": "tool_execution_end", "toolCallId": "t1", "toolName": "bash", "isError": true, "result": obj{"content": []obj{{"type": "text", "text": "用户拒绝了这次调用"}}}})
		} else {
			out(obj{"type": "tool_execution_update", "toolCallId": "t1", "partialResult": obj{"content": []obj{{"type": "text", "text": "removing…"}}}})
			out(obj{"type": "tool_execution_end", "toolCallId": "t1", "toolName": "bash", "isError": false, "durationMs": 12, "result": obj{"content": []obj{{"type": "text", "text": "done\nok"}}}})
		}
		out(obj{"type": "tool_execution_start", "toolCallId": "t2", "toolName": "edit", "args": obj{"path": "a.go"}})
		out(obj{"type": "tool_execution_end", "toolCallId": "t2", "toolName": "edit", "isError": false,
			"result": obj{"content": []obj{{"type": "text", "text": "Edited a.go"}}, "details": obj{"diff": "1 -old", "patch": "--- a.go\n+++ a.go\n-old\n+new"}}})
		out(obj{"type": "compaction_start"})
		out(obj{"type": "compaction_end"})
		out(obj{"type": "turn_start"})
		out(obj{"type": "message_start", "message": obj{"role": "assistant"}})
		out(obj{"type": "message_update", "assistantMessageEvent": obj{"type": "text_delta", "delta": "完成。"}})
		out(obj{"type": "message_end", "message": obj{"role": "assistant", "usage": obj{"input": 20, "output": 5}}})
		out(obj{"type": "agent_end"})
		out(obj{"type": "agent_settled", "aborted": false})
		next() // 等后端关闭标准输入
		return 0
	}
}

func piEnv(t *testing.T) (*env, string, *fakeRT) {
	e, chID, tok := m5Setup(t)
	rt := &fakeRT{}
	var agent http.Handler
	var amu sync.Mutex
	node := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		amu.Lock()
		if agent == nil {
			agent = sandbox.NewAgentHandlerWith(rt, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), sandbox.AgentOptions{GatewayURL: e.srv.URL})
		}
		h := agent
		amu.Unlock()
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(node.Close)
	if c, b := e.call("POST", api5+"/platform/sandbox-nodes", tok, map[string]any{"name": "node-pi", "endpoint": node.URL}); c != 201 {
		t.Fatalf("注册节点: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "gp", "channelId": chID, "upstreamName": "gpt-test"}); c != 201 {
		t.Fatalf("模型: %d %s", c, b)
	}
	up := &scriptUp{}
	e.mu.Lock()
	e.hook = up.handle
	e.mu.Unlock()
	fakePiMu.Lock()
	fakePiRun, fakePiSpecs = standardFakePi(t), nil
	fakePiMu.Unlock()
	return e, tok, rt
}

func TestPiEngineCloudTurn(t *testing.T) {
	e, tok, rt := piEnv(t)
	// 平台没开放云端时不能建 pi 会话
	if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud", "engine": "pi"}}); c != 400 || errCode(b) != "code.engine_unavailable" {
		t.Fatalf("未开放云端应 400: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/chats", tok, map[string]any{"mode": "code", "code": map[string]any{"environment": "cloud", "engine": "nope"}}); c != 400 {
		t.Fatalf("非法引擎应 400: %d %s", c, b)
	}
	if c, b := e.call("PUT", api5+"/platform/settings/code_engine_pi", tok, map[string]any{"cloud": true}); c >= 300 {
		t.Fatalf("开放云端: %d %s", c, b)
	}
	boot := jsonOf[struct {
		CodeEngines map[string]map[string]bool
	}](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))
	if !boot.CodeEngines["pi"]["cloud"] || !boot.CodeEngines["pi"]["local"] {
		t.Fatalf("bootstrap.codeEngines: %+v", boot)
	}
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto", "engine": "pi"})
	_, _ = e.s.DB.Exec(t.Context(), `DELETE FROM usage_records`)

	s := e.streamChat(tok, cs.ID, map[string]any{"text": "请清理构建目录", "model": "gp"}, nil)
	var names []string
	evs := map[string][]map[string]any{}
	for _, ev := range parseSSE(s) {
		names = append(names, ev.Event)
		var d map[string]any
		_ = json.Unmarshal([]byte(ev.Data), &d)
		evs[ev.Event] = append(evs[ev.Event], d)
	}
	want := []string{"message.start", "delta.reasoning", "delta.text", "tool.call", "tool.progress", "tool.result", "tool.call", "tool.result",
		"status", "status", "delta.text", "delta.text", "usage", "message.end"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("SSE 事件序列不对:\n%v\n%s", names, s)
	}
	if evs["message.start"][0]["engine"] != "pi" || evs["tool.call"][0]["label"] != "执行命令" || evs["tool.call"][0]["name"] != "bash" {
		t.Fatalf("message.start / tool.call 不对: %v %v", evs["message.start"], evs["tool.call"])
	}
	if r := evs["tool.result"][0]; r["output"] != "done\nok" || r["summary"] != "done" || r["error"] != "" || r["durationMs"] != float64(12) {
		t.Fatalf("tool.result 不对: %v", r)
	}
	if r := evs["tool.result"][1]; r["diff"] != "--- a.go\n+++ a.go\n-old\n+new" {
		t.Fatalf("edit 应带 diff: %v", r)
	}
	if st := evs["status"][0]; st["kind"] != "compacting" {
		t.Fatalf("status: %v", st)
	}
	if end := evs["message.end"][0]; end["status"] != "done" {
		t.Fatalf("message.end: %v", end)
	}
	if u := evs["usage"][0]; u["inputTokens"] != float64(34) || u["outputTokens"] != float64(8) || u["cachedInputTokens"] != float64(4) {
		t.Fatalf("usage（展示）不对: %v", u)
	}

	// 启动参数：工作目录、令牌、转发、权限档
	fakePiMu.Lock()
	spec := fakePiSpecs[len(fakePiSpecs)-1]
	fakePiMu.Unlock()
	if spec.Dir != "/workspace/sessions/"+cs.ID[:8] || !strings.HasPrefix(spec.Env["LUNARIS_AGENT_TOKEN"], "lxa-") || spec.Env["LUNARIS_GATEWAY_URL"] != e.srv.URL ||
		spec.Env["LUNARIS_PERMISSION"] != "auto" || !slices.Contains(spec.Cmd, "rpc") || !slices.Contains(spec.Cmd, "gp") {
		t.Fatalf("启动参数不对: %+v", spec)
	}
	// models.json 模板写进了沙箱，且不含令牌
	var tpl string
	rt.mu.Lock()
	for k, v := range rt.files {
		if strings.HasSuffix(k, "/models.json.tpl") {
			tpl = v
		}
	}
	rt.mu.Unlock()
	if !strings.Contains(tpl, `"__LUNARIS_GATEWAY__/v1"`) || strings.Contains(tpl, "lxa-") {
		t.Fatalf("models.json 模板不对: %s", tpl)
	}

	// 落库：正文、思考、步骤、引擎标记
	var raw []byte
	var status string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT content, status FROM messages WHERE chat_id=$1 AND role='assistant'`, cs.ID).Scan(&raw, &status); err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Text, Reasoning, Engine string
		Steps                   []step
	}
	_ = json.Unmarshal(raw, &saved)
	if status != "done" || saved.Text != "我先看看。\n\n完成。" || saved.Reasoning != "想一下" || saved.Engine != "pi" || len(saved.Steps) != 2 || saved.Steps[0].Output != "done\nok" {
		t.Fatalf("落库内容不对: %s %s", status, raw)
	}
	// 计费：/v1 的调用记到 source=agent、本会话；本轮令牌结束后已撤销
	var src, chatID string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT source, chat_id::text FROM usage_records`).Scan(&src, &chatID); err != nil || src != "agent" || chatID != cs.ID {
		t.Fatalf("用量记录不对: %v %s %s", err, src, chatID)
	}
	var live int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM agent_tokens WHERE chat_id=$1 AND revoked_at IS NULL`, cs.ID).Scan(&live)
	if live != 0 {
		t.Fatal("本轮令牌应在结束后撤销")
	}

	// 进程异常退出：以 error 结束并带 stderr
	s = e.streamChat(tok, cs.ID, map[string]any{"text": "crash", "model": "gp"}, nil)
	if !strings.Contains(s, "event: error") || !strings.Contains(s, "boom: segfault") || !strings.Contains(s, `"status":"error"`) {
		t.Fatalf("进程异常应以 error 结束:\n%s", s)
	}
}

func TestPiEngineAskAndStop(t *testing.T) {
	e, tok, _ := piEnv(t)
	e.call("PUT", api5+"/platform/settings/code_engine_pi", tok, map[string]any{"cloud": true})
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "ask", "engine": "pi"})

	// ask 档：lunaris-guard 的确认请求变成 tool.confirm；用户拒绝 → Pi 收到 confirmed=false
	deny := false
	s := e.streamChat(tok, cs.ID, map[string]any{"text": "请清理构建目录", "model": "gp"}, func(id string) *bool {
		if id != "ui1" {
			t.Errorf("确认 id 应为扩展请求 id: %s", id)
		}
		return &deny
	})
	var confirm map[string]any
	for _, ev := range parseSSE(s) {
		if ev.Event == "tool.confirm" {
			_ = json.Unmarshal([]byte(ev.Data), &confirm)
		}
	}
	if confirm == nil || confirm["name"] != "bash" || confirm["label"] != "高级编码 · 执行命令" || fmt.Sprint(confirm["args"]) != "map[command:rm -rf build]" {
		t.Fatalf("tool.confirm 不对: %v\n%s", confirm, s)
	}
	if !strings.Contains(s, "用户拒绝了这次调用") || !strings.Contains(s, `"status":"done"`) {
		t.Fatalf("拒绝后 Pi 应收到拦截并继续: %s", s)
	}

	// 停止：客户端断开 → 后端发 abort → Pi 结束本轮，消息记为 stopped
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, _ := json.Marshal(map[string]any{"text": "hang", "model": "gp"})
	req, _ := http.NewRequestWithContext(ctx, "POST", e.srv.URL+api5+"/chats/"+cs.ID+"/messages", bytes.NewReader(b))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if strings.Contains(sc.Text(), "开始") {
			cancel()
			break
		}
	}
	resp.Body.Close()
	deadline := time.Now().Add(5 * time.Second)
	var status string
	for time.Now().Before(deadline) {
		_ = e.s.DB.QueryRow(t.Context(), `SELECT status FROM messages m WHERE chat_id=$1 AND role='assistant' AND content->>'text' LIKE '开始%'`, cs.ID).Scan(&status)
		if status == "stopped" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if status != "stopped" {
		t.Fatalf("停止后消息应记为 stopped，实际 %q", status)
	}
	// 同一会话可以继续下一轮（忙碌标记已清除）
	// 消息落库略早于忙碌标记清除，紧接着发送可能短暂返回 code.busy
	var again string
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		again = e.streamChat(tok, cs.ID, map[string]any{"text": "crash", "model": "gp"}, nil)
		if !strings.Contains(again, "code.busy") || time.Now().After(end) {
			break
		}
	}
	if !strings.Contains(again, "event: message.end") {
		t.Fatalf("停止后应能继续: %s", again)
	}
}

func TestEngineMessagesLocal(t *testing.T) {
	e, tok, _ := piEnv(t)
	local := e.codeChat(t, tok, map[string]any{"environment": "local", "permission": "auto", "engine": "pi"})
	cloudBuiltin := e.codeChat(t, tok, map[string]any{"environment": "local", "permission": "auto"})
	// 本机 pi 会话不能由后端驱动
	if s := e.streamChat(tok, local.ID, map[string]any{"text": "hi", "model": "gp"}, nil); !strings.Contains(s, "code.engine_local") {
		t.Fatalf("本机 pi 会话发消息应 409 code.engine_local: %s", s)
	}
	body := map[string]any{"userText": "加个测试", "text": "已添加。", "model": "gp", "inputTokens": 5, "outputTokens": 2,
		"steps": []any{map[string]any{"id": "c1", "name": "bash", "args": map[string]any{"command": "go test"}, "summary": "ok", "output": "PASS"}}}
	if c, b := e.call("POST", api5+"/chats/"+cloudBuiltin.ID+"/engine-messages", tok, body); c != 400 {
		t.Fatalf("内置引擎会话不能写回: %d %s", c, b)
	}
	c, b := e.call("POST", api5+"/chats/"+local.ID+"/engine-messages", tok, body)
	if c != 201 {
		t.Fatalf("写回: %d %s", c, b)
	}
	chat := jsonOf[struct {
		Title    string
		Messages []struct {
			Role    string
			Content map[string]any
		}
	}](mustBody(e.call("GET", api5+"/chats/"+local.ID, tok, nil)))
	if chat.Title != "s" || len(chat.Messages) != 2 || chat.Messages[1].Content["text"] != "已添加。" || chat.Messages[1].Content["engine"] != "pi" {
		t.Fatalf("写回后的对话不对: %+v", chat)
	}
}

func TestPiModelsJSONAndArgs(t *testing.T) {
	raw := piModelsJSON(&modelInfo{Slug: "gp", DisplayName: "GP", ContextWindow: 1000, MaxOutput: 100})
	var generic map[string]map[string]map[string]any
	if err := json.Unmarshal(raw, &generic); err != nil {
		t.Fatal(err)
	}
	p := generic["providers"]["lunaris"]
	if k, _ := p["apiKey"].(string); !strings.HasPrefix(k, "$") || k != "$LUNARIS_AGENT_TOKEN" {
		t.Fatalf("apiKey 必须写成 $LUNARIS_AGENT_TOKEN（裸名字会被当字面量）: %v", p["apiKey"])
	}
	if p["baseUrl"] != "__LUNARIS_GATEWAY__/v1" || p["api"] != "openai-completions" {
		t.Fatalf("provider 不对: %v", p)
	}
	a := piArgs("/w/.lunaris/pi/x", "gp", "plan", "guide")
	for _, f := range []string{"--no-approve", "--no-mcp", "-ns", "-np", "--no-themes", "-ne", "--offline", "-nc", "--continue"} {
		if !slices.Contains(a, f) {
			t.Fatalf("缺少开关 %s: %v", f, a)
		}
	}
	if i := slices.Index(a, "--tools"); i < 0 || a[i+1] != "read,grep,find,ls" {
		t.Fatalf("plan 档应只开只读工具: %v", a)
	}
	if slices.Contains(piArgs("/w", "gp", "auto", "g"), "--tools") {
		t.Fatal("auto 档不限工具")
	}
}

// agent_end 之后还有重试 / 新正文：只认 agent_settled 收尾；没有 agent_settled 时走兜底超时。
func TestPiEngineSettleAfterEnd(t *testing.T) {
	old := piSettleWait
	piSettleWait = 300 * time.Millisecond
	t.Cleanup(func() { piSettleWait = old })
	e, tok, _ := piEnv(t)
	e.call("PUT", api5+"/platform/settings/code_engine_pi", tok, map[string]any{"cloud": true})
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto", "engine": "pi"})
	s := e.streamChat(tok, cs.ID, map[string]any{"text": "retry", "model": "gp"}, nil)
	if !strings.Contains(s, "重试成功") || !strings.Contains(s, `"status":"done"`) || strings.Contains(s, "event: error") {
		t.Fatalf("agent_end 之后的重试内容应保留且以 done 结束:\n%s", s)
	}
	start := time.Now()
	s = e.streamChat(tok, cs.ID, map[string]any{"text": "nosettle", "model": "gp"}, nil)
	if !strings.Contains(s, "event: message.end") || time.Since(start) < 250*time.Millisecond {
		t.Fatalf("没有 agent_settled 时应在兜底超时后收尾: %v\n%s", time.Since(start), s)
	}
}

func TestPiMapperAborted(t *testing.T) {
	m := newPiMapper(func(string, any) {})
	m.handle(map[string]any{"type": "message_end", "message": map[string]any{"role": "assistant", "stopReason": "aborted", "errorMessage": "Request was aborted"}})
	if m.handle(map[string]any{"type": "agent_end"}) || !m.ended {
		t.Fatal("agent_end 不应结束本轮，只记下 ended")
	}
	if !m.handle(map[string]any{"type": "agent_settled", "aborted": true}) || !m.aborted || m.errMsg != "" {
		t.Fatalf("agent_settled{aborted} 应结束本轮且不算错误: %+v", m)
	}
}
