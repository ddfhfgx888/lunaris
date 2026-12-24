package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// File 是初始化向导 / 自动生成密钥写入的本地配置（含密钥，权限 0600，不入库不入 git）。环境变量优先于它。
type File struct {
	DatabaseURL string `json:"databaseUrl,omitempty"`
	JWTSecret   string `json:"jwtSecret,omitempty"`
	SecretKey   string `json:"secretKey,omitempty"`
}

// Path 返回配置文件位置：LUNARIS_CONFIG_FILE，默认 ./data/config.json。
func Path() string { return getenv("LUNARIS_CONFIG_FILE", filepath.Join("data", "config.json")) }

// ReadFile 读取配置文件；不存在时返回空配置。
func ReadFile(path string) (File, error) {
	var f File
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	if err := json.Unmarshal(b, &f); err != nil {
		return f, fmt.Errorf("配置文件 %s 格式错误：%w", path, err)
	}
	return f, nil
}

// Save 原子写入配置文件。
func (f File) Save(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// EnsureSecrets 补齐缺失的密钥（各 32 字节随机数的十六进制）；返回是否生成了新的。
func (f *File) EnsureSecrets() bool {
	generated := false
	for _, p := range []*string{&f.JWTSecret, &f.SecretKey} {
		if *p == "" {
			b := make([]byte, 32)
			if _, err := rand.Read(b); err != nil {
				panic(err)
			}
			*p, generated = hex.EncodeToString(b), true
		}
	}
	return generated
}
