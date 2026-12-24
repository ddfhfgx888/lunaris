package gateway

// 各厂商适配器的模拟上游测试：不连任何真实厂商，只验证请求形状、鉴权 / 签名、流式解析、工具往返、用量与错误映射。

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crypto"
)

type collected struct {
	text, reasoning, finish string
	usage                   *Usage
	calls                   []ToolCall
	state                   json.RawMessage
	ids                     []string
	err                     error
}

func run(r Request) collected {
	ch := make(chan Event, 64)
	go Stream(context.Background(), r, ch)
	var c collected
	for ev := range ch {
		if ev.Err != nil {
			c.err = ev.Err
		}
		c.text += ev.Text
		c.reasoning += ev.Reasoning
		if ev.FinishReason != "" {
			c.finish = ev.FinishReason
		}
		if ev.Usage != nil {
			if c.usage != nil {
				panic("usage emitted twice")
			}
			c.usage = ev.Usage
		}
		c.calls = append(c.calls, ev.ToolCalls...)
		if len(ev.State) > 0 {
			c.state = ev.State
		}
		c.ids = append(c.ids, ev.RequestIDs...)
	}
	return c
}

func sse(w http.ResponseWriter, lines ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, l := range lines {
		_, _ = io.WriteString(w, l+"\n\n")
	}
}

func readJSON(r *http.Request) map[string]any {
	b, _ := io.ReadAll(r.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

func weatherTool() []ToolDef {
	return []ToolDef{{Name: "get_weather", Description: "d", Parameters: map[string]any{"type": "object", "properties": map[string]any{"city": map[string]any{"type": "string"}}}}}
}

// ---------- Gemini ----------

func TestGeminiThinkingConfigPerFamily(t *testing.T) {
	cases := []struct {
		model, effort string
		wantKey       string // 必须有的键
		banKey        string // 不能有的键
		want          any
	}{
		{"gemini-2.5-flash", "medium", "thinkingBudget", "thinkingLevel", 8192},
		{"gemini-2.5-pro", "none", "thinkingBudget", "thinkingLevel", 128},
		{"gemini-2.5-flash", "none", "thinkingBudget", "thinkingLevel", 0},
		{"gemini-3.1-pro-preview", "medium", "thinkingLevel", "thinkingBudget", "MEDIUM"}, // 3.1 Pro 有 low / medium / high
		{"gemini-3.1-pro-preview", "medium", "thinkingLevel", "thinkingBudget", "MEDIUM"},
		{"gemini-3-flash-preview", "minimal", "thinkingLevel", "thinkingBudget", "MINIMAL"},
		{"gemini-4-neon", "xhigh", "thinkingLevel", "thinkingBudget", "XHIGH"},
		{"gemini-4-neon", "minimal", "thinkingLevel", "thinkingBudget", "LOW"}, // Gemini 4 不支持 MINIMAL
	}
	for _, c := range cases {
		tc := vertexThinkingConfig(Request{Model: c.model, ReasoningEffort: c.effort})
		if tc == nil || tc[c.wantKey] != c.want {
			t.Errorf("%s/%s: got %v, want %s=%v", c.model, c.effort, tc, c.wantKey, c.want)
		}
		if _, has := tc[c.banKey]; has {
			t.Errorf("%s/%s: must not send %s: %v", c.model, c.effort, c.banKey, tc)
		}
	}
	if vertexThinkingConfig(Request{Model: "gemini-2.0-flash", ReasoningEffort: "high"}) != nil {
		t.Error("models without thinking support must not get thinkingConfig")
	}
	// 只给预算、模型是 Gemini 3：换成档位，不发 thinkingBudget
	tc := vertexThinkingConfig(Request{Model: "gemini-3-flash-preview", Reasoning: &ReasoningParam{Param: "thinking_budget", Value: 20000}})
	if tc["thinkingLevel"] != "HIGH" || tc["thinkingBudget"] != nil {
		t.Errorf("budget→level: %v", tc)
	}
}

func TestGeminiNativeStreamToolRoundTripSignatureAfterRestart(t *testing.T) {
	var path, key string
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key = r.URL.RequestURI(), r.Header.Get("x-goog-api-key")
		bodies = append(bodies, readJSON(r))
		if len(bodies) == 1 {
			// 两个分片都带累计 usageMetadata：只能计一次
			sse(w,
				`data: {"responseId":"r1","candidates":[{"content":{"parts":[{"text":"hmm","thought":true}]}}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":1}}`,
				`data: {"candidates":[{"content":{"parts":[{"functionCall":{"name":"get_weather","args":{"city":"Tokyo"}},"thoughtSignature":"c2ln+/=="}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":4,"thoughtsTokenCount":6,"cachedContentTokenCount":2}}`)
			return
		}
		sse(w, `data: {"candidates":[{"content":{"parts":[{"text":"Sunny"}]},"finishReason":"STOP"}]}`)
	}))
	defer srv.Close()
	req := Request{Provider: ProviderGemini, BaseURL: srv.URL + "/v1beta", APIKey: "AIzaTEST", Model: "gemini-3-flash-preview", Tools: weatherTool(), ReasoningEffort: "low",
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: "weather?"}}}
	c := run(req)
	if c.err != nil || path != "/v1beta/models/gemini-3-flash-preview:streamGenerateContent?alt=sse" || key != "AIzaTEST" {
		t.Fatalf("err=%v path=%s key=%s", c.err, path, key)
	}
	if c.usage == nil || c.usage.Input != 10 || c.usage.Output != 10 || c.usage.CachedInput != 2 {
		t.Fatalf("usage %+v", c.usage)
	}
	if len(c.calls) != 1 || c.finish != "tool_calls" || !strings.HasSuffix(c.calls[0].ID, "~c2ln+/==") {
		t.Fatalf("calls %+v finish %s", c.calls, c.finish)
	}
	// 模拟服务重启：清空进程内缓存，签名必须仍能从工具调用 ID 里带回
	vertexThoughtSigs.mu.Lock()
	vertexThoughtSigs.m = map[string]string{}
	vertexThoughtSigs.mu.Unlock()
	req.Messages = append(req.Messages,
		Message{Role: "assistant", ToolCalls: c.calls},
		Message{Role: "tool", ToolCallID: c.calls[0].ID, Content: `{"temp":21}`})
	c2 := run(req)
	if c2.err != nil || c2.text != "Sunny" {
		t.Fatalf("second: %+v", c2)
	}
	contents := bodies[1]["contents"].([]any)
	model := contents[1].(map[string]any)["parts"].([]any)[0].(map[string]any)
	if model["thoughtSignature"] != "c2ln+/==" || model["functionCall"].(map[string]any)["name"] != "get_weather" {
		t.Fatalf("signature not replayed: %v", model)
	}
	fr := contents[2].(map[string]any)["parts"].([]any)[0].(map[string]any)["functionResponse"].(map[string]any)
	if fr["name"] != "get_weather" {
		t.Fatalf("function response name: %v", fr)
	}
	gc := bodies[0]["generationConfig"].(map[string]any)["thinkingConfig"].(map[string]any)
	if gc["thinkingLevel"] != "LOW" || gc["thinkingBudget"] != nil {
		t.Fatalf("thinkingConfig %v", gc)
	}
}

