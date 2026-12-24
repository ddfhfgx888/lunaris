package gateway

// OpenAI Responses 适配器的模拟上游测试（不连任何真实网络）：请求形状、流式解析、工具往返、用量、错误映射、Azure v1 路由，
// 以及“第三方 OpenAI 兼容渠道的请求与以前逐字节一致”的回归。

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// captured 记录模拟上游收到的请求。
type captured struct {
	mu      sync.Mutex
	path    string
	rawQ    string
	headers http.Header
	raw     []byte
	body    map[string]any
	n       int
	bodies  []map[string]any
}

func (c *captured) handler(h func(w http.ResponseWriter, n int)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		var m map[string]any
		_ = json.Unmarshal(b, &m)
		c.mu.Lock()
		c.n++
		n := c.n
		c.path, c.rawQ, c.headers, c.raw, c.body = r.URL.Path, r.URL.RawQuery, r.Header.Clone(), b, m
		c.bodies = append(c.bodies, m)
		c.mu.Unlock()
		h(w, n)
	}
}

func rspEv(typ string, fields map[string]any) string {
	fields["type"] = typ
	b, _ := json.Marshal(fields)
	return "event: " + typ + "\ndata: " + string(b)
}

func rspCompleted(usage map[string]any) string {
	resp := map[string]any{"status": "completed"}
	if usage != nil {
		resp["usage"] = usage
	}
	return rspEv("response.completed", map[string]any{"response": resp})
}

func rspReq(base string) Request {
	return Request{
		BaseURL:  base,
		APIKey:   "k-test",
		Model:    "gpt-6.2-sol",
		Messages: []Message{{Role: "user", Content: "hi"}},
		Cfg:      ProviderCfg{API: APIResponses},
	}
}

func asSlice(t *testing.T, v any) []any {
	t.Helper()
	s, ok := v.([]any)
	if !ok {
		t.Fatalf("不是数组: %#v", v)
	}
	return s
}

func TestResponsesStreamTextReasoningUsage(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) {
		w.Header().Set("X-Api-Request-Id", "req_abc")
		sse(w,
			rspEv("response.reasoning_summary_text.delta", map[string]any{"delta": "想一想"}),
			rspEv("response.reasoning_summary_text.delta", map[string]any{"delta": "再想"}),
			rspEv("response.output_text.delta", map[string]any{"delta": "你"}),
			rspEv("response.output_text.delta", map[string]any{"delta": "好"}),
			rspCompleted(map[string]any{"input_tokens": 100, "output_tokens": 30,
				"input_tokens_details":  map[string]any{"cached_tokens": 40},
				"output_tokens_details": map[string]any{"reasoning_tokens": 12}}),
		)
	}))
	defer srv.Close()

	r := rspReq(srv.URL + "/v1/")
	r.Messages = []Message{{Role: "system", Content: "S1"}, {Role: "developer", Content: "S2"}, {Role: "user", Content: "hi"}}
	r.MaxTokens = 777
	tp, pp := 0.3, 0.8
	r.Temperature, r.TopP = &tp, &pp
	r.Reasoning = &ReasoningParam{Param: "reasoning_effort", Value: "high"}
	no := false // 第三方主机不用内置能力表：用管理员覆盖规则声明该模型不接受采样参数
	r.CapRules = []CapRule{{Match: "gpt-6", Caps: Caps{Temperature: &no, TopP: &no}}}
	var dropped []string
	r.Dropped = &dropped
	c := run(r)
	if c.err != nil {
		t.Fatal(c.err)
	}
	if c.text != "你好" || c.reasoning != "想一想再想" || c.finish != "stop" {
		t.Fatalf("text=%q reasoning=%q finish=%q", c.text, c.reasoning, c.finish)
	}
	if c.usage == nil || c.usage.Input != 100 || c.usage.Output != 30 || c.usage.CachedInput != 40 {
		t.Fatalf("usage=%+v", c.usage)
	}
	if len(c.ids) == 0 || c.ids[0] != "req_abc" {
		t.Fatalf("request ids=%v", c.ids)
	}
	if len(c.calls) != 0 || len(c.state) != 0 {
		t.Fatalf("纯文本不应有工具调用/状态: %v %s", c.calls, c.state)
	}
	if cap.path != "/v1/responses" {
		t.Fatalf("path=%s", cap.path)
	}
	if got := cap.headers.Get("Authorization"); got != "Bearer k-test" {
		t.Fatalf("auth=%q", got)
	}
	if cap.headers.Get("Content-Type") != "application/json" {
		t.Fatalf("content-type=%q", cap.headers.Get("Content-Type"))
	}
	b := cap.body
	if b["store"] != false || b["stream"] != true || b["model"] != "gpt-6.2-sol" {
		t.Fatalf("body=%s", cap.raw)
	}
	if b["max_output_tokens"] != float64(777) {
		t.Fatalf("max_output_tokens=%v", b["max_output_tokens"])
	}
	for _, k := range []string{"temperature", "top_p", "max_tokens", "max_completion_tokens", "messages", "stream_options"} {
		if _, has := b[k]; has {
			t.Fatalf("不应出现 %s: %s", k, cap.raw)
		}
	}
	inc := asSlice(t, b["include"])
	if len(inc) != 1 || inc[0] != "reasoning.encrypted_content" {
		t.Fatalf("include=%v", inc)
	}
	rs := b["reasoning"].(map[string]any)
	if rs["effort"] != "high" || rs["summary"] != "auto" {
		t.Fatalf("reasoning=%v", rs)
	}
	if b["instructions"] != "S1\n\nS2" {
		t.Fatalf("instructions=%v", b["instructions"])
	}
	in := asSlice(t, b["input"])
	if len(in) != 1 {
		t.Fatalf("input=%v", in)
	}
	u := in[0].(map[string]any)
	parts := asSlice(t, u["content"])
	if u["role"] != "user" || parts[0].(map[string]any)["type"] != "input_text" || parts[0].(map[string]any)["text"] != "hi" {
		t.Fatalf("user input=%v", u)
	}
	if len(dropped) != 2 {
		t.Fatalf("应记录 temperature/top_p 被省略: %v", dropped)
	}
}

