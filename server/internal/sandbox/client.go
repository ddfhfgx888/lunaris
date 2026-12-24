package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client 是后端调用沙箱节点 agent 的客户端。节点在内网（WireGuard）里，所以不做 SSRF 限制。
type Client struct {
	Endpoint string
	Token    string
	HTTP     *http.Client
}

func NewClient(endpoint, token string) *Client {
	return &Client{Endpoint: strings.TrimRight(endpoint, "/"), Token: token, HTTP: &http.Client{Timeout: 6 * time.Minute}}
}

func (c *Client) do(ctx context.Context, method, p string, body io.Reader, ct string) ([]byte, int, error) {
	return c.doMax(ctx, method, p, body, ct, 16<<20)
}

func (c *Client) doMax(ctx context.Context, method, p string, body io.Reader, ct string, max int64) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Endpoint+p, body)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if ct != "" {
		req.Header.Set("Content-Type", ct)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, max))
	if resp.StatusCode >= 300 {
		var e struct{ Error string }
		_ = json.Unmarshal(b, &e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("节点返回 %d", resp.StatusCode)
		}
		return nil, resp.StatusCode, fmt.Errorf("%s", e.Error)
	}
	return b, resp.StatusCode, nil
}

func (c *Client) Health(ctx context.Context) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	b, _, err := c.do(ctx, http.MethodGet, "/healthz", nil, "")
	if err != nil {
		return 0, err
	}
	var h struct{ Containers int }
	_ = json.Unmarshal(b, &h)
	return h.Containers, nil
}

func (c *Client) Ensure(ctx context.Context, s Spec) error {
	b, _ := json.Marshal(s)
	_, _, err := c.do(ctx, http.MethodPost, "/v1/sandboxes", bytes.NewReader(b), "application/json")
	return err
}

func (c *Client) Exec(ctx context.Context, id, cmd string, timeoutSec int) (ExecResult, error) {
	b, _ := json.Marshal(map[string]any{"cmd": cmd, "timeoutSec": timeoutSec})
	out, _, err := c.do(ctx, http.MethodPost, "/v1/sandboxes/"+id+"/exec", bytes.NewReader(b), "application/json")
	if err != nil {
		return ExecResult{}, err
	}
	var r ExecResult
	return r, json.Unmarshal(out, &r)
}

func (c *Client) WriteFile(ctx context.Context, id, p string, data []byte) error {
	_, _, err := c.do(ctx, http.MethodPut, "/v1/sandboxes/"+id+"/files?path="+url.QueryEscape(p), bytes.NewReader(data), "application/octet-stream")
	return err
}

func (c *Client) ReadFile(ctx context.Context, id, p string) ([]byte, error) {
	// 旧版 agent 对超过 64KB 的文件会截断并追加提示；需要完整内容时调用方应按文件大小校验（见 httpapi 的 sandbox_export_file）
	b, _, err := c.doMax(ctx, http.MethodGet, "/v1/sandboxes/"+id+"/files?path="+url.QueryEscape(p), nil, "", MaxFileRead+1)
	return b, err
}

func (c *Client) Stop(ctx context.Context, id string) error {
	_, _, err := c.do(ctx, http.MethodPost, "/v1/sandboxes/"+id+"/stop", nil, "")
	return err
}

func (c *Client) Remove(ctx context.Context, id, purgeWorkspace string) error {
	p := "/v1/sandboxes/" + id
	if purgeWorkspace != "" {
		p += "?purge=" + url.QueryEscape(purgeWorkspace)
	}
	_, _, err := c.do(ctx, http.MethodDelete, p, nil, "")
	return err
}
