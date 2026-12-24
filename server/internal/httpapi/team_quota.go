// Team 版：团队空间的额度与团队额度（套餐内额度用完后的付费部分）。
//
// 两种方式：每人各用一份套餐额度；或者额度 × 席位全队共用，可另设单个成员的占比上限。
// 切换方式立即生效，窗口内已有的用量照算。团队空间里从不动用成员的个人积分。
package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// monthStartSQL：本月开始（北京时间）。
const monthStartSQL = `(date_trunc('month', now() AT TIME ZONE 'Asia/Shanghai') AT TIME ZONE 'Asia/Shanghai')`

func nextMonthStart() time.Time {
	n := time.Now().In(cnZone)
	return time.Date(n.Year(), n.Month()+1, 1, 0, 0, 0, 0, cnZone)
}

// ---------- 滚动窗口 ----------

// teamWindow 统计团队用量；uid 为空时统计全队。
func (s *Server) teamWindow(ctx context.Context, orgID, uid, name string, d time.Duration, limit int64) windowStat {
	w := windowStat{Name: name, Window: d, LimitMicro: limit}
	var oldest *time.Time
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(cost_micro),0)::bigint, min(created_at) FILTER (WHERE cost_micro>0) FROM usage_records
		 WHERE org_id=$1 AND team_usage AND created_at > $2 AND ($3::uuid IS NULL OR user_id=$3::uuid)`,
		orgID, time.Now().Add(-d), nullIfEmpty(uid)).Scan(&w.UsedMicro, &oldest)
	if oldest != nil && w.UsedMicro > 0 {
		t := oldest.Add(d)
		w.ResetAt = &t
	}
	return w
}

func (s *Server) teamQuotaOf(ctx context.Context, uid string, g effPlan) quotaState {
	t := g.Team
	var l5, l7 int64
	if g.planRow != nil {
		l5, l7 = g.Limit5hMicro, g.Limit7dMicro
	}
	q := quotaState{Limited: g.planLimited()}
	if !t.Shared || g.planRow == nil {
		q.W5, q.W7 = s.teamWindow(ctx, t.OrgID, uid, "5h", window5h, l5), s.teamWindow(ctx, t.OrgID, uid, "7d", window7d, l7)
		return q
	}
	l5, l7 = l5*int64(t.Seats), l7*int64(t.Seats)
	q.W5, q.W7 = s.teamWindow(ctx, t.OrgID, "", "5h", window5h, l5), s.teamWindow(ctx, t.OrgID, "", "7d", window7d, l7)
	if t.SharedPct > 0 {
		q.Member = []windowStat{
			s.teamWindow(ctx, t.OrgID, uid, "5h", window5h, l5*int64(t.SharedPct)/100),
			s.teamWindow(ctx, t.OrgID, uid, "7d", window7d, l7*int64(t.SharedPct)/100),
		}
	}
	return q
}

// hit 返回已用满的窗口里最晚恢复的那个；member 表示受限的是单个成员的占比上限。
func (q *quotaState) hit() (h *windowStat, member bool) {
	pick := func(w *windowStat, m bool) {
		if w.exceeded() && (h == nil || (w.ResetAt != nil && (h.ResetAt == nil || w.ResetAt.After(*h.ResetAt)))) {
			h, member = w, m
		}
	}
	pick(&q.W5, false)
	pick(&q.W7, false)
	for i := range q.Member {
		pick(&q.Member[i], true)
	}
	return
}

// ---------- 团队额度 ----------

func (s *Server) teamCreditMicro(ctx context.Context, orgID string) (b int64) {
	_ = s.DB.QueryRow(ctx, `SELECT balance_micro FROM org_credit_accounts WHERE org_id=$1`, orgID).Scan(&b)
	return
}

// memberCredit：成员本月已用的团队额度与生效的月上限（nil = 不限）。
func (s *Server) memberCredit(ctx context.Context, q rowQuerier, orgID, uid string, def *int64) (used int64, limit *int64) {
	_ = q.QueryRow(ctx,
		`SELECT GREATEST(COALESCE((SELECT -sum(l.delta_micro) FROM org_credit_ledger l WHERE l.org_id=$1 AND l.user_id=$2
		     AND l.reason IN ('usage','usage_trueup') AND l.created_at >= `+monthStartSQL+`),0),0)::bigint,
		   (SELECT credit_cap_micro FROM org_members WHERE org_id=$1 AND user_id=$2)`, orgID, uid).Scan(&used, &limit)
	if limit == nil {
		limit = def
	}
	return
}

// adjustTeamCredit 在事务内改团队额度并写流水，返回新余额。
func (s *Server) adjustTeamCredit(ctx context.Context, tx pgx.Tx, orgID, userID string, deltaMicro int64, reason, refType, refID, note string) (int64, error) {
	var bal int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO org_credit_accounts (org_id, balance_micro) VALUES ($1,$2)
		 ON CONFLICT (org_id) DO UPDATE SET balance_micro = org_credit_accounts.balance_micro + EXCLUDED.balance_micro RETURNING balance_micro`,
		orgID, deltaMicro).Scan(&bal); err != nil {
		return 0, err
	}
	_, err := tx.Exec(ctx,
		`INSERT INTO org_credit_ledger (org_id, user_id, delta_micro, balance_after_micro, reason, ref_type, ref_id, note) VALUES ($1,$2::uuid,$3,$4,$5,$6,$7,$8)`,
		orgID, nullIfEmpty(userID), deltaMicro, bal, reason, refType, refID, note)
	return bal, err
}

