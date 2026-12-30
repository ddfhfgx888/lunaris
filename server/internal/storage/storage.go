// Package storage provides a pluggable object storage abstraction supporting local disk
// and S3-compatible providers (Amazon S3, Cloudflare R2, Aliyun OSS, Tencent COS, MinIO,
// Backblaze B2, and custom S3v4 endpoints) with optional local-disk fallback reads.
package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ProviderLocal        = "local"
	ProviderAWSS3        = "aws_s3"
	ProviderCloudflareR2 = "cloudflare_r2"
	ProviderAliyunOSS    = "aliyun_oss"
	ProviderTencentCOS   = "tencent_cos"
	ProviderMinIO        = "minio"
	ProviderBackblazeB2  = "b2"
	ProviderS3Custom     = "s3_custom"
)

var ErrNotFound = errors.New("storage: object not found")

// Config holds normalized configuration for local or S3-compatible object storage.
type Config struct {
	Provider          string `json:"provider"`
	Bucket            string `json:"bucket,omitempty"`
	Region            string `json:"region,omitempty"`
	Endpoint          string `json:"endpoint,omitempty"`
	AccountID         string `json:"accountId,omitempty"` // Cloudflare R2 account ID (auto-builds endpoint)
	AccessKeyID       string `json:"accessKeyId,omitempty"`
	SecretAccessKey   string `json:"secretAccessKey,omitempty"`
	Prefix            string `json:"prefix,omitempty"`
	PublicBaseURL     string `json:"publicBaseUrl,omitempty"`
	ForcePathStyle    bool   `json:"forcePathStyle"`
	PresignRedirect   bool   `json:"presignRedirect"`
	PresignTTLSeconds int    `json:"presignTtlSeconds,omitempty"`
	LocalFallback     bool   `json:"localFallback"`
	AllowPrivateNet   bool   `json:"-"`
}

// ObjectMeta describes a stored object.
type ObjectMeta struct {
	Size        int64
	ContentType string
	ETag        string
	ModTime     time.Time
}

// Store is the storage backend contract.
type Store interface {
	Kind() string
	Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error
	PutBytes(ctx context.Context, key string, data []byte, contentType string) error
	Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error)
	GetRange(ctx context.Context, key, rangeHeader string) (body io.ReadCloser, meta ObjectMeta, status int, contentRange string, err error)
	Head(ctx context.Context, key string) (ObjectMeta, error)
	Delete(ctx context.Context, key string) error
	DeletePrefix(ctx context.Context, prefix string) error
	PresignGet(key string, ttl time.Duration) (string, error)
	Test(ctx context.Context) (time.Duration, error)
}

// ValidProvider reports whether p is a supported storage provider identifier.
func ValidProvider(p string) bool {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case "", ProviderLocal, ProviderAWSS3, ProviderCloudflareR2, ProviderAliyunOSS, ProviderTencentCOS, ProviderMinIO, ProviderBackblazeB2, ProviderS3Custom:
		return true
	default:
		return false
	}
}