func TestGeminiMissingSignatureUsesPlaceholderAndErrors(t *testing.T) {
	body := buildVertexBody(Request{Model: "gemini-3-pro-preview", Messages: []Message{
		{Role: "user", Content: "x"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_1", Type: "function", Function: struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		}{"f", "{}"}}}},
	}})
	if !strings.Contains(string(body), vertexSkipSig) {
		t.Fatalf("expected placeholder signature: %s", body)
	}
	body = buildVertexBody(Request{Model: "gemini-2.5-flash", Messages: []Message{{Role: "assistant", ToolCalls: []ToolCall{{ID: "c", Type: "function"}}}}})
	if strings.Contains(string(body), "thoughtSignature") {
		t.Fatalf("2.5 must not get a placeholder: %s", body)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sse(w, `data: {"candidates":[{"finishReason":"MISSING_THOUGHT_SIGNATURE"}]}`)
	}))
	defer srv.Close()
	c := run(Request{Provider: ProviderGemini, BaseURL: srv.URL, APIKey: "k", Model: "gemini-3-pro-preview"})
	if c.err == nil || !strings.Contains(c.err.Error(), "MISSING_THOUGHT_SIGNATURE") {
		t.Fatalf("err %v", c.err)
	}
}

func TestGoogleErrorMappingAndRetryability(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(429)
		_, _ = io.WriteString(w, `{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","message":"quota"}}`)
	}))
	defer srv.Close()
	c := run(Request{Provider: ProviderGemini, BaseURL: srv.URL, APIKey: "k", Model: "gemini-2.5-flash"})
	ue, ok := c.err.(*UpstreamError)
	if !ok || ue.Status != 429 || !strings.Contains(ue.Body, "RESOURCE_EXHAUSTED") || !IsRetryable(c.err) {
		t.Fatalf("err %#v", c.err)
	}
}

// ---------- Vertex（服务账号 / Express / Claude） ----------

func testServiceAccount(t *testing.T) (saJSON string, pub *rsa.PublicKey) {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(k)
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	b, _ := json.Marshal(map[string]string{"type": "service_account", "project_id": "proj-1", "private_key_id": "kid1", "private_key": pemKey, "client_email": "sa@proj-1.iam.gserviceaccount.com"})
	return string(b), &k.PublicKey
}