func TestResponsesSamplingKeptWhenModelAccepts(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) { sse(w, rspCompleted(nil)) }))
	defer srv.Close()
	r := rspReq(srv.URL)
	r.Model = "some-unknown-model" // 能力表里没有：显式设置的参数照发
	tp, pp := 0.3, 0.8
	r.Temperature, r.TopP = &tp, &pp
	if c := run(r); c.err != nil {
		t.Fatal(c.err)
	}
	if cap.body["temperature"] != 0.3 || cap.body["top_p"] != 0.8 {
		t.Fatalf("body=%s", cap.raw)
	}
	if _, has := cap.body["reasoning"]; has {
		t.Fatalf("未设置思考档位、未知模型不应发 reasoning: %s", cap.raw)
	}
	if _, has := cap.body["include"]; has {
		t.Fatalf("不应有 include: %s", cap.raw)
	}
	if _, has := cap.body["max_output_tokens"]; has {
		t.Fatalf("MaxTokens=0 不应发上限: %s", cap.raw)
	}
}

func TestResponsesToolRoundTripTwoTurns(t *testing.T) {
	reasoningItem := map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "ENC==", "summary": []any{map[string]any{"type": "summary_text", "text": "s"}}}
	msgItem := map[string]any{"type": "message", "id": "msg_1", "role": "assistant", "phase": "commentary",
		"content": []any{map[string]any{"type": "output_text", "text": "我来查一下"}}}
	fcItem := map[string]any{"type": "function_call", "id": "fc_1", "call_id": "call_xyz", "name": "get_weather", "arguments": `{"city":"北京"}`, "status": "completed"}
	ignored := map[string]any{"type": "web_search_call", "id": "ws_1"}

	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, n int) {
		if n == 1 {
			sse(w,
				rspEv("response.output_item.done", map[string]any{"item": reasoningItem}),
				rspEv("response.output_text.delta", map[string]any{"delta": "我来查一下"}),
				rspEv("response.output_item.done", map[string]any{"item": msgItem}),
				rspEv("response.output_item.done", map[string]any{"item": ignored}),
				rspEv("response.output_item.done", map[string]any{"item": fcItem}),
				rspCompleted(map[string]any{"input_tokens": 10, "output_tokens": 5}),
			)
			return
		}
		sse(w,
			rspEv("response.output_text.delta", map[string]any{"delta": "晴"}),
			rspCompleted(map[string]any{"input_tokens": 20, "output_tokens": 1}),
		)
	}))
	defer srv.Close()

	r := rspReq(srv.URL)
	r.Tools = weatherTool()
	r.Messages = []Message{{Role: "user", Content: "天气？"}}
	c1 := run(r)
	if c1.err != nil {
		t.Fatal(c1.err)
	}
	if c1.finish != "tool_calls" || len(c1.calls) != 1 || len(c1.state) == 0 {
		t.Fatalf("turn1: finish=%q calls=%v state=%s", c1.finish, c1.calls, c1.state)
	}
	tc := c1.calls[0]
	if tc.ID != "call_xyz" || tc.Type != "function" || tc.Function.Name != "get_weather" || tc.Function.Arguments != `{"city":"北京"}` {
		t.Fatalf("tc=%+v", tc)
	}
	// 第一轮请求里的工具定义是 Responses 的扁平写法
	tools := asSlice(t, cap.bodies[0]["tools"])
	t0 := tools[0].(map[string]any)
	if t0["type"] != "function" || t0["name"] != "get_weather" || t0["parameters"] == nil {
		t.Fatalf("tools=%v", t0)
	}
	if _, nested := t0["function"]; nested {
		t.Fatalf("Responses 工具不应嵌套 function: %v", t0)
	}

	// 第二轮：把 assistant（含 State）与工具结果带回
	r.Messages = append(r.Messages,
		Message{Role: "assistant", Content: "我来查一下", ToolCalls: c1.calls, State: c1.state},
		Message{Role: "tool", ToolCallID: "call_xyz", Content: "晴 25 度"},
	)
	c2 := run(r)
	if c2.err != nil {
		t.Fatal(c2.err)
	}
	if c2.text != "晴" || c2.finish != "stop" || c2.usage == nil || c2.usage.Input != 20 {
		t.Fatalf("turn2: %+v", c2)
	}
	in := asSlice(t, cap.bodies[1]["input"])
	if len(in) != 5 {
		b, _ := json.Marshal(in)
		t.Fatalf("input 应为 user + reasoning + message + function_call + function_call_output：%s", b)
	}
	at := func(i int) map[string]any { return in[i].(map[string]any) }
	if at(0)["role"] != "user" {
		t.Fatalf("0=%v", at(0))
	}
	if at(1)["type"] != "reasoning" || at(1)["encrypted_content"] != "ENC==" || at(1)["id"] != "rs_1" {
		t.Fatalf("reasoning 项没有原样带回: %v", at(1))
	}
	if at(2)["type"] != "message" || at(2)["phase"] != "commentary" || at(2)["id"] != "msg_1" {
		t.Fatalf("message/phase 没有原样带回: %v", at(2))
	}
	if at(3)["type"] != "function_call" || at(3)["call_id"] != "call_xyz" || at(3)["arguments"] != `{"city":"北京"}` {
		t.Fatalf("function_call: %v", at(3))
	}
	if at(4)["type"] != "function_call_output" || at(4)["call_id"] != "call_xyz" || at(4)["output"] != "晴 25 度" {
		t.Fatalf("function_call_output: %v", at(4))
	}
	for _, it := range in {
		if it.(map[string]any)["type"] == "web_search_call" {
			t.Fatal("未知类型的输出项不应被带回")
		}
	}
}

