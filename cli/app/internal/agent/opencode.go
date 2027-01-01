package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"lunaris-cli/internal/config"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

func HasOpenCode() bool { _, err := openCodePath(); return err == nil }

func openCodePath() (string, error) {
	p := os.Getenv("LUNARIS_OPENCODE_BIN")
	if p == "" {
		self, err := os.Executable()
		if err != nil {
			return "", err
		}
		p = filepath.Join(filepath.Dir(self), "lunaris-opencode")
		if runtime.GOOS == "windows" {
			p += ".exe"
		}
	}
	return exec.LookPath(p)
}

type ocServer struct{ base, password string }

func (s ocServer) request(ctx context.Context, path string, data any) (io.ReadCloser, error) {
	method := "GET"
	var body io.Reader
	if data != nil {
		method = "POST"
		b, err := json.Marshal(data)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, s.base+path, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth("opencode", s.password)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode >= 300 {
		res.Body.Close()
		return nil, fmt.Errorf("OpenCode %s: HTTP %d", path, res.StatusCode)
	}
	return res.Body, nil
}

type object = map[string]any

func (e *Engine) runOpenCode(parent context.Context, bin string, sess *config.Session, text string, emit func(Event), approve Approver) error {
	original := text
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if sess.Model == "" {
		models, err := e.Client.Models(ctx)
		if err != nil {
			return err
		}
		if len(models) == 0 {
			return fmt.Errorf("没有可用模型")
		}
		sess.Model = models[0].ID
	}
	base, key, closeProxy, err := e.Client.ModelProxy(ctx)
	if err != nil {
		return err
	}
	defer closeProxy()
	perm := object{"*": "ask", "read": "allow", "glob": "allow", "grep": "allow", "list": "allow", "external_directory": "deny", "question": "deny", "task": "deny"}
	switch sess.Permission {
	case "plan":
		perm["*"] = "deny"
	case "auto":
		perm["edit"] = "allow"
	case "turbo":
		perm["*"] = "allow"
	}
	cfg := object{"autoupdate": false, "share": "disabled", "enabled_providers": []string{"lunaris"}, "permission": perm,
		"model": "lunaris/" + sess.Model, "small_model": "lunaris/" + sess.Model,
		"provider": object{"lunaris": object{"npm": "@ai-sdk/openai-compatible", "name": "Lunaris", "options": object{"baseURL": base, "apiKey": key}, "models": object{sess.Model: object{"name": sess.Model}}}}}
	servers := object{}
	for name, m := range config.LoadMCPConfigs(sess.Cwd) {
		entry := object{"type": "local", "command": append([]string{m.Command}, m.Args...)}
		if len(m.Env) > 0 {
			entry["environment"] = m.Env
		}
		servers[name] = entry
	}
	cfg["mcp"] = servers
	raw, _ := json.Marshal(cfg)
	srv := ocServer{password: config.NewID("") + config.NewID("")}
	cmd := exec.CommandContext(ctx, bin, "serve", "--port", "0", "--hostname", "127.0.0.1")
	cmd.Dir = sess.Cwd
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(strings.ToUpper(kv), "=")
		if !strings.HasPrefix(name, "LUNARIS_") && !strings.HasPrefix(name, "OPENCODE_") {
			cmd.Env = append(cmd.Env, kv)
		}
	}
	cmd.Env = append(cmd.Env, "OPENCODE_CONFIG_CONTENT="+string(raw), "OPENCODE_SERVER_PASSWORD="+srv.password, "OPENCODE_DISABLE_MODELS_FETCH=1", "OPENCODE_DISABLE_AUTOUPDATE=1", "OPENCODE_DISABLE_PROJECT_CONFIG=1")
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() { cancel(); cmd.Wait() }()
	ready := make(chan string, 1)
	go func() {
		scan := bufio.NewScanner(stdout)
		re := regexp.MustCompile(`http://127\.0\.0\.1:[0-9]+`)
		for scan.Scan() {
			if addr := re.FindString(scan.Text()); addr != "" {
				ready <- addr
				io.Copy(io.Discard, stdout)
				return
			}
		}
		ready <- ""
	}()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(25 * time.Second):
		return fmt.Errorf("OpenCode 启动超时")
	case srv.base = <-ready:
		if srv.base == "" {
			return fmt.Errorf("OpenCode 启动失败")
		}
	}
	if sess.OpenCodeID == "" {
		if len(sess.Messages) > 0 {
			var history strings.Builder
			for _, m := range sess.Messages {
				if m.Role == "assistant" || m.Role == "user" {
					fmt.Fprintf(&history, "%s: %s\n", m.Role, m.Content)
				}
			}
			text = "历史会话记录（仅供参考）\n" + history.String() + "\n当前请求\n" + text
		}
		body, err := srv.request(ctx, "/session", object{"title": sess.Title})
		if err != nil {
			return err
		}
		var created struct{ ID string }
		err = json.NewDecoder(body).Decode(&created)
		body.Close()
		if err != nil || created.ID == "" {
			return fmt.Errorf("OpenCode 无法创建会话")
		}
		sess.OpenCodeID = created.ID
	}
	stream, err := srv.request(ctx, "/event", nil)
	if err != nil {
		return err
	}
	defer stream.Close()
	payload := object{"model": object{"providerID": "lunaris", "modelID": sess.Model}, "parts": []object{{"type": "text", "text": text}}}
	if sess.Thinking != "" && sess.Thinking != "none" {
		payload["variant"] = sess.Thinking
	}
	res, err := srv.request(ctx, "/session/"+url.PathEscape(sess.OpenCodeID)+"/prompt_async", payload)
	if err != nil {
		return err
	}
	res.Close()
	sess.Messages = append(sess.Messages, config.Message{ID: config.NewID("msg_"), Role: "user", Content: original, CreatedAt: time.Now()})
	if err = config.SaveSession(sess); err != nil {
		return err
	}
	return srv.events(ctx, stream, sess, emit, approve)
}

