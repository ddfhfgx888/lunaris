package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// S3Store implements Store over any S3v4-compatible object storage provider:
// Amazon S3, Cloudflare R2, Aliyun OSS, Tencent COS, MinIO, Backblaze B2, DigitalOcean Spaces, etc.
type S3Store struct {
	cfg      Config
	endpoint *url.URL
	client   *http.Client
	nowFn    func() time.Time
}

func NewS3Store(cfg Config) (*S3Store, error) {
	norm, err := cfg.Normalize()
	if err != nil {
		return nil, err
	}
	if norm.Provider == ProviderLocal {
		return nil, errors.New("storage: local provider cannot use S3Store")
	}
	u, err := url.Parse(norm.Endpoint)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return nil, fmt.Errorf("无效的对象存储 Endpoint: %s", norm.Endpoint)
	}
	return &S3Store{
		cfg:      norm,
		endpoint: u,
		client:   netguard.ClientWithHeaderTimeout(5*time.Minute, norm.AllowPrivateNet, 30*time.Second),
		nowFn:    func() time.Time { return time.Now().UTC() },
	}, nil
}

func (s *S3Store) Kind() string { return s.cfg.Provider }

func (s *S3Store) fullKey(key string) (string, error) {
	k, err := cleanKey(key)
	if err != nil {
		return "", err
	}
	if s.cfg.Prefix != "" {
		return s.cfg.Prefix + "/" + k, nil
	}
	return k, nil
}

func (s *S3Store) objectURL(fullKey string, query url.Values) (string, string, string) {
	basePath := strings.TrimRight(s.endpoint.Path, "/")
	host := s.endpoint.Host
	var rawPath string
	if s.cfg.ForcePathStyle {
		rawPath = basePath + "/" + awsEscapePathSegment(s.cfg.Bucket)
		if fullKey != "" {
			rawPath += "/" + awsEscapeKey(fullKey)
		}
	} else {
		host = s.cfg.Bucket + "." + host
		rawPath = basePath + "/"
		if fullKey != "" {
			rawPath += awsEscapeKey(fullKey)
		}
	}
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	u := s.endpoint.Scheme + "://" + host + rawPath
	if len(query) > 0 {
		u += "?" + canonicalQuery(query)
	}
	return u, host, rawPath
}

