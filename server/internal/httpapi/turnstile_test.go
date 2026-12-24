package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
)

const turnstileSecret = "0x-ts-secret-test-55"

type fakeTurnstile struct {
	mu    sync.Mutex
	mode  string // ok | fail | down
	calls []url.Values
}

func newFakeTurnstile(t *testing.T) *fakeTurnstile {
	f := &fakeTurnstile{mode: "ok"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		f.calls = append(f.calls, r.PostForm)
		mode := f.mode
		f.mu.Unlock()
		switch {
		case mode == "down":
			http.Error(w, "boom", 502)
		case mode == "ok" && r.PostForm.Get("secret") == turnstileSecret && r.PostForm.Get("response") == "good-token":
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": false, "error-codes": []string{"invalid-input-response"}})
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	ou, oh := turnstileVerifyURL, turnstileHosts
	turnstileVerifyURL, turnstileHosts = srv.URL+"/turnstile/v0/siteverify", map[string]bool{u.Host: true}
	t.Cleanup(func() { turnstileVerifyURL, turnstileHosts = ou, oh })
	return f
}

func (f *fakeTurnstile) set(m string) { f.mu.Lock(); f.mode = m; f.mu.Unlock() }
func (f *fakeTurnstile) n() int       { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

func callWithHeader(e *env, path string, body any, hdr map[string]string) (int, []byte) {
	b, _ := json.Marshal(body)
	req, _ := http.NewRequest("POST", e.srv.URL+path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, out
}

func TestTurnstile(t *testing.T) {
	e, admin, _ := authSetup(t)
	f := newFakeTurnstile(t)
	pwRegister(t, e, "u@x.com", "password1")

	// 未启用：完全跳过，不调用 Cloudflare
	if c, _ := pwLogin(e, "u@x.com", "password1"); c != 200 || f.n() != 0 {
		t.Fatalf("未启用时应跳过: %d calls=%d", c, f.n())
	}
	// 启用需要站点密钥与私钥
	if c, _ := e.call("PUT", api5+"/platform/auth-settings/turnstile", admin, map[string]any{"enabled": true, "siteKey": "0xSITE"}); c != 400 {
		t.Errorf("缺私钥应 400: %d", c)
	}
	c, b := e.call("PUT", api5+"/platform/auth-settings/turnstile", admin, map[string]any{"enabled": true, "siteKey": "0xSITE", "secretKey": turnstileSecret})
	if c != 200 || strings.Contains(string(b), turnstileSecret) || !strings.Contains(string(b), `"secretKeySet":true`) {
		t.Fatalf("保存: %d %s", c, b)
	}
	_, b = e.call("GET", api5+"/bootstrap", "", nil)
	if !strings.Contains(string(b), `"siteKey":"0xSITE"`) || strings.Contains(string(b), turnstileSecret) {
		t.Fatalf("bootstrap 只给站点密钥: %s", b)
	}
	// 缺令牌 / 错误令牌
	c, b = e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1"})
	if c != 403 || pwErrCode(b) != "auth.turnstile_failed" {
		t.Errorf("缺令牌应 403: %d %s", c, b)
	}
	c, b = e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1", "cfTurnstileToken": "bad"})
	if c != 403 || pwErrCode(b) != "auth.turnstile_failed" {
		t.Errorf("错误令牌应 403: %d %s", c, b)
	}
	// 字段与请求头两种带法
	if c, b := e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1", "cfTurnstileToken": "good-token"}); c != 200 {
		t.Errorf("字段令牌: %d %s", c, b)
	}
	if c, b := callWithHeader(e, api5+"/auth/login", map[string]string{"email": "u@x.com", "password": "password1"}, map[string]string{"X-Turnstile-Token": "good-token"}); c != 200 {
		t.Errorf("请求头令牌: %d %s", c, b)
	}
	f.mu.Lock()
	last := f.calls[len(f.calls)-1]
	f.mu.Unlock()
	if last.Get("secret") != turnstileSecret || last.Get("remoteip") == "" {
		t.Errorf("siteverify 参数: %v", last)
	}
	// 注册、发验证码、忘记密码同样受保护；验证码登录与重置不受（靠验证码本身）
	for _, p := range []struct {
		path string
		body map[string]string
	}{
		{"/auth/register", map[string]string{"email": "n@x.com", "password": "password1"}},
		{"/auth/email/code", map[string]string{"email": "n@x.com", "purpose": "login"}},
		{"/auth/password/forgot", map[string]string{"email": "u@x.com"}},
	} {
		if c, b := e.call("POST", api5+p.path, "", p.body); c != 403 || pwErrCode(b) != "auth.turnstile_failed" {
			t.Errorf("%s 缺令牌应 403: %d %s", p.path, c, b)
		}
		p.body["cfTurnstileToken"] = "good-token"
		if c, b := e.call("POST", api5+p.path, "", p.body); c >= 300 {
			t.Errorf("%s 带令牌: %d %s", p.path, c, b)
		}
	}
	if c, b := e.call("POST", api5+"/auth/login/email", "", map[string]string{"email": "zz@x.com", "code": "123456"}); pwErrCode(b) == "auth.turnstile_failed" {
		t.Errorf("验证码登录不应要求 Turnstile: %d %s", c, b)
	}
	// Cloudflare 不可达：默认 fail-closed
	f.set("down")
	if c, b := e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1", "cfTurnstileToken": "good-token"}); c != 503 || pwErrCode(b) != "auth.turnstile_failed" {
		t.Errorf("fail-closed 应 503: %d %s", c, b)
	}
	// 切换为 fail-open（不传私钥 = 保持原值）
	if c, b := e.call("PUT", api5+"/platform/auth-settings/turnstile", admin, map[string]any{"enabled": true, "siteKey": "0xSITE", "failOpen": true}); c != 200 || !strings.Contains(string(b), `"secretKeySet":true`) {
		t.Fatalf("切换 fail-open: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1", "cfTurnstileToken": "good-token"}); c != 200 {
		t.Errorf("fail-open 应放行: %d %s", c, b)
	}
	// fail-open 也不放过明确失败的令牌
	f.set("ok")
	if c, _ := e.call("POST", api5+"/auth/login", "", map[string]string{"email": "u@x.com", "password": "password1", "cfTurnstileToken": "bad"}); c != 403 {
		t.Errorf("明确失败仍应拒绝: %d", c)
	}
	// 原生端 WebView 验证页
	resp, _ := http.Get(e.srv.URL + api5 + "/auth/turnstile/widget")
	page, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(page), `"0xSITE"`) || strings.Contains(string(page), turnstileSecret) || resp.Header.Get("Content-Security-Policy") == "" {
		t.Errorf("验证页: %d %s", resp.StatusCode, page)
	}
	// 审计不含私钥
	var leak int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%'`, turnstileSecret).Scan(&leak)
	if leak != 0 {
		t.Error("审计不应含 Turnstile 私钥")
	}
	// 关闭后跳过
	_, _ = e.call("PUT", api5+"/platform/auth-settings/turnstile", admin, map[string]any{"enabled": false, "siteKey": "0xSITE"})
	before := f.n()
	if c, _ := pwLogin(e, "u@x.com", "password1"); c != 200 || f.n() != before {
		t.Errorf("关闭后应跳过: %d", c)
	}
	_, b = e.call("GET", api5+"/bootstrap", "", nil)
	if strings.Contains(string(b), "0xSITE") {
		t.Errorf("关闭后 bootstrap 不给站点密钥: %s", b)
	}
}
