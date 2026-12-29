package storage

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestProviderNormalization(t *testing.T) {
	// Cloudflare R2 auto-builds endpoint from AccountID and defaults region to auto
	r2, err := (Config{
		Provider:        ProviderCloudflareR2,
		Bucket:          "lunaris-media",
		AccountID:       "acct123456",
		AccessKeyID:     "AKIA_R2",
		SecretAccessKey: "SECRET_R2",
	}).Normalize()
	if err != nil {
		t.Fatalf("r2 normalize: %v", err)
	}
	if r2.Region != "auto" || r2.Endpoint != "https://acct123456.r2.cloudflarestorage.com" || !r2.ForcePathStyle {
		t.Fatalf("unexpected r2 config: %+v", r2)
	}

	// AWS S3 defaults endpoint & virtual-hosted style
	s3c, err := (Config{
		Provider:        ProviderAWSS3,
		Bucket:          "my-bucket",
		Region:          "ap-northeast-1",
		AccessKeyID:     "AKIA_S3",
		SecretAccessKey: "SECRET_S3",
	}).Normalize()
	if err != nil {
		t.Fatalf("aws s3 normalize: %v", err)
	}
	if s3c.Endpoint != "https://s3.ap-northeast-1.amazonaws.com" || s3c.ForcePathStyle {
		t.Fatalf("unexpected s3 config: %+v", s3c)
	}

	// Aliyun OSS & Tencent COS defaults
	oss, err := (Config{
		Provider:        ProviderAliyunOSS,
		Bucket:          "oss-bucket",
		Region:          "cn-shanghai",
		AccessKeyID:     "AKIA_OSS",
		SecretAccessKey: "SECRET_OSS",
	}).Normalize()
	if err != nil || oss.Endpoint != "https://oss-cn-shanghai.aliyuncs.com" {
		t.Fatalf("unexpected oss config: %+v err=%v", oss, err)
	}
	cos, err := (Config{
		Provider:        ProviderTencentCOS,
		Bucket:          "cos-bucket-1250000000",
		Region:          "ap-beijing",
		AccessKeyID:     "AKIA_COS",
		SecretAccessKey: "SECRET_COS",
	}).Normalize()
	if err != nil || cos.Endpoint != "https://cos.ap-beijing.myqcloud.com" {
		t.Fatalf("unexpected cos config: %+v err=%v", cos, err)
	}
}

func TestLocalStoreAndManagerFallback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	mgr, err := NewManager(dir, Config{Provider: ProviderLocal})
	if err != nil {
		t.Fatalf("new manager: %v", err)
	}
	if err := mgr.PutBytes(ctx, "media/gen1/0.mp4", []byte("0123456789abcdef"), "video/mp4"); err != nil {
		t.Fatalf("put: %v", err)
	}
	rc, meta, status, cr, err := mgr.GetRange(ctx, "media/gen1/0.mp4", "bytes=4-9")
	if err != nil || status != http.StatusPartialContent || cr != "bytes 4-9/16" || meta.Size != 6 {
		t.Fatalf("range mismatch: status=%d cr=%q size=%d err=%v", status, cr, meta.Size, err)
	}
	got, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(got) != "456789" {
		t.Fatalf("got %q, want 456789", string(got))
	}

	// Switch to mock S3 with LocalFallback=true -> old local file still readable!
	s3Srv := newMockS3Server(t)
	defer s3Srv.Close()
	if err := mgr.Apply(Config{
		Provider:        ProviderMinIO,
		Bucket:          "lunaris",
		Region:          "us-east-1",
		Endpoint:        s3Srv.URL,
		AccessKeyID:     "test-ak",
		SecretAccessKey: "test-sk",
		ForcePathStyle:  true,
		LocalFallback:   true,
		AllowPrivateNet: true,
	}); err != nil {
		t.Fatalf("apply s3: %v", err)
	}
	// Historical file falls back to local disk seamlessly
	rc2, _, err := mgr.Get(ctx, "media/gen1/0.mp4")
	if err != nil {
		t.Fatalf("fallback get failed: %v", err)
	}
	b2, _ := io.ReadAll(rc2)
	_ = rc2.Close()
	if string(b2) != "0123456789abcdef" {
		t.Fatalf("fallback content mismatch: %q", string(b2))
	}

	// New writes go to S3, pass Test(), and support PresignGet & DeletePrefix
	if _, err := mgr.Test(ctx); err != nil {
		t.Fatalf("s3 health probe failed: %v", err)
	}
	if err := mgr.PutBytes(ctx, "media/gen2/0.png", []byte("pngdata"), "image/png"); err != nil {
		t.Fatalf("s3 put failed: %v", err)
	}
	if err := mgr.PutBytes(ctx, "media/gen2/0_thumb.jpg", []byte("jpgthumb"), "image/jpeg"); err != nil {
		t.Fatalf("s3 put thumb failed: %v", err)
	}
	rc3, meta3, err := mgr.Get(ctx, "media/gen2/0.png")
	if err != nil || meta3.ContentType != "image/png" {
		t.Fatalf("s3 get failed: meta=%+v err=%v", meta3, err)
	}
	b3, _ := io.ReadAll(rc3)
	_ = rc3.Close()
	if string(b3) != "pngdata" {
		t.Fatalf("s3 body mismatch: %q", string(b3))
	}

	s3Store := mgr.active.(*S3Store)
	presigned, err := s3Store.PresignGet("media/gen2/0.png", 10*time.Minute)
	if err != nil || !strings.Contains(presigned, "X-Amz-Signature=") || !strings.Contains(presigned, "X-Amz-Algorithm=AWS4-HMAC-SHA256") {
		t.Fatalf("invalid presigned url: %q err=%v", presigned, err)
	}

	if err := mgr.DeletePrefix(ctx, "media/gen2"); err != nil {
		t.Fatalf("delete prefix failed: %v", err)
	}
	if _, err := s3Store.Head(ctx, "media/gen2/0.png"); err != ErrNotFound {
		t.Fatalf("expected ErrNotFound after DeletePrefix, got %v", err)
	}
}

func newMockS3Server(t *testing.T) *httptest.Server {
	t.Helper()
	var mu sync.Mutex
	objs := map[string][]byte{}
	cts := map[string]string{}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=test-ak/") || !strings.Contains(auth, "Signature=") {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		key := strings.TrimPrefix(r.URL.Path, "/lunaris/")
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			b, _ := io.ReadAll(r.Body)
			objs[key] = b
			cts[key] = r.Header.Get("Content-Type")
			w.Header().Set("ETag", `"mock-etag"`)
			w.WriteHeader(http.StatusOK)
		case http.MethodGet:
			if r.URL.Query().Get("list-type") == "2" {
				pref := r.URL.Query().Get("prefix")
				var sb strings.Builder
				sb.WriteString(`<ListBucketResult><IsTruncated>false</IsTruncated>`)
				for k := range objs {
					if strings.HasPrefix(k, pref) {
						fmt.Fprintf(&sb, `<Contents><Key>%s</Key></Contents>`, k)
					}
				}
				sb.WriteString(`</ListBucketResult>`)
				w.Header().Set("Content-Type", "application/xml")
				_, _ = w.Write([]byte(sb.String()))
				return
			}
			b, ok := objs[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", cts[key])
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(b)))
			_, _ = w.Write(b)
		case http.MethodHead:
			b, ok := objs[key]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", cts[key])
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(b)))
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			delete(objs, key)
			delete(cts, key)
			w.WriteHeader(http.StatusNoContent)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
}