func TestResponsesReplayWithoutStateUsesPlainItems(t *testing.T) {
	// 没有 State（例如换渠道 / 落库后重放）：退化成普通 assistant 消息 + function_call 项
	body := buildResponsesBody(Request{
		Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: APIResponses},
		Messages: []Message{
			{Role: "user", Content: "q"},
			{Role: "assistant", Content: "先查", ToolCalls: []ToolCall{{ID: "id with spaces!", Type: "function", Function: struct {
				Name      string `json:"name"`
				Arguments string `json:"arguments"`
			}{Name: "f", Arguments: ""}}}},
			{Role: "tool", ToolCallID: "id with spaces!", Content: "ok"},
		},
	})
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	in := asSlice(t, m["input"])
	if len(in) != 4 {
		t.Fatalf("input=%s", body)
	}
	a := in[1].(map[string]any)
	if a["role"] != "assistant" || asSlice(t, a["content"])[0].(map[string]any)["type"] != "output_text" {
		t.Fatalf("assistant=%v", a)
	}
	fc, fo := in[2].(map[string]any), in[3].(map[string]any)
	if fc["type"] != "function_call" || fc["arguments"] != "{}" {
		t.Fatalf("fc=%v", fc)
	}
	if fc["call_id"] != fo["call_id"] || fc["call_id"] == "id with spaces!" || fo["type"] != "function_call_output" {
		t.Fatalf("call_id 应一致且被规整: %v %v", fc, fo)
	}
}

