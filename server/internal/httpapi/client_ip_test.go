package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestClientIPOnlyFromTrustedProxy(t *testing.T) {
	docker, err := ParseTrustedProxies("172.18.0.0/16")
	if err != nil {
		t.Fatal(err)
	}
	h := func(kv ...string) http.Header {
		out := http.Header{}
		for i := 0; i < len(kv); i += 2 {
			out.Add(kv[i], kv[i+1])
		}
		return out
	}
	forged := []string{"True-Client-IP", "1.1.1.1", "X-Real-IP", "1.1.1.2"}
	for _, c := range []struct {
		name, peer string
		hdr        http.Header
		docker     bool
		want       string
	}{
		{"直连，伪造全部头", "203.0.113.9:5000", h(append(forged, "X-Forwarded-For", "1.1.1.3")...), false, "203.0.113.9"},
		{"内网直连，伪造 XFF", "192.168.1.7:5000", h("X-Forwarded-For", "1.1.1.3"), true, "192.168.1.7"},
		{"同机 Caddy 透传伪造头", "127.0.0.1:5000", h(append(forged, "X-Forwarded-For", "203.0.113.9")...), false, "203.0.113.9"},
		{"同机 nginx 追加 XFF", "127.0.0.1:5000", h("X-Forwarded-For", "1.1.1.3, 203.0.113.9"), false, "203.0.113.9"},
		{"同机 nginx，IPv6 回环", "[::1]:5000", h("X-Forwarded-For", "1.1.1.3, 2001:db8::9"), false, "2001:db8::9"},
		{"Caddy 容器", "172.18.0.3:5000", h(append(forged, "X-Forwarded-For", "203.0.113.9")...), true, "203.0.113.9"},
		{"Caddy 后的内网客户端", "172.18.0.3:5000", h("X-Forwarded-For", "192.168.1.7"), true, "192.168.1.7"},
		{"多行 XFF 取最后一行", "127.0.0.1:5000", h("X-Forwarded-For", "1.1.1.3", "X-Forwarded-For", "203.0.113.9"), false, "203.0.113.9"},
		{"两层受信代理", "127.0.0.1:5000", h("X-Forwarded-For", "1.1.1.3, 203.0.113.9, 172.18.0.1"), true, "203.0.113.9"},
		{"末项无效则不再往左取", "127.0.0.1:5000", h("X-Forwarded-For", "1.1.1.3, unknown"), false, "127.0.0.1"},
		{"没有代理头", "127.0.0.1:5000", h(), false, "127.0.0.1"},
	} {
		t.Run(c.name, func(t *testing.T) {
			d := Deps{Version: "t"}
			if c.docker {
				d.TrustedProxies = docker
			}
			var got string
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr, req.Header = c.peer, c.hdr
			realIP(d.TrustedProxies)(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { got = clientIP(r) })).ServeHTTP(httptest.NewRecorder(), req)
			if got != c.want {
				t.Fatalf("客户端 IP = %q，应为 %q", got, c.want)
			}
		})
	}
}

func TestParseTrustedProxies(t *testing.T) {
	if _, err := ParseTrustedProxies("10.0.0.0/8, 192.0.2.1, subnet"); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseTrustedProxies("everyone"); err == nil {
		t.Fatal("无效写法应报错")
	}
}

// 换着伪造 IP 头不能绕过初始化令牌的错误次数限制（走完整路由）。
func TestForgedIPHeadersDoNotBypassSetupLockout(t *testing.T) {
	e := setupEnv(t)
	var last int
	for i := 0; i < 11; i++ {
		body := `{"token":"wrong"}`
		req := httptest.NewRequest("POST", api5+"/setup/complete", strings.NewReader(body))
		req.RemoteAddr = "203.0.113.9:5000"
		req.Header.Set("Content-Type", "application/json")
		for _, k := range []string{"True-Client-IP", "X-Real-IP", "X-Forwarded-For"} {
			req.Header.Set(k, "1.1.1."+string(rune('0'+i%10))+string(rune('0'+i/10)))
		}
		rec := httptest.NewRecorder()
		e.srv.Config.Handler.ServeHTTP(rec, req)
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("第 11 次应被锁定，得到 %d", last)
	}
}
