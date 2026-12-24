package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 线路：路由组（route group）兼作面向用户的“线路”。同一个模型可以手动选择走哪条线路（例如快速线路走 OpenRouter、经济线路走 New API 上游）。
//
// 选择优先级（从高到低）：
//   a) 请求里显式指定 routeGroupId（或 line）：只在该线路内的该模型路由中选（仍按线路成员的优先级 / 权重覆盖、熔断、故障转移）；
//      线路里没有可用路由 → 409 route.line_unavailable，不悄悄换线路；请求带 lineFallback:true 时改为回退到自动。"auto" = 明确要自动。
//   b) 用户为该模型保存的线路偏好（preferences.modelLines[slug] = 线路 id | "auto"）；失效（线路停用、无权、无路由）时忽略，往下走。
//   c) 管理员为模型设置的默认线路（models.default_route_group_id）；不可用时忽略。
//   d) 自动：用户绑定的路由分组 + 按用途分流（routing_purpose.go）。
// 选中线路（a/b/c）时用途分流不参与排序。后台任务、子线程、标题 / 摘要 / 回顾等辅助调用与开放 API 不看 a/b，只认 c。
//
// 谁能选：平台管理员可选所有启用的线路；普通用户只能选 user_selectable 且套餐 / 组织限定（route_groups.plan_ids / org_ids，空 = 不限）命中的线路，
// 以及该模型的管理员默认线路。平台设置 line_select.enabled=false 时普通用户不能选（请求里的线路与已存偏好都被忽略，GET /models 不返回 lines），管理员仍可。
// 手动选线路不改变售价（按模型价格计费）。

const lineAuto = "auto"

// lineSelectEnabled：平台设置 line_select.enabled，缺省为 true。
func (s *Server) lineSelectEnabled(ctx context.Context) bool {
	var v json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='line_select'`).Scan(&v) != nil {
		return true
	}
	var m struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(v, &m) != nil || m.Enabled == nil {
		return true
	}
	return *m.Enabled
}

// validateLineSelect 校验 PUT /platform/settings/line_select。
func validateLineSelect(v json.RawMessage) (json.RawMessage, string) {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	dec := json.NewDecoder(strings.NewReader(string(v)))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || in.Enabled == nil {
		return nil, "line_select 应形如 {\"enabled\": true}"
	}
	b, _ := json.Marshal(map[string]bool{"enabled": *in.Enabled})
	return b, ""
}

func isPlatformAdmin(c *auth.Claims) bool { return c != nil && c.PlatformRole == "admin" }

func ctxClaims(ctx context.Context) *auth.Claims {
	c, _ := ctx.Value(ctxKey{}).(*auth.Claims)
	return c
}

// allows：线路的套餐 / 组织限定是否命中（空 = 不限）。
func (g *routeGroupRow) allows(planID, orgID string) bool {
	if len(g.PlanIDs) > 0 && !slices.Contains(g.PlanIDs, strings.ToLower(planID)) {
		return false
	}
	if len(g.OrgIDs) > 0 && !slices.Contains(g.OrgIDs, strings.ToLower(orgID)) {
		return false
	}
	return true
}

// selectableBy：该用户能否选这条线路（不看启用状态与路由）。
func (g *routeGroupRow) selectableBy(planID, orgID string, admin, isModelDefault bool) bool {
	return admin || isModelDefault || (g.UserSelectable && g.allows(planID, orgID))
}

// groupMembers 读取线路的启用成员（渠道 → 覆盖的优先级 / 权重）。
func (s *Server) groupMembers(ctx context.Context, id string) map[string]groupMember {
	out := map[string]groupMember{}
	rows, err := s.DB.Query(ctx, `SELECT channel_id::text, priority, weight, enabled FROM route_group_members WHERE group_id::text=$1`, id)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var ch string
		var m groupMember
		if rows.Scan(&ch, &m.Priority, &m.Weight, &m.Enabled) == nil {
			out[ch] = m
		}
	}
	return out
}

// lineCands 只保留线路成员渠道上的路由，并按成员的优先级 / 权重覆盖、熔断排序（不回退到线路外）。
func lineCands(raw []routeCand, members map[string]groupMember) []routeCand {
	return applyGroup(raw, &groupHit{Members: members}, routeBreaker, rand.Float64)
}

// lineChoice 是本次生效的线路。
type lineChoice struct {
	ID, Label string      // ID 为空 = 自动
	Source    string      // explicit | user | model | auto | fallback
	Cands     []routeCand // 选中线路时：只在这些候选里选（不再按用途分流）
}

// publicJSON 是 SSE 里回显给客户端的线路（不含渠道与上游信息）。
func (lc lineChoice) publicJSON() map[string]any {
	if lc.ID == "" {
		return map[string]any{"id": lineAuto, "label": "自动", "source": lc.Source}
	}
	return map[string]any{"id": lc.ID, "label": lc.Label, "source": lc.Source}
}

type lineReq struct {
	Slug, UserID, OrgID string
	Admin               bool
	Explicit            string // 请求里的 routeGroupId / line；"" = 未指定
	Fallback            bool   // lineFallback：显式线路不可用时回退到自动
	UsePref             bool   // 交互对话：看用户偏好与显式线路（后台任务、子线程、辅助调用为 false）
}

const (
	lineErrNotAllowed  = "not_allowed"
	lineErrUnavailable = "unavailable"
)

// tryLine 检查一条线路对该用户 / 模型是否可用，可用时返回线路内的候选。
func (s *Server) tryLine(ctx context.Context, id string, raw []routeCand, planID, orgID string, admin, checkSelectable bool, modelDefault string) (lineChoice, string) {
	if !uuidRe.MatchString(id) {
		return lineChoice{}, lineErrNotAllowed
	}
	g, err := s.loadRouteGroup(ctx, id)
	if err != nil {
		return lineChoice{}, lineErrNotAllowed
	}
	if checkSelectable && !g.selectableBy(planID, orgID, admin, strings.EqualFold(g.ID, modelDefault)) {
		return lineChoice{}, lineErrNotAllowed
	}
	if !g.Enabled {
		return lineChoice{}, lineErrUnavailable
	}
	cands := lineCands(raw, s.groupMembers(ctx, g.ID))
	if len(cands) == 0 {
		return lineChoice{}, lineErrUnavailable
	}
	return lineChoice{ID: g.ID, Label: g.displayLabel(), Cands: cands}, ""
}

func lineFail(code, id string) *genFail {
	var f *genFail
	if code == lineErrNotAllowed {
		f = failf(http.StatusForbidden, "route.line_not_allowed", "这条线路不存在或你无权使用，请换一条线路或选自动")
	} else {
		f = failf(http.StatusConflict, "route.line_unavailable", "该模型在这条线路上暂不可用，请换一条线路或选自动")
	}
	f.Extra = map[string]any{"routeGroupId": id}
	return f
}

func (s *Server) modelDefaultLine(ctx context.Context, slug string) string {
	var id string
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(default_route_group_id::text,'') FROM models WHERE slug=$1`, slug).Scan(&id)
	return id
}

