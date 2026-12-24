package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestIsVertexURL(t *testing.T) {
	if !isVertexURL("https://aiplatform.googleapis.com/v1/publishers/google") {
		t.Fatal("expected Express Mode URL to match")
	}
	if !isVertexURL("https://us-central1-aiplatform.googleapis.com/v1/projects/p/locations/us-central1/publishers/google") {
		t.Fatal("expected regional Vertex URL to match")
	}
	if isVertexURL("https://aiplatform.googleapis.com/v1/projects/p/locations/global/endpoints/openapi") {
		t.Fatal("expected OpenAI compat Vertex URL not to match native Vertex")
	}
	if isVertexURL("https://openrouter.ai/api/v1") {
		t.Fatal("expected OpenRouter URL not to match")
	}
}

func TestBuildVertexBodyAndStreaming(t *testing.T) {
	var gotPath, gotKey string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.RequestURI()
		gotKey = r.Header.Get("x-goog-api-key")
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &gotBody)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"responseId\":\"resp_123\",\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"thinking...\",\"thought\":true}]}}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Hello \"},{\"functionCall\":{\"name\":\"get_weather\",\"args\":{\"city\":\"Tokyo\"}},\"thoughtSignature\":\"sig_abc\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":12,\"candidatesTokenCount\":5,\"thoughtsTokenCount\":7,\"cachedContentTokenCount\":3}}\n\n"))
	}))
	defer srv.Close()

	// Use streamVertex directly against httptest server (since httptest URL is 127.0.0.1)
	ch := make(chan Event, 16)
	go func() {
		defer close(ch)
		streamVertex(context.Background(), Request{
			BaseURL: srv.URL + "/v1/publishers/google",
			APIKey:  "AQ.test-key",
			Model:   "google/gemini-4-neon",
			Messages: []Message{
				{Role: "system", Content: "Be concise."},
				{Role: "user", Content: []map[string]any{
					{"type": "text", "text": "Check weather"},
					{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64,AAAA"}},
				}},
			},
			Tools: []ToolDef{{
				Name:        "get_weather",
				Description: "Get weather",
				Parameters:  map[string]any{"$schema": "http://json-schema.org/draft-07/schema#", "type": "object", "additionalProperties": false, "properties": map[string]any{"city": map[string]any{"type": "string"}}},
			}},
			ReasoningEffort: "low",
		}, ch)
	}()

	var text, reasoning, finish string
	var usage *Usage
	var calls []ToolCall
	var reqIDs []string
	for ev := range ch {
		if ev.Err != nil {
			t.Fatalf("unexpected err: %v", ev.Err)
		}
		text += ev.Text
		reasoning += ev.Reasoning
		if ev.FinishReason != "" {
			finish = ev.FinishReason
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
		if len(ev.ToolCalls) > 0 {
			calls = append(calls, ev.ToolCalls...)
		}
		if len(ev.RequestIDs) > 0 {
			reqIDs = append(reqIDs, ev.RequestIDs...)
		}
	}

	if gotPath != "/v1/publishers/google/models/gemini-4-neon:streamGenerateContent?alt=sse" {
		t.Fatalf("unexpected path: %s", gotPath)
	}
	if gotKey != "AQ.test-key" {
		t.Fatalf("expected x-goog-api-key header, got %q", gotKey)
	}
	if reasoning != "thinking..." || text != "Hello " || finish != "tool_calls" {
		t.Fatalf("unexpected stream output: reasoning=%q text=%q finish=%q", reasoning, text, finish)
	}
	if usage == nil || usage.Input != 12 || usage.Output != 12 || usage.CachedInput != 3 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
	if len(calls) != 1 || calls[0].Function.Name != "get_weather" || !strings.Contains(calls[0].Function.Arguments, "Tokyo") {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
	if len(reqIDs) != 1 || reqIDs[0] != "resp_123" {
		t.Fatalf("unexpected reqIDs: %+v", reqIDs)
	}
	// 签名拼在工具调用 ID 里（服务重启后仍能回传），同时进程内缓存按不带签名的 ID 保留一份
	base, sig := splitToolSig(calls[0].ID)
	if sig != "sig_abc" || getThoughtSig(base) != "sig_abc" {
		t.Fatalf("expected thoughtSignature in id, got %q", calls[0].ID)
	}
	// Verify unsupported schema keys were stripped
	tools := gotBody["tools"].([]any)[0].(map[string]any)["functionDeclarations"].([]any)[0].(map[string]any)["parameters"].(map[string]any)
	if _, has := tools["additionalProperties"]; has {
		t.Fatal("expected additionalProperties to be stripped")
	}
	if _, has := tools["$schema"]; has {
		t.Fatal("expected $schema to be stripped")
	}
}
