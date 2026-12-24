package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
	"github.com/lunaris-ai/lunaris/server/internal/payment"
)

// 退款（站内订单）。
//
//   - 每次退款在 payment_refunds 里有自己的一行和自己的退款单号；只有管理员明确“重新发送”同一次退款时才沿用原单号。
//   - 部分退款后订单仍是 paid（refund_cents > 0），剩余金额可以继续退；累计退满才变成 refunded。
//   - 收回额度按“累计已退 ÷ 实付”计算应收回的总数，再减去已收回的，多次退款不会因四舍五入而偏差，最后一次正好收完。
//     用户已经用掉的部分收不回来，余额不会被扣成负数；这种情况要管理员确认后才退。
//   - 套餐：部分退款默认不动套餐和日期，管理员可选择同时结束；退满时只撤销这一单给的天数，后面已付款的同套餐天数向前接上。

const (
	refundUnconfirmedMsg = "退款结果未确认：请先到支付网关后台核对是否已经退款，再标记完成或重新发送"
	maxRefundsPerOrder   = 99
)

type payRefund struct {
	ID, RefundNo, Reason, Via, Status, PrevStatus, Error string
	Seq                                                  int
	AmountCents, ReclaimedMicro, ShortfallMicro          int64
	EndPlan                                              bool
	CreatedAt, UpdatedAt                                 time.Time
}

const payRefundCols = `id::text, refund_no, reason, via, status, prev_status, error, seq, amount_cents, reclaimed_micro, shortfall_micro, end_plan, created_at, updated_at`

func scanPayRefund(row pgx.Row) (*payRefund, error) {
	var f payRefund
	err := row.Scan(&f.ID, &f.RefundNo, &f.Reason, &f.Via, &f.Status, &f.PrevStatus, &f.Error, &f.Seq, &f.AmountCents, &f.ReclaimedMicro, &f.ShortfallMicro, &f.EndPlan, &f.CreatedAt, &f.UpdatedAt)
	return &f, err
}

func (f *payRefund) json() map[string]any {
	return map[string]any{"id": f.ID, "seq": f.Seq, "refundNo": f.RefundNo, "amountCents": f.AmountCents, "amount": yuan(f.AmountCents), "reason": f.Reason, "via": f.Via,
		"status": f.Status, "endPlan": f.EndPlan, "reclaimedAmount": amtOf(f.ReclaimedMicro), "shortfallAmount": amtOf(f.ShortfallMicro), "error": f.Error,
		"createdAt": f.CreatedAt, "updatedAt": f.UpdatedAt}
}

func (s *Server) payRefunds(ctx context.Context, w http.ResponseWriter, orderID string) []map[string]any {
	out := []map[string]any{}
	rows, err := s.DB.Query(ctx, `SELECT `+payRefundCols+` FROM payment_refunds WHERE order_id=$1::uuid ORDER BY seq`, orderID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		if f, err := scanPayRefund(rows); err == nil {
			out = append(out, trFields(w, f.json(), "error"))
		}
	}
	return out
}

// mulDiv 计算 a×b÷c（half = 四舍五入，否则向下取整）；中间结果用大整数，不会溢出。
func mulDiv(a, b, c int64, half bool) int64 {
	if c <= 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(a), big.NewInt(b))
	if half {
		n.Add(n, big.NewInt(c/2))
	}
	return n.Div(n, big.NewInt(c)).Int64()
}

// orderCredits：这一单发放过的额度、已收回的额度与用户当前余额。
func orderCredits(ctx context.Context, q pgxQuerier, o *payOrder) (granted, reclaimed, balance int64, err error) {
	if err = q.QueryRow(ctx, `SELECT COALESCE(sum(delta_micro) FILTER (WHERE delta_micro > 0),0)::bigint, COALESCE(-sum(delta_micro) FILTER (WHERE delta_micro < 0 AND reason='refund'),0)::bigint
		FROM credit_ledger WHERE order_id=$1::uuid`, o.ID).Scan(&granted, &reclaimed); err != nil || o.UserID == nil {
		return
	}
	err = q.QueryRow(ctx, `SELECT COALESCE((SELECT balance_micro FROM credit_accounts WHERE user_id=$1::uuid),0)`, *o.UserID).Scan(&balance)
	return
}

