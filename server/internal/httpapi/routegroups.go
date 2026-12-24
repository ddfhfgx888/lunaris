package httpapi

import (
	"slices"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// 模型路由分组：让不同用户 / 组织 / 套餐用同一个模型时走不同的渠道。
// 命中顺序：用户绑定 > 组织绑定 > 套餐绑定 > 默认组 > 不分组（全部路由）。

type groupMember struct {
	Priority, Weight *int
	Enabled          bool
}

// groupHit 是某个用户命中的路由分组。
type groupHit struct {
	ID, Name      string
	Reason        string // user | org | plan | default
	FallbackToAll bool
	Members       map[string]groupMember // channelID → 成员配置
}

var groupReasonText = map[string]string{
	"user": "用户绑定", "org": "组织绑定", "plan": "套餐绑定", "default": "默认组",
}

// groupFor 按“用户 > 组织 > 套餐 > 默认组”找出生效的分组；已停用的分组视为不存在。
func (s *Server) groupFor(ctx context.Context, userID, orgID, planID string) *groupHit {
	rows, err := s.DB.Query(ctx,
		`SELECT b.subject_type, g.id::text, g.name, g.fallback_to_all
		 FROM route_group_bindings b JOIN route_groups g ON g.id=b.group_id AND g.enabled
		 WHERE (b.subject_type='user' AND b.subject_id::text=$1) OR (b.subject_type='org' AND b.subject_id::text=$2) OR (b.subject_type='plan' AND b.subject_id::text=$3)`,
		userID, orgID, planID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	found := map[string]*groupHit{}
	for rows.Next() {
		g := &groupHit{}
		var typ string
		if rows.Scan(&typ, &g.ID, &g.Name, &g.FallbackToAll) == nil {
			g.Reason = typ
			found[typ] = g
		}
	}
	rows.Close()
	var hit *groupHit
	for _, k := range []string{"user", "org", "plan"} {
		if g := found[k]; g != nil {
			hit = g
			break
		}
	}
	if hit == nil {
		g := &groupHit{Reason: "default"}
		if s.DB.QueryRow(ctx, `SELECT id::text, name, fallback_to_all FROM route_groups WHERE is_default AND enabled`).Scan(&g.ID, &g.Name, &g.FallbackToAll) != nil {
			return nil
		}
		hit = g
	}
	hit.Members = map[string]groupMember{}
	mrows, err := s.DB.Query(ctx, `SELECT channel_id::text, priority, weight, enabled FROM route_group_members WHERE group_id=$1`, hit.ID)
	if err != nil {
		return hit
	}
	defer mrows.Close()
	for mrows.Next() {
		var ch string
		var m groupMember
		if mrows.Scan(&ch, &m.Priority, &m.Weight, &m.Enabled) == nil {
			hit.Members[ch] = m
		}
	}
	return hit
}

// applyGroup 把路由候选按分组过滤并排序：组内成员用覆盖后的优先级 / 权重，排在前面；
// 组内没有可用路由时按 fallbackToAll 回退到全部路由或返回空；回退开启时组外路由接在组内之后（最后才切到组外）。
func applyGroup(cands []routeCand, g *groupHit, b *breaker, rnd func() float64) []routeCand {
	if g == nil {
		return orderRoutes(cands, b, rnd)
	}
	var in, out []routeCand
	for _, c := range cands {
		if m, ok := g.Members[c.ChannelID]; ok && m.Enabled {
			if m.Priority != nil {
				c.Priority = *m.Priority
			}
			if m.Weight != nil {
				c.Weight = *m.Weight
			}
			c.InGroup = true
			in = append(in, c)
		} else {
			out = append(out, c)
		}
	}
	if len(in) == 0 {
		if g.FallbackToAll {
			return orderRoutes(out, b, rnd)
		}
		return nil
	}
	ordered := orderRoutes(in, b, rnd)
	if g.FallbackToAll {
		ordered = append(ordered, orderRoutes(out, b, rnd)...)
	}
	return ordered
}

// ---------- 管理接口 ----------

type routeGroupRow struct {
	ID, Name, Description string
	Enabled, IsDefault    bool
	FallbackToAll         bool
	CreatedAt             time.Time
	// 线路属性（见 routing_lines.go）：Label 为空时显示组名
	Label           string
	UserSelectable  bool
	SortOrder       int
	PlanIDs, OrgIDs []string
}

func (g *routeGroupRow) json() map[string]any {
	return map[string]any{
		"id": g.ID, "name": g.Name, "description": g.Description, "enabled": g.Enabled,
		"isDefault": g.IsDefault, "fallbackToAll": g.FallbackToAll, "createdAt": g.CreatedAt,
		"label": g.Label, "displayLabel": g.displayLabel(), "userSelectable": g.UserSelectable, "sortOrder": g.SortOrder,
		"planIds": nonNil(g.PlanIDs), "orgIds": nonNil(g.OrgIDs),
	}
}

// displayLabel 是线路面向用户的显示名：label，没填时用组名。
func (g *routeGroupRow) displayLabel() string {
	if strings.TrimSpace(g.Label) != "" {
		return g.Label
	}
	return g.Name
}

const routeGroupCols = `id::text, name, description, enabled, is_default, fallback_to_all, created_at, label, user_selectable, sort_order, plan_ids::text[], org_ids::text[]`

func (g *routeGroupRow) dest() []any {
	return []any{&g.ID, &g.Name, &g.Description, &g.Enabled, &g.IsDefault, &g.FallbackToAll, &g.CreatedAt, &g.Label, &g.UserSelectable, &g.SortOrder, &g.PlanIDs, &g.OrgIDs}
}

func (s *Server) loadRouteGroup(ctx context.Context, id string) (*routeGroupRow, error) {
	g := &routeGroupRow{}
	err := s.DB.QueryRow(ctx, `SELECT `+routeGroupCols+` FROM route_groups WHERE id::text=$1`, id).Scan(g.dest()...)
	return g, err
}

func isUnique(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "23505"
}

func (s *Server) listRouteGroups(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT `+routeGroupCols+`, (SELECT count(*) FROM route_group_members m WHERE m.group_id=g.id),
		   (SELECT count(*) FROM route_group_bindings b WHERE b.group_id=g.id)
		 FROM route_groups g ORDER BY sort_order, created_at, name`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		g := &routeGroupRow{}
		var nm, nb int
		if rows.Scan(append(g.dest(), &nm, &nb)...) == nil {
			j := g.json()
			j["memberCount"], j["bindingCount"] = nm, nb
			out = append(out, j)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// groupDetail 返回含成员与绑定（带邮箱 / 组织名 / 套餐名）的完整分组。
func (s *Server) groupDetail(ctx context.Context, g *routeGroupRow) map[string]any {
	j := g.json()
	members := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT m.channel_id::text, c.name, m.priority, m.weight, m.enabled FROM route_group_members m JOIN channels c ON c.id=m.channel_id
		 WHERE m.group_id=$1 ORDER BY c.name`, g.ID); err == nil {
		for rows.Next() {
			var id, name string
			var pr, wt *int
			var en bool
			if rows.Scan(&id, &name, &pr, &wt, &en) == nil {
				members = append(members, map[string]any{"channelId": id, "channelName": name, "priority": pr, "weight": wt, "enabled": en})
			}
		}
		rows.Close()
	}
	bindings := []map[string]any{}
	if rows, err := s.DB.Query(ctx,
		`SELECT b.subject_type, b.subject_id::text, COALESCE(u.email, o.name, p.name, '')
		 FROM route_group_bindings b LEFT JOIN users u ON b.subject_type='user' AND u.id=b.subject_id
		   LEFT JOIN organizations o ON b.subject_type='org' AND o.id=b.subject_id
		   LEFT JOIN plans p ON b.subject_type='plan' AND p.id=b.subject_id
		 WHERE b.group_id=$1 ORDER BY b.subject_type, 3`, g.ID); err == nil {
		for rows.Next() {
			var typ, id, label string
			if rows.Scan(&typ, &id, &label) == nil {
				bindings = append(bindings, map[string]any{"type": typ, "id": id, "label": label})
			}
		}
		rows.Close()
	}
	j["members"], j["bindings"] = members, bindings
	return j
}

type routeGroupIn struct {
	Name          *string `json:"name"`
	Description   *string `json:"description"`
	Enabled       *bool   `json:"enabled"`
	IsDefault     *bool   `json:"isDefault"`
	FallbackToAll *bool   `json:"fallbackToAll"`
	// 线路属性
	Label          *string   `json:"label"`
	UserSelectable *bool     `json:"userSelectable"`
	SortOrder      *int      `json:"sortOrder"`
	PlanIDs        *[]string `json:"planIds"`
	OrgIDs         *[]string `json:"orgIds"`
}

func (in *routeGroupIn) apply(g *routeGroupRow) string {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > 60 {
			return "分组名称必填，且不超过 60 个字符"
		}
		g.Name = n
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > 500 {
			return "描述不超过 500 个字符"
		}
		g.Description = *in.Description
	}
	if in.Enabled != nil {
		g.Enabled = *in.Enabled
	}
	if in.IsDefault != nil {
		g.IsDefault = *in.IsDefault
	}
	if in.FallbackToAll != nil {
		g.FallbackToAll = *in.FallbackToAll
	}
	if in.Label != nil {
		l := strings.TrimSpace(*in.Label)
		if utf8.RuneCountInString(l) > 40 || strings.ContainsAny(l, "\r\n") {
			return "线路显示名不超过 40 个字符，且不能换行"
		}
		g.Label = l
	}
	if in.UserSelectable != nil {
		g.UserSelectable = *in.UserSelectable
	}
	if in.SortOrder != nil {
		if *in.SortOrder < -100000 || *in.SortOrder > 100000 {
			return "排序应在 -100000 到 100000 之间"
		}
		g.SortOrder = *in.SortOrder
	}
	for _, x := range []struct {
		name string
		v    *[]string
		dst  *[]string
	}{{"planIds", in.PlanIDs, &g.PlanIDs}, {"orgIds", in.OrgIDs, &g.OrgIDs}} {
		if x.v == nil {
			continue
		}
		ids := []string{}
		for _, id := range *x.v {
			if !uuidRe.MatchString(id) {
				return x.name + " 里有无效的 id"
			}
			if id = strings.ToLower(id); !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
		*x.dst = ids
	}
	return ""
}

// saveRouteGroup 写入（新建或更新）并维护“最多一个默认组”。
func (s *Server) saveRouteGroup(ctx context.Context, g *routeGroupRow, create bool) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if g.IsDefault {
		if _, err := tx.Exec(ctx, `UPDATE route_groups SET is_default=false WHERE is_default AND id::text<>$1`, g.ID); err != nil {
			return err
		}
	}
	if create {
		err = tx.QueryRow(ctx,
			`INSERT INTO route_groups (name,description,enabled,is_default,fallback_to_all,label,user_selectable,sort_order,plan_ids,org_ids)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9::text[]::uuid[],$10::text[]::uuid[]) RETURNING id::text, created_at`,
			g.Name, g.Description, g.Enabled, g.IsDefault, g.FallbackToAll, g.Label, g.UserSelectable, g.SortOrder, nonNil(g.PlanIDs), nonNil(g.OrgIDs)).Scan(&g.ID, &g.CreatedAt)
	} else {
		_, err = tx.Exec(ctx, `UPDATE route_groups SET name=$2,description=$3,enabled=$4,is_default=$5,fallback_to_all=$6,
			 label=$7,user_selectable=$8,sort_order=$9,plan_ids=$10::text[]::uuid[],org_ids=$11::text[]::uuid[] WHERE id::text=$1`,
			g.ID, g.Name, g.Description, g.Enabled, g.IsDefault, g.FallbackToAll, g.Label, g.UserSelectable, g.SortOrder, nonNil(g.PlanIDs), nonNil(g.OrgIDs))
	}
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Server) createRouteGroup(w http.ResponseWriter, r *http.Request) {
	var in routeGroupIn
	if !decode(w, r, &in) {
		return
	}
	if in.Name == nil {
		writeErr(w, http.StatusBadRequest, "routegroup.invalid", "分组名称必填")
		return
	}
	g := &routeGroupRow{Enabled: true, FallbackToAll: true}
	if msg := in.apply(g); msg != "" {
		writeErr(w, http.StatusBadRequest, "routegroup.invalid", msg)
		return
	}
	if err := s.saveRouteGroup(r.Context(), g, true); err != nil {
		if isUnique(err) {
			writeErr(w, http.StatusConflict, "routegroup.name_taken", "已有同名的路由分组")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "routegroup.create", "route_group", g.ID, in)
	writeJSON(w, http.StatusCreated, s.groupDetail(r.Context(), g))
}

func (s *Server) getRouteGroup(w http.ResponseWriter, r *http.Request) {
	g, err := s.loadRouteGroup(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "routegroup.not_found", "路由分组不存在")
		return
	}
	writeJSON(w, http.StatusOK, s.groupDetail(r.Context(), g))
}

