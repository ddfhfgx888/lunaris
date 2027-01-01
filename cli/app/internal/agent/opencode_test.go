package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestRealOpenCode(t *testing.T) {
	bin := os.Getenv("TEST_OC")
	if bin == "" {
		t.Skip("set TEST_OC to OpenCode executable")
	}
	home := t.TempDir()
	for _, k := range []string{"HOME", "USERPROFILE", "XDG_DATA_HOME", "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_STATE_HOME"} {
		t.Setenv(k, home)
	}
	t.Setenv("LUNARIS_AGENT_TOKEN", "")
	var issued atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock" || r.URL.Path != "/v1/chat/completions" {
			t.Error("unexpected request")
			w.WriteHeader(403)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "test-write-marker") && !issued.Swap(true) {
			args, _ := json.Marshal(map[string]string{"filePath": "deny.txt", "content": "must not be written"})
			chunk, _ := json.Marshal(object{"id": "test", "object": "chat.completion.chunk", "model": "mock", "choices": []object{{"index": 0, "delta": object{"role": "assistant", "tool_calls": []object{{"index": 0, "id": "call1", "type": "function", "function": object{"name": "write", "arguments": string(args)}}}}, "finish_reason": "tool_calls"}}})
			fmt.Fprintf(w, "data: %s\n\ndata: [DONE]\n\n", chunk)
			return
		}
		fmt.Fprint(w, "data: "+`{"id":"test","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":{"role":"assistant","content":"hello"},"finish_reason":null}]}`+"\n\ndata: "+`{"id":"test","object":"chat.completion.chunk","model":"mock","choices":[{"index":0,"delta":{"content":" world"},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	}))
	defer api.Close()
	e := New(client.New(config.AuthConfig{Host: api.URL, AccessToken: "mock"}), nil)
	sess := config.NewSession(home, "mock", "ask", "")
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	asked, started, finished := false, false, false
	for i, prompt := range []string{"test", "test-write-marker"} {
		var out strings.Builder
		err := e.runOpenCode(ctx, bin, sess, prompt, func(ev Event) {
			if ev.Type == EvToolStart {
				started = true
			}
			if ev.Type == EvToolDone {
				finished = true
			}
			out.WriteString(ev.Delta)
		}, func(_ context.Context, ev Event) ApprovalDecision { asked = true; return DecisionDeny })
		if err != nil || (i == 0 && out.String() != "hello world") {
			t.Fatalf("turn %d: %v text=%q", i, err, out.String())
		}
	}
	if _, err := os.Stat(home + "/deny.txt"); !os.IsNotExist(err) || !asked || !started || !finished {
		t.Fatalf("approval=%v started=%v finished=%v fileErr=%v", asked, started, finished, err)
	}
}