// Normalize applies provider-specific defaults and validates required fields for S3 providers.
func (c Config) Normalize() (Config, error) {
	out := c
	out.Provider = strings.ToLower(strings.TrimSpace(out.Provider))
	if out.Provider == "" {
		out.Provider = ProviderLocal
	}
	if !ValidProvider(out.Provider) {
		return out, fmt.Errorf("不支持的存储类型: %s", out.Provider)
	}
	out.Bucket = strings.TrimSpace(out.Bucket)
	out.Region = strings.TrimSpace(out.Region)
	out.Endpoint = strings.TrimRight(strings.TrimSpace(out.Endpoint), "/")
	out.AccountID = strings.TrimSpace(out.AccountID)
	out.AccessKeyID = strings.TrimSpace(out.AccessKeyID)
	out.SecretAccessKey = strings.TrimSpace(out.SecretAccessKey)
	out.Prefix = strings.Trim(strings.TrimSpace(out.Prefix), "/")
	out.PublicBaseURL = strings.TrimRight(strings.TrimSpace(out.PublicBaseURL), "/")
	if out.PresignTTLSeconds <= 0 {
		out.PresignTTLSeconds = 900
	}
	if out.PresignTTLSeconds > 86400 {
		out.PresignTTLSeconds = 86400
	}
	if out.Provider == ProviderLocal {
		return out, nil
	}

	switch out.Provider {
	case ProviderCloudflareR2:
		if out.Region == "" {
			out.Region = "auto"
		}
		if out.Endpoint == "" && out.AccountID != "" {
			out.Endpoint = fmt.Sprintf("https://%s.r2.cloudflarestorage.com", out.AccountID)
		}
		// Cloudflare R2 recommends path-style addressing on the S3 API endpoint.
		if !strings.Contains(out.Endpoint, out.Bucket+".") {
			out.ForcePathStyle = true
		}
	case ProviderAWSS3:
		if out.Region == "" {
			out.Region = "us-east-1"
		}
		if out.Endpoint == "" {
			out.Endpoint = fmt.Sprintf("https://s3.%s.amazonaws.com", out.Region)
		}
	case ProviderAliyunOSS:
		if out.Region == "" {
			out.Region = "cn-hangzhou"
		}
		if out.Endpoint == "" {
			out.Endpoint = fmt.Sprintf("https://oss-%s.aliyuncs.com", out.Region)
		}
	case ProviderTencentCOS:
		if out.Region == "" {
			out.Region = "ap-guangzhou"
		}
		if out.Endpoint == "" {
			out.Endpoint = fmt.Sprintf("https://cos.%s.myqcloud.com", out.Region)
		}
	case ProviderMinIO:
		if out.Region == "" {
			out.Region = "us-east-1"
		}
	case ProviderBackblazeB2:
		if out.Region == "" {
			out.Region = "us-west-004"
		}
		if out.Endpoint == "" {
			out.Endpoint = fmt.Sprintf("https://s3.%s.backblazeb2.com", out.Region)
		}
	case ProviderS3Custom:
		if out.Region == "" {
			out.Region = "us-east-1"
		}
	}

	if out.Bucket == "" {
		return out, errors.New("请填写存储桶名称（Bucket）")
	}
	if out.Endpoint == "" {
		return out, errors.New("请填写对象存储 Endpoint（Cloudflare R2 可填写 Account ID 自动生成）")
	}
	if !strings.HasPrefix(out.Endpoint, "https://") && !strings.HasPrefix(out.Endpoint, "http://") {
		out.Endpoint = "https://" + out.Endpoint
	}
	if out.AccessKeyID == "" || out.SecretAccessKey == "" {
		return out, errors.New("请填写 Access Key ID 与 Secret Access Key")
	}
	return out, nil
}

// ConfigFromEnv builds a Config from LUNARIS_STORAGE_* environment variables.
func ConfigFromEnv(allowPrivate bool) Config {
	p := strings.TrimSpace(os.Getenv("LUNARIS_STORAGE_PROVIDER"))
	if p == "" {
		p = ProviderLocal
	}
	ttl, _ := strconv.Atoi(strings.TrimSpace(os.Getenv("LUNARIS_STORAGE_PRESIGN_TTL")))
	localFallback := true
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("LUNARIS_STORAGE_LOCAL_FALLBACK"))); v == "0" || v == "false" || v == "off" {
		localFallback = false
	}
	forcePath := false
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("LUNARIS_STORAGE_FORCE_PATH_STYLE"))); v == "1" || v == "true" || v == "on" {
		forcePath = true
	} else if p == ProviderMinIO || p == ProviderCloudflareR2 || p == ProviderBackblazeB2 {
		forcePath = true
	}
	presignRedir := false
	if v := strings.ToLower(strings.TrimSpace(os.Getenv("LUNARIS_STORAGE_PRESIGN_REDIRECT"))); v == "1" || v == "true" || v == "on" {
		presignRedir = true
	}
	return Config{
		Provider:          p,
		Bucket:            os.Getenv("LUNARIS_STORAGE_BUCKET"),
		Region:            os.Getenv("LUNARIS_STORAGE_REGION"),
		Endpoint:          os.Getenv("LUNARIS_STORAGE_ENDPOINT"),
		AccountID:         os.Getenv("LUNARIS_STORAGE_ACCOUNT_ID"),
		AccessKeyID:       os.Getenv("LUNARIS_STORAGE_ACCESS_KEY"),
		SecretAccessKey:   os.Getenv("LUNARIS_STORAGE_SECRET_KEY"),
		Prefix:            os.Getenv("LUNARIS_STORAGE_PREFIX"),
		PublicBaseURL:     os.Getenv("LUNARIS_STORAGE_PUBLIC_URL"),
		ForcePathStyle:    forcePath,
		PresignRedirect:   presignRedir,
		PresignTTLSeconds: ttl,
		LocalFallback:     localFallback,
		AllowPrivateNet:   allowPrivate,
	}
}