func TestResponsesImages(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) { sse(w, rspCompleted(nil)) }))
	defer srv.Close()
	r := rspReq(srv.URL)
	r.Messages = []Message{{Role: "user", Content: []map[string]any{
		{"type": "text", "text": "这是什么"},
		{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}},
		{"type": "image_url", "image_url": "https://example.com/a.png"},
	}}}
	if c := run(r); c.err != nil {
		t.Fatal(c.err)
	}
	parts := asSlice(t, asSlice(t, cap.body["input"])[0].(map[string]any)["content"])
	if len(parts) != 3 {
		t.Fatalf("parts=%v", parts)
	}
	p := func(i int) map[string]any { return parts[i].(map[string]any) }
	if p(0)["type"] != "input_text" || p(0)["text"] != "这是什么" {
		t.Fatalf("p0=%v", p(0))
	}
	if p(1)["type"] != "input_image" || p(1)["image_url"] != "data:image/png;base64,AAAA" {
		t.Fatalf("p1=%v", p(1))
	}
	if p(2)["type"] != "input_image" || p(2)["image_url"] != "https://example.com/a.png" {
		t.Fatalf("p2=%v", p(2))
	}
}

func TestResponsesFinishReasons(t *testing.T) {
	cases := []struct {
		name, ev, want string
	}{
		{"length", rspEv("response.incomplete", map[string]any{"response": map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "max_output_tokens"}}}), "length"},
		{"filter", rspEv("response.incomplete", map[string]any{"response": map[string]any{"status": "incomplete", "incomplete_details": map[string]any{"reason": "content_filter"}}}), "content_filter"},
		{"stop", rspCompleted(nil), "stop"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { sse(w, tc.ev) }))
			defer srv.Close()
			c := run(rspReq(srv.URL))
			if c.err != nil || c.finish != tc.want {
				t.Fatalf("err=%v finish=%q", c.err, c.finish)
			}
		})
	}
}

func TestResponsesErrors(t *testing.T) {
	status := func(t *testing.T, err error) int {
		t.Helper()
		ue, ok := err.(*UpstreamError)
		if !ok {
			t.Fatalf("不是 UpstreamError: %T %v", err, err)
		}
		return ue.Status
	}
	t.Run("http 401", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"error":{"message":"bad key"}}`)
		}))
		defer srv.Close()
		c := run(rspReq(srv.URL))
		if status(t, c.err) != 401 || !strings.Contains(c.err.Error(), "bad key") || IsRetryable(c.err) {
			t.Fatalf("err=%v", c.err)
		}
	})
	t.Run("http 429 retryable", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) }))
		defer srv.Close()
		c := run(rspReq(srv.URL))
		if status(t, c.err) != 429 || !IsRetryable(c.err) {
			t.Fatalf("err=%v", c.err)
		}
	})
	for _, tc := range []struct {
		code string
		want int
	}{{"rate_limit_exceeded", 429}, {"insufficient_quota", 429}, {"server_error", 500}, {"invalid_api_key", 401}, {"context_length_exceeded", 400}} {
		t.Run("response.failed "+tc.code, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				sse(w, rspEv("response.output_text.delta", map[string]any{"delta": "x"}),
					rspEv("response.failed", map[string]any{"response": map[string]any{"status": "failed", "error": map[string]any{"code": tc.code, "message": "boom"}}}))
			}))
			defer srv.Close()
			c := run(rspReq(srv.URL))
			if status(t, c.err) != tc.want || !strings.Contains(c.err.Error(), "boom") {
				t.Fatalf("err=%v", c.err)
			}
			if c.finish != "" {
				t.Fatalf("失败后不应有 finish: %q", c.finish)
			}
		})
	}
	t.Run("error event", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sse(w, rspEv("error", map[string]any{"code": "rate_limit_exceeded", "message": "slow down"}))
		}))
		defer srv.Close()
		c := run(rspReq(srv.URL))
		if status(t, c.err) != 429 || !strings.Contains(c.err.Error(), "slow down") {
			t.Fatalf("err=%v", c.err)
		}
	})
	t.Run("truncated without completed", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sse(w, rspEv("response.output_text.delta", map[string]any{"delta": "半截"}))
		}))
		defer srv.Close()
		c := run(rspReq(srv.URL))
		if c.text != "半截" || status(t, c.err) != 502 || !IsRetryable(c.err) {
			t.Fatalf("text=%q err=%v", c.text, c.err)
		}
		if c.finish != "" || c.usage != nil {
			t.Fatalf("截断不应当作正常结束: finish=%q usage=%v", c.finish, c.usage)
		}
	})
	t.Run("malformed lines are skipped", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			sse(w, "data: {not json", "data: [DONE]", ": comment",
				rspEv("response.output_text.delta", map[string]any{"delta": "ok"}), rspCompleted(nil))
		}))
		defer srv.Close()
		c := run(rspReq(srv.URL))
		if c.err != nil || c.text != "ok" {
			t.Fatalf("%+v", c)
		}
	})
}

func TestResponsesNonStream(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "completed",
			"output": []any{
				map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "E", "summary": []any{map[string]any{"type": "summary_text", "text": "摘要"}}},
				map[string]any{"type": "message", "id": "m1", "role": "assistant", "content": []any{map[string]any{"type": "output_text", "text": "答案"}}},
				map[string]any{"type": "function_call", "id": "f1", "call_id": "c1", "name": "get_weather", "arguments": ""},
			},
			"usage": map[string]any{"input_tokens": 7, "output_tokens": 9, "input_tokens_details": map[string]any{"cached_tokens": 3},
				"output_tokens_details": map[string]any{"reasoning_tokens": 4}},
		})
	}))
	defer srv.Close()
	r := rspReq(srv.URL)
	r.NoStream = true
	r.Tools = weatherTool()
	c := run(r)
	if c.err != nil {
		t.Fatal(c.err)
	}
	if cap.body["stream"] != false || cap.body["store"] != false {
		t.Fatalf("body=%s", cap.raw)
	}
	if c.text != "答案" || c.reasoning != "摘要" || c.finish != "tool_calls" {
		t.Fatalf("%+v", c)
	}
	if c.usage == nil || c.usage.Input != 7 || c.usage.Output != 9 || c.usage.CachedInput != 3 {
		t.Fatalf("usage=%+v", c.usage)
	}
	if len(c.calls) != 1 || c.calls[0].Function.Arguments != "{}" || c.calls[0].ID != "c1" || len(c.state) == 0 {
		t.Fatalf("calls=%+v state=%s", c.calls, c.state)
	}
	var st ProviderState
	_ = json.Unmarshal(c.state, &st)
	var items []map[string]any
	_ = json.Unmarshal(st.V, &items)
	if st.P != stateResponses || len(items) != 3 || items[0]["encrypted_content"] != "E" {
		t.Fatalf("state=%s", c.state)
	}
}

func TestResponsesNonStreamErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"status":"failed","error":{"code":"server_error","message":"oops"}}`)
	}))
	defer srv.Close()
	r := rspReq(srv.URL)
	r.NoStream = true
	c := run(r)
	ue, ok := c.err.(*UpstreamError)
	if !ok || ue.Status != 500 || ue.Body != "oops" {
		t.Fatalf("err=%v", c.err)
	}
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `not json`) }))
	defer bad.Close()
	r.BaseURL = bad.URL
	if c := run(r); c.err == nil {
		t.Fatal("非 JSON 的 200 应报错")
	}
}

