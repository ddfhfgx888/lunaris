package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/mail"
	"net/url"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/mailer"
)

// 认证相关的平台设置：邮件（SMTP）、Google 登录、Cloudflare Turnstile。
// 都存在 settings 表里，但密钥字段（*Enc）是 Vault 加密后的 base64，且这三个键不出现在通用的 GET /platform/settings 里，
// 只通过 /platform/auth-settings 读写：密钥只写不读，响应只给“是否已配置”。
const (
	keyEmail     = "email"
	keyGoogle    = "oauth.google"
	keyTurnstile = "turnstile"
)

// hiddenSettings 不出现在 GET /platform/settings（含加密密钥），也不能用 PUT /platform/settings/{key} 改。
var hiddenSettings = map[string]bool{"update.notified": true, protectionKey: true, "oauth.github": true, "oauth.qq": true, "oauth.wechat": true, keyEmail: true, keyGoogle: true, keyTurnstile: true, keyMediaWorker: true, keyObjectStorage: true}

type emailSettings struct {
	Enabled     bool   `json:"enabled"`
	Host        string `json:"host"`
	Port        int    `json:"port"`
	Encryption  string `json:"encryption"` // starttls | ssl | none
	Username    string `json:"username"`
	PasswordEnc string `json:"passwordEnc,omitempty"`
	FromName    string `json:"fromName"`
	FromAddress string `json:"fromAddress"`
	ReplyTo     string `json:"replyTo"`
	// 注册必须带邮箱验证码（邮件未启用 / 未配置完整时自动视为关闭）
	RequireEmailVerification bool `json:"requireEmailVerification"`
	// 网页应用地址（如 https://example.com/app/），找回密码邮件里附带“打开重置页面”的链接；留空则只发验证码
	WebURL string `json:"webUrl"`
}

type googleSettings struct {
	Enabled         bool     `json:"enabled"`
	ClientID        string   `json:"clientId"`
	ClientSecretEnc string   `json:"clientSecretEnc,omitempty"`
	AllowedDomains  []string `json:"allowedDomains"` // 为空 = 不限；否则只允许这些邮箱域名（如 example.com）
	// 回调地址，须与 Google 控制台里登记的完全一致；留空按请求的协议与主机推导（https://域名/api/v1/auth/oauth/google/callback）
	RedirectURI string `json:"redirectUri"`
}

type turnstileSettings struct {
	Provider     string `json:"provider"`
	Enabled      bool   `json:"enabled"`
	SiteKey      string `json:"siteKey"`
	SecretKeyEnc string `json:"secretKeyEnc,omitempty"`
	// Cloudflare 不可达（超时、5xx）时：false = 拒绝（fail-closed，默认）；true = 放行（fail-open）
	FailOpen bool `json:"failOpen"`
}

func (s *Server) loadSetting(ctx context.Context, key string, v any) bool {
	var raw json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&raw) != nil {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

func (s *Server) saveSetting(ctx context.Context, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	_, err = s.DB.Exec(ctx, `INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value,updated_at=now()`, key, b)
	return err
}

func (s *Server) seal(plain string) string {
	return base64.StdEncoding.EncodeToString(s.Vault.Seal(plain))
}

func (s *Server) unseal(enc string) (string, bool) {
	if enc == "" {
		return "", false
	}
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return "", false
	}
	p, err := s.Vault.Open(b)
	return p, err == nil
}

func (e emailSettings) mailerConfig(password string) mailer.Config {
	return mailer.Config{Host: strings.TrimSpace(e.Host), Port: e.Port, Encryption: e.Encryption, Username: e.Username, Password: password,
		FromName: e.FromName, FromAddress: e.FromAddress, ReplyTo: e.ReplyTo}
}

// emailCfg 返回可用的发信配置；ok=false 表示邮件未启用或配置不完整（此时找回密码、验证码登录等都不可用）。
func (s *Server) emailCfg(ctx context.Context) (mailer.Config, emailSettings, bool) {
	var e emailSettings
	if !s.loadSetting(ctx, keyEmail, &e) || !e.Enabled {
		return mailer.Config{}, e, false
	}
	pw := ""
	if e.Username != "" {
		p, ok := s.unseal(e.PasswordEnc)
		if !ok {
			return mailer.Config{}, e, false
		}
		pw = p
	}
	c := e.mailerConfig(pw)
	if c.Validate() != nil {
		return mailer.Config{}, e, false
	}
	return c, e, true
}