func (s *Server) patchRouteGroup(w http.ResponseWriter, r *http.Request) {
	var in routeGroupIn
	if !decode(w, r, &in) {
		return
	}
	g, err := s.loadRouteGroup(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "routegroup.not_found", "路由分组不存在")
		return
	}
	if msg := in.apply(g); msg != "" {
		writeErr(w, http.StatusBadRequest, "routegroup.invalid", msg)
		return
	}
	if err := s.saveRouteGroup(r.Context(), g, false); err != nil {
		if isUnique(err) {
			writeErr(w, http.StatusConflict, "routegroup.name_taken", "已有同名的路由分组")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "routegroup.update", "route_group", g.ID, in)
	writeJSON(w, http.StatusOK, s.groupDetail(r.Context(), g))
}

func (s *Server) deleteRouteGroup(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	g, err := s.loadRouteGroup(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "routegroup.not_found", "路由分组不存在")
		return
	}
	// 成员与绑定随分组级联删除
	if _, err := s.DB.Exec(r.Context(), `DELETE FROM route_groups WHERE id=$1`, g.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "routegroup.delete", "route_group", g.ID, map[string]any{"name": g.Name})
	w.WriteHeader(http.StatusNoContent)
}

// listBody 接受裸数组，或包一层 {"members": [...]} / {"bindings": [...]}。
func listBody(w http.ResponseWriter, r *http.Request, key string, out any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	var raw json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
		return false
	}
	if t := strings.TrimSpace(string(raw)); strings.HasPrefix(t, "{") {
		var wrap map[string]json.RawMessage
		if json.Unmarshal(raw, &wrap) != nil || wrap[key] == nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
			return false
		}
		raw = wrap[key]
	}
	if err := json.Unmarshal(raw, out); err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
		return false
	}
	return true
}

