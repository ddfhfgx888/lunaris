package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 邮箱验证码（注册 / 登录 / 重置密码 / 验证邮箱）。见 api/CHANGES.md §69。
const (
	codeTTL            = 10 * time.Minute
	codeMaxAttempts    = 5                // 同一个验证码错误 5 次即作废
	codeResendInterval = 60 * time.Second // 同一邮箱两次发送的最短间隔
	codePerEmailHour   = 10               // 同一邮箱每小时最多发送次数（各用途合计）
	codePerIPHour      = 30               // 同一 IP 每小时最多请求次数

	loginFailsPerEmail = 10 // 同一邮箱 15 分钟内失败（密码或验证码错误）达到即暂时锁定
	loginFailsPerIP    = 50
	loginFailWindow    = 15 * time.Minute
)

var validCodePurpose = map[string]bool{"register": true, "login": true, "reset": true, "verify": true}

type authErr struct {
	status     int
	code, msg  string
	retryAfter int
}

func (e *authErr) Error() string { return e.msg }

func (e *authErr) write(w http.ResponseWriter) {
	if e.retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.retryAfter))
	}
	writeErr(w, e.status, e.code, e.msg)
}

func writeAuthErr(w http.ResponseWriter, err error) {
	var ae *authErr
	if errors.As(err, &ae) {
		ae.write(w)
		return
	}
	writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
}

var (
	errCodeInvalid  = &authErr{status: http.StatusBadRequest, code: "auth.code_invalid", msg: "验证码错误或已过期"}
	errCodeExceeded = &authErr{status: http.StatusBadRequest, code: "auth.code_attempts_exceeded", msg: "验证码错误次数过多，已失效，请重新获取"}
	errEmailOff     = &authErr{status: http.StatusServiceUnavailable, code: "auth.email_disabled", msg: "邮件服务未开启，请联系管理员"}
)

func normEmail(e string) string { return strings.ToLower(strings.TrimSpace(e)) }

func validEmail(e string) bool {
	a, err := mail.ParseAddress(e)
	return err == nil && a.Address == e && len(e) <= 254
}

func genEmailCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

func (s *Server) codeMAC(email, purpose, code string) string {
	return s.Vault.MAC("email-code|" + purpose + "|" + email + "|" + code)
}

// authIdentify：邮箱优先登录第一步（POST /api/v1/auth/identify），根据账号状态与实时风控策略决定后续需要哪些验证步骤（密码 / 邮箱验证码 / 两步验证 TOTP）。
func (s *Server) authIdentify(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ip := clientIP(r)
	if ok, _ := s.limiter.allow("auth_identify:"+ip, 30); !ok {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "请求过于频繁，请稍后再试")
		return
	}
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	email := normEmail(in.Email)
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "auth.invalid_email", "请输入有效的邮箱地址")
		return
	}

	emailOn := s.emailEnabled(ctx)
	reqVerify := s.requireEmailVerification(ctx)
	reg := "open"
	if v, ok := s.setting(r, "registration"); ok {
		_ = json.Unmarshal(v, &reg)
	}
	var totalUsers int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&totalUsers)
	if totalUsers == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"action":           "register",
			"email":            email,
			"methods":          []string{"password"},
			"primaryMethod":    "password",
			"requireEmailCode": false,
			"requireTotp":      false,
			"riskLevel":        "low",
			"riskHint":         "",
			"inviteRequired":   false,
		})
		return
	}

	var uid, status string
	var verified, totpEnabled bool
	err := s.DB.QueryRow(ctx, `SELECT id::text, status, email_verified_at IS NOT NULL, totp_enabled FROM users WHERE lower(email)=$1`, email).Scan(&uid, &status, &verified, &totpEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		if reg == "closed" {
			// 关闭注册时不暴露具体注册策略细节，引导尝试登录
			methods := []string{"password"}
			if emailOn {
				methods = append(methods, "code")
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"action":           "login",
				"email":            email,
				"methods":          methods,
				"primaryMethod":    "password",
				"requireEmailCode": false,
				"requireTotp":      false,
				"riskLevel":        "low",
				"riskHint":         "",
				"inviteRequired":   false,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"action":           "register",
			"email":            email,
			"methods":          []string{"password"},
			"primaryMethod":    "password",
			"requireEmailCode": reqVerify,
			"requireTotp":      false,
			"riskLevel":        "low",
			"riskHint":         "",
			"inviteRequired":   reg == "invite_only",
		})
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	var pol protection
	s.loadSetting(ctx, protectionKey, &pol)
	sc := pol.normalizedScoring()
	riskScore := s.userAutoRiskScore(ctx, uid, sc, pol.currentBenefit(uid))
	riskLevel := "low"
	requireEmailCode := false
	riskHint := ""
	if pol.Enabled && !pol.Observe {
		if sc.AutoThrottleAt > 0 && riskScore >= sc.AutoThrottleAt {
			riskLevel = "high"
			if emailOn {
				requireEmailCode = true
				riskHint = "检测到登录环境或账号风控分较高，需额外完成邮箱验证码验证"
			}
		} else if (!verified && pol.RequireVerified) || riskScore >= 40 {
			riskLevel = "elevated"
			if emailOn && !verified && pol.RequireVerified {
				requireEmailCode = true
				riskHint = "当前安全策略要求先完成邮箱验证码验证"
			}
		}
	}
	if totpEnabled && riskHint == "" {
		riskHint = "该账号已开启两步验证，验证后需输入 6 位动态验证码"
	}

	methods := []string{"password"}
	if emailOn {
		methods = append(methods, "code")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"action":           "login",
		"email":            email,
		"methods":          methods,
		"primaryMethod":    "password",
		"requireEmailCode": requireEmailCode,
		"requireTotp":      totpEnabled,
		"riskLevel":        riskLevel,
		"riskHint":         riskHint,
		"inviteRequired":   false,
	})
}