// reclaimFor：再退 amount 分时应收回多少额度，以及其中因为已被用掉而收不回来的部分。
func reclaimFor(granted, reclaimed, balance, paid, refunded, amount int64) (back, short int64) {
	due := max(0, mulDiv(granted, min(refunded+amount, paid), paid, true)-reclaimed)
	back = min(due, max(0, balance))
	return back, due - back
}

func (o *payOrder) paidCents() int64 {
	if o.PaidCents == nil {
		return 0
	}
	return *o.PaidCents
}

// refundPreview：退款窗口要展示的数字。suggestedCents 是“按没用掉的部分”建议的金额，不是上限。
func (s *Server) refundPreview(ctx context.Context, q pgxQuerier, o *payOrder) (map[string]any, error) {
	paid, left := o.paidCents(), o.paidCents()-o.RefundCents
	granted, reclaimed, balance, err := orderCredits(ctx, q, o)
	if err != nil {
		return nil, err
	}
	unused := min(max(0, balance), max(0, granted-reclaimed))
	suggested := left
	m := map[string]any{"refundableCents": left, "refundable": yuan(left), "grantedAmount": amtOf(granted), "reclaimedAmount": amtOf(reclaimed),
		"balanceAmount": amtOf(balance), "unusedAmount": amtOf(unused), "usedAmount": amtOf(max(0, granted-reclaimed-unused))}
	switch {
	case o.FulfilledAt == nil:
	case o.Kind == kindPlanSub:
		var total, rest float64
		if err := q.QueryRow(ctx, `SELECT COALESCE(sum(EXTRACT(epoch FROM ends_at-starts_at)),0)::float8, COALESCE(sum(GREATEST(EXTRACT(epoch FROM ends_at-GREATEST(starts_at,now())),0)),0)::float8
			FROM subscriptions WHERE order_id=$1::uuid`, o.ID).Scan(&total, &rest); err != nil {
			return nil, err
		}
		m["totalDays"], m["remainingDays"] = int(total/86400+0.5), int(rest/86400)
		if total > 0 {
			suggested = min(left, mulDiv(paid, int64(rest), int64(total), false))
		}
	case o.Kind == kindReset:
		suggested = 0 // 重置卡买完立即生效，没有可收回的部分
	case granted > 0:
		suggested = min(left, mulDiv(paid, unused, granted, false))
	}
	m["suggestedCents"], m["suggested"] = suggested, yuan(suggested)
	return m, nil
}

