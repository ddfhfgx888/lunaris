package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"

	"lunaris-cli/internal/agent"
	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"lunaris-cli/internal/mcp"
)

// Server implements an OpenCode-compatible local HTTP+SSE daemon so Lunaris Desktop
// and external clients share the exact same Lunaris Code engine and sessions.
type Server struct {
	Token   string
	Engine  *agent.Engine
	Brand   string
	Default config.AuthConfig

	mu        sync.Mutex
	cancels   map[string]context.CancelFunc
	approvals map[string]chan agent.ApprovalDecision
}

func New(cli *client.Client, mcpMgr *mcp.Manager, token string) *Server {
	cfg := cli.Config()
	return &Server{
		Token:     token,
		Engine:    agent.New(cli, mcpMgr),
		Brand:     cfg.Brand,
		Default:   cfg,
		cancels:   map[string]context.CancelFunc{},
		approvals: map[string]chan agent.ApprovalDecision{},
	}
}

func (s *Server) ListenAndServe(ctx context.Context, addr string) (string, error) {
	if strings.TrimSpace(s.Token) == "" {
		return "", fmt.Errorf("请设置 LUNARIS_SERVE_TOKEN")
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return "", err
	}
	srv := &http.Server{Handler: s.routes()}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	actual := ln.Addr().String()
	// Announce ready URL on stdout for parent processes (e.g., Lunaris Desktop)
	fmt.Printf("LUNARIS_SERVE_READY http://%s\n", actual)
	if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
		return actual, err
	}
	return actual, nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	auth := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if s.Token != "" {
				got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
				if got != s.Token {
					http.Error(w, `{"error":"unauthorized"}`, http.StatusUnauthorized)
					return
				}
			}
			h(w, r)
		}
	}
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, 200, map[string]any{"status": "ok", "engine": "opencode", "version": config.Version})
	})
	mux.HandleFunc("GET /sessions", auth(s.handleListSessions))
	mux.HandleFunc("POST /sessions", auth(s.handleCreateSession))
	mux.HandleFunc("GET /sessions/{id}", auth(s.handleGetSession))
	mux.HandleFunc("DELETE /sessions/{id}", auth(s.handleDeleteSession))
	mux.HandleFunc("POST /sessions/{id}/messages", auth(s.handleMessage))
	mux.HandleFunc("POST /sessions/{id}/approvals", auth(s.handleApproval))
	mux.HandleFunc("POST /sessions/{id}/abort", auth(s.handleAbort))
	return mux
}

func (s *Server) handleListSessions(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, 200, map[string]any{"data": config.ListSessions(50)})
}

func (s *Server) handleCreateSession(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID         string `json:"id"`
		Cwd        string `json:"cwd"`
		Model      string `json:"model"`
		Permission string `json:"permission"`
		Thinking   string `json:"thinking"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	if in.Cwd == "" {
		in.Cwd, _ = os.Getwd()
	}
	if in.Permission == "" {
		in.Permission = "ask"
	}
	if in.Model == "" {
		in.Model = s.Default.Model
	}
	sess := config.NewSession(in.Cwd, in.Model, in.Permission, in.Thinking)
	if in.ID != "" {
		sess.ID = in.ID
	}
	if err := config.SaveSession(sess); err != nil {
		http.Error(w, "invalid session", 400)
		return
	}
	writeJSON(w, 201, sess)
}

func (s *Server) handleGetSession(w http.ResponseWriter, r *http.Request) {
	sess, err := config.LoadSession(r.PathValue("id"))
	if err != nil {
		http.Error(w, `{"error":"not_found"}`, 404)
		return
	}
	writeJSON(w, 200, sess)
}

func (s *Server) handleDeleteSession(w http.ResponseWriter, r *http.Request) {
	_ = config.DeleteSession(r.PathValue("id"))
	w.WriteHeader(204)
}

func (s *Server) handleApproval(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CallID       string `json:"callId"`
		Allow        bool   `json:"allow"`
		AllowSession bool   `json:"allowSession"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || in.CallID == "" {
		http.Error(w, `{"error":"invalid"}`, 400)
		return
	}
	key := r.PathValue("id") + ":" + in.CallID
	s.mu.Lock()
	ch := s.approvals[key]
	delete(s.approvals, key)
	s.mu.Unlock()
	if ch == nil {
		http.Error(w, `{"error":"not_found"}`, 404)
		return
	}
	dec := agent.DecisionDeny
	if in.AllowSession {
		dec = agent.DecisionAllowSession
	} else if in.Allow {
		dec = agent.DecisionAllowOnce
	}
	ch <- dec
	w.WriteHeader(204)
}

