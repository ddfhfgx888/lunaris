package httpapi

import (
	"net/http"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 找回密码（邮箱验证码）。与管理员重置（§46，强制改密）并存：这里由用户本人证明邮箱归属后直接设置新密码。

// forgotPassword：POST /auth/password/forgot {email, cfTurnstileToken?}
// 无论邮箱是否存在，响应完全相同（防枚举）；只有账号存在且正常时才真正发出重置验证码。
func (s *Server) forgotPassword(w http.ResponseWriter, r *http.Request) {
	var in emailCodeReq
	if !decode(w, r, &in) {
		return
	}
	if !s.turnstileGate(w, r, in.CfTurnstileToken) {
		return
	}
	s.sendCodeFor(w, r, normEmail(in.Email), "reset")
}

// resetPassword：POST /auth/password/reset {email, code, newPassword}
// 成功后：密码更新、强制改密标记清除、所有登录与 API Key 失效（找回密码往往是因为账号可能被别人用过）；邮箱视为已验证。
// 不自动登录，客户端用新密码重新登录。
func (s *Server) resetPassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email       string `json:"email"`
		Code        string `json:"code"`
		NewPassword string `json:"newPassword"`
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
	// 先校验强度，避免弱密码白白消耗验证码
	if !validNewPassword(in.NewPassword) {
		writeErr(w, http.StatusBadRequest, "auth.weak_password", "新密码至少 8 位（最多 128 位）")
		return
	}
	if err := s.consumeEmailCode(ctx, in.Email, "reset", in.Code); err != nil {
		s.loginFailed(in.Email, ip)
		writeAuthErr(w, err)
		return
	}
	a, ok := s.accountByEmail(ctx, in.Email)
	if !ok || a.status != "active" {
		writeAuthErr(w, errCodeInvalid)
		return
	}
	h, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`UPDATE users SET password_hash=$2, must_change_password=false, password_changed_at=now(),
		   email_verified_at=COALESCE(email_verified_at, now()) WHERE id=$1`, a.id, h); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	revoked, err := revokeLogins(ctx, tx, a.id)
	keys := int64(0)
	if err == nil {
		keys, err = revokeKeys(ctx, tx, a.id)
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.cutUser(a.id, "登录已失效，请重新登录")
	s.auditUser(r, a.id, "user.password_reset_email", "user", a.id, map[string]any{"revokedSessions": revoked, "revokedKeys": keys})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "sessionsRevoked": true, "keysRevoked": keys})
}
