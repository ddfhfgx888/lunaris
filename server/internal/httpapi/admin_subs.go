package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// 管理端：用户的套餐 / 窗口用量摘要（批量查询）、订阅管理、用户详情。

// userPlanBrief 是用户当前生效的套餐（有效订阅优先，其次默认套餐）及对应的窗口限额。
type userPlanBrief struct {
	ID, Slug, Name   string
	Tier             int
	IsDefault        bool
	Limit5h, Limit7d int64
	SubID            string
	EndsAt           *time.Time
	Source, Note     string
}

func (b *userPlanBrief) json() any {
	if b == nil {
		return nil
	}
	return map[string]any{"id": b.ID, "slug": b.Slug, "name": b.Name, "tier": b.Tier, "isDefault": b.IsDefault}
}

// userPlanBriefs 一次查出一批用户的生效套餐：两条查询（订阅 + 默认套餐），不随用户数增长。
// 没有订阅且没有默认套餐的用户不在结果里（不限制）。
func (s *Server) userPlanBriefs(ctx context.Context, ids []string) map[string]*userPlanBrief {
	out := map[string]*userPlanBrief{}
	if len(ids) == 0 {
		return out
	}
	if rows, err := s.DB.Query(ctx,
		`SELECT DISTINCT ON (sub.user_id) sub.user_id::text, p.id::text, COALESCE(p.slug,''), p.name, p.tier, p.limit_5h_micro, p.limit_7d_micro,
		        sub.id::text, sub.ends_at, sub.source, sub.note
		 FROM subscriptions sub JOIN plans p ON p.id=sub.plan_id
		 WHERE sub.user_id = ANY($1::uuid[]) AND sub.ends_at>now()
		 ORDER BY sub.user_id, p.tier DESC, sub.ends_at DESC`, ids); err == nil {
		for rows.Next() {
			var uid string
			b := &userPlanBrief{}
			var ends time.Time
			if rows.Scan(&uid, &b.ID, &b.Slug, &b.Name, &b.Tier, &b.Limit5h, &b.Limit7d, &b.SubID, &ends, &b.Source, &b.Note) == nil {
				b.EndsAt = &ends
				out[uid] = b
			}
		}
		rows.Close()
	}
	d := &userPlanBrief{IsDefault: true}
	if s.DB.QueryRow(ctx, `SELECT id::text, COALESCE(slug,''), name, tier, limit_5h_micro, limit_7d_micro FROM plans WHERE is_default LIMIT 1`).
		Scan(&d.ID, &d.Slug, &d.Name, &d.Tier, &d.Limit5h, &d.Limit7d) == nil {
		for _, id := range ids {
			if out[id] == nil {
				cp := *d
				out[id] = &cp
			}
		}
	}
	return out
}

// userWindowUsed 一次查出一批用户在 5 小时 / 7 天滚动窗口内的已用金额（微单位，已按 limits_reset_at 截断）。
func (s *Server) userWindowUsed(ctx context.Context, ids []string) map[string][2]int64 {
	out := map[string][2]int64{}
	if len(ids) == 0 {
		return out
	}
	rows, err := s.DB.Query(ctx,
		`SELECT u.id::text,
		   COALESCE(sum(x.cost_micro) FILTER (WHERE x.created_at > GREATEST(now() - make_interval(secs => $2), COALESCE(u.limits_reset_at, '-infinity'::timestamptz))), 0)::bigint,
		   COALESCE(sum(x.cost_micro) FILTER (WHERE x.created_at > COALESCE(u.limits_reset_at, '-infinity'::timestamptz)), 0)::bigint
		 FROM users u LEFT JOIN usage_records x ON x.user_id=u.id AND NOT x.team_usage AND x.created_at > now() - make_interval(secs => $3)
		 WHERE u.id = ANY($1::uuid[]) GROUP BY u.id`, ids, window5h.Seconds(), window7d.Seconds())
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var a, b int64
		if rows.Scan(&id, &a, &b) == nil {
			out[id] = [2]int64{a, b}
		}
	}
	return out
}

// windowsJSON 生成 windows.fiveHour / sevenDay（与 /me/plan 同形；列表里不算 resetAt）。
func windowsJSON(plan *userPlanBrief, used [2]int64, cur string, boost quotaIncrease) map[string]any {
	var l5, l7 int64
	if plan != nil {
		l5, l7 = plan.Limit5h, plan.Limit7d
	}
	q := quotaState{W5: windowStat{Name: "5h", Window: window5h, LimitMicro: l5, UsedMicro: used[0]}, W7: windowStat{Name: "7d", Window: window7d, LimitMicro: l7, UsedMicro: used[1]}}
	q.applyIncrease(boost)
	return map[string]any{"fiveHour": q.W5.json(cur), "sevenDay": q.W7.json(cur)}
}

