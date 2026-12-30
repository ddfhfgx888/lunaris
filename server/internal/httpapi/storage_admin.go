package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/storage"
)

const keyObjectStorage = "object_storage"

type storedObjectStorageSetting struct {
	Provider          string `json:"provider"`
	Bucket            string `json:"bucket,omitempty"`
	Region            string `json:"region,omitempty"`
	Endpoint          string `json:"endpoint,omitempty"`
	AccountID         string `json:"accountId,omitempty"`
	AccessKeyID       string `json:"accessKeyId,omitempty"`
	SecretEnc         []byte `json:"secretEnc,omitempty"`
	Prefix            string `json:"prefix,omitempty"`
	PublicBaseURL     string `json:"publicBaseUrl,omitempty"`
	ForcePathStyle    bool   `json:"forcePathStyle"`
	PresignRedirect   bool   `json:"presignRedirect"`
	PresignTTLSeconds int    `json:"presignTtlSeconds,omitempty"`
	LocalFallback     bool   `json:"localFallback"`
}

func storageRootDir() string {
	if d := strings.TrimSpace(os.Getenv("LUNARIS_STORAGE_DIR")); d != "" {
		return d
	}
	return filepath.Dir(mediaDir())
}

func (s *Server) initStorage(ctx context.Context) {
	if s.store.Load() == nil {
		envCfg := storage.ConfigFromEnv(s.AllowPrivateNet)
		mgr, _ := storage.NewManager(storageRootDir(), envCfg)
		s.store.CompareAndSwap(nil, mgr)
	}
	if s.DB != nil {
		s.reloadStorageFromDB(ctx)
	}
}

func (s *Server) storageManager() *storage.Manager {
	if mgr := s.store.Load(); mgr != nil {
		return mgr
	}
	envCfg := storage.ConfigFromEnv(s.AllowPrivateNet)
	mgr, _ := storage.NewManager(storageRootDir(), envCfg)
	if s.store.CompareAndSwap(nil, mgr) {
		return mgr
	}
	return s.store.Load()
}

// reloadStorageFromDB applies settings.object_storage if present in PostgreSQL.
func (s *Server) reloadStorageFromDB(ctx context.Context) {
	if s.DB == nil {
		return
	}
	var st storedObjectStorageSetting
	if !s.loadSetting(ctx, keyObjectStorage, &st) {
		return
	}
	cfg := storage.Config{
		Provider:          st.Provider,
		Bucket:            st.Bucket,
		Region:            st.Region,
		Endpoint:          st.Endpoint,
		AccountID:         st.AccountID,
		AccessKeyID:       st.AccessKeyID,
		Prefix:            st.Prefix,
		PublicBaseURL:     st.PublicBaseURL,
		ForcePathStyle:    st.ForcePathStyle,
		PresignRedirect:   st.PresignRedirect,
		PresignTTLSeconds: st.PresignTTLSeconds,
		LocalFallback:     st.LocalFallback,
		AllowPrivateNet:   s.AllowPrivateNet,
	}
	if len(st.SecretEnc) > 0 && s.Vault != nil {
		if dec, err := s.Vault.Open(st.SecretEnc); err == nil {
			cfg.SecretAccessKey = string(dec)
		}
	}
	_ = s.storageManager().Apply(cfg)
}

// serveStoredObject streams an object from the active storage backend (with Range 206 support,
// optional PresignRedirect to S3/R2/CDN, and automatic local-disk fallback reads).
// allowPublicCDN must be false for private/authenticated objects so they never redirect to an unauthenticated PublicBaseURL.
func (s *Server) serveStoredObject(w http.ResponseWriter, r *http.Request, key, contentType, disposition, cacheControl string, allowPublicCDN bool) bool {
	mgr := s.storageManager()
	var redir string
	if allowPublicCDN {
		redir = mgr.RedirectURL(r.Context(), key)
	} else {
		redir = mgr.PrivateRedirectURL(r.Context(), key)
	}
	if redir != "" {
		if cacheControl != "" {
			w.Header().Set("Cache-Control", cacheControl)
		}
		http.Redirect(w, r, redir, http.StatusFound)
		return true
	}
	rng := r.Header.Get("Range")
	rc, meta, status, contentRange, err := mgr.GetRange(r.Context(), key, rng)
	if err != nil {
		return false
	}
	if status == http.StatusRequestedRangeNotSatisfiable {
		if contentRange != "" {
			w.Header().Set("Content-Range", contentRange)
		}
		w.WriteHeader(http.StatusRequestedRangeNotSatisfiable)
		return true
	}
	defer rc.Close()

	ct := contentType
	if ct == "" {
		ct = meta.ContentType
	}
	if ct == "" {
		ct = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", ct)
	h.Set("Accept-Ranges", "bytes")
	if disposition != "" {
		h.Set("Content-Disposition", disposition)
	}
	h.Set("X-Content-Type-Options", "nosniff")
	if cacheControl != "" {
		h.Set("Cache-Control", cacheControl)
	}
	if meta.ETag != "" {
		h.Set("ETag", `"`+meta.ETag+`"`)
	}
	if !meta.ModTime.IsZero() {
		h.Set("Last-Modified", meta.ModTime.UTC().Format(http.TimeFormat))
	}
	if contentRange != "" {
		h.Set("Content-Range", contentRange)
	}
	if meta.Size >= 0 {
		h.Set("Content-Length", strconv.FormatInt(meta.Size, 10))
	}
	if status == 0 {
		status = http.StatusOK
	}
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = io.Copy(w, rc)
	}
	return true
}

