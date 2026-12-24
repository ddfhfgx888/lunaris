package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// scriptUp 是按脚本回复的假上游，流式与非流式返回同样的内容，并记录每次请求：
//   - 用户消息含 "go" 且还没有 tool 消息：文本 "R1文本" + 并行调用 A、B；
//   - 已有 2 条 tool 消息：文本 "R2文本" + 调用 C（第二个工具轮次）；
//   - 已有 3 条 tool 消息：最终回答 "FINAL回答"；
//   - 其它：回复 "plain:" + 最后一条用户消息。
type scriptUp struct {
	mu     sync.Mutex
	reqs   []map[string]any
	delay  time.Duration // 非流式响应前的等待（测心跳）
	failNS bool          // 非流式一律返回 500
}

type scriptReq struct {
	Model    string
	Stream   bool
	LastRole string
	Body     map[string]any
}

func (u *scriptUp) list() []scriptReq {
	u.mu.Lock()
	defer u.mu.Unlock()
	var out []scriptReq
	for _, b := range u.reqs {
		ms := b["messages"].([]any)
		st, _ := b["stream"].(bool)
		out = append(out, scriptReq{Model: b["model"].(string), Stream: st, LastRole: ms[len(ms)-1].(map[string]any)["role"].(string), Body: b})
	}
	return out
}

func (u *scriptUp) handle(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
	if _, ok := body["messages"]; !ok {
		return false
	}
	stream, _ := body["stream"].(bool)
	u.mu.Lock()
	u.reqs = append(u.reqs, body)
	delay, failNS := u.delay, u.failNS
	u.mu.Unlock()
	nTool, lastUser := 0, ""
	for _, m := range body["messages"].([]any) {
		mm := m.(map[string]any)
		if mm["role"] == "tool" {
			nTool++
		}
		if mm["role"] == "user" {
			if s, ok := mm["content"].(string); ok {
				lastUser = s
			}
		}
	}
	type call struct{ id, cmd string }
	var text string
	var calls []call
	usage := map[string]any{"prompt_tokens": 100, "completion_tokens": 10, "cache_read_input_tokens": 60, "cache_creation_input_tokens": 20}
	switch {
	case nTool == 0 && strings.Contains(lastUser, "go"):
		text, calls = "R1文本", []call{{"toolu_bdrk_A", "echo hello-A"}, {"toolu_bdrk_B", "echo hello-B"}}
		usage = map[string]any{"prompt_tokens": 10, "completion_tokens": 2}
	case nTool == 2:
		text, calls = "R2文本", []call{{"toolu_bdrk_C", "echo hello-C"}}
	case nTool == 3:
		text = "FINAL回答"
	default:
		text = "plain:" + lastUser
	}
	if !stream {
		if delay > 0 {
			time.Sleep(delay)
		}
		if failNS {
			http.Error(w, "boom", 500)
			return true
		}
		msg := map[string]any{"role": "assistant", "content": text}
		if len(calls) > 0 {
			var tcs []any
			for _, c := range calls {
				args, _ := json.Marshal(map[string]string{"command": c.cmd})
				tcs = append(tcs, map[string]any{"id": c.id, "type": "function", "function": map[string]any{"name": "sandbox_exec", "arguments": string(args)}})
			}
			msg["tool_calls"] = tcs
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": msg}}, "usage": usage})
		return true
	}
	w.Header().Set("Content-Type", "text/event-stream")
	send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
	tb, _ := json.Marshal(text)
	send(fmt.Sprintf(`{"choices":[{"delta":{"content":%s}}]}`, tb))
	for i, c := range calls {
		args, _ := json.Marshal(map[string]string{"command": c.cmd})
		ab, _ := json.Marshal(string(args))
		send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":%d,"id":%q,"function":{"name":"sandbox_exec","arguments":%s}}]}}]}`, i, c.id, ab))
	}
	ub, _ := json.Marshal(usage)
	send(fmt.Sprintf(`{"choices":[],"usage":%s}`, ub))
	fmt.Fprint(w, "data: [DONE]\n\n")
	return true
}

// scriptEnv 准备好：脚本上游、云端沙箱的 Code 会话、claude 路线模型 cl 与非 claude 模型 gp。
func scriptEnv(t *testing.T) (*env, *scriptUp, string, string) {
	e, chID, tok := m5Setup(t)
	e.codeSandbox(t, tok, &fakeRT{})
	for slug, up := range map[string]string{"cl": "claude-haiku-4-5", "gp": "gpt-test"} {
		if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": slug, "channelId": chID, "upstreamName": up}); c != 201 {
			t.Fatalf("创建模型 %s: %d %s", slug, c, b)
		}
	}
	up := &scriptUp{}
	e.mu.Lock()
	e.hook = up.handle
	e.mu.Unlock()
	cs := e.codeChat(t, tok, map[string]any{"environment": "cloud", "permission": "auto"})
	return e, up, tok, cs.ID
}