// issueEmailCode 检查频率限制，作废该邮箱同用途的旧验证码，写入新码（只存 HMAC）。
// deliver=false 时写一条“未发出”的占位行：频率限制与对外响应和真正发送时完全一样（防枚举），返回的验证码不会发给任何人。
func (s *Server) issueEmailCode(ctx context.Context, email, purpose, ip string, deliver bool) (string, error) {
	var lastAgo float64
	var perEmail, perIP int
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(EXTRACT(EPOCH FROM now()-max(created_at)), 1e9), count(*) FROM email_codes WHERE email=$1 AND created_at > now()-interval '1 hour'`,
		email).Scan(&lastAgo, &perEmail)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM email_codes WHERE ip=$1 AND created_at > now()-interval '1 hour'`, ip).Scan(&perIP)
	if lastAgo < codeResendInterval.Seconds() {
		return "", &authErr{http.StatusTooManyRequests, "auth.code_too_frequent", "发送太频繁，请稍后再试", int(codeResendInterval.Seconds()-lastAgo) + 1}
	}
	if perEmail >= codePerEmailHour || perIP >= codePerIPHour {
		return "", &authErr{http.StatusTooManyRequests, "auth.code_too_frequent", "验证码请求次数过多，请一小时后再试", 3600}
	}
	code, err := genEmailCode()
	if err != nil {
		return "", err
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE email_codes SET used_at=now() WHERE email=$1 AND purpose=$2 AND used_at IS NULL`, email, purpose); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO email_codes (email,purpose,code_hash,delivered,ip,expires_at) VALUES ($1,$2,$3,$4,$5,$6)`,
		email, purpose, s.codeMAC(email, purpose, code), deliver, ip, time.Now().Add(codeTTL)); err != nil {
		return "", err
	}
	return code, tx.Commit(ctx)
}