func (s *Server) userModelLine(ctx context.Context, uid, slug string) string {
	var v *string
	_ = s.DB.QueryRow(ctx, `SELECT preferences->'modelLines'->>$2 FROM users WHERE id::text=$1`, uid, slug).Scan(&v)
	if v == nil {
		return ""
	}
	return *v
}

// chooseLine 按优先级决定本次使用的线路；返回的 Cands 为空表示自动（调用方走分组 + 用途分流）。
func (s *Server) chooseLine(ctx context.Context, q lineReq) (lineChoice, *genFail) {
	planID := s.planIDFor(ctx, q.UserID, q.OrgID)
	mdef := s.modelDefaultLine(ctx, q.Slug)
	var raw []routeCand
	loaded := false
	load := func() []routeCand {
		if !loaded {
			raw, _ = s.routeCandsFor(ctx, q.Slug, planID, q.OrgID)
			loaded = true
		}
		return raw
	}
	userSel := q.UsePref && (q.Admin || s.lineSelectEnabled(ctx))
	if userSel && q.Explicit != "" {
		if strings.EqualFold(q.Explicit, lineAuto) {
			return lineChoice{Source: "explicit"}, nil
		}
		lc, code := s.tryLine(ctx, q.Explicit, load(), planID, q.OrgID, q.Admin, true, mdef)
		if code == "" {
			lc.Source = "explicit"
			return lc, nil
		}
		if !q.Fallback {
			return lineChoice{}, lineFail(code, q.Explicit)
		}
		return lineChoice{Source: "fallback"}, nil
	}
	if userSel {
		if pref := s.userModelLine(ctx, q.UserID, q.Slug); pref == lineAuto {
			return lineChoice{Source: "user"}, nil
		} else if pref != "" {
			if lc, code := s.tryLine(ctx, pref, load(), planID, q.OrgID, q.Admin, true, mdef); code == "" {
				lc.Source = "user"
				return lc, nil
			}
		}
	}
	if mdef != "" {
		if lc, code := s.tryLine(ctx, mdef, load(), planID, q.OrgID, true, false, mdef); code == "" {
			lc.Source = "model"
			return lc, nil
		}
	}
	return lineChoice{Source: "auto"}, nil
}

