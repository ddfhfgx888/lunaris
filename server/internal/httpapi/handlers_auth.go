package httpapi

import (
	"encoding/json"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

func (s *Server) setting(r *http.Request, key string) (json.RawMessage, bool) {
	var v json.RawMessage
	err := s.DB.QueryRow(r.Context(), `SELECT value FROM settings WHERE key=$1`, key).Scan(&v)
	return v, err == nil
}

func (s *Server) bootstrap(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	brand := s.brandConfig(ctx)
	reg := "open"
	if v, ok := s.setting(r, "registration"); ok {
		_ = json.Unmarshal(v, &reg)
	}
	var users int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users)
	needsSetup := users == 0
	wizard := s.RequireSetup && !s.initialized(ctx)
	if users == 0 && !s.RequireSetup {
		reg = "open" // 首个账号用于初始化，自动成为平台管理员
	}
	var configured bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM models m WHERE m.enabled AND `+routeAnySQL+`)`).Scan(&configured)
	searchOK := s.searchConfigured(ctx)
	out := map[string]any{
		"billing": map[string]any{"currency": s.billingCfg(ctx).Currency, "symbol": s.billingCfg(ctx).Symbol, "enabled": !s.billingCfg(ctx).Disabled}, // enabled=false：客户端不显示任何套餐 / 购买 / 配额入口
		"brand":   brand, "registration": reg, "modelsConfigured": configured, "needsSetup": needsSetup, "setupWizard": wizard,
		"searchConfigured":     searchOK,
		"speechConfigured":     s.speechConfigured(ctx),
		"researchConfigured":   searchOK,
		"transcribeConfigured": s.transcribeConfigured(ctx),
		// 视频理解（上传视频 / 聊天视频附件 / 平台链接）是否可用：平台总开关 video_understanding 打开（默认关）且本机检测到 ffmpeg 或已配置远端媒体处理节点
		"videoUnderstanding": s.videoAvailable(ctx),
		"allowAutoApproval":  s.autoApprovalAllowed(ctx),
		"sandboxConfigured":  s.sandboxNodesOK(ctx),
		// Code 会话可选的执行引擎：opencode = “Lunaris Code (OpenCode)”、pi = “极速省流 (Pi)”。local 由桌面端运行；cloud 需平台开启并有沙箱节点
		"codeEngines": map[string]any{
			"opencode": map[string]bool{"local": true, "cloud": false},
			"pi":       map[string]bool{"local": true, "cloud": s.piCloudEnabled(ctx) && s.sandboxNodesOK(ctx)},
		},
		"orgCreation": s.orgCreationPolicy(ctx),
		"defaults":    s.visibleDefaults(ctx),
		"support":     s.supportPublicBootstrap(w, ctx),
	}
	for k, v := range s.authBootstrap(ctx) {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

type credentials struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	InviteToken string `json:"inviteToken"`
	// InviteCode：注册邀请码（个人邀请码或管理员生成的码，见 invites.go）
	InviteCode string `json:"inviteCode"`
	// 邮箱验证码（平台要求验证邮箱时注册必填；登录不用）
	EmailCode string `json:"emailCode"`
	// Cloudflare Turnstile 令牌（启用时必填；也可放在 X-Turnstile-Token 头）
	CfTurnstileToken string `json:"cfTurnstileToken"`
	// 两步验证码或备用恢复码（开启 TOTP 2FA 后登录必填）
	TotpCode string `json:"totpCode"`
}

const roleOwner = "00000000-0000-0000-0000-0000000000a1"
const roleMember = "00000000-0000-0000-0000-0000000000a3"

// firstOrg 选默认组织：上次使用的（仍是成员）优先，否则最早加入的。
const orgPick = `COALESCE(
  (SELECT m.org_id FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND m.org_id=u.last_org_id AND m.status='active' AND o.status='active'),
  (SELECT m.org_id FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND m.status='active' AND o.status='active' ORDER BY m.joined_at LIMIT 1))`

type tokenPair struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresIn    int    `json:"expiresIn"`
	// 管理员重置后须先改密；客户端据此显示强制改密界面
	MustChangePassword bool `json:"mustChangePassword"`
}

func (s *Server) issue(r *http.Request, userID, orgID, role string) (tokenPair, error) {
	a, err := s.accountState(r.Context(), userID)
	if err != nil {
		return tokenPair{}, err
	}
	access, err := s.Signer.Sign(auth.Claims{UserID: userID, OrgID: orgID, PlatformRole: role, TokenVersion: a.TokenVersion})
	if err != nil {
		return tokenPair{}, err
	}
	plain, hash := auth.NewRefreshToken()
	platform := r.Header.Get("X-Lunaris-Platform")
	if platform != "windows" && platform != "android" {
		platform = "web"
	}
	_, err = s.DB.Exec(r.Context(),
		`INSERT INTO user_sessions (user_id, device_name, platform, refresh_hash, expires_at, org_id) VALUES ($1,$2,$3,$4,$5,$6)`,
		userID, r.UserAgent(), platform, hash, time.Now().Add(auth.RefreshTTL), orgID)
	return tokenPair{access, plain, int(auth.AccessTTL.Seconds()), a.MustChangePassword}, err
}

func (s *Server) register(w http.ResponseWriter, r *http.Request) {
	if !s.riskGate(w, r, "register", "", "") {
		return
	}
	var c credentials
	if !decode(w, r, &c) {
		return
	}
	c.Email = strings.ToLower(strings.TrimSpace(c.Email))
	if _, err := mail.ParseAddress(c.Email); err != nil || len(c.Password) < 8 {
		writeErr(w, http.StatusBadRequest, "auth.invalid_input", "邮箱格式不正确，或密码少于 8 位")
		return
	}
	if s.RequireSetup && !s.initialized(r.Context()) {
		writeErr(w, http.StatusForbidden, "setup.required", "实例尚未初始化，请先在网页端完成初始化向导")
		return
	}
	if !s.turnstileGate(w, r, c.CfTurnstileToken) {
		return
	}
	// 邮箱验证（§69）：平台要求时必须带验证码；不要求但带了也校验，通过即标记邮箱已验证
	verified := false
	if c.EmailCode != "" || s.requireEmailVerification(r.Context()) {
		if c.EmailCode == "" {
			writeErr(w, http.StatusBadRequest, "auth.email_code_required", "请先获取并填写邮箱验证码")
			return
		}
		if err := s.consumeEmailCode(r.Context(), c.Email, "register", c.EmailCode); err != nil {
			writeAuthErr(w, err)
			return
		}
		verified = true
	}
	hash, err := auth.HashPassword(c.Password)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	ctx := r.Context()
	billingOff := s.billingCfg(ctx).Disabled // 事务里不再向连接池要第二条连接
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)

	// 串行化首个账号的判断
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7001)`); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var users int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&users)
	role, status := "", "active"
	var invOrg, invID string
	if c.InviteToken != "" {
		var ok bool
		if invID, invOrg, ok = inviteByToken(ctx, tx, c.InviteToken, c.Email); !ok {
			errTeamInvite.write(w)
			return
		}
	}
	var signupInv *signupInvite // 注册邀请码（见 invites.go）
	if strings.TrimSpace(c.InviteCode) != "" && users > 0 {
		inv, why := s.lookupSignupInvite(ctx, tx, c.InviteCode)
		if inv == nil {
			writeErr(w, http.StatusBadRequest, "invite.code_invalid", "邀请码不可用："+why)
			return
		}
		signupInv = inv
	}
	if users == 0 {
		role = "admin"
	} else if invID != "" {
		// 持有效邀请可在关闭注册时加入
	} else {
		switch s.regPolicyOn(ctx, tx) {
		case "open":
		case "approval":
			status = "pending"
		case "invite_only":
			if signupInv == nil {
				writeErr(w, http.StatusForbidden, "auth.invite_required", "当前仅支持凭邀请码注册")
				return
			}
		default:
			writeErr(w, http.StatusForbidden, "auth.registration_closed", "当前不开放注册")
			return
		}
	}
	var userID, orgID string
	err = tx.QueryRow(ctx, `INSERT INTO users (email,password_hash,platform_role,status,email_verified_at) VALUES ($1,$2,$3,$4,CASE WHEN $5 THEN now() END) RETURNING id`,
		c.Email, hash, role, status, verified).Scan(&userID)
	if err != nil {
		writeErr(w, http.StatusConflict, "auth.email_taken", "该邮箱已注册")
		return
	}
	slug := "u-" + userID
	if err := tx.QueryRow(ctx, `INSERT INTO organizations (name,slug,type) VALUES ($1,$2,'personal') RETURNING id`, c.Email, slug).Scan(&orgID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, orgID, userID, roleOwner); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	active := orgID
	if invID != "" {
		if _, te := s.useInvite(ctx, tx, invID, invOrg, userID, c.Email, billingOff); te != nil {
			te.write(w)
			return
		}
		_, _ = tx.Exec(ctx, `UPDATE users SET last_org_id=$2 WHERE id=$1`, userID, invOrg)
		active = invOrg
	}
	if signupInv != nil {
		if err := s.applySignupInvite(ctx, tx, r, userID, c.Email, signupInv); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.auditUser(r, userID, "user.register", "user", userID, map[string]any{"status": status})
	if status == "pending" {
		writeErr(w, http.StatusAccepted, "auth.pending_approval", "注册成功，等待管理员审核")
		return
	}
	tp, err := s.issue(r, userID, active, role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, tp)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if !s.riskGate(w, r, "login", "", "") {
		return
	}
	var c credentials
	if !decode(w, r, &c) {
		return
	}
	c.Email = strings.ToLower(strings.TrimSpace(c.Email))
	if !s.turnstileGate(w, r, c.CfTurnstileToken) {
		return
	}
	ip := clientIP(r)
	if s.loginLocked(c.Email, ip) {
		errLoginLocked.write(w)
		return
	}
	var id, hash, status, role, orgID, totpSecretEnc string
	var totpEnabled bool
	var totpBackupHashes []string
	err := s.DB.QueryRow(r.Context(),
		`SELECT u.id, u.password_hash, u.status, u.platform_role,
		        `+orgPick+`, u.totp_enabled, u.totp_secret_enc, u.totp_backup_hashes
		 FROM users u WHERE u.email=$1`, c.Email).Scan(&id, &hash, &status, &role, &orgID, &totpEnabled, &totpSecretEnc, &totpBackupHashes)
	if err != nil || !auth.VerifyPassword(c.Password, hash) {
		s.loginFailed(c.Email, ip)
		writeErr(w, http.StatusUnauthorized, "auth.invalid_credentials", "邮箱或密码错误")
		return
	}
	if status != "active" {
		writeErr(w, http.StatusForbidden, "auth."+status, "账号不可用（待审核或已停用）")
		return
	}
	// 风控自适应校验：高风险账号且平台已开启邮件服务时，要求补充邮箱一次性验证码
	var pol protection
	if s.loadSetting(r.Context(), protectionKey, &pol) && pol.Enabled && !pol.Observe && s.emailEnabled(r.Context()) {
		sc := pol.normalizedScoring()
		riskScore := s.userAutoRiskScore(r.Context(), id, sc, pol.currentBenefit(id))
		if sc.AutoThrottleAt > 0 && riskScore >= sc.AutoThrottleAt {
			if strings.TrimSpace(c.EmailCode) == "" {
				writeErr(w, http.StatusUnauthorized, "auth.email_code_required", "检测到登录环境存在风控风险，请完成邮箱验证码验证")
				return
			}
			if err := s.consumeEmailCode(r.Context(), c.Email, "login", c.EmailCode); err != nil {
				writeAuthErr(w, err)
				return
			}
		}
	}
	if totpEnabled {
		if strings.TrimSpace(c.TotpCode) == "" {
			writeErr(w, http.StatusUnauthorized, "auth.totp_required", "该账号已启用两步验证，请输入 6 位动态验证码或备用恢复码")
			return
		}
		if !s.verifyUserTOTP(r.Context(), id, totpSecretEnc, totpBackupHashes, c.TotpCode) {
			s.loginFailed(c.Email, ip)
			writeErr(w, http.StatusUnauthorized, "auth.totp_invalid", "两步验证码或恢复码无效，请重试")
			return
		}
	}
	tp, err := s.issue(r, id, orgID, role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.accountNotice(r.Context(), id, "user.login")
	writeJSON(w, http.StatusOK, tp)
}

type refreshReq struct {
	RefreshToken string `json:"refreshToken"`
}

// refresh 轮换刷新令牌：旧的立即作废。
func (s *Server) refresh(w http.ResponseWriter, r *http.Request) {
	var in refreshReq
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	var userID, orgID, role string
	err := s.DB.QueryRow(ctx,
		`UPDATE user_sessions s SET revoked_at=now()
		 FROM users u
		 WHERE s.refresh_hash=$1 AND s.revoked_at IS NULL AND s.expires_at>now() AND u.id=s.user_id AND u.status='active'
		 RETURNING s.user_id, u.platform_role,
		   COALESCE((SELECT m.org_id FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND m.org_id=s.org_id AND m.status='active' AND o.status='active'),
		            (SELECT m.org_id FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.user_id=u.id AND m.status='active' AND o.status='active' ORDER BY m.joined_at LIMIT 1))`,
		auth.HashToken(in.RefreshToken)).Scan(&userID, &role, &orgID)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "登录已过期，请重新登录")
		return
	}
	tp, err := s.issue(r, userID, orgID, role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, tp)
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	var in refreshReq
	if decode(w, r, &in) {
		_, _ = s.DB.Exec(r.Context(), `UPDATE user_sessions SET revoked_at=now() WHERE refresh_hash=$1`, auth.HashToken(in.RefreshToken))
		w.WriteHeader(http.StatusNoContent)
	}
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	var email string
	var name *string
	var totpEnabled bool
	err := s.DB.QueryRow(r.Context(), `SELECT email, display_name, totp_enabled FROM users WHERE id=$1`, c.UserID).Scan(&email, &name, &totpEnabled)
	if err == pgx.ErrNoRows {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	mem, approval := s.userPrefs(r.Context(), c.UserID)
	res := map[string]any{
		"preferences": s.mePrefs(r.Context(), c.UserID, mem, approval), "avatarUrl": s.avatarURLOf(r.Context(), c.UserID),
		"id": c.UserID, "email": email, "displayName": name, "orgId": c.OrgID, "platformRole": c.PlatformRole,
		"totpEnabled": totpEnabled,
		"balance": s.balance(r.Context(), c.UserID), "balanceAmount": amtOf(s.balanceMicro(r.Context(), c.UserID)), "extraCreditsAmount": amtOf(s.balanceMicro(r.Context(), c.UserID)), "currency": s.currencyOf(r.Context()),
	}
	if plan, _, ends, ok := s.planFor(r.Context(), c.UserID, c.OrgID); ok {
		res["plan"], res["planEndsAt"] = plan, ends
	}
	a, _ := s.accountState(r.Context(), c.UserID)
	res["mustChangePassword"] = a.MustChangePassword
	writeJSON(w, http.StatusOK, res)
}