func (s *Server) handleAbort(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	cancel := s.cancels[id]
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	w.WriteHeader(204)
}

func (s *Server) handleMessage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var in struct {
		Text        string `json:"text"`
		Cwd         string `json:"cwd"`
		Model       string `json:"model"`
		Permission  string `json:"permission"`
		Thinking    string `json:"thinking"`
		GatewayHost string `json:"gatewayHost"`
		GatewayKey  string `json:"gatewayKey"`
	}
	if json.NewDecoder(r.Body).Decode(&in) != nil || strings.TrimSpace(in.Text) == "" {
		http.Error(w, `{"error":"text required"}`, 400)
		return
	}
	sess, err := config.LoadSession(id)
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, "invalid session", 400)
		return
	}
	if err != nil {
		cwd := in.Cwd
		if cwd == "" {
			cwd, _ = os.Getwd()
		}
		sess = config.NewSession(cwd, in.Model, in.Permission, in.Thinking)
		sess.ID = id
	}
	if in.Cwd != "" && in.Cwd != sess.Cwd {
		http.Error(w, "session workspace mismatch", 409)
		return
	}
	if in.Model != "" {
		sess.Model = in.Model
	}
	if in.Permission != "" {
		sess.Permission = in.Permission
	}
	if in.Thinking != "" {
		sess.Thinking = in.Thinking
	}

	eng := s.Engine
	if in.GatewayHost != "" && in.GatewayKey != "" {
		c := client.NewGateway(config.AuthConfig{
			Host:        strings.TrimRight(in.GatewayHost, "/"),
			AccessToken: in.GatewayKey,
			Brand:       s.Brand,
		})
		eng = agent.New(c, s.Engine.MCP)
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", 500)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(200)

	var writeMu sync.Mutex
	sendSSE := func(event string, data any) {
		b, _ := json.Marshal(data)
		writeMu.Lock()
		fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, string(b))
		flusher.Flush()
		writeMu.Unlock()
	}

	turnCtx, cancel := context.WithCancel(r.Context())
	s.mu.Lock()
	if s.cancels[id] != nil {
		s.mu.Unlock()
		cancel()
		sendSSE("error", map[string]string{"message": "会话正在运行"})
		sendSSE("message.end", map[string]string{"status": "error"})
		return
	}
	s.cancels[id] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.cancels, id)
		s.mu.Unlock()
	}()

	sendSSE("message.start", map[string]any{"engine": "opencode", "sessionId": sess.ID})
	skills := config.DiscoverSkills(sess.Cwd)

	_ = eng.RunTurn(turnCtx, sess, in.Text, s.Brand, skills, func(ev agent.Event) {
		switch ev.Type {
		case agent.EvReasoning:
			sendSSE("thinking.delta", map[string]any{"delta": ev.Delta})
		case agent.EvText:
			sendSSE("text.delta", map[string]any{"delta": ev.Delta})
		case agent.EvToolStart:
			sendSSE("tool.call", map[string]any{"id": ev.CallID, "name": ev.Name, "label": ev.Label, "summary": ev.Summary, "args": ev.Args, "diff": ev.Diff})
		case agent.EvToolDone:
			sendSSE("tool.result", map[string]any{"id": ev.CallID, "name": ev.Name, "summary": ev.Summary, "output": ev.Output, "error": ev.Error})
		case agent.EvError:
			sendSSE("error", map[string]any{"message": ev.Error})
		case agent.EvDone:
			status := "done"
			if ev.Error != "" {
				status = "error"
			}
			sendSSE("message.end", map[string]any{"status": status, "title": sess.Title, "error": ev.Error})
		}
	}, func(ctx context.Context, ev agent.Event) agent.ApprovalDecision {
		key := id + ":" + ev.CallID
		ch := make(chan agent.ApprovalDecision, 1)
		s.mu.Lock()
		s.approvals[key] = ch
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			delete(s.approvals, key)
			s.mu.Unlock()
		}()
		sendSSE("tool.confirm", map[string]any{
			"id":      ev.CallID,
			"name":    ev.Name,
			"label":   ev.Label,
			"summary": ev.Summary,
			"diff":    ev.Diff,
			"reason":  ev.Reason,
		})
		select {
		case <-ctx.Done():
			return agent.DecisionDeny
		case dec := <-ch:
			return dec
		}
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
