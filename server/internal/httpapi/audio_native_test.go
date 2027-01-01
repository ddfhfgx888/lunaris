package httpapi

import (
	"context"
	"encoding/json"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"io"
	"net/http"
	"strings"
	"testing"
)

type nativeVoiceTransport func(*http.Request) (*http.Response, error)

func (f nativeVoiceTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestNativeVoiceAdapters(t *testing.T) {
	client := gateway.Client()
	saved := client.Transport
	defer func() { client.Transport = saved }()
	client.Transport = nativeVoiceTransport(func(req *http.Request) (*http.Response, error) {
		b, _ := io.ReadAll(req.Body)
		if !json.Valid(b) {
			t.Fatal("invalid JSON")
		}
		var response string
		switch req.URL.Path {
		case "/minimax/v1/t2a_v2":
			if req.Header.Get("Authorization") != "Bearer mock" || !strings.Contains(string(b), "Chinese (Mandarin)_Warm_Bestie") {
				t.Fatal("voice request")
			}
			response = `{"data":{"audio":"49443300"},"base_resp":{"status_code":0}}`
		case "/v1/publishers/google/models/gemini-3.5-flash-lite:generateContent":
			if req.Header.Get("x-goog-api-key") != "mock" || !strings.Contains(string(b), "SUQzAA==") {
				t.Fatal("Vertex audio request")
			}
			response = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"thought":true,"text":"skip"},{"text":"{\"text\":\"你好\"}"}]}}]}`
		default:
			t.Fatalf("unexpected endpoint %s", req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(response))}, nil
	})
	ctx := context.Background()
	m := &transcribeModel{BaseURL: "https://api.openlux.ai/v1", Upstream: "speech-2.8-turbo"}
	resp, err := forwardSpeech(ctx, m, "mock", "你好", "alloy")
	if err != nil {
		t.Fatal(err)
	}
	audio, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	m = &transcribeModel{BaseURL: "https://aiplatform.googleapis.com/v1/publishers/google", Upstream: "gemini-3.5-flash-lite"}
	text, _, err := forwardTranscription(ctx, m, "mock", "a.mp3", "audio/mpeg", audio, "zh")
	if err != nil || text != "你好" {
		t.Fatalf("%q %v", text, err)
	}
}

func TestLiveVoiceAliases(t *testing.T) {
	for _, voice := range []string{"marin", "cedar", "coral", "sage", "alloy", "verse", "shimmer", "ash", "ballad", "echo", "nova", "onyx", "fable"} {
		if mandarinVoices[voice] == "" {
			t.Errorf("missing MiniMax voice for %s", voice)
		}
	}
}