// consumeEmailCode 校验并消费验证码：一次性；错误计数达到上限即作废。
func (s *Server) consumeEmailCode(ctx context.Context, email, purpose, code string) error {
	code = strings.TrimSpace(code)
	if len(code) != 6 {
		return errCodeInvalid
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	var id, hash string
	var attempts int
	err = tx.QueryRow(ctx,
		`SELECT id, code_hash, attempts FROM email_codes
		 WHERE email=$1 AND purpose=$2 AND used_at IS NULL AND expires_at>now() AND delivered
		 ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, email, purpose).Scan(&id, &hash, &attempts)
	if errors.Is(err, pgx.ErrNoRows) {
		return errCodeInvalid
	}
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(hash), []byte(s.codeMAC(email, purpose, code))) != 1 {
		attempts++
		if attempts >= codeMaxAttempts {
			_, _ = tx.Exec(ctx, `UPDATE email_codes SET attempts=$2, used_at=now() WHERE id=$1`, id, attempts)
			_ = tx.Commit(ctx)
			return errCodeExceeded
		}
		_, _ = tx.Exec(ctx, `UPDATE email_codes SET attempts=$2 WHERE id=$1`, id, attempts)
		_ = tx.Commit(ctx)
		return errCodeInvalid
	}
	if _, err := tx.Exec(ctx, `UPDATE email_codes SET used_at=now() WHERE id=$1`, id); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// regPolicy：open | approval | closed（还没有任何账号时总是 open）。
func (s *Server) regPolicy(ctx context.Context) string { return s.regPolicyOn(ctx, s.DB) }

func (s *Server) regPolicyOn(ctx context.Context, q rowQuerier) string {
	var users int
	_ = q.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users)
	if users == 0 {
		return "open"
	}
	reg := "open"
	var raw json.RawMessage
	if q.QueryRow(ctx, `SELECT value FROM settings WHERE key='registration'`).Scan(&raw) == nil {
		_ = json.Unmarshal(raw, &reg)
	}
	return reg
}

type acctInfo struct {
	id, status, role, orgID string
	verified                bool
	hasPassword             bool
	totpEnabled             bool
	totpSecretEnc           string
	totpBackupHashes        []string
}

func (s *Server) accountByEmail(ctx context.Context, email string) (acctInfo, bool) {
	var a acctInfo
	var org *string
	err := s.DB.QueryRow(ctx,
		`SELECT u.id, u.status, u.platform_role, u.email_verified_at IS NOT NULL, u.password_hash<>'', u.totp_enabled, COALESCE(u.totp_secret_enc,''), COALESCE(u.totp_backup_hashes, '{}'), `+orgPick+` FROM users u WHERE u.email=$1`,
		email).Scan(&a.id, &a.status, &a.role, &a.verified, &a.hasPassword, &a.totpEnabled, &a.totpSecretEnc, &a.totpBackupHashes, &org)
	if org != nil {
		a.orgID = *org
	}
	return a, err == nil
}

// createAccount 供验证码登录 / 第三方登录自动注册使用（不处理邀请）：按注册策略决定 active / pending / 拒绝。
// passwordHash 为空表示没有密码。新账号的邮箱视为已验证（验证码或 Google 已证明归属）。
func (s *Server) createAccount(ctx context.Context, email, passwordHash string) (acctInfo, error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return acctInfo{}, err
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7001)`); err != nil {
		return acctInfo{}, err
	}
	var users int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users)
	a := acctInfo{status: "active", verified: true, hasPassword: passwordHash != ""}
	if users == 0 {
		a.role = "admin"
	} else {
		switch p := s.regPolicyOn(ctx, tx); {
		case p == "open":
		case p == "approval":
			a.status = "pending"
		default:
			return acctInfo{}, &authErr{status: http.StatusForbidden, code: "auth.registration_closed", msg: "当前不开放注册"}
		}
	}
	if err := tx.QueryRow(ctx,
		`INSERT INTO users (email,password_hash,platform_role,status,email_verified_at) VALUES ($1,$2,$3,$4,now()) RETURNING id`,
		email, passwordHash, a.role, a.status).Scan(&a.id); err != nil {
		return acctInfo{}, &authErr{status: http.StatusConflict, code: "auth.email_taken", msg: "该邮箱已注册"}
	}
	if err := tx.QueryRow(ctx, `INSERT INTO organizations (name,slug,type) VALUES ($1,$2,'personal') RETURNING id`, email, "u-"+a.id).Scan(&a.orgID); err != nil {
		return acctInfo{}, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, a.orgID, a.id, roleOwner); err != nil {
		return acctInfo{}, err
	}
	return a, tx.Commit(ctx)
}