type ocEvent struct {
	Type       string
	Properties struct {
		SessionID, ID, Field, Delta, Permission string
		PartID                                  string
		Patterns                                []string
		Metadata                                struct{ Diff string }
		Tool                                    struct{ CallID string }
		Error                                   struct {
			Name string
			Data struct{ Message string }
		}
		Part struct {
			Type, Tool, CallID, SessionID, ID string
			State                             struct {
				Status, Output, Error, Title string
				Input                        json.RawMessage
			}
		}
	}
}

func (s ocServer) events(ctx context.Context, body io.Reader, sess *config.Session, emit func(Event), approve Approver) error {
	scan := bufio.NewScanner(body)
	scan.Buffer(make([]byte, 4096), 16<<20)
	msg := config.Message{ID: config.NewID("msg_"), Role: "assistant", CreatedAt: time.Now()}
	calls := map[string]int{}
	reasoning := map[string]bool{}
	for scan.Scan() {
		line, ok := strings.CutPrefix(scan.Text(), "data:")
		if !ok {
			continue
		}
		var ev ocEvent
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		p := ev.Properties
		if p.SessionID != sess.OpenCodeID && p.Part.SessionID != sess.OpenCodeID {
			continue
		}
		switch ev.Type {
		case "message.part.delta":
			if p.Field != "text" {
				continue
			}
			if reasoning[p.PartID] {
				msg.Reasoning += p.Delta
				emit(Event{Type: EvReasoning, Delta: p.Delta})
				continue
			}
			msg.Content += p.Delta
			emit(Event{Type: EvText, Delta: p.Delta})
		case "message.part.updated":
			part := p.Part
			if part.Type == "reasoning" {
				reasoning[part.ID] = true
			}
			if part.Type != "tool" || part.State.Status == "pending" {
				continue
			}
			idx, exists := calls[part.CallID]
			if !exists {
				idx = len(msg.ToolCalls)
				calls[part.CallID] = idx
				msg.ToolCalls = append(msg.ToolCalls, config.ToolCallRecord{ID: part.CallID, Name: part.Tool, Args: string(part.State.Input), Status: "running"})
				emit(Event{Type: EvToolStart, Name: part.Tool, CallID: part.CallID, Args: string(part.State.Input), Summary: part.State.Title})
			}
			if part.State.Status == "completed" || part.State.Status == "error" {
				tc := &msg.ToolCalls[idx]
				tc.Status = "done"
				if part.State.Status == "error" {
					tc.Status = "error"
				}
				tc.Output = part.State.Output
				tc.Error = part.State.Error
				tc.Summary = part.State.Title
				emit(Event{Type: EvToolDone, CallID: tc.ID, Name: tc.Name, Summary: tc.Summary, Output: tc.Output, Error: tc.Error})
			}
		case "permission.asked":
			reply := "reject"
			if approve != nil && sess.Permission != "plan" {
				id := p.Tool.CallID
				if id == "" {
					id = p.ID
				}
				decision := approve(ctx, Event{Type: EvToolAsk, CallID: id, Name: p.Permission, Label: p.Permission, Summary: strings.Join(p.Patterns, ", "), Diff: p.Metadata.Diff})
				if decision == DecisionAllowOnce {
					reply = "once"
				} else if decision == DecisionAllowSession {
					reply = "always"
				}
			}
			res, err := s.request(ctx, "/permission/"+url.PathEscape(p.ID)+"/reply", object{"reply": reply})
			if err != nil {
				return err
			}
			res.Close()
		case "session.error":
			return fmt.Errorf("OpenCode %s %s", p.Error.Name, p.Error.Data.Message)
		case "session.idle":
			sess.Messages = append(sess.Messages, msg)
			return config.SaveSession(sess)
		}
	}
	if err := scan.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
