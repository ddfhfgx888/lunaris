package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// 管理端订单（平台管理员）：列表 / 详情（事件时间线）/ 重新查单 / 手动补单 / 标记退款 / 关闭；后台对账任务。所有写操作写审计。

// payPublicRoutes：公开的支付回调与跳转（不需要登录，严格验签）。
func (s *Server) payPublicRoutes(r chiRouter) {
	r.Get("/payments/notify/epay", s.payNotify)
	r.Post("/payments/notify/epay", s.payNotify)
	r.Get("/payments/return/{id}", s.payReturn)
}

// payUserRoutes：登录用户的购买接口。
func (s *Server) payUserRoutes(r chiRouter) {
	r.Get("/payments/store", s.payStore)
	r.Post("/payments/orders", s.createPayOrder)
	r.Get("/payments/orders", s.myPayOrders)
	r.Get("/payments/orders/{id}", s.myPayOrder)
	r.Post("/payments/orders/{id}/cancel", s.cancelPayOrder)
}

// payAdminRoutes：平台管理员（已在 /platform 组内）。
func (s *Server) payAdminRoutes(r chiRouter) {
	r.Get("/payments/channels", s.listPayChannels)
	r.Post("/payments/channels", s.createPayChannel)
	r.Patch("/payments/channels/{id}", s.patchPayChannel)
	r.Delete("/payments/channels/{id}", s.deletePayChannel)
	r.Post("/payments/channels/{id}/test", s.testPayChannel)
	r.Get("/payments/settings", s.getPaySettings)
	r.Put("/payments/settings", s.putPaySettings)
	r.Get("/payments/items", s.listPriceItems)
	r.Post("/payments/items", s.createPriceItem)
	r.Post("/payments/items/samples", s.samplePriceItems)
	r.Put("/payments/items/order", s.reorderPriceItems)
	r.Patch("/payments/items/{id}", s.patchPriceItem)
	r.Delete("/payments/items/{id}", s.deletePriceItem)
	r.Get("/payments/orders", s.adminPayOrders)
	r.Get("/payments/orders/{id}", s.adminPayOrder)
	r.Post("/payments/orders/{id}/sync", s.adminSyncOrder)
	r.Post("/payments/orders/{id}/fulfill", s.adminFulfillOrder)
	r.Post("/payments/orders/{id}/refund", s.adminRefundOrder)
	r.Post("/payments/orders/{id}/close", s.adminCloseOrder)
	r.Post("/payments/orders/{id}/review", s.adminReviewOrder)
}

type chiRouter interface {
	Get(pattern string, h http.HandlerFunc)
	Post(pattern string, h http.HandlerFunc)
	Put(pattern string, h http.HandlerFunc)
	Patch(pattern string, h http.HandlerFunc)
	Delete(pattern string, h http.HandlerFunc)
}

var payStatuses = map[string]bool{"pending": true, "paid": true, "closed": true, "refunding": true, "refunded": true, "failed": true}