// adminRefundOrder：POST /platform/payments/orders/{id}/refund
// {amount?: "元"（空 = 全部剩余）, reason, viaGateway?, endPlan?, acceptShortfall?, resolution?: "done"|"resend"|"not_refunded"}
//
// viaGateway=true 调用网关退款接口（渠道需开启“允许退款接口”）；否则只记账（管理员已在网关后台 / 线下退款）。
// 网关结果不明时订单停在 refunding，不自动重发；管理员核对后用 resolution 收尾：
// done = 网关已退款，只记账；not_refunded = 网关没有退款，取消这次退款；resend = 网关没有退款，用同一单号再发一次。
func (s *Server) adminRefundOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Amount          string `json:"amount"`
		Reason          string `json:"reason"`
		ViaGateway      bool   `json:"viaGateway"`
		EndPlan         bool   `json:"endPlan"`
		AcceptShortfall bool   `json:"acceptShortfall"`
		Resolution      string `json:"resolution"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Reason = strings.TrimSpace(in.Reason)
	if in.Resolution != "" && in.Resolution != "done" && in.Resolution != "resend" && in.Resolution != "not_refunded" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "resolution 应为 done、resend 或 not_refunded")
		return
	}
	if in.Resolution == "" && in.Reason == "" || len([]rune(in.Reason)) > 200 { // 核对结果不明的退款时沿用当时填的原因
		writeErr(w, http.StatusBadRequest, "request.invalid", "请填写退款原因（最长 200 字）")
		return
	}
	var want int64
	if in.Amount != "" && in.Resolution == "" {
		c, ok := payment.ParseCents(in.Amount)
		if !ok || c <= 0 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "退款金额格式不正确")
			return
		}
		want = c
	}
	o, err := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	viaGateway := in.ViaGateway && in.Resolution == "" || in.Resolution == "resend"
	var prov payment.Provider
	if viaGateway {
		// 网关一旦开始退款就要做完记账：管理员断开连接不能让订单停在 refunding
		ctx = context.WithoutCancel(ctx)
		r = r.WithContext(ctx)
		var msg string
		if prov, msg = s.refundProvider(ctx, o); prov == nil {
			writeErr(w, http.StatusConflict, "pay.refund_unsupported", msg)
			return
		}
	}
	gctx := withBillingCfg(ctx, s.billingCfg(ctx)) // 只用于下面的事务
	internal := func() { writeErr(w, http.StatusInternalServerError, "internal", "服务器错误") }

	// 第一步：锁住订单，检查并登记这次退款
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		internal()
		return
	}
	defer tx.Rollback(ctx)
	lo, err := s.loadPayOrder(ctx, tx, "o.id::text=$1 FOR UPDATE", o.ID)
	if err != nil {
		internal()
		return
	}
	open, err := scanPayRefund(tx.QueryRow(ctx, `SELECT `+payRefundCols+` FROM payment_refunds WHERE order_id=$1::uuid AND status IN ('pending','unconfirmed')`, lo.ID))
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		internal()
		return
	}
	if err != nil {
		open = nil
	}
	if open == nil && lo.refundUnconfirmed() && lo.refundTryAmount() > 0 { // 升级前留下的、或直接改库造成的：没有退款记录，按订单上的金额补一条
		prev := "paid"
		if lo.FulfilledAt == nil {
			prev = "failed"
		}
		open, err = scanPayRefund(tx.QueryRow(ctx, `INSERT INTO payment_refunds (order_id, seq, refund_no, amount_cents, reason, via, status, prev_status)
			SELECT $1::uuid, COALESCE(max(seq),0)+1, $2, $3, $4, 'gateway', 'unconfirmed', $5 FROM payment_refunds WHERE order_id=$1::uuid RETURNING `+payRefundCols,
			lo.ID, "R"+lo.OutTradeNo, lo.refundTryAmount(), sv(lo.RefundTryReason), prev))
		if err != nil {
			internal()
			return
		}
	}
	unconfirmed := open != nil && lo.refundUnconfirmed()
	if unconfirmed && in.Resolution == "" {
		writeErr(w, http.StatusConflict, "pay.refund_unconfirmed", refundUnconfirmedMsg)
		return
	}
	if !unconfirmed && (in.Resolution != "" || open != nil || lo.Status != "paid" && lo.Status != "failed") {
		writeErr(w, http.StatusConflict, "pay.not_refundable", "只有已支付的订单可以退款")
		return
	}
	rf := open
	if rf == nil {
		left := lo.paidCents() - lo.RefundCents
		amount := want
		if amount == 0 {
			amount = left
		}
		if amount <= 0 || amount > left {
			writeErr(w, http.StatusBadRequest, "request.invalid", "退款金额不能超过实收金额")
			return
		}
		if lo.UserID != nil {
			if err := lockUser(ctx, tx, *lo.UserID); err != nil {
				internal()
				return
			}
		}
		granted, reclaimed, balance, err := orderCredits(ctx, tx, lo)
		if err != nil {
			internal()
			return
		}
		if _, short := reclaimFor(granted, reclaimed, balance, lo.paidCents(), lo.RefundCents, amount); short > 0 && !in.AcceptShortfall {
			pv, err := s.refundPreview(ctx, tx, lo)
			if err != nil {
				internal()
				return
			}
			writeJSON(w, http.StatusConflict, map[string]any{"code": "pay.refund_used_credits", "preview": pv, "shortfallAmount": amtOf(short),
				"message": i18n.For(w, "用户已经用掉这笔订单的一部分额度，按这个金额退款会有额度收不回来。请核对建议金额，确认后再退")})
			return
		}
		var seq int
		if err := tx.QueryRow(ctx, `SELECT COALESCE(max(seq),0)+1 FROM payment_refunds WHERE order_id=$1::uuid`, lo.ID).Scan(&seq); err != nil {
			internal()
			return
		}
		if seq > maxRefundsPerOrder {
			writeErr(w, http.StatusConflict, "pay.not_refundable", "这笔订单的退款次数已达上限")
			return
		}
		via := "manual"
		if viaGateway {
			via = "gateway"
		}
		rf, err = scanPayRefund(tx.QueryRow(ctx, `INSERT INTO payment_refunds (order_id, seq, refund_no, amount_cents, reason, via, status, prev_status, end_plan, actor_id)
			VALUES ($1::uuid,$2,$3,$4,$5,$6,'pending',$7,$8,$9::uuid) RETURNING `+payRefundCols,
			lo.ID, seq, payment.RefundNo(lo.OutTradeNo, seq), amount, in.Reason, via, lo.Status, in.EndPlan && lo.Kind == kindPlanSub, nullIfEmpty(claimsOf(r).UserID)))
		if err != nil {
			internal()
			return
		}
	} else if in.Reason != "" {
		rf.Reason = in.Reason
	}

	if in.Resolution == "not_refunded" {
		if err := s.cancelRefund(ctx, tx, lo, rf, "管理员核对：网关没有退款"); err != nil {
			internal()
			return
		}
		s.payEvent(ctx, txExec{tx}, lo.ID, sv(lo.ChannelID), "refund", clientIP(r), true, "", map[string]any{"amount": yuan(rf.AmountCents), "refundNo": rf.RefundNo, "resolution": in.Resolution}, "refund_canceled")
		if err := tx.Commit(ctx); err != nil {
			internal()
			return
		}
		s.audit(r, "payment.refund_canceled", "payment_order", lo.ID, map[string]any{"outTradeNo": lo.OutTradeNo, "amountCents": rf.AmountCents, "refundNo": rf.RefundNo})
		o, _ = s.loadPayOrder(ctx, s.DB, "o.id::text=$1", lo.ID)
		writeJSON(w, http.StatusOK, o.view(w, true))
		return
	}

	if viaGateway {
		if _, err := tx.Exec(ctx, `UPDATE payment_orders SET status='refunding', refund_try_cents=$2, refund_try_reason=$3, refund_unconfirmed_at=NULL, updated_at=now() WHERE id=$1::uuid`,
			lo.ID, rf.AmountCents, rf.Reason); err != nil {
			internal()
			return
		}
		if _, err := tx.Exec(ctx, `UPDATE payment_refunds SET status='pending', reason=$2, updated_at=now() WHERE id=$1::uuid`, rf.ID, rf.Reason); err != nil {
			internal()
			return
		}
		if err := tx.Commit(ctx); err != nil {
			internal()
			return
		}
		rctx, cancel := context.WithTimeout(ctx, 2*payHTTPTimeout) // 退款请求 + 结果不明时的一次查单
		rerr := prov.Refund(rctx, payment.RefundRequest{OutTradeNo: lo.OutTradeNo, RefundNo: rf.RefundNo, AmountCent: rf.AmountCents, BeforeCent: lo.RefundCents})
		cancel()
		if rerr != nil {
			// 重发被拒绝也不能退回“已支付”：第一次请求可能已经退款成功
			s.gatewayRefundFailed(w, r, lo, rf, rerr, unconfirmed || errors.Is(rerr, payment.ErrRefundUnknown))
			return
		}
		if tx, err = s.DB.Begin(ctx); err != nil {
			internal()
			return
		}
		defer tx.Rollback(ctx)
		if lo, err = s.loadPayOrder(ctx, tx, "o.id::text=$1 FOR UPDATE", o.ID); err != nil {
			internal()
			return
		}
		if lo.Status != "refunding" || lo.RefundTryCents == nil || *lo.RefundTryCents != rf.AmountCents {
			writeErr(w, http.StatusConflict, "pay.state_changed", "订单状态已变化，请刷新")
			return
		}
	}

	// 第二步：记账、收回额度 / 套餐
	reclaimed, review, err := s.finishRefund(gctx, tx, lo, rf)
	if err != nil {
		internal()
		return
	}
	s.payEvent(ctx, txExec{tx}, lo.ID, sv(lo.ChannelID), "refund", clientIP(r), true, "", map[string]any{"amount": yuan(rf.AmountCents), "refundNo": rf.RefundNo, "viaGateway": viaGateway,
		"resolution": in.Resolution, "reclaimed": reclaimed}, "refunded")
	if err := tx.Commit(ctx); err != nil {
		internal()
		return
	}
	s.audit(r, "payment.refund", "payment_order", lo.ID, map[string]any{"outTradeNo": lo.OutTradeNo, "amountCents": rf.AmountCents, "refundNo": rf.RefundNo, "viaGateway": viaGateway,
		"resolution": in.Resolution, "reason": rf.Reason, "reclaimed": reclaimed, "userId": sv(lo.UserID), "review": review})
	o, _ = s.loadPayOrder(ctx, s.DB, "o.id::text=$1", lo.ID)
	out := o.view(w, true)
	out["reclaimed"], out["refunds"] = reclaimed, s.payRefunds(ctx, w, lo.ID)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) refundProvider(ctx context.Context, o *payOrder) (payment.Provider, string) {
	if o.ChannelID == nil {
		return nil, "订单没有支付渠道"
	}
	ch, err := s.loadPayChan(ctx, *o.ChannelID)
	if err != nil {
		return nil, "支付渠道不存在"
	}
	prov, err := s.payProvider(ch)
	if err != nil {
		return nil, err.Error()
	}
	return prov, ""
}

// cancelRefund：确定没有退成的退款，订单回到退款前的状态。
func (s *Server) cancelRefund(ctx context.Context, tx pgx.Tx, o *payOrder, rf *payRefund, why string) error {
	if _, err := tx.Exec(ctx, `UPDATE payment_refunds SET status='failed', error=$2, updated_at=now() WHERE id=$1::uuid`, rf.ID, trunc(why, 200)); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE payment_orders SET status=$2, refund_try_cents=NULL, refund_try_reason=NULL, refund_unconfirmed_at=NULL, updated_at=now() WHERE id=$1::uuid AND status='refunding'`, o.ID, rf.PrevStatus)
	return err
}

