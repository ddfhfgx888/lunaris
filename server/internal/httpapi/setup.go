package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/mail"
	"net/url"
	"regexp"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 首次初始化向导（见 docs/SETUP.md）。只有 RequireSetup 打开且实例还没有任何账号时可用：
// 提交时必须带启动日志里打印的一次性令牌；完成后接口永久拒绝。

var accentRe = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)

// initialized：向导完成过，或库里已经有账号（升级上来的旧实例）。
func (s *Server) initialized(ctx context.Context) bool {
	var done bool
	if err := s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key='instance') OR EXISTS(SELECT 1 FROM users)`).Scan(&done); err != nil {
		return true // 查不出来时宁可拒绝初始化
	}
	return done
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"needsSetup": s.RequireSetup && !s.initialized(r.Context()), "needsDatabase": false})
}

type setupImage struct {
	Filename string `json:"filename"`
	Data     string `json:"data"` // base64
}

type setupInput struct {
	Token string `json:"token"`
	Admin struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	} `json:"admin"`
	Brand struct {
		Name    string      `json:"name"`
		SiteURL string      `json:"siteUrl"`
		Accent  string      `json:"accent"`
		Logo    *setupImage `json:"logo"`
		Favicon *setupImage `json:"favicon"`
	} `json:"brand"`
	Registration string `json:"registration"`
	// Billing 省略或 enabled=false：开放模式，不做额度与余额限制
	Billing *struct {
		Enabled     bool   `json:"enabled"`
		Currency    string `json:"currency"`
		DefaultPlan string `json:"defaultPlan"` // 套餐 slug
	} `json:"billing"`
}

func (s *Server) setupComplete(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	var in setupInput
	if json.NewDecoder(r.Body).Decode(&in) != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
		return
	}
	if !s.RequireSetup || s.initialized(ctx) {
		writeErr(w, http.StatusConflict, "setup.done", "实例已经初始化")
		return
	}
	ip := clientIP(r)
	if s.setupFails.locked(ip) {
		writeErr(w, http.StatusTooManyRequests, "setup.locked", "尝试次数过多，请稍后再试")
		return
	}
	if s.SetupToken == "" || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(in.Token)), []byte(s.SetupToken)) != 1 {
		s.setupFails.fail(ip)
		writeErr(w, http.StatusForbidden, "setup.token", "初始化令牌不正确，请查看服务启动日志")
		return
	}

	email := strings.ToLower(strings.TrimSpace(in.Admin.Email))
	if _, err := mail.ParseAddress(email); err != nil || len(in.Admin.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "auth.invalid_input", "邮箱格式不正确，或密码少于 8 位")
		return
	}
	brand := map[string]any{}
	if n := strings.TrimSpace(in.Brand.Name); n != "" {
		if len([]rune(n)) > 40 {
			writeErr(w, http.StatusBadRequest, "setup.brand", "产品名称最多 40 个字")
			return
		}
		brand["name"] = n
	}
	if su := strings.TrimRight(strings.TrimSpace(in.Brand.SiteURL), "/"); su != "" {
		u, err := url.Parse(su)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
			writeErr(w, http.StatusBadRequest, "setup.brand", "访问地址应形如 https://chat.example.com")
			return
		}
		brand["siteUrl"] = su
	}
	if a := strings.TrimSpace(in.Brand.Accent); a != "" {
		if !accentRe.MatchString(a) {
			writeErr(w, http.StatusBadRequest, "setup.brand", "主色应形如 #3366ff")
			return
		}
		brand["accent"] = a
	}
	type asset struct {
		kind, key, mime, name string
		data                  []byte
	}
	var assets []asset
	for _, f := range []struct {
		img       *setupImage
		kind, key string
	}{{in.Brand.Logo, "logo", "logoUrl"}, {in.Brand.Favicon, "favicon", "faviconUrl"}} {
		if f.img == nil || f.img.Data == "" {
			continue
		}
		data, err := base64.StdEncoding.DecodeString(f.img.Data)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "setup.brand", "图片编码不正确")
			return
		}
		mime, msg := detectBrandAssetMIME(data, f.img.Filename)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setup.brand", msg)
			return
		}
		assets = append(assets, asset{f.kind, f.key, mime, f.img.Filename, data})
	}
	reg := cmpOr(in.Registration, "open")
	if reg != "open" && reg != "closed" && reg != "invite_only" && reg != "approval" {
		writeErr(w, http.StatusBadRequest, "setup.registration", "注册方式只能是 open、approval、invite_only 或 closed")
		return
	}
	billing := defaultBilling()
	defaultPlan := ""
	enabled := in.Billing != nil && in.Billing.Enabled
	if enabled {
		raw := map[string]any{}
		if in.Billing.Currency != "" {
			raw["currency"] = in.Billing.Currency
		}
		b, _ := json.Marshal(raw)
		norm, msg := validateBilling(b)
		if msg != "" {
			writeErr(w, http.StatusBadRequest, "setup.billing", msg)
			return
		}
		_ = json.Unmarshal(norm, &billing)
		defaultPlan = strings.TrimSpace(in.Billing.DefaultPlan)
	}
	billing.Disabled = !enabled

	hash, err := auth.HashPassword(in.Admin.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	fail := func() { writeErr(w, http.StatusInternalServerError, "internal", "初始化失败") }
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		fail()
		return
	}
	defer tx.Rollback(ctx)
	// 与注册共用同一把锁：并发提交只有一个成功
	var taken bool
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7001)`); err != nil {
		fail()
		return
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM settings WHERE key='instance') OR EXISTS(SELECT 1 FROM users)`).Scan(&taken); err != nil || taken {
		writeErr(w, http.StatusConflict, "setup.done", "实例已经初始化")
		return
	}
	var userID, orgID string
	if err := tx.QueryRow(ctx, `INSERT INTO users (email,password_hash,platform_role,status) VALUES ($1,$2,'admin','active') RETURNING id`, email, hash).Scan(&userID); err != nil {
		fail()
		return
	}
	if err := tx.QueryRow(ctx, `INSERT INTO organizations (name,slug,type) VALUES ($1,$2,'personal') RETURNING id`, email, "u-"+userID).Scan(&orgID); err != nil {
		fail()
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, orgID, userID, roleOwner); err != nil {
		fail()
		return
	}
	for _, a := range assets {
		var id string
		if err := tx.QueryRow(ctx, `INSERT INTO brand_assets (kind,mime,filename,data) VALUES ($1,$2,$3,$4) RETURNING id::text`, a.kind, a.mime, a.name, a.data).Scan(&id); err != nil {
			fail()
			return
		}
		brand[a.key] = "/api/v1/brand/assets/" + id
	}
	put := func(key string, v any) bool {
		b, _ := json.Marshal(v)
		_, err := tx.Exec(ctx, `INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, key, b)
		return err == nil
	}
	if !put("brand", brand) || !put("registration", reg) || !put("billing", billing) || !put("instance", map[string]any{"initialized": true}) {
		fail()
		return
	}
	if defaultPlan != "" {
		var planID string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM plans WHERE slug=$1 AND audience='personal'`, defaultPlan).Scan(&planID); err != nil {
			writeErr(w, http.StatusBadRequest, "setup.billing", "套餐不存在："+defaultPlan)
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE plans SET is_default=false WHERE is_default AND id<>$1::uuid`, planID); err != nil {
			fail()
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE plans SET is_default=true WHERE id=$1::uuid`, planID); err != nil {
			fail()
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		fail()
		return
	}
	s.invalidateBilling()
	tp, err := s.issue(r, userID, orgID, "admin")
	if err != nil {
		fail()
		return
	}
	writeJSON(w, http.StatusCreated, tp)
}
