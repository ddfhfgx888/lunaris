package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/mcp"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,31}$`)

type mcpInstall struct {
	ID       string
	Name     string
	URL      string
	Headers  map[string]string
	Policies map[string]string
	Tools    []mcp.Tool
}

func (s *Server) mcpClient(in *mcpInstall) *mcp.Client {
	return &mcp.Client{URL: in.URL, Headers: in.Headers, HTTP: netguard.Client(60*time.Second, s.AllowPrivateNet)}
}

// loadMCP 取出指定且当前用户有权使用的、已启用的连接器。
func (s *Server) loadMCP(ctx context.Context, uid, orgID string, ids []string) []*mcpInstall {
	if len(ids) == 0 {
		return nil
	}
	rows, err := s.DB.Query(ctx,
		`SELECT id, name, url, headers_enc, tool_policies, tools_cache FROM mcp_installs
		 WHERE id = ANY($1::uuid[]) AND enabled AND run_mode='remote' AND (owner_id=$2 OR (scope='org' AND org_id=$3))`, ids, uid, orgID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []*mcpInstall
	for rows.Next() {
		in := &mcpInstall{}
		var hdr []byte
		var pol, tools []byte
		if rows.Scan(&in.ID, &in.Name, &in.URL, &hdr, &pol, &tools) != nil {
			continue
		}
		if len(hdr) > 0 {
			if plain, err := s.Vault.Open(hdr); err == nil {
				_ = json.Unmarshal([]byte(plain), &in.Headers)
			}
		}
		_ = json.Unmarshal(pol, &in.Policies)
		_ = json.Unmarshal(tools, &in.Tools)
		out = append(out, in)
	}
	return out
}

var badName = regexp.MustCompile(`[^A-Za-z0-9_-]`)

// mcpToolName 生成 mcp__{服务器}__{工具}，限 64 字符（OpenAI 兼容接口的常见上限）。
func mcpToolName(server, tool string) string {
	n := "mcp__" + badName.ReplaceAllString(server, "_") + "__" + badName.ReplaceAllString(tool, "_")
	if len(n) > 64 {
		sum := sha256.Sum256([]byte(n))
		n = n[:55] + "_" + hex.EncodeToString(sum[:])[:8]
	}
	return n
}

// mcpTools 把连接器的工具变成可调用的 serverTool；默认每次调用需要用户确认（autoApprove 时放行策略为“询问”的工具）。
func (s *Server) mcpTools(installs []*mcpInstall, autoApprove bool) map[string]serverTool {
	out := map[string]serverTool{}
	for _, in := range installs {
		for _, t := range in.Tools {
			policy := in.Policies[t.Name]
			if policy == "deny" {
				continue
			}
			in, t := in, t
			var schema any = map[string]any{"type": "object", "properties": map[string]any{}}
			if len(t.InputSchema) > 0 {
				_ = json.Unmarshal(t.InputSchema, &schema)
			}
			name := mcpToolName(in.Name, t.Name)
			out[name] = serverTool{
				def:     gateway.ToolDef{Name: name, Description: trunc(fmt.Sprintf("[%s] %s", in.Name, t.Description), 1000), Parameters: schema},
				confirm: policy != "allow" && !autoApprove, // 用户选择自动放行时，“每次询问”的工具不再弹确认；deny 已在上面跳过
				label:   in.Name + " · " + t.Name,
				run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
					c := s.mcpClient(in)
					if err := c.Initialize(ctx); err != nil {
						return "", err
					}
					text, isErr, err := c.CallTool(ctx, t.Name, args)
					if err != nil {
						return "", err
					}
					if isErr {
						return "", fmt.Errorf("%s", trunc(text, 2000))
					}
					return trunc(text, 20000), nil
				},
			}
		}
	}
	return out
}

// ---------- 用户接口 ----------

