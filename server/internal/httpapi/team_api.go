// Team 版的用户端接口：套餐与席位、额度设置、用量、团队首页、开通引导、助手目录。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// teamCheckoutReady：在线支付已能购买团队套餐（team_plan 订单）。为 false 时界面引导使用兑换码或联系管理员。
var teamCheckoutReady = true

func (s *Server) teamAPIRoutes(r chi.Router) {
	r.Get("/billing", s.getTeamBilling)
	r.Patch("/billing", s.patchTeamBilling)
	r.Patch("/members/{userId}/cap", s.patchMemberCap)
	r.Get("/plans", s.listTeamPlans)
	r.Post("/quote", s.postTeamQuote)
	r.Get("/orders", s.listTeamOrders)
	r.Get("/usage", s.teamUsage)
	r.Get("/home", s.teamHome)
	r.Patch("/setup", s.patchTeamSetup)
	r.Get("/assistants", s.teamAssistants)
}

// teamPerm：当前空间是团队，且本人至少有其中一项权限。
func (s *Server) teamPerm(w http.ResponseWriter, r *http.Request, any ...string) ([]string, bool) {
	p, ok := s.requireTeam(w, r)
	if !ok {
		return nil, false
	}
	if len(any) > 0 && !slices.ContainsFunc(any, func(x string) bool { return slices.Contains(p, x) }) {
		errForbidden.write(w)
		return nil, false
	}
	return p, true
}

// ---------- 展示 ----------

// teamPlanJSON：GET /me/plan 在团队空间里附带的 team 字段。
func (s *Server) teamPlanJSON(ctx context.Context, uid string, g effPlan, q quotaState, cur string) map[string]any {
	t := g.Team
	used, limit := s.memberCredit(ctx, s.DB, t.OrgID, uid, t.DefaultCap)
	out := map[string]any{"orgId": t.OrgID, "locked": t.Locked, "seats": t.Seats, "members": s.activeMembers(ctx, s.DB, t.OrgID),
		"quotaMode": quotaModeOf(t), "sharedMemberPercent": t.SharedPct, "extraEnabled": t.ExtraOn,
		"creditUsedMonthAmount": amtOf(used), "creditCapAmount": paidAmountJSON(limit)}
	if len(q.Member) == 2 {
		out["memberWindows"] = map[string]any{"fiveHour": q.Member[0].json(cur), "sevenDay": q.Member[1].json(cur)}
	}
	return out
}

// addTeamBadges 给空间列表补上套餐名、是否锁定与到期时间。
func (s *Server) addTeamBadges(ctx context.Context, uid string, list []map[string]any) {
	if s.billingCfg(ctx).Disabled {
		return
	}
	for _, o := range list {
		if o["type"] != "team" {
			if name, _, ends, ok := s.planFor(ctx, uid, ""); ok {
				o["plan"] = map[string]any{"name": name, "endsAt": ends, "locked": false}
			} else if g := s.planGate(ctx, uid, ""); g.planRow != nil {
				o["plan"] = map[string]any{"name": g.Name, "endsAt": nil, "locked": false}
			}
			continue
		}
		per, _ := s.teamPeriod(ctx, s.DB, o["id"].(string))
		if per == nil {
			o["plan"] = map[string]any{"name": "", "endsAt": nil, "locked": true}
			continue
		}
		o["plan"] = map[string]any{"name": per.PlanName, "endsAt": per.ChainEnd, "locked": false, "trial": per.free(), "seats": per.Seats}
	}
}

