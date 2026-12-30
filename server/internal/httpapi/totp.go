package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

const totpPeriod = 30

var totpBase32 = base32.StdEncoding.WithPadding(base32.NoPadding)

func generateTOTPSecret() (string, error) {
	raw := make([]byte, 20)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return totpBase32.EncodeToString(raw), nil
}

func totpCodeAt(secret string, at time.Time) (string, error) {
	clean := strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(secret), " ", ""))
	key, err := totpBase32.DecodeString(clean)
	if err != nil || len(key) < 10 {
		return "", fmt.Errorf("invalid totp secret")
	}
	step := uint64(at.Unix() / totpPeriod)
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], step)
	mac := hmac.New(sha1.New, key)
	mac.Write(buf[:])
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	code := (uint32(sum[off]&0x7f)<<24 |
		uint32(sum[off+1])<<16 |
		uint32(sum[off+2])<<8 |
		uint32(sum[off+3])) % 1000000
	return fmt.Sprintf("%06d", code), nil
}

func verifyTOTPCode(secret, code string, now time.Time) bool {
	c := strings.TrimSpace(strings.ReplaceAll(code, " ", ""))
	c = strings.ReplaceAll(c, "-", "")
	if len(c) != 6 {
		return false
	}
	for _, d := range []time.Duration{-totpPeriod * time.Second, 0, totpPeriod * time.Second} {
		want, err := totpCodeAt(secret, now.Add(d))
		if err == nil && subtle.ConstantTimeCompare([]byte(want), []byte(c)) == 1 {
			return true
		}
	}
	return false
}

func buildTOTPURI(issuer, account, secret string) string {
	iss := strings.TrimSpace(issuer)
	if iss == "" {
		iss = "Lunaris"
	}
	label := url.PathEscape(iss + ":" + strings.TrimSpace(account))
	q := url.Values{}
	q.Set("secret", secret)
	q.Set("issuer", iss)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	return "otpauth://totp/" + label + "?" + q.Encode()
}

func normalizeBackupCode(code string) string {
	c := strings.ToUpper(strings.TrimSpace(code))
	c = strings.ReplaceAll(c, "-", "")
	c = strings.ReplaceAll(c, " ", "")
	return c
}

func hashBackupCode(code string) string {
	sum := sha256.Sum256([]byte("lunaris-2fa-backup:" + normalizeBackupCode(code)))
	return hex.EncodeToString(sum[:])
}

func generateBackupCodes(n int) ([]string, []string, error) {
	if n <= 0 {
		n = 8
	}
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	plain := make([]string, 0, n)
	hashes := make([]string, 0, n)
	buf := make([]byte, 8)
	for i := 0; i < n; i++ {
		if _, err := rand.Read(buf); err != nil {
			return nil, nil, err
		}
		var sb strings.Builder
		for j, b := range buf {
			if j == 4 {
				sb.WriteByte('-')
			}
			sb.WriteByte(alphabet[int(b)%len(alphabet)])
		}
		code := sb.String()
		plain = append(plain, code)
		hashes = append(hashes, hashBackupCode(code))
	}
	return plain, hashes, nil
}

// verifyUserTOTP checks either a 6-digit TOTP code or a single-use backup code (consuming it on match).
func (s *Server) verifyUserTOTP(ctx context.Context, userID, secretEnc string, backupHashes []string, input string) bool {
	code := strings.TrimSpace(input)
	if code == "" {
		return false
	}
	if secret, ok := s.unseal(secretEnc); ok && verifyTOTPCode(secret, code, time.Now()) {
		return true
	}
	wantHash := hashBackupCode(code)
	for _, h := range backupHashes {
		if subtle.ConstantTimeCompare([]byte(h), []byte(wantHash)) == 1 {
			// 原子删除并确认确实消耗了 1 条备用码，防止并发登录重放
			tag, err := s.DB.Exec(ctx,
				`UPDATE users SET totp_backup_hashes = array_remove(totp_backup_hashes, $2) WHERE id=$1 AND $2 = ANY(totp_backup_hashes)`,
				userID, wantHash)
			return err == nil && tag.RowsAffected() > 0
		}
	}
	return false
}

// get2FAStatus: GET /me/2fa
func (s *Server) get2FAStatus(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	var enabled bool
	var hashes []string
	if err := s.DB.QueryRow(r.Context(), `SELECT totp_enabled, totp_backup_hashes FROM users WHERE id=$1`, c.UserID).Scan(&enabled, &hashes); err != nil {
		writeErr(w, http.StatusNotFound, "auth.not_found", "账号不存在")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":              enabled,
		"backupCodesRemaining": len(hashes),
	})
}