// auxRoutes 是后台 / 辅助调用（标题、回顾、开放 API）的选路：管理员为模型设置的默认线路可用时只在线路内选，否则按用途分流。
func (s *Server) auxRoutes(ctx context.Context, cands []routeCand, slug, uid, orgID string, in purposeInput) ([]routeCand, string) {
	if lc, _ := s.chooseLine(ctx, lineReq{Slug: slug, UserID: uid, OrgID: orgID}); lc.ID != "" {
		return lc.Cands, lc.ID
	}
	routes, _, _ := s.routesForPurpose(ctx, cands, slug, in)
	return routes, ""
}

// ensureChannelLine 为一个渠道建或复用一条线路（批量分流的 createLines）：
// 已有“只含这一个渠道”的路由组就复用（显示名为空时补上 label，其余不动），否则新建“线路：渠道名”（默认不允许普通用户选择）。
// action：created | reused（dryRun 时为 would_create | would_reuse，不写库）。
func (s *Server) ensureChannelLine(ctx context.Context, channelID, channelName, label, desc string, order int, dry bool) (map[string]any, error) {
	var id, name, cur string
	err := s.DB.QueryRow(ctx,
		`SELECT g.id::text, g.name, g.label FROM route_groups g
		 WHERE EXISTS (SELECT 1 FROM route_group_members m WHERE m.group_id=g.id AND m.channel_id::text=$1)
		   AND (SELECT count(*) FROM route_group_members m WHERE m.group_id=g.id) = 1
		 ORDER BY g.created_at LIMIT 1`, channelID).Scan(&id, &name, &cur)
	if err == nil {
		action := "reused"
		if dry {
			action = "would_reuse"
		} else if strings.TrimSpace(cur) == "" {
			if _, err := s.DB.Exec(ctx, `UPDATE route_groups SET label=$2 WHERE id::text=$1`, id, label); err != nil {
				return nil, err
			}
			cur = label
		}
		if cur == "" {
			cur = label
		}
		return map[string]any{"id": id, "name": name, "label": cur, "action": action}, nil
	}
	name = "线路：" + channelName
	for i := 2; i < 100; i++ {
		var taken bool
		_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM route_groups WHERE name=$1)`, name).Scan(&taken)
		if !taken {
			break
		}
		name = fmt.Sprintf("线路：%s（%d）", channelName, i)
	}
	if dry {
		return map[string]any{"id": "", "name": name, "label": label, "action": "would_create"}, nil
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err := tx.QueryRow(ctx,
		`INSERT INTO route_groups (name, description, label, sort_order, user_selectable) VALUES ($1,$2,$3,$4,false) RETURNING id::text`,
		name, desc, label, order).Scan(&id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO route_group_members (group_id, channel_id) VALUES ($1,$2)`, id, channelID); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "name": name, "label": label, "action": "created"}, nil
}