func TestVertexServiceAccountTokenExchangeAndCache(t *testing.T) {
	sa, pub := testServiceAccount(t)
	var tokenCalls atomic.Int32
	var assertionErr string
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tokenCalls.Add(1)
		_ = r.ParseForm()
		if r.Form.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
			assertionErr = "grant_type " + r.Form.Get("grant_type")
		}
		parts := strings.Split(r.Form.Get("assertion"), ".")
		if len(parts) != 3 {
			assertionErr = "assertion shape"
		} else {
			sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
			sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
			if rsa.VerifyPKCS1v15(pub, crypto.SHA256, sum[:], sig) != nil {
				assertionErr = "bad signature"
			}
			cb, _ := base64.RawURLEncoding.DecodeString(parts[1])
			var cl map[string]any
			_ = json.Unmarshal(cb, &cl)
			hb, _ := base64.RawURLEncoding.DecodeString(parts[0])
			if cl["iss"] != "sa@proj-1.iam.gserviceaccount.com" || cl["scope"] != googleScope || !strings.Contains(string(hb), `"RS256"`) ||
				cl["exp"].(float64)-cl["iat"].(float64) > 3600 {
				assertionErr = "claims " + string(cb)
			}
		}
		_, _ = io.WriteString(w, `{"access_token":"ya29.mock-token","expires_in":3600,"token_type":"Bearer"}`)
	}))
	defer tok.Close()
	old := googleTokenURL
	googleTokenURL = tok.URL
	defer func() { googleTokenURL = old }()

	var paths, auths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths, auths = append(paths, r.URL.RequestURI()), append(auths, r.Header.Get("Authorization")+"|"+r.Header.Get("x-goog-api-key"))
		sse(w, `data: {"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}]}`)
	}))
	defer api.Close()
	for i := 0; i < 2; i++ {
		c := run(Request{Provider: ProviderVertex, BaseURL: api.URL + "/v1", APIKey: sa, Model: "gemini-2.5-flash",
			Cfg: ProviderCfg{Location: "us-central1"}, Messages: []Message{{Role: "user", Content: "hi"}}})
		if c.err != nil || c.text != "ok" {
			t.Fatalf("run %d: %+v", i, c)
		}
	}
	if assertionErr != "" {
		t.Fatal(assertionErr)
	}
	if tokenCalls.Load() != 1 {
		t.Fatalf("token should be cached, calls=%d", tokenCalls.Load())
	}
	if paths[0] != "/v1/projects/proj-1/locations/us-central1/publishers/google/models/gemini-2.5-flash:streamGenerateContent?alt=sse" || auths[0] != "Bearer ya29.mock-token|" {
		t.Fatalf("path %s auth %s", paths[0], auths[0])
	}
}

func TestVertexTokenExchangeFailureIsCredentialError(t *testing.T) {
	sa, _ := testServiceAccount(t)
	tok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(400)
		_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Invalid JWT Signature."}`)
	}))
	defer tok.Close()
	old := googleTokenURL
	googleTokenURL = tok.URL
	defer func() { googleTokenURL = old }()
	c := run(Request{Provider: ProviderVertex, APIKey: sa, Model: "gemini-2.5-flash", Cfg: ProviderCfg{Location: "global"}})
	ue, ok := c.err.(*UpstreamError)
	if !ok || ue.Status != 400 || IsRetryable(c.err) || strings.Contains(ue.Body, "PRIVATE KEY") {
		t.Fatalf("err %#v", c.err)
	}
	c = run(Request{Provider: ProviderVertex, APIKey: `{"client_email":"x"}`, Model: "gemini-2.5-flash"})
	if c.err == nil {
		t.Fatal("incomplete service account must fail")
	}
}

func TestVertexExpressKeyAndClaudeOnVertex(t *testing.T) {
	var path, key, auth string
	var body map[string]any
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, key, auth = r.URL.RequestURI(), r.Header.Get("x-goog-api-key"), r.Header.Get("Authorization")
		body = readJSON(r)
		if strings.Contains(path, "awPredict") {
			sse(w, "event: message_start\ndata: "+`{"type":"message_start","message":{"id":"msg_1","usage":{"input_tokens":5,"output_tokens":1}}}`,
				"event: content_block_start\ndata: "+`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"claude says hi"}}`,
				"event: message_delta\ndata: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`)
			return
		}
		sse(w, `data: {"candidates":[{"content":{"parts":[{"text":"express"}]},"finishReason":"STOP"}]}`)
	}))
	defer api.Close()
	c := run(Request{Provider: ProviderVertex, BaseURL: api.URL + "/v1", APIKey: "AQ.express", Model: "gemini-2.5-flash", Messages: []Message{{Role: "user", Content: "hi"}}})
	if c.err != nil || c.text != "express" || path != "/v1/publishers/google/models/gemini-2.5-flash:streamGenerateContent?alt=sse" || key != "AQ.express" || auth != "" {
		t.Fatalf("express: %+v path=%s", c, path)
	}
	c = run(Request{Provider: ProviderVertex, BaseURL: api.URL + "/v1", APIKey: "ya29.tok", Model: "claude-sonnet-4-6", MaxTokens: 100,
		Cfg: ProviderCfg{Project: "p", Location: "us-east5"}, Messages: []Message{{Role: "system", Content: "s"}, {Role: "user", Content: "hi"}}})
	if c.err != nil || c.text != "claude says hi" || c.usage == nil || c.usage.Output != 7 || c.usage.Input != 5 {
		t.Fatalf("claude: %+v", c)
	}
	if path != "/v1/projects/p/locations/us-east5/publishers/anthropic/models/claude-sonnet-4-6:streamRawPredict" || auth != "Bearer ya29.tok" {
		t.Fatalf("claude path %s auth %s", path, auth)
	}
	if body["anthropic_version"] != "vertex-2023-10-16" || body["model"] != nil || body["stream"] != true {
		t.Fatalf("claude body %v", body)
	}
}