// ---------- 订阅 ----------

const subCols = `sub.id::text, sub.user_id::text, u.email, p.id::text, COALESCE(p.slug,''), p.name, p.tier, sub.starts_at, sub.ends_at, sub.source, sub.note, sub.canceled_at,
  CASE WHEN sub.canceled_at IS NOT NULL THEN 'canceled' WHEN sub.ends_at > now() THEN 'active' ELSE 'expired' END`

const subFrom = ` FROM subscriptions sub JOIN users u ON u.id=sub.user_id JOIN plans p ON p.id=sub.plan_id `

type subScanner interface{ Scan(dest ...any) error }

func scanSub(row subScanner) (map[string]any, error) {
	var id, uid, email, pid, slug, pname, source, note, status string
	var tier int
	var starts, ends time.Time
	var canceled *time.Time
	if err := row.Scan(&id, &uid, &email, &pid, &slug, &pname, &tier, &starts, &ends, &source, &note, &canceled, &status); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "userId": uid, "email": email, "planId": pid, "planSlug": slug, "planName": pname, "tier": tier,
		"startsAt": starts, "endsAt": ends, "source": source, "note": note, "canceledAt": canceled, "status": status}, nil
}

// resolvePlanRef：uuid 或 slug → 套餐。
func (s *Server) resolvePlanRef(ctx context.Context, ref string) (id, slug, name string, tier int, ok bool) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return
	}
	ok = s.DB.QueryRow(ctx, `SELECT id::text, COALESCE(slug,''), name, tier FROM plans WHERE audience='personal' AND (slug=$1 OR id::text=$1)`, ref).Scan(&id, &slug, &name, &tier) == nil
	return
}

// listSubscriptions：GET /platform/subscriptions?userId=&q=&planId=&status=active|expired|canceled&limit=&offset=
func (s *Server) listSubscriptions(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	q := r.URL.Query()
	where, args := "TRUE", []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + strings.ReplaceAll(cond, "?", "$"+strconv.Itoa(len(args)))
	}
	if v := strings.TrimSpace(q.Get("userId")); v != "" {
		if !uuidRe.MatchString(v) {
			writeErr(w, http.StatusBadRequest, "request.invalid", "userId 无效")
			return
		}
		add("sub.user_id = ?::uuid", v)
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		add("lower(u.email) LIKE ?", likePattern(v))
	}
	if v := strings.TrimSpace(q.Get("planId")); v != "" {
		pid, _, _, _, ok := s.resolvePlanRef(ctx, v)
		if !ok {
			pid = "00000000-0000-0000-0000-000000000000" // 套餐不存在：空列表
		}
		add("sub.plan_id = ?::uuid", pid)
	}
	switch st := q.Get("status"); st {
	case "", "all":
	case "active":
		where += " AND sub.canceled_at IS NULL AND sub.ends_at > now()"
	case "expired":
		where += " AND sub.canceled_at IS NULL AND sub.ends_at <= now()"
	case "canceled":
		where += " AND sub.canceled_at IS NOT NULL"
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "status 只能是 active / expired / canceled")
		return
	}
	limit, offset := 50, 0
	if v, _ := strconv.Atoi(q.Get("limit")); v > 0 && v <= 200 {
		limit = v
	}
	if v, _ := strconv.Atoi(q.Get("offset")); v > 0 {
		offset = v
	}
	var total int
	_ = s.DB.QueryRow(ctx, `SELECT count(*)`+subFrom+`WHERE `+where, args...).Scan(&total)
	args = append(args, limit, offset)
	rows, err := s.DB.Query(ctx,
		`SELECT `+subCols+subFrom+`WHERE `+where+fmt.Sprintf(` ORDER BY sub.starts_at DESC, sub.id LIMIT $%d OFFSET $%d`, len(args)-1, len(args)), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if m, err := scanSub(rows); err == nil {
			out = append(out, m)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "total": total, "limit": limit, "offset": offset})
}

