package config

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestPublicSigningSecretsAreRefused(t *testing.T) {
	t.Setenv("LUNARIS_DATABASE_URL", "postgres://x")
	t.Setenv("LUNARIS_SECRET_KEY", strings.Repeat("0123456789abcdef", 4))
	t.Setenv("LUNARIS_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	for _, s := range []string{
		"short",
		"change-me-to-a-long-random-string-of-32+chars", // 旧版 .env.example
		"dev-secret-dev-secret-dev-secret-123",          // 旧版开发脚本
		"android-dev-secret-android-dev-secret-0123",
		"<随机字符串，至少 32 字符>-<随机字符串，至少 32 字符>",
		strings.Repeat("a", 64),
		strings.Repeat("ab", 32),
	} {
		t.Setenv("LUNARIS_JWT_SECRET", s)
		if _, err := Load(); err == nil || !strings.Contains(err.Error(), "LUNARIS_JWT_SECRET") {
			t.Errorf("%q 应被拒绝，得到 %v", s, err)
		}
	}
}

func TestSigningSecretIsGeneratedOnceAndKept(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("LUNARIS_CONFIG_FILE", file)
	t.Setenv("LUNARIS_DATABASE_URL", "postgres://x")
	t.Setenv("LUNARIS_JWT_SECRET", "")
	t.Setenv("LUNARIS_SECRET_KEY", "")
	first, err := Load()
	if err != nil || !first.SecretsGenerated || len(first.JWTSecret) != 64 {
		t.Fatalf("首次启动应生成密钥：%+v %v", first.SecretsGenerated, err)
	}
	// 还没确认数据库能用之前不落盘：否则自动重启后会把新密钥当成原来的
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatalf("Load 不应写配置文件：%v", err)
	}
	if err := first.Persist(); err != nil {
		t.Fatal(err)
	}
	second, err := Load()
	if err != nil || second.SecretsGenerated || second.JWTSecret != first.JWTSecret || second.SecretKey != first.SecretKey {
		t.Fatalf("再次启动应沿用原来的密钥：%v", err)
	}
	// 安装脚本用 openssl rand -hex 32 生成的值、以及 base64 都要能用
	for _, s := range []string{"9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", "n4bQgYhMfWWaL+qgxVrQFaO/TxsrC4Is0V1sFbDwCgg="} {
		t.Setenv("LUNARIS_JWT_SECRET", s)
		if c, err := Load(); err != nil || c.JWTSecret != s {
			t.Errorf("已有的好密钥应保留：%v", err)
		}
	}
}

// 升级时把太弱的签名密钥删掉、保留加密密钥：可以在已有数据的库上启动，加密密钥不变。
func TestReplacingOnlySigningSecretKeepsEncryptionKey(t *testing.T) {
	key := strings.Repeat("0123456789abcdef", 4)
	t.Setenv("LUNARIS_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv("LUNARIS_DATABASE_URL", "postgres://x")
	t.Setenv("LUNARIS_JWT_SECRET", "")
	t.Setenv("LUNARIS_SECRET_KEY", key)
	c, err := Load()
	if err != nil || c.SecretsGenerated || c.SecretKey != key || len(c.JWTSecret) != 64 {
		t.Fatalf("只应换掉签名密钥：generated=%v len=%d %v", c.SecretsGenerated, len(c.JWTSecret), err)
	}
	if err := c.Persist(); err != nil {
		t.Fatal(err)
	}
	if again, err := Load(); err != nil || again.JWTSecret != c.JWTSecret {
		t.Fatalf("再次启动应沿用：%v", err)
	}
}

func TestSourceURLDefaultsToPublicRepo(t *testing.T) {
	t.Setenv("LUNARIS_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	for in, want := range map[string]string{"": DefaultSourceURL, "javascript:alert(1)": DefaultSourceURL, "https://example.com/fork": "https://example.com/fork"} {
		t.Setenv("LUNARIS_SOURCE_URL", in)
		if c, err := Load(); err != nil || c.SourceURL != want {
			t.Errorf("%q → %q %v", in, c.SourceURL, err)
		}
	}
}

// 示例配置和脚本里不能带可以直接用的密钥。
func TestExamplesShipNoSecret(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	re := regexp.MustCompile(`(?m)LUNARIS_(?:JWT_SECRET|MEDIA_TOKEN)\s*=\s*['"]?([^\s'"#]*)`)
	publicExamples := []string{".env.example", "deploy/docker/.env.example"}
	privateExamples := []string{"infra/edge/backend.env.example", "scripts/start-manual-backend.ps1", "android/dev/start-demo.ps1"}
	for i, f := range append(publicExamples, privateExamples...) {
		b, err := os.ReadFile(filepath.Join(root, f))
		if i >= len(publicExamples) && os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			if v := m[1]; v != "" && !strings.HasPrefix(v, "[guid]") {
				t.Errorf("%s 里带有密钥", f)
			}
		}
	}
}
