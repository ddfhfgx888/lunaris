package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"lunaris-cli/internal/config"
)

const ClientHeader = "Lunaris-CLI/" + config.Version

// Client communicates with a Lunaris server (device auth, /v1/account, /v1/models, /v1/chat/completions).
type Client struct {
	gateway bool
	mu      sync.Mutex
	cfg     config.AuthConfig
	http    *http.Client
}

type DeviceCodeResp struct {
	DeviceCode              string `json:"device_code"`
	UserCode                string `json:"user_code"`
	VerificationURI         string `json:"verification_uri"`
	VerificationURIComplete string `json:"verification_uri_complete"`
	ExpiresIn               int    `json:"expires_in"`
	Interval                int    `json:"interval"`
}

type QuotaWindow struct {
	Window       string     `json:"window"`
	Unlimited    bool       `json:"unlimited"`
	UsedPct      float64    `json:"usedPct"`
	RemainingPct float64    `json:"remainingPct"`
	Exceeded     bool       `json:"exceeded"`
	ResetAt      *time.Time `json:"resetAt"`
	BoostPercent int        `json:"boostPercent"`
	BoostUntil   *time.Time `json:"boostUntil"`
}

type AccountInfo struct {
	Brand               string `json:"brand"`
	Email               string `json:"email"`
	Name                string `json:"name"`
	Plan                string `json:"plan"`
	CodeEngine          string `json:"codeEngine"`
	AutoApprovalAllowed bool   `json:"autoApprovalAllowed"`
	Quota               struct {
		Limited bool        `json:"limited"`
		W5      QuotaWindow `json:"w5"`
		W7      QuotaWindow `json:"w7"`
	} `json:"quota"`
}

type ModelInfo struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	ContextLength   int      `json:"context_length"`
	MaxOutputTokens int      `json:"max_output_tokens"`
	Capabilities    []string `json:"capabilities"`
}

type ChatMessage struct {
	Role       string     `json:"role"`
	Content    any        `json:"content,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

type ToolDef struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

type FunctionDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	Parameters  map[string]any `json:"parameters"`
}

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type StreamDelta struct {
	Reasoning string
	Text      string
	ToolCalls []ToolCall
	Finish    string
}

func New(cfg config.AuthConfig) *Client {
	return &Client{
		cfg: cfg,
		http: &http.Client{
			Timeout: 0, // per-request context controls timeout
		},
	}
}

func ValidateHost(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", errors.New("请输入有效的 HTTPS 站点地址（例如 https://www.lunariscloud.com）")
	}
	host := strings.ToLower(u.Hostname())
	local := host == "localhost" || host == "127.0.0.1" || host == "::1"
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", errors.New("站点地址只需要根域名（例如 https://www.lunariscloud.com）")
	}
	if u.Scheme != "https" && !(local && u.Scheme == "http") {
		return "", errors.New("仅支持 HTTPS 站点或本机回环 HTTP 地址")
	}
	return u.Scheme + "://" + u.Host, nil
}

func (c *Client) Config() config.AuthConfig {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cfg
}

func (c *Client) SetConfig(cfg config.AuthConfig) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
}

func NewGateway(cfg config.AuthConfig) *Client { c := New(cfg); c.gateway = true; return c }

func (c *Client) token() string {
	if c.gateway {
		return c.Config().AccessToken
	}
	if env := strings.TrimSpace(os.Getenv("LUNARIS_AGENT_TOKEN")); env != "" {
		return env
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.cfg.AccessToken)
}

func (c *Client) setHeaders(req *http.Request) {
	req.Header.Set("X-Lunaris-Client", ClientHeader)
	req.Header.Set("X-Lunaris-Platform", "cli")
	req.Header.Set("User-Agent", ClientHeader)
}

// StartDeviceAuth calls POST /api/v1/agent/device/code.
func (c *Client) StartDeviceAuth(ctx context.Context) (*DeviceCodeResp, error) {
	host := c.Config().Host
	form := url.Values{
		"client_name": {"Lunaris Code CLI"},
		"scope":       {"v1:chat"},
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, host+"/api/v1/agent/device/code", strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	c.setHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, parseAPIError(resp.StatusCode, body)
	}
	var out DeviceCodeResp
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	if out.DeviceCode == "" || out.UserCode == "" {
		return nil, errors.New("服务端未返回设备码")
	}
	// Always construct the direct /app/device URL cleanly for instant opening.
	out.VerificationURIComplete = host + "/app/device?user_code=" + url.QueryEscape(out.UserCode)
	return &out, nil
}

// PollDeviceToken polls POST /api/v1/agent/device/token once.
// Returns (done=true, err=nil) when approved and tokens saved; (false, nil) while pending; (false, err) on fatal error.
func (c *Client) PollDeviceToken(ctx context.Context, deviceCode string) (bool, bool, error) {
	host := c.Config().Host
	form := url.Values{
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		"device_code": {deviceCode},
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, host+"/api/v1/agent/device/token", strings.NewReader(form.Encode()))
	if err != nil {
		return false, false, err
	}
	c.setHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return false, false, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var m struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
		Error        string `json:"error"`
		ErrorDesc    string `json:"error_description"`
		Message      string `json:"message"`
		Code         string `json:"code"`
	}
	_ = json.Unmarshal(body, &m)
	if m.Error == "authorization_pending" {
		return false, false, nil
	}
	if m.Error == "slow_down" {
		return false, true, nil
	}
	if resp.StatusCode >= 400 || m.Error != "" {
		if m.Code == "risk.denied" {
			return false, false, fmt.Errorf("平台风控拦截：%s", m.Message)
		}
		if m.Error == "access_denied" {
			return false, false, errors.New("已在浏览器拒绝本次设备授权")
		}
		if m.Error == "expired_token" {
			return false, false, errors.New("设备码已过期，请按 R 重新获取")
		}
		msg := m.ErrorDesc
		if msg == "" {
			msg = m.Message
		}
		if msg == "" {
			msg = m.Error
		}
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		return false, false, errors.New(msg)
	}
	if m.AccessToken == "" {
		return false, false, errors.New("无效的授权令牌响应")
	}
	c.mu.Lock()
	c.cfg.AccessToken = m.AccessToken
	if m.RefreshToken != "" {
		c.cfg.RefreshToken = m.RefreshToken
	}
	if m.ExpiresIn > 0 {
		c.cfg.ExpiresAt = time.Now().Add(time.Duration(m.ExpiresIn) * time.Second)
	}
	cfgCopy := c.cfg
	c.mu.Unlock()
	_ = config.SaveAuth(cfgCopy)
	return true, false, nil
}

// Refresh rotates the access token using the saved refresh_token.
func (c *Client) Refresh(ctx context.Context) error {
	c.mu.Lock()
	ref := c.cfg.RefreshToken
	host := c.cfg.Host
	c.mu.Unlock()
	if ref == "" {
		return errors.New("登录状态已过期，请执行 /login 重新授权")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {ref},
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, host+"/api/v1/agent/device/token", strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	c.setHeaders(req)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return parseAPIError(resp.StatusCode, body)
	}
	var m struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int    `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &m); err != nil || m.AccessToken == "" {
		return errors.New("刷新令牌失败，请重新登录")
	}
	c.mu.Lock()
	c.cfg.AccessToken = m.AccessToken
	if m.RefreshToken != "" {
		c.cfg.RefreshToken = m.RefreshToken
	}
	if m.ExpiresIn > 0 {
		c.cfg.ExpiresAt = time.Now().Add(time.Duration(m.ExpiresIn) * time.Second)
	}
	cfgCopy := c.cfg
	c.mu.Unlock()
	return config.SaveAuth(cfgCopy)
}

