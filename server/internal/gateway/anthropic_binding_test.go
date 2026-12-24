package gateway

// thinking 块绑定的模拟上游测试：指纹、回放前去除、绑定 400 重试。不连真实厂商。

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const bindingMsg = "messages.1.content.0: Invalid `signature` in `thinking` block. The block is bound to a different conversation. Remove the block, or set `thinking.block_binding.prefix_mismatch_behavior` to \"drop_block\"."

func bindingBody() string {
	b, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]any{"type": "invalid_request_error", "message": bindingMsg}})
	return string(b)
}

// boundState 生成“在 r 这个请求下产生”的 thinking 状态；r 里已有的块按正常回放处理。
func boundState(r Request, provider, sig string) json.RawMessage {
	_, run := prepareThinking(r, provider, false)
	return run.state([]map[string]any{{"type": "thinking", "thinking": "", "signature": sig}})
}

func toolCall(id string) []ToolCall {
	tc := ToolCall{ID: id, Type: "function"}
	tc.Function.Name, tc.Function.Arguments = "get_weather", `{"city":"Tokyo"}`
	return []ToolCall{tc}
}

func with(r Request, ms ...Message) Request {
	r.Messages = append(append([]Message(nil), r.Messages...), ms...)
	return r
}

// step 追加一轮：在当前请求下产生的 thinking + 工具调用 + 工具结果。
func step(r Request, provider, sig, id string) Request {
	return with(r, Message{Role: "assistant", ToolCalls: toolCall(id), State: boundState(r, provider, sig)}, Message{Role: "tool", ToolCallID: id, Content: "21C"})
}

func bindingReq() Request {
	return Request{Model: "claude-opus-5-6", Tools: weatherTool(), Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "q1"}}}
}

// kept 返回回放时仍保留的签名（按顺序）。
func kept(r Request, provider string) string {
	out, _ := prepareThinking(r, provider, false)
	var sigs []string
	for _, m := range out.Messages {
		var blocks []map[string]any
		_ = json.Unmarshal(stateOf(m.State, provider), &blocks)
		for _, b := range blocks {
			sigs = append(sigs, b["signature"].(string))
		}
	}
	return strings.Join(sigs, ",")
}

// finished：两轮工具循环后已经回答完，用户又问了一句（没有进行中的工具轮）。
func finished() Request {
	r := step(step(bindingReq(), ProviderAnthropic, "S1", "t1"), ProviderAnthropic, "S2", "t2")
	return with(r, Message{Role: "assistant", Content: "21C"}, Message{Role: "user", Content: "q2"})
}

func TestThinkingBindingStableWhenNothingChanges(t *testing.T) {
	r := finished()
	if got := kept(r, ProviderAnthropic); got != "S1,S2" {
		t.Fatalf("kept %q", got)
	}
	// 不算变化：工具参数的空白、请求体构造补上的 schema type、采样参数
	r.Messages[2].ToolCalls[0].Function.Arguments = `{ "city" : "Tokyo" }`
	r.MaxTokens = 99
	if got := kept(r, ProviderAnthropic); got != "S1,S2" {
		t.Fatalf("cosmetic change dropped blocks: %q", got)
	}
	noType := []ToolDef{{Name: "x", Parameters: map[string]any{"properties": map[string]any{}}}}
	before := hashTools(noType)
	buildAnthropicBody(Request{Tools: noType}, false)
	if hashTools(noType) != before {
		t.Fatal("building the body changed the tools fingerprint")
	}
	// 别的协议的状态不受影响，也不参与
	if got := kept(r, ProviderBedrock); got != "" {
		t.Fatalf("foreign protocol: %q", got)
	}
}

func TestThinkingBindingDropsWhenContextChanges(t *testing.T) {
	for name, change := range map[string]func(*Request){
		"system":      func(r *Request) { r.Messages[0].Content = "sys 12:01" },
		"tools":       func(r *Request) { r.Tools[0].Description = "reworded" },
		"tools gone":  func(r *Request) { r.Tools = nil },
		"first turn":  func(r *Request) { r.Messages[1].Content = "summary" },
		"model":       func(r *Request) { r.Model = "claude-sonnet-5-6" },
		"history cut": func(r *Request) { r.Messages = append(r.Messages[:1:1], r.Messages[2:]...) },
	} {
		r := finished()
		orig := r.Messages
		change(&r)
		if got := kept(r, ProviderAnthropic); got != "" {
			t.Errorf("%s: kept %q", name, got)
		}
		if len(orig[2].State) == 0 {
			t.Errorf("%s: caller's messages were modified", name)
		}
	}
	// 只改了 S1 与 S2 之间的内容：S1 仍有效，S2 失效
	r := finished()
	r.Messages[3].Content = "trimmed"
	if got := kept(r, ProviderAnthropic); got != "S1" {
		t.Errorf("middle edit: kept %q", got)
	}
}