// ---------- Anthropic ----------

func TestAnthropicStreamingThinkingToolsAndRoundTrip(t *testing.T) {
	var hdr http.Header
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
		bodies = append(bodies, readJSON(r))
		if len(bodies) == 1 {
			sse(w,
				"event: message_start\ndata: "+`{"type":"message_start","message":{"id":"msg_01","usage":{"input_tokens":20,"cache_read_input_tokens":100,"cache_creation_input_tokens":30,"output_tokens":1}}}`,
				"event: ping\ndata: "+`{"type":"ping"}`,
				"event: content_block_start\ndata: "+`{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`,
				"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me "}}`,
				"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"think"}}`,
				"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"SIG123"}}`,
				"event: content_block_stop\ndata: "+`{"type":"content_block_stop","index":0}`,
				"event: content_block_start\ndata: "+`{"type":"content_block_start","index":1,"content_block":{"type":"tool_use","id":"toolu_01","name":"get_weather","input":{}}}`,
				"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"{\"city\":"}}`,
				"event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":1,"delta":{"type":"input_json_delta","partial_json":"\"Tokyo\"}"}}`,
				"event: content_block_stop\ndata: "+`{"type":"content_block_stop","index":1}`,
				"event: message_delta\ndata: "+`{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":42}}`,
				"event: message_stop\ndata: "+`{"type":"message_stop"}`)
			return
		}
		sse(w, "event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"21 degrees"}}`,
			"event: message_delta\ndata: "+`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`)
	}))
	defer srv.Close()
	req := Request{Provider: ProviderAnthropic, BaseURL: srv.URL + "/v1", APIKey: "sk-ant-TEST", Model: "claude-sonnet-4-6", MaxTokens: 16000, Tools: weatherTool(),
		Reasoning: &ReasoningParam{Param: "reasoning_effort", Value: "medium"}, Temperature: ptr(0.3),
		Messages: []Message{{Role: "system", Content: "be brief"},
			{Role: "user", Content: []map[string]any{{"type": "text", "text": "weather?"}, {"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}}}}}}
	c := run(req)
	if c.err != nil {
		t.Fatal(c.err)
	}
	if hdr.Get("x-api-key") != "sk-ant-TEST" || hdr.Get("anthropic-version") != "2023-06-01" || hdr.Get("Authorization") != "" {
		t.Fatalf("headers %v", hdr)
	}
	b := bodies[0]
	th := b["thinking"].(map[string]any)
	if th["type"] != "enabled" || th["budget_tokens"].(float64) != 8192 || b["temperature"] != nil || b["max_tokens"].(float64) != 16000 {
		t.Fatalf("thinking/temperature: %v", b)
	}
	if b["system"].([]any)[0].(map[string]any)["text"] != "be brief" || b["tools"].([]any)[0].(map[string]any)["input_schema"] == nil {
		t.Fatalf("system/tools: %v", b)
	}
	img := b["messages"].([]any)[0].(map[string]any)["content"].([]any)[1].(map[string]any)
	if img["type"] != "image" || img["source"].(map[string]any)["type"] != "base64" || img["source"].(map[string]any)["media_type"] != "image/png" {
		t.Fatalf("image block %v", img)
	}
	if c.reasoning != "let me think" || len(c.calls) != 1 || c.calls[0].ID != "toolu_01" || c.calls[0].Function.Arguments != `{"city":"Tokyo"}` || c.finish != "tool_calls" {
		t.Fatalf("stream %+v", c)
	}
	// 输入 = 未缓存 + 缓存读 + 缓存写；缓存读 / 写单独计
	if u := c.usage; u == nil || u.Input != 150 || u.CachedInput != 100 || u.CacheWrite != 30 || u.Output != 42 {
		t.Fatalf("usage %+v", u)
	}
	if len(c.ids) != 1 || c.ids[0] != "msg_01" || c.state == nil {
		t.Fatalf("ids/state %v %s", c.ids, c.state)
	}
	// 工具往返：thinking 块（含签名）必须原样放在 assistant 消息最前面
	req.Messages = append(req.Messages,
		Message{Role: "assistant", Content: "", ToolCalls: c.calls, State: c.state},
		Message{Role: "tool", ToolCallID: "toolu_01", Content: "21C"})
	c2 := run(req)
	if c2.err != nil || c2.text != "21 degrees" || c2.finish != "stop" {
		t.Fatalf("second %+v", c2)
	}
	msgs := bodies[1]["messages"].([]any)
	asst := msgs[1].(map[string]any)["content"].([]any)
	if asst[0].(map[string]any)["type"] != "thinking" || asst[0].(map[string]any)["signature"] != "SIG123" || asst[1].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("assistant blocks %v", asst)
	}
	res := msgs[2].(map[string]any)
	if res["role"] != "user" || res["content"].([]any)[0].(map[string]any)["tool_use_id"] != "toolu_01" {
		t.Fatalf("tool_result %v", res)
	}
}

func ptr[T any](v T) *T { return &v }

func TestAnthropicAdaptiveThinkingForNewModels(t *testing.T) {
	for model, adaptive := range map[string]bool{"claude-sonnet-4-6": false, "claude-opus-4-7": true, "claude-opus-5-6": true, "claude-haiku-4-5-20251001": false, "us.anthropic.claude-sonnet-5-5-v1:0": true} {
		b := map[string]any{}
		anthropicThinking(b, Request{Model: model, ReasoningEffort: "high"}, 8000)
		th, _ := b["thinking"].(map[string]any)
		if (th["type"] == "adaptive") != adaptive {
			t.Errorf("%s: %v", model, b)
		}
		if adaptive && b["output_config"].(map[string]any)["effort"] != "high" {
			t.Errorf("%s: %v", model, b)
		}
	}
}

func TestAnthropicErrors(t *testing.T) {
	mode := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if mode == 0 {
			w.WriteHeader(401)
			_, _ = io.WriteString(w, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`)
			return
		}
		sse(w, "event: content_block_delta\ndata: "+`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"par"}}`,
			"event: error\ndata: "+`{"type":"error","error":{"type":"overloaded_error","message":"Overloaded"}}`)
	}))
	defer srv.Close()
	r := Request{Provider: ProviderAnthropic, BaseURL: srv.URL + "/v1", APIKey: "bad", Model: "claude-sonnet-4-6"}
	c := run(r)
	if ue, ok := c.err.(*UpstreamError); !ok || ue.Status != 401 || IsRetryable(c.err) {
		t.Fatalf("401: %#v", c.err)
	}
	mode = 1
	c = run(r)
	if ue, ok := c.err.(*UpstreamError); !ok || ue.Status != 529 || !IsRetryable(c.err) || c.text != "par" {
		t.Fatalf("overloaded: %#v %q", c.err, c.text)
	}
}

func TestAnthropicNonStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if readJSON(r)["stream"] != false {
			t.Error("stream flag")
		}
		_, _ = io.WriteString(w, `{"id":"msg_9","content":[{"type":"text","text":"whole"},{"type":"tool_use","id":"toolu_9","name":"get_weather","input":{"city":"Oslo"}}],"stop_reason":"tool_use","usage":{"input_tokens":3,"output_tokens":4}}`)
	}))
	defer srv.Close()
	c := run(Request{Provider: ProviderAnthropic, BaseURL: srv.URL + "/v1", APIKey: "k", Model: "claude-haiku-4-5", NoStream: true})
	if c.err != nil || c.text != "whole" || len(c.calls) != 1 || c.calls[0].Function.Arguments != `{"city":"Oslo"}` || c.usage.Input != 3 || c.finish != "tool_calls" {
		t.Fatalf("%+v", c)
	}
}

// ---------- Azure ----------

func TestAzureV1AndLegacyRoutes(t *testing.T) {
	var path string
	var hdr http.Header
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, hdr, body = r.URL.RequestURI(), r.Header.Clone(), readJSON(r)
		sse(w, `data: {"id":"chatcmpl-1","choices":[{"delta":{"content":"hi"}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":9,"completion_tokens":3,"prompt_tokens_details":{"cached_tokens":4}}}`, "data: [DONE]")
	}))
	defer srv.Close()
	req := Request{Provider: ProviderAzure, BaseURL: srv.URL, APIKey: "azkey", Model: "gpt-5-mini", MaxTokens: 500, Temperature: ptr(0.5),
		Cfg: ProviderCfg{Deployments: map[string]string{"gpt-5-mini": "my-dep"}}, Messages: []Message{{Role: "user", Content: "hi"}}}
	c := run(req)
	if c.err != nil || c.text != "hi" || c.usage.CachedInput != 4 || c.usage.Input != 9 {
		t.Fatalf("%+v", c)
	}
	if path != "/openai/v1/chat/completions" || hdr.Get("api-key") != "azkey" || hdr.Get("Authorization") != "Bearer azkey" {
		t.Fatalf("v1: %s %v", path, hdr)
	}
	if body["model"] != "my-dep" || body["max_completion_tokens"].(float64) != 500 || body["max_tokens"] != nil || body["temperature"] != nil {
		t.Fatalf("reasoning-model body: %v", body)
	}
	req.Cfg.APIVersion = "2024-10-21"
	req.Model = "gpt-4o"
	req.Cfg.Deployments = nil
	run(req)
	if path != "/openai/deployments/gpt-4o/chat/completions?api-version=2024-10-21" || body["model"] != nil || body["max_tokens"].(float64) != 500 || body["temperature"].(float64) != 0.5 {
		t.Fatalf("legacy: %s %v", path, body)
	}
}

func TestAzureContentFilterAndDeploymentErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(404)
		_, _ = io.WriteString(w, `{"error":{"code":"DeploymentNotFound","message":"The API deployment for this resource does not exist."}}`)
	}))
	defer srv.Close()
	c := run(Request{Provider: ProviderAzure, BaseURL: srv.URL, APIKey: "k", Model: "x"})
	if ue, ok := c.err.(*UpstreamError); !ok || ue.Status != 404 || !strings.Contains(ue.Body, "DeploymentNotFound") {
		t.Fatalf("%#v", c.err)
	}
}