// setUserSubscription：POST /platform/users/{id}/subscription { planId|slug, days|expiresAt, note }
// 更换：该用户当前所有有效订阅立即结束（记 canceled_at），再新建一条 source=admin 的订阅；到期后回落默认套餐。
func (s *Server) setUserSubscription(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := chi.URLParam(r, "id")
	var in struct {
		PlanID    string     `json:"planId"`
		Slug      string     `json:"slug"`
		Days      int        `json:"days"`
		ExpiresAt *time.Time `json:"expiresAt"`
		Note      string     `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	var email string
	if !uuidRe.MatchString(uid) || s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, uid).Scan(&email) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	ref := strings.TrimSpace(in.PlanID)
	if ref == "" {
		ref = strings.TrimSpace(in.Slug)
	}
	pid, slug, pname, _, ok := s.resolvePlanRef(ctx, ref)
	if !ok {
		writeErr(w, http.StatusBadRequest, "subscription.invalid", "套餐不存在（planId 或 slug）")
		return
	}
	now := time.Now()
	var ends time.Time
	switch {
	case in.ExpiresAt != nil:
		ends = *in.ExpiresAt
	case in.Days > 0:
		ends = now.AddDate(0, 0, in.Days)
	default:
		writeErr(w, http.StatusBadRequest, "subscription.invalid", "需要 days（天数）或 expiresAt（到期时间）")
		return
	}
	if !ends.After(now.Add(time.Minute)) || ends.After(now.AddDate(10, 0, 0)) {
		writeErr(w, http.StatusBadRequest, "subscription.invalid", "到期时间需在未来，且不超过 10 年")
		return
	}
	note := strings.TrimSpace(in.Note)
	if len([]rune(note)) > 200 {
		writeErr(w, http.StatusBadRequest, "subscription.invalid", "备注不超过 200 个字符")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	tag, err := tx.Exec(ctx, `UPDATE subscriptions SET ends_at=now(), canceled_at=now() WHERE user_id=$1 AND ends_at>now()`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var subID string
	if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (user_id, plan_id, starts_at, ends_at, source, note) VALUES ($1,$2,now(),$3,'admin',$4) RETURNING id::text`,
		uid, pid, ends, note).Scan(&subID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "user.subscription_set", "user", uid, map[string]any{"email": email, "planId": pid, "planSlug": slug, "planName": pname,
		"endsAt": ends, "days": in.Days, "note": note, "replaced": tag.RowsAffected()})
	sub, _ := scanSub(s.DB.QueryRow(ctx, `SELECT `+subCols+subFrom+`WHERE sub.id=$1`, subID))
	writeJSON(w, http.StatusCreated, map[string]any{"subscription": sub, "replaced": tag.RowsAffected()})
}

// cancelUserSubscription：DELETE /platform/users/{id}/subscription —— 立即结束该用户所有有效订阅，回落默认套餐（通常是 free）。
// 没有有效订阅时也返回 200（canceled: 0），不写审计。
func (s *Server) cancelUserSubscription(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := chi.URLParam(r, "id")
	var email string
	if !uuidRe.MatchString(uid) || s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, uid).Scan(&email) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	tag, err := s.DB.Exec(ctx, `UPDATE subscriptions SET ends_at=now(), canceled_at=now() WHERE user_id=$1 AND ends_at>now()`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if tag.RowsAffected() > 0 {
		s.audit(r, "user.subscription_cancel", "user", uid, map[string]any{"email": email, "canceled": tag.RowsAffected()})
	}
	writeJSON(w, http.StatusOK, map[string]any{"canceled": tag.RowsAffected()})
}

// ---------- 用户详情 ----------

