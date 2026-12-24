// Package mcp 是一个最小的 MCP 客户端（Streamable HTTP 传输），只实现工具相关能力。
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
)

const protocolVersion = "2025-06-18"

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

type Client struct {
	URL     string
	Headers map[string]string
	HTTP    *http.Client

	session string
	nextID  atomic.Int64
}

type rpcResp struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func (c *Client) post(ctx context.Context, body any, wantID int64) (*rpcResp, error) {
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if c.session != "" {
		req.Header.Set("Mcp-Session-Id", c.session)
		req.Header.Set("MCP-Protocol-Version", protocolVersion)
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.session = sid
	}
	if wantID == 0 { // 通知：不需要响应内容
		io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("MCP 服务器返回 %d", resp.StatusCode)
		}
		return nil, nil
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("MCP 服务器返回 %d %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	ct := resp.Header.Get("Content-Type")
	if strings.HasPrefix(ct, "text/event-stream") {
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 8<<20)
		var data strings.Builder
		flush := func() (*rpcResp, bool) {
			if data.Len() == 0 {
				return nil, false
			}
			var r rpcResp
			ok := json.Unmarshal([]byte(data.String()), &r) == nil && string(r.ID) == fmt.Sprint(wantID)
			data.Reset()
			if ok {
				return &r, true
			}
			return nil, false
		}
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if r, ok := flush(); ok {
					return r, nil
				}
				continue
			}
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				data.WriteString(strings.TrimPrefix(v, " "))
			}
		}
		if r, ok := flush(); ok {
			return r, nil
		}
		return nil, errors.New("MCP 响应流结束但没有结果")
	}
	var r rpcResp
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&r); err != nil {
		return nil, fmt.Errorf("无法解析 MCP 响应：%w", err)
	}
	return &r, nil
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	r, err := c.post(ctx, map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}, id)
	if err != nil {
		return nil, err
	}
	if r.Error != nil {
		return nil, fmt.Errorf("MCP 错误 %d：%s", r.Error.Code, r.Error.Message)
	}
	return r.Result, nil
}

func (c *Client) Initialize(ctx context.Context) error {
	_, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": protocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "lunaris", "version": "0.1"},
	})
	if err != nil {
		return err
	}
	_, err = c.post(ctx, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, 0)
	return err
}

func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	var all []Tool
	cursor := ""
	for page := 0; page < 10; page++ {
		p := map[string]any{}
		if cursor != "" {
			p["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", p)
		if err != nil {
			return nil, err
		}
		var res struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// CallTool 返回拼接后的文本结果；isError 表示工具自己报告了失败。
func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (text string, isError bool, err error) {
	var a any = map[string]any{}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &a)
	}
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": name, "arguments": a})
	if err != nil {
		return "", false, err
	}
	var res struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", false, err
	}
	var sb strings.Builder
	for _, p := range res.Content {
		if p.Type == "text" {
			sb.WriteString(p.Text + "\n")
		} else {
			fmt.Fprintf(&sb, "[%s 内容，暂不支持显示]\n", p.Type)
		}
	}
	return strings.TrimSpace(sb.String()), res.IsError, nil
}