type storageConfigView struct {
	Provider          string `json:"provider"`
	Bucket            string `json:"bucket"`
	Region            string `json:"region"`
	Endpoint          string `json:"endpoint"`
	AccountID         string `json:"accountId"`
	AccessKeyID       string `json:"accessKeyId"`
	HasSecret         bool   `json:"hasSecret"`
	Prefix            string `json:"prefix"`
	PublicBaseURL     string `json:"publicBaseUrl"`
	ForcePathStyle    bool   `json:"forcePathStyle"`
	PresignRedirect   bool   `json:"presignRedirect"`
	PresignTTLSeconds int    `json:"presignTtlSeconds"`
	LocalFallback     bool   `json:"localFallback"`
	Source            string `json:"source"` // "db" | "env" | "default"
}

func (s *Server) getStorageSettings(w http.ResponseWriter, r *http.Request) {
	mgr := s.storageManager()
	cfg := mgr.Config()
	src := "default"
	var st storedObjectStorageSetting
	if s.loadSetting(r.Context(), keyObjectStorage, &st) {
		src = "db"
	} else if os.Getenv("LUNARIS_STORAGE_PROVIDER") != "" {
		src = "env"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"config": storageConfigView{
			Provider:          cfg.Provider,
			Bucket:            cfg.Bucket,
			Region:            cfg.Region,
			Endpoint:          cfg.Endpoint,
			AccountID:         cfg.AccountID,
			AccessKeyID:       cfg.AccessKeyID,
			HasSecret:         cfg.SecretAccessKey != "",
			Prefix:            cfg.Prefix,
			PublicBaseURL:     cfg.PublicBaseURL,
			ForcePathStyle:    cfg.ForcePathStyle,
			PresignRedirect:   cfg.PresignRedirect,
			PresignTTLSeconds: cfg.PresignTTLSeconds,
			LocalFallback:     cfg.LocalFallback,
			Source:            src,
		},
		"providers": []map[string]any{
			{"id": storage.ProviderLocal, "name": "本地磁盘", "defaultRegion": "", "pathStyleDefault": false, "endpointHint": ""},
			{"id": storage.ProviderAWSS3, "name": "Amazon S3", "defaultRegion": "us-east-1", "pathStyleDefault": false, "endpointHint": "https://s3.<region>.amazonaws.com"},
			{"id": storage.ProviderCloudflareR2, "name": "Cloudflare R2", "defaultRegion": "auto", "pathStyleDefault": true, "endpointHint": "https://<account_id>.r2.cloudflarestorage.com"},
			{"id": storage.ProviderAliyunOSS, "name": "阿里云 OSS (S3 兼容)", "defaultRegion": "cn-hangzhou", "pathStyleDefault": false, "endpointHint": "https://oss-<region>.aliyuncs.com"},
			{"id": storage.ProviderTencentCOS, "name": "腾讯云 COS (S3 兼容)", "defaultRegion": "ap-guangzhou", "pathStyleDefault": false, "endpointHint": "https://cos.<region>.myqcloud.com"},
			{"id": storage.ProviderMinIO, "name": "MinIO / 自建 S3", "defaultRegion": "us-east-1", "pathStyleDefault": true, "endpointHint": "https://minio.example.com"},
			{"id": storage.ProviderBackblazeB2, "name": "Backblaze B2", "defaultRegion": "us-west-004", "pathStyleDefault": true, "endpointHint": "https://s3.<region>.backblazeb2.com"},
			{"id": storage.ProviderS3Custom, "name": "其他 S3 兼容存储 (OBS / Spaces / Wasabi)", "defaultRegion": "us-east-1", "pathStyleDefault": true, "endpointHint": "https://s3.example.com"},
		},
	})
}

type storageConfigInput struct {
	Provider          string `json:"provider"`
	Bucket            string `json:"bucket"`
	Region            string `json:"region"`
	Endpoint          string `json:"endpoint"`
	AccountID         string `json:"accountId"`
	AccessKeyID       string `json:"accessKeyId"`
	SecretAccessKey   string `json:"secretAccessKey"`
	Prefix            string `json:"prefix"`
	PublicBaseURL     string `json:"publicBaseUrl"`
	ForcePathStyle    bool   `json:"forcePathStyle"`
	PresignRedirect   bool   `json:"presignRedirect"`
	PresignTTLSeconds int    `json:"presignTtlSeconds"`
	LocalFallback     bool   `json:"localFallback"`
}