func startIDs(t *testing.T, sse string) (userID, asstID string) {
	for _, ev := range parseSSE(sse) {
		if ev.Event == "message.start" {
			var d struct{ UserMessageId, AssistantMessageId string }
			_ = json.Unmarshal([]byte(ev.Data), &d)
			return d.UserMessageId, d.AssistantMessageId
		}
	}
	t.Fatalf("没有 message.start:\n%s", sse)
	return
}

func msgRoles(msgs []any) []string {
	var out []string
	for _, m := range msgs {
		out = append(out, m.(map[string]any)["role"].(string))
	}
	return out
}

// noSystem 去掉开头的 system 消息。
func noSystem(msgs []any) []any {
	if len(msgs) > 0 && msgs[0].(map[string]any)["role"] == "system" {
		return msgs[1:]
	}
	return msgs
}

func TestHistoryReplaysFullToolRounds(t *testing.T) {
	e, up, tok, chat := scriptEnv(t)
	s1 := e.streamChat(tok, chat, map[string]any{"text": "go 请执行", "model": "gp"}, nil)
	u1, a1 := startIDs(t, s1)
	if len(up.list()) != 3 {
		t.Fatalf("第 1 轮应有 3 次上游调用: %d\n%s", len(up.list()), s1)
	}

	// 保存的 steps：round / arguments / output
	var raw []byte
	if err := e.s.DB.QueryRow(t.Context(), `SELECT content FROM messages WHERE id=$1`, a1).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var saved struct {
		Text      string
		Rounds    []string
		FinalText string
		Steps     []step
	}
	_ = json.Unmarshal(raw, &saved)
	if len(saved.Steps) != 3 || saved.Steps[0].Round != 1 || saved.Steps[1].Round != 1 || saved.Steps[2].Round != 2 {
		t.Fatalf("steps 轮次不对: %+v", saved.Steps)
	}
	if saved.Steps[0].ID != "toolu_bdrk_A" || !strings.Contains(saved.Steps[0].Arguments, "echo hello-A") || !strings.Contains(saved.Steps[0].Output, "hello-A") {
		t.Fatalf("steps 缺少 id / arguments / output: %+v", saved.Steps[0])
	}
	if len(saved.Rounds) != 2 || saved.Rounds[0] != "R1文本" || saved.Rounds[1] != "R2文本" || saved.FinalText != "FINAL回答" {
		t.Fatalf("rounds / finalText 不对: %+v", saved)
	}

	// 第 2 轮：上游应收到上一轮完整的 assistant(tool_calls) + tool + ... + 最终回答
	e.streamChat(tok, chat, map[string]any{"text": "第二个问题", "model": "gp", "parentId": a1}, nil)
	all := up.list()
	last := noSystem(all[len(all)-1].Body["messages"].([]any))
	want := []string{"user", "assistant", "tool", "tool", "assistant", "tool", "assistant", "user"}
	if got := msgRoles(last); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("回放的消息序列不对: %v", got)
	}
	m := func(i int) map[string]any { return last[i].(map[string]any) }
	tcs := m(1)["tool_calls"].([]any)
	if m(1)["content"] != "R1文本" || len(tcs) != 2 || tcs[0].(map[string]any)["id"] != "toolu_bdrk_A" || tcs[1].(map[string]any)["id"] != "toolu_bdrk_B" {
		t.Fatalf("第一轮 assistant 不对: %v", m(1))
	}
	if m(2)["tool_call_id"] != "toolu_bdrk_A" || m(3)["tool_call_id"] != "toolu_bdrk_B" ||
		!strings.Contains(m(2)["content"].(string), "hello-A") || !strings.Contains(m(3)["content"].(string), "hello-B") {
		t.Fatalf("tool 消息与调用不对应: %v %v", m(2), m(3))
	}
	if tc := m(4)["tool_calls"].([]any); m(4)["content"] != "R2文本" || len(tc) != 1 || tc[0].(map[string]any)["id"] != "toolu_bdrk_C" ||
		m(5)["tool_call_id"] != "toolu_bdrk_C" || m(6)["content"] != "FINAL回答" || m(6)["tool_calls"] != nil {
		t.Fatalf("第二轮 / 最终回答不对: %v %v %v", m(4), m(5), m(6))
	}
	if args := tcs[0].(map[string]any)["function"].(map[string]any)["arguments"]; !strings.Contains(args.(string), "echo hello-A") {
		t.Fatalf("参数应是原始 JSON: %v", args)
	}

	// 重新生成：对同一条用户消息重答，第一次请求的历史里不应有上一次回答
	n := len(up.list())
	e.streamChat(tok, chat, map[string]any{"model": "gp", "parentId": u1}, nil)
	if got := msgRoles(noSystem(up.list()[n].Body["messages"].([]any))); strings.Join(got, ",") != "user" {
		t.Fatalf("重新生成的请求应只有那条用户消息: %v", got)
	}
	// 编辑重发（分支）：从根用新文本分支，旧分支的内容同样不应出现
	n = len(up.list())
	e.streamChat(tok, chat, map[string]any{"text": "改写的问题", "model": "gp", "root": true}, nil)
	if got := msgRoles(noSystem(up.list()[n].Body["messages"].([]any))); strings.Join(got, ",") != "user" {
		t.Fatalf("分支请求不应带其它分支的内容: %v", got)
	}
}