// autoRegisterOK：验证码 / 第三方登录能否自动注册（不支持邀请码，invite_only 与 closed 都不行）。
func autoRegisterOK(policy string) bool { return policy == "open" || policy == "approval" }

var errPending = &authErr{status: http.StatusAccepted, code: "auth.pending_approval", msg: "注册成功，等待管理员审核"}

// loginLocked：该邮箱或 IP 最近失败次数过多。
func (s *Server) loginLocked(email, ip string) bool {
	return s.loginFails.locked("e:"+email) || s.loginIPFail.locked("ip:"+ip)
}

func (s *Server) loginFailed(email, ip string) {
	s.loginFails.fail("e:" + email)
	s.loginIPFail.fail("ip:" + ip)
}

var errLoginLocked = &authErr{status: http.StatusTooManyRequests, code: "auth.rate_limited", msg: "尝试次数过多，请 15 分钟后再试", retryAfter: 900}

// ---------- 接口 ----------

type emailCodeReq struct {
	Email            string `json:"email"`
	Purpose          string `json:"purpose"`
	CfTurnstileToken string `json:"cfTurnstileToken"`
}

// sendEmailCode：POST /auth/email/code {email, purpose: register|login|reset}
// 无论邮箱是否存在 / 是否真的发出，响应都一样（防枚举）；只有频率限制会返回 429。
func (s *Server) sendEmailCode(w http.ResponseWriter, r *http.Request) {
	var in emailCodeReq
	if !decode(w, r, &in) {
		return
	}
	if !s.turnstileGate(w, r, in.CfTurnstileToken) {
		return
	}
	in.Email = normEmail(in.Email)
	if in.Purpose == "verify" || !validCodePurpose[in.Purpose] {
		writeErr(w, http.StatusBadRequest, "auth.invalid_input", "purpose 只能是 register / login / reset")
		return
	}
	s.sendCodeFor(w, r, in.Email, in.Purpose)
}

func (s *Server) sendCodeFor(w http.ResponseWriter, r *http.Request, email, purpose string) {
	ctx := r.Context()
	if !validEmail(email) {
		writeErr(w, http.StatusBadRequest, "auth.invalid_input", "邮箱格式不正确")
		return
	}
	if !s.emailEnabled(ctx) {
		errEmailOff.write(w)
		return
	}
	a, exists := s.accountByEmail(ctx, email)
	deliver, notice := false, false
	switch purpose {
	case "register":
		deliver = !exists && s.regPolicy(ctx) != "closed"
		notice = exists // 已注册：改发“该邮箱已注册”的提醒，不发验证码
	case "login":
		if exists {
			deliver = a.status == "active" && a.verified
		} else {
			deliver = autoRegisterOK(s.regPolicy(ctx))
		}
	case "reset":
		deliver = exists && a.status == "active"
	case "verify":
		deliver = exists
	}
	code, err := s.issueEmailCode(ctx, email, purpose, clientIP(r), deliver)
	if err != nil {
		writeAuthErr(w, err)
		return
	}
	brand := s.brandName(ctx)
	if deliver {
		link := ""
		if purpose == "reset" {
			link = s.resetLink(ctx, email)
		}
		s.enqueueMail("code:"+purpose, localizedCodeMail(i18n.English(w), brand, email, purpose, code, link))
	} else if notice {
		s.enqueueMail("notice:registered", localizedRegisteredMail(i18n.English(w), brand, email))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "expiresIn": int(codeTTL.Seconds()), "resendAfter": int(codeResendInterval.Seconds())})
}