func (s *Server) resolveStorageInput(ctx context.Context, in storageConfigInput) (storage.Config, error) {
	secret := strings.TrimSpace(in.SecretAccessKey)
	if secret == "" && in.Provider != storage.ProviderLocal {
		// Keep previously stored secret when admin leaves password input blank
		secret = s.storageManager().Config().SecretAccessKey
		if secret == "" {
			var prev storedObjectStorageSetting
			if s.loadSetting(ctx, keyObjectStorage, &prev) && len(prev.SecretEnc) > 0 && s.Vault != nil {
				if dec, err := s.Vault.Open(prev.SecretEnc); err == nil {
					secret = string(dec)
				}
			}
		}
	}
	cfg := storage.Config{
		Provider:          in.Provider,
		Bucket:            in.Bucket,
		Region:            in.Region,
		Endpoint:          in.Endpoint,
		AccountID:         in.AccountID,
		AccessKeyID:       in.AccessKeyID,
		SecretAccessKey:   secret,
		Prefix:            in.Prefix,
		PublicBaseURL:     in.PublicBaseURL,
		ForcePathStyle:    in.ForcePathStyle,
		PresignRedirect:   in.PresignRedirect,
		PresignTTLSeconds: in.PresignTTLSeconds,
		LocalFallback:     in.LocalFallback,
		AllowPrivateNet:   s.AllowPrivateNet,
	}
	return cfg.Normalize()
}

func (s *Server) putStorageSettings(w http.ResponseWriter, r *http.Request) {
	var in storageConfigInput
	if !decode(w, r, &in) {
		return
	}
	cfg, err := s.resolveStorageInput(r.Context(), in)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "storage.invalid", err.Error())
		return
	}
	var enc []byte
	if cfg.SecretAccessKey != "" {
		if s.Vault == nil {
			writeErr(w, http.StatusInternalServerError, "internal", "加密组件未就绪")
			return
		}
		enc = s.Vault.Seal(cfg.SecretAccessKey)
	}
	stored := storedObjectStorageSetting{
		Provider:          cfg.Provider,
		Bucket:            cfg.Bucket,
		Region:            cfg.Region,
		Endpoint:          cfg.Endpoint,
		AccountID:         cfg.AccountID,
		AccessKeyID:       cfg.AccessKeyID,
		SecretEnc:         enc,
		Prefix:            cfg.Prefix,
		PublicBaseURL:     cfg.PublicBaseURL,
		ForcePathStyle:    cfg.ForcePathStyle,
		PresignRedirect:   cfg.PresignRedirect,
		PresignTTLSeconds: cfg.PresignTTLSeconds,
		LocalFallback:     cfg.LocalFallback,
	}
	raw, _ := json.Marshal(stored)
	if _, err := s.DB.Exec(r.Context(),
		`INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`,
		keyObjectStorage, string(raw)); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存存储配置失败")
		return
	}
	if err := s.storageManager().Apply(cfg); err != nil {
		writeErr(w, http.StatusBadRequest, "storage.invalid", err.Error())
		return
	}
	s.publishClusterEvent(r.Context(), clusterEvent{Type: "storage.reloaded"})
	s.audit(r, "storage.update", "setting", keyObjectStorage, map[string]any{"provider": cfg.Provider, "bucket": cfg.Bucket, "region": cfg.Region})
	s.getStorageSettings(w, r)
}

func (s *Server) testStorageSettings(w http.ResponseWriter, r *http.Request) {
	var in storageConfigInput
	bodyPresent := r.ContentLength != 0
	var testStore storage.Store
	if bodyPresent {
		if !decode(w, r, &in) {
			return
		}
		cfg, err := s.resolveStorageInput(r.Context(), in)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "storage.invalid", err.Error())
			return
		}
		if cfg.Provider == storage.ProviderLocal {
			testStore = storage.NewLocalStore(storageRootDir())
		} else {
			st, err := storage.NewS3Store(cfg)
			if err != nil {
				writeErr(w, http.StatusBadRequest, "storage.invalid", err.Error())
				return
			}
			testStore = st
		}
	} else {
		testStore = s.storageManager()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	dur, err := testStore.Test(ctx)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			msg = "连接超时，请检查 Endpoint、网络连通性与安全策略"
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        false,
			"provider":  testStore.Kind(),
			"latencyMs": dur.Milliseconds(),
			"error":     msg,
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":        true,
		"provider":  testStore.Kind(),
		"latencyMs": dur.Milliseconds(),
	})
}

// Helper for object keys across media, releases, etc.
func genObjectKey(genID, fileName string) string {
	return "media/" + genID + "/" + fileName
}

func genObjectPrefix(genID string) string {
	return "media/" + genID
}

func releaseObjectKey(releaseID, fileName string) string {
	return "releases/" + releaseID + "/" + fileName
}
