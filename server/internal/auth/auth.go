// Package auth：密码哈希（argon2id）、访问令牌（JWT）、刷新令牌、密钥加解密。
package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/argon2"
)

const AccessTTL = 15 * time.Minute
const RefreshTTL = 30 * 24 * time.Hour
const SupportAccessTTL = 12 * time.Hour

// ---------- 密码 ----------

func HashPassword(pw string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	h := argon2.IDKey([]byte(pw), salt, 2, 32*1024, 2, 32)
	return fmt.Sprintf("argon2id$%s$%s", base64.RawStdEncoding.EncodeToString(salt), base64.RawStdEncoding.EncodeToString(h)), nil
}

func VerifyPassword(pw, enc string) bool {
	p := strings.Split(enc, "$")
	if len(p) != 3 || p[0] != "argon2id" {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(p[1])
	want, err2 := base64.RawStdEncoding.DecodeString(p[2])
	if err1 != nil || err2 != nil {
		return false
	}
	got := argon2.IDKey([]byte(pw), salt, 2, 32*1024, 2, 32)
	return subtle.ConstantTimeCompare(got, want) == 1
}

// ---------- 访问令牌 ----------

type Claims struct {
	UserID       string `json:"uid"`
	OrgID        string `json:"org"`
	PlatformRole string `json:"pr,omitempty"`
	TokenVersion int    `json:"tv,omitempty"` // 与 users.token_version 对应；改密/重置后递增使旧令牌失效
	Kind         string `json:"kind,omitempty"` // 普通用户令牌为空；用于与独立客服令牌严格隔离
	jwt.RegisteredClaims
}

// SupportClaims 是独立客服坐席专用的访问令牌载荷，无法访问普通用户或平台管理员接口。
type SupportClaims struct {
	AgentID      string `json:"aid"`
	Username     string `json:"usr"`
	TokenVersion int    `json:"tv"`
	Kind         string `json:"kind"` // 固定为 "support_agent"
	jwt.RegisteredClaims
}

type Signer struct{ secret []byte }

func NewSigner(secret []byte) *Signer { return &Signer{secret} }

func (s *Signer) Sign(c Claims) (string, error) {
	now := time.Now()
	c.Kind = ""
	c.IssuedAt = jwt.NewNumericDate(now)
	c.ExpiresAt = jwt.NewNumericDate(now.Add(AccessTTL))
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(s.secret)
}

func (s *Signer) Parse(tok string) (*Claims, error) {
	var c Claims
	t, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !t.Valid || c.Kind != "" || c.UserID == "" {
		return nil, errors.New("invalid token")
	}
	return &c, nil
}

func (s *Signer) SignSupport(c SupportClaims) (string, error) {
	now := time.Now()
	c.Kind = "support_agent"
	c.IssuedAt = jwt.NewNumericDate(now)
	c.ExpiresAt = jwt.NewNumericDate(now.Add(SupportAccessTTL))
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(s.secret)
}

func (s *Signer) ParseSupport(tok string) (*SupportClaims, error) {
	var c SupportClaims
	t, err := jwt.ParseWithClaims(tok, &c, func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{"HS256"}))
	if err != nil || !t.Valid || c.Kind != "support_agent" || c.AgentID == "" {
		return nil, errors.New("invalid support token")
	}
	return &c, nil
}

// ---------- 刷新令牌 ----------

// NewRefreshToken 返回明文令牌与用于入库的哈希。
func NewRefreshToken() (plain, hash string) {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	plain = base64.RawURLEncoding.EncodeToString(b)
	return plain, HashToken(plain)
}

func HashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// ---------- 渠道密钥加密（AES-256-GCM）----------

type Vault struct {
	aead   cipher.AEAD
	macKey []byte // 由主密钥派生，只用于 MAC（验证码等短秘密的入库哈希），与加密密钥分离
}

// NewVault 的 key 为 64 位十六进制（32 字节）。
func NewVault(hexKey string) (*Vault, error) {
	k, err := hex.DecodeString(hexKey)
	if err != nil || len(k) != 32 {
		return nil, errors.New("LUNARIS_SECRET_KEY 必须是 64 位十六进制（32 字节）")
	}
	blk, _ := aes.NewCipher(k)
	g, _ := cipher.NewGCM(blk)
	m := hmac.New(sha256.New, k)
	m.Write([]byte("lunaris/mac/v1"))
	return &Vault{aead: g, macKey: m.Sum(nil)}, nil
}

// MAC 返回 HMAC-SHA256(派生密钥, msg) 的十六进制。用于 6 位验证码这类低熵秘密的入库：
// 数据库泄露时没有主密钥也无法离线穷举。
func (v *Vault) MAC(msg string) string {
	m := hmac.New(sha256.New, v.macKey)
	m.Write([]byte(msg))
	return hex.EncodeToString(m.Sum(nil))
}

func (v *Vault) Seal(plain string) []byte {
	n := make([]byte, v.aead.NonceSize())
	_, _ = rand.Read(n)
	return v.aead.Seal(n, n, []byte(plain), nil)
}

func (v *Vault) Open(enc []byte) (string, error) {
	ns := v.aead.NonceSize()
	if len(enc) < ns {
		return "", errors.New("密文过短")
	}
	p, err := v.aead.Open(nil, enc[:ns], enc[ns:], nil)
	return string(p), err
}
