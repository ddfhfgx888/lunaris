package netguard

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"runtime"
	"testing"
	"time"
)

// 每次取一个新客户端发请求，连接和协程数量不能跟着增长。
func TestClientsShareConnections(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer srv.Close()
	get := func() {
		resp, err := Client(5*time.Second, true).Get(srv.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	get()
	before := runtime.NumGoroutine()
	for range 50 {
		get()
	}
	if n := runtime.NumGoroutine(); n > before+10 {
		t.Fatalf("协程从 %d 增加到 %d", before, n)
	}
	if Client(time.Second, true).Transport == Client(time.Second, false).Transport {
		t.Fatal("允许内网与不允许内网的客户端不能共用连接")
	}
}

func TestBlockedEmbeddedIPv4(t *testing.T) {
	for ip, want := range map[string]bool{
		"64:ff9b::7f00:1": true, "64:ff9b::a9fe:a9fe": true, "64:ff9b::808:808": false, "64:ff9b:1::1": true,
		"2002:7f00:1::": true, "2002:a00:1::1": true, "2002:808:808::1": false, "::127.0.0.1": true, "::10.0.0.1": true,
		"::ffff:169.254.169.254": true, "fec0::1": true, "2606:4700::1111": false, "8.8.8.8": false,
	} {
		if got := IsBlocked(netip.MustParseAddr(ip)); got != want {
			t.Errorf("IsBlocked(%s) = %v", ip, got)
		}
	}
}
