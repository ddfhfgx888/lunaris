package httpapi

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
)

const roleAdmin = "00000000-0000-0000-0000-0000000000a2"

// orgCreationCfg 控制平台是否允许普通用户自助创建团队组织，及每人作为所有者可创建的上限。
type orgCreationCfg struct {
	Enabled    bool `json:"enabled"`
	MaxPerUser int  `json:"maxPerUser"`
}

func defaultOrgCreation() orgCreationCfg {
	return orgCreationCfg{Enabled: true, MaxPerUser: 5}
}

func (s *Server) orgCreationPolicy(ctx context.Context) orgCreationCfg {
	cfg := defaultOrgCreation()
	var raw json.RawMessage
	if s.DB == nil || s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='org_creation'`).Scan(&raw) != nil {
		return cfg
	}
	var in struct {
		Enabled    *bool `json:"enabled"`
		MaxPerUser *int  `json:"maxPerUser"`
	}
	if json.Unmarshal(raw, &in) == nil {
		if in.Enabled != nil {
			cfg.Enabled = *in.Enabled
		}
		if in.MaxPerUser != nil && *in.MaxPerUser >= 0 && *in.MaxPerUser <= 100 {
			cfg.MaxPerUser = *in.MaxPerUser
		}
	}
	return cfg
}

func validateOrgCreation(v json.RawMessage) (json.RawMessage, string) {
	cfg := defaultOrgCreation()
	var in struct {
		Enabled    *bool `json:"enabled"`
		MaxPerUser *int  `json:"maxPerUser"`
	}
	if json.Unmarshal(v, &in) != nil {
		return nil, "org_creation 必须是 JSON 对象"
	}
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if in.MaxPerUser != nil {
		if *in.MaxPerUser < 1 || *in.MaxPerUser > 100 {
			return nil, "每人最多创建组织数需在 1–100 之间"
		}
		cfg.MaxPerUser = *in.MaxPerUser
	}
	b, _ := json.Marshal(cfg)
	return b, ""
}

// orgPolicy 存储在 organizations.settings 中的组织治理策略。
type orgPolicy struct {
	SystemPrompt        string `json:"systemPrompt"`
	AllowMemberShare    *bool  `json:"allowMemberShare,omitempty"`
	MonthlyBudgetMicro  int64  `json:"monthlyBudgetMicro,omitempty"`
	DefaultInviteRoleID string `json:"defaultInviteRoleId,omitempty"`
	DisabledFeatures    []string        `json:"disabledFeatures,omitempty"`
	DisabledModels      []string        `json:"disabledModels,omitempty"`
	Setup               json.RawMessage `json:"setup,omitempty"` // 开通引导的进度（team_api.go）
}

func (p orgPolicy) memberShareAllowed() bool {
	return p.AllowMemberShare == nil || *p.AllowMemberShare
}

func (p orgPolicy) publicJSON() map[string]any {
	return map[string]any{
		"systemPrompt":        p.SystemPrompt,
		"allowMemberShare":    p.memberShareAllowed(),
		"monthlyBudgetAmount": amtOf(p.MonthlyBudgetMicro),
		"defaultInviteRoleId": p.DefaultInviteRoleID,
		"disabledFeatures":    nonNil(p.DisabledFeatures),
		"disabledModels":      nonNil(p.DisabledModels),
	}
}

func (s *Server) loadOrgPolicy(ctx context.Context, orgID string) (typ string, pol orgPolicy) {
	var raw json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT type, settings FROM organizations WHERE id=$1`, orgID).Scan(&typ, &raw) != nil {
		return "", orgPolicy{}
	}
	_ = json.Unmarshal(raw, &pol)
	return typ, pol
}

// orgSystemPrompt 返回当前团队组织配置的统一系统提示词（仅团队组织生效）。
func (s *Server) orgSystemPrompt(ctx context.Context, orgID string) string {
	typ, pol := s.loadOrgPolicy(ctx, orgID)
	if typ != "team" {
		return ""
	}
	p := strings.TrimSpace(pol.SystemPrompt)
	if p == "" {
		return ""
	}
	return "【组织规范与团队指令】\n" + p
}