// setup2FA: POST /me/2fa/setup -> creates a pending encrypted secret (does not enable until verified)
func (s *Server) setup2FA(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	var email string
	var enabled bool
	if err := s.DB.QueryRow(ctx, `SELECT email, totp_enabled FROM users WHERE id=$1`, c.UserID).Scan(&email, &enabled); err != nil {
		writeErr(w, http.StatusNotFound, "auth.not_found", "账号不存在")
		return
	}
	if enabled {
		writeErr(w, http.StatusConflict, "auth.2fa_already_enabled", "两步验证已开启，请先关闭后再重新绑定")
		return
	}
	secret, err := generateTOTPSecret()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "生成密钥失败")
		return
	}
	enc := s.seal(secret)
	if _, err := s.DB.Exec(ctx, `UPDATE users SET totp_secret_enc=$2, totp_enabled=false WHERE id=$1`, c.UserID, enc); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存配置失败")
		return
	}
	issuer := s.brandName(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"secret": secret,
		"issuer": issuer,
		"uri":    buildTOTPURI(issuer, email, secret),
	})
}

// enable2FA: POST /me/2fa/enable {code}
func (s *Server) enable2FA(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	var in struct {
		Code string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	var secretEnc string
	var enabled bool
	if err := s.DB.QueryRow(ctx, `SELECT totp_secret_enc, totp_enabled FROM users WHERE id=$1`, c.UserID).Scan(&secretEnc, &enabled); err != nil {
		writeErr(w, http.StatusNotFound, "auth.not_found", "账号不存在")
		return
	}
	if enabled {
		writeErr(w, http.StatusConflict, "auth.2fa_already_enabled", "两步验证已开启")
		return
	}
	secret, ok := s.unseal(secretEnc)
	if !ok || secret == "" {
		writeErr(w, http.StatusBadRequest, "auth.2fa_not_setup", "请先生成两步验证密钥")
		return
	}
	if !verifyTOTPCode(secret, in.Code, time.Now()) {
		writeErr(w, http.StatusBadRequest, "auth.totp_invalid", "验证码不正确或已过期，请核对手机时间后重试")
		return
	}
	plain, hashes, err := generateBackupCodes(8)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "生成恢复码失败")
		return
	}
	if _, err := s.DB.Exec(ctx, `UPDATE users SET totp_enabled=true, totp_backup_hashes=$2 WHERE id=$1`, c.UserID, hashes); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "启用两步验证失败")
		return
	}
	s.auditUser(r, c.UserID, "user.2fa_enable", "user", c.UserID, nil)
	s.accountNotice(ctx, c.UserID, "user.2fa_enable")
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled":              true,
		"backupCodes":          plain,
		"backupCodesRemaining": len(hashes),
	})
}

// disable2FA: POST /me/2fa/disable {password?, code?}
func (s *Server) disable2FA(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	var in struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	if !decode(w, r, &in) {
		return
	}
	var pwHash, secretEnc string
	var enabled bool
	var hashes []string
	if err := s.DB.QueryRow(ctx, `SELECT password_hash, totp_secret_enc, totp_enabled, totp_backup_hashes FROM users WHERE id=$1`, c.UserID).Scan(&pwHash, &secretEnc, &enabled, &hashes); err != nil {
		writeErr(w, http.StatusNotFound, "auth.not_found", "账号不存在")
		return
	}
	if !enabled {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "backupCodesRemaining": 0})
		return
	}
	verified := false
	if strings.TrimSpace(in.Code) != "" && s.verifyUserTOTP(ctx, c.UserID, secretEnc, hashes, in.Code) {
		verified = true
	}
	if !verified && in.Password != "" && pwHash != "" && auth.VerifyPassword(in.Password, pwHash) {
		verified = true
	}
	if !verified {
		writeErr(w, http.StatusBadRequest, "auth.totp_invalid", "请提供正确的当前验证码、恢复码或登录密码以关闭两步验证")
		return
	}
	if _, err := s.DB.Exec(ctx, `UPDATE users SET totp_enabled=false, totp_secret_enc='', totp_backup_hashes='{}' WHERE id=$1`, c.UserID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "关闭两步验证失败")
		return
	}
	s.auditUser(r, c.UserID, "user.2fa_disable", "user", c.UserID, nil)
	s.accountNotice(ctx, c.UserID, "user.2fa_disable")
	writeJSON(w, http.StatusOK, map[string]any{"enabled": false, "backupCodesRemaining": 0})
}