func (s *Server) listMCP(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, scope, name, url, run_mode, enabled, tool_policies, tools_cache, last_error, owner_id=$1, headers_enc
		 FROM mcp_installs WHERE owner_id=$1 OR (scope='org' AND org_id=$2) ORDER BY created_at`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, scope, name, u, mode, lastErr string
		var en, mine bool
		var pol, tools json.RawMessage
		var hdr []byte
		if rows.Scan(&id, &scope, &name, &u, &mode, &en, &pol, &tools, &lastErr, &mine, &hdr) != nil {
			continue
		}
		var hnames []string
		if len(hdr) > 0 && mine {
			if plain, err := s.Vault.Open(hdr); err == nil {
				var m map[string]string
				_ = json.Unmarshal([]byte(plain), &m)
				for k := range m {
					hnames = append(hnames, k)
				}
				slices.Sort(hnames)
			}
		}
		out = append(out, map[string]any{"id": id, "scope": scope, "name": name, "url": u, "runMode": mode, "enabled": en,
			"toolPolicies": pol, "tools": tools, "lastError": lastErr, "mine": mine, "headerNames": hnames})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// refreshTools 连接服务器并更新工具列表；失败时记录原因。
func (s *Server) refreshTools(ctx context.Context, id string, in *mcpInstall) error {
	c := s.mcpClient(in)
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err := c.Initialize(cctx)
	var tools []mcp.Tool
	if err == nil {
		tools, err = c.ListTools(cctx)
	}
	if err != nil {
		_, _ = s.DB.Exec(ctx, `UPDATE mcp_installs SET last_error=$2 WHERE id=$1`, id, trunc(err.Error(), 300))
		return err
	}
	b, _ := json.Marshal(tools)
	_, _ = s.DB.Exec(ctx, `UPDATE mcp_installs SET tools_cache=$2, last_error='' WHERE id=$1`, id, b)
	return nil
}

// insertMCP 保存一个远程连接器；请求头（含令牌）整体用 Vault 加密后入库，永不回显。catalogID 非空表示从市场安装。
func (s *Server) insertMCP(ctx context.Context, uid, orgID, scope, name, rawURL string, headers map[string]string, catalogID string) (string, error) {
	var hdr any
	if len(headers) > 0 {
		b, _ := json.Marshal(headers)
		hdr = s.Vault.Seal(string(b))
	}
	var cid any
	if catalogID != "" {
		cid = catalogID
	}
	var id string
	err := s.DB.QueryRow(ctx,
		`INSERT INTO mcp_installs (scope,owner_id,org_id,name,url,headers_enc,catalog_id) VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING id`,
		scope, uid, orgID, name, rawURL, hdr, cid).Scan(&id)
	return id, err
}

func (s *Server) createMCP(w http.ResponseWriter, r *http.Request) {
	if s.featureDenied(w, r.Context(), claimsOf(r).UserID, claimsOf(r).OrgID, "mcp") {
		return
	}
	var in struct {
		Name    string            `json:"name"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
		Scope   string            `json:"scope"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	u, err := url.Parse(strings.TrimSpace(in.URL))
	if !nameRe.MatchString(in.Name) || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		writeErr(w, http.StatusBadRequest, "mcp.invalid", "名称只能含字母、数字、下划线和连字符（最长 32），地址必须是 http(s) URL")
		return
	}
	if !s.AllowPrivateNet && u.Scheme != "https" {
		writeErr(w, http.StatusBadRequest, "mcp.invalid", "远程 MCP 地址必须使用 https")
		return
	}
	c := claimsOf(r)
	scope := "user"
	if in.Scope == "org" {
		if p, ok := s.perms(r.Context(), c.UserID, c.OrgID); !ok || !slices.Contains(p, "org:write") {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "共享给组织需要组织管理权限")
			return
		}
		scope = "org"
	}
	id, err := s.insertMCP(r.Context(), c.UserID, c.OrgID, scope, in.Name, u.String(), in.Headers, "")
	if err != nil {
		writeErr(w, http.StatusConflict, "mcp.conflict", "已有同名连接器")
		return
	}
	s.audit(r, "mcp.install", "mcp", id, map[string]any{"name": in.Name, "url": u.Host, "scope": scope})
	inst := &mcpInstall{ID: id, Name: in.Name, URL: u.String(), Headers: in.Headers}
	res := map[string]any{"id": id}
	if err := s.refreshTools(r.Context(), id, inst); err != nil {
		res["warning"] = "已保存，但连接失败：" + trunc(err.Error(), 200)
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) testMCP(w http.ResponseWriter, r *http.Request) {
	if s.featureDenied(w, r.Context(), claimsOf(r).UserID, claimsOf(r).OrgID, "mcp") {
		return
	}
	id := chi.URLParam(r, "id")
	in := s.loadOwnMCP(r, id)
	if in == nil {
		writeErr(w, http.StatusNotFound, "mcp.not_found", "连接器不存在")
		return
	}
	if err := s.refreshTools(r.Context(), id, in); err != nil {
		writeErr(w, http.StatusBadGateway, "mcp.connect_failed", "连接失败："+trunc(err.Error(), 200))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) loadOwnMCP(r *http.Request, id string) *mcpInstall {
	c := claimsOf(r)
	var in mcpInstall
	var hdr []byte
	if s.DB.QueryRow(r.Context(), `SELECT id, name, url, headers_enc FROM mcp_installs WHERE id=$1 AND owner_id=$2`, id, c.UserID).Scan(&in.ID, &in.Name, &in.URL, &hdr) != nil {
		return nil
	}
	if len(hdr) > 0 {
		if plain, err := s.Vault.Open(hdr); err == nil {
			_ = json.Unmarshal([]byte(plain), &in.Headers)
		}
	}
	return &in
}

func (s *Server) patchMCP(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled      *bool             `json:"enabled"`
		ToolPolicies map[string]string `json:"toolPolicies"`
	}
	if !decode(w, r, &in) {
		return
	}
	for _, p := range in.ToolPolicies {
		if p != "allow" && p != "ask" && p != "deny" {
			writeErr(w, http.StatusBadRequest, "mcp.invalid", "工具策略只能是 allow / ask / deny")
			return
		}
	}
	var pol any
	if in.ToolPolicies != nil {
		b, _ := json.Marshal(in.ToolPolicies)
		pol = b
	}
	tag, _ := s.DB.Exec(r.Context(),
		`UPDATE mcp_installs SET enabled=COALESCE($3,enabled), tool_policies=COALESCE($4::jsonb,tool_policies) WHERE id=$1 AND owner_id=$2`,
		chi.URLParam(r, "id"), claimsOf(r).UserID, in.Enabled, pol)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "mcp.not_found", "连接器不存在或不是你安装的")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteMCP(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM mcp_installs WHERE id=$1 AND owner_id=$2`, id, claimsOf(r).UserID)
	s.audit(r, "mcp.remove", "mcp", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 工具调用确认 ----------

type approval struct {
	userID string
	ch     chan bool
}

// awaitApproval 向客户端发出确认请求并等待用户决定（最长 3 分钟，超时视为拒绝）。
func (s *Server) awaitApproval(ctx context.Context, env *toolEnv, ev emitter, callID, name, label string, args json.RawMessage) bool {
	key := env.chatID + ":" + callID
	a := &approval{userID: env.userID, ch: make(chan bool, 1)}
	s.approvals.Store(key, a)
	defer s.approvals.Delete(key)
	if env.kind == "thread" { // 子线程等用户确认期间算 waiting，结束后恢复 running
		env.s.threadWaitingConfirm(ctx, env.chatID, label)
		defer env.s.threadResumeRunning(ctx, env.chatID)
	}
	ev.send("tool.confirm", map[string]any{"id": callID, "name": name, "label": label, "args": args})
	select {
	case ok := <-a.ch:
		return ok
	case <-time.After(3 * time.Minute):
		return false
	case <-ctx.Done():
		return false
	}
}

func (s *Server) answerApproval(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CallID string `json:"callId"`
		Allow  bool   `json:"allow"`
	}
	if !decode(w, r, &in) {
		return
	}
	v, ok := s.approvals.Load(chi.URLParam(r, "id") + ":" + in.CallID)
	if !ok || v.(*approval).userID != claimsOf(r).UserID {
		writeErr(w, http.StatusNotFound, "approval.not_found", "没有待确认的调用（可能已超时）")
		return
	}
	select {
	case v.(*approval).ch <- in.Allow:
	default:
	}
	w.WriteHeader(http.StatusNoContent)
}