// canShareToOrg 判断成员是否可以把资源设为组织共享（个人空间不限制；关闭成员共享时要求持有 org:write）。
func (s *Server) canShareToOrg(ctx context.Context, userID, orgID string) bool {
	typ, pol := s.loadOrgPolicy(ctx, orgID)
	if typ != "team" || pol.memberShareAllowed() {
		return true
	}
	p, ok := s.perms(ctx, userID, orgID)
	return ok && slices.Contains(p, "org:write")
}

func (s *Server) isOrgOwner(ctx context.Context, userID, orgID string) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM org_members WHERE org_id=$1 AND user_id=$2 AND role_id=$3::uuid AND status='active')`, orgID, userID, roleOwner).Scan(&ok)
	return ok
}

func (s *Server) requireAnyConsolePerm(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := claimsOf(r)
		p, ok := s.perms(r.Context(), c.UserID, c.OrgID)
		if !ok || len(p) == 0 {
			writeErr(w, http.StatusForbidden, "auth.forbidden", "没有组织控制台访问权限")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) personalOrgID(ctx context.Context, userID string) string {
	var id string
	_ = s.DB.QueryRow(ctx,
		`SELECT o.id FROM org_members m JOIN organizations o ON o.id=m.org_id
		 WHERE m.user_id=$1 AND o.type='personal' AND m.status='active' AND o.status='active' LIMIT 1`, userID).Scan(&id)
	return id
}

// ---------- 用户自助组织接口 ----------

// POST /orgs：用户自助创建团队组织（受平台 org_creation 策略控制；平台管理员不受限制）。
func (s *Server) createOrg(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	cfg := s.orgCreationPolicy(ctx)
	if c.PlatformRole != "admin" {
		if !cfg.Enabled {
			writeErr(w, http.StatusForbidden, "org.creation_disabled", "平台暂未开放自助创建团队组织，请联系管理员")
			return
		}
		var owned int
		_ = s.DB.QueryRow(ctx,
			`SELECT count(*) FROM org_members m JOIN organizations o ON o.id=m.org_id
			 WHERE m.user_id=$1 AND m.role_id=$2::uuid AND o.type='team'`, c.UserID, roleOwner).Scan(&owned)
		if cfg.MaxPerUser > 0 && owned >= cfg.MaxPerUser {
			writeErr(w, http.StatusConflict, "org.limit_reached", "你创建的团队组织已达上限")
			return
		}
	}
	var in struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Icon        string `json:"icon"`
	}
	if !decode(w, r, &in) {
		return
	}
	name := strings.TrimSpace(in.Name)
	desc := strings.TrimSpace(in.Description)
	if name == "" || utf8.RuneCountInString(name) > 60 {
		writeErr(w, http.StatusBadRequest, "org.invalid", "组织名称必填，且不超过 60 字")
		return
	}
	if utf8.RuneCountInString(desc) > 300 {
		writeErr(w, http.StatusBadRequest, "org.invalid", "组织简介不超过 300 字")
		return
	}
	icon := strings.TrimSpace(in.Icon)
	if utf8.RuneCountInString(icon) > 8 {
		writeErr(w, http.StatusBadRequest, "org.invalid", "团队图标只能是一个表情或一两个字")
		return
	}
	trialCfg, trialPlan := s.trialFor(ctx)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var id string
	if err := tx.QueryRow(ctx,
		`INSERT INTO organizations (name,slug,type,description,icon) VALUES ($1,'t-'||gen_random_uuid(),'team',$2,$3) RETURNING id`,
		name, desc, icon).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, id, c.UserID, roleOwner); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if s.startTrial(ctx, tx, id, c.UserID, trialCfg, trialPlan) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "org.create", "org", id, map[string]any{"name": name, "selfService": true})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "name": name, "type": "team", "description": desc, "icon": icon})
}

// GET /orgs/current：返回当前激活组织的公开信息（所有活跃成员可读，用于工作区头部与公告展示）。
func (s *Server) currentOrg(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	var id, name, icon, typ, status, desc, ann, role string
	var perms []string
	var raw json.RawMessage
	var created time.Time
	var memberCount int
	err := s.DB.QueryRow(ctx,
		`SELECT o.id, o.name, o.icon, o.type, o.status, o.description, o.announcement, o.settings, o.created_at,
		        r.name, r.permissions,
		        (SELECT count(*) FROM org_members m2 WHERE m2.org_id=o.id AND m2.status='active')
		 FROM org_members m JOIN organizations o ON o.id=m.org_id JOIN roles r ON r.id=m.role_id
		 WHERE m.user_id=$1 AND m.org_id=$2 AND m.status='active' AND o.status='active'`,
		c.UserID, c.OrgID).Scan(&id, &name, &icon, &typ, &status, &desc, &ann, &raw, &created, &role, &perms, &memberCount)
	if err != nil {
		writeErr(w, http.StatusNotFound, "org.not_found", "当前组织不可用")
		return
	}
	var pol orgPolicy
	_ = json.Unmarshal(raw, &pol)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":               id,
		"name":             name,
		"icon":             icon,
		"type":             typ,
		"status":           status,
		"description":      desc,
		"announcement":     ann,
		"createdAt":        created,
		"role":             role,
		"permissions":      perms,
		"memberCount":      memberCount,
		"isOwner":          s.isOrgOwner(ctx, c.UserID, c.OrgID),
		"allowMemberShare": pol.memberShareAllowed(),
		"hasSystemPrompt":  strings.TrimSpace(pol.SystemPrompt) != "",
	})
}

// ---------- 组织控制台增强接口 ----------

// GET /console/overview：组织概览 KPI、本月预算进度、共享资产数与近 7 天趋势。
func (s *Server) consoleOverview(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	orgID := c.OrgID

	var name, typ, status, desc, ann string
	var icon string
	var raw json.RawMessage
	var created time.Time
	if s.DB.QueryRow(ctx,
		`SELECT name, type, status, description, announcement, settings, created_at, icon FROM organizations WHERE id=$1`,
		orgID).Scan(&name, &typ, &status, &desc, &ann, &raw, &created, &icon) != nil {
		writeErr(w, http.StatusNotFound, "org.not_found", "组织不存在")
		return
	}
	var pol orgPolicy
	_ = json.Unmarshal(raw, &pol)

	var memTotal, memActive, memDisabled, pendingInv, chatsTotal int
	_ = s.DB.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE status='active'), count(*) FILTER (WHERE status<>'active') FROM org_members WHERE org_id=$1`,
		orgID).Scan(&memTotal, &memActive, &memDisabled)
	_ = s.DB.QueryRow(ctx,
		`SELECT count(*) FROM invitations WHERE org_id=$1 AND declined_at IS NULL AND expires_at>now() AND (max_uses=0 OR use_count<max_uses) AND (max_uses<>1 OR used_at IS NULL)`,
		orgID).Scan(&pendingInv)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM chats WHERE org_id=$1`, orgID).Scan(&chatsTotal)

	var req30, tok30, cost30Micro, monthCostMicro int64
	_ = s.DB.QueryRow(ctx,
		`SELECT count(*), COALESCE(sum(input_tokens+output_tokens),0), COALESCE(sum(cost_micro),0)
		 FROM usage_records WHERE org_id=$1 AND created_at>now()-interval '30 days'`, orgID).Scan(&req30, &tok30, &cost30Micro)
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(cost_micro),0) FROM usage_records WHERE org_id=$1 AND created_at>=date_trunc('month', now())`,
		orgID).Scan(&monthCostMicro)

	var aCount, sCount, mCount, pCount int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM assistants WHERE org_id=$1 AND visibility='org'`, orgID).Scan(&aCount)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM skills WHERE org_id=$1 AND scope='org'`, orgID).Scan(&sCount)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM mcp_installs WHERE org_id=$1 AND scope='org'`, orgID).Scan(&mCount)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM plugins WHERE org_id=$1`, orgID).Scan(&pCount)

	rows, _ := s.DB.Query(ctx,
		`SELECT d::date, COALESCE(count(u.id),0), COALESCE(sum(u.cost_micro),0)
		 FROM generate_series(current_date-6, current_date, '1 day') d
		 LEFT JOIN usage_records u ON u.org_id=$1 AND u.created_at::date=d::date
		 GROUP BY d ORDER BY d`, orgID)
	daily := []map[string]any{}
	if rows != nil {
		defer rows.Close()
		for rows.Next() {
			var dt time.Time
			var req, cm int64
			if rows.Scan(&dt, &req, &cm) == nil {
				daily = append(daily, map[string]any{"date": dt.Format("2006-01-02"), "requests": req, "costAmount": amtOf(cm)})
			}
		}
	}

	budgetPct := 0.0
	if pol.MonthlyBudgetMicro > 0 {
		budgetPct = math.Round(float64(monthCostMicro)/float64(pol.MonthlyBudgetMicro)*1000) / 1000
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"org": map[string]any{
			"id":           orgID,
			"name":         name,
			"type":         typ,
			"status":       status,
			"description":  desc,
			"announcement": ann,
			"icon":         icon,
			"createdAt":    created,
			"isOwner":      s.isOrgOwner(ctx, c.UserID, orgID),
			"settings":     pol.publicJSON(),
		},
		"stats": map[string]any{
			"membersTotal":        memTotal,
			"membersActive":       memActive,
			"membersDisabled":     memDisabled,
			"pendingInvites":      pendingInv,
			"chatsTotal":          chatsTotal,
			"requests30d":         req30,
			"tokens30d":           tok30,
			"cost30dAmount":       amtOf(cost30Micro),
			"monthCostAmount":     amtOf(monthCostMicro),
			"monthlyBudgetAmount": amtOf(pol.MonthlyBudgetMicro),
			"budgetPercent":       budgetPct,
		},
		"assets": map[string]int{
			"assistants": aCount,
			"skills":     sCount,
			"mcp":        mCount,
			"plugins":    pCount,
			"total":      aCount + sCount + mCount + pCount,
		},
		"daily":    daily,
		"currency": s.currencyOf(ctx),
	})
}

