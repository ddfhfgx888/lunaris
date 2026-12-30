package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 第三方登录（OIDC 授权码 + PKCE）。见 api/CHANGES.md 中“邮箱验证码、找回密码、第三方登录”一节。
//
// 流程（Web）：
//   浏览器整页打开 GET /auth/oauth/{provider}/start?return=/app/ → 服务端生成 state / nonce / PKCE，写 oauth_states，
//   设置只对 /api/v1/auth/oauth/ 生效的 HttpOnly cookie（绑定浏览器，防登录 CSRF），302 到提供方；
//   提供方回调 GET /auth/oauth/{provider}/callback?code&state → 校验 cookie 与 state，换 id_token 并校验 iss/aud/exp/nonce/email_verified/域名；
//   找到或创建账号后生成一次性登录码（60 秒），302 回 return 地址，登录码放在 URL 片段 #lx_oauth_code=…（不进服务器日志与 Referer）；
//   前端 POST /auth/oauth/exchange {code} 换令牌对。令牌本身从不出现在 URL 里。
// 原生客户端（系统浏览器 + 自定义 scheme / 127.0.0.1 回环）：start 时带 client_challenge（S256），
//   回调把登录码作为查询参数 ?code= 交给 return 地址，exchange 时必须带 codeVerifier。
//
// 以后加 GitHub / 微信 / Apple：实现 oauthProvider 接口并在 oauthProviders 里登记即可。

type oauthIdentity struct {
	Subject       string
	Email         string
	EmailVerified bool
}

type oauthProvider interface {
	// enabled 返回提供方是否可用及当前配置。
	config(ctx context.Context, s *Server) (oauthConf, bool)
	// authURL 拼出授权地址。
	authURL(c oauthConf, redirectURI, state, nonce, challenge string) string
	// exchange 用授权码换取并校验身份（含 nonce 校验）。
	exchange(ctx context.Context, s *Server, c oauthConf, code, redirectURI, verifier, nonce string) (oauthIdentity, error)
}

type oauthConf struct {
	ClientID, ClientSecret string
	AllowedDomains         []string
	RedirectURI            string
}

var oauthProviders = map[string]oauthProvider{"google": googleProvider{}, "github": socialProvider("github"), "wechat": socialProvider("wechat"), "qq": socialProvider("qq")}

// Google 端点与允许的出站主机；测试可替换为假端点。
var (
	googleAuthURL  = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL = "https://oauth2.googleapis.com/token"
	googleJWKSURL  = "https://www.googleapis.com/oauth2/v3/certs"
	googleIssuers  = []string{"https://accounts.google.com", "accounts.google.com"}
	googleHosts    = map[string]bool{"accounts.google.com": true, "oauth2.googleapis.com": true, "www.googleapis.com": true}
)

const (
	oauthStateTTL    = 10 * time.Minute
	oauthExchangeTTL = 60 * time.Second
	oauthCookie      = "lx_oauth"
)

var errOAuth = func(code, msg string) *authErr { return &authErr{status: http.StatusBadRequest, code: code, msg: msg} }