// userDetail：GET /platform/users/{id}
func (s *Server) userDetail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	var email, status, role string
	var display *string
	var created time.Time
	var seen, lastLogin, resetAt *time.Time
	var sessions int
	if !uuidRe.MatchString(id) || s.DB.QueryRow(ctx,
		`SELECT u.email, u.display_name, u.status, u.platform_role, u.created_at, u.limits_reset_at,
		   (SELECT max(last_seen_at) FROM user_sessions WHERE user_id=u.id), (SELECT max(created_at) FROM user_sessions WHERE user_id=u.id),
		   (SELECT count(*) FROM user_sessions WHERE user_id=u.id AND revoked_at IS NULL AND expires_at>now())
		 FROM users u WHERE u.id=$1`, id).Scan(&email, &display, &status, &role, &created, &resetAt, &seen, &lastLogin, &sessions) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	cur := s.currencyOf(ctx)
	g := s.planGate(ctx, id, "") // 个人套餐；团队套餐见团队管理
	q := s.quotaOf(ctx, id, g)
	bal := s.balanceMicro(ctx, id)

	var plan any
	if g.planRow != nil {
		plan = map[string]any{"id": g.ID, "slug": g.Slug, "name": g.Name, "tier": g.Tier, "isDefault": g.EndsAt == nil, "endsAt": g.EndsAt,
			"limit5hAmount": amtOf(g.Limit5hMicro), "limit7dAmount": amtOf(g.Limit7dMicro)}
	}
	imgs := map[string]any{}
	for _, tier := range []string{"basic", "advanced"} {
		day, week := s.imageQuotaState(ctx, id, "", g, tier)
		imgs[tier] = map[string]any{"perDay": day.json(), "per7d": week.json()}
	}

	subs := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT `+subCols+subFrom+`WHERE sub.user_id=$1 ORDER BY sub.starts_at DESC LIMIT 10`, id); err == nil {
		for rows.Next() {
			if m, err := scanSub(rows); err == nil {
				subs = append(subs, m)
			}
		}
		rows.Close()
	}

	ledger := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT id, delta_micro, balance_after_micro, reason, COALESCE(ref_type,''), created_at FROM credit_ledger WHERE user_id=$1 ORDER BY id DESC LIMIT 20`, id); err == nil {
		for rows.Next() {
			var lid, d, after int64
			var reason, rt string
			var at time.Time
			if rows.Scan(&lid, &d, &after, &reason, &rt, &at) == nil {
				ledger = append(ledger, map[string]any{"id": lid, "amount": amtOf(d), "balanceAfterAmount": amtOf(after), "reason": reason, "refType": rt, "createdAt": at})
			}
		}
		rows.Close()
	}

	var req30, in30, out30, cost30, req24, cost24 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(input_tokens),0), COALESCE(sum(output_tokens),0), COALESCE(sum(cost_micro),0),
		count(*) FILTER (WHERE created_at > now() - interval '24 hours'), COALESCE(sum(cost_micro) FILTER (WHERE created_at > now() - interval '24 hours'),0)
		FROM usage_records WHERE user_id=$1 AND created_at > now() - interval '30 days'`, id).Scan(&req30, &in30, &out30, &cost30, &req24, &cost24)
	topModels := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT model_slug, count(*), COALESCE(sum(cost_micro),0) FROM usage_records WHERE user_id=$1 AND created_at > now() - interval '30 days'
		GROUP BY 1 ORDER BY 3 DESC, 2 DESC LIMIT 5`, id); err == nil {
		for rows.Next() {
			var m string
			var n, c int64
			if rows.Scan(&m, &n, &c) == nil {
				topModels = append(topModels, map[string]any{"model": m, "requests": n, "costAmount": amtOf(c)})
			}
		}
		rows.Close()
	}
	recent := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT model_slug, input_tokens, output_tokens, cost_micro, status, created_at FROM usage_records WHERE user_id=$1 ORDER BY id DESC LIMIT 10`, id); err == nil {
		for rows.Next() {
			var m, st string
			var i, o int
			var c int64
			var at time.Time
			if rows.Scan(&m, &i, &o, &c, &st, &at) == nil {
				recent = append(recent, map[string]any{"model": m, "inputTokens": i, "outputTokens": o, "costAmount": amtOf(c), "status": st, "createdAt": at})
			}
		}
		rows.Close()
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"id": id, "email": email, "displayName": display, "status": status, "banned": status == "disabled", "platformRole": role, "createdAt": created,
		"login":              map[string]any{"lastSeenAt": seen, "lastLoginAt": lastLogin, "activeSessions": sessions},
		"plan":               plan,
		"subscriptions":      subs,
		"boost":              s.quotaBoost(ctx, id),
		"windows":            map[string]any{"fiveHour": q.W5.json(cur), "sevenDay": q.W7.json(cur)},
		"limited":            q.Limited,
		"limitsResetAt":      resetAt,
		"extraUsage":         map[string]any{"enabled": s.extraUsageEnabled(ctx, id), "creditsAmount": amtOf(bal)},
		"extraCreditsAmount": amtOf(bal),
		"images":             imgs,
		"ledger":             ledger,
		"usage30d": map[string]any{"requests": req30, "inputTokens": in30, "outputTokens": out30, "costAmount": amtOf(cost30),
			"requests24h": req24, "cost24hAmount": amtOf(cost24), "topModels": topModels},
		"recentUsage": recent,
		"currency":    cur,
	})
}
