package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

var knownPerms = []string{"member:read", "member:write", "invite:create", "role:write", "usage:read", "audit:read", "org:write", permKBManage, permSpaceManage, permBillingManage}

func (s *Server) perms(ctx context.Context, userID, orgID string) ([]string, bool) {
	var p []string
	err := s.DB.QueryRow(ctx,
		`SELECT r.permissions FROM org_members m JOIN roles r ON r.id=m.role_id JOIN organizations o ON o.id=m.org_id
		 WHERE m.user_id=$1 AND m.org_id=$2 AND m.status='active' AND o.status='active'`, userID, orgID).Scan(&p)
	return p, err == nil
}

func (s *Server) requirePerm(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c := claimsOf(r)
			p, ok := s.perms(r.Context(), c.UserID, c.OrgID)
			if !ok || !slices.Contains(p, perm) {
				writeErr(w, http.StatusForbidden, "auth.forbidden", "没有权限执行此操作")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// ---------- 我的组织、切换、接受邀请 ----------

func (s *Server) listOrgs(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT o.id, o.name, o.icon, o.type, o.description, o.announcement, r.name, r.permissions,
		        m.role_id = $2::uuid,
		        (SELECT count(*) FROM org_members m2 WHERE m2.org_id=o.id AND m2.status='active')
		 FROM org_members m
		 JOIN organizations o ON o.id=m.org_id JOIN roles r ON r.id=m.role_id
		 WHERE m.user_id=$1 AND m.status='active' AND o.status='active' ORDER BY o.type, m.joined_at`, c.UserID, roleOwner)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, icon, typ, desc, ann, role string
		var p []string
		var isOwner bool
		var memberCount int
		if rows.Scan(&id, &name, &icon, &typ, &desc, &ann, &role, &p, &isOwner, &memberCount) == nil {
			out = append(out, map[string]any{
				"id": id, "name": name, "icon": icon, "type": typ, "description": desc, "announcement": ann,
				"role": role, "permissions": p, "isOwner": isOwner, "memberCount": memberCount, "active": id == c.OrgID,
			})
		}
	}
	rows.Close()
	s.addTeamBadges(r.Context(), c.UserID, out)
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// switchOrg 轮换刷新令牌并签发属于目标组织的新令牌。
func (s *Server) switchOrg(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RefreshToken string `json:"refreshToken"`
		OrgID        string `json:"orgId"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	if _, ok := s.perms(ctx, c.UserID, in.OrgID); !ok {
		writeErr(w, http.StatusForbidden, "org.not_member", "你不属于该组织")
		return
	}
	tag, _ := s.DB.Exec(ctx, `UPDATE user_sessions SET revoked_at=now() WHERE refresh_hash=$1 AND user_id=$2 AND revoked_at IS NULL AND expires_at > now()`, auth.HashToken(in.RefreshToken), c.UserID)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusUnauthorized, "auth.invalid_token", "登录已过期，请重新登录")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE users SET last_org_id=$2 WHERE id=$1`, c.UserID, in.OrgID)
	tp, err := s.issue(r, c.UserID, in.OrgID, c.PlatformRole)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, tp)
}

func normalizeInviteToken(raw string) string {
	t := strings.TrimSpace(raw)
	if t == "" {
		return ""
	}
	if strings.Contains(t, "invite=") {
		if u, err := url.Parse(t); err == nil {
			if q := strings.TrimSpace(u.Query().Get("invite")); q != "" {
				return q
			}
		}
		if idx := strings.Index(t, "invite="); idx >= 0 {
			rest := t[idx+len("invite="):]
			if amp := strings.IndexByte(rest, '&'); amp >= 0 {
				rest = rest[:amp]
			}
			return strings.TrimSpace(rest)
		}
	}
	return t
}

// ---------- 组织控制台 ----------

func (s *Server) consoleMembers(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	st := strings.TrimSpace(r.URL.Query().Get("status"))
	where, args := "m.org_id=$1", []any{claimsOf(r).OrgID}
	if q != "" {
		args = append(args, likePattern(q))
		n := strconv.Itoa(len(args))
		where += " AND (lower(u.email) LIKE $" + n + " OR lower(COALESCE(u.display_name,'')) LIKE $" + n + ")"
	}
	if st == "active" || st == "disabled" {
		args = append(args, st)
		where += " AND m.status=$" + strconv.Itoa(len(args))
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT u.id, u.email, COALESCE(u.display_name,''), m.status, m.role_id, r.name, m.joined_at, m.credit_cap_micro,
		   (SELECT COALESCE(sum(x.cost_micro),0)::bigint FROM usage_records x WHERE x.org_id=m.org_id AND x.user_id=m.user_id AND x.created_at>=`+monthStartSQL+`),
		   (SELECT public_id FROM user_avatars WHERE user_id=u.id)
		 FROM org_members m JOIN users u ON u.id=m.user_id JOIN roles r ON r.id=m.role_id
		 WHERE `+where+` ORDER BY m.joined_at`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, email, displayName, status, roleID, role string
		var at time.Time
		var capM *int64
		var monthM int64
		var avatar *string
		if rows.Scan(&id, &email, &displayName, &status, &roleID, &role, &at, &capM, &monthM, &avatar) == nil {
			out = append(out, map[string]any{
				"userId": id, "email": email, "displayName": displayName, "status": status,
				"roleId": roleID, "role": role, "isOwner": roleID == roleOwner,
				"joinedAt": at, "monthCostAmount": amtOf(monthM), "creditCapAmount": paidAmountJSON(capM), "avatarUrl": avatarURLPtr(avatar),
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) consoleRoles(w http.ResponseWriter, r *http.Request) {
	orgID := claimsOf(r).OrgID
	rows, err := s.DB.Query(r.Context(),
		`SELECT r.id, r.name, r.permissions, r.org_id IS NULL,
		        (SELECT count(*) FROM org_members m WHERE m.org_id=$1 AND m.role_id=r.id)
		 FROM roles r WHERE r.org_id IS NULL OR r.org_id=$1 ORDER BY r.org_id NULLS FIRST, r.created_at, r.name`, orgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name string
		var p []string
		var builtin bool
		var memberCount int
		if rows.Scan(&id, &name, &p, &builtin, &memberCount) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "permissions": p, "builtin": builtin, "memberCount": memberCount})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "knownPermissions": knownPerms})
}

func (s *Server) consoleCreateRole(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string   `json:"name"`
		Permissions []string `json:"permissions"`
	}
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "role.invalid", "角色名称必填")
		return
	}
	for _, p := range in.Permissions {
		if !slices.Contains(knownPerms, p) {
			writeErr(w, http.StatusBadRequest, "role.invalid", "未知权限："+p)
			return
		}
	}
	if in.Permissions == nil {
		in.Permissions = []string{}
	}
	if s.roleEditDenied(w, r, in.Permissions) {
		return
	}
	var id string
	if err := s.DB.QueryRow(r.Context(), `INSERT INTO roles (org_id,name,permissions) VALUES ($1,$2,$3) RETURNING id`, claimsOf(r).OrgID, in.Name, in.Permissions).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "role.create", "role", id, in)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) consoleDeleteRole(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM roles WHERE id=$1 AND org_id=$2`, id, claimsOf(r).OrgID)
	if err != nil {
		writeErr(w, http.StatusConflict, "role.in_use", "仍有成员使用该角色，无法删除")
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "role.not_found", "角色不存在或为内置角色")
		return
	}
	s.audit(r, "role.delete", "role", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) consoleInvitations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT i.id, COALESCE(i.email,''), r.name, i.expires_at, i.used_at, i.max_uses, i.use_count, i.note,
		        COALESCE(u.email,''), i.created_at, i.declined_at, i.role_id::text, `+invitePendingSQL+`
		 FROM invitations i JOIN roles r ON r.id=i.role_id LEFT JOIN users u ON u.id=i.created_by
		 WHERE i.org_id=$1 ORDER BY i.created_at DESC LIMIT 200`, claimsOf(r).OrgID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, email, role, note, creator string
		var exp, created time.Time
		var used, declined *time.Time
		var roleID string
		var pending bool
		var maxUses, useCount int
		if rows.Scan(&id, &email, &role, &exp, &used, &maxUses, &useCount, &note, &creator, &created, &declined, &roleID, &pending) == nil {
			out = append(out, map[string]any{
				"id": id, "email": email, "role": role, "expiresAt": exp, "usedAt": used,
				"maxUses": maxUses, "useCount": useCount, "note": note, "createdBy": creator, "createdAt": created,
				"declinedAt": declined, "roleId": roleID, "pending": pending,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) consoleCreateInvitation(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Email   string `json:"email"`
		RoleID  string `json:"roleId"`
		Days    int    `json:"days"`
		MaxUses *int   `json:"maxUses"` // 1=单次（默认），2..100=多次，0=不限次
		Note    string `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Days <= 0 || in.Days > 90 {
		in.Days = 7
	}
	maxUses := 1
	if in.MaxUses != nil {
		if *in.MaxUses < 0 || *in.MaxUses > 500 {
			writeErr(w, http.StatusBadRequest, "invite.invalid", "可用次数需在 0（不限）到 500 之间")
			return
		}
		maxUses = *in.MaxUses
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	note := strings.TrimSpace(in.Note)
	if utf8.RuneCountInString(note) > 100 {
		writeErr(w, http.StatusBadRequest, "invite.invalid", "备注不超过 100 字")
		return
	}
	var te *teamErr
	if in.RoleID, te = s.inviteRole(r.Context(), claimsOf(r).OrgID, claimsOf(r).UserID, in.RoleID); te != nil {
		te.write(w)
		return
	}
	if email != "" {
		if out, ok := s.inviteEmail(w, r, email, in.RoleID, note, in.Days); ok {
			s.audit(r, "invite.create", "invitation", out.ID, map[string]any{"email": email, "note": note})
			writeJSON(w, http.StatusCreated, out.json())
		}
		return
	}
	plain, hash := auth.NewRefreshToken() // 同样是 32 字节随机令牌
	var id string
	err := s.DB.QueryRow(r.Context(),
		`INSERT INTO invitations (org_id,email,token_hash,role_id,created_by,expires_at,max_uses,note)
		 SELECT $1,$2,$3,$4,$5,now()+make_interval(days=>$6),$7,$8 WHERE $4::uuid IN (SELECT id FROM roles WHERE org_id IS NULL OR org_id=$1) RETURNING id`,
		claimsOf(r).OrgID, nullIfEmpty(email), hash, in.RoleID, claimsOf(r).UserID, in.Days, maxUses, note).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invite.invalid", "角色不存在")
		return
	}
	s.audit(r, "invite.create", "invitation", id, map[string]any{"email": email, "maxUses": maxUses, "note": note})
	// 令牌只在此刻返回一次
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "token": plain, "path": "/?invite=" + plain, "link": s.publicOrigin(r) + "/?invite=" + plain, "maxUses": maxUses})
}

func (s *Server) consoleDeleteInvitation(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	tag, _ := s.DB.Exec(r.Context(), `DELETE FROM invitations WHERE id=$1 AND org_id=$2`, id, claimsOf(r).OrgID)
	if tag.RowsAffected() > 0 {
		s.audit(r, "invite.revoke", "invitation", id, nil)
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) consoleUsage(w http.ResponseWriter, r *http.Request) {
	days, _ := strconv.Atoi(r.URL.Query().Get("days"))
	if days <= 0 || days > 365 {
		days = 30
	}
	org := claimsOf(r).OrgID
	rows, err := s.DB.Query(r.Context(),
		`SELECT u.email, count(*), COALESCE(sum(x.input_tokens),0), COALESCE(sum(x.output_tokens),0), COALESCE(sum(x.credits),0), COALESCE(sum(x.cost_micro),0)
		 FROM usage_records x JOIN users u ON u.id=x.user_id
		 WHERE x.org_id=$1 AND x.created_at>now()-make_interval(days=>$2) GROUP BY u.email ORDER BY 6 DESC`, org, days)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	type row struct {
		Email                              string `json:"email"`
		Requests                           int64  `json:"requests"`
		InputTokens, OutputTokens, Credits int64
		CostMicro                          int64
	}
	var members []row
	for rows.Next() {
		var x row
		if rows.Scan(&x.Email, &x.Requests, &x.InputTokens, &x.OutputTokens, &x.Credits, &x.CostMicro) == nil {
			members = append(members, x)
		}
	}
	if r.URL.Query().Get("format") == "csv" {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="usage.csv"`)
		_, _ = w.Write([]byte("\xEF\xBB\xBF")) // 让 Excel 正确识别 UTF-8
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"成员", "请求数", "输入tokens", "输出tokens", "金额(" + s.currencyOf(r.Context()) + ")"})
		for _, m := range members {
			_ = cw.Write([]string{csvSafe(m.Email), strconv.FormatInt(m.Requests, 10), strconv.FormatInt(m.InputTokens, 10), strconv.FormatInt(m.OutputTokens, 10), strconv.FormatFloat(amtOf(m.CostMicro), 'f', -1, 64)})
		}
		cw.Flush()
		return
	}
	out := make([]map[string]any, 0, len(members))
	var totalReq, totalIn, totalOut, totalCostM int64
	for _, m := range members {
		totalReq += m.Requests
		totalIn += m.InputTokens
		totalOut += m.OutputTokens
		totalCostM += m.CostMicro
		out = append(out, map[string]any{"email": m.Email, "requests": m.Requests, "inputTokens": m.InputTokens, "outputTokens": m.OutputTokens, "credits": m.Credits, "costAmount": amtOf(m.CostMicro)})
	}
	mrows, _ := s.DB.Query(r.Context(),
		`SELECT model_slug, count(*), COALESCE(sum(credits),0), COALESCE(sum(cost_micro),0) FROM usage_records WHERE org_id=$1 AND created_at>now()-make_interval(days=>$2) GROUP BY model_slug ORDER BY 4 DESC`, org, days)
	models := []map[string]any{}
	if mrows != nil {
		defer mrows.Close()
		for mrows.Next() {
			var slug string
			var n, c, cm int64
			if mrows.Scan(&slug, &n, &c, &cm) == nil {
				models = append(models, map[string]any{"model": slug, "requests": n, "credits": c, "costAmount": amtOf(cm)})
			}
		}
	}
	dSpan := days
	if dSpan > 30 {
		dSpan = 30
	}
	drows, _ := s.DB.Query(r.Context(),
		`SELECT d::date, COALESCE(count(u.id),0), COALESCE(sum(u.cost_micro),0)
		 FROM generate_series(current_date - ($2::int - 1), current_date, '1 day') d
		 LEFT JOIN usage_records u ON u.org_id=$1 AND u.created_at::date=d::date
		 GROUP BY d ORDER BY d`, org, dSpan)
	daily := []map[string]any{}
	if drows != nil {
		defer drows.Close()
		for drows.Next() {
			var dt time.Time
			var n, cm int64
			if drows.Scan(&dt, &n, &cm) == nil {
				daily = append(daily, map[string]any{"date": dt.Format("2006-01-02"), "requests": n, "costAmount": amtOf(cm)})
			}
		}
	}
	var monthCostM int64
	_ = s.DB.QueryRow(r.Context(), `SELECT COALESCE(sum(cost_micro),0) FROM usage_records WHERE org_id=$1 AND created_at>=date_trunc('month', now())`, org).Scan(&monthCostM)
	_, pol := s.loadOrgPolicy(r.Context(), org)
	writeJSON(w, http.StatusOK, map[string]any{
		"days": days, "members": out, "models": models, "daily": daily,
		"totals": map[string]any{"requests": totalReq, "inputTokens": totalIn, "outputTokens": totalOut, "costAmount": amtOf(totalCostM)},
		"monthCostAmount": amtOf(monthCostM), "monthlyBudgetAmount": amtOf(pol.MonthlyBudgetMicro),
		"currency": s.currencyOf(r.Context()),
	})
}