func TestResponsesAzureV1Route(t *testing.T) {
	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) {
		sse(w, rspEv("response.output_text.delta", map[string]any{"delta": "az"}), rspCompleted(nil))
	}))
	defer srv.Close()
	for _, base := range []string{srv.URL, srv.URL + "/", srv.URL + "/openai", srv.URL + "/openai/v1"} {
		r := Request{
			BaseURL: base, APIKey: "azure-k", Model: "gpt-6.2-sol", Provider: ProviderAzure,
			Messages:  []Message{{Role: "user", Content: "hi"}},
			Cfg:       ProviderCfg{Deployments: map[string]string{"gpt-6.2-sol": "my-deploy"}},
			MaxTokens: 50,
		}
		tp := 0.5
		r.Temperature = &tp
		c := run(r) // 自动：Azure v1 + 能力表 api=responses
		if c.err != nil || c.text != "az" {
			t.Fatalf("base=%s %+v", base, c)
		}
		if cap.path != "/openai/v1/responses" || cap.rawQ != "" {
			t.Fatalf("base=%s path=%s q=%s", base, cap.path, cap.rawQ)
		}
		if cap.headers.Get("api-key") != "azure-k" || cap.headers.Get("Authorization") != "Bearer azure-k" {
			t.Fatalf("headers=%v", cap.headers)
		}
		if cap.body["model"] != "my-deploy" || cap.body["max_output_tokens"] != float64(50) {
			t.Fatalf("body=%s", cap.raw)
		}
		if _, has := cap.body["temperature"]; has {
			t.Fatalf("gpt-6.2-sol 不接受 temperature: %s", cap.raw)
		}
	}
	// 配置了 api-version（旧式路由）时自动模式仍走 chat/completions
	r := Request{BaseURL: srv.URL, Model: "gpt-6.2-sol", Provider: ProviderAzure, Cfg: ProviderCfg{APIVersion: "2025-01-01"}}
	if useResponses(r) {
		t.Fatal("Azure 旧式路由自动模式不应走 responses")
	}
	r.Cfg.API = APIResponses
	if !useResponses(r) {
		t.Fatal("显式 responses 应生效")
	}
}