// googleHTTP：只允许访问白名单主机，且经 netguard 拨号（拒绝内网）。
func (s *Server) googleHTTP() *http.Client {
	c := netguard.Client(15*time.Second, s.AllowPrivateNet)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

func checkGoogleHost(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || !googleHosts[u.Host] {
		return fmt.Errorf("不允许访问的主机：%s", raw)
	}
	return nil
}

type googleProvider struct{}

func (googleProvider) config(ctx context.Context, s *Server) (oauthConf, bool) {
	g, sec, ok := s.googleCfg(ctx)
	if !ok {
		return oauthConf{}, false
	}
	return oauthConf{ClientID: g.ClientID, ClientSecret: sec, AllowedDomains: g.AllowedDomains, RedirectURI: g.RedirectURI}, true
}

func (googleProvider) authURL(c oauthConf, redirectURI, state, nonce, challenge string) string {
	q := url.Values{"client_id": {c.ClientID}, "redirect_uri": {redirectURI}, "response_type": {"code"}, "scope": {"openid email profile"},
		"state": {state}, "nonce": {nonce}, "code_challenge": {challenge}, "code_challenge_method": {"S256"}, "prompt": {"select_account"}}
	if len(c.AllowedDomains) == 1 {
		q.Set("hd", c.AllowedDomains[0]) // 只是提示，服务端仍按 email 域名校验
	}
	return googleAuthURL + "?" + q.Encode()
}

func (googleProvider) exchange(ctx context.Context, s *Server, c oauthConf, code, redirectURI, verifier, nonce string) (oauthIdentity, error) {
	if err := checkGoogleHost(googleTokenURL); err != nil {
		return oauthIdentity{}, err
	}
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI},
		"client_id": {c.ClientID}, "client_secret": {c.ClientSecret}, "code_verifier": {verifier}}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := s.googleHTTP().Do(req)
	if err != nil {
		return oauthIdentity{}, fmt.Errorf("连接 Google 失败：%w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return oauthIdentity{}, fmt.Errorf("Google 换取令牌失败：HTTP %d", resp.StatusCode)
	}
	var tr struct {
		IDToken string `json:"id_token"`
	}
	if json.Unmarshal(raw, &tr) != nil || tr.IDToken == "" {
		return oauthIdentity{}, errors.New("Google 响应里没有 id_token")
	}
	var cl struct {
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"` // Google 有时给字符串 "true"
		Nonce         string `json:"nonce"`
		jwt.RegisteredClaims
	}
	_, err = jwt.ParseWithClaims(tr.IDToken, &cl, func(t *jwt.Token) (any, error) {
		kid, _ := t.Header["kid"].(string)
		return s.jwks.key(ctx, s, googleJWKSURL, kid)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithAudience(c.ClientID), jwt.WithExpirationRequired(), jwt.WithLeeway(time.Minute))
	if err != nil {
		return oauthIdentity{}, fmt.Errorf("id_token 校验失败：%w", err)
	}
	issOK := false
	for _, iss := range googleIssuers {
		if cl.Issuer == iss {
			issOK = true
		}
	}
	if !issOK {
		return oauthIdentity{}, errors.New("id_token 签发方不正确")
	}
	if subtle.ConstantTimeCompare([]byte(cl.Nonce), []byte(nonce)) != 1 || nonce == "" {
		return oauthIdentity{}, errors.New("id_token nonce 不匹配")
	}
	ev := cl.EmailVerified == true || cl.EmailVerified == "true"
	return oauthIdentity{Subject: cl.Subject, Email: normEmail(cl.Email), EmailVerified: ev}, nil
}

// ---------- JWKS 缓存 ----------

type jwksCache struct {
	mu   sync.Mutex
	keys map[string]*rsa.PublicKey // url|kid → key
	at   map[string]time.Time      // url → 拉取时间
}

func (c *jwksCache) key(ctx context.Context, s *Server, jwksURL, kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.keys == nil {
		c.keys, c.at = map[string]*rsa.PublicKey{}, map[string]time.Time{}
	}
	if k := c.keys[jwksURL+"|"+kid]; k != nil && time.Since(c.at[jwksURL]) < time.Hour {
		return k, nil
	}
	// 未命中（或过期、密钥轮换）：重新拉取，但同一地址 30 秒内最多拉一次
	if time.Since(c.at[jwksURL]) < 30*time.Second {
		if k := c.keys[jwksURL+"|"+kid]; k != nil {
			return k, nil
		}
		return nil, errors.New("未知的签名密钥")
	}
	if err := checkGoogleHost(jwksURL); err != nil {
		return nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, jwksURL, nil)
	resp, err := s.googleHTTP().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var set struct {
		Keys []struct{ Kty, Kid, N, E string } `json:"keys"`
	}
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&set) != nil {
		return nil, errors.New("获取签名公钥失败")
	}
	c.at[jwksURL] = time.Now()
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		nb, err1 := base64.RawURLEncoding.DecodeString(k.N)
		eb, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		c.keys[jwksURL+"|"+k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(nb), E: int(new(big.Int).SetBytes(eb).Int64())}
	}
	if k := c.keys[jwksURL+"|"+kid]; k != nil {
		return k, nil
	}
	return nil, errors.New("未知的签名密钥")
}