// PATCH /console/roles/{id}：编辑自定义角色的名称与权限。
func (s *Server) consolePatchRole(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Name        *string   `json:"name"`
		Permissions *[]string `json:"permissions"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > 40 {
			writeErr(w, http.StatusBadRequest, "role.invalid", "角色名称必填，且不超过 40 字")
			return
		}
		in.Name = &n
	}
	if in.Permissions != nil {
		for _, p := range *in.Permissions {
			if !slices.Contains(knownPerms, p) {
				writeErr(w, http.StatusBadRequest, "role.invalid", "未知权限："+p)
				return
			}
		}
		var cur []string // 原有权限也要在自己的范围内，否则等于改动比自己更高的角色
		_ = s.DB.QueryRow(r.Context(), `SELECT permissions FROM roles WHERE id::text=$1 AND org_id=$2`, id, claimsOf(r).OrgID).Scan(&cur)
		if s.roleEditDenied(w, r, append(slices.Clone(*in.Permissions), cur...)) {
			return
		}
	}
	var permsArg any
	if in.Permissions != nil {
		permsArg = *in.Permissions
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE roles SET name=COALESCE($3,name), permissions=COALESCE($4,permissions) WHERE id=$1 AND org_id=$2`,
		id, claimsOf(r).OrgID, in.Name, permsArg)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "role.not_found", "角色不存在或为内置角色")
		return
	}
	s.audit(r, "role.update", "role", id, in)
	w.WriteHeader(http.StatusNoContent)
}