// adminPayOrders：GET /platform/payments/orders?status=&method=&kind=&q=&from=&to=&late=&limit=&offset=
// q 匹配订单号、网关单号或用户邮箱（子串）；from / to 为 YYYY-MM-DD（北京时间，含当天）。
func (s *Server) adminPayOrders(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	qs := r.URL.Query()
	where, args := []string{"TRUE"}, []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	if st := qs.Get("status"); st != "" {
		if !payStatuses[st] {
			writeErr(w, http.StatusBadRequest, "request.invalid", "status 不正确")
			return
		}
		add("o.status=$?", st)
	}
	if m := qs.Get("method"); m != "" {
		add("o.method=$?", m)
	}
	if k := qs.Get("kind"); k != "" {
		add("o.kind=$?", k)
	}
	if qs.Get("review") == "true" { // 需要管理员处理的订单：待处理标记、退款结果未确认、已收款但没有发放
		where = append(where, "(o.review_reason IS NOT NULL OR o.status IN ('failed','refunding'))")
	}
	if qs.Get("refund") == "partial" {
		where = append(where, "o.refund_cents > 0 AND o.refund_cents < o.paid_cents")
	}
	if qs.Get("late") == "true" {
		where = append(where, "o.late")
	}
	if q := strings.TrimSpace(qs.Get("q")); q != "" {
		add("(o.out_trade_no ILIKE '%' || $? || '%' OR o.gateway_trade_no ILIKE '%' || $? || '%' OR u.email ILIKE '%' || $? || '%')", q)
	}
	for _, f := range []struct{ k, op string }{{"from", ">="}, {"to", "<"}} {
		if v := qs.Get(f.k); v != "" {
			t, err := time.ParseInLocation("2006-01-02", v, cnZone)
			if err != nil {
				writeErr(w, http.StatusBadRequest, "request.invalid", f.k+" 应为 YYYY-MM-DD")
				return
			}
			if f.k == "to" {
				t = t.AddDate(0, 0, 1)
			}
			add("o.created_at "+f.op+" $?", t)
		}
	}
	limit, _ := strconv.Atoi(qs.Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset, _ := strconv.Atoi(qs.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	cond := strings.Join(where, " AND ")
	var total int64
	var sumPaid int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(COALESCE(o.paid_cents,0) - o.refund_cents) FILTER (WHERE o.status IN ('paid','refunding','refunded','failed')),0)::bigint
		FROM payment_orders o LEFT JOIN users u ON u.id=o.user_id WHERE `+cond, args...).Scan(&total, &sumPaid)
	rows, err := s.DB.Query(ctx, `SELECT `+payOrderCols+`, COALESCE(u.email,'') FROM payment_orders o LEFT JOIN users u ON u.id=o.user_id WHERE `+cond+
		` ORDER BY o.created_at DESC LIMIT `+strconv.Itoa(limit)+` OFFSET `+strconv.Itoa(offset), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var email string
		o, err := scanPayOrder(rows, &email)
		if err != nil {
			continue
		}
		m := o.view(w, true)
		m["userEmail"] = email
		out = append(out, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "total": total, "netPaidCents": sumPaid, "netPaid": yuan(sumPaid)})
}

// adminPayOrder：GET /platform/payments/orders/{id} —— 详情与事件时间线。
func (s *Server) adminPayOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o, err := s.loadPayOrder(ctx, s.DB, "(o.id::text=$1 OR o.out_trade_no=$1)", chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	m := o.view(w, true)
	if o.UserID != nil {
		var email string
		_ = s.DB.QueryRow(ctx, `SELECT email FROM users WHERE id=$1`, *o.UserID).Scan(&email)
		m["userEmail"] = email
	}
	events := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT id, source, remote_ip, verified, payload, result, created_at FROM payment_events WHERE order_id=$1::uuid ORDER BY id`, o.ID); err == nil {
		for rows.Next() {
			var id int64
			var src, ip, res string
			var ver bool
			var payload json.RawMessage
			var at time.Time
			if rows.Scan(&id, &src, &ip, &ver, &payload, &res, &at) == nil {
				events = append(events, map[string]any{"id": id, "source": src, "ip": ip, "verified": ver, "payload": payload, "result": res, "createdAt": at})
			}
		}
		rows.Close()
	}
	m["events"], m["refunds"] = events, s.payRefunds(ctx, w, o.ID)
	if o.Status == "paid" || o.Status == "failed" {
		if pv, err := s.refundPreview(ctx, s.DB, o); err == nil {
			m["refundPreview"] = pv
		}
	}
	writeJSON(w, http.StatusOK, m)
}

// adminSyncOrder：POST /platform/payments/orders/{id}/sync —— 立即查单；网关确认已支付（金额一致）则入账发放（关闭的订单也会按迟到支付处理）。
func (s *Server) adminSyncOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o, err := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	q, msg := s.syncOrderOnce(ctx, o.ID, "admin")
	out := map[string]any{}
	if q != nil {
		out["gateway"] = map[string]any{"found": q.Found, "paid": q.Paid, "money": q.Money, "tradeNo": q.TradeNo, "apiTradeNo": q.ApiTradeNo, "message": q.Msg}
	}
	if msg != "" {
		out["message"] = msg
	}
	s.audit(r, "payment.order_sync", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "message": msg})
	o, _ = s.loadPayOrder(ctx, s.DB, "o.id::text=$1", o.ID)
	out["order"] = o.view(w, true)
	writeJSON(w, http.StatusOK, out)
}

