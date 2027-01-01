package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	DefaultHost = "https://www.lunariscloud.com"
	Version     = "2.0.0"
)

// AuthConfig persists device-code credentials and user CLI defaults in ~/.lunaris/auth.json (0600).
type AuthConfig struct {
	Host             string    `json:"host"`
	AccessToken      string    `json:"accessToken,omitempty"`
	RefreshToken     string    `json:"refreshToken,omitempty"`
	ExpiresAt        time.Time `json:"expiresAt,omitempty"`
	RefreshExpiresAt time.Time `json:"refreshExpiresAt,omitempty"`
	Email            string    `json:"email,omitempty"`
	Name             string    `json:"name,omitempty"`
	Plan             string    `json:"plan,omitempty"`
	Model            string    `json:"model,omitempty"`
	Thinking         string    `json:"thinking,omitempty"`
	Permission       string    `json:"permission,omitempty"` // plan | ask | auto | turbo
	Brand            string    `json:"brand,omitempty"`
}

// ToolCallRecord stores one tool call executed during a turn.
type ToolCallRecord struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Args    string `json:"args"`
	Summary string `json:"summary,omitempty"`
	Diff    string `json:"diff,omitempty"`
	Output  string `json:"output,omitempty"`
	Error   string `json:"error,omitempty"`
	Status  string `json:"status"` // running | done | error | denied
}

// Message is one chat message stored inside a persistent session.
type Message struct {
	ID        string           `json:"id"`
	Role      string           `json:"role"` // user | assistant | tool
	Content   string           `json:"content"`
	Reasoning string           `json:"reasoning,omitempty"`
	ToolCalls []ToolCallRecord `json:"toolCalls,omitempty"`
	ToolID    string           `json:"toolCallId,omitempty"`
	ToolName  string           `json:"toolName,omitempty"`
	CreatedAt time.Time        `json:"createdAt"`
}