// GET /console/org：读取组织资料与治理策略。
func (s *Server) consoleGetOrg(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	var name, typ, status, desc, ann string
	var icon string
	var raw json.RawMessage
	var created time.Time
	if s.DB.QueryRow(ctx,
		`SELECT name, type, status, description, announcement, settings, created_at, icon FROM organizations WHERE id=$1`,
		c.OrgID).Scan(&name, &typ, &status, &desc, &ann, &raw, &created, &icon) != nil {
		writeErr(w, http.StatusNotFound, "org.not_found", "组织不存在")
		return
	}
	var pol orgPolicy
	_ = json.Unmarshal(raw, &pol)
	writeJSON(w, http.StatusOK, map[string]any{
		"id":           c.OrgID,
		"name":         name,
		"type":         typ,
		"status":       status,
		"description":  desc,
		"announcement": ann,
		"icon":         icon,
		"createdAt":    created,
		"isOwner":      s.isOrgOwner(ctx, c.UserID, c.OrgID),
		"settings":     pol.publicJSON(),
	})
}

// DELETE /console/org：所有者解散当前团队组织（须输入组织名称确认）。
func (s *Server) consoleDeleteOrg(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	if !s.isOrgOwner(ctx, c.UserID, c.OrgID) {
		writeErr(w, http.StatusForbidden, "auth.forbidden", "只有组织所有者可以解散组织")
		return
	}
	var typ, name string
	if s.DB.QueryRow(ctx, `SELECT type, name FROM organizations WHERE id=$1`, c.OrgID).Scan(&typ, &name) != nil {
		writeErr(w, http.StatusNotFound, "org.not_found", "组织不存在")
		return
	}
	if typ != "team" {
		writeErr(w, http.StatusBadRequest, "org.personal", "个人空间不可解散")
		return
	}
	var in struct {
		ConfirmName string `json:"confirmName"`
	}
	if !decode(w, r, &in) || strings.TrimSpace(in.ConfirmName) != name {
		writeErr(w, http.StatusBadRequest, "org.confirm_mismatch", "输入的组织名称不匹配")
		return
	}
	fallback := s.personalOrgID(ctx, c.UserID)
	s.audit(r, "org.delete", "org", c.OrgID, map[string]any{"name": name, "selfService": true})
	if _, err := s.DB.Exec(ctx, `DELETE FROM organizations WHERE id=$1 AND type='team'`, c.OrgID); err != nil {
		writeErr(w, http.StatusConflict, "org.delete_failed", "解散失败，组织下仍有无法级联清理的数据")
		return
	}
	if fallback != "" {
		_, _ = s.DB.Exec(ctx, `UPDATE users SET last_org_id=$2 WHERE id=$1`, c.UserID, fallback)
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "fallbackOrgId": fallback})
}