func cleanKey(key string) (string, error) {
	k := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(key), "\\", "/"), "/")
	k = path.Clean("/" + k)
	k = strings.TrimLeft(k, "/")
	if k == "" || k == "." || strings.Contains(k, "..") {
		return "", errors.New("storage: invalid object key")
	}
	return k, nil
}

// LocalStore stores objects under a root directory on local disk.
type LocalStore struct {
	Root string
}

func NewLocalStore(root string) *LocalStore {
	if strings.TrimSpace(root) == "" {
		root = filepath.Join("data", "storage")
	}
	return &LocalStore{Root: root}
}

func (l *LocalStore) Kind() string { return ProviderLocal }

func (l *LocalStore) fullPath(key string) (string, error) {
	k, err := cleanKey(key)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(l.Root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(absRoot, filepath.FromSlash(k))
	if full != absRoot && !strings.HasPrefix(full, absRoot+string(filepath.Separator)) {
		return "", errors.New("storage: key escapes root")
	}
	return full, nil
}

func (l *LocalStore) Put(_ context.Context, key string, body io.Reader, _ int64, _ string) error {
	full, err := l.fullPath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(full), ".put-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	if _, err := io.Copy(tmp, body); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Chmod(tmpName, 0o644); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, full); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

func (l *LocalStore) PutBytes(ctx context.Context, key string, data []byte, contentType string) error {
	return l.Put(ctx, key, bytes.NewReader(data), int64(len(data)), contentType)
}

func (l *LocalStore) Get(_ context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	full, err := l.fullPath(key)
	if err != nil {
		return nil, ObjectMeta{}, err
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ObjectMeta{}, ErrNotFound
		}
		return nil, ObjectMeta{}, err
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		return nil, ObjectMeta{}, ErrNotFound
	}
	return f, ObjectMeta{Size: st.Size(), ModTime: st.ModTime()}, nil
}

func (l *LocalStore) GetRange(_ context.Context, key, rangeHeader string) (io.ReadCloser, ObjectMeta, int, string, error) {
	full, err := l.fullPath(key)
	if err != nil {
		return nil, ObjectMeta{}, 0, "", err
	}
	f, err := os.Open(full)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ObjectMeta{}, 0, "", ErrNotFound
		}
		return nil, ObjectMeta{}, 0, "", err
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		return nil, ObjectMeta{}, 0, "", ErrNotFound
	}
	size := st.Size()
	meta := ObjectMeta{Size: size, ModTime: st.ModTime()}
	if rangeHeader == "" {
		return f, meta, http.StatusOK, "", nil
	}
	start, end, ok := parseSingleByteRange(rangeHeader, size)
	if !ok {
		_ = f.Close()
		return nil, meta, http.StatusRequestedRangeNotSatisfiable, fmt.Sprintf("bytes */%d", size), nil
	}
	if _, err := f.Seek(start, io.SeekStart); err != nil {
		_ = f.Close()
		return nil, ObjectMeta{}, 0, "", err
	}
	length := end - start + 1
	meta.Size = length
	cr := fmt.Sprintf("bytes %d-%d/%d", start, end, size)
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(f, length), f}, meta, http.StatusPartialContent, cr, nil
}

