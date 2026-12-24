// Team 版：套餐时段的开通、续期、加席位与撤销；支付订单（team_plan）的报价、发放、退款撤销。
//
// 所有会改时段或席位的入口（订单、兑换码、管理员）都先锁团队行，只用调用方的事务，
// 因此同时到达的两笔会依次排到前一笔之后，不会互相覆盖。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	orderKindTeamPlan = "team_plan"
	maxTeamAhead      = 5 * 365 * 24 * time.Hour // 最多预付到五年后
)

// ---------- 时段 ----------

type periodIn struct {
	OrgID, PlanID string
	Seats, Days   int
	Source        string // order | redeem | admin | trial | migration
	OrderID       string
	By            string // 操作人
	Note          string
}

type periodOut struct {
	ID         string
	Start, End time.Time
	Bridge     int // 免费时段剩余时间内先补上的席位
}

// startPeriod 在已有时段之后接一段（没有就从现在开始）。调用方已锁团队。
// 当前是免费时段（试用、升级赠送）且新买的席位更多时，多出的席位立刻可用，不必等免费时段结束。
func (s *Server) startPeriod(ctx context.Context, tx pgx.Tx, in periodIn) (periodOut, error) {
	var out periodOut
	if in.Seats < 1 || in.Days < 1 {
		return out, errors.New("席位数或天数无效")
	}
	cur, err := s.teamPeriod(ctx, tx, in.OrgID)
	if err != nil {
		return out, err
	}
	if err := tx.QueryRow(ctx,
		`WITH t AS (SELECT GREATEST(clock_timestamp(), COALESCE((SELECT max(ends_at) FROM org_subscriptions WHERE org_id=$1 AND canceled_at IS NULL), clock_timestamp())) AS at)
		 INSERT INTO org_subscriptions (org_id, plan_id, seats, starts_at, ends_at, source, order_id, note, created_by)
		 SELECT $1, $2, $3, t.at, t.at + make_interval(days => $4), $5, $6::uuid, $7, $8::uuid FROM t RETURNING id::text, starts_at, ends_at`,
		in.OrgID, in.PlanID, in.Seats, in.Days, in.Source, nullIfEmpty(in.OrderID), in.Note, nullIfEmpty(in.By)).Scan(&out.ID, &out.Start, &out.End); err != nil {
		return out, err
	}
	if cur != nil && cur.free() && in.Source != "trial" && in.Seats > cur.Seats {
		src := in.Source
		if src != "order" && src != "redeem" {
			src = "admin"
		}
		out.Bridge = in.Seats - cur.Seats
		if err := s.addSeats(ctx, tx, in.OrgID, out.Bridge, out.Start, src, in.OrderID); err != nil {
			return out, err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE org_billing SET next_seats=NULL WHERE org_id=$1`, in.OrgID)
	return out, err
}

// addSeats 从现在起到 until 增加席位。
func (s *Server) addSeats(ctx context.Context, tx pgx.Tx, orgID string, n int, until time.Time, source, orderID string) error {
	_, err := tx.Exec(ctx, `INSERT INTO org_seat_addons (org_id, seats, starts_at, ends_at, source, order_id) VALUES ($1,$2,clock_timestamp(),$3,$4,$5::uuid)`,
		orgID, n, until, source, nullIfEmpty(orderID))
	return err
}

// cancelPeriods 撤销满足条件的时段：后面的时段提前补上空出来的时间，跨过它的加购席位同步缩短。
// cond 是对 org_subscriptions 的条件，$2 为 arg。返回撤销的段数。
func (s *Server) cancelPeriods(ctx context.Context, tx pgx.Tx, orgID, cond string, arg any) (int, error) {
	rows, err := tx.Query(ctx, `SELECT id::text, ends_at, GREATEST(starts_at, clock_timestamp()) FROM org_subscriptions
		WHERE org_id=$1 AND canceled_at IS NULL AND `+cond+` ORDER BY starts_at DESC`, orgID, arg)
	if err != nil {
		return 0, err
	}
	type span struct {
		id       string
		end, cut time.Time
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (x span, err error) { return x, r.Scan(&x.id, &x.end, &x.cut) })
	if err != nil {
		return 0, err
	}
	for _, x := range list { // 从最后一段开始，前面的撤销才不会影响后面的边界
		if _, err := tx.Exec(ctx, `UPDATE org_subscriptions SET canceled_at=now() WHERE id=$1`, x.id); err != nil {
			return 0, err
		}
		if !x.end.After(x.cut) { // 已经用完，后面没有可提前的
			continue
		}
		if _, err := tx.Exec(ctx, `UPDATE org_subscriptions SET starts_at=starts_at-($2::timestamptz-$3::timestamptz), ends_at=ends_at-($2::timestamptz-$3::timestamptz)
			WHERE org_id=$1 AND canceled_at IS NULL AND starts_at>=$2`, orgID, x.end, x.cut); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE org_seat_addons SET ends_at=GREATEST(starts_at, ends_at-($2::timestamptz-$3::timestamptz))
			WHERE org_id=$1 AND canceled_at IS NULL AND ends_at>=$2`, orgID, x.end, x.cut); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// ---------- 报价 ----------

// teamQuote 校验购买请求并给出金额。Seats：new / renew 是总席位，add_seats 是增加的席位。
func (s *Server) teamQuote(ctx context.Context, in OrderQuoteIn) (*OrderQuote, error) {
	if s.billingCfg(ctx).Disabled {
		return nil, terr(http.StatusBadRequest, "team.billing_disabled", "当前站点未启用计费，团队功能已全部开放")
	}
	perms, ok := s.teamMember(ctx, in.BuyerID, in.TeamID)
	if !ok {
		return nil, terr(http.StatusForbidden, "org.not_member", "你不属于该组织")
	}
	if !slices.Contains(perms, permBillingManage) {
		return nil, terr(http.StatusForbidden, "auth.forbidden", "只有团队所有者可以管理套餐与席位")
	}
	cur, err := s.teamPeriod(ctx, s.DB, in.TeamID)
	if err != nil {
		return nil, err
	}
	members := s.activeMembers(ctx, s.DB, in.TeamID)
	planRef := in.PlanID
	switch in.Action {
	case orderActionNew:
		if cur != nil && !cur.free() {
			return nil, terr(http.StatusConflict, "team.plan_active", "团队已有生效中的套餐，请选择续费或增加席位")
		}
	case orderActionRenew:
	case orderActionAddSeats:
		if cur == nil {
			return nil, errTeamPlanRequired()
		}
		planRef = cur.PlanID
	default:
		return nil, terr(http.StatusBadRequest, "request.invalid", "购买类型无效")
	}
	plan := s.teamPlanByRef(ctx, planRef)
	if plan == nil {
		return nil, terr(http.StatusNotFound, "plan.not_found", "套餐不存在")
	}
	t := plan.Team
	if t.SeatPrice <= 0 {
		return nil, terr(http.StatusConflict, "team.price_unset", "该套餐没有设置在线价格，请使用兑换码或联系平台管理员开通")
	}
	q := &OrderQuote{Currency: orderCurrency, UnitPriceCents: t.SeatPrice, PlanID: plan.ID, TeamID: in.TeamID, Action: in.Action, Seats: in.Seats}
	now := time.Now()
	if in.Action == orderActionAddSeats {
		if in.Seats < 1 || cur.Seats+in.Seats > t.SeatMax {
			return nil, seatRangeErr(1, t.SeatMax-cur.Seats)
		}
		start, end := now, cur.ChainEnd
		q.PeriodStart, q.PeriodEnd = &start, &end
		q.AmountCents = proratedCents(t.SeatPrice, in.Seats, end.Sub(start), t.periodDays())
		q.Title = fmt.Sprintf("%s 增加 %d 席", plan.Name, in.Seats)
	} else {
		if in.Seats < t.SeatMin || in.Seats > t.SeatMax {
			return nil, seatRangeErr(t.SeatMin, t.SeatMax)
		}
		if in.Seats < members {
			return nil, seatsBelowMembers(members)
		}
		start := now
		if cur != nil {
			start = cur.ChainEnd
		}
		end := start.AddDate(0, 0, t.periodDays())
		if end.Sub(now) > maxTeamAhead {
			return nil, terr(http.StatusConflict, "team.too_far", "套餐最多可以预付到五年后")
		}
		q.PeriodStart, q.PeriodEnd = &start, &end
		q.AmountCents = t.SeatPrice * int64(in.Seats)
		q.Title = fmt.Sprintf("%s %d 席 · %d 天", plan.Name, in.Seats, t.periodDays())
	}
	q.Data, _ = json.Marshal(teamOrderData{Days: t.periodDays()})
	return q, nil
}

type teamOrderData struct {
	Days int `json:"days"`
}

// proratedCents：加席位只收剩余时间的钱，不足一分按一分。
func proratedCents(price int64, seats int, left time.Duration, days int) int64 {
	total := float64(price) * float64(seats) * left.Hours() / float64(days*24)
	c := int64(total)
	if float64(c) < total {
		c++
	}
	return max(c, 1)
}

func seatRangeErr(lo, hi int) *teamErr {
	if hi < lo {
		return terr(http.StatusConflict, "team.seats_range", "席位已达该套餐上限")
	}
	e := terr(http.StatusBadRequest, "team.seats_range", fmt.Sprintf("席位数应在 %d 到 %d 之间", lo, hi))
	e.Extra = map[string]any{"min": lo, "max": hi}
	return e
}

func seatsBelowMembers(members int) *teamErr {
	e := terr(http.StatusConflict, "team.seats_below_members", fmt.Sprintf("席位数不能少于当前在用成员数（%d 人）", members))
	e.Extra = map[string]any{"members": members}
	return e
}

// ---------- 发放与撤销 ----------

type teamOrderResult struct {
	Text string         `json:"text"`
	Ref  map[string]any `json:"ref"`
}

// applyTeamOrder 发放一笔已付款的订单。同一订单重复调用返回第一次的结果。
func (s *Server) applyTeamOrder(ctx context.Context, tx pgx.Tx, o FrozenOrder) (*OrderEffect, error) {
	if te := lockTeam(ctx, tx, o.TeamID); te != nil && te.Code != "org.unavailable" { // 停用的团队照样到账，恢复后可用
		if te == errTeamInternal {
			return nil, te
		}
		return nil, OrderHold("团队已不存在，订单无法发放")
	}
	var state string
	var raw []byte
	err := tx.QueryRow(ctx, `SELECT state, result FROM org_order_grants WHERE order_id=$1 FOR UPDATE`, o.OrderID).Scan(&state, &raw)
	switch {
	case err == nil && state == "applied":
		return grantEffect(o.TeamID, raw), nil
	case err == nil:
		return nil, OrderHold("订单此前已撤销，不能再次发放")
	case err != pgx.ErrNoRows:
		return nil, err
	}
	res := teamOrderResult{Ref: map[string]any{"teamId": o.TeamID, "action": o.Action, "seats": o.Seats}}
	switch o.Action {
	case orderActionNew, orderActionRenew:
		var d teamOrderData
		_ = json.Unmarshal(o.Data, &d)
		if d.Days <= 0 {
			return nil, OrderHold("订单缺少套餐天数")
		}
		var name string
		if err := tx.QueryRow(ctx, `SELECT name FROM plans WHERE id::text=$1 AND audience='team'`, o.PlanID).Scan(&name); err == pgx.ErrNoRows {
			return nil, OrderHold("订单中的团队套餐已被删除")
		} else if err != nil {
			return nil, err
		}
		p, err := s.startPeriod(ctx, tx, periodIn{OrgID: o.TeamID, PlanID: o.PlanID, Seats: o.Seats, Days: d.Days, Source: "order", OrderID: o.OrderID, By: o.BuyerID, Note: o.OutTradeNo})
		if err != nil {
			return nil, err
		}
		res.Text = fmt.Sprintf("已为团队开通 %s，%d 个席位，有效期至 %s", name, o.Seats, p.End.In(cnZone).Format("2006-01-02"))
		res.Ref["periodId"], res.Ref["startsAt"], res.Ref["endsAt"] = p.ID, p.Start, p.End
	case orderActionAddSeats:
		cur, err := s.teamPeriod(ctx, tx, o.TeamID)
		if err != nil {
			return nil, err
		}
		if cur == nil || o.PeriodEnd == nil || !o.PeriodEnd.After(time.Now()) {
			return nil, OrderHold("团队套餐已到期，增加的席位无法生效")
		}
		if cur.PlanID != o.PlanID {
			return nil, OrderHold("下单后团队更换了套餐，增加的席位需要人工核对")
		}
		var seatMax int
		if err := tx.QueryRow(ctx, `SELECT seat_max FROM plans WHERE id=$1`, cur.PlanID).Scan(&seatMax); err != nil {
			return nil, err
		}
		if cur.Seats+o.Seats > seatMax {
			return nil, OrderHold("增加后的席位超过套餐上限")
		}
		until := *o.PeriodEnd
		if cur.ChainEnd.Before(until) {
			until = cur.ChainEnd
		}
		if err := s.addSeats(ctx, tx, o.TeamID, o.Seats, until, "order", o.OrderID); err != nil {
			return nil, err
		}
		res.Text = fmt.Sprintf("已为团队增加 %d 个席位，有效期至 %s", o.Seats, until.In(cnZone).Format("2006-01-02"))
		res.Ref["endsAt"] = until
	default:
		return nil, OrderHold("订单类型无效")
	}
	raw, _ = json.Marshal(res)
	if _, err := tx.Exec(ctx, `INSERT INTO org_order_grants (order_id, org_id, buyer_id, action, seats, state, result, applied_at) VALUES ($1,$2,$3::uuid,$4,$5,'applied',$6,now())`,
		o.OrderID, o.TeamID, nullIfEmpty(o.BuyerID), o.Action, o.Seats, raw); err != nil {
		return nil, err
	}
	return grantEffect(o.TeamID, raw), nil
}

func grantEffect(teamID string, raw []byte) *OrderEffect {
	var res teamOrderResult
	_ = json.Unmarshal(raw, &res)
	return &OrderEffect{Text: res.Text, TargetID: teamID, Ref: res.Ref}
}

// reverseTeamOrder 撤销一笔订单发放的内容，只影响这笔订单带来的时段与席位。
// 先撤销后发放时留下记录，之后到达的发放会被拒绝。撤销后成员数可能超过席位：不移除任何人，只是不能再加人。
func (s *Server) reverseTeamOrder(ctx context.Context, tx pgx.Tx, o FrozenOrder, reason string) (*OrderEffect, error) {
	eff := &OrderEffect{Text: "已撤销团队套餐订单", TargetID: o.TeamID, Ref: map[string]any{"teamId": o.TeamID, "action": o.Action, "reversed": true}}
	te := lockTeam(ctx, tx, o.TeamID)
	if te == errTeamInternal {
		return nil, te
	}
	tag, err := tx.Exec(ctx, `INSERT INTO org_order_grants (order_id, org_id, buyer_id, action, seats, state, reversed_at, reason) VALUES ($1,$2::uuid,$3::uuid,$4,$5,'reversed',now(),$6)
		ON CONFLICT (order_id) DO UPDATE SET state='reversed', reversed_at=now(), reason=EXCLUDED.reason WHERE org_order_grants.state='applied'`,
		o.OrderID, o.TeamID, nullIfEmpty(o.BuyerID), o.Action, o.Seats, reason)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() == 0 { // 之前已撤销
		return eff, nil
	}
	if te != nil && te.Code != "org.unavailable" { // 团队已解散，时段随之删除
		eff.Text = "团队已不存在，没有需要撤销的内容"
		return eff, nil
	}
	if _, err := s.cancelPeriods(ctx, tx, o.TeamID, `order_id=$2::uuid`, o.OrderID); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE org_seat_addons SET canceled_at=now() WHERE org_id=$1 AND order_id=$2 AND canceled_at IS NULL`, o.TeamID, o.OrderID); err != nil {
		return nil, err
	}
	return eff, nil
}

// ---------- 接入支付模块（payments_handler.go） ----------

type teamOrderHandler struct{ s *Server }

func (h teamOrderHandler) Quote(ctx context.Context, in OrderQuoteIn) (*OrderQuote, error) {
	return h.s.teamQuote(ctx, in)
}

func (h teamOrderHandler) Apply(ctx context.Context, tx pgx.Tx, o FrozenOrder) (*OrderEffect, error) {
	return h.s.applyTeamOrder(ctx, tx, o)
}

func (h teamOrderHandler) Reverse(ctx context.Context, tx pgx.Tx, o FrozenOrder, reason string) (*OrderEffect, error) {
	return h.s.reverseTeamOrder(ctx, tx, o, reason)
}

func init() {
	registerOrderHandler(orderKindTeamPlan, func(s *Server) OrderHandler { return teamOrderHandler{s} })
}