// ---------- 组织共享资产中心 ----------

// GET /console/assets：汇总当前组织的共享助手、组织技能、组织 MCP 连接器与组织插件。
func (s *Server) consoleAssets(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	orgID := c.OrgID

	assistants := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT a.id, a.name, a.description, a.default_model, COALESCE(u.email,''), a.created_at
		 FROM assistants a LEFT JOIN users u ON u.id=a.owner_id
		 WHERE a.org_id=$1 AND a.visibility='org' ORDER BY a.created_at DESC`, orgID); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, name, desc, model, owner string
			var at time.Time
			if rows.Scan(&id, &name, &desc, &model, &owner, &at) == nil {
				assistants = append(assistants, map[string]any{"id": id, "name": name, "description": desc, "defaultModel": model, "ownerEmail": owner, "createdAt": at})
			}
		}
	}

	skills := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT k.id, k.name, k.description, COALESCE(u.email,''), k.created_at,
		        (SELECT count(*) FROM skill_installs si WHERE si.skill_id=k.id AND si.enabled)
		 FROM skills k LEFT JOIN users u ON u.id=k.owner_id
		 WHERE k.org_id=$1 AND k.scope='org' ORDER BY k.created_at DESC`, orgID); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, name, desc, owner string
			var at time.Time
			var enabledBy int
			if rows.Scan(&id, &name, &desc, &owner, &at, &enabledBy) == nil {
				skills = append(skills, map[string]any{"id": id, "name": name, "description": desc, "ownerEmail": owner, "createdAt": at, "enabledCount": enabledBy})
			}
		}
	}

	mcps := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT m.id, m.name, m.url, m.enabled, COALESCE(jsonb_array_length(m.tools_cache),0), COALESCE(u.email,''), m.created_at
		 FROM mcp_installs m LEFT JOIN users u ON u.id=m.owner_id
		 WHERE m.org_id=$1 AND m.scope='org' ORDER BY m.created_at DESC`, orgID); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, name, url, owner string
			var enabled bool
			var toolCount int
			var at time.Time
			if rows.Scan(&id, &name, &url, &enabled, &toolCount, &owner, &at) == nil {
				mcps = append(mcps, map[string]any{"id": id, "name": name, "url": url, "enabled": enabled, "toolCount": toolCount, "ownerEmail": owner, "createdAt": at})
			}
		}
	}

	plugins := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT `+pluginCols+`, (SELECT count(*) FROM user_plugins up WHERE up.plugin_id=plugins.id)
		 FROM plugins WHERE org_id=$1 ORDER BY name`, orgID); err == nil {
		defer rows.Close()
		for rows.Next() {
			p := &pluginRow{}
			var raw json.RawMessage
			var installs int
			if rows.Scan(&p.ID, &p.OrgID, &p.Name, &p.Description, &p.Icon, &raw, &p.SkillIDs, &p.CreatedAt, &installs) == nil {
				_ = json.Unmarshal(raw, &p.Servers)
				m := s.pluginJSON(p, true)
				m["installCount"] = installs
				plugins = append(plugins, m)
			}
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"assistants": assistants,
		"skills":     skills,
		"mcp":        mcps,
		"plugins":    plugins,
	})
}

