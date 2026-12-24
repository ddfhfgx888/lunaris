package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 所有模型请求都受内网防护：默认拒绝并说明 LUNARIS_ALLOW_PRIVATE_NET；设置后照常工作。
func TestModelCallsPrivateNetGuard(t *testing.T) {
	e := newREnv(t)
	hits := 0
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		b, _ := io.ReadAll(r.Body)
		switch {
		case strings.HasSuffix(r.URL.Path, "/embeddings"):
			_, _ = io.WriteString(w, `{"data":[{"index":0,"embedding":[1,0]}]}`)
		case strings.HasSuffix(r.URL.Path, "/audio/speech"):
			_, _ = io.WriteString(w, "MP3DATA")
		case strings.HasSuffix(r.URL.Path, "/audio/transcriptions"):
			_, _ = io.WriteString(w, `{"text":"pong"}`)
		case strings.Contains(string(b), `"stream":true`):
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"pong\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n")
		default:
			_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"pong"},"finish_reason":"stop"}]}`)
		}
	}))
	defer up.Close()
	ch := e.channel(t, "lan", up.URL)
	e.model(t, "m1", ch, nil)
	e.model(t, "asr", ch, map[string]any{"capabilities": []string{"transcription"}})
	e.model(t, "tts", ch, map[string]any{"capabilities": []string{"tts"}})
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k"}))).Key
	calls := map[string]func() string{
		"test channel": func() string {
			_, b := e.call("POST", api5+"/platform/channels/"+ch+"/test", e.tok, map[string]string{"model": "up"})
			return string(b)
		},
		"chat": func() string { _, b := e.send("m1", nil); return b },
		"v1 stream": func() string {
			_, b := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "m1", "stream": true, "messages": userMsg("hi")}, nil)
			return b
		},
		"v1 whole": func() string {
			_, b := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "m1", "messages": userMsg("hi")}, nil)
			return b
		},
		"embeddings": func() string {
			if _, _, err := embedCall(context.Background(), up.URL, "k", "m", []string{"x"}); err != nil {
				return err.Error()
			}
			return "pong"
		},
		"speech": func() string {
			_, b := e.call("POST", api5+"/speech", e.tok, map[string]string{"text": "hi", "model": "tts"})
			return strings.ReplaceAll(string(b), "MP3DATA", "pong")
		},
		"transcribe": func() string {
			_, b := postAudioNamed(e.env, e.tok, "rec.m4a", "audio/mp4", []byte("data"))
			return string(b)
		},
	}
	defer gateway.AllowPrivateNet(true)
	for _, allow := range []bool{false, true} { // 先测拒绝：避免复用已建立的连接
		gateway.AllowPrivateNet(allow)
		hits = 0
		for name, call := range calls {
			routeBreaker.reset()
			b := call()
			if allow && !strings.Contains(b, "pong") {
				t.Errorf("%s: 允许内网时应成功: %s", name, b)
			}
			if !allow && (!strings.Contains(b, "LUNARIS_ALLOW_PRIVATE_NET") || strings.Contains(b, "127.0.0.1")) {
				t.Errorf("%s: 应拒绝并说明 LUNARIS_ALLOW_PRIVATE_NET: %s", name, b)
			}
		}
		if !allow && hits != 0 {
			t.Errorf("拒绝时不应有请求到达上游: %d", hits)
		}
	}
}