func TestHistoryLegacyMessageKeepsText(t *testing.T) {
	e, up, tok, chat := scriptEnv(t)
	ctx := t.Context()
	var uid, aid string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content) VALUES ($1,NULL,'user',$2) RETURNING id`, chat, `{"text":"旧问题"}`).Scan(&uid); err != nil {
		t.Fatal(err)
	}
	// 旧格式：steps 里只有 summary，没有 arguments / output / round（含只有预搜索的情况）
	legacy := `{"text":"旧回答最终文本","steps":[{"id":"call_1","name":"web_search","args":{"q":"x"},"summary":"找到 3 条结果"},{"id":"auto_search_1","name":"web_search","args":{},"summary":"s","auto":true,"output":"x"}]}`
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,status) VALUES ($1,$2,'assistant',$3,'done') RETURNING id`, chat, uid, legacy).Scan(&aid); err != nil {
		t.Fatal(err)
	}
	e.streamChat(tok, chat, map[string]any{"text": "新问题", "model": "gp", "parentId": aid}, nil)
	msgs := noSystem(up.list()[0].Body["messages"].([]any))
	if got := strings.Join(msgRoles(msgs), ","); got != "user,assistant,user" || msgs[1].(map[string]any)["content"] != "旧回答最终文本" || msgs[1].(map[string]any)["tool_calls"] != nil {
		t.Fatalf("旧格式消息应只回放最终文本: %v", msgs)
	}
}

func TestReplayAssistantUnits(t *testing.T) {
	// 没有 round 字段、有 output 的步骤：全部算一轮 + 最终文本；非法参数退化为 {}
	c := msgContent{Text: "最终", Steps: []step{
		{ID: "a", Name: "x", Arguments: `{"k":1}`, Output: "o1"},
		{ID: "b", Name: "y", Arguments: `not json`, Output: "o2"},
	}}
	out := replayAssistant(c)
	if len(out) != 4 || out[0].Role != "assistant" || len(out[0].ToolCalls) != 2 || out[0].ToolCalls[1].Function.Arguments != "{}" ||
		out[1].ToolCallID != "a" || out[2].ToolCallID != "b" || out[3].Content != "最终" {
		t.Fatalf("退化回放不对: %+v", out)
	}
	if replayAssistant(msgContent{Text: "t", Steps: []step{{ID: "s", Name: "web_search", Summary: "x"}}}) != nil {
		t.Fatal("没有 output 的旧步骤不应回放")
	}
}

func TestTrimHistoryKeepsToolGroups(t *testing.T) {
	call := gateway.ToolCall{ID: "c1", Type: "function"}
	call.Function.Name, call.Function.Arguments = "x", "{}"
	h := []gateway.Message{
		{Role: "system", Content: "sys"},
		{Role: "user", Content: "q1"},
		{Role: "assistant", Content: "", ToolCalls: []gateway.ToolCall{call}},
		{Role: "tool", ToolCallID: "c1", Content: strings.Repeat("长", maxHistoryChars)},
		{Role: "assistant", Content: "答"},
		{Role: "user", Content: "q2"},
	}
	toolChars := contentChars(h[3])
	got := trimHistory(slices.Clone(h))
	for i, m := range got {
		if m.Role == "tool" && (i == 0 || got[i-1].Role != "assistant" || len(got[i-1].ToolCalls) == 0) {
			t.Fatalf("裁剪后出现孤立的 tool 消息: %+v", got)
		}
	}
	if got[0].Role != "system" || got[len(got)-1].Content != "q2" || len(got) >= len(h) {
		t.Fatalf("裁剪结果不对: %+v", got)
	}
	// 工具输出本身也计入长度
	if toolChars < maxHistoryChars {
		t.Fatal("tool 内容应计入长度")
	}
}
