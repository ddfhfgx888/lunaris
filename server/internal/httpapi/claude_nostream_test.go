package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// sseShape 把一次生成的 SSE 提炼成可比较的形状：事件名序列、正文、usage 事件的 token 数。
func sseShape(sse string) (names, text, usage string) {
	var ns []string
	var tx strings.Builder
	for _, ev := range parseSSE(sse) {
		ns = append(ns, ev.Event)
		switch ev.Event {
		case "delta.text":
			var d struct{ Text string }
			_ = json.Unmarshal([]byte(ev.Data), &d)
			tx.WriteString(d.Text)
		case "usage":
			var d map[string]any
			_ = json.Unmarshal([]byte(ev.Data), &d)
			usage = jsonStr(map[string]any{"in": d["inputTokens"], "out": d["outputTokens"], "cached": d["cachedInputTokens"], "write": d["cacheWriteTokens"]})
		}
	}
	return strings.Join(ns, ","), tx.String(), usage
}

func jsonStr(v any) string { b, _ := json.Marshal(v); return string(b) }

func setNoStreamSwitch(t *testing.T, e *env, tok string, enabled bool) {
	if c, b := e.call("PUT", api5+"/platform/settings/claude_nostream_after_tools", tok, map[string]any{"enabled": enabled}); c >= 300 {
		t.Fatalf("设置开关: %d %s", c, b)
	}
}

func TestClaudeNoStreamAfterTools(t *testing.T) {
	e, up, tok, chat := scriptEnv(t)
	run := func(model string) (string, []scriptReq) {
		n := len(up.list())
		s := e.streamChat(tok, chat, map[string]any{"text": "go 请执行", "model": model, "root": true}, nil)
		return s, up.list()[n:]
	}

	// 1) Claude 路线 + 开关默认开启：第一轮 stream=true，工具后续轮（含最终回答）stream=false
	sCl, reqs := run("cl")
	if len(reqs) != 3 {
		t.Fatalf("应有 3 次上游调用: %d\n%s", len(reqs), sCl)
	}
	for i, want := range []struct {
		stream bool
		last   string
	}{{true, "user"}, {false, "tool"}, {false, "tool"}} {
		if reqs[i].Stream != want.stream || reqs[i].LastRole != want.last || reqs[i].Model != "claude-haiku-4-5" {
			t.Fatalf("第 %d 次请求 stream=%v last=%s model=%s，期望 stream=%v last=%s", i+1, reqs[i].Stream, reqs[i].LastRole, reqs[i].Model, want.stream, want.last)
		}
	}
	if _, has := reqs[1].Body["stream_options"]; has {
		t.Fatal("非流式请求不应带 stream_options")
	}

	// 2) 关闭开关：全部恢复流式；事件序列、正文、usage（含缓存读写）与开启时完全一致
	setNoStreamSwitch(t, e, tok, false)
	sOff, reqs := run("cl")
	for i, r := range reqs {
		if !r.Stream {
			t.Fatalf("开关关闭后第 %d 次请求应为流式", i+1)
		}
	}
	// 3) 非 Claude 模型不受影响（开关开启）
	setNoStreamSwitch(t, e, tok, true)
	sGpt, reqs := run("gp")
	for i, r := range reqs {
		if !r.Stream {
			t.Fatalf("非 Claude 模型第 %d 次请求应为流式", i+1)
		}
	}
	n1, t1, u1 := sseShape(sCl)
	n2, t2, u2 := sseShape(sOff)
	n3, t3, u3 := sseShape(sGpt)
	if n1 != n2 || n1 != n3 || t1 != t2 || t1 != t3 || u1 != u2 || u1 != u3 {
		t.Fatalf("事件序列 / 正文 / usage 应一致:\n非流式:%s | %q | %s\n流式  :%s | %q | %s\ngpt   :%s | %q | %s", n1, t1, u1, n2, t2, u2, n3, t3, u3)
	}
	if t1 != "R1文本\n\nR2文本\n\nFINAL回答" {
		t.Fatalf("正文不对: %q", t1)
	}
	// usage：10+100+100 输入、2+10+10 输出、缓存读 60+60、写 20+20
	if u1 != `{"cached":120,"in":210,"out":22,"write":40}` {
		t.Fatalf("usage 汇总不对: %s", u1)
	}
}

func TestClaudeNoStreamSettingValidation(t *testing.T) {
	e, _, tok, _ := scriptEnv(t)
	for _, bad := range []any{map[string]any{}, "yes", map[string]any{"enabled": "no"}} {
		if c, _ := e.call("PUT", api5+"/platform/settings/claude_nostream_after_tools", tok, bad); c != 400 {
			t.Fatalf("非法值 %v 应 400，实际 %d", bad, c)
		}
	}
	setNoStreamSwitch(t, e, tok, false)
	c, b := e.call("GET", api5+"/platform/settings", tok, nil)
	var all map[string]json.RawMessage
	_ = json.Unmarshal(b, &all)
	if c != 200 || string(all["claude_nostream_after_tools"]) != `{"enabled":false}` {
		t.Fatalf("应能读回设置: %d %s", c, all["claude_nostream_after_tools"])
	}
	if e.s.claudeNoStreamAfterTools(t.Context()) {
		t.Fatal("关闭后应返回 false")
	}
}

func TestClaudeNoStreamKeepAliveAndFailover(t *testing.T) {
	old := sseKeepAliveEvery
	sseKeepAliveEvery = 30 * time.Millisecond
	t.Cleanup(func() { sseKeepAliveEvery = old })

	e, up, tok, chat := scriptEnv(t)
	up.mu.Lock()
	up.delay = 250 * time.Millisecond
	up.mu.Unlock()
	s := e.streamChat(tok, chat, map[string]any{"text": "go 请执行", "model": "cl", "root": true}, nil)
	if !strings.Contains(s, ": ping") {
		t.Fatalf("非流式等待期间应发送 SSE 心跳:\n%s", s)
	}
	if strings.Contains(strings.ReplaceAll(s, ": ping", ""), "ping") || !strings.Contains(s, "event: message.end") {
		t.Fatalf("心跳不应影响事件: %s", s)
	}

	// 非流式调用失败（5xx）：按现有逻辑作为错误结束，且事件协议与流式失败一致
	up.mu.Lock()
	up.delay, up.failNS = 0, true
	up.mu.Unlock()
	s = e.streamChat(tok, chat, map[string]any{"text": "go 请执行", "model": "cl", "root": true}, nil)
	if !strings.Contains(s, "event: error") || !strings.Contains(s, "上游服务暂时不可用") || !strings.Contains(s, "event: message.end") {
		t.Fatalf("非流式失败应以 error 事件结束:\n%s", s)
	}
}

func TestIsClaudeUpstream(t *testing.T) {
	for _, n := range []string{"claude-3-5-sonnet", "us.anthropic.claude-haiku-4-5", "Claude-Opus", "fable-1", "my-sonnet", "HAIKU"} {
		if !isClaudeUpstream(n) {
			t.Errorf("%s 应判为 Claude 路线", n)
		}
	}
	for _, n := range []string{"gpt-4o", "deepseek-chat", "qwen-max", "up"} {
		if isClaudeUpstream(n) {
			t.Errorf("%s 不应判为 Claude 路线", n)
		}
	}
}
