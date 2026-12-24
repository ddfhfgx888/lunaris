// Package config 从环境变量读取运行配置。
package config

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
)

type Config struct {
	Addr            string // 监听地址
	DatabaseURL     string // PostgreSQL 连接串；为空时进入初始化向导
	JWTSecret       string // 访问令牌签名密钥
	SecretKey       string // 渠道密钥加密主密钥，64 位十六进制
	Version         string
	AllowPrivateNet bool // LUNARIS_ALLOW_PRIVATE_NET=1：允许渠道、MCP 等连接内网地址（默认拒绝，见 docs/SETUP.md）
	// ConfigFile：本地配置文件位置；SecretsGenerated：本次启动新生成了加密密钥（已有用户数据的库上不能这样启动）
	ConfigFile       string
	SecretsGenerated bool
	WebDir           string // 非空时由本进程提供网页（/app/）
	SourceURL        string // LUNARIS_SOURCE_URL：本站所用版本的源代码地址；没填时是本项目的公开仓库
	pending          *File  // 本次生成、还没落盘的密钥
}

// DefaultSourceURL 对应没有改过的发行版；改过代码并对外提供服务的人要用 LUNARIS_SOURCE_URL 换成自己的地址。
const DefaultSourceURL = "https://github.com/ddfhfgx888/lunaris"

// Persist 把本次生成的密钥写进配置文件。要在确认数据库可以用它们之后、开始服务之前调用：
// 提前写下来的话，被拒绝的启动在自动重启后会把新密钥当成原来的，从此解不开已保存的渠道密钥。
func (c Config) Persist() error {
	if c.pending == nil {
		return nil
	}
	if err := c.pending.Save(c.ConfigFile); err != nil {
		return fmt.Errorf("缺少 LUNARIS_JWT_SECRET / LUNARIS_SECRET_KEY，且无法写入配置文件 %s：%w", c.ConfigFile, err)
	}
	return nil
}

// httpURL 只接受 http(s) 地址，其他内容当作没填。
func httpURL(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://") {
		return s
	}
	return ""
}

func Load() (Config, error) {
	c := Config{
		Addr:            getenv("LUNARIS_ADDR", "127.0.0.1:8080"),
		DatabaseURL:     os.Getenv("LUNARIS_DATABASE_URL"),
		JWTSecret:       os.Getenv("LUNARIS_JWT_SECRET"),
		SecretKey:       os.Getenv("LUNARIS_SECRET_KEY"),
		Version:         getenv("LUNARIS_VERSION", "dev"),
		AllowPrivateNet: os.Getenv("LUNARIS_ALLOW_PRIVATE_NET") == "1",
		ConfigFile:      Path(),
		WebDir:          os.Getenv("LUNARIS_WEB_DIR"),
		SourceURL:       cmpOr(httpURL(os.Getenv("LUNARIS_SOURCE_URL")), DefaultSourceURL),
	}
	f, err := ReadFile(c.ConfigFile)
	if err != nil {
		return c, err
	}
	c.DatabaseURL = cmpOr(c.DatabaseURL, f.DatabaseURL)
	c.JWTSecret = cmpOr(c.JWTSecret, f.JWTSecret)
	c.SecretKey = cmpOr(c.SecretKey, f.SecretKey)
	if c.DatabaseURL != "" && (c.JWTSecret == "" || c.SecretKey == "") {
		// 只缺签名密钥时可以放心换新的：所有人自动重新取得令牌。缺加密密钥则要看库里有没有数据
		c.SecretsGenerated = c.SecretKey == ""
		f.JWTSecret, f.SecretKey = c.JWTSecret, c.SecretKey
		f.EnsureSecrets()
		c.JWTSecret, c.SecretKey, c.pending = f.JWTSecret, f.SecretKey, &f
	}
	if c.DatabaseURL != "" {
		if err := checkJWTSecret(c.JWTSecret); err != nil {
			return c, err
		}
	}
	return c, nil
}

// checkJWTSecret 拒绝太短、照抄示例或明显不随机的签名密钥：知道密钥的人可以伪造任何人的登录令牌。
func checkJWTSecret(s string) error {
	const fix = "请删除这一项（下次启动会自动生成），或换成随机值：openssl rand -hex 32。不要改动 LUNARIS_SECRET_KEY。更换后所有人会自动重新取得令牌，数据不受影响"
	if len(s) < 32 {
		return errors.New("LUNARIS_JWT_SECRET 太短，至少需要 32 个字符。" + fix)
	}
	low := strings.ToLower(s)
	chars := map[rune]bool{}
	for _, r := range low {
		chars[r] = true
	}
	// 曾经写在示例和开发脚本里的公开值、文档里的占位文字，以及 aaaa… / abab… 这类重复字符
	public := []string{"change-me", "changeme", "dev-secret", "随机字符串", "your-secret", "your_secret"}
	if len(chars) < 8 || slices.ContainsFunc(public, func(p string) bool { return strings.Contains(low, p) }) {
		return errors.New("LUNARIS_JWT_SECRET 是示例值或太容易猜到，任何人都能用它伪造登录。" + fix)
	}
	return nil
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
