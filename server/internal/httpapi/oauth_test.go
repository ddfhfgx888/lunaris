package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// ---------- 假 Google ----------

type fakeGoogle struct {
	srv    *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	claims map[string]jwt.MapClaims // 授权码 → id_token 声明
	forms  []url.Values
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	g := &fakeGoogle{key: k, claims: map[string]jwt.MapClaims{}}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/certs":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{{"kty": "RSA", "kid": "k1", "alg": "RS256",
				"n": base64.RawURLEncoding.EncodeToString(k.N.Bytes()), "e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(k.E)).Bytes())}}})
		case "/token":
			_ = r.ParseForm()
			g.mu.Lock()
			g.forms = append(g.forms, r.PostForm)
			c, ok := g.claims[r.PostForm.Get("code")]
			g.mu.Unlock()
			if !ok || r.PostForm.Get("client_secret") != googleSecret || r.PostForm.Get("code_verifier") == "" {
				http.Error(w, `{"error":"invalid_grant"}`, 400)
				return
			}
			tok := jwt.NewWithClaims(jwt.SigningMethodRS256, c)
			tok.Header["kid"] = "k1"
			s, _ := tok.SignedString(k)
			_ = json.NewEncoder(w).Encode(map[string]any{"id_token": s, "access_token": "at"})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(g.srv.Close)
	u, _ := url.Parse(g.srv.URL)
	oa, ot, oj, oh := googleAuthURL, googleTokenURL, googleJWKSURL, googleHosts
	googleAuthURL, googleTokenURL, googleJWKSURL = g.srv.URL+"/auth", g.srv.URL+"/token", g.srv.URL+"/certs"
	googleHosts = map[string]bool{u.Host: true}
	t.Cleanup(func() { googleAuthURL, googleTokenURL, googleJWKSURL, googleHosts = oa, ot, oj, oh })
	return g
}

const googleSecret = "gsecret-test-7c1"