// applyTeamSwitches 校验并合并团队的功能与模型开关。
func applyTeamSwitches(pol *orgPolicy, features, models *[]string) string {
	if features != nil {
		out := []string{}
		for _, f := range *features {
			if _, ok := planFeatureLabels[f]; !ok {
				return "未知的功能开关：" + f
			}
			if !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
		pol.DisabledFeatures = out
	}
	if models != nil {
		if len(*models) > 500 {
			return "关闭的模型最多 500 个"
		}
		out := []string{}
		for _, m := range *models {
			if m != "" && len(m) <= 200 && !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
		pol.DisabledModels = out
	}
	return ""
}

type teamBillingRow struct {
	Mode       string
	Pct        *int
	Extra      bool
	DefaultCap *int64
	NextSeats  *int
}

func (s *Server) loadTeamBilling(ctx context.Context, q dbq, orgID string) teamBillingRow {
	b := teamBillingRow{Mode: "member"}
	_ = q.QueryRow(ctx, `SELECT quota_mode, shared_member_pct, extra_enabled, default_member_cap_micro, next_seats FROM org_billing WHERE org_id=$1`, orgID).
		Scan(&b.Mode, &b.Pct, &b.Extra, &b.DefaultCap, &b.NextSeats)
	return b
}

// teamBillingJSON：套餐、席位、额度方式与团队额度的完整状态（团队账单页与平台团队详情共用）。
func (s *Server) teamBillingJSON(ctx context.Context, orgID string) map[string]any {
	off := s.billingCfg(ctx).Disabled
	b := s.loadTeamBilling(ctx, s.DB, orgID)
	members := s.activeMembers(ctx, s.DB, orgID)
	var pending int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM invitations i WHERE i.org_id=$1 AND i.email IS NOT NULL AND `+invitePendingSQL, orgID).Scan(&pending)
	var monthCredit int64
	_ = s.DB.QueryRow(ctx, `SELECT GREATEST(COALESCE(-sum(delta_micro),0),0)::bigint FROM org_credit_ledger WHERE org_id=$1 AND reason IN ('usage','usage_trueup') AND created_at>=`+monthStartSQL, orgID).Scan(&monthCredit)
	out := map[string]any{"billingDisabled": off, "locked": false, "plan": nil, "period": nil, "quotaMode": b.Mode, "sharedMemberPercent": b.Pct, "extraEnabled": b.Extra,
		"defaultMemberCapAmount": paidAmountJSON(b.DefaultCap), "nextSeats": b.NextSeats, "creditAmount": amtOf(s.teamCreditMicro(ctx, orgID)),
		"creditUsedMonthAmount": amtOf(monthCredit), "creditResetAt": nextMonthStart(), "currency": s.currencyOf(ctx), "purchasable": teamCheckoutReady}
	seats := map[string]any{"total": 0, "used": members, "pending": pending, "available": nil}
	out["seats"] = seats
	if off {
		return out
	}
	per, _ := s.teamPeriod(ctx, s.DB, orgID)
	out["locked"] = per == nil
	if per != nil {
		if p, err := s.loadPlan(ctx, per.PlanID); err == nil {
			out["plan"] = s.planJSON(ctx, p)
		}
		out["period"] = map[string]any{"id": per.ID, "source": per.Source, "free": per.free(), "seats": per.BaseSeats, "startsAt": per.StartsAt, "endsAt": per.EndsAt, "paidThrough": per.ChainEnd}
		seats["total"], seats["available"] = per.Seats, max(0, per.Seats-members)
	}
	history := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT b.id::text, p.name, b.seats, b.starts_at, b.ends_at, b.source, b.note, b.canceled_at FROM org_subscriptions b JOIN plans p ON p.id=b.plan_id
		WHERE b.org_id=$1 ORDER BY b.starts_at DESC, b.created_at DESC LIMIT 50`, orgID); err == nil {
		for rows.Next() {
			var id, name, src, note string
			var n int
			var a, e time.Time
			var c *time.Time
			if rows.Scan(&id, &name, &n, &a, &e, &src, &note, &c) == nil {
				history = append(history, map[string]any{"id": id, "plan": name, "seats": n, "startsAt": a, "endsAt": e, "source": src, "note": note, "canceledAt": c})
			}
		}
		rows.Close()
	}
	addons := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, seats, starts_at, ends_at, source FROM org_seat_addons WHERE org_id=$1 AND canceled_at IS NULL AND ends_at>now() ORDER BY starts_at`, orgID); err == nil {
		for rows.Next() {
			var id, src string
			var n int
			var a, e time.Time
			if rows.Scan(&id, &n, &a, &e, &src) == nil {
				addons = append(addons, map[string]any{"id": id, "seats": n, "startsAt": a, "endsAt": e, "source": src})
			}
		}
		rows.Close()
	}
	out["periods"], out["addons"] = history, addons
	return out
}

// GET /team/billing：所有成员都能看到套餐与席位概况；明细只给能管理账单或查看用量的人。
func (s *Server) getTeamBilling(w http.ResponseWriter, r *http.Request) {
	p, ok := s.requireTeam(w, r)
	if !ok {
		return
	}
	out := s.teamBillingJSON(r.Context(), claimsOf(r).OrgID)
	out["canManage"] = slices.Contains(p, permBillingManage)
	if !slices.Contains(p, permBillingManage) && !slices.Contains(p, "usage:read") {
		for _, k := range []string{"periods", "addons", "nextSeats", "creditAmount", "creditUsedMonthAmount", "defaultMemberCapAmount"} {
			delete(out, k)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func capMicro(v *float64) (*int64, bool) {
	if v == nil {
		return nil, true
	}
	if math.IsNaN(*v) || *v < 0 || *v > 1e8 {
		return nil, false
	}
	m := microOf(*v)
	return &m, true
}

// PATCH /team/billing：额度方式、额外用量、成员月上限、下一周期席位。立即生效。
func (s *Server) patchTeamBilling(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.teamPerm(w, r, permBillingManage); !ok {
		return
	}
	var in struct {
		QuotaMode              *string           `json:"quotaMode"`
		SharedMemberPercent    nullable[int]     `json:"sharedMemberPercent"`
		ExtraEnabled           *bool             `json:"extraEnabled"`
		DefaultMemberCapAmount nullable[float64] `json:"defaultMemberCapAmount"`
		NextSeats              nullable[int]     `json:"nextSeats"`
	}
	if !decode(w, r, &in) {
		return
	}
	bad := func(msg string) { writeErr(w, http.StatusBadRequest, "team.invalid", msg) }
	if in.QuotaMode != nil && *in.QuotaMode != "member" && *in.QuotaMode != "shared" {
		bad("额度方式只能是 member 或 shared")
		return
	}
	if v := in.SharedMemberPercent.Val; v != nil && (*v < 1 || *v > 100) {
		bad("单个成员的占比应在 1 到 100 之间")
		return
	}
	limit, ok := capMicro(in.DefaultMemberCapAmount.Val)
	if !ok {
		bad("月上限金额无效")
		return
	}
	ctx, orgID := r.Context(), claimsOf(r).OrgID
	if !s.orgTx(w, ctx, orgID, func(tx pgx.Tx, _ string) *teamErr {
		b := s.loadTeamBilling(ctx, tx, orgID)
		if in.QuotaMode != nil {
			b.Mode = *in.QuotaMode
		}
		if in.SharedMemberPercent.Set {
			b.Pct = in.SharedMemberPercent.Val
		}
		if in.ExtraEnabled != nil {
			b.Extra = *in.ExtraEnabled
		}
		if in.DefaultMemberCapAmount.Set {
			b.DefaultCap = limit
		}
		if in.NextSeats.Set {
			if n := in.NextSeats.Val; n != nil {
				lo, hi := 1, 10000
				if per, _ := s.teamPeriod(ctx, tx, orgID); per != nil {
					_ = tx.QueryRow(ctx, `SELECT seat_min, seat_max FROM plans WHERE id=$1`, per.PlanID).Scan(&lo, &hi)
				}
				if *n < lo || *n > hi {
					return seatRangeErr(lo, hi)
				}
				if m := s.activeMembers(ctx, tx, orgID); *n < m {
					return seatsBelowMembers(m)
				}
			}
			b.NextSeats = in.NextSeats.Val
		}
		if _, err := tx.Exec(ctx, `INSERT INTO org_billing (org_id, quota_mode, shared_member_pct, extra_enabled, default_member_cap_micro, next_seats) VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (org_id) DO UPDATE SET quota_mode=$2, shared_member_pct=$3, extra_enabled=$4, default_member_cap_micro=$5, next_seats=$6, updated_at=now()`,
			orgID, b.Mode, b.Pct, b.Extra, b.DefaultCap, b.NextSeats); err != nil {
			return errTeamInternal
		}
		return nil
	}) {
		return
	}
	s.audit(r, "team.billing_update", "org", orgID, map[string]any{"quotaMode": in.QuotaMode, "sharedMemberPercent": in.SharedMemberPercent.Val, "extraEnabled": in.ExtraEnabled,
		"defaultMemberCapAmount": in.DefaultMemberCapAmount.Val, "nextSeats": in.NextSeats.Val})
	s.getTeamBilling(w, r)
}

// PATCH /team/members/{userId}/cap {capAmount: number|null}：单独设置某个成员的团队额度月上限；null = 用团队默认值。
func (s *Server) patchMemberCap(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.teamPerm(w, r, permBillingManage); !ok {
		return
	}
	var in struct {
		CapAmount *float64 `json:"capAmount"`
	}
	if !decode(w, r, &in) {
		return
	}
	limit, ok := capMicro(in.CapAmount)
	if !ok {
		writeErr(w, http.StatusBadRequest, "team.invalid", "月上限金额无效")
		return
	}
	uid, orgID := chi.URLParam(r, "userId"), claimsOf(r).OrgID
	tag, err := s.DB.Exec(r.Context(), `UPDATE org_members SET credit_cap_micro=$3 WHERE org_id=$1 AND user_id::text=$2`, orgID, uid, limit)
	if err != nil || tag.RowsAffected() == 0 {
		errNoMember.write(w)
		return
	}
	s.audit(r, "team.member_cap", "user", uid, in)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 选购 ----------

// GET /team/plans：可选的团队套餐。
func (s *Server) listTeamPlans(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireTeam(w, r); !ok {
		return
	}
	ctx := r.Context()
	out := []map[string]any{}
	if s.billingCfg(ctx).Disabled {
		writeJSON(w, http.StatusOK, map[string]any{"data": out, "purchasable": false})
		return
	}
	cur := s.currencyOf(ctx)
	rows, err := s.DB.Query(ctx, `SELECT `+planCols+` FROM plans p WHERE p.audience='team' ORDER BY p.tier, p.created_at`)
	if err != nil {
		errTeamInternal.write(w)
		return
	}
	defer rows.Close()
	for rows.Next() {
		if p, err := scanPlan(rows); err == nil {
			j := p.json()
			j["currency"], j["onSale"] = cur, p.Team.SeatPrice > 0
			out = append(out, j)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "purchasable": teamCheckoutReady, "priceCurrency": orderCurrency})
}

// GET /team/orders：团队的购买记录（最近 100 条），只给能管理账单的人。付款入口只给下单的人自己，别人看不到。
// review 表示已收到付款但要由平台管理员核对。
func (s *Server) listTeamOrders(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.teamPerm(w, r, permBillingManage); !ok {
		return
	}
	ctx, c := r.Context(), claimsOf(r)
	rows, err := s.DB.Query(ctx, `SELECT `+payOrderCols+`, COALESCE(NULLIF(u.display_name,''), u.email, '') FROM payment_orders o LEFT JOIN users u ON u.id=o.user_id
		WHERE o.target_type='team' AND o.target_id=$1::uuid ORDER BY o.created_at DESC LIMIT 100`, c.OrgID)
	if err != nil {
		errTeamInternal.write(w)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var buyer string
		o, err := scanPayOrder(rows, &buyer)
		if err != nil {
			errTeamInternal.write(w)
			return
		}
		m := o.view(w, false)
		mine := sv(o.UserID) == c.UserID
		m["buyer"], m["mine"] = buyer, mine
		if !mine {
			delete(m, "payUrl")
			delete(m, "qrcode")
			delete(m, "urlscheme")
		}
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// POST /team/quote {planId, action, seats}：算出应付金额与有效期，不产生订单。
func (s *Server) postTeamQuote(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PlanID string `json:"planId"`
		Action string `json:"action"`
		Seats  int    `json:"seats"`
	}
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	q, err := s.teamQuote(r.Context(), OrderQuoteIn{BuyerID: c.UserID, PlanID: in.PlanID, TeamID: c.OrgID, Action: in.Action, Seats: in.Seats})
	if err != nil {
		var te *teamErr
		if !errors.As(err, &te) {
			te = errTeamInternal
		}
		te.write(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"title": trOrderName(w, "", q.Title), "planId": q.PlanID, "action": q.Action, "seats": q.Seats, "currency": q.Currency,
		"amountCents": q.AmountCents, "amount": float64(q.AmountCents) / 100, "unitPriceCents": q.UnitPriceCents,
		"periodStart": q.PeriodStart, "periodEnd": q.PeriodEnd, "purchasable": teamCheckoutReady})
}

// ---------- 用量 ----------

// GET /team/usage：额度窗口与每位成员的用量合计。只有数字，不含任何对话内容。
func (s *Server) teamUsage(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.teamPerm(w, r, "usage:read", permBillingManage); !ok {
		return
	}
	ctx, c := r.Context(), claimsOf(r)
	g := s.planGate(ctx, c.UserID, c.OrgID)
	cur := s.currencyOf(ctx)
	var l5, l7 int64
	if g.planRow != nil {
		l5, l7 = g.Limit5hMicro, g.Limit7dMicro
	}
	n := int64(max(g.Team.Seats, 0)) // 每人一份时，全队合计同样是 单份 × 席位
	w5 := s.teamWindow(ctx, c.OrgID, "", "5h", window5h, l5*n)
	w7 := s.teamWindow(ctx, c.OrgID, "", "7d", window7d, l7*n)
	m5, m7 := l5, l7 // 单个成员的上限
	if g.Team.Shared {
		m5, m7 = l5*n, l7*n
		if g.Team.SharedPct > 0 {
			m5, m7 = m5*int64(g.Team.SharedPct)/100, m7*int64(g.Team.SharedPct)/100
		}
	}
	rows, err := s.DB.Query(ctx,
		`SELECT u.id::text, u.email, COALESCE(u.display_name,''), m.status, r.name, m.credit_cap_micro,
		   COALESCE(x.c5,0)::bigint, COALESCE(x.c7,0)::bigint, COALESCE(x.cm,0)::bigint, COALESCE(x.rm,0)::bigint, COALESCE(l.used,0)::bigint
		 FROM org_members m JOIN users u ON u.id=m.user_id JOIN roles r ON r.id=m.role_id
		 LEFT JOIN (SELECT user_id, sum(cost_micro) FILTER (WHERE created_at>$2) c5, sum(cost_micro) FILTER (WHERE created_at>$3) c7,
		     sum(cost_micro) FILTER (WHERE created_at>=`+monthStartSQL+`) cm, count(*) FILTER (WHERE created_at>=`+monthStartSQL+`) rm
		   FROM usage_records WHERE org_id=$1 AND team_usage AND created_at > LEAST($3, `+monthStartSQL+`) GROUP BY user_id) x ON x.user_id=m.user_id
		 LEFT JOIN (SELECT user_id, GREATEST(-sum(delta_micro),0) used FROM org_credit_ledger WHERE org_id=$1 AND reason IN ('usage','usage_trueup') AND created_at>=`+monthStartSQL+` GROUP BY user_id) l ON l.user_id=m.user_id
		 WHERE m.org_id=$1 ORDER BY COALESCE(x.cm,0) DESC, m.joined_at LIMIT 1000`, c.OrgID, time.Now().Add(-window5h), time.Now().Add(-window7d))
	if err != nil {
		errTeamInternal.write(w)
		return
	}
	defer rows.Close()
	members := []map[string]any{}
	for rows.Next() {
		var id, email, name, status, role string
		var limit *int64
		var c5, c7, cm, rm, credit int64
		if rows.Scan(&id, &email, &name, &status, &role, &limit, &c5, &c7, &cm, &rm, &credit) != nil {
			continue
		}
		eff := limit
		if eff == nil {
			eff = g.Team.DefaultCap
		}
		members = append(members, map[string]any{"userId": id, "email": email, "displayName": name, "status": status, "role": role,
			"fiveHour": windowStat{Name: "5h", Window: window5h, LimitMicro: m5, UsedMicro: c5}.json(cur), "sevenDay": windowStat{Name: "7d", Window: window7d, LimitMicro: m7, UsedMicro: c7}.json(cur),
			"monthCostAmount": amtOf(cm), "monthRequests": rm, "creditUsedMonthAmount": amtOf(credit), "creditCapAmount": paidAmountJSON(eff), "customCap": limit != nil})
	}
	writeJSON(w, http.StatusOK, map[string]any{"windows": map[string]any{"fiveHour": w5.json(cur), "sevenDay": w7.json(cur)}, "quotaMode": quotaModeOf(g.Team),
		"seats": g.Team.Seats, "members": members, "currency": cur, "locked": g.Team.Locked,
		"privacy": i18n.For(w, "只统计用量数字，管理员看不到成员的私人对话")})
}

// ---------- 首页与开通引导 ----------

type teamSetup struct {
	Skipped   []string `json:"skipped"`
	Dismissed bool     `json:"dismissed"`
}

var teamSetupSteps = []string{"plan", "invite", "instructions", "knowledge"}

// GET /team/home：最近的共享内容、我的额度与开通清单。
func (s *Server) teamHome(w http.ResponseWriter, r *http.Request) {
	perms, ok := s.requireTeam(w, r)
	if !ok {
		return
	}
	ctx, c := r.Context(), claimsOf(r)
	var name, icon, desc, ann string
	var raw []byte
	var members, invites, chats, projects, assistants, kbs int
	if s.DB.QueryRow(ctx, `SELECT o.name, o.icon, o.description, o.announcement, o.settings,
		  (SELECT count(*) FROM org_members m WHERE m.org_id=o.id AND m.status='active'), (SELECT count(*) FROM invitations i WHERE i.org_id=o.id AND `+invitePendingSQL+`),
		  (SELECT count(*) FROM chats x WHERE x.org_id=o.id AND x.team_shared AND NOT x.archived), (SELECT count(*) FROM projects x WHERE x.org_id=o.id AND x.visibility='team'),
		  (SELECT count(*) FROM assistants x WHERE x.org_id=o.id AND x.visibility='org'), (SELECT count(*) FROM knowledge_bases x WHERE x.org_id=o.id)
		FROM organizations o WHERE o.id=$1`, c.OrgID).Scan(&name, &icon, &desc, &ann, &raw, &members, &invites, &chats, &projects, &assistants, &kbs) != nil {
		errTeamInternal.write(w)
		return
	}
	var pol orgPolicy
	_ = json.Unmarshal(raw, &pol)
	var st teamSetup
	_ = json.Unmarshal(pol.Setup, &st)
	off := s.billingCfg(ctx).Disabled
	locked := s.teamLocked(ctx, c.OrgID)
	done := map[string]bool{"plan": !locked, "invite": members > 1 || invites > 0, "instructions": pol.SystemPrompt != "", "knowledge": kbs > 0}
	steps := []map[string]any{}
	for _, k := range teamSetupSteps {
		if k == "plan" && off {
			continue
		}
		steps = append(steps, map[string]any{"id": k, "done": done[k], "skipped": slices.Contains(st.Skipped, k)})
	}
	recent := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT * FROM (
		  (SELECT 'chat' AS kind, x.id::text, x.title AS name, x.updated_at AS at, COALESCE(NULLIF(u.display_name,''), u.email) AS author FROM chats x JOIN users u ON u.id=x.user_id
		    WHERE x.org_id=$1 AND x.team_shared AND NOT x.archived AND NOT x.is_temporary ORDER BY x.updated_at DESC LIMIT 8)
		  UNION ALL (SELECT 'project', x.id::text, x.name, x.created_at, COALESCE(NULLIF(u.display_name,''), u.email) FROM projects x JOIN users u ON u.id=x.owner_id
		    WHERE x.org_id=$1 AND x.visibility='team' ORDER BY x.created_at DESC LIMIT 8)
		  UNION ALL (SELECT 'assistant', x.id::text, x.name, x.created_at, COALESCE(NULLIF(u.display_name,''), u.email) FROM assistants x JOIN users u ON u.id=x.owner_id
		    WHERE x.org_id=$1 AND x.visibility='org' ORDER BY x.created_at DESC LIMIT 8)) z ORDER BY at DESC LIMIT 8`, c.OrgID); err == nil {
		for rows.Next() {
			var kind, id, n, by string
			var at time.Time
			if rows.Scan(&kind, &id, &n, &at, &by) == nil {
				recent = append(recent, map[string]any{"kind": kind, "id": id, "name": n, "at": at, "author": by})
			}
		}
		rows.Close()
	}
	g := s.planGate(ctx, c.UserID, c.OrgID)
	cur := s.currencyOf(ctx)
	q := s.quotaOf(ctx, c.UserID, g)
	quota := s.teamPlanJSON(ctx, c.UserID, g, q, cur)
	quota["limited"], quota["windows"] = q.Limited, map[string]any{"fiveHour": q.W5.json(cur), "sevenDay": q.W7.json(cur)}
	writeJSON(w, http.StatusOK, map[string]any{"id": c.OrgID, "name": name, "icon": icon, "description": desc, "announcement": ann, "permissions": perms,
		"billingDisabled": off, "locked": locked, "counts": map[string]int{"members": members, "invites": invites, "chats": chats, "projects": projects, "assistants": assistants, "knowledge": kbs},
		"recent": recent, "quota": quota, "setup": map[string]any{"steps": steps, "dismissed": st.Dismissed}})
}

