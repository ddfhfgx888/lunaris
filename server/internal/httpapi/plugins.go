package httpapi

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

// 插件：管理员定义的一组 MCP 连接器与技能。用户安装时按定义为自己创建连接器（沿用 MCP 的地址校验）。

type pluginServer struct {
	Name       string `json:"name"`
	URL        string `json:"url"`
	HeadersEnc string `json:"headersEnc,omitempty"` // base64 密文，永不回显
}

type pluginRow struct {
	ID, Name, Description, Icon string
	OrgID                       *string
	Servers                     []pluginServer
	SkillIDs                    []string
	CreatedAt                   time.Time
}

const pluginCols = `id::text, org_id::text, name, description, icon, mcp_servers, skill_ids::text[], created_at`

func scanPlugin(row interface{ Scan(...any) error }) (*pluginRow, error) {
	p := &pluginRow{}
	var raw json.RawMessage
	if err := row.Scan(&p.ID, &p.OrgID, &p.Name, &p.Description, &p.Icon, &raw, &p.SkillIDs, &p.CreatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &p.Servers)
	return p, nil
}

func (s *Server) headerNamesOf(enc string) []string {
	names := []string{}
	if enc == "" {
		return names
	}
	b, err := base64.StdEncoding.DecodeString(enc)
	if err != nil {
		return names
	}
	plain, err := s.Vault.Open(b)
	if err != nil {
		return names
	}
	var m map[string]string
	_ = json.Unmarshal([]byte(plain), &m)
	for k := range m {
		names = append(names, k)
	}
	slices.Sort(names)
	return names
}

func (s *Server) pluginJSON(p *pluginRow, withHeaders bool) map[string]any {
	servers := []map[string]any{}
	for _, sv := range p.Servers {
		m := map[string]any{"name": sv.Name, "url": sv.URL}
		if withHeaders {
			m["headerNames"] = s.headerNamesOf(sv.HeadersEnc)
		}
		servers = append(servers, m)
	}
	scope := "org"
	if p.OrgID == nil {
		scope = "platform"
	}
	skills := p.SkillIDs
	if skills == nil {
		skills = []string{}
	}
	return map[string]any{"id": p.ID, "name": p.Name, "description": p.Description, "icon": p.Icon, "scope": scope, "mcpServers": servers, "skillIds": skills, "createdAt": p.CreatedAt}
}

// checkMCPTarget 校验连接器名称与地址（与 POST /mcp 相同的规则）。
func (s *Server) checkMCPTarget(name, raw string) (string, string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if !nameRe.MatchString(name) || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", "连接器名称只能含字母、数字、下划线和连字符（最长 32），地址必须是 http(s) URL"
	}
	if !s.AllowPrivateNet && u.Scheme != "https" {
		return "", "远程 MCP 地址必须使用 https"
	}
	return u.String(), ""
}