func (s *Server) emailEnabled(ctx context.Context) bool { _, _, ok := s.emailCfg(ctx); return ok }

// requireEmailVerification：邮件可用且管理员打开了“注册需验证邮箱”。
func (s *Server) requireEmailVerification(ctx context.Context) bool {
	_, e, ok := s.emailCfg(ctx)
	return ok && e.RequireEmailVerification
}

func (s *Server) googleCfg(ctx context.Context) (googleSettings, string, bool) {
	var g googleSettings
	if !s.loadSetting(ctx, keyGoogle, &g) || !g.Enabled || strings.TrimSpace(g.ClientID) == "" {
		return g, "", false
	}
	sec, ok := s.unseal(g.ClientSecretEnc)
	return g, sec, ok
}

func (s *Server) turnstileCfg(ctx context.Context) (turnstileSettings, string, bool) {
	var t turnstileSettings
	if !s.loadSetting(ctx, keyTurnstile, &t) || !t.Enabled || strings.TrimSpace(t.SiteKey) == "" {
		// No challenge for installations that have never configured one.
		return t, "", false
	}
	sec, ok := s.unseal(t.SecretKeyEnc)
	return t, sec, ok
}

// ---------- 管理接口 ----------

func (s *Server) authSettingsView(r *http.Request) map[string]any {
	ctx := r.Context()
	var e emailSettings
	var g googleSettings
	var t turnstileSettings
	s.loadSetting(ctx, keyEmail, &e)
	s.loadSetting(ctx, keyGoogle, &g)
	s.loadSetting(ctx, keyTurnstile, &t)
	if e.Port == 0 {
		e.Port = 587
	}
	if e.Encryption == "" {
		e.Encryption = "starttls"
	}
	if g.AllowedDomains == nil {
		g.AllowedDomains = []string{}
	}
	return map[string]any{
		"email": map[string]any{"enabled": e.Enabled, "host": e.Host, "port": e.Port, "encryption": e.Encryption, "username": e.Username,
			"passwordSet": e.PasswordEnc != "", "fromName": e.FromName, "fromAddress": e.FromAddress, "replyTo": e.ReplyTo,
			"requireEmailVerification": e.RequireEmailVerification, "webUrl": e.WebURL, "ready": s.emailEnabled(ctx)},
		"google": map[string]any{"enabled": g.Enabled, "clientId": g.ClientID, "clientSecretSet": g.ClientSecretEnc != "",
			"allowedDomains": g.AllowedDomains, "redirectUri": g.RedirectURI, "defaultRedirectUri": defaultRedirectURI(r, "google")},
		"social":    s.socialSettings(r),
		"turnstile": map[string]any{"provider": t.Provider, "enabled": t.Enabled, "siteKey": t.SiteKey, "secretKeySet": t.SecretKeyEnc != "", "failOpen": t.FailOpen},
	}
}

func (s *Server) getAuthSettings(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.authSettingsView(r))
}