func TestResponsesExtraBodyDoesNotOverride(t *testing.T) {
	body := buildResponsesBody(Request{
		Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: APIResponses}, MaxTokens: 5,
		Messages:  []Message{{Role: "user", Content: "x"}},
		ExtraBody: map[string]any{"store": true, "model": "evil", "service_tier": "flex", "max_output_tokens": 1},
	})
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	if m["store"] != false || m["model"] != "gpt-6.2-sol" || m["max_output_tokens"] != float64(5) || m["service_tier"] != "flex" {
		t.Fatalf("%s", body)
	}
}

func TestResponsesCapRulesOverride(t *testing.T) {
	// 管理员覆盖规则优先：声明接受 temperature
	yes := true
	r := Request{BaseURL: "https://x.example/v1", Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: APIResponses},
		CapRules: []CapRule{{Match: "gpt-6", Caps: Caps{Temperature: &yes}}},
		Messages: []Message{{Role: "user", Content: "x"}}}
	tp := 0.4
	r.Temperature = &tp
	var m map[string]any
	_ = json.Unmarshal(buildResponsesBody(r), &m)
	if m["temperature"] != 0.4 {
		t.Fatalf("%v", m)
	}
}

// ---------- 回归：第三方 OpenAI 兼容渠道与以前逐字节一致 ----------

const legacyToolsJSON = `[{"function":{"description":"d","name":"get_weather","parameters":{"properties":{"city":{"type":"string"}},"type":"object"}},"type":"function"}]`

func TestThirdPartyChatBodyByteForByte(t *testing.T) {
	models := []string{"gpt-6.2-sol", "gpt-6-luna", "gpt-5", "o3", "gpt-4o", "deepseek-chat"}
	for _, provider := range []string{"", ProviderOpenAI} {
		for _, model := range models {
			var cap captured
			srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) {
				sse(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, "data: [DONE]")
			}))
			tp, pp := 0.7, 0.9
			r := Request{
				BaseURL: srv.URL + "/v1", APIKey: "k-test", Model: model, Provider: provider,
				Messages:    []Message{{Role: "user", Content: "hi"}},
				Tools:       weatherTool(),
				MaxTokens:   100,
				Temperature: &tp, TopP: &pp,
				ReasoningEffort: "high",
			}
			var dropped []string
			r.Dropped = &dropped
			c := run(r)
			srv.Close()
			if c.err != nil || c.text != "ok" {
				t.Fatalf("%s/%s: %+v", provider, model, c)
			}
			want := `{"max_tokens":100,"messages":[{"role":"user","content":"hi"}],"model":"` + model +
				`","reasoning_effort":"high","stream":true,"stream_options":{"include_usage":true},"temperature":0.7,"tools":` +
				legacyToolsJSON + `,"top_p":0.9}`
			if string(cap.raw) != want {
				t.Fatalf("%s/%s 请求体与以前不一致：\n got %s\nwant %s", provider, model, cap.raw, want)
			}
			if cap.path != "/v1/chat/completions" || cap.headers.Get("Authorization") != "Bearer k-test" ||
				cap.headers.Get("Content-Type") != "application/json" || cap.headers.Get("api-key") != "" {
				t.Fatalf("%s/%s path=%s headers=%v", provider, model, cap.path, cap.headers)
			}
			if len(dropped) != 0 {
				t.Fatalf("第三方端点不应丢弃参数: %v", dropped)
			}
		}
	}
}

func TestThirdPartyChatBodyNoReasoningNoToolsEffort(t *testing.T) {
	// 没设置思考档位：不替用户猜（gpt-6-luna 的 toolsEffort 只对直连 OpenAI 生效）
	for _, model := range []string{"gpt-6-luna", "gpt-6.2-sol", "gpt-5"} {
		got := string(buildBody(Request{BaseURL: "https://newapi.example.com/v1", Model: model, NoStream: true,
			Messages: []Message{{Role: "user", Content: "hi"}}, Tools: weatherTool(), MaxTokens: 10}))
		want := `{"max_tokens":10,"messages":[{"role":"user","content":"hi"}],"model":"` + model + `","stream":false,"tools":` + legacyToolsJSON + `}`
		if got != want {
			t.Fatalf("%s:\n got %s\nwant %s", model, got, want)
		}
	}
}

func TestThirdPartyHostNeverUsesResponsesAutomatically(t *testing.T) {
	for _, base := range []string{
		"https://newapi.example.com/v1", "https://openrouter.ai/api/v1", "http://127.0.0.1:3000/v1",
		"https://api.openai.com.evil.example/v1", "https://evil.example/api.openai.com/v1", "https://my-api.openai.com.cn/v1",
	} {
		for _, p := range []string{"", ProviderOpenAI} {
			if useResponses(Request{BaseURL: base, Provider: p, Model: "gpt-6.2-sol"}) {
				t.Fatalf("%s/%s 不应自动走 responses", base, p)
			}
		}
	}
}

