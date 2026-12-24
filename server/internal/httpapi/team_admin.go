// Team 版的发放入口：平台管理员开通 / 延长 / 调整席位 / 调整团队额度，以及团队兑换码。
package httpapi

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

func (s *Server) platformTeamRoutes(r chi.Router) {
	r.Post("/orgs/{id}/team-plan", s.platformGrantTeamPlan)
	r.Delete("/orgs/{id}/team-plan/{periodId}", s.platformCancelTeamPeriod)
	r.Patch("/orgs/{id}/seats", s.platformSetSeats)
	r.Post("/orgs/{id}/credits", s.platformTeamCredits)
}

// trialFor：平台设置了新团队试用时返回设置与试用套餐；否则天数为 0。
func (s *Server) trialFor(ctx context.Context) (teamSettings, *planRow) {
	cfg := s.teamCfg(ctx)
	if cfg.TrialDays <= 0 || s.billingCfg(ctx).Disabled {
		return teamSettings{}, nil
	}
	return cfg, s.defaultTeamPlan(ctx)
}

// GET /platform/orgs?q=&state=active|expired：团队列表，含套餐、席位、到期与近 30 天用量。
func (s *Server) platformOrgs(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	rows, err := s.DB.Query(r.Context(),
		`SELECT * FROM (SELECT o.id::text, o.name, o.icon, o.type, o.status, o.created_at,
		   (SELECT count(*) FROM org_members m WHERE m.org_id=o.id AND m.status='active') AS members,
		   COALESCE((SELECT u.email FROM org_members m JOIN users u ON u.id=m.user_id WHERE m.org_id=o.id AND m.role_id='`+roleOwner+`' ORDER BY m.joined_at LIMIT 1),'') AS owner,
		   COALESCE(cur.name,'') AS plan, COALESCE(cur.source,''), COALESCE(cur.seats,0), cur.id IS NOT NULL AS live,
		   (SELECT max(e.ends_at) FROM org_subscriptions e WHERE e.org_id=o.id AND e.canceled_at IS NULL) AS ends,
		   COALESCE((SELECT sum(x.cost_micro) FROM usage_records x WHERE x.org_id=o.id AND x.team_usage AND x.created_at>now()-interval '30 days'),0)::bigint,
		   COALESCE((SELECT balance_micro FROM org_credit_accounts a WHERE a.org_id=o.id),0)
		 FROM organizations o
		 LEFT JOIN LATERAL (SELECT b.id, p.name, b.source, b.seats + COALESCE((SELECT sum(a.seats) FROM org_seat_addons a WHERE a.org_id=o.id AND a.canceled_at IS NULL AND a.starts_at<=now() AND a.ends_at>now()),0)::int AS seats
		   FROM org_subscriptions b JOIN plans p ON p.id=b.plan_id WHERE b.org_id=o.id AND b.canceled_at IS NULL AND b.starts_at<=now() AND b.ends_at>now() ORDER BY b.starts_at DESC LIMIT 1) cur ON true
		 WHERE o.type='team') t
		 WHERE ($1='' OR lower(name) LIKE $2 OR lower(owner) LIKE $2 OR id=$1) AND ($3='' OR ($3='active')=live) ORDER BY created_at DESC LIMIT 500`,
		strings.TrimSpace(q.Get("q")), likePattern(strings.TrimSpace(q.Get("q"))), q.Get("state"))
	if err != nil {
		errTeamInternal.write(w)
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, name, icon, typ, status, owner, plan, source string
		var at time.Time
		var members, seats int
		var live bool
		var ends *time.Time
		var cost, credit int64
		if rows.Scan(&id, &name, &icon, &typ, &status, &at, &members, &owner, &plan, &source, &seats, &live, &ends, &cost, &credit) == nil {
			out = append(out, map[string]any{"id": id, "name": name, "icon": icon, "type": typ, "status": status, "createdAt": at, "members": members, "ownerEmail": owner,
				"plan": plan, "planSource": source, "seats": seats, "planActive": live, "planEndsAt": ends, "cost30dAmount": amtOf(cost), "creditAmount": amtOf(credit)})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "currency": s.currencyOf(r.Context())})
}

// platformTeamTx：锁住团队并执行；停用的团队也允许管理员调整。
func (s *Server) platformTeamTx(w http.ResponseWriter, r *http.Request, fn func(tx pgx.Tx, orgID string) *teamErr) (string, bool) {
	id := chi.URLParam(r, "id")
	return id, s.orgTx(w, r.Context(), id, func(tx pgx.Tx, typ string) *teamErr {
		if typ != "team" {
			return terr(http.StatusNotFound, "org.not_found", "组织不存在")
		}
		return fn(tx, id)
	})
}

