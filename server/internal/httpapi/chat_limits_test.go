package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 假上游：用户消息含“截断测试”时返回很长的思考 + 一段正文 + finish_reason=length（流式与非流式都支持），并记录请求体。
type truncUp struct {
	mu   sync.Mutex
	last map[string]any
}

func (u *truncUp) handle(w http.ResponseWriter, _ *http.Request, body map[string]any) bool {
	ms, _ := body["messages"].([]any)
	if len(ms) == 0 {
		return false
	}
	lastUser := ""
	for _, m := range ms {
		if mm := m.(map[string]any); mm["role"] == "user" {
			lastUser = fmt.Sprint(mm["content"])
		}
	}
	if !strings.Contains(lastUser, "截断测试") && !strings.Contains(lastUser, continuePrompt) {
		return false
	}
	u.mu.Lock()
	u.last = body
	u.mu.Unlock()
	finish := "length"
	if strings.Contains(lastUser, continuePrompt) {
		finish = "stop"
	}
	think := strings.Repeat("推理步骤。", 4000) // 约 2 万字的思考
	if st, _ := body["stream"].(bool); !st {
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "第一部分", "reasoning_content": think}, "finish_reason": finish}},
			"usage": map[string]any{"prompt_tokens": 10, "completion_tokens": 32000}})
		return true
	}
	w.Header().Set("Content-Type", "text/event-stream")
	tb, _ := json.Marshal(think)
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":%s}}]}\n\n", tb)
	fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"第一部分\"}}]}\n\n")
	fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{},\"finish_reason\":%q}]}\n\n", finish)
	fmt.Fprint(w, "data: {\"choices\":[],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":32000}}\n\n")
	fmt.Fprint(w, "data: [DONE]\n\n")
	return true
}

func (u *truncUp) body() map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.last
}

func TestTruncatedAnswerMarkedAndMaxTokensDefault(t *testing.T) {
	e, chID, tok := m5Setup(t)
	up := &truncUp{}
	e.mu.Lock()
	e.hook = up.handle
	e.mu.Unlock()
	// Claude 路线、没有配置 maxOutput 的模型
	if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "son", "channelId": chID, "upstreamName": "claude-sonnet-4-5"}); c != 201 {
		t.Fatalf("创建模型: %d %s", c, b)
	}
	chat := newChat5(e, tok)
	s := e.streamChat(tok, chat, map[string]any{"text": "截断测试：写一篇很长的文章", "model": "son"}, nil)
	var end map[string]any
	reasoningLen := 0
	for _, ev := range parseSSE(s) {
		switch ev.Event {
		case "message.end":
			_ = json.Unmarshal([]byte(ev.Data), &end)
		case "delta.reasoning":
			var d struct{ Text string }
			_ = json.Unmarshal([]byte(ev.Data), &d)
			reasoningLen += len([]rune(d.Text))
		}
	}
	if end["status"] != "done" || end["truncated"] != true {
		t.Fatalf("finish_reason=length 应在 message.end 带 truncated:true: %v", end)
	}
	if reasoningLen != 20000 {
		t.Fatalf("长思考应完整转发: %d", reasoningLen)
	}
	if b := up.body(); b["max_tokens"] != float64(claudeDefaultMaxOut) {
		t.Fatalf("Claude 路线没配置 maxOutput 时应给 %d: %v", claudeDefaultMaxOut, b["max_tokens"])
	}
	var raw []byte
	_ = e.s.DB.QueryRow(t.Context(), `SELECT content FROM chats c JOIN messages m ON m.id=c.current_leaf_id WHERE c.id=$1`, chat).Scan(&raw)
	var saved struct {
		Text      string
		Reasoning string
		Truncated bool
	}
	_ = json.Unmarshal(raw, &saved)
	if !saved.Truncated || saved.Text != "第一部分" || len([]rune(saved.Reasoning)) != 20000 {
		t.Fatalf("落库的消息应带 truncated 与完整思考: truncated=%v text=%q reasoning=%d", saved.Truncated, saved.Text, len([]rune(saved.Reasoning)))
	}
	// “继续生成”：作为新的用户消息发送，正常结束后不再标记截断
	s = e.streamChat(tok, chat, map[string]any{"text": continuePrompt, "model": "son"}, nil)
	if strings.Contains(s, `"truncated":true`) || !strings.Contains(s, `"status":"done"`) {
		t.Fatalf("续写正常结束不应带 truncated:\n%s", s[max(0, len(s)-400):])
	}
	// 非流式同样识别 finish_reason
	evs, err := gateway.ParseResponse([]byte(`{"choices":[{"message":{"content":"x"},"finish_reason":"max_tokens"}]}`))
	if err != nil || len(evs) != 2 || !gateway.Truncated(evs[1].FinishReason) {
		t.Fatalf("非流式应给出 finish_reason 事件: %+v %v", evs, err)
	}
}