// gatewayRefundFailed：网关退款没有成功。unknown = 结果不明，停在 refunding 等管理员核对。
func (s *Server) gatewayRefundFailed(w http.ResponseWriter, r *http.Request, o *payOrder, rf *payRefund, rerr error, unknown bool) {
	ctx := r.Context()
	result, detail := "refund_failed", trunc(rerr.Error(), 200)
	err := pgx.BeginFunc(ctx, s.DB, func(tx pgx.Tx) error {
		if _, err := s.loadPayOrder(ctx, tx, "o.id::text=$1 FOR UPDATE", o.ID); err != nil {
			return err
		}
		if !unknown {
			return s.cancelRefund(ctx, tx, o, rf, detail)
		}
		result = "refund_unconfirmed"
		if _, err := tx.Exec(ctx, `UPDATE payment_refunds SET status='unconfirmed', error=$2, updated_at=now() WHERE id=$1::uuid`, rf.ID, detail); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE payment_orders SET refund_unconfirmed_at=now(), updated_at=now() WHERE id=$1::uuid AND status='refunding'`, o.ID)
		return err
	})
	if err != nil { // 状态没写进去：订单停在 refunding，10 分钟后同样按“未确认”处理
		unknown, result = true, "refund_unconfirmed"
	}
	s.payEvent(ctx, dbExec{s}, o.ID, sv(o.ChannelID), "refund", clientIP(r), false, "", map[string]string{"error": detail, "amount": yuan(rf.AmountCents), "refundNo": rf.RefundNo}, result)
	s.audit(r, "payment."+result, "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "amountCents": rf.AmountCents, "refundNo": rf.RefundNo, "error": detail})
	if unknown {
		writeErr(w, http.StatusBadGateway, "pay.refund_unconfirmed", refundUnconfirmedMsg)
		return
	}
	msg := rerr.Error()
	if errors.Is(rerr, payment.ErrUnsupported) {
		msg = "该渠道未开启网关退款接口；可在网关后台退款后选择“仅标记退款”"
	}
	writeErr(w, http.StatusBadGateway, "pay.refund_failed", msg)
}

// finishRefund 在事务里把一次已经退成的退款记到订单上，并收回对应的额度 / 套餐。订单行必须已锁。
// 返回收回的内容和需要人工处理的原因（没有则为空）。
func (s *Server) finishRefund(ctx context.Context, tx pgx.Tx, o *payOrder, rf *payRefund) (map[string]any, string, error) {
	paid := o.paidCents()
	cum := o.RefundCents + rf.AmountCents
	if cum > paid {
		return nil, "", fmt.Errorf("累计退款超过实付")
	}
	full := cum == paid
	out, review := map[string]any{}, ""
	var back, short int64
	if o.UserID != nil {
		if err := lockUser(ctx, tx, *o.UserID); err != nil {
			return nil, "", err
		}
	}
	if h, ok := s.orderHandler(o.Kind); ok {
		if full && o.FulfilledAt != nil {
			eff, err := h.Reverse(ctx, tx, o.frozen(), rf.Reason)
			var hold OrderHold
			switch {
			case errors.As(err, &hold):
				review = string(hold)
			case err != nil:
				return nil, "", err
			case eff != nil:
				out["effect"] = eff.Text
			}
		}
	} else if o.FulfilledAt != nil && o.UserID != nil {
		granted, done, balance, err := orderCredits(ctx, tx, o)
		if err != nil {
			return nil, "", err
		}
		if back, short = reclaimFor(granted, done, balance, paid, o.RefundCents, rf.AmountCents); back > 0 {
			if _, err := s.adjustBalanceRef(ctx, tx, *o.UserID, -back, "refund", "order", o.OutTradeNo, "", o.ID); err != nil {
				return nil, "", err
			}
			out["creditsAmount"] = amtOf(back)
		}
		if short > 0 {
			out["shortfallAmount"] = amtOf(short)
		}
		if o.Kind == kindPlanSub && (full || rf.EndPlan) {
			n, err := endOrderPlan(ctx, tx, o)
			if err != nil {
				return nil, "", err
			}
			out["subscriptionsEnded"] = n
		}
	}
	status := rf.PrevStatus
	if full {
		status = "refunded"
	}
	if _, err := tx.Exec(ctx, `UPDATE payment_orders SET status=$2, refund_cents=$3, refund_reason=$4, refunded_at=now(), refund_try_cents=NULL, refund_try_reason=NULL,
		refund_unconfirmed_at=NULL, review_reason=NULLIF($5,''), review_at=CASE WHEN $5='' THEN NULL ELSE now() END, updated_at=now() WHERE id=$1::uuid`,
		o.ID, status, cum, rf.Reason, review); err != nil {
		return nil, "", err
	}
	_, err := tx.Exec(ctx, `UPDATE payment_refunds SET status='succeeded', reason=$2, reclaimed_micro=$3, shortfall_micro=$4, error='', updated_at=now() WHERE id=$1::uuid`, rf.ID, rf.Reason, back, short)
	return out, review, err
}

// endOrderPlan 结束这一单开通的套餐。没用完的时间从后面的同套餐订阅里减去（整体提前），
// 这样其它订单买的天数一天不少，中间也不会出现没有套餐的空档。
func endOrderPlan(ctx context.Context, tx pgx.Tx, o *payOrder) (int, error) {
	return endPlanSubs(ctx, tx, *o.UserID, "order_id", o.ID)
}

// endPlanSubs 按订阅的 order_id 或 id 结束套餐。
func endPlanSubs(ctx context.Context, tx pgx.Tx, uid, col, ref string) (int, error) {
	type sub struct {
		id, plan string
		ends     time.Time
		rest     float64
	}
	rows, err := tx.Query(ctx, `SELECT id::text, plan_id::text, ends_at, EXTRACT(epoch FROM ends_at-GREATEST(starts_at,now()))::float8
		FROM subscriptions WHERE `+col+`=$1::uuid AND ends_at > now() AND ends_at > starts_at ORDER BY starts_at DESC FOR UPDATE`, ref)
	if err != nil {
		return 0, err
	}
	var list []sub
	for rows.Next() {
		var x sub
		if err := rows.Scan(&x.id, &x.plan, &x.ends, &x.rest); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, x)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	for _, x := range list {
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET ends_at=GREATEST(starts_at, now()), canceled_at=now() WHERE id=$1::uuid`, x.id); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx, `UPDATE subscriptions SET starts_at=starts_at-make_interval(secs => $4), ends_at=ends_at-make_interval(secs => $4)
			WHERE user_id=$1::uuid AND plan_id=$2::uuid AND starts_at >= $3 AND canceled_at IS NULL`, uid, x.plan, x.ends, x.rest); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}