// payer 是一笔用量由谁付费。零值 = 套餐内，不扣费。
type payer struct {
	On    bool
	OrgID string // 非空 = 从团队额度扣
	Cap   *int64 // 团队默认的成员月上限；成员单独设置的优先
}

// chargeUsage 从个人积分或团队额度里扣一笔用量，返回实际扣到的金额。
// 先锁住账户再算能扣多少：同时完成的几个请求依次结算，余额不会低于 0，团队成员也不会超过月上限。
// 扣不到的部分由调用方记到 usage_records.uncollected_micro。
func (s *Server) chargeUsage(ctx context.Context, tx pgx.Tx, p payer, userID string, micro int64, reason, refType, refID string) (int64, error) {
	q, id := `SELECT balance_micro FROM credit_accounts WHERE user_id=$1 FOR UPDATE`, userID
	if p.OrgID != "" {
		q, id = `SELECT balance_micro FROM org_credit_accounts WHERE org_id=$1 FOR UPDATE`, p.OrgID
	}
	var bal int64
	if err := tx.QueryRow(ctx, q, id).Scan(&bal); err != nil && err != pgx.ErrNoRows {
		return 0, err
	}
	n := min(micro, bal)
	if p.OrgID != "" {
		if used, limit := s.memberCredit(ctx, tx, p.OrgID, userID, p.Cap); limit != nil {
			n = min(n, *limit-used)
		}
	}
	if n <= 0 {
		return 0, nil
	}
	var err error
	if p.OrgID != "" {
		_, err = s.adjustTeamCredit(ctx, tx, p.OrgID, userID, -n, reason, refType, refID, "")
	} else {
		_, err = s.adjustBalance(ctx, tx, userID, -n, reason, refType, refID)
	}
	if err != nil {
		return 0, err
	}
	return n, nil
}

// teamPayer：团队套餐额度内不扣费；用满后仅当所有者开启了额外用量才扣团队额度。
func (s *Server) teamPayer(ctx context.Context, uid string, g effPlan) payer {
	if g.Team.Locked || !g.planLimited() || !g.Team.ExtraOn {
		return payer{}
	}
	q := s.quotaOf(ctx, uid, g)
	if h, _ := q.hit(); h == nil {
		return payer{}
	}
	return payer{On: true, OrgID: g.Team.OrgID, Cap: g.Team.DefaultCap}
}

// teamBillGate 是团队空间的计费闸门；拒绝时说明具体原因：
// extra_off（未开启额外用量）、credit_empty（团队额度不足）、member_cap（本人的月上限已用完）。
func (s *Server) teamBillGate(ctx context.Context, uid string, g effPlan, est int64) *gateErr {
	t := g.Team
	if t.Locked {
		return &gateErr{Status: http.StatusForbidden, Code: codeTeamPlanRequired, Msg: msgTeamPlanRequired}
	}
	if !g.planLimited() {
		return nil
	}
	q := s.quotaOf(ctx, uid, g)
	h, member := q.hit()
	if h == nil {
		return nil
	}
	reason, why := "", ""
	extra := map[string]any{}
	if !t.ExtraOn {
		reason, why = "extra_off", "团队没有开启额外用量，可联系团队所有者开启"
	} else {
		bal := s.teamCreditMicro(ctx, t.OrgID)
		used, limit := s.memberCredit(ctx, s.DB, t.OrgID, uid, t.DefaultCap)
		switch {
		case limit != nil && used+max(est, 1) > *limit:
			reason, why = "member_cap", "你本月的团队额度已用完，可联系团队所有者调整"
			extra["capAmount"], extra["capUsedAmount"], extra["capResetAt"] = amtOf(*limit), amtOf(used), nextMonthStart()
		case bal <= 0 || bal < est:
			reason, why = "credit_empty", "团队额度不足，可联系团队所有者充值"
		default:
			return nil // 用团队额度继续
		}
	}
	who := "已达到团队套餐的%s配额上限（100%%）"
	if t.Shared && !member {
		who = "团队共用的%s额度已用完"
	} else if member {
		who = "你在团队共用额度中的%s份额已用完"
	}
	msg := fmt.Sprintf(who, windowLabel(h.Window))
	if at := fmtReset(h.Name, h.ResetAt); at != "" {
		msg += "，预计 " + at + "（北京时间）后恢复"
	}
	for k, v := range map[string]any{"scope": "team", "reason": reason, "quotaMode": quotaModeOf(t), "memberShare": member, "window": h.Name, "resetAt": h.ResetAt,
		"usedAmount": amtOf(h.UsedMicro), "limitAmount": amtOf(h.LimitMicro), "currency": s.currencyOf(ctx), "extraUsageEnabled": t.ExtraOn} {
		extra[k] = v
	}
	ge := &gateErr{Status: http.StatusTooManyRequests, Code: "plan.limit_" + h.Name, Msg: msg + "；" + why, Extra: extra}
	if h.ResetAt != nil {
		ge.RetryAfter = max(1, int(time.Until(*h.ResetAt).Seconds())+1)
	}
	return ge
}

func quotaModeOf(t *teamPlan) string {
	if t.Shared {
		return "shared"
	}
	return "member"
}

// ---------- 图片额度 ----------

// imageScope：图片额度按谁统计、上限乘几倍。共用方式下全队合计、上限 × 席位；0（不限）与 -1（不可用）不变。
func (g effPlan) imageScope(limit int) (whole bool, n int) {
	if g.Team == nil || !g.Team.Shared || limit <= 0 {
		return false, limit
	}
	return true, limit * max(1, g.Team.Seats)
}