func (s *Server) consoleAudit(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	csvOut := q.Get("format") == "csv"
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	if csvOut {
		limit = 20000
	}
	where, args := "a.org_id=$1", []any{claimsOf(r).OrgID}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args)))
	}
	if v := strings.TrimSpace(q.Get("actor")); v != "" {
		add("lower(COALESCE(u.email,'')) LIKE ?", likePattern(v))
	}
	if v := strings.TrimSpace(q.Get("action")); v != "" {
		add("lower(a.action) LIKE ?", likePattern(v))
	}
	for _, f := range []struct{ key, cond string }{{"from", "a.created_at >= ?::date"}, {"to", "a.created_at < ?::date + 1"}} {
		if v := q.Get(f.key); v != "" {
			if _, err := time.Parse("2006-01-02", v); err != nil {
				writeErr(w, http.StatusBadRequest, "request.invalid", f.key+" 需为 YYYY-MM-DD")
				return
			}
			add(f.cond, v)
		}
	}
	if v, _ := strconv.ParseInt(q.Get("before"), 10, 64); v > 0 {
		add("a.id < ?", v)
	}
	args = append(args, limit)
	rows, err := s.DB.Query(r.Context(),
		`SELECT a.id, COALESCE(u.email,''), a.action, COALESCE(a.target_type,''), COALESCE(a.target_id,''), a.detail, COALESCE(a.ip,''), a.created_at
		 FROM audit_logs a LEFT JOIN users u ON u.id=a.actor_id WHERE `+where+` ORDER BY a.id DESC LIMIT $`+strconv.Itoa(len(args)), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	var csvRows [][]string
	for rows.Next() {
		var id int64
		var actor, action, tt, tid, ip string
		var detail json.RawMessage
		var at time.Time
		if rows.Scan(&id, &actor, &action, &tt, &tid, &detail, &ip, &at) != nil {
			continue
		}
		if csvOut {
			csvRows = append(csvRows, []string{at.Format(time.RFC3339), actor, action, tt, tid, ip, string(detail)})
		} else {
			out = append(out, map[string]any{"id": id, "actor": actor, "action": action, "targetType": tt, "targetId": tid, "detail": detail, "ip": ip, "createdAt": at})
		}
	}
	if csvOut {
		s.audit(r, "export.audit", "audit", claimsOf(r).OrgID, map[string]any{"rows": len(csvRows)})
		writeCSV(w, "org-audit.csv", []string{"时间", "操作者", "动作", "对象类型", "对象 ID", "IP", "详情"}, csvRows)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "hasMore": len(out) == limit})
}

