package gateway

// Vertex AI 作为渠道类型（provider=vertex）：
//   - 密钥可以是 Vertex Express Mode 的 API Key，或服务账号 JSON（换取 OAuth 访问令牌，缓存到过期前），或 ya29. 开头的现成访问令牌；
//   - Gemini 模型走 …/publishers/google/models/{m}:streamGenerateContent，Claude 模型走 …/publishers/anthropic/models/{m}:streamRawPredict；
//   - 没有项目 / 区域时（只填了 API Key）用 Express 地址 https://aiplatform.googleapis.com/v1/publishers/google。
// 文档依据与未能验证的部分见 docs/PROVIDERS.md。

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

// googleTokenURL 是服务账号换令牌的地址（测试里替换成模拟服务）。
var googleTokenURL = "https://oauth2.googleapis.com/token"

const googleScope = "https://www.googleapis.com/auth/cloud-platform"

// ServiceAccount 是服务账号 JSON 里用得到的字段。
type ServiceAccount struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
	TokenURI     string `json:"token_uri"`
}

// ParseServiceAccount 解析并校验服务账号 JSON（不做网络请求）。
func ParseServiceAccount(raw string) (*ServiceAccount, error) {
	var sa ServiceAccount
	if json.Unmarshal([]byte(raw), &sa) != nil {
		return nil, errors.New("服务账号 JSON 无法解析")
	}
	if sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("服务账号 JSON 缺少 client_email 或 private_key")
	}
	if _, err := sa.rsaKey(); err != nil {
		return nil, err
	}
	return &sa, nil
}

func (sa *ServiceAccount) rsaKey() (*rsa.PrivateKey, error) {
	blk, _ := pem.Decode([]byte(sa.PrivateKey))
	if blk == nil {
		return nil, errors.New("服务账号的 private_key 不是有效的 PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(blk.Bytes); err == nil {
		if rk, ok := k.(*rsa.PrivateKey); ok {
			return rk, nil
		}
		return nil, errors.New("服务账号的 private_key 不是 RSA 密钥")
	}
	if k, err := x509.ParsePKCS1PrivateKey(blk.Bytes); err == nil {
		return k, nil
	}
	return nil, errors.New("服务账号的 private_key 无法解析")
}

func (sa *ServiceAccount) assertion(now time.Time) (string, error) {
	key, err := sa.rsaKey()
	if err != nil {
		return "", err
	}
	hdr := map[string]string{"alg": "RS256", "typ": "JWT"}
	if sa.PrivateKeyID != "" {
		hdr["kid"] = sa.PrivateKeyID
	}
	aud := sa.TokenURI
	if aud == "" || googleTokenURL != "https://oauth2.googleapis.com/token" {
		aud = googleTokenURL
	}
	claims := map[string]any{"iss": sa.ClientEmail, "scope": googleScope, "aud": aud, "iat": now.Unix(), "exp": now.Add(55 * time.Minute).Unix()}
	hb, _ := json.Marshal(hdr)
	cb, _ := json.Marshal(claims)
	signing := base64.RawURLEncoding.EncodeToString(hb) + "." + base64.RawURLEncoding.EncodeToString(cb)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

type cachedToken struct {
	token string
	exp   time.Time
}

var googleTokens = struct {
	mu sync.Mutex
	m  map[string]cachedToken
}{m: map[string]cachedToken{}}

// googleAccessToken 取服务账号的访问令牌；有效期内复用，到期前 2 分钟重新换。令牌与密钥都不写日志。
func googleAccessToken(ctx context.Context, sa *ServiceAccount) (string, error) {
	sum := sha256.Sum256([]byte(sa.ClientEmail + "|" + sa.PrivateKey))
	ck := fmt.Sprintf("%x", sum[:8]) + "|" + googleTokenURL
	googleTokens.mu.Lock()
	if t, ok := googleTokens.m[ck]; ok && time.Until(t.exp) > 2*time.Minute {
		googleTokens.mu.Unlock()
		return t.token, nil
	}
	googleTokens.mu.Unlock()

	as, err := sa.assertion(time.Now())
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {as}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, googleTokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return "", errors.New("无法连接 Google 令牌服务：" + err.Error())
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		// 用 UpstreamError 带上状态码：401/400 是凭据问题（不重试），5xx 才会换渠道
		return "", &UpstreamError{Status: resp.StatusCode, Body: "服务账号换取访问令牌失败：" + oneLine(string(b), 200)}
	}
	var tr struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if json.Unmarshal(b, &tr) != nil || tr.AccessToken == "" {
		return "", errors.New("Google 令牌服务返回的内容无法解析")
	}
	if tr.ExpiresIn <= 0 {
		tr.ExpiresIn = 3600
	}
	googleTokens.mu.Lock()
	googleTokens.m[ck] = cachedToken{token: tr.AccessToken, exp: time.Now().Add(time.Duration(tr.ExpiresIn) * time.Second)}
	googleTokens.mu.Unlock()
	return tr.AccessToken, nil
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n]
	}
	return s
}