// ---------- OpenRouter ----------

func TestOpenRouterReasoningDetailsReplayAndMidStreamError(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		bodies = append(bodies, readJSON(r))
		switch len(bodies) {
		case 1:
			sse(w, `data: {"id":"gen-1","choices":[{"delta":{"reasoning":"a","reasoning_details":[{"type":"reasoning.text","text":"ab","index":0}]}}]}`,
				`data: {"choices":[{"delta":{"reasoning_details":[{"type":"reasoning.text","text":"cd","index":0,"signature":"S"}]}}]}`,
				`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"get_weather","arguments":"{}"}}]},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":5,"completion_tokens":2,"cost":0.001}}`, "data: [DONE]")
		case 2:
			sse(w, `data: {"choices":[{"delta":{"content":"par"}}]}`,
				`data: {"error":{"code":502,"message":"Provider disconnected"},"choices":[{"delta":{"content":""},"finish_reason":"error"}]}`)
		}
	}))
	defer srv.Close()
	req := Request{BaseURL: srv.URL, APIKey: "k", Model: "anthropic/claude-sonnet-4.6", KeepReasoningDetails: true, Tools: weatherTool(),
		Messages: []Message{{Role: "user", Content: "hi"}}}
	c := run(req)
	if c.err != nil || len(c.calls) != 1 || c.state == nil || c.usage.Cost == nil {
		t.Fatalf("%+v", c)
	}
	req.Messages = append(req.Messages, Message{Role: "assistant", ToolCalls: c.calls, State: c.state}, Message{Role: "tool", ToolCallID: "call_1", Content: "x"})
	c = run(req)
	asst := bodies[1]["messages"].([]any)[1].(map[string]any)
	rd := asst["reasoning_details"].([]any)
	if len(rd) != 1 || rd[0].(map[string]any)["text"] != "abcd" || rd[0].(map[string]any)["signature"] != "S" {
		t.Fatalf("reasoning_details not replayed unmodified: %v", asst)
	}
	if ue, ok := c.err.(*UpstreamError); !ok || ue.Status != 502 || !IsRetryable(c.err) {
		t.Fatalf("mid-stream error: %#v", c.err)
	}
	// 非 OpenRouter 渠道不回传 reasoning_details
	req.KeepReasoningDetails = false
	bodies = bodies[:1]
	run(req)
	if _, has := bodies[1]["messages"].([]any)[1].(map[string]any)["reasoning_details"]; has {
		t.Fatal("reasoning_details leaked to a non-OpenRouter upstream")
	}
}