func (s *Server) consolePatchOrg(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	orgID := claimsOf(r).OrgID
	var in struct {
		Name         *string `json:"name"`
		Icon         *string `json:"icon"` // 一个表情或一两个字
		Description  *string `json:"description"`
		Announcement *string `json:"announcement"`
		Settings     *struct {
			SystemPrompt        *string  `json:"systemPrompt"`
			AllowMemberShare    *bool    `json:"allowMemberShare"`
			MonthlyBudgetAmount *float64 `json:"monthlyBudgetAmount"`
			DefaultInviteRoleID *string  `json:"defaultInviteRoleId"`
			DisabledFeatures    *[]string `json:"disabledFeatures"` // 团队关闭的功能（套餐功能开关名）
			DisabledModels      *[]string `json:"disabledModels"`   // 团队关闭的模型 slug
		} `json:"settings"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > 60 {
			writeErr(w, http.StatusBadRequest, "org.invalid", "组织名称必填，且不超过 60 字")
			return
		}
		in.Name = &n
	}
	if in.Icon != nil {
		ic := strings.TrimSpace(*in.Icon)
		if utf8.RuneCountInString(ic) > 8 {
			writeErr(w, http.StatusBadRequest, "org.invalid", "团队图标只能是一个表情或一两个字")
			return
		}
		in.Icon = &ic
	}
	if in.Description != nil {
		d := strings.TrimSpace(*in.Description)
		if utf8.RuneCountInString(d) > 300 {
			writeErr(w, http.StatusBadRequest, "org.invalid", "组织简介不超过 300 字")
			return
		}
		in.Description = &d
	}
	if in.Announcement != nil {
		a := strings.TrimSpace(*in.Announcement)
		if utf8.RuneCountInString(a) > 600 {
			writeErr(w, http.StatusBadRequest, "org.invalid", "组织公告不超过 600 字")
			return
		}
		in.Announcement = &a
	}
	var settingsJSON any
	if in.Settings != nil {
		_, pol := s.loadOrgPolicy(ctx, orgID)
		if in.Settings.SystemPrompt != nil {
			sp := strings.TrimSpace(*in.Settings.SystemPrompt)
			if utf8.RuneCountInString(sp) > 4000 {
				writeErr(w, http.StatusBadRequest, "org.invalid", "团队系统提示词不超过 4000 字")
				return
			}
			pol.SystemPrompt = sp
		}
		if in.Settings.AllowMemberShare != nil {
			v := *in.Settings.AllowMemberShare
			pol.AllowMemberShare = &v
		}
		if in.Settings.MonthlyBudgetAmount != nil {
			v := *in.Settings.MonthlyBudgetAmount
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1e8 {
				writeErr(w, http.StatusBadRequest, "org.invalid", "月度预算预警金额无效")
				return
			}
			pol.MonthlyBudgetMicro = int64(math.Round(v * microPerUnit))
		}
		if in.Settings.DefaultInviteRoleID != nil {
			rid := strings.TrimSpace(*in.Settings.DefaultInviteRoleID)
			if rid != "" {
				if rid == roleOwner {
					writeErr(w, http.StatusBadRequest, "org.invalid", "默认邀请角色不能为所有者")
					return
				}
				var ok bool
				_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM roles WHERE id=$1::uuid AND (org_id IS NULL OR org_id=$2))`, rid, orgID).Scan(&ok)
				if !ok {
					writeErr(w, http.StatusBadRequest, "role.not_found", "默认邀请角色不存在")
					return
				}
			}
			pol.DefaultInviteRoleID = rid
		}
		if msg := applyTeamSwitches(&pol, in.Settings.DisabledFeatures, in.Settings.DisabledModels); msg != "" {
			writeErr(w, http.StatusBadRequest, "org.invalid", msg)
			return
		}
		b, _ := json.Marshal(pol)
		settingsJSON = b
	}
	_, err := s.DB.Exec(ctx,
		`UPDATE organizations
		 SET name=COALESCE($2,name),
		     description=COALESCE($3,description),
		     announcement=COALESCE($4,announcement),
		     settings=COALESCE($5::jsonb,settings),
		     icon=COALESCE($6,icon)
		 WHERE id=$1`,
		orgID, in.Name, in.Description, in.Announcement, settingsJSON, in.Icon)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "org.update", "org", orgID, in)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 平台：组织 ----------

func (s *Server) platformCreateOrg(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name       string `json:"name"`
		OwnerEmail string `json:"ownerEmail"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	trialCfg, trialPlan := s.trialFor(ctx)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var owner string
	if err := tx.QueryRow(ctx, `SELECT id FROM users WHERE email=$1`, strings.ToLower(strings.TrimSpace(in.OwnerEmail))).Scan(&owner); err != nil || strings.TrimSpace(in.Name) == "" {
		writeErr(w, http.StatusBadRequest, "org.invalid", "组织名称必填，且所有者必须是已注册用户")
		return
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO organizations (name,slug,type) VALUES ($1,'t-'||gen_random_uuid(),'team') RETURNING id`, in.Name).Scan(&id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)`, id, owner, roleOwner); err != nil || s.startTrial(ctx, tx, id, owner, trialCfg, trialPlan) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "org.create", "org", id, in)
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}