// checkDefaultLine：模型的 defaultRouteGroupId 必须是已存在的路由组。
func (s *Server) checkDefaultLine(ctx context.Context, f *modelFields) string {
	v := f.DefaultRouteGroupID.Val
	if !f.DefaultRouteGroupID.Set || v == nil || *v == "" {
		return ""
	}
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM route_groups WHERE id::text=lower($1))`, *v).Scan(&ok)
	if !ok {
		return "defaultRouteGroupId：线路（路由组）不存在"
	}
	return ""
}

func withLine(r upRef, lineID string) upRef {
	r.RouteGroupID = lineID
	return r
}

// ---------- GET /models 的 lines ----------

type modelLineView struct {
	Lines       []map[string]any
	DefaultLine string
}

// linesForModels 计算每个模型（id → slug）对该用户可选的线路与生效的默认线路。
// 只列出：启用的、该用户可选的、且该模型在线路成员渠道上有（对该用户套餐 / 组织生效的）路由的线路；available = 其中有可用路由。
func (s *Server) linesForModels(ctx context.Context, uid, planID, orgID string, admin bool, models map[string]string) map[string]modelLineView {
	out := map[string]modelLineView{}
	if len(models) == 0 {
		return out
	}
	ids := make([]string, 0, len(models))
	for id := range models {
		ids = append(ids, id)
	}
	// 线路
	var groups []*routeGroupRow
	if rows, err := s.DB.Query(ctx, `SELECT `+routeGroupCols+` FROM route_groups WHERE enabled ORDER BY sort_order, COALESCE(NULLIF(label,''), name), created_at`); err == nil {
		for rows.Next() {
			g := &routeGroupRow{}
			if rows.Scan(g.dest()...) == nil {
				groups = append(groups, g)
			}
		}
		rows.Close()
	}
	members := map[string]map[string]bool{}
	if rows, err := s.DB.Query(ctx, `SELECT group_id::text, channel_id::text FROM route_group_members WHERE enabled`); err == nil {
		for rows.Next() {
			var g, ch string
			if rows.Scan(&g, &ch) == nil {
				if members[g] == nil {
					members[g] = map[string]bool{}
				}
				members[g][ch] = true
			}
		}
		rows.Close()
	}
	// 模型的路由（按套餐 / 组织过滤）：渠道 → 是否可用
	type rt struct {
		ch     string
		usable bool
	}
	routes := map[string][]rt{}
	if rows, err := s.DB.Query(ctx,
		`SELECT r.model_id::text, r.channel_id::text, (r.enabled AND c.status='active' AND cardinality(c.keys_enc)>0)
		 FROM model_routes r JOIN channels c ON c.id=r.channel_id
		 WHERE r.model_id::text = ANY($3) AND (cardinality(r.plan_ids)=0 OR $1::uuid = ANY(r.plan_ids)) AND (cardinality(r.org_ids)=0 OR $2::uuid = ANY(r.org_ids))`,
		nullIfEmpty(planID), nullIfEmpty(orgID), ids); err == nil {
		for rows.Next() {
			var mid string
			var x rt
			if rows.Scan(&mid, &x.ch, &x.usable) == nil {
				routes[mid] = append(routes[mid], x)
			}
		}
		rows.Close()
	}
	mdefs := map[string]string{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, COALESCE(default_route_group_id::text,'') FROM models WHERE id::text = ANY($1)`, ids); err == nil {
		for rows.Next() {
			var id, d string
			if rows.Scan(&id, &d) == nil {
				mdefs[id] = d
			}
		}
		rows.Close()
	}
	var prefRaw json.RawMessage
	_ = s.DB.QueryRow(ctx, `SELECT preferences->'modelLines' FROM users WHERE id::text=$1`, uid).Scan(&prefRaw)
	prefs := map[string]string{}
	_ = json.Unmarshal(prefRaw, &prefs)

	for mid, slug := range models {
		type opt struct {
			g         *routeGroupRow
			available bool
		}
		var opts []opt
		for _, g := range groups {
			if !g.selectableBy(planID, orgID, admin, strings.EqualFold(g.ID, mdefs[mid])) {
				continue
			}
			has, avail := false, false
			for _, r := range routes[mid] {
				if members[g.ID][r.ch] {
					has = true
					avail = avail || r.usable
				}
			}
			if has {
				opts = append(opts, opt{g, avail})
			}
		}
		usable := func(id string) bool {
			return slices.ContainsFunc(opts, func(o opt) bool { return strings.EqualFold(o.g.ID, id) && o.available })
		}
		def := lineAuto
		if p := prefs[slug]; p == lineAuto {
			def = lineAuto
		} else if p != "" && usable(p) {
			def = strings.ToLower(p)
		} else if d := mdefs[mid]; d != "" && usable(d) {
			def = d
		}
		list := make([]map[string]any, 0, len(opts))
		for _, o := range opts {
			list = append(list, map[string]any{"id": o.g.ID, "label": o.g.displayLabel(), "description": o.g.Description,
				"available": o.available, "isDefault": strings.EqualFold(o.g.ID, def)})
		}
		out[mid] = modelLineView{Lines: list, DefaultLine: def}
	}
	return out
}

// ---------- 偏好 modelLines ----------

// validateModelLines 校验 PUT /me/preferences 的 modelLines（模型 slug → 线路 id | "auto"；空字符串删除该模型的偏好），返回合并后的完整映射。
func (s *Server) validateModelLines(ctx context.Context, uid string, in map[string]string) (map[string]string, string) {
	c := ctxClaims(ctx)
	admin := isPlatformAdmin(c)
	orgID := ""
	if c != nil {
		orgID = c.OrgID
	}
	if !admin && !s.lineSelectEnabled(ctx) {
		return nil, "管理员已关闭线路选择"
	}
	if len(in) > 200 {
		return nil, "modelLines 最多 200 项"
	}
	var raw json.RawMessage
	_ = s.DB.QueryRow(ctx, `SELECT preferences->'modelLines' FROM users WHERE id::text=$1`, uid).Scan(&raw)
	merged := map[string]string{}
	_ = json.Unmarshal(raw, &merged)
	planID := s.planIDFor(ctx, uid, orgID)
	for slug, v := range in {
		if v == "" {
			delete(merged, slug)
			continue
		}
		var mid string
		if s.DB.QueryRow(ctx, `SELECT id::text FROM models WHERE slug=$1 AND enabled`, slug).Scan(&mid) != nil {
			return nil, "modelLines：模型 " + slug + " 不存在或未启用"
		}
		if v == lineAuto {
			merged[slug] = v
			continue
		}
		view := s.linesForModels(ctx, uid, planID, orgID, admin, map[string]string{mid: slug})[mid]
		if !slices.ContainsFunc(view.Lines, func(l map[string]any) bool { return strings.EqualFold(l["id"].(string), v) }) {
			return nil, "modelLines：线路 " + v + " 对模型 " + slug + " 不可选"
		}
		merged[slug] = strings.ToLower(v)
	}
	return merged, ""
}