func (s *Server) putRouteGroupMembers(w http.ResponseWriter, r *http.Request) {
	g, err := s.loadRouteGroup(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "routegroup.not_found", "路由分组不存在")
		return
	}
	var in []struct {
		ChannelID string `json:"channelId"`
		Priority  *int   `json:"priority"`
		Weight    *int   `json:"weight"`
		Enabled   *bool  `json:"enabled"`
	}
	if !listBody(w, r, "members", &in) {
		return
	}
	if len(in) > 500 {
		writeErr(w, http.StatusBadRequest, "routegroup.invalid", "成员最多 500 个")
		return
	}
	seen := map[string]bool{}
	for _, m := range in {
		var ok bool
		_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM channels WHERE id::text=$1)`, m.ChannelID).Scan(&ok)
		switch {
		case !ok:
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", "渠道不存在："+m.ChannelID)
			return
		case seen[m.ChannelID]:
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", "渠道重复："+m.ChannelID)
			return
		case m.Weight != nil && (*m.Weight < 1 || *m.Weight > 100000):
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", "权重应在 1 到 100000 之间")
			return
		case m.Priority != nil && (*m.Priority < -100000 || *m.Priority > 100000):
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", "优先级应在 -100000 到 100000 之间")
			return
		}
		seen[m.ChannelID] = true
	}
	tx, err := s.DB.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := tx.Exec(r.Context(), `DELETE FROM route_group_members WHERE group_id=$1`, g.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for _, m := range in {
		en := m.Enabled == nil || *m.Enabled
		if _, err := tx.Exec(r.Context(), `INSERT INTO route_group_members (group_id,channel_id,priority,weight,enabled) VALUES ($1,$2,$3,$4,$5)`,
			g.ID, m.ChannelID, m.Priority, m.Weight, en); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "routegroup.members", "route_group", g.ID, map[string]any{"count": len(in)})
	writeJSON(w, http.StatusOK, s.groupDetail(r.Context(), g))
}

// subjectLabel 返回绑定对象的显示名；对象不存在时 ok 为 false。
func (s *Server) subjectLabel(ctx context.Context, typ, id string) (string, bool) {
	var q string
	switch typ {
	case "user":
		q = `SELECT email FROM users WHERE id::text=$1`
	case "org":
		q = `SELECT name FROM organizations WHERE id::text=$1`
	case "plan":
		q = `SELECT name FROM plans WHERE id::text=$1`
	default:
		return "", false
	}
	var label string
	if s.DB.QueryRow(ctx, q, id).Scan(&label) != nil {
		return "", false
	}
	return label, true
}

func (s *Server) putRouteGroupBindings(w http.ResponseWriter, r *http.Request) {
	g, err := s.loadRouteGroup(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "routegroup.not_found", "路由分组不存在")
		return
	}
	var in []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if !listBody(w, r, "bindings", &in) {
		return
	}
	if len(in) > 2000 {
		writeErr(w, http.StatusBadRequest, "routegroup.invalid", "绑定最多 2000 个")
		return
	}
	typeName := map[string]string{"user": "用户", "org": "组织", "plan": "套餐"}
	seen := map[string]bool{}
	for _, b := range in {
		if _, ok := typeName[b.Type]; !ok {
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", "绑定类型只能是 user、org 或 plan")
			return
		}
		label, ok := s.subjectLabel(r.Context(), b.Type, b.ID)
		if !ok {
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", typeName[b.Type]+"不存在："+b.ID)
			return
		}
		if seen[b.Type+":"+b.ID] {
			writeErr(w, http.StatusBadRequest, "routegroup.invalid", "绑定重复："+label)
			return
		}
		seen[b.Type+":"+b.ID] = true
		var other string
		if s.DB.QueryRow(r.Context(),
			`SELECT g.name FROM route_group_bindings x JOIN route_groups g ON g.id=x.group_id WHERE x.subject_type=$1 AND x.subject_id::text=$2 AND x.group_id<>$3`,
			b.Type, b.ID, g.ID).Scan(&other) == nil {
			writeErr(w, http.StatusConflict, "routegroup.conflict", fmt.Sprintf("%s「%s」已绑定在分组「%s」，同一对象只能绑定一个分组", typeName[b.Type], label, other))
			return
		}
	}
	tx, err := s.DB.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := tx.Exec(r.Context(), `DELETE FROM route_group_bindings WHERE group_id=$1`, g.ID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for _, b := range in {
		if _, err := tx.Exec(r.Context(), `INSERT INTO route_group_bindings (group_id,subject_type,subject_id) VALUES ($1,$2,$3)`, g.ID, b.Type, b.ID); err != nil {
			if isUnique(err) { // 并发下被别的请求抢先绑定
				writeErr(w, http.StatusConflict, "routegroup.conflict", "该对象刚刚被绑定到其它分组，请刷新后重试")
				return
			}
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "routegroup.bindings", "route_group", g.ID, map[string]any{"count": len(in)})
	writeJSON(w, http.StatusOK, s.groupDetail(r.Context(), g))
}

// resolveRouteGroup 是调试接口：看某个用户请求某个模型时命中哪个分组、为什么、最终的候选顺序。
func (s *Server) resolveRouteGroup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	res, f := s.routeResolveInfo(r.Context(), q.Get("userId"), q.Get("model"), q.Get("orgId"), q.Get("purpose"))
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// routeResolveInfo 是 GET /platform/route-groups/resolve 与 GET /platform/diagnostics/routing 共用的候选路由解析。
func (s *Server) routeResolveInfo(ctx context.Context, uid, model, orgID, purpose string) (map[string]any, *genFail) {
	if uid == "" || model == "" {
		return nil, failf(http.StatusBadRequest, "request.invalid", "需要 userId 和 model 参数")
	}
	var email string
	if s.DB.QueryRow(ctx, `SELECT id::text, email FROM users WHERE id::text=$1`, uid).Scan(&uid, &email) != nil {
		return nil, failf(http.StatusNotFound, "user.not_found", "用户不存在")
	}
	if orgID == "" { // 没指定组织：取该用户加入时间最早的组织
		_ = s.DB.QueryRow(ctx, `SELECT org_id::text FROM org_members WHERE user_id=$1 ORDER BY joined_at LIMIT 1`, uid).Scan(&orgID)
	}
	if _, err := s.loadModel(ctx, model); err != nil {
		return nil, failf(http.StatusNotFound, "model.not_found", "模型不存在或未启用")
	}
	cands, grp, err := s.resolveRoutesInfo(ctx, model, uid, orgID)
	if err != nil {
		return nil, failf(http.StatusInternalServerError, "internal", "服务器错误")
	}
	res := map[string]any{"userId": uid, "email": email, "orgId": orgID, "model": model, "group": nil, "fallbackUsed": false}
	// 可选 purpose（chat | code | auxiliary）：按用途筛选后的候选顺序；purposeFallback=all_routes 表示没有该用途的路由、回退到了全部路由
	if pu := purpose; pu != "" {
		if !slices.Contains(validPurposes, pu) {
			return nil, failf(http.StatusBadRequest, "request.invalid", "purpose 只能是 chat、code 或 auxiliary")
		}
		cfg := s.routingPurposeConfig(ctx)
		var pk purposePick
		cands, pk = selectForPurpose(cands, pu, cfg.CrossPurposeFallback, routeBreaker)
		res["purpose"], res["purposeFallback"], res["crossPurposeFallback"] = pu, pk.Fallback, cfg.CrossPurposeFallback
	}
	if pid := s.planIDFor(ctx, uid, orgID); pid != "" {
		name, _ := s.subjectLabel(ctx, "plan", pid)
		res["plan"] = map[string]any{"id": pid, "name": name}
	}
	if grp != nil {
		res["group"] = map[string]any{"id": grp.ID, "name": grp.Name, "reason": grp.Reason, "reasonText": groupReasonText[grp.Reason], "fallbackToAll": grp.FallbackToAll}
		used := len(cands) > 0
		for _, c := range cands {
			used = used && !c.InGroup
		}
		res["fallbackUsed"] = used
	}
	out := []map[string]any{}
	for i, c := range cands {
		out = append(out, map[string]any{
			"order": i + 1, "routeId": c.RouteID, "channelId": c.ChannelID, "channelName": c.ChannelName, "upstream": c.Upstream,
			"priority": c.Priority, "weight": c.Weight, "inGroup": c.InGroup, "breakerOpen": routeBreaker.open(c.ChannelID),
			"purposes": nonNil(c.Purposes), "crossPurpose": c.CrossPurpose, "channelType": c.UpstreamType,
		})
	}
	res["candidates"] = out
	return res, nil
}