// ---------- 工具 ----------

func randToken(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func s256(v string) string {
	h := sha256.Sum256([]byte(v))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// validReturn 校验回跳地址，防开放重定向：
//   - 站内相对路径（以单个 / 开头）：Web，登录码放在 URL 片段；
//   - 原生回调：lunaris:// 自定义 scheme，或 http://127.0.0.1|localhost|[::1]:端口/ 回环地址（RFC 8252），必须带 client_challenge，登录码放在查询参数。
func validReturn(ret string) (native bool, ok bool) {
	if ret == "" {
		return false, true
	}
	if strings.HasPrefix(ret, "/") && !strings.HasPrefix(ret, "//") && !strings.Contains(ret, "\\") && !strings.ContainsFunc(ret, unicode.IsControl) { // 浏览器会丢掉制表符与换行：/\t/evil.com 等于 //evil.com
		return false, true
	}
	u, err := url.Parse(ret)
	if err != nil || u.User != nil {
		return false, false
	}
	switch {
	case u.Scheme == "lunaris" && u.Host != "":
		return true, true
	case u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1") && u.Port() != "":
		return true, true
	}
	return false, false
}

// finishURL 拼出回跳地址：Web 用片段，原生用查询参数。
func finishURL(ret string, native bool, kv map[string]string) string {
	if ret == "" {
		ret = "/"
	}
	if native {
		u, _ := url.Parse(ret)
		q := u.Query()
		for k, v := range kv {
			q.Set(k, v)
		}
		u.RawQuery, u.Fragment = q.Encode(), ""
		return u.String()
	}
	if i := strings.Index(ret, "#"); i >= 0 {
		ret = ret[:i]
	}
	f := url.Values{}
	for k, v := range kv {
		f.Set("lx_oauth_"+k, v)
	}
	return ret + "#" + f.Encode()
}

// ---------- 接口 ----------

// oauthLinkCookie 证明打开绑定链接的浏览器就是点“绑定”的那个，或已在确认页点过继续。
// 否则攻击者可以把自己的绑定链接发给别人，让对方的 第三方账号绑到攻击者的账号上，之后对方用 Google 登录就进了攻击者的账号。
const oauthLinkCookie = "lx_oauth_link"

func setLinkCookie(w http.ResponseWriter, r *http.Request, name, v string) {
	http.SetCookie(w, &http.Cookie{Name: oauthLinkCookie, Value: v, Path: "/api/v1/auth/oauth/", HttpOnly: true,
		Secure: strings.HasPrefix(defaultRedirectURI(r, name), "https://"), SameSite: http.SameSiteLaxMode, MaxAge: 120})
}

func linkConfirmed(r *http.Request, ticket string) bool {
	ck, err := r.Cookie(oauthLinkCookie)
	if err != nil || ck.Value == "" {
		return false
	}
	is := func(v string) bool { return subtle.ConstantTimeCompare([]byte(ck.Value), []byte(v)) == 1 }
	return is(auth.HashToken(ticket)) || is(q1(r, "confirm"))
}

func q1(r *http.Request, k string) string { return r.URL.Query().Get(k) }

// linkConfirmPage：桌面和手机客户端在系统浏览器里打开绑定链接，浏览器里没有登录信息，先说明会绑到哪个账号，由用户点继续。
func (s *Server) linkConfirmPage(w http.ResponseWriter, r *http.Request, name, ticket string, fail func(code, msg string)) {
	var email string
	if s.DB.QueryRow(r.Context(), `SELECT u.email FROM auth_exchange_codes x JOIN users u ON u.id=x.user_id
		 WHERE x.code_hash=$1 AND x.used_at IS NULL AND x.expires_at>now() AND x.client_challenge='link:'||$2`, auth.HashToken(ticket), name).Scan(&email) != nil {
		fail("auth.oauth_link_expired", "绑定请求已过期，请重新点击绑定")
		return
	}
	nonce := randToken(32)
	setLinkCookie(w, r, name, nonce)
	q := r.URL.Query()
	q.Set("confirm", nonce)
	tr := func(m string) string { return html.EscapeString(i18n.For(w, m)) }
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'")
	_, _ = io.WriteString(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>`+tr("绑定 第三方账号")+
		`</title><style>body{margin:0;min-height:100vh;display:grid;place-items:center;font:16px/1.6 system-ui,sans-serif;background:#fff;color:#191919}main{max-width:26rem;padding:24px}h1{font-size:20px}b{word-break:break-all}a{display:inline-block;margin-top:8px;padding:10px 18px;border-radius:10px;background:#191919;color:#fff;text-decoration:none}@media(prefers-color-scheme:dark){body{background:#262624;color:#eee}a{background:#eee;color:#191919}}</style></head><body><main><h1>`+
		tr("绑定 第三方账号")+`</h1><p>`+tr("接下来选择的 第三方账号会绑定到这个账号，以后用它登录就会进入这个账号：")+`<br><b>`+html.EscapeString(email)+`</b></p><p>`+
		tr("如果这不是你的账号，或者链接是别人发给你的，请直接关闭这个页面。")+`</p><a href="`+html.EscapeString(r.URL.Path+"?"+q.Encode())+`">`+tr("这是我的账号，继续")+`</a></main></body></html>`)
}

// oauthStart：GET /auth/oauth/{provider}/start?return=&client_challenge=&platform=&link=
// link 为 POST /me/identities/{provider}/link 返回的一次性票据（绑定到已登录用户）。
func (s *Server) oauthStart(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	p, ok := oauthProviders[name]
	q := r.URL.Query()
	ret := q.Get("return")
	native, retOK := validReturn(ret)
	if !retOK {
		writeErr(w, http.StatusBadRequest, "auth.oauth_bad_return", "回跳地址不被允许")
		return
	}
	fail := func(code, msg string) {
		if ret == "" && !native {
			writeErr(w, http.StatusBadRequest, code, msg)
			return
		}
		http.Redirect(w, r, finishURL(ret, native, map[string]string{"error": code}), http.StatusFound)
	}
	if !ok {
		fail("auth.oauth_unknown_provider", "不支持的登录方式")
		return
	}
	ctx := r.Context()
	conf, enabled := p.config(ctx, s)
	if !enabled {
		fail("auth.oauth_disabled", "该登录方式未启用")
		return
	}
	challenge := q.Get("client_challenge")
	if native && (len(challenge) < 43 || len(challenge) > 128) {
		fail("auth.oauth_challenge_required", "原生客户端回调必须带 client_challenge（S256）")
		return
	}
	if ok, _ := s.limiter.allow("oauth:ip:"+clientIP(r), 30); !ok {
		fail("auth.rate_limited", "请求过于频繁，请稍后再试")
		return
	}
	var linkUser any
	if t := q.Get("link"); t != "" {
		if !linkConfirmed(r, t) {
			s.linkConfirmPage(w, r, name, t, fail)
			return
		}
		http.SetCookie(w, &http.Cookie{Name: oauthLinkCookie, Value: "", Path: "/api/v1/auth/oauth/", MaxAge: -1, HttpOnly: true})
		var uid string
		err := s.DB.QueryRow(ctx,
			`UPDATE auth_exchange_codes SET used_at=now() WHERE code_hash=$1 AND used_at IS NULL AND expires_at>now() AND client_challenge='link:'||$2 RETURNING user_id`,
			auth.HashToken(t), name).Scan(&uid)
		if err != nil {
			fail("auth.oauth_link_expired", "绑定请求已过期，请重新点击绑定")
			return
		}
		linkUser = uid
	}
	platform := q.Get("platform")
	if platform != "windows" && platform != "android" {
		platform = "web"
	}
	redirectURI := conf.RedirectURI
	if redirectURI == "" {
		redirectURI = defaultRedirectURI(r, name)
	}
	state, nonce, verifier := randToken(32), randToken(24), randToken(48)
	_, _ = s.DB.Exec(ctx, `DELETE FROM oauth_states WHERE expires_at < now()`)
	if _, err := s.DB.Exec(ctx,
		`INSERT INTO oauth_states (state_hash,provider,nonce,code_verifier,redirect_uri,return_to,client_challenge,link_user_id,platform,ip,expires_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		auth.HashToken(state), name, nonce, verifier, redirectURI, ret, challenge, linkUser, platform, clientIP(r), time.Now().Add(oauthStateTTL)); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: state, Path: "/api/v1/auth/oauth/", HttpOnly: true,
		Secure: strings.HasPrefix(redirectURI, "https://"), SameSite: http.SameSiteLaxMode, MaxAge: int(oauthStateTTL.Seconds())})
	http.Redirect(w, r, p.authURL(conf, redirectURI, state, nonce, s256(verifier)), http.StatusFound)
}

// oauthCallback：GET /auth/oauth/{provider}/callback?code&state（或 ?error=access_denied）
func (s *Server) oauthCallback(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	p, ok := oauthProviders[name]
	ctx := r.Context()
	q := r.URL.Query()
	state := q.Get("state")
	http.SetCookie(w, &http.Cookie{Name: oauthCookie, Value: "", Path: "/api/v1/auth/oauth/", MaxAge: -1, HttpOnly: true})
	var st struct {
		nonce, verifier, redirectURI, ret, challenge, platform string
		linkUser                                               *string
	}
	err := s.DB.QueryRow(ctx,
		`DELETE FROM oauth_states WHERE state_hash=$1 AND provider=$2 AND expires_at>now()
		 RETURNING nonce, code_verifier, redirect_uri, return_to, client_challenge, platform, link_user_id::text`,
		auth.HashToken(state), name).Scan(&st.nonce, &st.verifier, &st.redirectURI, &st.ret, &st.challenge, &st.platform, &st.linkUser)
	if !ok || state == "" || err != nil {
		writeErr(w, http.StatusBadRequest, "auth.oauth_state_invalid", "登录请求无效或已过期，请重新登录")
		return
	}
	native, _ := validReturn(st.ret)
	finish := func(kv map[string]string) { http.Redirect(w, r, finishURL(st.ret, native, kv), http.StatusFound) }
	fail := func(e *authErr) { finish(map[string]string{"error": e.code}) }
	// 浏览器绑定：cookie 必须与 state 一致（防止攻击者把自己的授权结果塞给受害者的浏览器）
	ck, cerr := r.Cookie(oauthCookie)
	if cerr != nil || subtle.ConstantTimeCompare([]byte(ck.Value), []byte(state)) != 1 {
		fail(errOAuth("auth.oauth_state_invalid", "登录请求无效或已过期"))
		return
	}
	if q.Get("error") != "" || q.Get("code") == "" {
		fail(errOAuth("auth.oauth_cancelled", "已取消授权"))
		return
	}
	conf, enabled := p.config(ctx, s)
	if !enabled {
		fail(errOAuth("auth.oauth_disabled", "该登录方式未启用"))
		return
	}
	id, err := p.exchange(ctx, s, conf, q.Get("code"), st.redirectURI, st.verifier, st.nonce)
	if err != nil {
		log.Printf("第三方登录失败（%s）：%v", name, err)
		fail(errOAuth("auth.oauth_failed", "第三方登录校验失败"))
		return
	}
	linkedOnly := name == "wechat" || name == "qq"
	if id.Subject == "" || (!linkedOnly && (!id.EmailVerified || id.Email == "")) {
		fail(errOAuth("auth.oauth_email_unverified", "该 第三方账号的邮箱未验证"))
		return
	}
	if !linkedOnly && !domainAllowed(id.Email, conf.AllowedDomains) {
		fail(errOAuth("auth.oauth_domain_not_allowed", "该邮箱域名不允许登录"))
		return
	}
	if st.linkUser != nil {
		if e := s.linkIdentity(ctx, *st.linkUser, name, id); e != nil {
			fail(e)
			return
		}
		s.auditUser(r, *st.linkUser, "user.identity_link", "identity", name, map[string]any{"email": id.Email})
		finish(map[string]string{"linked": name})
		return
	}
	a, e := s.oauthAccount(r, name, id)
	if e != nil {
		fail(e)
		return
	}
	code := randToken(32)
	if _, err := s.DB.Exec(ctx, `INSERT INTO auth_exchange_codes (code_hash,user_id,client_challenge,expires_at) VALUES ($1,$2,$3,$4)`,
		auth.HashToken(code), a.id, st.challenge, time.Now().Add(oauthExchangeTTL)); err != nil {
		fail(errOAuth("internal", "服务器错误"))
		return
	}
	finish(map[string]string{"code": code})
}

func domainAllowed(email string, domains []string) bool {
	if len(domains) == 0 {
		return true
	}
	at := strings.LastIndex(email, "@")
	d := email[at+1:]
	for _, x := range domains {
		if d == x {
			return true
		}
	}
	return false
}

// oauthAccount 找到或创建第三方身份对应的账号：
//  1. user_identities 里已有该 (provider, subject) → 该账号；
//  2. 同邮箱的账号已存在：仅当该账号邮箱已验证时自动关联（防“抢注预劫持”：别人先用你的邮箱注了个带密码的账号）；
//     未验证则拒绝，提示先用密码登录后在设置里绑定；
//  3. 都没有：按注册策略创建（无密码、邮箱已验证）。
func (s *Server) oauthAccount(r *http.Request, provider string, id oauthIdentity) (acctInfo, *authErr) {
	ctx := r.Context()
	var uid string
	err := s.DB.QueryRow(ctx, `UPDATE user_identities SET last_login_at=now(), email=$3 WHERE provider=$1 AND subject=$2 RETURNING user_id`,
		provider, id.Subject, id.Email).Scan(&uid)
	var a acctInfo
	switch {
	case err == nil:
		var email string
		_ = s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, uid).Scan(&email)
		a, _ = s.accountByEmail(ctx, email)
	case errors.Is(err, pgx.ErrNoRows):
		if id.Email == "" {
			return acctInfo{}, errOAuth("auth.oauth_link_required", "请先在账户设置中绑定此登录方式")
		}
		if ex, ok := s.accountByEmail(ctx, id.Email); ok {
			if !ex.verified {
				return acctInfo{}, errOAuth("auth.oauth_link_required", "该邮箱已注册但尚未验证，请先用密码登录，再在“设置 → 账户”里绑定第三方账号")
			}
			if e := s.linkIdentity(ctx, ex.id, provider, id); e != nil {
				return acctInfo{}, e
			}
			s.auditUser(r, ex.id, "user.identity_link", "identity", provider, map[string]any{"email": id.Email, "auto": true})
			a = ex
		} else {
			if !autoRegisterOK(s.regPolicy(ctx)) {
				return acctInfo{}, errOAuth("auth.registration_closed", "当前不开放注册")
			}
			na, err := s.createAccount(ctx, id.Email, "")
			if err != nil {
				var ae *authErr
				if errors.As(err, &ae) {
					return acctInfo{}, ae
				}
				return acctInfo{}, errOAuth("internal", "服务器错误")
			}
			if e := s.linkIdentity(ctx, na.id, provider, id); e != nil {
				return acctInfo{}, e
			}
			s.auditUser(r, na.id, "user.register", "user", na.id, map[string]any{"method": provider, "status": na.status})
			a = na
		}
	default:
		return acctInfo{}, errOAuth("internal", "服务器错误")
	}
	if a.status == "pending" {
		return acctInfo{}, errOAuth("auth.pending_approval", "注册成功，等待管理员审核")
	}
	if a.status != "active" {
		return acctInfo{}, errOAuth("auth."+a.status, "账号不可用（待审核或已停用）")
	}
	s.auditUser(r, a.id, "user.login", "user", a.id, map[string]any{"method": provider})
	return a, nil
}

func (s *Server) linkIdentity(ctx context.Context, userID, provider string, id oauthIdentity) *authErr {
	var owner string
	err := s.DB.QueryRow(ctx, `SELECT user_id FROM user_identities WHERE provider=$1 AND subject=$2`, provider, id.Subject).Scan(&owner)
	if err == nil && owner != userID {
		return errOAuth("auth.identity_taken", "这个 第三方账号已绑定到其他用户")
	}
	if err == nil {
		return nil
	}
	tag, err := s.DB.Exec(ctx, `INSERT INTO user_identities (user_id,provider,subject,email,last_login_at) VALUES ($1,$2,$3,$4,now()) ON CONFLICT DO NOTHING`,
		userID, provider, id.Subject, id.Email)
	if err != nil {
		return errOAuth("internal", "服务器错误")
	}
	if tag.RowsAffected() == 0 {
		return errOAuth("auth.identity_exists", "你已绑定过另一个 第三方账号，请先解绑")
	}
	// Google 证明了该邮箱归属且与账号邮箱一致时，顺带标记账号邮箱已验证
	_, _ = s.DB.Exec(ctx, `UPDATE users SET email_verified_at=COALESCE(email_verified_at, now()) WHERE id=$1 AND email=$2`, userID, id.Email)
	return nil
}

// oauthExchange：POST /auth/oauth/exchange {code, codeVerifier?, totpCode?} → 令牌对。登录码一次性、60 秒有效。
func (s *Server) oauthExchange(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code         string `json:"code"`
		CodeVerifier string `json:"codeVerifier"`
		TotpCode     string `json:"totpCode"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	codeHash := auth.HashToken(in.Code)
	var uid, challenge string
	err := s.DB.QueryRow(ctx,
		`SELECT user_id, client_challenge FROM auth_exchange_codes WHERE code_hash=$1 AND used_at IS NULL AND expires_at>now() AND client_challenge NOT LIKE 'link:%'`,
		codeHash).Scan(&uid, &challenge)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "auth.oauth_code_invalid", "登录码无效或已过期，请重新登录")
		return
	}
	if challenge != "" && subtle.ConstantTimeCompare([]byte(s256(in.CodeVerifier)), []byte(challenge)) != 1 {
		writeErr(w, http.StatusBadRequest, "auth.oauth_code_invalid", "登录码无效或已过期，请重新登录")
		return
	}
	var email string
	_ = s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, uid).Scan(&email)
	a, ok := s.accountByEmail(ctx, email)
	if !ok || a.status != "active" {
		writeErr(w, http.StatusForbidden, "auth.disabled", "账号不可用（待审核或已停用）")
		return
	}
	if a.totpEnabled {
		if strings.TrimSpace(in.TotpCode) == "" {
			writeErr(w, http.StatusUnauthorized, "auth.totp_required", "该账号已开启两步验证，请输入 6 位动态验证码或备用码")
			return
		}
		if !s.verifyUserTOTP(ctx, a.id, a.totpSecretEnc, a.totpBackupHashes, in.TotpCode) {
			writeErr(w, http.StatusUnauthorized, "auth.totp_invalid", "两步验证码无效，请重试")
			return
		}
	}
	tag, err := s.DB.Exec(ctx,
		`UPDATE auth_exchange_codes SET used_at=now() WHERE code_hash=$1 AND used_at IS NULL AND expires_at>now() AND client_challenge NOT LIKE 'link:%'`,
		codeHash)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusBadRequest, "auth.oauth_code_invalid", "登录码无效或已过期，请重新登录")
		return
	}
	tp, err := s.issue(r, a.id, a.orgID, a.role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, tp)
}