func TestUseResponsesMatrix(t *testing.T) {
	cases := []struct {
		name string
		r    Request
		want bool
	}{
		{"direct + gpt-6.2-sol", Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-6.2-sol"}, true},
		{"direct uppercase host", Request{BaseURL: "https://API.OpenAI.com/v1", Model: "gpt-6.2-sol"}, true},
		{"direct + gpt-6.1-astra", Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-6.1-astra"}, true},
		{"direct + gpt-6-luna", Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-6-luna"}, false},
		{"direct + gpt-5", Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-5"}, false},
		{"direct + unknown", Request{BaseURL: "https://api.openai.com/v1", Model: "foo"}, false},
		{"direct + api=chat", Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: "chat"}}, false},
		{"direct + api=CHAT spaces", Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: " Chat "}}, false},
		{"direct + api=responses unknown model", Request{BaseURL: "https://api.openai.com/v1", Model: "foo", Cfg: ProviderCfg{API: "responses"}}, true},
		{"third + gpt-6.2-sol", Request{BaseURL: "https://x.example/v1", Model: "gpt-6.2-sol"}, false},
		{"third + provider openai", Request{BaseURL: "https://x.example/v1", Provider: ProviderOpenAI, Model: "gpt-6.2-sol"}, false},
		{"third + api=responses", Request{BaseURL: "https://x.example/v1", Model: "gpt-4o", Cfg: ProviderCfg{API: "responses"}}, true},
		{"third + api=chat", Request{BaseURL: "https://x.example/v1", Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: "chat"}}, false},
		{"third + api=auto", Request{BaseURL: "https://x.example/v1", Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: "auto"}}, false},
		{"azure v1 + gpt-6.2-sol", Request{BaseURL: "https://r.openai.azure.com", Provider: ProviderAzure, Model: "gpt-6.2-sol"}, true},
		{"azure v1 + gpt-5", Request{BaseURL: "https://r.openai.azure.com", Provider: ProviderAzure, Model: "gpt-5"}, false},
		{"azure api-version + gpt-6.2-sol", Request{BaseURL: "https://r.openai.azure.com", Provider: ProviderAzure, Model: "gpt-6.2-sol", Cfg: ProviderCfg{APIVersion: "2025-01-01"}}, false},
		{"admin override makes third-party model prefer responses only with explicit api", Request{BaseURL: "https://x.example/v1", Model: "foo", CapRules: []CapRule{{Match: "foo", Caps: Caps{API: "responses"}}}}, false},
		{"admin override on direct", Request{BaseURL: "https://api.openai.com/v1", Model: "foo", CapRules: []CapRule{{Match: "foo", Caps: Caps{API: "responses"}}}}, true},
	}
	for _, tc := range cases {
		if got := useResponses(tc.r); got != tc.want {
			t.Errorf("%s: useResponses=%v want %v", tc.name, got, tc.want)
		}
	}
}

