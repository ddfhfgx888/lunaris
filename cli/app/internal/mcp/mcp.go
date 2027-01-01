package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lunaris-cli/internal/config"
)

// Tool represents a tool exposed by a connected stdio MCP server.
type Tool struct {
	Server      string
	Name        string
	FullName    string // mcp__<server>__<tool>
	Description string
	InputSchema map[string]any
}

type ServerStatus struct {
	Name      string
	Connected bool
	ToolCount int
	Error     string
}

type conn struct {
	name   string
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	mu     sync.Mutex
	nextID atomic.Int64
	wait   map[int64]chan rpcResp
	tools  []Tool
	err    string
}

type rpcResp struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// Manager manages stdio MCP servers configured in ~/.lunaris/mcp.json and <cwd>/.mcp.json.
type Manager struct {
	mu    sync.RWMutex
	conns map[string]*conn
}

func NewManager() *Manager {
	return &Manager{conns: map[string]*conn{}}
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "srv"
	}
	return b.String()
}

func (m *Manager) ConnectAll(ctx context.Context, cwd string) {
	cfgs := config.LoadMCPConfigs(cwd)
	for name, cfg := range cfgs {
		_ = m.connectOne(ctx, cwd, name, cfg)
	}
}

func (m *Manager) connectOne(ctx context.Context, cwd, name string, cfg config.MCPServerConfig) error {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Dir = cwd
	cmd.Env = os.Environ()
	for k, v := range cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	c := &conn{name: name, cmd: cmd, stdin: stdin, wait: map[int64]chan rpcResp{}}
	if err := cmd.Start(); err != nil {
		c.err = err.Error()
		m.mu.Lock()
		m.conns[name] = c
		m.mu.Unlock()
		return err
	}

	go func() {
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		for sc.Scan() {
			var r rpcResp
			if json.Unmarshal(sc.Bytes(), &r) != nil || r.ID == 0 {
				continue
			}
			c.mu.Lock()
			ch := c.wait[r.ID]
			delete(c.wait, r.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- r
			}
		}
	}()

	initCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, err = c.call(initCtx, "initialize", map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "lunaris-cli", "version": config.Version},
	})
	if err != nil {
		c.err = err.Error()
		_ = cmd.Process.Kill()
		m.mu.Lock()
		m.conns[name] = c
		m.mu.Unlock()
		return err
	}
	_ = c.notify("notifications/initialized", map[string]any{})
	rawTools, err := c.call(initCtx, "tools/list", map[string]any{})
	if err == nil {
		var list struct {
			Tools []struct {
				Name        string         `json:"name"`
				Description string         `json:"description"`
				InputSchema map[string]any `json:"inputSchema"`
			} `json:"tools"`
		}
		if json.Unmarshal(rawTools, &list) == nil {
			for _, t := range list.Tools {
				schema := t.InputSchema
				if schema == nil {
					schema = map[string]any{"type": "object", "properties": map[string]any{}}
				}
				c.tools = append(c.tools, Tool{
					Server:      name,
					Name:        t.Name,
					FullName:    fmt.Sprintf("mcp__%s__%s", sanitize(name), sanitize(t.Name)),
					Description: fmt.Sprintf("[MCP:%s] %s", name, t.Description),
					InputSchema: schema,
				})
			}
		}
	}
	m.mu.Lock()
	m.conns[name] = c
	m.mu.Unlock()
	return nil
}

func (c *conn) notify(method string, params any) error {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.stdin.Write(append(b, '\n'))
	return err
}

func (c *conn) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan rpcResp, 1)
	c.mu.Lock()
	c.wait[id] = ch
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	_, err := c.stdin.Write(append(b, '\n'))
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case r := <-ch:
		if r.Error != nil {
			return nil, errors.New(r.Error.Message)
		}
		return r.Result, nil
	}
}

func (m *Manager) Tools() []Tool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []Tool
	for _, c := range m.conns {
		if c.err == "" {
			out = append(out, c.tools...)
		}
	}
	return out
}

func (m *Manager) Statuses() []ServerStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []ServerStatus
	for _, c := range m.conns {
		out = append(out, ServerStatus{
			Name:      c.name,
			Connected: c.err == "",
			ToolCount: len(c.tools),
			Error:     c.err,
		})
	}
	return out
}

func (m *Manager) CallTool(ctx context.Context, fullName string, args map[string]any) (string, error) {
	m.mu.RLock()
	var target *conn
	var origName string
	for _, c := range m.conns {
		for _, t := range c.tools {
			if t.FullName == fullName {
				target = c
				origName = t.Name
				break
			}
		}
	}
	m.mu.RUnlock()
	if target == nil {
		return "", fmt.Errorf("未找到 MCP 工具：%s", fullName)
	}
	callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	res, err := target.call(callCtx, "tools/call", map[string]any{"name": origName, "arguments": args})
	if err != nil {
		return "", err
	}
	var out struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if json.Unmarshal(res, &out) == nil && len(out.Content) > 0 {
		var sb strings.Builder
		for _, p := range out.Content {
			if p.Text != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(p.Text)
			}
		}
		if out.IsError {
			return sb.String(), errors.New(sb.String())
		}
		return sb.String(), nil
	}
	return string(res), nil
}

func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.conns {
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
	}
	m.conns = map[string]*conn{}
}