func (s *S3Store) newSignedReq(ctx context.Context, method, fullKey string, query url.Values, body io.Reader, size int64, contentType, payloadHash string, extraHeaders map[string]string) (*http.Request, error) {
	rawURL, host, canonicalURI := s.objectURL(fullKey, query)
	req, err := http.NewRequestWithContext(ctx, method, rawURL, body)
	if err != nil {
		return nil, err
	}
	req.Host = host
	if size >= 0 {
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range extraHeaders {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	s.signRequest(req, host, canonicalURI, query, payloadHash)
	return req, nil
}

func (s *S3Store) signRequest(req *http.Request, host, canonicalURI string, query url.Values, payloadHash string) {
	now := s.nowFn().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	if payloadHash == "" {
		payloadHash = "UNSIGNED-PAYLOAD"
	}
	req.Header.Set("X-Amz-Date", amzDate)
	req.Header.Set("X-Amz-Content-Sha256", payloadHash)

	headersToSign := map[string]string{
		"host":                 host,
		"x-amz-content-sha256": payloadHash,
		"x-amz-date":           amzDate,
	}
	if ct := req.Header.Get("Content-Type"); ct != "" {
		headersToSign["content-type"] = strings.TrimSpace(ct)
	}
	if rng := req.Header.Get("Range"); rng != "" {
		headersToSign["range"] = strings.TrimSpace(rng)
	}

	keys := make([]string, 0, len(headersToSign))
	for k := range headersToSign {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var canonHeaders strings.Builder
	for _, k := range keys {
		canonHeaders.WriteString(k)
		canonHeaders.WriteByte(':')
		canonHeaders.WriteString(headersToSign[k])
		canonHeaders.WriteByte('\n')
	}
	signedHeaders := strings.Join(keys, ";")

	canonicalReq := strings.Join([]string{
		req.Method,
		canonicalURI,
		canonicalQuery(query),
		canonHeaders.String(),
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.cfg.Region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")

	sig := hex.EncodeToString(hmacSHA256(signingKey(s.cfg.SecretAccessKey, dateStamp, s.cfg.Region, "s3"), []byte(stringToSign)))
	authHeader := fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		s.cfg.AccessKeyID, scope, signedHeaders, sig)
	req.Header.Set("Authorization", authHeader)
}

func (s *S3Store) Put(ctx context.Context, key string, body io.Reader, size int64, contentType string) error {
	fk, err := s.fullKey(key)
	if err != nil {
		return err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	payloadHash := "UNSIGNED-PAYLOAD"
	// If small enough or bytes.Reader, compute exact SHA256 for strict S3 compatibility
	if size >= 0 && size <= 16<<20 {
		if br, ok := body.(*bytes.Reader); ok {
			buf := make([]byte, size)
			n, _ := io.ReadFull(br, buf)
			buf = buf[:n]
			payloadHash = sha256Hex(buf)
			body = bytes.NewReader(buf)
			size = int64(len(buf))
		}
	}
	req, err := s.newSignedReq(ctx, http.MethodPut, fk, nil, body, size, contentType, payloadHash, nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("storage: s3 put %s failed (%d): %s", fk, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (s *S3Store) PutBytes(ctx context.Context, key string, data []byte, contentType string) error {
	fk, err := s.fullKey(key)
	if err != nil {
		return err
	}
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	req, err := s.newSignedReq(ctx, http.MethodPut, fk, nil, bytes.NewReader(data), int64(len(data)), contentType, sha256Hex(data), nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("storage: s3 put %s failed (%d): %s", fk, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	return nil
}

func (s *S3Store) Get(ctx context.Context, key string) (io.ReadCloser, ObjectMeta, error) {
	rc, meta, _, _, err := s.GetRange(ctx, key, "")
	return rc, meta, err
}

func (s *S3Store) GetRange(ctx context.Context, key, rangeHeader string) (io.ReadCloser, ObjectMeta, int, string, error) {
	fk, err := s.fullKey(key)
	if err != nil {
		return nil, ObjectMeta{}, 0, "", err
	}
	var extra map[string]string
	if rangeHeader != "" {
		extra = map[string]string{"Range": rangeHeader}
	}
	req, err := s.newSignedReq(ctx, http.MethodGet, fk, nil, nil, 0, "", sha256Hex(nil), extra)
	if err != nil {
		return nil, ObjectMeta{}, 0, "", err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, ObjectMeta{}, 0, "", err
	}
	if resp.StatusCode == http.StatusNotFound {
		resp.Body.Close()
		return nil, ObjectMeta{}, 0, "", ErrNotFound
	}
	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		cr := resp.Header.Get("Content-Range")
		resp.Body.Close()
		return nil, ObjectMeta{}, http.StatusRequestedRangeNotSatisfiable, cr, nil
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		return nil, ObjectMeta{}, 0, "", fmt.Errorf("storage: s3 get %s failed (%d): %s", fk, resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	meta := parseMetaHeaders(resp.Header, resp.ContentLength)
	return resp.Body, meta, resp.StatusCode, resp.Header.Get("Content-Range"), nil
}

func (s *S3Store) Head(ctx context.Context, key string) (ObjectMeta, error) {
	fk, err := s.fullKey(key)
	if err != nil {
		return ObjectMeta{}, err
	}
	req, err := s.newSignedReq(ctx, http.MethodHead, fk, nil, nil, 0, "", sha256Hex(nil), nil)
	if err != nil {
		return ObjectMeta{}, err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return ObjectMeta{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return ObjectMeta{}, ErrNotFound
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ObjectMeta{}, fmt.Errorf("storage: s3 head %s failed (%d)", fk, resp.StatusCode)
	}
	return parseMetaHeaders(resp.Header, resp.ContentLength), nil
}

func (s *S3Store) Delete(ctx context.Context, key string) error {
	fk, err := s.fullKey(key)
	if err != nil {
		return err
	}
	return s.deleteFullKey(ctx, fk)
}

func (s *S3Store) deleteFullKey(ctx context.Context, fk string) error {
	req, err := s.newSignedReq(ctx, http.MethodDelete, fk, nil, nil, 0, "", sha256Hex(nil), nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound || (resp.StatusCode >= 200 && resp.StatusCode < 300) {
		return nil
	}
	msg, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
	return fmt.Errorf("storage: s3 delete %s failed (%d): %s", fk, resp.StatusCode, strings.TrimSpace(string(msg)))
}

func (s *S3Store) DeletePrefix(ctx context.Context, prefix string) error {
	fk, err := s.fullKey(prefix)
	if err != nil {
		return err
	}
	fk = strings.TrimRight(fk, "/") + "/"
	token := ""
	var firstErr error
	for page := 0; page < 1000; page++ {
		q := url.Values{
			"list-type": []string{"2"},
			"prefix":    []string{fk},
			"max-keys":  []string{"1000"},
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		req, err := s.newSignedReq(ctx, http.MethodGet, "", q, nil, 0, "", sha256Hex(nil), nil)
		if err != nil {
			return err
		}
		resp, err := s.client.Do(req)
		if err != nil {
			return err
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			return readErr
		}
		if resp.StatusCode == http.StatusNotFound {
			return firstErr
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("storage: s3 list %s failed (%d): %s", fk, resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var list struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		if err := xml.Unmarshal(body, &list); err != nil {
			return err
		}
		for _, item := range list.Contents {
			if item.Key != "" {
				if derr := s.deleteFullKey(ctx, item.Key); derr != nil && firstErr == nil {
					firstErr = derr
				}
			}
		}
		if !list.IsTruncated || list.NextContinuationToken == "" {
			break
		}
		token = list.NextContinuationToken
	}
	return firstErr
}

// PresignGet builds either a direct PublicBaseURL (when configured, e.g. Cloudflare R2 custom CDN)
// or an AWS SigV4 presigned GET URL valid for ttl.
func (s *S3Store) PresignGet(key string, ttl time.Duration) (string, error) {
	fk, err := s.fullKey(key)
	if err != nil {
		return "", err
	}
	if s.cfg.PublicBaseURL != "" {
		return s.cfg.PublicBaseURL + "/" + awsEscapeKey(fk), nil
	}
	return s.PresignGetSigned(key, ttl)
}

// PresignGetSigned always produces a short-lived SigV4 presigned GET URL (never PublicBaseURL),
// safe for authenticated/private user objects even when a public CDN base URL is configured.
func (s *S3Store) PresignGetSigned(key string, ttl time.Duration) (string, error) {
	fk, err := s.fullKey(key)
	if err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if ttl > 7*24*time.Hour {
		ttl = 7 * 24 * time.Hour
	}
	now := s.nowFn().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")
	scope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, s.cfg.Region)

	q := url.Values{}
	q.Set("X-Amz-Algorithm", "AWS4-HMAC-SHA256")
	q.Set("X-Amz-Credential", s.cfg.AccessKeyID+"/"+scope)
	q.Set("X-Amz-Date", amzDate)
	q.Set("X-Amz-Expires", strconv.Itoa(int(ttl.Seconds())))
	q.Set("X-Amz-SignedHeaders", "host")

	_, host, canonicalURI := s.objectURL(fk, nil)
	canonicalReq := strings.Join([]string{
		http.MethodGet,
		canonicalURI,
		canonicalQuery(q),
		"host:" + host + "\n",
		"host",
		"UNSIGNED-PAYLOAD",
	}, "\n")
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		scope,
		sha256Hex([]byte(canonicalReq)),
	}, "\n")
	sig := hex.EncodeToString(hmacSHA256(signingKey(s.cfg.SecretAccessKey, dateStamp, s.cfg.Region, "s3"), []byte(stringToSign)))
	q.Set("X-Amz-Signature", sig)
	rawURL, _, _ := s.objectURL(fk, q)
	return rawURL, nil
}

func (s *S3Store) Test(ctx context.Context) (time.Duration, error) {
	start := time.Now()
	probe := "_lunaris_healthcheck.txt"
	if err := s.PutBytes(ctx, probe, []byte("lunaris-storage-probe"), "text/plain"); err != nil {
		return time.Since(start), err
	}
	if _, err := s.Head(ctx, probe); err != nil {
		_ = s.Delete(ctx, probe)
		return time.Since(start), err
	}
	if err := s.Delete(ctx, probe); err != nil {
		return time.Since(start), err
	}
	return time.Since(start), nil
}

func parseMetaHeaders(h http.Header, contentLen int64) ObjectMeta {
	size := contentLen
	if size < 0 {
		if cl, err := strconv.ParseInt(h.Get("Content-Length"), 10, 64); err == nil {
			size = cl
		}
	}
	var mod time.Time
	if lm := h.Get("Last-Modified"); lm != "" {
		if t, err := http.ParseTime(lm); err == nil {
			mod = t
		}
	}
	return ObjectMeta{
		Size:        size,
		ContentType: h.Get("Content-Type"),
		ETag:        strings.Trim(h.Get("ETag"), `"`),
		ModTime:     mod,
	}
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func signingKey(secret, dateStamp, region, service string) []byte {
	kDate := hmacSHA256([]byte("AWS4"+secret), []byte(dateStamp))
	kRegion := hmacSHA256(kDate, []byte(region))
	kService := hmacSHA256(kRegion, []byte(service))
	return hmacSHA256(kService, []byte("aws4_request"))
}

func awsEscape(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' || c == '~' {
			b.WriteByte(c)
		} else {
			fmt.Fprintf(&b, "%%%02X", c)
		}
	}
	return b.String()
}

func awsEscapePathSegment(seg string) string { return awsEscape(seg) }

func awsEscapeKey(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = awsEscape(p)
	}
	return strings.Join(parts, "/")
}

func canonicalQuery(q url.Values) string {
	if len(q) == 0 {
		return ""
	}
	type kv struct{ k, v string }
	pairs := make([]kv, 0, len(q))
	for k, vs := range q {
		ek := awsEscape(k)
		if len(vs) == 0 {
			pairs = append(pairs, kv{ek, ""})
			continue
		}
		for _, v := range vs {
			pairs = append(pairs, kv{ek, awsEscape(v)})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].k == pairs[j].k {
			return pairs[i].v < pairs[j].v
		}
		return pairs[i].k < pairs[j].k
	})
	var b strings.Builder
	for i, p := range pairs {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(p.k)
		b.WriteByte('=')
		b.WriteString(p.v)
	}
	return b.String()
}