// ---------- 账号设置：已绑定的登录方式 ----------

// myIdentities：GET /me/identities
func (s *Server) myIdentities(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	var email string
	var verifiedAt *time.Time
	var hasPw bool
	if s.DB.QueryRow(ctx, `SELECT email, email_verified_at, password_hash<>'' FROM users WHERE id=$1`, uid).Scan(&email, &verifiedAt, &hasPw) != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	list := []map[string]any{}
	rows, err := s.DB.Query(ctx, `SELECT provider, email, created_at, last_login_at FROM user_identities WHERE user_id=$1 ORDER BY created_at`, uid)
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var p, e string
			var c time.Time
			var l *time.Time
			if rows.Scan(&p, &e, &c, &l) == nil {
				list = append(list, map[string]any{"provider": p, "email": e, "createdAt": c, "lastLoginAt": l})
			}
		}
	}
	providers := map[string]bool{}
	for n, p := range oauthProviders {
		_, ok := p.config(ctx, s)
		if n == "google" || ok {
			providers[n] = ok
		}
	}
	var prov any = providers
	if legacyAndroidProviders(r) {
		prov = enabledProviderNames(providers)
	}
	writeJSON(w, http.StatusOK, map[string]any{"email": email, "emailVerified": verifiedAt != nil, "emailVerifiedAt": verifiedAt,
		"hasPassword": hasPw, "identities": list, "providers": prov, "emailEnabled": s.emailEnabled(ctx)})
}