// frozen 把订单还原成交给 OrderHandler 的形式。
func (o *payOrder) frozen() FrozenOrder {
	f := FrozenOrder{OrderID: o.ID, OutTradeNo: o.OutTradeNo, BuyerID: sv(o.UserID), PaidCents: o.paidCents()}
	if len(o.Quote) > 0 {
		_ = json.Unmarshal(o.Quote, &f.OrderQuote)
	}
	if o.PaidAt != nil {
		f.PaidAt = *o.PaidAt
	}
	return f
}

// ---------- 待处理标记 ----------

// flagOrder 标记订单需要管理员处理；已有原因时保留第一条。
func (s *Server) flagOrder(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconnTag, error)
}, orderID, reason string) {
	_, _ = q.Exec(ctx, `UPDATE payment_orders SET review_reason=COALESCE(review_reason,$2), review_at=COALESCE(review_at,now()), updated_at=now() WHERE id=$1::uuid`, orderID, trunc(reason, 300))
}

// adminReviewOrder：POST /platform/payments/orders/{id}/review {note} —— 管理员已处理，清除“待处理”标记（只清标记，不改收款与发放）。
func (s *Server) adminReviewOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Note string `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Note = strings.TrimSpace(in.Note)
	if in.Note == "" || len([]rune(in.Note)) > 200 {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请填写处理说明（最长 200 字）")
		return
	}
	var id, reason string
	err := s.DB.QueryRow(ctx, `UPDATE payment_orders p SET review_reason=NULL, review_at=NULL, updated_at=now() FROM (SELECT id, review_reason FROM payment_orders WHERE id::text=$1 FOR UPDATE) old
		WHERE p.id=old.id AND old.review_reason IS NOT NULL RETURNING p.id::text, old.review_reason`, chi.URLParam(r, "id")).Scan(&id, &reason)
	if err != nil {
		writeErr(w, http.StatusConflict, "pay.no_review", "该订单没有待处理的问题")
		return
	}
	s.payEvent(ctx, dbExec{s}, id, "", "admin", clientIP(r), true, "", map[string]string{"action": "review", "reason": reason, "note": in.Note}, "reviewed")
	s.audit(r, "payment.order_review", "payment_order", id, map[string]any{"reason": reason, "note": in.Note})
	o, _ := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", id)
	writeJSON(w, http.StatusOK, o.view(w, true))
}