// Revoke revokes the saved refresh token and clears local credentials.
func (c *Client) Revoke(ctx context.Context) error {
	c.mu.Lock()
	ref := c.cfg.RefreshToken
	host := c.cfg.Host
	c.mu.Unlock()
	if ref != "" {
		reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		form := url.Values{"token": {ref}}
		if req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, host+"/api/v1/agent/device/revoke", strings.NewReader(form.Encode())); err == nil {
			c.setHeaders(req)
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if resp, err := c.http.Do(req); err == nil {
				resp.Body.Close()
			}
		}
	}
	c.mu.Lock()
	err := config.ClearAuthTokens(&c.cfg)
	c.mu.Unlock()
	return err
}

func (c *Client) authedDo(ctx context.Context, method, path string, body []byte, contentType string) (*http.Response, error) {
	do := func() (*http.Response, error) {
		tok := c.token()
		if tok == "" {
			if err := c.Refresh(ctx); err != nil {
				return nil, err
			}
			tok = c.token()
		}
		var rdr io.Reader
		if body != nil {
			rdr = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, c.Config().Host+path, rdr)
		if err != nil {
			return nil, err
		}
		c.setHeaders(req)
		req.Header.Set("Authorization", "Bearer "+tok)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		return c.http.Do(req)
	}
	resp, err := do()
	if err != nil {
		return nil, err
	}
	if !c.gateway && resp.StatusCode == http.StatusUnauthorized && strings.TrimSpace(os.Getenv("LUNARIS_AGENT_TOKEN")) == "" {
		resp.Body.Close()
		if err := c.Refresh(ctx); err != nil {
			return nil, err
		}
		return do()
	}
	return resp, nil
}