func TestThinkingBindingKeepsNewerValidBlocksOnly(t *testing.T) {
	r := finished()
	r.Messages[0].Content = "sys v2"
	r = step(r, ProviderAnthropic, "S3", "t3") // 新 system 下产生，当时没带 S1、S2
	r = with(r, Message{Role: "assistant", Content: "ok"}, Message{Role: "user", Content: "q3"})
	if got := kept(r, ProviderAnthropic); got != "S3" {
		t.Fatalf("kept %q", got)
	}
	// 改回旧 system：S3 失效；S1、S2 又有效
	r.Messages[0].Content = "sys"
	if got := kept(r, ProviderAnthropic); strings.Contains(got, "S3") {
		t.Fatalf("kept %q", got)
	}
}

func TestThinkingBindingKeptInsideToolRound(t *testing.T) {
	old := finished()
	r := step(step(old, ProviderAnthropic, "S3", "t3"), ProviderAnthropic, "S4", "t4")
	if got := kept(r, ProviderAnthropic); got != "S1,S2,S3,S4" {
		t.Fatalf("unchanged: %q", got)
	}
	// 工具轮中途改了 system：本轮的块全部原样带回，之前已完成轮次的去掉
	r.Messages[0].Content = "changed"
	if got := kept(r, ProviderAnthropic); got != "S3,S4" {
		t.Fatalf("changed: %q", got)
	}
	// 工具结果后面附的画面消息仍属于同一轮
	r = with(r, Message{Role: "user", Content: "frames"})
	if got := kept(r, ProviderAnthropic); got != "S3,S4" {
		t.Fatalf("with frames: %q", got)
	}
}

func hasThinking(body map[string]any) bool {
	b, _ := json.Marshal(body["messages"])
	return strings.Contains(string(b), `"signature"`)
}

const sseToolTurn = `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t9","name":"get_weather","input":{}}}`

func TestThinkingBindingRetryOnce(t *testing.T) {
	for _, noStream := range []bool{false, true} {
		for _, provider := range []string{ProviderAnthropic, ProviderVertex} {
			var bodies []map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b := readJSON(r)
				bodies = append(bodies, b)
				if hasThinking(b) {
					w.WriteHeader(400)
					_, _ = io.WriteString(w, bindingBody())
					return
				}
				if noStream {
					_, _ = io.WriteString(w, `{"id":"msg_2","content":[{"type":"text","text":"ok"},{"type":"tool_use","id":"t9","name":"get_weather","input":{}}],"stop_reason":"tool_use","usage":{"input_tokens":3,"output_tokens":4}}`)
					return
				}
				sse(w, "data: "+`{"type":"message_start","message":{"id":"msg_2","usage":{"input_tokens":3,"output_tokens":1}}}`,
					"data: "+`{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":"ok"}}`,
					"data: "+sseToolTurn,
					"data: "+`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":4}}`)
			}))
			r := step(bindingReq(), ProviderAnthropic, "S1", "t1")
			r.Tools = nil // 工具轮中途工具变了：只能原样发，由重试兜底
			r.Provider, r.BaseURL, r.APIKey, r.NoStream = provider, srv.URL+"/v1", "ya29.k", noStream
			r.Cfg = ProviderCfg{Project: "p", Location: "global"}
			c := run(r)
			if c.err != nil || c.text != "ok" || c.usage == nil || c.usage.Output != 4 || len(c.calls) != 1 || len(c.ids) != 1 {
				t.Fatalf("%s: %+v", provider, c)
			}
			if len(bodies) != 2 || !hasThinking(bodies[0]) || hasThinking(bodies[1]) {
				t.Fatalf("%s: %d requests", provider, len(bodies))
			}
			// 除 thinking 块外历史不变
			if asst := bodies[1]["messages"].([]any)[1].(map[string]any)["content"].([]any); len(asst) != 1 || asst[0].(map[string]any)["type"] != "tool_use" {
				t.Fatalf("%s: assistant %v", provider, asst)
			}
			// 去掉过的块下一轮不再放回来，因此不会每轮都先撞一次 400（这一轮没有 thinking 也要记住）
			next := with(r, Message{Role: "assistant", Content: c.text, ToolCalls: c.calls, State: c.state}, Message{Role: "tool", ToolCallID: "t9", Content: "x"})
			if c = run(next); c.err != nil || len(bodies) != 3 {
				t.Fatalf("%s: next round took %d requests, err %v", provider, len(bodies)-2, c.err)
			}
			srv.Close()
		}
	}
}