func TestOpenAIPathShortensForeignToolCallIDs(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body = readJSON(r)
		sse(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, "data: [DONE]")
	}))
	defer srv.Close()
	long := "call_vtx_0_abcd~" + strings.Repeat("c2ln+/=", 40)
	run(Request{BaseURL: srv.URL, APIKey: "k", Model: "m", Messages: []Message{{Role: "user", Content: "x"},
		{Role: "assistant", ToolCalls: []ToolCall{{ID: long, Type: "function"}}}, {Role: "tool", ToolCallID: long, Content: "r"}}})
	ms := body["messages"].([]any)
	a := ms[1].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["id"].(string)
	tr := ms[2].(map[string]any)["tool_call_id"].(string)
	if a != tr || len(a) > 40 || a == long {
		t.Fatalf("ids %q %q", a, tr)
	}
}

// ---------- Bedrock ----------

// AWS 文档里的 SigV4 示例（IAM ListUsers，2015-08-30T12:36:00Z）：签名必须与文档给出的一致。
func TestSigV4MatchesAWSDocumentedExample(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://iam.amazonaws.com/?Action=ListUsers&Version=2010-05-08", nil)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	SignV4(req, nil, &AWSCreds{AccessKeyID: "AKIDEXAMPLE", SecretAccessKey: "wJalrXUtnFEMI/K7MDENG+bPxRfiCYEXAMPLEKEY"}, "us-east-1", "iam", time.Date(2015, 8, 30, 12, 36, 0, 0, time.UTC))
	want := "AWS4-HMAC-SHA256 Credential=AKIDEXAMPLE/20150830/us-east-1/iam/aws4_request, SignedHeaders=content-type;host;x-amz-date, Signature=5d672d79c15b13162d9279b0855cfba6789a8edb4c82c400e06b5924a6f2b5d7"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestBedrockConverseStreamSigV4ToolRoundTripAndUsage(t *testing.T) {
	var gotPath, auth, tokenHdr string
	var bodies []map[string]any
	frame := func(typ string, payload string) []byte {
		return encodeEventFrame(map[string]string{":message-type": "event", ":event-type": typ, ":content-type": "application/json"}, []byte(payload))
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, auth, tokenHdr = r.URL.EscapedPath(), r.Header.Get("Authorization"), r.Header.Get("X-Amz-Security-Token")
		bodies = append(bodies, readJSON(r))
		w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
		w.Header().Set("X-Amzn-Requestid", "req-123")
		var fr [][]byte
		if len(bodies) == 1 {
			fr = [][]byte{
				frame("messageStart", `{"role":"assistant"}`),
				frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"text":"thinking "}}}`),
				frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"reasoningContent":{"signature":"BSIG"}}}`),
				frame("contentBlockStop", `{"contentBlockIndex":0}`),
				frame("contentBlockStart", `{"contentBlockIndex":1,"start":{"toolUse":{"toolUseId":"tooluse_1","name":"get_weather"}}}`),
				frame("contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"{\"city\":"}}}`),
				frame("contentBlockDelta", `{"contentBlockIndex":1,"delta":{"toolUse":{"input":"\"Tokyo\"}"}}}`),
				frame("contentBlockStop", `{"contentBlockIndex":1}`),
				frame("messageStop", `{"stopReason":"tool_use"}`),
				frame("metadata", `{"usage":{"inputTokens":11,"outputTokens":22,"cacheReadInputTokens":50,"cacheWriteInputTokens":5,"totalTokens":88}}`),
			}
		} else {
			fr = [][]byte{frame("contentBlockDelta", `{"contentBlockIndex":0,"delta":{"text":"sunny"}}`), frame("messageStop", `{"stopReason":"end_turn"}`)}
		}
		for _, f := range fr {
			_, _ = w.Write(f)
		}
	}))
	defer srv.Close()
	creds, _ := json.Marshal(AWSCreds{AccessKeyID: "AKIATEST", SecretAccessKey: "secret", SessionToken: "sess"})
	req := Request{Provider: ProviderBedrock, BaseURL: srv.URL, APIKey: string(creds), Model: "us.anthropic.claude-sonnet-4-6-v1:0", MaxTokens: 8000, Tools: weatherTool(),
		Reasoning: &ReasoningParam{Param: "thinking_budget", Value: 4096}, Cfg: ProviderCfg{Region: "us-east-1"},
		Messages: []Message{{Role: "system", Content: "sys"}, {Role: "user", Content: []map[string]any{{"type": "text", "text": "hi"}, {"type": "image_url", "image_url": map[string]any{"url": "data:image/jpeg;base64,/9j/"}}}}}}
	c := run(req)
	if c.err != nil {
		t.Fatal(c.err)
	}
	if gotPath != "/model/us.anthropic.claude-sonnet-4-6-v1%3A0/converse-stream" {
		t.Fatalf("path %s", gotPath)
	}
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=AKIATEST/") || !strings.Contains(auth, "/us-east-1/bedrock/aws4_request") ||
		!strings.Contains(auth, "SignedHeaders=content-type;host;x-amz-date;x-amz-security-token") || tokenHdr != "sess" {
		t.Fatalf("auth %s", auth)
	}
	b := bodies[0]
	if b["additionalModelRequestFields"].(map[string]any)["thinking"].(map[string]any)["budget_tokens"].(float64) != 4096 || b["inferenceConfig"].(map[string]any)["temperature"] != nil {
		t.Fatalf("body %v", b)
	}
	if b["toolConfig"].(map[string]any)["tools"].([]any)[0].(map[string]any)["toolSpec"].(map[string]any)["inputSchema"].(map[string]any)["json"] == nil {
		t.Fatalf("toolSpec %v", b["toolConfig"])
	}
	img := b["messages"].([]any)[0].(map[string]any)["content"].([]any)[1].(map[string]any)["image"].(map[string]any)
	if img["format"] != "jpeg" || img["source"].(map[string]any)["bytes"] != "/9j/" {
		t.Fatalf("image %v", img)
	}
	if c.reasoning != "thinking " || len(c.calls) != 1 || c.calls[0].Function.Arguments != `{"city":"Tokyo"}` || c.finish != "tool_calls" || len(c.ids) != 1 || c.ids[0] != "req-123" {
		t.Fatalf("stream %+v", c)
	}
	if u := c.usage; u == nil || u.Input != 66 || u.CachedInput != 50 || u.CacheWrite != 5 || u.Output != 22 {
		t.Fatalf("usage %+v", u)
	}
	req.Messages = append(req.Messages, Message{Role: "assistant", ToolCalls: c.calls, State: c.state}, Message{Role: "tool", ToolCallID: "tooluse_1", Content: "21C"})
	c2 := run(req)
	if c2.err != nil || c2.text != "sunny" {
		t.Fatalf("second %+v", c2)
	}
	msgs := bodies[1]["messages"].([]any)
	asst := msgs[1].(map[string]any)["content"].([]any)
	rc := asst[0].(map[string]any)["reasoningContent"].(map[string]any)["reasoningText"].(map[string]any)
	if rc["text"] != "thinking " || rc["signature"] != "BSIG" || asst[1].(map[string]any)["toolUse"].(map[string]any)["toolUseId"] != "tooluse_1" {
		t.Fatalf("reasoning not replayed: %v", asst)
	}
	tr := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)["toolResult"].(map[string]any)
	if tr["toolUseId"] != "tooluse_1" {
		t.Fatalf("toolResult %v", tr)
	}
}

func TestBedrockBearerKeyErrorsAndExceptions(t *testing.T) {
	mode := 0
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		switch mode {
		case 0:
			w.Header().Set("X-Amzn-Errortype", "ThrottlingException:http://internal.amazon.com/coral/")
			w.WriteHeader(429)
			_, _ = io.WriteString(w, `{"message":"Too many requests"}`)
		case 1:
			w.Header().Set("Content-Type", "application/vnd.amazon.eventstream")
			_, _ = w.Write(encodeEventFrame(map[string]string{":message-type": "event", ":event-type": "contentBlockDelta"}, []byte(`{"contentBlockIndex":0,"delta":{"text":"x"}}`)))
			_, _ = w.Write(encodeEventFrame(map[string]string{":message-type": "exception", ":exception-type": "throttlingException"}, []byte(`{"message":"slow down"}`)))
		case 2:
			_, _ = io.WriteString(w, `{"output":{"message":{"role":"assistant","content":[{"text":"whole"}]}},"stopReason":"max_tokens","usage":{"inputTokens":1,"outputTokens":2}}`)
		}
	}))
	defer srv.Close()
	req := Request{Provider: ProviderBedrock, BaseURL: srv.URL, APIKey: "ABSKexample", Model: "amazon.nova-pro-v1:0", Messages: []Message{{Role: "user", Content: "hi"}}}
	c := run(req)
	ue, ok := c.err.(*UpstreamError)
	if !ok || ue.Status != 429 || !strings.Contains(ue.Body, "ThrottlingException") || !IsRetryable(c.err) || auth != "Bearer ABSKexample" {
		t.Fatalf("%#v auth=%s", c.err, auth)
	}
	mode = 1
	c = run(req)
	if ue, ok := c.err.(*UpstreamError); !ok || ue.Status != 429 || c.text != "x" {
		t.Fatalf("exception frame: %#v", c.err)
	}
	mode = 2
	req.NoStream = true
	c = run(req)
	if c.err != nil || c.text != "whole" || c.finish != "length" || !Truncated(c.finish) || c.usage.Output != 2 {
		t.Fatalf("non-stream %+v", c)
	}
	if run(Request{Provider: ProviderBedrock, APIKey: `{"accessKeyId":"a"}`, Model: "m"}).err == nil {
		t.Fatal("incomplete AWS credentials must fail")
	}
	if run(Request{Provider: ProviderBedrock, APIKey: `{"accessKeyId":"a","secretAccessKey":"b"}`, Model: "m"}).err == nil {
		t.Fatal("missing region must fail")
	}
}

func TestEventFrameRejectsCorruption(t *testing.T) {
	f := encodeEventFrame(map[string]string{":event-type": "x"}, []byte(`{}`))
	f[len(f)-1] ^= 0xff
	if _, err := readEventFrame(strings.NewReader(string(f))); err == nil {
		t.Fatal("corrupted CRC must be rejected")
	}
	_ = fmt.Sprint
}

func TestSafeToolID(t *testing.T) {
	if SafeToolID("toolu_01-A") != "toolu_01-A" {
		t.Fatal("valid id changed")
	}
	a, b := SafeToolID("x~y+z/="), SafeToolID("x~y+z/=")
	if a != b || !toolIDOK.MatchString(a) || SafeToolID(strings.Repeat("a", 80)) == strings.Repeat("a", 80) {
		t.Fatal("unsafe ids must map deterministically to valid ones")
	}
}