// Account fetches GET /v1/account (email, plan, 5h/7d remaining %, boost, brand).
func (c *Client) Account(ctx context.Context) (*AccountInfo, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.authedDo(reqCtx, http.MethodGet, "/v1/account", nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode >= 400 {
		return nil, parseAPIError(resp.StatusCode, body)
	}
	var out AccountInfo
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if out.Email != "" {
		c.cfg.Email = out.Email
	}
	if out.Name != "" {
		c.cfg.Name = out.Name
	}
	if out.Plan != "" {
		c.cfg.Plan = out.Plan
	}
	if out.Brand != "" {
		c.cfg.Brand = out.Brand
	}
	cfgCopy := c.cfg
	c.mu.Unlock()
	_ = config.SaveAuth(cfgCopy)
	return &out, nil
}

// Models fetches GET /v1/models.
func (c *Client) Models(ctx context.Context) ([]ModelInfo, error) {
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	resp, err := c.authedDo(reqCtx, http.MethodGet, "/v1/models", nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode >= 400 {
		return nil, parseAPIError(resp.StatusCode, body)
	}
	var wrap struct {
		Data []ModelInfo `json:"data"`
	}
	if err := json.Unmarshal(body, &wrap); err != nil {
		return nil, err
	}
	for i := range wrap.Data {
		if wrap.Data[i].Name == "" {
			wrap.Data[i].Name = wrap.Data[i].ID
		}
	}
	return wrap.Data, nil
}

// StreamChat calls POST /v1/chat/completions with stream=true and emits reasoning, text, and accumulated tool calls.
func (c *Client) StreamChat(ctx context.Context, model, thinking string, messages []ChatMessage, tools []ToolDef, onDelta func(StreamDelta)) (string, string, []ToolCall, error) {
	payload := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   true,
	}
	if len(tools) > 0 {
		payload["tools"] = tools
		payload["tool_choice"] = "auto"
	}
	if thinking != "" && thinking != "none" && thinking != "off" {
		payload["reasoning_effort"] = thinking
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", "", nil, err
	}
	resp, err := c.authedDo(ctx, http.MethodPost, "/v1/chat/completions", raw, "application/json")
	if err != nil {
		return "", "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return "", "", nil, parseAPIError(resp.StatusCode, b)
	}

	var textBuf, reasonBuf strings.Builder
	tcMap := map[int]*ToolCall{}
	tcOrder := []int{}

	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk struct {
			Error *struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
			Choices []struct {
				FinishReason string `json:"finish_reason"`
				Delta        struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Type     string `json:"type"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
			} `json:"choices"`
		}
		if json.Unmarshal([]byte(data), &chunk) != nil {
			continue
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return textBuf.String(), reasonBuf.String(), nil, errors.New(chunk.Error.Message)
		}
		for _, ch := range chunk.Choices {
			r := ch.Delta.ReasoningContent
			if r == "" {
				r = ch.Delta.Reasoning
			}
			if r != "" {
				reasonBuf.WriteString(r)
				if onDelta != nil {
					onDelta(StreamDelta{Reasoning: r})
				}
			}
			if ch.Delta.Content != "" {
				textBuf.WriteString(ch.Delta.Content)
				if onDelta != nil {
					onDelta(StreamDelta{Text: ch.Delta.Content})
				}
			}
			for _, tc := range ch.Delta.ToolCalls {
				cur, ok := tcMap[tc.Index]
				if !ok {
					cur = &ToolCall{Type: "function"}
					tcMap[tc.Index] = cur
					tcOrder = append(tcOrder, tc.Index)
				}
				if tc.ID != "" {
					cur.ID = tc.ID
				}
				if tc.Type != "" {
					cur.Type = tc.Type
				}
				if tc.Function.Name != "" {
					cur.Function.Name += tc.Function.Name
				}
				if tc.Function.Arguments != "" {
					cur.Function.Arguments += tc.Function.Arguments
				}
			}
			if ch.FinishReason != "" && onDelta != nil {
				onDelta(StreamDelta{Finish: ch.FinishReason})
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, context.Canceled) {
		return textBuf.String(), reasonBuf.String(), nil, err
	}
	var calls []ToolCall
	for _, idx := range tcOrder {
		tc := tcMap[idx]
		if tc.ID == "" {
			tc.ID = config.NewID("call_")
		}
		if tc.Function.Name != "" {
			calls = append(calls, *tc)
		}
	}
	return textBuf.String(), reasonBuf.String(), calls, nil
}

func parseAPIError(status int, body []byte) error {
	var e1 struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
		Message string `json:"message"`
		Code    string `json:"code"`
	}
	if json.Unmarshal(body, &e1) == nil {
		msg := e1.Error.Message
		code := e1.Error.Code
		if msg == "" {
			msg = e1.Message
			code = e1.Code
		}
		if code == "risk.denied" {
			return fmt.Errorf("平台风控限制：%s", msg)
		}
		if msg != "" {
			return fmt.Errorf("%s (HTTP %d)", msg, status)
		}
	}
	return fmt.Errorf("服务端错误 HTTP %d", status)
}

// OpenBrowser launches the system default browser for device authorization.
func OpenBrowser(targetURL string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", targetURL)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", targetURL)
	default:
		cmd = exec.Command("xdg-open", targetURL)
	}
	return cmd.Start()
}
