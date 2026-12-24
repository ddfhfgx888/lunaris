package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 上游说到一半停住：到时间就按超时结束；期间有心跳则继续等。
func TestStreamIdleTimeout(t *testing.T) {
	old := StreamIdleTimeout
	StreamIdleTimeout = 400 * time.Millisecond
	t.Cleanup(func() { StreamIdleTimeout = old })
	stop := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		send := func(s string) { fmt.Fprint(w, s); w.(http.Flusher).Flush() }
		send("data: {\"choices\":[{\"delta\":{\"content\":\"前半\"}}]}\n\n")
		for range 5 {
			time.Sleep(200 * time.Millisecond)
			send(": keepalive\n\n")
		}
		send("data: {\"choices\":[{\"delta\":{\"content\":\"后半\"}}]}\n\n")
		<-stop
	}))
	defer srv.Close()
	defer close(stop)
	out := make(chan Event, 16)
	go Stream(context.Background(), Request{BaseURL: srv.URL, APIKey: "k", Model: "m", Messages: []Message{{Role: "user", Content: "hi"}}}, out)
	text, start := "", time.Now()
	var err error
	for e := range out {
		text += e.Text
		if e.Err != nil {
			err = e.Err
		}
	}
	if text != "前半后半" || !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 5*time.Second {
		t.Fatalf("text=%q err=%v", text, err)
	}
}

func TestCanTryNext(t *testing.T) {
	for st, want := range map[int]bool{400: false, 401: true, 402: true, 403: true, 404: false, 429: true, 500: true} {
		if got := CanTryNext(&UpstreamError{Status: st}); got != want {
			t.Errorf("%d: %v", st, got)
		}
	}
}