// GET /plugins：目录（平台级 + 当前组织），带 installed 标记。
func (s *Server) listPlugins(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT p.id::text, p.org_id::text, p.name, p.description, p.icon, p.mcp_servers, p.skill_ids::text[], p.created_at, up.installed_at
		 FROM plugins p LEFT JOIN user_plugins up ON up.plugin_id=p.id AND up.user_id=$1
		 WHERE p.org_id IS NULL OR p.org_id=$2 ORDER BY p.name`, c.UserID, c.OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		p := &pluginRow{}
		var raw json.RawMessage
		var inst *time.Time
		if rows.Scan(&p.ID, &p.OrgID, &p.Name, &p.Description, &p.Icon, &raw, &p.SkillIDs, &p.CreatedAt, &inst) != nil {
			continue
		}
		_ = json.Unmarshal(raw, &p.Servers)
		m := s.pluginJSON(p, false)
		m["installed"], m["installedAt"] = inst != nil, inst
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// POST /plugins/{id}/install
func (s *Server) installPlugin(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	p, err := scanPlugin(s.DB.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE id::text=$1 AND (org_id IS NULL OR org_id=$2)`, chi.URLParam(r, "id"), c.OrgID))
	if err != nil {
		writeErr(w, http.StatusNotFound, "plugin.not_found", "插件不存在")
		return
	}
	if len(p.Servers) > 0 && s.featureDenied(w, ctx, c.UserID, c.OrgID, "mcp") || len(p.SkillIDs) > 0 && s.featureDenied(w, ctx, c.UserID, c.OrgID, "skills") {
		return
	}
	var already bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM user_plugins WHERE user_id=$1 AND plugin_id=$2)`, c.UserID, p.ID).Scan(&already)
	if already {
		writeErr(w, http.StatusConflict, "plugin.already_installed", "已安装这个插件")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	type made struct {
		id   string
		inst *mcpInstall
	}
	var created []made
	for _, sv := range p.Servers {
		u, msg := s.checkMCPTarget(sv.Name, sv.URL)
		if msg != "" {
			writeErr(w, http.StatusUnprocessableEntity, "plugin.invalid", "插件定义有误："+msg)
			return
		}
		var hdr any
		var headers map[string]string
		if sv.HeadersEnc != "" {
			if b, err := base64.StdEncoding.DecodeString(sv.HeadersEnc); err == nil {
				hdr = b
				if plain, err := s.Vault.Open(b); err == nil {
					_ = json.Unmarshal([]byte(plain), &headers)
				}
			}
		}
		var id string
		if err := tx.QueryRow(ctx,
			`INSERT INTO mcp_installs (scope,owner_id,org_id,name,url,headers_enc,plugin_id) VALUES ('user',$1,$2,$3,$4,$5,$6) RETURNING id`,
			c.UserID, c.OrgID, sv.Name, u, hdr, p.ID).Scan(&id); err != nil {
			writeErr(w, http.StatusConflict, "plugin.conflict", "你已有同名连接器「"+sv.Name+"」，请先删除或改名后再安装")
			return
		}
		created = append(created, made{id, &mcpInstall{ID: id, Name: sv.Name, URL: u, Headers: headers}})
	}
	if _, err := tx.Exec(ctx, `INSERT INTO user_plugins (user_id,plugin_id) VALUES ($1,$2)`, c.UserID, p.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// 技能：只启用平台级或本组织的技能
	_, _ = tx.Exec(ctx,
		`INSERT INTO skill_installs (user_id,skill_id,enabled) SELECT $1, id, true FROM skills WHERE id::text = ANY($2) AND (scope='platform' OR (scope='org' AND org_id=$3))
		 ON CONFLICT (user_id,skill_id) DO UPDATE SET enabled=true`, c.UserID, p.SkillIDs, c.OrgID)
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plugin.install", "plugin", p.ID, map[string]any{"name": p.Name})
	conns, warnings := []map[string]any{}, []string{}
	for _, m := range created {
		conns = append(conns, map[string]any{"id": m.id, "name": m.inst.Name})
		if err := s.refreshTools(ctx, m.id, m.inst); err != nil {
			warnings = append(warnings, "连接器「"+m.inst.Name+"」已创建，但连接失败："+trunc(err.Error(), 200))
		}
	}
	writeJSON(w, http.StatusCreated, map[string]any{"installed": true, "connectors": conns, "warnings": warnings})
}

// DELETE /plugins/{id}/install
func (s *Server) uninstallPlugin(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	tag, _ := tx.Exec(ctx, `DELETE FROM user_plugins WHERE user_id=$1 AND plugin_id::text=$2`, c.UserID, id)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "plugin.not_installed", "没有安装这个插件")
		return
	}
	skills := []string{}
	_ = tx.QueryRow(ctx, `SELECT skill_ids::text[] FROM plugins WHERE id::text=$1`, id).Scan(&skills)
	_, _ = tx.Exec(ctx, `DELETE FROM mcp_installs WHERE owner_id=$1 AND plugin_id::text=$2`, c.UserID, id)
	_, _ = tx.Exec(ctx, `DELETE FROM skill_installs WHERE user_id=$1 AND skill_id::text = ANY($2)`, c.UserID, skills)
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plugin.uninstall", "plugin", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 管理端 ----------

type pluginIn struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Icon        *string `json:"icon"`
	Scope       string  `json:"scope"` // org（默认）| platform（仅平台管理员）
	MCPServers  *[]struct {
		Name    string            `json:"name"`
		URL     string            `json:"url"`
		Headers map[string]string `json:"headers"`
	} `json:"mcpServers"`
	SkillIDs *[]string `json:"skillIds"`
}

// canManagePlugins：平台管理员，或持有 org:write 的组织管理员（只能管理本组织的插件）。
func (s *Server) canManagePlugins(r *http.Request) (platform, org bool) {
	c := claimsOf(r)
	platform = c.PlatformRole == "admin"
	if p, ok := s.perms(r.Context(), c.UserID, c.OrgID); ok && slices.Contains(p, "org:write") {
		org = true
	}
	return
}

func (s *Server) consoleListPlugins(w http.ResponseWriter, r *http.Request) {
	platform, org := s.canManagePlugins(r)
	if !platform && !org {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "没有权限管理插件")
		return
	}
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(), `SELECT `+pluginCols+` FROM plugins WHERE org_id=$1 OR ($2 AND org_id IS NULL) ORDER BY name`, c.OrgID, platform)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if p, err := scanPlugin(rows); err == nil {
			out = append(out, s.pluginJSON(p, true))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// buildPlugin 校验输入并生成存库的服务器 JSON 与技能列表。
func (s *Server) buildPlugin(w http.ResponseWriter, r *http.Request, in *pluginIn, prev []pluginServer) (servers []byte, skills []string, ok bool) {
	c := claimsOf(r)
	bad := func(msg string) ([]byte, []string, bool) {
		writeErr(w, http.StatusBadRequest, "plugin.invalid", msg)
		return nil, nil, false
	}
	list := []pluginServer{}
	if in.MCPServers != nil {
		if len(*in.MCPServers) > 10 {
			return bad("一个插件最多包含 10 个连接器")
		}
		seen := map[string]bool{}
		for _, sv := range *in.MCPServers {
			sv.Name = strings.TrimSpace(sv.Name)
			u, msg := s.checkMCPTarget(sv.Name, sv.URL)
			if msg != "" {
				return bad(msg)
			}
			if seen[sv.Name] {
				return bad("连接器名称重复：" + sv.Name)
			}
			seen[sv.Name] = true
			ps := pluginServer{Name: sv.Name, URL: u}
			if len(sv.Headers) > 0 {
				b, _ := json.Marshal(sv.Headers)
				ps.HeadersEnc = base64.StdEncoding.EncodeToString(s.Vault.Seal(string(b)))
			} else if sv.Headers == nil { // 没提到认证头：地址没变就保留原来的（接口不会把密钥返回给编辑页）
				for _, old := range prev {
					if old.URL == u {
						ps.HeadersEnc = old.HeadersEnc
					}
				}
			}
			list = append(list, ps)
		}
	}
	servers, _ = json.Marshal(list)
	skills = []string{}
	if in.SkillIDs != nil {
		for _, id := range *in.SkillIDs {
			var okSkill bool
			_ = s.DB.QueryRow(r.Context(),
				`SELECT EXISTS(SELECT 1 FROM skills WHERE id::text=$1 AND (scope='platform' OR (scope='org' AND org_id=$2)))`, id, c.OrgID).Scan(&okSkill)
			if !okSkill {
				return bad("技能不存在，或不是平台 / 本组织的技能：" + id)
			}
			if !slices.Contains(skills, id) {
				skills = append(skills, id)
			}
		}
	}
	return servers, skills, true
}

func validPluginText(w http.ResponseWriter, in *pluginIn) bool {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if l := utf8.RuneCountInString(n); l < 1 || l > 60 {
			writeErr(w, http.StatusBadRequest, "plugin.invalid", "插件名称需为 1 到 60 个字")
			return false
		}
		in.Name = &n
	}
	if in.Description != nil && utf8.RuneCountInString(*in.Description) > 500 {
		writeErr(w, http.StatusBadRequest, "plugin.invalid", "描述不超过 500 字")
		return false
	}
	if in.Icon != nil && utf8.RuneCountInString(*in.Icon) > 64 {
		writeErr(w, http.StatusBadRequest, "plugin.invalid", "图标不超过 64 个字符")
		return false
	}
	return true
}

func (s *Server) consoleCreatePlugin(w http.ResponseWriter, r *http.Request) {
	var in pluginIn
	if !decode(w, r, &in) {
		return
	}
	platform, org := s.canManagePlugins(r)
	c := claimsOf(r)
	var orgID *string
	switch in.Scope {
	case "", "org":
		if !org && !platform {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "没有权限管理插件")
			return
		}
		orgID = &c.OrgID
	case "platform":
		if !platform {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "平台级插件需要平台管理员权限")
			return
		}
	default:
		writeErr(w, http.StatusBadRequest, "plugin.invalid", "scope 只能是 org 或 platform")
		return
	}
	if in.Name == nil {
		writeErr(w, http.StatusBadRequest, "plugin.invalid", "插件名称必填")
		return
	}
	if !validPluginText(w, &in) {
		return
	}
	servers, skills, ok := s.buildPlugin(w, r, &in, nil)
	if !ok {
		return
	}
	var id string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO plugins (org_id,name,description,icon,mcp_servers,skill_ids,created_by) VALUES ($1,$2,COALESCE($3,''),COALESCE($4,''),$5,$6::text[]::uuid[],$7) RETURNING id`,
		orgID, *in.Name, in.Description, in.Icon, servers, skills, c.UserID).Scan(&id); err != nil {
		writeErr(w, http.StatusConflict, "plugin.conflict", "已有同名插件")
		return
	}
	s.audit(r, "plugin.create", "plugin", id, map[string]any{"name": *in.Name})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// manageablePlugin 确认插件存在且当前用户有权管理（本组织的，或平台管理员面对平台级的）。