func TestDefaultMaxTokens(t *testing.T) {
	budget := &gateway.ReasoningParam{Param: "thinking_budget", Value: 30000}
	cases := []struct {
		name string
		mi   modelInfo
		up   string
		rp   *gateway.ReasoningParam
		in   int
		want int
	}{
		{"按 maxOutput", modelInfo{MaxOutput: 16000}, "gpt-x", nil, 100, 16000},
		{"超大 maxOutput 封顶", modelInfo{MaxOutput: 64000}, "gpt-x", nil, 100, maxDefaultOut},
		{"未知厂商不传", modelInfo{}, "deepseek-chat", nil, 100, 0},
		{"Claude 默认", modelInfo{}, "us.anthropic.claude-opus-4-1", nil, 100, claudeDefaultMaxOut},
		{"Claude 3.5", modelInfo{}, "claude-3-5-haiku-latest", nil, 100, claudeLegacyMaxOut},
		{"Claude 3.7 不算旧款", modelInfo{}, "claude-3-7-sonnet", nil, 100, claudeDefaultMaxOut},
		{"思考预算留出正文", modelInfo{MaxOutput: 32000}, "claude-x", budget, 100, 30000 + budgetHeadroom},
		{"受上下文窗口限制", modelInfo{MaxOutput: 64000, ContextWindow: 128000}, "x", nil, 100000, 128000 - 100000 - contextSafetyMargin},
		{"窗口几乎用满时保底", modelInfo{MaxOutput: 64000, ContextWindow: 128000}, "x", nil, 127900, minDefaultMaxOut},
	}
	for _, c := range cases {
		if got := defaultMaxTokens(&c.mi, c.up, c.rp, c.in); got != c.want {
			t.Errorf("%s: got %d want %d", c.name, got, c.want)
		}
	}
	explicit := 999999
	req := gateway.Request{Model: "claude-x"}
	applyMaxTokens(&req, &modelInfo{MaxOutput: 8000}, &explicit, nil, 0)
	if req.MaxTokens != 8000 {
		t.Fatalf("显式值应夹到 maxOutput: %d", req.MaxTokens)
	}
}

type recSink struct {
	mu    sync.Mutex
	pings int
	evs   int
}

func (r *recSink) send(string, any) { r.mu.Lock(); r.evs++; r.mu.Unlock() }
func (r *recSink) keepAlive()       { r.mu.Lock(); r.pings++; r.mu.Unlock() }

// 心跳：长时间没有输出（工具执行、生图等待）时按间隔发；有输出时不额外发。
func TestKeepAliveSink(t *testing.T) {
	old := sseKeepAliveEvery
	sseKeepAliveEvery = 40 * time.Millisecond
	t.Cleanup(func() { sseKeepAliveEvery = old })
	r := &recSink{}
	ev, stop := startKeepAlive(r)
	time.Sleep(150 * time.Millisecond)
	stop()
	r.mu.Lock()
	n := r.pings
	r.mu.Unlock()
	if n < 2 || n > 5 {
		t.Fatalf("空闲 150ms、间隔 40ms 应有 2~4 次心跳: %d", n)
	}
	r2 := &recSink{}
	ev, stop = startKeepAlive(r2)
	for i := 0; i < 10; i++ {
		ev.send("delta.text", nil)
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	if r2.pings != 0 || r2.evs != 10 {
		t.Fatalf("持续有输出时不应发心跳: pings=%d evs=%d", r2.pings, r2.evs)
	}
	_ = ev
}