// 密钥字段的写法：不传或传 null = 保持原值；传字符串 = 替换（空串视为不改）；clearXxx=true 清除。
func (s *Server) putAuthSetting(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch chi.URLParam(r, "kind") {
	case "email":
		var in struct {
			Enabled                  bool    `json:"enabled"`
			Host                     string  `json:"host"`
			Port                     int     `json:"port"`
			Encryption               string  `json:"encryption"`
			Username                 string  `json:"username"`
			Password                 *string `json:"password"`
			ClearPassword            bool    `json:"clearPassword"`
			FromName                 string  `json:"fromName"`
			FromAddress              string  `json:"fromAddress"`
			ReplyTo                  string  `json:"replyTo"`
			RequireEmailVerification bool    `json:"requireEmailVerification"`
			WebURL                   string  `json:"webUrl"`
		}
		if !decode(w, r, &in) {
			return
		}
		var cur emailSettings
		s.loadSetting(ctx, keyEmail, &cur)
		n := emailSettings{Enabled: in.Enabled, Host: strings.TrimSpace(in.Host), Port: in.Port, Encryption: in.Encryption,
			Username: strings.TrimSpace(in.Username), PasswordEnc: cur.PasswordEnc, FromName: strings.TrimSpace(in.FromName),
			FromAddress: strings.TrimSpace(in.FromAddress), ReplyTo: strings.TrimSpace(in.ReplyTo),
			RequireEmailVerification: in.RequireEmailVerification, WebURL: strings.TrimSpace(in.WebURL)}
		if n.Encryption == "" {
			n.Encryption = "starttls"
		}
		if n.Port == 0 {
			n.Port = map[string]int{"ssl": 465, "none": 25}[n.Encryption]
			if n.Port == 0 {
				n.Port = 587
			}
		}
		if in.Password != nil && *in.Password != "" {
			n.PasswordEnc = s.seal(*in.Password)
		}
		if in.ClearPassword {
			n.PasswordEnc = ""
		}
		if n.WebURL != "" {
			if u, err := url.Parse(n.WebURL); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				writeErr(w, http.StatusBadRequest, "setting.invalid", "网页应用地址必须是 http(s) URL")
				return
			}
		}
		// 不启用时允许保存不完整的草稿；启用时必须完整
		if n.Enabled || n.Host != "" {
			if err := n.mailerConfig("x").Validate(); err != nil {
				writeErr(w, http.StatusBadRequest, "setting.invalid", err.Error())
				return
			}
		}
		if n.Enabled && n.Username != "" && n.PasswordEnc == "" {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "填写了用户名时需要同时填写密码")
			return
		}
		if err := s.saveSetting(ctx, keyEmail, n); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		s.audit(r, "settings.email", "setting", keyEmail, map[string]any{"enabled": n.Enabled, "host": n.Host, "port": n.Port,
			"encryption": n.Encryption, "passwordChanged": in.Password != nil && *in.Password != "" || in.ClearPassword,
			"requireEmailVerification": n.RequireEmailVerification})
	case "google", "github", "qq", "wechat":
		kind := chi.URLParam(r, "kind")
		settingKey := "oauth." + kind
		var in struct {
			Enabled           bool     `json:"enabled"`
			ClientID          string   `json:"clientId"`
			ClientSecret      *string  `json:"clientSecret"`
			ClearClientSecret bool     `json:"clearClientSecret"`
			AllowedDomains    []string `json:"allowedDomains"`
			RedirectURI       string   `json:"redirectUri"`
		}
		if !decode(w, r, &in) {
			return
		}
		var cur googleSettings
		s.loadSetting(ctx, settingKey, &cur)
		n := googleSettings{Enabled: in.Enabled, ClientID: strings.TrimSpace(in.ClientID), ClientSecretEnc: cur.ClientSecretEnc,
			RedirectURI: strings.TrimSpace(in.RedirectURI), AllowedDomains: []string{}}
		for _, d := range in.AllowedDomains {
			d = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(d), "@"))
			if d == "" {
				continue
			}
			if strings.ContainsAny(d, " /@:") || !strings.Contains(d, ".") {
				writeErr(w, http.StatusBadRequest, "setting.invalid", "域名格式不正确："+d)
				return
			}
			n.AllowedDomains = append(n.AllowedDomains, d)
		}
		if in.ClientSecret != nil && *in.ClientSecret != "" {
			n.ClientSecretEnc = s.seal(strings.TrimSpace(*in.ClientSecret))
		}
		if in.ClearClientSecret {
			n.ClientSecretEnc = ""
		}
		if n.RedirectURI != "" {
			if u, err := url.Parse(n.RedirectURI); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				writeErr(w, http.StatusBadRequest, "setting.invalid", "回调地址必须是 http(s) URL")
				return
			}
		}
		if n.Enabled && (n.ClientID == "" || n.ClientSecretEnc == "") {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "启用第三方登录需要填写客户端 ID 与客户端密钥")
			return
		}
		if err := s.saveSetting(ctx, settingKey, n); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		s.audit(r, "settings.oauth_"+kind, "setting", settingKey, map[string]any{"enabled": n.Enabled, "clientId": n.ClientID,
			"secretChanged": in.ClientSecret != nil && *in.ClientSecret != "" || in.ClearClientSecret, "allowedDomains": n.AllowedDomains})
	case "turnstile":
		var in struct {
			Enabled        bool    `json:"enabled"`
			Provider       string  `json:"provider"`
			SiteKey        string  `json:"siteKey"`
			SecretKey      *string `json:"secretKey"`
			ClearSecretKey bool    `json:"clearSecretKey"`
			FailOpen       bool    `json:"failOpen"`
		}
		if !decode(w, r, &in) {
			return
		}
		var cur turnstileSettings
		s.loadSetting(ctx, keyTurnstile, &cur)
		if in.Provider == "turnstile" {
			in.Provider = ""
		}
		switch in.Provider {
		case "", "recaptcha", "hcaptcha", "smartcaptcha", "aliyun", "tencent":
		default:
			writeErr(w, 400, "setting.invalid", "未知验证服务")
			return
		}
		if cur.Provider != in.Provider {
			cur.SecretKeyEnc = ""
		}
		n := turnstileSettings{Provider: in.Provider, Enabled: in.Enabled, SiteKey: strings.TrimSpace(in.SiteKey), SecretKeyEnc: cur.SecretKeyEnc, FailOpen: in.FailOpen}
		if in.SecretKey != nil && *in.SecretKey != "" {
			n.SecretKeyEnc = s.seal(strings.TrimSpace(*in.SecretKey))
		}
		if in.ClearSecretKey {
			n.SecretKeyEnc = ""
		}
		if strings.ContainsAny(n.SiteKey, " \"'<>&\r\n") {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "站点密钥格式不正确")
			return
		}
		if n.Enabled && (n.SiteKey == "" || n.SecretKeyEnc == "") {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "启用 Turnstile 需要填写站点密钥与私钥")
			return
		}
		if err := s.saveSetting(ctx, keyTurnstile, n); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		s.audit(r, "settings.turnstile", "setting", keyTurnstile, map[string]any{"enabled": n.Enabled, "siteKey": n.SiteKey,
			"secretChanged": in.SecretKey != nil && *in.SecretKey != "" || in.ClearSecretKey, "failOpen": n.FailOpen})
	default:
		writeErr(w, http.StatusNotFound, "setting.unknown", "未知设置项")
		return
	}
	writeJSON(w, http.StatusOK, s.authSettingsView(r))
}