func (l *LocalStore) Head(_ context.Context, key string) (ObjectMeta, error) {
	full, err := l.fullPath(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	st, err := os.Stat(full)
	if err != nil {
		if os.IsNotExist(err) {
			return ObjectMeta{}, ErrNotFound
		}
		return ObjectMeta{}, err
	}
	if st.IsDir() {
		return ObjectMeta{}, ErrNotFound
	}
	return ObjectMeta{Size: st.Size(), ModTime: st.ModTime()}, nil
}

func (l *LocalStore) Delete(_ context.Context, key string) error {
	full, err := l.fullPath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (l *LocalStore) DeletePrefix(_ context.Context, prefix string) error {
	full, err := l.fullPath(prefix)
	if err != nil {
		return err
	}
	return os.RemoveAll(full)
}

func (l *LocalStore) PresignGet(_ string, _ time.Duration) (string, error) {
	return "", nil
}

func (l *LocalStore) Test(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	probe := "_lunaris_healthcheck.txt"
	if err := l.PutBytes(ctx, probe, []byte("ok"), "text/plain"); err != nil {
		return time.Since(start), err
	}
	if _, err := l.Head(ctx, probe); err != nil {
		return time.Since(start), err
	}
	if err := l.Delete(ctx, probe); err != nil {
		return time.Since(start), err
	}
	return time.Since(start), nil
}

// Manager coordinates hot-swappable active storage with optional local-disk fallback reads
// so migrating an existing server to S3/R2/OSS/COS never breaks historical local files.
type Manager struct {
	mu     sync.RWMutex
	cfg    Config
	active Store
	local  *LocalStore
}

func NewManager(localRoot string, cfg Config) (*Manager, error) {
	m := &Manager{local: NewLocalStore(localRoot)}
	if err := m.Apply(cfg); err != nil {
		// Fall back cleanly to local store if initial env config is invalid
		m.cfg = Config{Provider: ProviderLocal, LocalFallback: true, PresignTTLSeconds: 900}
		m.active = m.local
		return m, err
	}
	return m, nil
}

func (m *Manager) Apply(cfg Config) error {
	norm, err := cfg.Normalize()
	if err != nil {
		return err
	}
	var next Store
	if norm.Provider == ProviderLocal {
		next = m.local
	} else {
		s3s, err := NewS3Store(norm)
		if err != nil {
			return err
		}
		next = s3s
	}
	m.mu.Lock()
	m.cfg = norm
	m.active = next
	m.mu.Unlock()
	return nil
}

func (m *Manager) Config() Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg
}

func (m *Manager) Provider() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.cfg.Provider
}

func (m *Manager) Kind() string { return m.Provider() }

func (m *Manager) PresignGet(key string, ttl time.Duration) (string, error) {
	m.mu.RLock()
	st := m.active
	m.mu.RUnlock()
	return st.PresignGet(key, ttl)
}

func (m *Manager) IsRemote() bool {
	return m.Provider() != ProviderLocal
}

func (m *Manager) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	m.mu.RLock()
	st := m.active
	m.mu.RUnlock()
	return st.Put(ctx, key, body, size, contentType)
}

func (m *Manager) PutBytes(ctx context.Context, key string, data []byte, contentType string) error {
	m.mu.RLock()
	st := m.active
	m.mu.RUnlock()
	return st.PutBytes(ctx, key, data, contentType)
}

func (m *Manager) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	m.mu.RLock()
	st, fb, local := m.active, m.cfg.LocalFallback, m.local
	m.mu.RUnlock()
	rc, meta, err := st.Get(ctx, key)
	if err == nil || !errors.Is(err, ErrNotFound) || st == local || !fb {
		return rc, meta, err
	}
	return local.Get(ctx, key)
}

func (m *Manager) GetRange(ctx context.Context, key, rangeHeader string) (io.ReadCloser, ObjectMeta, int, string, error) {
	m.mu.RLock()
	st, fb, local := m.active, m.cfg.LocalFallback, m.local
	m.mu.RUnlock()
	rc, meta, status, cr, err := st.GetRange(ctx, key, rangeHeader)
	if err == nil || !errors.Is(err, ErrNotFound) || st == local || !fb {
		return rc, meta, status, cr, err
	}
	return local.GetRange(ctx, key, rangeHeader)
}