// adminFulfillOrder：POST /platform/payments/orders/{id}/fulfill —— 手动补单。仅在网关确认已支付时执行：
// 待支付 / 已关闭的订单先查单，确认已付则入账发放；发放失败（failed）的订单在查单确认后重新发放。
func (s *Server) adminFulfillOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	o, err := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	switch o.Status {
	case "pending", "closed":
		q, msg := s.syncOrderOnce(ctx, o.ID, "admin")
		if q == nil || !q.Found || !q.Paid {
			if msg == "" {
				msg = "网关未确认该订单已支付，不能补单"
			}
			writeErr(w, http.StatusConflict, "pay.not_paid", msg)
			return
		}
	case "failed":
		if o.ChannelID == nil {
			writeErr(w, http.StatusConflict, "pay.not_paid", "订单没有支付渠道")
			return
		}
		ch, err := s.loadPayChan(ctx, *o.ChannelID)
		if err != nil {
			writeErr(w, http.StatusConflict, "pay.not_paid", "支付渠道不存在")
			return
		}
		prov, err := s.payProvider(ch)
		if err != nil {
			writeErr(w, http.StatusConflict, "pay.not_paid", err.Error())
			return
		}
		qctx, cancel := context.WithTimeout(ctx, payHTTPTimeout)
		q, err := prov.QueryOrder(qctx, o.OutTradeNo)
		cancel()
		if err != nil || !q.Found || !q.Paid || q.AmountCent != o.AmountCents {
			writeErr(w, http.StatusConflict, "pay.not_paid", "网关未确认该订单已支付（或金额不一致），不能补单")
			return
		}
		gctx := withBillingCfg(ctx, s.billingCfg(ctx))
		tx, err := s.DB.Begin(ctx)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		defer tx.Rollback(ctx)
		lo, err := s.loadPayOrder(ctx, tx, "o.id::text=$1 FOR UPDATE", o.ID)
		if err != nil || lo.Status != "failed" {
			writeErr(w, http.StatusConflict, "pay.state_changed", "订单状态已变化，请刷新")
			return
		}
		if lo.RefundCents > 0 {
			writeErr(w, http.StatusConflict, "pay.not_fulfillable", "该订单已部分退款，不能再补单；请把剩余金额退完")
			return
		}
		if _, ferr := s.fulfillOrder(gctx, tx, lo); ferr != nil {
			writeErr(w, http.StatusConflict, "pay.fulfill_failed", "发放仍然失败："+ferr.Error())
			return
		}
		_, _ = tx.Exec(ctx, `UPDATE payment_orders SET status='paid', updated_at=now() WHERE id=$1::uuid`, o.ID)
		s.payEvent(ctx, txExec{tx}, o.ID, ch.ID, "admin", clientIP(r), true, "", map[string]string{"action": "fulfill"}, "fulfilled")
		if err := tx.Commit(ctx); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	default:
		writeErr(w, http.StatusConflict, "pay.not_fulfillable", "该订单已发放或已退款，无需补单")
		return
	}
	s.audit(r, "payment.order_fulfill", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "from": o.Status})
	o, _ = s.loadPayOrder(ctx, s.DB, "o.id::text=$1", o.ID)
	writeJSON(w, http.StatusOK, o.view(w, true))
}

// adminCloseOrder：POST /platform/payments/orders/{id}/close —— 关闭待支付订单。
func (s *Server) adminCloseOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	tag, err := s.DB.Exec(ctx, `UPDATE payment_orders SET status='closed', closed_at=now(), fail_reason=COALESCE(fail_reason,'管理员关闭'), updated_at=now() WHERE id::text=$1 AND status='pending'`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusConflict, "pay.not_closable", "只有待支付的订单可以关闭")
		return
	}
	s.audit(r, "payment.order_close", "payment_order", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 对账任务 ----------

// reconcilePayments（后台每分钟，上一轮没结束就跳过这一轮）：
//   - 待支付的订单按下单时间逐渐放慢查单：10 分钟内每 50 秒，1 小时内每 3 分钟，之后每 10 分钟；已付则入账；
//   - 过期后再查一次仍未付的关闭；网关一直连不上的，过期 2 小时后关闭；
//   - 已关闭订单（下单成功过的、3 天内创建的）每天补查一次，发现已付则按迟到支付入账并告警。
func (s *Server) reconcilePayments(ctx context.Context) {
	if s.DB == nil || !s.payReconBusy.CompareAndSwap(false, true) {
		return
	}
	defer s.payReconBusy.Store(false)
	ids := func(sql string) []string {
		rows, err := s.DB.Query(ctx, sql)
		if err != nil {
			return nil
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				out = append(out, id)
			}
		}
		return out
	}
	for _, id := range ids(`SELECT id::text FROM payment_orders WHERE status='pending'
		AND (last_query_at IS NULL OR last_query_at < now() - CASE WHEN created_at > now() - interval '10 minutes' THEN interval '50 seconds'
		  WHEN created_at > now() - interval '1 hour' THEN interval '3 minutes' ELSE interval '10 minutes' END OR expires_at < now() AND last_query_at < expires_at) AND (pay_url IS NOT NULL OR qrcode IS NOT NULL OR urlscheme IS NOT NULL)
		ORDER BY last_query_at NULLS FIRST, created_at LIMIT 100`) {
		if ctx.Err() != nil {
			return
		}
		s.syncOrderOnce(ctx, id, "reconcile")
	}
	_, _ = s.DB.Exec(ctx, `UPDATE payment_orders SET status='closed', closed_at=now(), fail_reason=COALESCE(fail_reason,'超时未支付'), updated_at=now()
		WHERE status='pending' AND expires_at < now() AND (last_query_at > expires_at OR expires_at < now() - interval '2 hours')`)
	for _, id := range ids(`SELECT id::text FROM payment_orders WHERE status='closed' AND created_at > now() - interval '3 days' AND closed_at < now() - interval '30 minutes'
		AND (final_check_at IS NULL OR final_check_at < now() - interval '1 day') AND (pay_url IS NOT NULL OR qrcode IS NOT NULL OR urlscheme IS NOT NULL)
		ORDER BY created_at LIMIT 50`) {
		if ctx.Err() != nil {
			return
		}
		_, _ = s.DB.Exec(ctx, `UPDATE payment_orders SET final_check_at=now() WHERE id=$1::uuid`, id)
		s.syncOrderOnce(ctx, id, "reconcile")
	}
}