// legacyAndroidProviders：Android 0.1.14–0.1.18 把 /me/identities 的 providers 声明成字符串数组，
// 收到对象 {"google": bool} 会解析失败，“登录与安全”页只显示“网络错误”（CHANGES 第 74.2 节）。
// 对这些版本改回“已启用的登录方式名称数组”；0.1.19 起与 Web 一样用对象。
// 0.1.14 只发 X-Lunaris-Platform（没有 X-Lunaris-Client），同样按旧版处理。
func legacyAndroidProviders(r *http.Request) bool {
	cl := strings.TrimSpace(r.Header.Get("X-Lunaris-Client"))
	if cl == "" {
		return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Lunaris-Platform")), "android")
	}
	name, ver, ok := strings.Cut(cl, "/")
	if !ok || !strings.EqualFold(strings.TrimSpace(name), "Lunaris-Android") {
		return false
	}
	ver = strings.TrimPrefix(strings.TrimSpace(ver), "v")
	return versionRe.MatchString(ver) && cmpVersion(ver, "0.1.19") < 0
}

func enabledProviderNames(m map[string]bool) []string {
	out := []string{}
	for n, ok := range m {
		if ok {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// linkTicket：POST /me/identities/{provider}/link → {ticket, url}。客户端整页打开 url（GET start?link=ticket），授权后回到 return 地址带 #lx_oauth_linked=google。
func (s *Server) linkTicket(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	p, ok := oauthProviders[name]
	if !ok {
		writeErr(w, http.StatusNotFound, "auth.oauth_unknown_provider", "不支持的登录方式")
		return
	}
	if _, enabled := p.config(r.Context(), s); !enabled {
		writeErr(w, http.StatusBadRequest, "auth.oauth_disabled", "该登录方式未启用")
		return
	}
	var in struct {
		Return string `json:"return"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	if native, ok := validReturn(in.Return); !ok || native {
		writeErr(w, http.StatusBadRequest, "auth.oauth_bad_return", "回跳地址不被允许")
		return
	}
	t := randToken(32)
	if _, err := s.DB.Exec(r.Context(), `INSERT INTO auth_exchange_codes (code_hash,user_id,client_challenge,expires_at) VALUES ($1,$2,$3,$4)`,
		auth.HashToken(t), claimsOf(r).UserID, "link:"+name, time.Now().Add(2*time.Minute)); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	setLinkCookie(w, r, name, auth.HashToken(t)) // 网页端在同一个浏览器里继续，不需要再确认
	u := "/api/v1/auth/oauth/" + name + "/start?" + url.Values{"link": {t}, "return": {in.Return}}.Encode()
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t, "url": u, "expiresIn": 120})
}

// unlinkIdentity：DELETE /me/identities/{provider}。解绑后账号必须仍有登录方式：有密码，或还有其他第三方身份。
func (s *Server) unlinkIdentity(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "provider")
	ctx := r.Context()
	uid := claimsOf(r).UserID
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var hasPw bool
	if tx.QueryRow(ctx, `SELECT password_hash<>'' FROM users WHERE id=$1 FOR UPDATE`, uid).Scan(&hasPw) != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	var others int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM user_identities WHERE user_id=$1 AND provider<>$2`, uid, name).Scan(&others)
	if !hasPw && others == 0 {
		writeErr(w, http.StatusConflict, "auth.last_login_method", "解绑后账号将无法登录：请先在下方设置密码，再解绑")
		return
	}
	tag, err := tx.Exec(ctx, `DELETE FROM user_identities WHERE user_id=$1 AND provider=$2`, uid, name)
	if err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "auth.identity_not_found", "没有绑定该登录方式")
		return
	}
	s.audit(r, "user.identity_unlink", "identity", name, nil)
	w.WriteHeader(http.StatusNoContent)
}