// POST /platform/orgs/{id}/team-plan {planId?, seats, days, note?}：开通或延长；接在已有时段之后。
func (s *Server) platformGrantTeamPlan(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PlanID string `json:"planId"`
		Seats  int    `json:"seats"`
		Days   int    `json:"days"`
		Note   string `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	var plan *planRow
	if strings.TrimSpace(in.PlanID) == "" {
		plan = s.defaultTeamPlan(ctx)
	} else {
		plan = s.teamPlanByRef(ctx, in.PlanID)
	}
	if plan == nil {
		writeErr(w, http.StatusBadRequest, "plan.not_found", "套餐不存在")
		return
	}
	if in.Days < 1 || in.Days > 3650 {
		writeErr(w, http.StatusBadRequest, "team.invalid", "天数应在 1 到 3650 之间")
		return
	}
	if len([]rune(in.Note)) > 200 {
		writeErr(w, http.StatusBadRequest, "team.invalid", "备注不超过 200 个字符")
		return
	}
	var out periodOut
	id, ok := s.platformTeamTx(w, r, func(tx pgx.Tx, orgID string) *teamErr {
		if in.Seats < plan.Team.SeatMin || in.Seats > plan.Team.SeatMax {
			return seatRangeErr(plan.Team.SeatMin, plan.Team.SeatMax)
		}
		if n := s.activeMembers(ctx, tx, orgID); in.Seats < n {
			return seatsBelowMembers(n)
		}
		var err error
		if out, err = s.startPeriod(ctx, tx, periodIn{OrgID: orgID, PlanID: plan.ID, Seats: in.Seats, Days: in.Days, Source: "admin", By: claimsOf(r).UserID, Note: strings.TrimSpace(in.Note)}); err != nil {
			return errTeamInternal
		}
		return nil
	})
	if !ok {
		return
	}
	s.audit(r, "team.plan_grant", "org", id, map[string]any{"plan": plan.Name, "seats": in.Seats, "days": in.Days, "endsAt": out.End, "note": in.Note})
	writeJSON(w, http.StatusCreated, map[string]any{"periodId": out.ID, "startsAt": out.Start, "endsAt": out.End, "team": s.teamBillingJSON(ctx, id)})
}

// DELETE /platform/orgs/{id}/team-plan/{periodId}：提前结束一段；订单买的时段只能走退款。
func (s *Server) platformCancelTeamPeriod(w http.ResponseWriter, r *http.Request) {
	pid, ctx := chi.URLParam(r, "periodId"), r.Context()
	id, ok := s.platformTeamTx(w, r, func(tx pgx.Tx, orgID string) *teamErr {
		var source string
		if !uuidRe.MatchString(pid) || tx.QueryRow(ctx, `SELECT source FROM org_subscriptions WHERE id=$1 AND org_id=$2 AND canceled_at IS NULL AND ends_at>now()`, pid, orgID).Scan(&source) != nil {
			return terr(http.StatusNotFound, "team.period_not_found", "该时段不存在或已结束")
		}
		if source == "order" {
			return terr(http.StatusConflict, "team.period_paid", "这段时间来自支付订单，请在订单里退款")
		}
		if _, err := s.cancelPeriods(ctx, tx, orgID, `id=$2::uuid`, pid); err != nil {
			return errTeamInternal
		}
		return nil
	})
	if !ok {
		return
	}
	s.audit(r, "team.plan_cancel", "org", id, map[string]any{"periodId": pid})
	writeJSON(w, http.StatusOK, s.teamBillingJSON(ctx, id))
}

// PATCH /platform/orgs/{id}/seats {seats}：增加立即生效；减少从下一个周期开始，且不少于在用成员数。
func (s *Server) platformSetSeats(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Seats int `json:"seats"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	applied := "now"
	id, ok := s.platformTeamTx(w, r, func(tx pgx.Tx, orgID string) *teamErr {
		cur, err := s.teamPeriod(ctx, tx, orgID)
		if err != nil {
			return errTeamInternal
		}
		if cur == nil {
			return errTeamPlanRequired()
		}
		if in.Seats < 1 || in.Seats > 10000 {
			return seatRangeErr(1, 10000)
		}
		if n := s.activeMembers(ctx, tx, orgID); in.Seats < n {
			return seatsBelowMembers(n)
		}
		if in.Seats > cur.Seats {
			if err := s.addSeats(ctx, tx, orgID, in.Seats-cur.Seats, cur.EndsAt, "admin", ""); err != nil {
				return errTeamInternal
			}
		} else if in.Seats < cur.Seats {
			applied = "next_period"
			if _, err := tx.Exec(ctx, `INSERT INTO org_billing (org_id, next_seats) VALUES ($1,$2) ON CONFLICT (org_id) DO UPDATE SET next_seats=$2, updated_at=now()`, orgID, in.Seats); err != nil {
				return errTeamInternal
			}
		}
		// 已经排在后面的时段：扣掉跨到那时的加购席位后，正好等于目标席位
		if _, err := tx.Exec(ctx, `UPDATE org_subscriptions b SET seats=GREATEST(1, $2 - COALESCE((SELECT sum(a.seats) FROM org_seat_addons a
			WHERE a.org_id=b.org_id AND a.canceled_at IS NULL AND a.starts_at<=b.starts_at AND a.ends_at>b.starts_at),0)::int)
			WHERE b.org_id=$1 AND b.canceled_at IS NULL AND b.starts_at>clock_timestamp()`, orgID, in.Seats); err != nil {
			return errTeamInternal
		}
		return nil
	})
	if !ok {
		return
	}
	s.audit(r, "team.seats_set", "org", id, map[string]any{"seats": in.Seats, "applied": applied})
	writeJSON(w, http.StatusOK, map[string]any{"applied": applied, "team": s.teamBillingJSON(ctx, id)})
}