// PATCH /team/setup {skipped?, dismissed?}：记录引导里跳过的步骤；完成与否由实际数据判断。
func (s *Server) patchTeamSetup(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.teamPerm(w, r, "org:write"); !ok {
		return
	}
	var in struct {
		Skipped   *[]string `json:"skipped"`
		Dismissed *bool     `json:"dismissed"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx, orgID := r.Context(), claimsOf(r).OrgID
	if s.orgTx(w, ctx, orgID, func(tx pgx.Tx, _ string) *teamErr {
		var raw []byte
		var st teamSetup
		_ = tx.QueryRow(ctx, `SELECT COALESCE(settings->'setup','{}'::jsonb) FROM organizations WHERE id=$1`, orgID).Scan(&raw)
		_ = json.Unmarshal(raw, &st)
		if in.Skipped != nil {
			st.Skipped = []string{}
			for _, k := range teamSetupSteps {
				if slices.Contains(*in.Skipped, k) {
					st.Skipped = append(st.Skipped, k)
				}
			}
		}
		if in.Dismissed != nil {
			st.Dismissed = *in.Dismissed
		}
		b, _ := json.Marshal(st)
		if _, err := tx.Exec(ctx, `UPDATE organizations SET settings=jsonb_set(settings,'{setup}',$2::jsonb) WHERE id=$1`, orgID, b); err != nil {
			return errTeamInternal
		}
		return nil
	}) {
		w.WriteHeader(http.StatusNoContent)
	}
}

// GET /team/assistants：团队助手目录，含创建者与使用次数（只统计次数，不含对话内容）。
func (s *Server) teamAssistants(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.requireTeam(w, r); !ok {
		return
	}
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT a.id::text, a.name, a.description, a.default_model, COALESCE(NULLIF(u.display_name,''), u.email), a.owner_id=$2, a.created_at,
		   (SELECT count(*) FROM chats x WHERE x.assistant_id=a.id AND x.org_id=$1), (SELECT count(DISTINCT x.user_id) FROM chats x WHERE x.assistant_id=a.id AND x.org_id=$1),
		   (SELECT count(*) FROM assistant_kbs k WHERE k.assistant_id=a.id)
		 FROM assistants a JOIN users u ON u.id=a.owner_id WHERE a.org_id=$1 AND a.visibility='org' ORDER BY 8 DESC, a.created_at DESC LIMIT 500`, c.OrgID, c.UserID)
	if err != nil {
		errTeamInternal.write(w)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, desc, model, owner string
		var mine bool
		var at time.Time
		var uses, users, kbs int
		if rows.Scan(&id, &name, &desc, &model, &owner, &mine, &at, &uses, &users, &kbs) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "description": desc, "defaultModel": model, "owner": owner, "mine": mine, "createdAt": at,
				"uses": uses, "users": users, "knowledge": kbs})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}