// loginEmail：POST /auth/login/email {email, code}
// 已有账号：须已验证邮箱且状态正常；账号不存在：按注册策略自动注册（无密码，邮箱已验证）。
func (s *Server) loginEmail(w http.ResponseWriter, r *http.Request) {
	if !s.riskGate(w, r, "login", "", "") {
		return
	}
	var in struct {
		Email    string `json:"email"`
		Code     string `json:"code"`
		TotpCode string `json:"totpCode"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	in.Email = normEmail(in.Email)
	if !s.emailEnabled(ctx) {
		errEmailOff.write(w)
		return
	}
	ip := clientIP(r)
	if s.loginLocked(in.Email, ip) {
		errLoginLocked.write(w)
		return
	}
	// 如果已启用两步验证，先校验 TOTP 再消耗邮箱验证码，避免二次提交时验证码失效
	if ex, ok := s.accountByEmail(ctx, in.Email); ok && ex.totpEnabled {
		if strings.TrimSpace(in.TotpCode) == "" {
			writeErr(w, http.StatusUnauthorized, "auth.totp_required", "该账号已开启两步验证，请输入 6 位动态验证码或备用码")
			return
		}
		if !s.verifyUserTOTP(ctx, ex.id, ex.totpSecretEnc, ex.totpBackupHashes, in.TotpCode) {
			s.loginFailed(in.Email, ip)
			writeErr(w, http.StatusUnauthorized, "auth.totp_invalid", "两步验证码无效，请重试")
			return
		}
	}
	if err := s.consumeEmailCode(ctx, in.Email, "login", in.Code); err != nil {
		s.loginFailed(in.Email, ip)
		writeAuthErr(w, err)
		return
	}
	a, exists := s.accountByEmail(ctx, in.Email)
	if exists {
		if !a.verified {
			// 验证码只会发给已验证邮箱的账号；走到这里说明状态在发码后变了
			writeAuthErr(w, errCodeInvalid)
			return
		}
		if a.status != "active" {
			writeErr(w, http.StatusForbidden, "auth."+a.status, "账号不可用（待审核或已停用）")
			return
		}
	} else {
		var err error
		if a, err = s.createAccount(ctx, in.Email, ""); err != nil {
			writeAuthErr(w, err)
			return
		}
		s.auditUser(r, a.id, "user.register", "user", a.id, map[string]any{"method": "email_code", "status": a.status})
		if a.status == "pending" {
			errPending.write(w)
			return
		}
	}
	s.auditUser(r, a.id, "user.login", "user", a.id, map[string]any{"method": "email_code"})
	tp, err := s.issue(r, a.id, a.orgID, a.role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, tp)
}

// meEmailCode：POST /me/email/code —— 给自己的邮箱发“验证邮箱”验证码。
func (s *Server) meEmailCode(w http.ResponseWriter, r *http.Request) {
	var email string
	if s.DB.QueryRow(r.Context(), `SELECT email FROM users WHERE id=$1`, claimsOf(r).UserID).Scan(&email) != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	s.sendCodeFor(w, r, email, "verify")
}

// meEmailVerify：POST /me/email/verify {code} —— 标记邮箱已验证（之后可用验证码登录、被 Google 自动关联）。
func (s *Server) meEmailVerify(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	uid := claimsOf(r).UserID
	var email string
	if s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, uid).Scan(&email) != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	if err := s.consumeEmailCode(ctx, email, "verify", in.Code); err != nil {
		writeAuthErr(w, err)
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE users SET email_verified_at=COALESCE(email_verified_at, now()) WHERE id=$1`, uid)
	s.audit(r, "user.email_verified", "user", uid, nil)
	writeJSON(w, http.StatusOK, map[string]any{"emailVerified": true})
}

func noticeRegisteredMail(brand, to string) mailerMessage {
	text := "有人（可能是你）尝试用这个邮箱注册 " + brand + "，但该邮箱已经注册过。\n\n可以直接登录；忘记密码可在登录页选择“忘记密码”。\n如果不是你本人操作，请忽略本邮件。\n— " + brand
	return mailerMessage{To: to, Subject: brand + "：该邮箱已注册", Text: text,
		HTML: mailHTML(brand, "该邮箱已注册", "<p>有人（可能是你）尝试用这个邮箱注册，但该邮箱已经注册过。</p><p>可以直接登录；忘记密码可在登录页选择“忘记密码”。</p>")}
}

// resetLink：配置了网页应用地址时，邮件里附带打开重置页的链接（只带邮箱，不带验证码）。
func (s *Server) resetLink(ctx context.Context, email string) string {
	_, e, ok := s.emailCfg(ctx)
	if !ok || e.WebURL == "" {
		return ""
	}
	return strings.TrimRight(e.WebURL, "/") + "/login#reset=" + url.QueryEscape(email) // /login：未登录访问根路径会显示官网首页
}
