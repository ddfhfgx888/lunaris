package netguard

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestIsBlockedIgnoresZone(t *testing.T) {
	for _, a := range []string{"::1%lo", "fe80::1%eth0", "fd00::1%1", "127.0.0.1", "::ffff:10.0.0.1", "169.254.169.254"} {
		if !IsBlocked(netip.MustParseAddr(a)) {
			t.Errorf("%s 应被拒绝", a)
		}
	}
	for _, a := range []string{"1.1.1.1", "2606:4700::1111"} {
		if IsBlocked(netip.MustParseAddr(a)) {
			t.Errorf("%s 不应被拒绝", a)
		}
	}
}

// 重定向到别的主机时不能带上密钥头（Go 只会去掉 Authorization / Cookie），也不能用 Referer 泄露查询串里的密钥；同主机保持原样。
func TestRedirectDropsSecretsAcrossHosts(t *testing.T) {
	got := make(chan http.Header, 1)
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got <- r.Header.Clone() }))
	defer dst.Close()
	to := ""
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusTemporaryRedirect) }))
	defer src.Close()
	u, _ := url.Parse(dst.URL)
	run := func(target string) http.Header {
		to = target
		req, _ := http.NewRequest("GET", src.URL+"/api.php?key=merchant-secret", nil)
		for _, h := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "Api-Key", "X-Custom-Token"} {
			req.Header.Set(h, "top-secret")
		}
		req.Header.Set("Accept", "application/json")
		c := Client(5*time.Second, true)
		c.Transport = http.DefaultTransport // localhost 可能先解析到 ::1，用会逐个尝试地址的拨号
		resp, err := c.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return <-got
	}
	h := run("http://localhost:" + u.Port() + "/") // 127.0.0.1 → localhost：不同主机
	for k, v := range h {
		if s := strings.Join(v, ","); strings.Contains(s, "secret") {
			t.Errorf("跨主机重定向泄露了 %s: %s", k, s)
		}
	}
	if h.Get("Accept") != "application/json" {
		t.Errorf("普通请求头应保留: %v", h)
	}
	if h = run(dst.URL); h.Get("X-Api-Key") != "top-secret" {
		t.Errorf("同主机重定向应保留请求头: %v", h)
	}
}