func (m *Manager) Head(ctx context.Context, key string) (ObjectMeta, error) {
	m.mu.RLock()
	st, fb, local := m.active, m.cfg.LocalFallback, m.local
	m.mu.RUnlock()
	meta, err := st.Head(ctx, key)
	if err == nil || !errors.Is(err, ErrNotFound) || st == local || !fb {
		return meta, err
	}
	return local.Head(ctx, key)
}

func (m *Manager) Delete(ctx context.Context, key string) error {
	m.mu.RLock()
	st, fb, local := m.active, m.cfg.LocalFallback, m.local
	m.mu.RUnlock()
	err := st.Delete(ctx, key)
	if st != local && fb {
		_ = local.Delete(ctx, key)
	}
	return err
}

func (m *Manager) DeletePrefix(ctx context.Context, prefix string) error {
	m.mu.RLock()
	st, fb, local := m.active, m.cfg.LocalFallback, m.local
	m.mu.RUnlock()
	err := st.DeletePrefix(ctx, prefix)
	if st != local && fb {
		_ = local.DeletePrefix(ctx, prefix)
	}
	return err
}

// RedirectURL returns a public CDN URL or SigV4 presigned GET URL when PresignRedirect is enabled
// and the object exists in the active remote store. Returns "" to fall back to proxy streaming.
func (m *Manager) RedirectURL(ctx context.Context, key string) string {
	m.mu.RLock()
	cfg, st, local := m.cfg, m.active, m.local
	m.mu.RUnlock()
	if st == local || !cfg.PresignRedirect {
		return ""
	}
	if _, err := st.Head(ctx, key); err != nil {
		return ""
	}
	u, err := st.PresignGet(key, time.Duration(cfg.PresignTTLSeconds)*time.Second)
	if err != nil {
		return ""
	}
	return u
}

// PrivateRedirectURL returns a short-lived SigV4 presigned GET URL for private/authenticated objects,
// intentionally bypassing unauthenticated PublicBaseURL redirects.
func (m *Manager) PrivateRedirectURL(ctx context.Context, key string) string {
	m.mu.RLock()
	cfg, st, local := m.cfg, m.active, m.local
	m.mu.RUnlock()
	if st == local || !cfg.PresignRedirect {
		return ""
	}
	s3, ok := st.(*S3Store)
	if !ok {
		return ""
	}
	if _, err := st.Head(ctx, key); err != nil {
		return ""
	}
	u, err := s3.PresignGetSigned(key, time.Duration(cfg.PresignTTLSeconds)*time.Second)
	if err != nil {
		return ""
	}
	return u
}

func (m *Manager) Test(ctx context.Context) (time.Duration, error) {
	m.mu.RLock()
	st := m.active
	m.mu.RUnlock()
	return st.Test(ctx)
}

func parseSingleByteRange(header string, size int64) (start, end int64, ok bool) {
	h := strings.TrimSpace(header)
	if !strings.HasPrefix(h, "bytes=") || size <= 0 {
		return 0, 0, false
	}
	spec := strings.TrimSpace(strings.TrimPrefix(h, "bytes="))
	if strings.Contains(spec, ",") {
		return 0, 0, false
	}
	left, right, hasDash := strings.Cut(spec, "-")
	if !hasDash {
		return 0, 0, false
	}
	if left == "" {
		suffix, err := strconv.ParseInt(right, 10, 64)
		if err != nil || suffix <= 0 {
			return 0, 0, false
		}
		if suffix >= size {
			return 0, size - 1, true
		}
		return size - suffix, size - 1, true
	}
	s, err := strconv.ParseInt(left, 10, 64)
	if err != nil || s < 0 || s >= size {
		return 0, 0, false
	}
	if right == "" {
		return s, size - 1, true
	}
	e, err := strconv.ParseInt(right, 10, 64)
	if err != nil || e < s {
		return 0, 0, false
	}
	if e >= size {
		e = size - 1
	}
	return s, e, true
}