func (s *Server) manageablePlugin(w http.ResponseWriter, r *http.Request) (id string, found bool) {
	platform, org := s.canManagePlugins(r)
	if !platform && !org {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "没有权限管理插件")
		return "", false
	}
	c := claimsOf(r)
	id = chi.URLParam(r, "id")
	var ok bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM plugins WHERE id::text=$1 AND (org_id=$2 OR ($3 AND org_id IS NULL)))`,
		id, c.OrgID, platform).Scan(&ok)
	if !ok {
		writeErr(w, http.StatusNotFound, "plugin.not_found", "插件不存在，或你无权管理它")
		return "", false
	}
	return id, true
}

func (s *Server) consolePutPlugin(w http.ResponseWriter, r *http.Request) {
	var in pluginIn
	if !decode(w, r, &in) {
		return
	}
	id, ok := s.manageablePlugin(w, r)
	if !ok || !validPluginText(w, &in) {
		return
	}
	var servers, skills any
	if in.MCPServers != nil || in.SkillIDs != nil {
		var prev []pluginServer
		if old, err := scanPlugin(s.DB.QueryRow(r.Context(), `SELECT `+pluginCols+` FROM plugins WHERE id::text=$1`, id)); err == nil {
			prev = old.Servers
		}
		sv, sk, ok := s.buildPlugin(w, r, &in, prev)
		if !ok {
			return
		}
		if in.MCPServers != nil {
			servers = sv
		}
		if in.SkillIDs != nil {
			skills = sk
		}
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE plugins SET name=COALESCE($2,name), description=COALESCE($3,description), icon=COALESCE($4,icon),
		   mcp_servers=COALESCE($5::jsonb,mcp_servers), skill_ids=COALESCE($6::text[]::uuid[],skill_ids), updated_at=now() WHERE id::text=$1`,
		id, in.Name, in.Description, in.Icon, servers, skills)
	if err != nil {
		writeErr(w, http.StatusConflict, "plugin.conflict", "已有同名插件")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "plugin.not_found", "插件不存在")
		return
	}
	s.audit(r, "plugin.update", "plugin", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) consoleDeletePlugin(w http.ResponseWriter, r *http.Request) {
	id, ok := s.manageablePlugin(w, r)
	if !ok {
		return
	}
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM plugins WHERE id::text=$1`, id) // 用户已创建的连接器随之删除（外键级联）
	s.audit(r, "plugin.delete", "plugin", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