// DELETE /console/assets/assistants/{id}：将组织共享助手撤回为仅创建者私有。
func (s *Server) consoleUnshareAssistant(w http.ResponseWriter, r *http.Request) {
	id, orgID := chi.URLParam(r, "id"), claimsOf(r).OrgID
	tag, err := s.DB.Exec(r.Context(), `UPDATE assistants SET visibility='private' WHERE id=$1 AND org_id=$2 AND visibility='org'`, id, orgID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "assistant.not_found", "组织共享助手不存在")
		return
	}
	s.audit(r, "org_asset.unshare", "assistant", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /console/assets/skills/{id}：管理员下架组织级技能。
func (s *Server) consoleDeleteOrgSkill(w http.ResponseWriter, r *http.Request) {
	id, orgID := chi.URLParam(r, "id"), claimsOf(r).OrgID
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM skills WHERE id=$1 AND org_id=$2 AND scope='org'`, id, orgID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "skill.not_found", "组织技能不存在")
		return
	}
	s.audit(r, "skill.delete", "skill", id, map[string]any{"scope": "org"})
	w.WriteHeader(http.StatusNoContent)
}

// DELETE /console/assets/mcp/{id}：管理员移除组织级 MCP 连接器。
func (s *Server) consoleDeleteOrgMCP(w http.ResponseWriter, r *http.Request) {
	id, orgID := chi.URLParam(r, "id"), claimsOf(r).OrgID
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM mcp_installs WHERE id=$1 AND org_id=$2 AND scope='org'`, id, orgID)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "mcp.not_found", "组织连接器不存在")
		return
	}
	s.audit(r, "mcp.remove", "mcp", id, map[string]any{"scope": "org"})
	w.WriteHeader(http.StatusNoContent)
}
