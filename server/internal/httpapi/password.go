package httpapi

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 密码规则沿用注册（至少 8 位），另加上限避免超长输入拖慢哈希。
const (
	minPasswordLen = 8
	maxPasswordLen = 128
	pwAttemptsUser = 5  // 同一用户每分钟改密尝试次数
	pwAttemptsIP   = 20 // 同一 IP 每分钟（多人可能共用出口，放宽些）
)

func validNewPassword(p string) bool {
	n := utf8.RuneCountInString(p)
	return len(p) >= minPasswordLen && n <= maxPasswordLen
}

// passwordChangeAllowed：强制改密状态下仍允许访问的接口（登出、刷新在鉴权分组之外）。
func passwordChangeAllowed(r *http.Request) bool {
	p := strings.TrimSuffix(r.URL.Path, "/")
	return (r.Method == http.MethodPost && strings.HasSuffix(p, "/me/password")) ||
		(r.Method == http.MethodGet && strings.HasSuffix(p, "/me"))
}

func clientIP(r *http.Request) string {
	h, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return h
}

// changePassword：POST /me/password {oldPassword,newPassword}
// 成功后所有会话（含当前）的刷新令牌作废、旧访问令牌失效，并返回新令牌对给当前设备。
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OldPassword string `json:"oldPassword"`
		NewPassword string `json:"newPassword"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	okU, wait := s.limiter.allow("pw:u:"+c.UserID, pwAttemptsUser)
	okI, waitI := s.limiter.allow("pw:ip:"+clientIP(r), pwAttemptsIP)
	if !okU || !okI {
		if waitI > wait {
			wait = waitI
		}
		w.Header().Set("Retry-After", strconv.Itoa(wait))
		writeErr(w, http.StatusTooManyRequests, "auth.rate_limited", "尝试次数过多，请稍后再试")
		return
	}
	if in.NewPassword == "" {
		writeErr(w, http.StatusBadRequest, "auth.invalid_input", "请填写旧密码和新密码")
		return
	}
	if !validNewPassword(in.NewPassword) {
		writeErr(w, http.StatusBadRequest, "auth.weak_password", "新密码至少 8 位（最多 128 位）")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var hash, role string
	err = tx.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1 FOR UPDATE`, c.UserID).Scan(&hash)
	if err != nil {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "账号不存在")
		return
	}
	// 没有密码的账号（只用 Google / 验证码登录）首次设置密码时不需要旧密码
	if hash != "" && in.OldPassword == "" {
		writeErr(w, http.StatusBadRequest, "auth.invalid_input", "请填写旧密码和新密码")
		return
	}
	if hash != "" && !auth.VerifyPassword(in.OldPassword, hash) {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_password", "旧密码不正确")
		return
	}
	if hash != "" && in.NewPassword == in.OldPassword {
		writeErr(w, http.StatusBadRequest, "auth.same_password", "新密码不能与旧密码相同")
		return
	}
	nh, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.QueryRow(ctx,
		`UPDATE users SET password_hash=$2, must_change_password=false, token_version=token_version+1, password_changed_at=now()
		 WHERE id=$1 RETURNING platform_role`, c.UserID, nh).Scan(&role); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tag, err := tx.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND revoked_at IS NULL`, c.UserID)
	if err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "user.password_change", "user", c.UserID, map[string]any{"revokedSessions": tag.RowsAffected()})
	tp, err := s.issue(r, c.UserID, c.OrgID, role)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "密码已修改，但签发新登录失败，请重新登录")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": tp.AccessToken, "refreshToken": tp.RefreshToken, "expiresIn": tp.ExpiresIn,
		"mustChangePassword": false, "otherSessionsRevoked": true,
	})
}

const tempPwAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnpqrstuvwxyz23456789"

func genTempPassword(n int) (string, error) {
	out := make([]byte, n)
	max := big.NewInt(int64(len(tempPwAlphabet)))
	for i := range out {
		x, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		out[i] = tempPwAlphabet[x.Int64()]
	}
	return string(out), nil
}

// resetUserPassword：POST /platform/users/{id}/reset-password，可选 body {password}。
// 临时密码只在本次响应里返回；用户须在下次登录后立刻改密。
func (s *Server) resetUserPassword(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	if id == claimsOf(r).UserID {
		writeErr(w, http.StatusBadRequest, "user.reset_self", "不能重置自己的密码，请使用“修改密码”")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if r.ContentLength != 0 {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<16)
		if err := jsonDecodeOptional(r.Body, &in); err != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
			return
		}
	}
	generated := in.Password == ""
	pw := in.Password
	if generated {
		var err error
		if pw, err = genTempPassword(16); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	} else if !validNewPassword(pw) {
		writeErr(w, http.StatusBadRequest, "auth.weak_password", "密码至少 8 位（最多 128 位）")
		return
	}
	h, err := auth.HashPassword(pw)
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
	tag, err := tx.Exec(ctx,
		`UPDATE users SET password_hash=$2, must_change_password=true, password_changed_at=now() WHERE id=$1`, id, h)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	revoked, err := revokeLogins(ctx, tx, id)
	keys := int64(0)
	if err == nil {
		keys, err = revokeKeys(ctx, tx, id)
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.cutUser(id, "登录已失效，请重新登录")
	s.audit(r, "user.password_reset", "user", id, map[string]any{"generated": generated, "revokedSessions": revoked, "revokedKeys": keys})
	res := map[string]any{"mustChangePassword": true, "revoked": revoked, "revokedKeys": keys, "generated": generated}
	if generated {
		res["password"] = pw
	}
	writeJSON(w, http.StatusOK, res)
}

func jsonDecodeOptional(rd io.Reader, v any) error {
	err := json.NewDecoder(rd).Decode(v)
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}