// vertexHost：location 为空或 global 用全局域名，否则用区域域名。
func vertexHost(location string) string {
	loc := strings.ToLower(strings.TrimSpace(location))
	if loc == "" || loc == "global" {
		return "https://aiplatform.googleapis.com"
	}
	return "https://" + loc + "-aiplatform.googleapis.com"
}

func isClaudeModel(m string) bool {
	return strings.Contains(strings.ToLower(m), "claude")
}

// VertexModelURL 生成 Vertex 的模型调用地址。projectID 为空表示 Express Mode（只有 API Key，没有项目 / 区域）。
func VertexModelURL(base, project, location, model string, stream bool) string {
	model = strings.TrimPrefix(strings.TrimSpace(model), "models/")
	publisher := "google"
	if i := strings.Index(model, "/"); i > 0 { // publishers/xx/models/yy 或 google/gemini-… 的写法
		pub, rest := model[:i], model[i+1:]
		if pub == "anthropic" || pub == "google" {
			publisher, model = pub, rest
		}
	}
	if isClaudeModel(model) {
		publisher = "anthropic"
	}
	method := ":generateContent"
	if publisher == "anthropic" {
		method = ":rawPredict"
		if stream {
			method = ":streamRawPredict"
		}
	} else if stream {
		method = ":streamGenerateContent?alt=sse"
	}
	b := strings.TrimRight(strings.TrimSpace(base), "/")
	if b == "" {
		b = vertexHost(location) + "/v1"
	}
	if project == "" {
		return b + "/publishers/" + publisher + "/models/" + model + method
	}
	loc := strings.TrimSpace(location)
	if loc == "" {
		loc = "global"
	}
	return b + "/projects/" + project + "/locations/" + loc + "/publishers/" + publisher + "/models/" + model + method
}

// streamVertexProvider：provider=vertex。
func streamVertexProvider(ctx context.Context, r Request, out chan<- Event) {
	key := strings.TrimSpace(r.APIKey)
	project := strings.TrimSpace(r.Cfg.Project)
	var sa *ServiceAccount
	if strings.HasPrefix(key, "{") {
		var err error
		if sa, err = ParseServiceAccount(key); err != nil {
			out <- Event{Err: &UpstreamError{Status: 401, Body: err.Error()}}
			return
		}
		if project == "" {
			project = sa.ProjectID
		}
		if project == "" {
			out <- Event{Err: &UpstreamError{Status: 400, Body: "Vertex 渠道需要填写项目 ID（服务账号 JSON 里也没有 project_id）"}}
			return
		}
	} else if strings.HasPrefix(key, "ya29.") && project == "" {
		out <- Event{Err: &UpstreamError{Status: 400, Body: "使用访问令牌时 Vertex 渠道需要填写项目 ID"}}
		return
	}
	auth := func(req *http.Request) error {
		switch {
		case sa != nil:
			tok, err := googleAccessToken(req.Context(), sa)
			if err != nil {
				return err
			}
			req.Header.Set("Authorization", "Bearer "+tok)
		case strings.HasPrefix(key, "ya29."):
			req.Header.Set("Authorization", "Bearer "+key)
		default:
			req.Header.Set("x-goog-api-key", key) // Express Mode API Key
		}
		return nil
	}
	endpoint := VertexModelURL(r.BaseURL, project, r.Cfg.Location, r.Model, !r.NoStream)
	if isClaudeModel(r.Model) {
		model := r.Model
		if i := strings.LastIndex(model, "/"); i >= 0 {
			model = model[i+1:]
		}
		r.Model = model
		runAnthropic(ctx, r, out, endpoint, true, auth)
		return
	}
	streamGoogleURL(ctx, r, out, endpoint, auth)
}