// POST /platform/orgs/{id}/credits {amountDelta, note}
func (s *Server) platformTeamCredits(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AmountDelta float64 `json:"amountDelta"`
		Note        string  `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	if math.IsNaN(in.AmountDelta) || in.AmountDelta == 0 || math.Abs(in.AmountDelta) > 1e8 || len([]rune(in.Note)) > 200 {
		writeErr(w, http.StatusBadRequest, "team.invalid", "金额不能为 0，且不超过 100000000；备注不超过 200 个字符")
		return
	}
	var bal int64
	ctx := r.Context()
	id, ok := s.platformTeamTx(w, r, func(tx pgx.Tx, orgID string) *teamErr {
		var err error
		if bal, err = s.adjustTeamCredit(ctx, tx, orgID, claimsOf(r).UserID, microOf(in.AmountDelta), "admin_adjust", "admin", claimsOf(r).UserID, strings.TrimSpace(in.Note)); err != nil {
			return errTeamInternal
		}
		if bal < 0 && in.AmountDelta < 0 {
			return terr(http.StatusConflict, "team.credit_negative", "扣减后团队额度会小于 0")
		}
		return nil
	})
	if !ok {
		return
	}
	s.audit(r, "team.credit_adjust", "org", id, map[string]any{"amountDelta": in.AmountDelta, "note": in.Note})
	writeJSON(w, http.StatusOK, map[string]any{"creditAmount": amtOf(bal), "currency": s.currencyOf(ctx)})
}

// ---------- 兑换码 ----------

// redeemForTeam 把团队套餐码或额度码用到团队上（调用方已锁兑换码，尚未提交）。加锁顺序：兑换码 → 用户 → 团队。
func (s *Server) redeemForTeam(ctx context.Context, tx pgx.Tx, uid, orgID, typ, planID, batchID, codeID string, seats, days int, amountMicro int64) (map[string]any, *teamErr) {
	if te := lockTeam(ctx, tx, orgID); te != nil {
		return nil, te
	}
	me, ok := memberRoleOf(ctx, tx, orgID, uid)
	if !ok || me.Status != "active" {
		return nil, terr(http.StatusForbidden, "org.not_member", "你不属于该组织")
	}
	if !slices.Contains(me.Perms, permBillingManage) {
		return nil, terr(http.StatusForbidden, "auth.forbidden", "只有团队所有者可以管理套餐与席位")
	}
	if typ == "credits" {
		bal, err := s.adjustTeamCredit(ctx, tx, orgID, uid, amountMicro, "redeem", "code", codeID, batchID)
		if err != nil {
			return nil, errTeamInternal
		}
		return map[string]any{"orgId": orgID, "amount": amtOf(amountMicro), "creditAmount": amtOf(bal), "effect": fmt.Sprintf("已为团队充值 %s 团队额度", trimAmount(amountMicro))}, nil
	}
	if n := s.activeMembers(ctx, tx, orgID); seats < n {
		return nil, seatsBelowMembers(n)
	}
	var name string
	if tx.QueryRow(ctx, `SELECT name FROM plans WHERE id::text=$1 AND audience='team'`, planID).Scan(&name) != nil {
		return nil, terr(http.StatusConflict, "plan.not_found", "套餐不存在")
	}
	p, err := s.startPeriod(ctx, tx, periodIn{OrgID: orgID, PlanID: planID, Seats: seats, Days: days, Source: "redeem", By: uid})
	if err != nil {
		return nil, errTeamInternal
	}
	return map[string]any{"orgId": orgID, "plan": name, "seats": seats, "planDays": days, "startsAt": p.Start, "endsAt": p.End,
		"effect": fmt.Sprintf("已为团队开通 %s，%d 个席位，有效期至 %s", name, seats, p.End.In(cnZone).Format("2006-01-02"))}, nil
}

func trimAmount(micro int64) string { return strconv.FormatFloat(amtOf(micro), 'f', -1, 64) }