// Session persists a Lunaris Code conversation in ~/.lunaris/sessions/<id>.json (shared with Desktop).
type Session struct {
	OpenCodeID   string    `json:"openCodeId,omitempty"`
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	Cwd          string    `json:"cwd"`
	Model        string    `json:"model"`
	Permission   string    `json:"permission"`
	Thinking     string    `json:"thinking,omitempty"`
	TouchedFiles []string  `json:"touchedFiles,omitempty"`
	Messages     []Message `json:"messages"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// MCPServerConfig represents one stdio MCP server in ~/.lunaris/mcp.json or <cwd>/.mcp.json.
type MCPServerConfig struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Enabled *bool             `json:"enabled,omitempty"`
}

// MCPFile mirrors Claude Code / OpenCode .mcp.json format.
type MCPFile struct {
	MCPServers map[string]MCPServerConfig `json:"mcpServers"`
}

// SkillDoc holds a discovered SKILL.md entry.
type SkillDoc struct {
	Name    string
	Path    string
	Content string
}

func HomeDir() string {
	if custom := strings.TrimSpace(os.Getenv("LUNARIS_HOME")); custom != "" {
		return custom
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return ".lunaris"
	}
	return filepath.Join(h, ".lunaris")
}

func AuthPath() string {
	return filepath.Join(HomeDir(), "auth.json")
}

func LegacyCodePath() string {
	return filepath.Join(HomeDir(), "code.json")
}

func SessionsDir() string {
	return filepath.Join(HomeDir(), "sessions")
}

func EnsureDirs() error {
	if err := os.MkdirAll(HomeDir(), 0o700); err != nil {
		return err
	}
	return os.MkdirAll(SessionsDir(), 0o700)
}

func LoadAuth() AuthConfig {
	cfg := AuthConfig{
		Host:       DefaultHost,
		Permission: "ask",
		Brand:      "Lunaris",
	}
	if b, err := os.ReadFile(AuthPath()); err == nil {
		_ = json.Unmarshal(b, &cfg)
	} else if b, err := os.ReadFile(LegacyCodePath()); err == nil {
		var legacy struct {
			Host  string `json:"host"`
			Model string `json:"model"`
		}
		if json.Unmarshal(b, &legacy) == nil {
			if legacy.Host != "" {
				cfg.Host = legacy.Host
			}
			if legacy.Model != "" {
				cfg.Model = legacy.Model
			}
		}
	}
	if envHost := strings.TrimSpace(os.Getenv("LUNARIS_HOST")); envHost != "" {
		if host := strings.TrimRight(envHost, "/"); host != cfg.Host {
			cfg = AuthConfig{Host: host}
		}
	}
	if cfg.Host == "" {
		cfg.Host = DefaultHost
	}
	cfg.Host = strings.TrimRight(cfg.Host, "/")
	if cfg.Permission == "" {
		cfg.Permission = "ask"
	}
	if cfg.Brand == "" {
		cfg.Brand = "Lunaris"
	}
	return cfg
}

func SaveAuth(cfg AuthConfig) error {
	if err := EnsureDirs(); err != nil {
		return err
	}
	cfg.Host = strings.TrimRight(cfg.Host, "/")
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := AuthPath() + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, AuthPath())
}

func ClearAuthTokens(cfg *AuthConfig) error {
	cfg.AccessToken = ""
	cfg.RefreshToken = ""
	cfg.ExpiresAt = time.Time{}
	cfg.RefreshExpiresAt = time.Time{}
	cfg.Email = ""
	cfg.Name = ""
	cfg.Plan = ""
	return SaveAuth(*cfg)
}

func (c AuthConfig) HasSession() bool {
	if strings.TrimSpace(os.Getenv("LUNARIS_AGENT_TOKEN")) != "" {
		return true
	}
	return strings.TrimSpace(c.AccessToken) != "" || strings.TrimSpace(c.RefreshToken) != ""
}

func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + hex.EncodeToString(b)
}

func NewSession(cwd, model, perm, thinking string) *Session {
	now := time.Now()
	return &Session{
		ID:         NewID("ses_"),
		Title:      "新会话",
		Cwd:        cwd,
		Model:      model,
		Permission: perm,
		Thinking:   thinking,
		Messages:   []Message{},
		CreatedAt:  now,
		UpdatedAt:  now,
	}
}

var validID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)

func SaveSession(s *Session) error {
	if s == nil || !validID.MatchString(s.ID) {
		return os.ErrInvalid
	}
	if err := EnsureDirs(); err != nil {
		return err
	}
	s.UpdatedAt = time.Now()
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	p := filepath.Join(SessionsDir(), s.ID+".json")
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func LoadSession(id string) (*Session, error) {
	if !validID.MatchString(id) {
		return nil, os.ErrInvalid
	}
	b, err := os.ReadFile(filepath.Join(SessionsDir(), id+".json"))
	if err != nil {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	if s.ID != id {
		return nil, os.ErrInvalid
	}
	return &s, nil
}

func DeleteSession(id string) error {
	if !validID.MatchString(id) {
		return os.ErrInvalid
	}
	return os.Remove(filepath.Join(SessionsDir(), id+".json"))
}

func ListSessions(limit int) []*Session {
	entries, err := os.ReadDir(SessionsDir())
	if err != nil {
		return nil
	}
	var out []*Session
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if s, err := LoadSession(id); err == nil {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// LoadMCPConfigs merges global ~/.lunaris/mcp.json and workspace <cwd>/.mcp.json.
func LoadMCPConfigs(cwd string) map[string]MCPServerConfig {
	merged := map[string]MCPServerConfig{}
	paths := []string{
		filepath.Join(HomeDir(), "mcp.json"),
	}
	if os.Getenv("LUNARIS_TRUST_PROJECT_MCP") == "1" {
		paths = append(paths, filepath.Join(cwd, ".mcp.json"))
	}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var f MCPFile
		if json.Unmarshal(b, &f) == nil && len(f.MCPServers) > 0 {
			for k, v := range f.MCPServers {
				if v.Enabled != nil && !*v.Enabled {
					delete(merged, k)
					continue
				}
				if strings.TrimSpace(v.Command) != "" {
					merged[k] = v
				}
			}
		}
	}
	return merged
}

// LoadProjectInstructions reads AGENTS.md / LUNARIS.md / CLAUDE.md from cwd (capped at 16 KiB).
func LoadProjectInstructions(cwd string) string {
	var parts []string
	total := 0
	for _, name := range []string{"LUNARIS.md", "AGENTS.md", "CLAUDE.md"} {
		b, err := os.ReadFile(filepath.Join(cwd, name))
		if err != nil || len(b) == 0 {
			continue
		}
		s := strings.TrimSpace(string(b))
		if len(s) > 6000 {
			s = s[:6000] + "\n…(已截断)"
		}
		if total+len(s) > 16384 {
			break
		}
		parts = append(parts, "# "+name+"\n"+s)
		total += len(s)
	}
	return strings.Join(parts, "\n\n")
}

// DiscoverSkills scans ~/.lunaris/skills/*/SKILL.md and <cwd>/.agents/skills/*/SKILL.md.
func DiscoverSkills(cwd string) []SkillDoc {
	var out []SkillDoc
	seen := map[string]bool{}
	roots := []string{
		filepath.Join(cwd, ".agents", "skills"),
		filepath.Join(cwd, ".lunaris", "skills"),
		filepath.Join(HomeDir(), "skills"),
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || seen[e.Name()] {
				continue
			}
			sp := filepath.Join(root, e.Name(), "SKILL.md")
			b, err := os.ReadFile(sp)
			if err != nil || len(b) == 0 || len(b) > 24576 {
				continue
			}
			seen[e.Name()] = true
			out = append(out, SkillDoc{
				Name:    e.Name(),
				Path:    sp,
				Content: strings.TrimSpace(string(b)),
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