func TestThinkingBindingRetryLimits(t *testing.T) {
	calls, mode := 0, ""
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		switch mode {
		case "always":
			w.WriteHeader(400)
			_, _ = io.WriteString(w, bindingBody())
		case "other400":
			w.WriteHeader(400)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"invalid_request_error","message":"Invalid signature in thinking block"}}`)
		case "midstream":
			sse(w, "data: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"par"}}`, "data: "+bindingBody())
		case "early":
			if calls == 1 {
				sse(w, "data: "+`{"type":"message_start","message":{"id":"msg_1"}}`, "data: "+bindingBody())
				return
			}
			sse(w, "data: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`)
		}
	}))
	defer srv.Close()
	r := step(bindingReq(), ProviderAnthropic, "S1", "t1")
	r.Provider, r.BaseURL, r.APIKey = ProviderAnthropic, srv.URL+"/v1", "k"
	noState := with(bindingReq())
	noState.Provider, noState.BaseURL, noState.APIKey = r.Provider, r.BaseURL, r.APIKey
	for _, tc := range []struct {
		name, mode string
		req        Request
		calls      int
		text       string
		wantErr    bool
	}{
		{"second failure surfaces", "always", r, 2, "", true},
		{"nothing to strip", "always", noState, 1, "", true},
		{"unrelated 400", "other400", r, 1, "", true},
		{"error after output", "midstream", r, 1, "par", true},
		{"error event before output", "early", r, 2, "ok", false},
	} {
		calls, mode = 0, tc.mode
		c := run(tc.req)
		var ue *UpstreamError
		if calls != tc.calls || c.text != tc.text || (c.err != nil) != tc.wantErr || (tc.wantErr && (!errors.As(c.err, &ue) || ue.Status != 400)) {
			t.Errorf("%s: %d requests, %+v", tc.name, calls, c)
		}
	}
}

func TestThinkingBindingBedrock(t *testing.T) {
	frame := func(typ, payload string) []byte {
		return encodeEventFrame(map[string]string{":message-type": "event", ":event-type": typ}, []byte(payload))
	}
	var bodies []map[string]any
	mode := "http"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b := readJSON(r)
		bodies = append(bodies, b)
		msg, _ := json.Marshal(map[string]string{"message": bindingMsg})
		if hasThinking(b) || mode == "always" {
			if mode == "frame" {
				_, _ = w.Write(encodeEventFrame(map[string]string{":message-type": "exception", ":exception-type": "validationException"}, msg))
				return
			}
			w.Header().Set("X-Amzn-Errortype", "ValidationException")
			w.WriteHeader(400)
			_, _ = w.Write(msg)
			return
		}
		for _, f := range [][]byte{
			frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"t"}}}`),
			frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"signature":"B2"}}}`),
			frame("contentBlockDelta", `{"contentBlockIndex":1,"delta":{"text":"ok"}}`),
			frame("contentBlockStart", `{"contentBlockIndex":2,"start":{"toolUse":{"toolUseId":"t2","name":"get_weather"}}}`),
			frame("messageStop", `{"stopReason":"tool_use"}`),
		} {
			_, _ = w.Write(f)
		}
	}))
	defer srv.Close()
	base := bindingReq()
	base.Provider, base.BaseURL, base.APIKey, base.Model = ProviderBedrock, srv.URL, "bedrock-key", "global.anthropic.claude-opus-5-6"
	_, replay := prepareThinking(base, ProviderBedrock, false)
	st := replay.state([]map[string]any{{"reasoningContent": map[string]any{"reasoningText": map[string]any{"text": "", "signature": "B1"}}}})
	r := with(base, Message{Role: "assistant", ToolCalls: toolCall("t1"), State: st}, Message{Role: "tool", ToolCallID: "t1", Content: "x"})

	for _, mode = range []string{"http", "frame"} {
		bodies = nil
		c := run(r)
		if c.err != nil || c.text != "ok" || c.reasoning != "t" || len(c.calls) != 1 || len(bodies) != 2 || !hasThinking(bodies[0]) || hasThinking(bodies[1]) {
			t.Fatalf("%s: %d requests %+v", mode, len(bodies), c)
		}
		// 重试后新产生的块照常保留，被去掉的 B1 不再放回来
		next, _ := prepareThinking(with(r, Message{Role: "assistant", ToolCalls: c.calls, State: c.state}, Message{Role: "tool", ToolCallID: "t2", Content: "x"}), ProviderBedrock, false)
		if next.Messages[2].State != nil || !strings.Contains(string(next.Messages[4].State), "B2") {
			t.Fatalf("%s: replay %s / %s", mode, next.Messages[2].State, next.Messages[4].State)
		}
	}
	mode, bodies = "always", nil
	if c := run(r); c.err == nil || !strings.Contains(c.err.Error(), "bound to a different conversation") || len(bodies) != 2 {
		t.Fatalf("always: %d requests %+v", len(bodies), c)
	}
	// 预防：回答完之后改了 system，发出的请求里不再带 reasoningContent
	mode, bodies = "http", nil
	done := with(r, Message{Role: "assistant", Content: "done"}, Message{Role: "user", Content: "q2"})
	done.Messages[0].Content = "sys v2"
	if c := run(done); c.err != nil || len(bodies) != 1 || hasThinking(bodies[0]) {
		t.Fatalf("prevent: %d requests %+v", len(bodies), c)
	}
}