// testEmail：POST /platform/auth-settings/email/test {to?}，同步发送一封测试邮件（不进队列，直接返回结果）。
// 使用已保存的配置；即使“启用”没勾选也可以测试（方便先测通再启用）。
func (s *Server) testEmail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		To string `json:"to"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	ctx := r.Context()
	to := strings.TrimSpace(in.To)
	if to == "" {
		_ = s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, claimsOf(r).UserID).Scan(&to)
	}
	if _, err := mail.ParseAddress(to); err != nil {
		writeErr(w, http.StatusBadRequest, "email.invalid", "收件地址不正确")
		return
	}
	var e emailSettings
	if !s.loadSetting(ctx, keyEmail, &e) || e.Host == "" {
		writeErr(w, http.StatusBadRequest, "email.not_configured", "请先保存 SMTP 设置")
		return
	}
	pw, _ := s.unseal(e.PasswordEnc)
	brand := s.brandName(ctx)
	err := s.sendMailNow(ctx, e.mailerConfig(pw), mailer.Message{To: to, Subject: brand + " 测试邮件",
		Text: "这是一封来自 " + brand + " 的测试邮件。收到说明邮件设置可以正常发信。",
		HTML: mailHTML(brand, "测试邮件", "<p>这是一封来自 "+htmlEsc(brand)+" 的测试邮件。收到说明邮件设置可以正常发信。</p>")})
	s.audit(r, "settings.email_test", "setting", keyEmail, map[string]any{"to": maskEmail(to), "ok": err == nil})
	if err != nil {
		writeErr(w, http.StatusBadGateway, "email.send_failed", "发送失败："+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "to": to})
}

// defaultRedirectURI 按当前请求推导回调地址：优先 X-Forwarded-Proto / X-Forwarded-Host（反代 / Cloudflare 后面）。
func defaultRedirectURI(r *http.Request, provider string) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if p := r.Header.Get("X-Forwarded-Proto"); p == "https" || p == "http" {
		scheme = p
	}
	host := r.Host
	if h := r.Header.Get("X-Forwarded-Host"); h != "" && !strings.ContainsAny(h, " /,") {
		host = h
	}
	return scheme + "://" + host + "/api/v1/auth/oauth/" + provider + "/callback"
}