func TestDirectOpenAIToolsEffortAndMaxCompletionTokens(t *testing.T) {
	base := "https://api.openai.com/v1"
	tp, pp := 0.5, 0.5
	get := func(r Request) map[string]any {
		var m map[string]any
		if err := json.Unmarshal(buildBody(r), &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	m := get(Request{BaseURL: base, Model: "gpt-6-luna", Messages: []Message{{Role: "user", Content: "x"}},
		Tools: weatherTool(), MaxTokens: 64, Temperature: &tp, TopP: &pp})
	if m["reasoning_effort"] != "none" || m["max_completion_tokens"] != float64(64) {
		t.Fatalf("%v", m)
	}
	for _, k := range []string{"max_tokens", "temperature", "top_p"} {
		if _, has := m[k]; has {
			t.Fatalf("不应有 %s: %v", k, m)
		}
	}
	// 没有工具：不加 reasoning_effort
	m = get(Request{BaseURL: base, Model: "gpt-6-luna", Messages: []Message{{Role: "user", Content: "x"}}, MaxTokens: 64})
	if _, has := m["reasoning_effort"]; has || m["max_completion_tokens"] != float64(64) {
		t.Fatalf("%v", m)
	}
	// 用户显式给了档位：不被覆盖
	m = get(Request{BaseURL: base, Model: "gpt-6-luna", Messages: []Message{{Role: "user", Content: "x"}}, Tools: weatherTool(), ReasoningEffort: "low"})
	if m["reasoning_effort"] != "low" {
		t.Fatalf("%v", m)
	}
	// 不接受 temperature 的直连 gpt-5 也一样；没有 gpt-6 的 toolsEffort
	m = get(Request{BaseURL: base, Model: "gpt-5", Messages: []Message{{Role: "user", Content: "x"}}, Tools: weatherTool(), MaxTokens: 9, Temperature: &tp})
	if _, has := m["reasoning_effort"]; has || m["max_completion_tokens"] != float64(9) {
		t.Fatalf("%v", m)
	}
	if _, has := m["temperature"]; has {
		t.Fatalf("%v", m)
	}
	// 直连老模型（能力表里没有）：与第三方一致
	m = get(Request{BaseURL: base, Model: "gpt-4o", Messages: []Message{{Role: "user", Content: "x"}}, MaxTokens: 9, Temperature: &tp})
	if m["max_tokens"] != float64(9) || m["temperature"] != 0.5 {
		t.Fatalf("%v", m)
	}
}

func TestAdminCapOverrideAppliesToThirdParty(t *testing.T) {
	// 管理员在第三方渠道里显式加规则：生效（max_completion_tokens、不发 temperature）
	no := false
	r := Request{BaseURL: "https://x.example/v1", Model: "my-reasoner", MaxTokens: 5,
		Messages: []Message{{Role: "user", Content: "x"}},
		CapRules: []CapRule{{Match: "my-reasoner", Caps: Caps{Temperature: &no, MaxTokensParam: "max_completion_tokens"}}}}
	tp := 0.5
	r.Temperature = &tp
	var m map[string]any
	_ = json.Unmarshal(buildBody(r), &m)
	if m["max_completion_tokens"] != float64(5) {
		t.Fatalf("%v", m)
	}
	if _, has := m["temperature"]; has {
		t.Fatalf("%v", m)
	}
	if _, has := m["max_tokens"]; has {
		t.Fatalf("%v", m)
	}
}

func TestResponsesDispatchFromStreamAutoDirectOnly(t *testing.T) {
	// 第三方 + gpt-6.2-sol 自动模式：请求必须落在 /chat/completions
	var cap captured
	srv := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) {
		sse(w, `data: {"choices":[{"delta":{"content":"c"},"finish_reason":"stop"}]}`, "data: [DONE]")
	}))
	defer srv.Close()
	r := Request{BaseURL: srv.URL, Model: "gpt-6.2-sol", Messages: []Message{{Role: "user", Content: "x"}}}
	if c := run(r); c.err != nil || c.text != "c" || cap.path != "/chat/completions" {
		t.Fatalf("path=%s %+v", cap.path, c)
	}
	// cfg.api=responses 强制走 /responses
	r.Cfg.API = APIResponses
	srv2 := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) { sse(w, rspCompleted(nil)) }))
	defer srv2.Close()
	r.BaseURL = srv2.URL
	if c := run(r); c.err != nil || cap.path != "/responses" {
		t.Fatalf("path=%s %+v", cap.path, c)
	}
	// cfg.api=chat 强制走 chat
	r.Cfg.API = APIChat
	srv3 := httptest.NewServer(cap.handler(func(w http.ResponseWriter, _ int) {
		sse(w, `data: {"choices":[{"delta":{"content":"c"},"finish_reason":"stop"}]}`, "data: [DONE]")
	}))
	defer srv3.Close()
	r.BaseURL = srv3.URL
	if c := run(r); c.err != nil || cap.path != "/chat/completions" {
		t.Fatalf("path=%s %+v", cap.path, c)
	}
}

func TestResponsesForcedOnThirdPartyUsesNoBuiltinCaps(t *testing.T) {
	// 第三方主机强制 responses：不套用内置 OpenAI 能力表（与 chat 一致，只有管理员覆盖规则生效），显式参数照发
	tp := 0.4
	var m map[string]any
	_ = json.Unmarshal(buildResponsesBody(Request{BaseURL: "https://x.example/v1", Model: "gpt-6.2-sol", Cfg: ProviderCfg{API: APIResponses},
		Temperature: &tp, Messages: []Message{{Role: "user", Content: "x"}}}), &m)
	if m["temperature"] != 0.4 {
		t.Fatalf("%v", m)
	}
	// 直连 OpenAI 则按能力表省略
	m = nil
	_ = json.Unmarshal(buildResponsesBody(Request{BaseURL: "https://api.openai.com/v1", Model: "gpt-6.2-sol",
		Temperature: &tp, Messages: []Message{{Role: "user", Content: "x"}}}), &m)
	if _, has := m["temperature"]; has {
		t.Fatalf("%v", m)
	}
}