func baseClaims(sub, email, nonce string) jwt.MapClaims {
	return jwt.MapClaims{"iss": "https://accounts.google.com", "aud": "cid.apps.googleusercontent.com", "sub": sub, "email": email,
		"email_verified": true, "nonce": nonce, "exp": time.Now().Add(time.Hour).Unix(), "iat": time.Now().Unix()}
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type oauthRun struct {
	start     string              // 额外的 start 查询参数
	mutate    func(jwt.MapClaims) // 修改 id_token 声明
	badCookie bool
	link      string // 打开绑定链接的浏览器带有的绑定 cookie
}

// googleFlow 走一遍 start → （假）授权 → callback，返回最终回跳地址。
func googleFlow(t *testing.T, e *env, g *fakeGoogle, sub, email string, o oauthRun) string {
	t.Helper()
	cl := noRedirect()
	q := "return=%2Fapp%2F"
	if o.start != "" {
		q = o.start
	}
	sreq, _ := http.NewRequest("GET", e.srv.URL+api5+"/auth/oauth/google/start?"+q, nil)
	if o.link != "" {
		sreq.AddCookie(&http.Cookie{Name: oauthLinkCookie, Value: o.link})
	}
	resp, err := cl.Do(sreq)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 {
		t.Fatalf("start 应 302: %d", resp.StatusCode)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if !strings.HasPrefix(loc.String(), g.srv.URL+"/auth") {
		return loc.String() // start 阶段就失败了（错误回跳）
	}
	aq := loc.Query()
	if aq.Get("code_challenge_method") != "S256" || aq.Get("code_challenge") == "" || aq.Get("nonce") == "" {
		t.Fatalf("授权地址缺少 PKCE / nonce: %s", loc)
	}
	var cookie *http.Cookie
	for _, c := range resp.Cookies() {
		if c.Name == oauthCookie {
			cookie = c
		}
	}
	if cookie == nil || !cookie.HttpOnly {
		t.Fatal("应设置 HttpOnly 的 state cookie")
	}
	code := "code-" + randToken(6)
	c := baseClaims(sub, email, aq.Get("nonce"))
	if o.mutate != nil {
		o.mutate(c)
	}
	g.mu.Lock()
	g.claims[code] = c
	g.mu.Unlock()
	req, _ := http.NewRequest("GET", e.srv.URL+api5+"/auth/oauth/google/callback?"+url.Values{"state": {aq.Get("state")}, "code": {code}}.Encode(), nil)
	if o.badCookie {
		req.AddCookie(&http.Cookie{Name: oauthCookie, Value: "other"})
	} else {
		req.AddCookie(cookie)
	}
	resp, err = cl.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 302 {
		t.Fatalf("callback 应 302: %d", resp.StatusCode)
	}
	return resp.Header.Get("Location")
}

func fragOf(loc string) url.Values {
	i := strings.Index(loc, "#")
	if i < 0 {
		return url.Values{}
	}
	v, _ := url.ParseQuery(loc[i+1:])
	return v
}

func googleSetup(t *testing.T, domains []string) (*env, string, *fakeGoogle) {
	e, _ := newEnv(t)
	_, _ = e.s.DB.Exec(context.Background(), `TRUNCATE email_codes, oauth_states`)
	g := newFakeGoogle(t)
	admin := pwRegister(t, e, "admin@x.com", "adminpass1")
	code, b := e.call("PUT", api5+"/platform/auth-settings/google", admin.AccessToken, map[string]any{
		"enabled": true, "clientId": "cid.apps.googleusercontent.com", "clientSecret": googleSecret, "allowedDomains": domains})
	if code != 200 {
		t.Fatalf("保存 Google 设置: %d %s", code, b)
	}
	return e, admin.AccessToken, g
}

func exchange(e *env, code, verifier string) (int, []byte) {
	return e.call("POST", api5+"/auth/oauth/exchange", "", map[string]string{"code": code, "codeVerifier": verifier})
}

func TestGoogleLoginNewUserAndSecrets(t *testing.T) {
	e, admin, g := googleSetup(t, nil)
	code, b := e.call("GET", api5+"/platform/auth-settings", admin, nil)
	if code != 200 || strings.Contains(string(b), googleSecret) || !strings.Contains(string(b), `"clientSecretSet":true`) {
		t.Fatalf("不应回显客户端密钥: %s", b)
	}
	_, b = e.call("GET", api5+"/bootstrap", "", nil)
	if !strings.Contains(string(b), `"google":{"enabled":true}`) || strings.Contains(string(b), googleSecret) {
		t.Fatalf("bootstrap: %s", b)
	}
	loc := googleFlow(t, e, g, "sub-1", "Alice@Gmail.com", oauthRun{})
	if !strings.HasPrefix(loc, "/app/#") {
		t.Fatalf("应回到 /app/ 并把登录码放在片段里: %s", loc)
	}
	f := fragOf(loc)
	if f.Get("lx_oauth_code") == "" || strings.Contains(loc, "accessToken") {
		t.Fatalf("回跳: %s", loc)
	}
	// token 端点收到了 PKCE verifier 与回调地址
	g.mu.Lock()
	form := g.forms[len(g.forms)-1]
	g.mu.Unlock()
	if !strings.HasSuffix(form.Get("redirect_uri"), "/api/v1/auth/oauth/google/callback") {
		t.Errorf("redirect_uri: %s", form.Get("redirect_uri"))
	}
	code, b = exchange(e, f.Get("lx_oauth_code"), "")
	if code != 200 {
		t.Fatalf("换令牌: %d %s", code, b)
	}
	tp := jsonOf[tokenPair](b)
	if code, _ := exchange(e, f.Get("lx_oauth_code"), ""); code != 400 {
		t.Error("登录码只能用一次")
	}
	code, b = e.call("GET", api5+"/me/identities", tp.AccessToken, nil)
	var ids struct {
		Email         string
		EmailVerified bool
		HasPassword   bool
		Identities    []map[string]any
	}
	_ = json.Unmarshal(b, &ids)
	if code != 200 || ids.Email != "alice@gmail.com" || !ids.EmailVerified || ids.HasPassword || len(ids.Identities) != 1 {
		t.Fatalf("/me/identities: %d %s", code, b)
	}
	// 再次登录走已有身份
	loc = googleFlow(t, e, g, "sub-1", "alice@gmail.com", oauthRun{})
	if c, _ := exchange(e, fragOf(loc).Get("lx_oauth_code"), ""); c != 200 {
		t.Error("已有身份再次登录应成功")
	}
	// 唯一登录方式不能解绑；设置密码后可以
	if c, b := e.call("DELETE", api5+"/me/identities/google", tp.AccessToken, nil); c != 409 || pwErrCode(b) != "auth.last_login_method" {
		t.Fatalf("唯一登录方式解绑应 409: %d %s", c, b)
	}
	c, b := e.call("POST", api5+"/me/password", tp.AccessToken, map[string]string{"newPassword": "alicepass1"})
	if c != 200 {
		t.Fatalf("设置密码: %d %s", c, b)
	}
	np := jsonOf[tokenPair](b)
	if c, _ := e.call("DELETE", api5+"/me/identities/google", np.AccessToken, nil); c != 204 {
		t.Fatalf("有密码后可解绑: %d", c)
	}
	// 审计不含密钥
	var leak int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%'`, googleSecret).Scan(&leak)
	if leak != 0 {
		t.Error("审计不应含客户端密钥")
	}
}

func TestGoogleCallbackValidation(t *testing.T) {
	e, _, g := googleSetup(t, []string{"corp.com"})
	errOf := func(loc string) string { return fragOf(loc).Get("lx_oauth_error") }
	cases := map[string]oauthRun{
		"auth.oauth_failed#nonce":     {mutate: func(c jwt.MapClaims) { c["nonce"] = "evil" }},
		"auth.oauth_failed#aud":       {mutate: func(c jwt.MapClaims) { c["aud"] = "other-client" }},
		"auth.oauth_failed#iss":       {mutate: func(c jwt.MapClaims) { c["iss"] = "https://evil.example" }},
		"auth.oauth_failed#exp":       {mutate: func(c jwt.MapClaims) { c["exp"] = time.Now().Add(-time.Hour).Unix() }},
		"auth.oauth_email_unverified": {mutate: func(c jwt.MapClaims) { c["email_verified"] = false }},
		"auth.oauth_state_invalid":    {badCookie: true},
	}
	for want, o := range cases {
		loc := googleFlow(t, e, g, "sub-x", "bob@corp.com", o)
		if got := errOf(loc); got != strings.Split(want, "#")[0] {
			t.Errorf("%s: 得到 %q（%s）", want, got, loc)
		}
	}
	// 域名白名单
	if got := errOf(googleFlow(t, e, g, "sub-y", "bob@gmail.com", oauthRun{})); got != "auth.oauth_domain_not_allowed" {
		t.Errorf("域名白名单: %q", got)
	}
	if fragOf(googleFlow(t, e, g, "sub-z", "bob@corp.com", oauthRun{})).Get("lx_oauth_code") == "" {
		t.Error("白名单域名应能登录")
	}
	// 无效 state
	resp, _ := noRedirect().Get(e.srv.URL + api5 + "/auth/oauth/google/callback?state=nope&code=x")
	if resp.StatusCode != 400 {
		t.Errorf("无效 state 应 400: %d", resp.StatusCode)
	}
	resp.Body.Close()
	// 开放重定向
	for _, ret := range []string{"//evil.com/x", "https://evil.com/", "/\\evil.com", "/\t/evil.com", "/\n/evil.com", "/app/\x00"} {
		resp, _ := noRedirect().Get(e.srv.URL + api5 + "/auth/oauth/google/start?return=" + url.QueryEscape(ret))
		if resp.StatusCode != 400 {
			t.Errorf("return=%s 应 400: %d", ret, resp.StatusCode)
		}
		resp.Body.Close()
	}
}

func TestGoogleLinkAndNative(t *testing.T) {
	e, _, g := googleSetup(t, nil)
	ctx := context.Background()
	// 已有未验证邮箱的密码账号：不自动关联
	u := pwRegister(t, e, "carol@x.com", "carolpass1")
	if got := fragOf(googleFlow(t, e, g, "sub-c", "carol@x.com", oauthRun{})).Get("lx_oauth_error"); got != "auth.oauth_link_required" {
		t.Fatalf("未验证邮箱不应自动关联: %q", got)
	}
	// 已登录用户主动绑定
	code, b := e.call("POST", api5+"/me/identities/google/link", u.AccessToken, map[string]string{"return": "/app/"})
	if code != 200 {
		t.Fatalf("link: %d %s", code, b)
	}
	lk := jsonOf[map[string]any](b)
	start := strings.TrimPrefix(lk["url"].(string), "/api/v1/auth/oauth/google/start?")
	loc := googleFlow(t, e, g, "sub-c", "carol.personal@gmail.com", oauthRun{start: start, link: hashAPIKey(lk["ticket"].(string))})
	if fragOf(loc).Get("lx_oauth_linked") != "google" {
		t.Fatalf("绑定结果: %s", loc)
	}
	// 票据一次性
	again, _ := http.NewRequest("GET", e.srv.URL+lk["url"].(string), nil)
	again.AddCookie(&http.Cookie{Name: oauthLinkCookie, Value: hashAPIKey(lk["ticket"].(string))})
	resp, _ := noRedirect().Do(again)
	if l := resp.Header.Get("Location"); fragOf(l).Get("lx_oauth_error") != "auth.oauth_link_expired" {
		t.Errorf("票据应一次性: %s", l)
	}
	resp.Body.Close()
	// 绑定后用 Google 登录进入 carol 的账号
	loc = googleFlow(t, e, g, "sub-c", "carol.personal@gmail.com", oauthRun{})
	c, b := exchange(e, fragOf(loc).Get("lx_oauth_code"), "")
	tp := jsonOf[tokenPair](b)
	_, me := e.call("GET", api5+"/me", tp.AccessToken, nil)
	if c != 200 || !strings.Contains(string(me), "carol@x.com") {
		t.Fatalf("应登录 carol: %d %s", c, me)
	}
	// 同一个 Google 账号不能再绑给别人
	d := pwRegister(t, e, "dave@x.com", "davepass11")
	_, b = e.call("POST", api5+"/me/identities/google/link", d.AccessToken, map[string]string{"return": "/"})
	lk = jsonOf[map[string]any](b)
	start = strings.TrimPrefix(lk["url"].(string), "/api/v1/auth/oauth/google/start?")
	if got := fragOf(googleFlow(t, e, g, "sub-c", "carol.personal@gmail.com", oauthRun{start: start, link: hashAPIKey(lk["ticket"].(string))})).Get("lx_oauth_error"); got != "auth.identity_taken" {
		t.Errorf("应拒绝重复绑定: %q", got)
	}
	// 有密码，可以解绑
	if c, _ := e.call("DELETE", api5+"/me/identities/google", tp.AccessToken, nil); c != 204 {
		t.Errorf("解绑: %d", c)
	}

	// 已验证邮箱的账号：Google 登录自动关联
	_, _ = e.s.DB.Exec(ctx, `UPDATE users SET email_verified_at=now() WHERE email='dave@x.com'`)
	loc = googleFlow(t, e, g, "sub-d", "dave@x.com", oauthRun{})
	if c, _ := exchange(e, fragOf(loc).Get("lx_oauth_code"), ""); c != 200 {
		t.Errorf("已验证邮箱应自动关联: %s", loc)
	}

	// 关闭注册：新 Google 用户被拒
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO settings (key,value) VALUES ('registration','"closed"') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`)
	if got := fragOf(googleFlow(t, e, g, "sub-new", "new@gmail.com", oauthRun{})).Get("lx_oauth_error"); got != "auth.registration_closed" {
		t.Errorf("关闭注册: %q", got)
	}

	// 原生客户端：自定义 scheme 必须带 client_challenge；登录码走查询参数，交换必须带 verifier
	loc = googleFlow(t, e, g, "sub-d", "dave@x.com", oauthRun{start: "return=" + url.QueryEscape("lunaris://oauth/callback")})
	if !strings.Contains(loc, "error=auth.oauth_challenge_required") {
		t.Errorf("缺 client_challenge: %s", loc)
	}
	verifier := randToken(40)
	loc = googleFlow(t, e, g, "sub-d", "dave@x.com", oauthRun{start: url.Values{"return": {"http://127.0.0.1:53682/cb"}, "client_challenge": {s256(verifier)}, "platform": {"android"}}.Encode()})
	lu, _ := url.Parse(loc)
	nc := lu.Query().Get("code")
	if lu.Host != "127.0.0.1:53682" || nc == "" {
		t.Fatalf("原生回跳: %s", loc)
	}
	if c, _ := exchange(e, nc, "wrong-verifier"); c != 400 {
		t.Error("verifier 不对应失败")
	}
	// 失败的交换也会消耗登录码（防穷举），重新走一次
	loc = googleFlow(t, e, g, "sub-d", "dave@x.com", oauthRun{start: url.Values{"return": {"lunaris://oauth/cb"}, "client_challenge": {s256(verifier)}}.Encode()})
	lu, _ = url.Parse(loc)
	if c, b := exchange(e, lu.Query().Get("code"), verifier); c != 200 {
		t.Errorf("原生交换: %d %s (%s)", c, b, loc)
	}
	// 权限：普通用户不能读写 Google 设置
	if c, _ := e.call("PUT", api5+"/platform/auth-settings/google", d.AccessToken, map[string]any{"enabled": false}); c != 403 {
		t.Errorf("普通用户改设置应 403: %d", c)
	}
}
