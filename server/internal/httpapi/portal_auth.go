package httpapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 企业内部统一门户鉴权（/api/v1/portal/*）：
//   - 将面向用户的 AI 服务系统（/app/）与企业内部管理系统（/app/admin、/app/support-desk）彻底分离
//   - 平台管理员（admin）、运营专员（ops）与客服坐席（support_agents）统一从此入口登录
//   - 平台管理员一次登录自动签发管理令牌 + 关联客服工作台令牌，在同一门户内无缝切换「管理后台」与「客服工作台」
//   - 普通用户（platform_role 为空或 user）无法登录企业内部门户

// ensureLinkedSupportAgent 为平台管理员自动维护一个关联的客服坐席身份（拥有全部客服权限），
// 让管理员在同一企业内部门户内无需二次登录即可直接进入客服工作台处理工单。
func (s *Server) ensureLinkedSupportAgent(ctx context.Context, userID, email, displayName string) (*supportAgentInfo, string, error) {
	short := strings.ReplaceAll(userID, "-", "")
	if len(short) > 12 {
		short = short[:12]
	}
	uname := "adm-" + strings.ToLower(short)
	dn := strings.TrimSpace(displayName)
	if dn == "" {
		dn = strings.Split(email, "@")[0]
	}
	if dn == "" {
		dn = "Admin"
	}
	dn = trunc(dn, 40)
	perms := allSupportPermKeys()
	note := "portal-admin:" + userID

	a := &supportAgentInfo{}
	err := s.DB.QueryRow(ctx, `
		SELECT id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at,
		       status, online, max_concurrent, permissions, token_version, note, last_login_at, last_seen_at, created_at
		FROM support_agents WHERE lower(username)=$1 OR note=$2 LIMIT 1`, uname, note).Scan(
		&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt,
		&a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.TokenVersion, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt)
	if err != nil {
		// 首次为该管理员自动创建关联坐席（使用随机不可预测的强密码哈希，仅通过管理员门户令牌签发）
		randHash, herr := auth.HashPassword("Adm!" + randToken(24))
		if herr != nil {
			return nil, "", herr
		}
		err = s.DB.QueryRow(ctx, `
			INSERT INTO support_agents (username, display_name, password_hash, status, online, max_concurrent, permissions, note, created_by)
			VALUES ($1,$2,$3,'active',true,50,$4,$5,$6::uuid)
			ON CONFLICT (username) DO UPDATE
			  SET display_name=EXCLUDED.display_name, status='active', permissions=EXCLUDED.permissions, note=EXCLUDED.note
			RETURNING id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at,
			          status, online, max_concurrent, permissions, token_version, note, last_login_at, last_seen_at, created_at`,
			uname, dn, randHash, perms, note, userID).Scan(
			&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt,
			&a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.TokenVersion, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt)
		if err != nil {
			return nil, "", err
		}
	} else {
		// 同步最新全量权限并确保处于 active 状态
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_agents
			SET status='active', permissions=$2, online=true, last_login_at=now(), last_seen_at=now()
			WHERE id=$1::uuid`, a.ID, perms)
		a.Status = "active"
		a.Online = true
		a.Permissions = perms
	}
	tok, err := s.Signer.SignSupport(auth.SupportClaims{
		AgentID:      a.ID,
		Username:     a.Username,
		TokenVersion: a.TokenVersion,
	})
	if err != nil {
		return nil, "", err
	}
	return a, tok, nil
}

func (s *Server) portalLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ip := clientIP(r)
	if ok, _ := s.limiter.allow("portal_login:"+ip, 25); !ok {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "尝试次数过多，请稍后再试")
		return
	}
	var in struct {
		Account  string `json:"account"`
		Password string `json:"password"`
		TotpCode string `json:"totpCode"`
	}
	if !decode(w, r, &in) {
		return
	}
	acct := strings.ToLower(strings.TrimSpace(in.Account))
	if acct == "" || in.Password == "" {
		writeErr(w, http.StatusBadRequest, "portal.invalid_input", "请输入企业内部账号与密码")
		return
	}
	if s.loginLocked(acct, ip) {
		errLoginLocked.write(w)
		return
	}

	// 1. 优先匹配平台管理员 / 运营专员账号（users.platform_role IN ('admin', 'ops')）
	var id, email, displayName, hash, status, role, orgID, totpSecretEnc string
	var totpEnabled bool
	var totpBackupHashes []string
	err := s.DB.QueryRow(ctx,
		`SELECT u.id, u.email, COALESCE(u.display_name,''), u.password_hash, u.status, u.platform_role,
		        `+orgPick+`, u.totp_enabled, u.totp_secret_enc, u.totp_backup_hashes
		 FROM users u WHERE lower(u.email)=$1 AND u.platform_role IN ('admin','ops')`, acct).Scan(
		&id, &email, &displayName, &hash, &status, &role, &orgID, &totpEnabled, &totpSecretEnc, &totpBackupHashes)
	if err == nil {
		if !auth.VerifyPassword(in.Password, hash) {
			s.loginFailed(acct, ip)
			writeErr(w, http.StatusUnauthorized, "portal.invalid_credentials", "企业内部账号或密码不正确，或该账号无后台/客服权限")
			return
		}
		if status != "active" {
			writeErr(w, http.StatusForbidden, "auth."+status, "该企业账号已被停用或待审核")
			return
		}
		if totpEnabled {
			if strings.TrimSpace(in.TotpCode) == "" {
				writeErr(w, http.StatusUnauthorized, "auth.totp_required", "该账号已启用两步验证，请输入 6 位动态验证码或备用恢复码")
				return
			}
			if !s.verifyUserTOTP(ctx, id, totpSecretEnc, totpBackupHashes, in.TotpCode) {
				s.loginFailed(acct, ip)
				writeErr(w, http.StatusUnauthorized, "auth.totp_invalid", "两步验证码或恢复码无效，请重试")
				return
			}
		}
		tp, err := s.issue(r, id, orgID, role)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		resp := map[string]any{
			"role":        role,
			"account":     email,
			"displayName": displayName,
			"adminTokens": tp,
		}
		if role == "admin" {
			if agent, stok, aerr := s.ensureLinkedSupportAgent(ctx, id, email, displayName); aerr == nil && stok != "" {
				cfg := s.supportCfg(ctx)
				resp["supportToken"] = stok
				resp["agent"] = agent.json()
				resp["catalog"] = supportPermissionCatalog
				resp["caps"] = map[string]any{
					"maxCreditAdjust":       cfg.AgentMaxCreditAdjust,
					"maxPlanDays":           cfg.AgentMaxPlanDays,
					"avatarRequireApproval": cfg.AvatarRequireApproval,
				}
			}
		}
		s.auditUser(r, id, "portal.login", "user", id, map[string]any{"role": role})
		writeJSON(w, http.StatusOK, resp)
		return
	}

	// 2. 匹配客服坐席账号（support_agents）
	a := &supportAgentInfo{}
	var aHash string
	err = s.DB.QueryRow(ctx, `
		SELECT id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at,
		       password_hash, status, online, max_concurrent, permissions, token_version, note, last_login_at, last_seen_at, created_at
		FROM support_agents WHERE lower(username)=$1`, acct).Scan(
		&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt,
		&aHash, &a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.TokenVersion, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt)
	if err != nil || !auth.VerifyPassword(in.Password, aHash) {
		s.loginFailed(acct, ip)
		writeErr(w, http.StatusUnauthorized, "portal.invalid_credentials", "企业内部账号或密码不正确，或该账号无后台/客服权限")
		return
	}
	if a.Status != "active" {
		writeErr(w, http.StatusForbidden, "support.disabled", "该客服账号已被停用，请联系平台管理员")
		return
	}
	tok, err := s.Signer.SignSupport(auth.SupportClaims{
		AgentID:      a.ID,
		Username:     a.Username,
		TokenVersion: a.TokenVersion,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "签发登录令牌失败")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_agents SET online=true, last_login_at=now(), last_seen_at=now() WHERE id=$1::uuid`, a.ID)
	a.Online = true
	cfg := s.supportCfg(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"role":         "support",
		"account":      a.Username,
		"displayName":  a.DisplayName,
		"supportToken": tok,
		"agent":        a.json(),
		"catalog":      supportPermissionCatalog,
		"caps": map[string]any{
			"maxCreditAdjust":       cfg.AgentMaxCreditAdjust,
			"maxPlanDays":           cfg.AgentMaxPlanDays,
			"avatarRequireApproval": cfg.AvatarRequireApproval,
		},
	})
}

// portalSupportToken 允许已登录企业门户的平台管理员按需换取关联客服工作台令牌（如首次初始化向导完成后直接切入客服工作台）。
func (s *Server) portalSupportToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c := claimsOf(r)
	if c.PlatformRole != "admin" {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "仅平台管理员可切换至全权限客服工作台")
		return
	}
	var email, displayName string
	if err := s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,'') FROM users WHERE id=$1`, c.UserID).Scan(&email, &displayName); err != nil {
		writeErr(w, http.StatusUnauthorized, "auth.unauthorized", "请重新登录")
		return
	}
	agent, tok, err := s.ensureLinkedSupportAgent(ctx, c.UserID, email, displayName)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "签发客服令牌失败")
		return
	}
	cfg := s.supportCfg(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": tok,
		"agent":       agent.json(),
		"catalog":     supportPermissionCatalog,
		"caps": map[string]any{
			"maxCreditAdjust":       cfg.AgentMaxCreditAdjust,
			"maxPlanDays":           cfg.AgentMaxPlanDays,
			"avatarRequireApproval": cfg.AvatarRequireApproval,
		},
	})
}
