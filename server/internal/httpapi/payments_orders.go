package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/big"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/payment"
)

// 订单：下单、查询（带节流的主动查单）、取消、异步通知、发放。
//
// 状态机：
//   pending ──(回调 / 查单确认已付且金额一致)──> paid（同一事务内发放）
//   pending ──(过期 / 用户取消 / 下单失败)──> closed
//   closed  ──(迟到的成功回调 / 补查确认已付)──> paid（照常发放，late=true，审计告警）
//   paid    ──(管理员退款)──> refunding ──(网关成功或仅标记)──> refunded（累计退满）或 paid（部分退款，剩余仍可退）
//   refunding 且结果不明 ──(管理员到网关核对)──> 记账、取消，或明确重发（不会自动重发）；见 payments_refund.go
//   已收款但不能自动发放（套餐已删除、超出限购、库存不足……）──> failed（不回滚收款记录，等管理员补单或退款）
//   金额不符 / 同一订单两笔交易：不改状态，写 review_reason 等管理员处理；验签失败 / 商户号不符：只记事件并审计告警。
// 幂等：订单行锁 + 状态检查 + payment_events.dedup_key（paid:<订单 id> 唯一）三重保证同一订单只发放一次。

type itemSnap struct {
	ItemID        string `json:"itemId"`
	Kind          string `json:"kind"`
	Name          string `json:"name"`
	PlanID        string `json:"planId,omitempty"`
	PlanName      string `json:"planName,omitempty"`
	PlanDays      int    `json:"planDays,omitempty"`
	FaceMicro     int64  `json:"faceMicro"`
	BonusMicro    int64  `json:"bonusMicro"`
	PriceCents    int64  `json:"priceCents"`
	PayCents      int64  `json:"payCents"`
	FirstOrder    bool   `json:"firstOrder,omitempty"`
	ResetMaxPer7d int    `json:"resetMaxPer7d,omitempty"`
	PerUserLimit  int    `json:"perUserLimit,omitempty"` // 下单时的限购次数，付款时再核对一次
}

type payOrder struct {
	ID, OutTradeNo, Method, Status, Kind                              string
	UserID, OrgID, ItemID, ChannelID                                  *string
	Snap                                                              itemSnap
	AmountCents                                                       int64
	PaidCents                                                         *int64
	GatewayTradeNo, ApiTradeNo, PayURL, QRCode, URLScheme, FailReason *string
	Client, ClientIP, Device, ReturnTo                                string
	Late                                                              bool
	FulfilledAt, PaidAt, ClosedAt, LastQueryAt, RefundedAt            *time.Time
	FulfillRef                                                        map[string]any
	FaceMicro, BonusMicro, RefundCents                                int64
	RefundReason, RefundTryReason                                     *string
	RefundTryCents                                                    *int64
	RefundUnconfirmedAt                                               *time.Time
	ExpiresAt, CreatedAt, UpdatedAt                                   time.Time
	// 由其它模块处理的订单（见 payments_handler.go）：下单时冻结的报价
	TargetType, Action     string
	TargetID               *string
	Seats                  *int
	PeriodStart, PeriodEnd *time.Time
	Quote                  []byte
	ReviewReason           *string
	ReviewAt               *time.Time
}

const payOrderCols = `o.id::text, o.out_trade_no, o.method, o.status, o.kind, o.user_id::text, o.org_id::text, o.item_id::text, o.channel_id::text, o.item_snapshot,
  o.amount_cents, o.paid_cents, o.gateway_trade_no, o.api_trade_no, o.pay_url, o.qrcode, o.urlscheme, o.fail_reason, o.client, o.client_ip, o.device, o.return_to,
  o.late, o.fulfilled_at, o.paid_at, o.closed_at, o.last_query_at, o.refunded_at, o.fulfill_ref, o.face_micro, o.bonus_micro, o.refund_cents, o.refund_reason,
  o.expires_at, o.created_at, o.updated_at, o.refund_try_cents, o.refund_try_reason, o.refund_unconfirmed_at,
  o.target_type, o.action, o.target_id::text, o.seats, o.period_start, o.period_end, o.quote, o.review_reason, o.review_at`

func scanPayOrder(row pgx.Row, extra ...any) (*payOrder, error) {
	var o payOrder
	var snap, ref []byte
	dest := []any{&o.ID, &o.OutTradeNo, &o.Method, &o.Status, &o.Kind, &o.UserID, &o.OrgID, &o.ItemID, &o.ChannelID, &snap,
		&o.AmountCents, &o.PaidCents, &o.GatewayTradeNo, &o.ApiTradeNo, &o.PayURL, &o.QRCode, &o.URLScheme, &o.FailReason, &o.Client, &o.ClientIP, &o.Device, &o.ReturnTo,
		&o.Late, &o.FulfilledAt, &o.PaidAt, &o.ClosedAt, &o.LastQueryAt, &o.RefundedAt, &ref, &o.FaceMicro, &o.BonusMicro, &o.RefundCents, &o.RefundReason,
		&o.ExpiresAt, &o.CreatedAt, &o.UpdatedAt, &o.RefundTryCents, &o.RefundTryReason, &o.RefundUnconfirmedAt,
		&o.TargetType, &o.Action, &o.TargetID, &o.Seats, &o.PeriodStart, &o.PeriodEnd, &o.Quote, &o.ReviewReason, &o.ReviewAt}
	if err := row.Scan(append(dest, extra...)...); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(snap, &o.Snap)
	if len(ref) > 0 {
		_ = json.Unmarshal(ref, &o.FulfillRef)
	}
	return &o, nil
}

func (s *Server) loadPayOrder(ctx context.Context, q pgxQuerier, where string, arg any) (*payOrder, error) {
	return scanPayOrder(q.QueryRow(ctx, `SELECT `+payOrderCols+` FROM payment_orders o WHERE `+where, arg))
}

func sv(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// underReview：可能已经收到钱，但要管理员核对（金额不符、单号冲突、发放失败）。给买家看的只有这个标记，不带原因。
// 已发放的订单不算：例如疑似重复付款只提醒管理员，买家仍看到支付成功。
func (o *payOrder) underReview() bool {
	return o.Status == "failed" || (o.Status == "pending" || o.Status == "closed") && o.ReviewReason != nil
}

// json 是订单的对外表示；admin=true 时附加用户、网关单号、失败原因等。
func (o *payOrder) json(admin bool) map[string]any {
	m := map[string]any{"id": o.ID, "outTradeNo": o.OutTradeNo, "status": o.Status, "method": o.Method, "kind": o.Kind, "itemName": o.Snap.Name,
		"itemId": nz(o.ItemID), "amountCents": o.AmountCents, "amount": yuan(o.AmountCents), "expiresAt": o.ExpiresAt, "createdAt": o.CreatedAt,
		"paidAt": o.PaidAt, "closedAt": o.ClosedAt, "late": o.Late, "refundCents": o.RefundCents, "refundedAt": o.RefundedAt, "planName": o.Snap.PlanName,
		"planDays": o.Snap.PlanDays, "faceAmount": amtOf(o.FaceMicro), "bonusAmount": amtOf(o.BonusMicro)}
	if o.PaidCents != nil {
		m["paidCents"], m["paid"] = *o.PaidCents, yuan(*o.PaidCents)
	}
	m["refundState"] = "none"
	if o.RefundCents > 0 {
		m["refundState"], m["refund"] = "partial", yuan(o.RefundCents)
		if o.RefundCents >= o.paidCents() {
			m["refundState"] = "full"
		}
	}
	if o.Action != "" {
		m["targetType"], m["targetId"], m["action"], m["periodStart"], m["periodEnd"] = o.TargetType, nz(o.TargetID), o.Action, o.PeriodStart, o.PeriodEnd
		if o.Seats != nil {
			m["seats"] = *o.Seats
		}
	}
	m["underReview"] = o.underReview()
	if o.Status == "pending" && time.Now().Before(o.ExpiresAt) && !o.underReview() { // 核对中不再给付款链接，免得重复付款
		m["payUrl"], m["qrcode"], m["urlscheme"] = sv(o.PayURL), sv(o.QRCode), sv(o.URLScheme)
	}
	if o.FulfillRef != nil {
		m["effect"] = o.FulfillRef["effect"]
	}
	switch o.Status {
	case "failed":
		m["message"] = "已收到付款，但发放未完成，管理员会尽快处理"
	case "closed":
		if o.FailReason != nil && strings.HasPrefix(*o.FailReason, "下单失败") {
			m["message"] = "下单失败，请稍后重试"
		}
	}
	if admin {
		m["userId"], m["orgId"], m["channelId"] = nz(o.UserID), nz(o.OrgID), nz(o.ChannelID)
		m["gatewayTradeNo"], m["apiTradeNo"], m["failReason"] = sv(o.GatewayTradeNo), sv(o.ApiTradeNo), sv(o.FailReason)
		m["client"], m["clientIp"], m["device"], m["fulfilledAt"], m["fulfillRef"] = o.Client, o.ClientIP, o.Device, o.FulfilledAt, o.FulfillRef
		m["refundReason"], m["lastQueryAt"], m["snapshot"], m["updatedAt"] = sv(o.RefundReason), o.LastQueryAt, o.Snap, o.UpdatedAt
		m["payUrl"], m["qrcode"], m["urlscheme"] = sv(o.PayURL), sv(o.QRCode), sv(o.URLScheme)
		m["reviewReason"], m["reviewAt"] = sv(o.ReviewReason), o.ReviewAt
		m["refundUnconfirmed"] = o.refundUnconfirmed()
		if o.refundUnconfirmed() {
			m["refundTry"] = yuan(o.refundTryAmount())
		}
	}
	return m
}

// refundUnconfirmed：退款请求发出过，但不知道网关是否已退款。进程中途退出没来得及标记的，过 10 分钟也算。
func (o *payOrder) refundUnconfirmed() bool {
	return o.Status == "refunding" && (o.RefundUnconfirmedAt != nil || time.Since(o.UpdatedAt) > 10*time.Minute)
}

// refundTryAmount 是那次退款请求的金额；升级前留下的订单没有记录，按全部实收。
func (o *payOrder) refundTryAmount() int64 {
	if o.RefundTryCents != nil {
		return *o.RefundTryCents
	}
	if o.PaidCents != nil {
		return *o.PaidCents - o.RefundCents
	}
	return 0
}

// newOutTradeNo：LX + 北京时间 yyyyMMddHHmmss + 8 位随机数字（24 字符，≤ 32）。
func newOutTradeNo() string {
	n, _ := rand.Int(rand.Reader, big.NewInt(100_000_000))
	return "LX" + time.Now().In(cnZone).Format("20060102150405") + fmt.Sprintf("%08d", n.Int64())
}

// payEvent 写一条支付事件（payload 已脱敏）。q 可以是事务。dedup 为空表示不去重。返回是否插入。
func (s *Server) payEvent(ctx context.Context, q interface {
	Exec(context.Context, string, ...any) (pgconnTag, error)
}, orderID, channelID, source, ip string, verified bool, dedup string, payload any, result string) bool {
	b, _ := json.Marshal(payload)
	if payload == nil {
		b = []byte("{}")
	}
	tag, err := q.Exec(ctx, `INSERT INTO payment_events (order_id, channel_id, source, remote_ip, verified, dedup_key, payload, result)
		VALUES ($1::uuid,$2::uuid,$3,$4,$5,$6,$7,$8) ON CONFLICT (dedup_key) WHERE dedup_key IS NOT NULL DO NOTHING`,
		nullIfEmpty(orderID), nullIfEmpty(channelID), source, ip, verified, nullIfEmpty(dedup), b, result)
	return err == nil && tag.RowsAffected() == 1
}

// ---------- 用户端 ----------

// createPayOrder：POST /payments/orders {itemId, method, returnTo?, device?}
// 由其它模块处理的订单类型用 {kind, planId, teamId, action, seats, input?, method, …}，价格由该模块在服务端计算。
func (s *Server) createPayOrder(w http.ResponseWriter, r *http.Request) {
	if !s.riskGate(w, r, "payment", claimsOf(r).UserID, "") {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	var in struct {
		ItemID   string          `json:"itemId"`
		Method   string          `json:"method"`
		ReturnTo string          `json:"returnTo"`
		Device   string          `json:"device"`
		Kind     string          `json:"kind"`
		PlanID   string          `json:"planId"`
		TeamID   string          `json:"teamId"`
		Action   string          `json:"action"`
		Seats    int             `json:"seats"`
		Input    json.RawMessage `json:"input"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !validPayMethods[in.Method] {
		writeErr(w, http.StatusBadRequest, "pay.method_invalid", "支付方式只能是 alipay（支付宝）或 wxpay（微信支付）")
		return
	}
	var policy protection
	s.loadSetting(ctx, protectionKey, &policy)
	ps := s.paySettings(ctx)
	if ok, retry := s.limiter.allow("payorder:"+c.UserID, ps.PerMinute); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "pay.too_many", "下单过于频繁，请稍后再试")
		return
	}
	ch := s.activePayChan(ctx, in.Method)
	if ch == nil || s.billingCfg(ctx).Disabled {
		writeErr(w, http.StatusServiceUnavailable, "pay.unavailable", "该支付方式暂未开放")
		return
	}
	prov, err := s.payProvider(ch)
	if err != nil {
		writeErr(w, http.StatusServiceUnavailable, "pay.unavailable", "支付暂不可用，请稍后再试")
		return
	}
	device := in.Device
	if device != "pc" && device != "mobile" {
		device = ""
	}
	returnTo := ""
	if rt := strings.TrimSpace(in.ReturnTo); strings.HasPrefix(rt, "/") && !strings.HasPrefix(rt, "//") && !strings.Contains(rt, "\\") && !strings.ContainsFunc(rt, unicode.IsControl) && len(rt) <= 300 {
		returnTo = rt
	}

	var quote *OrderQuote
	if in.Kind != "" && in.ItemID == "" {
		h, ok := s.orderHandler(in.Kind)
		if !ok {
			writeErr(w, http.StatusBadRequest, "pay.item_unavailable", "商品不存在或已下架")
			return
		}
		q, err := h.Quote(ctx, OrderQuoteIn{BuyerID: c.UserID, PlanID: in.PlanID, TeamID: in.TeamID, Action: in.Action, Seats: in.Seats, Input: in.Input})
		if err == nil {
			err = q.check()
		}
		if err != nil {
			var te *teamErr
			if errors.As(err, &te) {
				te.write(w)
				return
			}
			log.Printf("订单报价失败（%s）：%v", in.Kind, err)
			writeErr(w, http.StatusBadRequest, "pay.quote_failed", "暂时无法下单，请稍后再试")
			return
		}
		quote = q
	}

	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	// 同一用户的下单串行化（限购、未支付上限的检查与插入在同一把锁内）
	_, _ = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('payorder:' || $1))`, c.UserID)
	var x *priceItem
	if quote != nil {
		x = &priceItem{Kind: in.Kind, Name: quote.Title, PlanID: strPtr(quote.PlanID), PriceCents: quote.AmountCents}
	} else {
		// 锁住商品行：有库存的商品在下单时占用一份，直到付款、取消或过期
		_, _ = tx.Exec(ctx, `SELECT 1 FROM price_items WHERE id::text=$1 FOR UPDATE`, in.ItemID)
		x, err = s.loadPriceItem(ctx, tx, in.ItemID)
		if err != nil || !x.Enabled || x.IsSample || (x.Kind == kindPlanSub && x.PlanID == nil) {
			writeErr(w, http.StatusBadRequest, "pay.item_unavailable", "商品不存在或已下架")
			return
		}
		if x.Kind == kindPlanSub { // 团队套餐只能按席位购买，不能当个人套餐卖
			var personal bool
			if tx.QueryRow(ctx, `SELECT audience='personal' FROM plans WHERE id::text=$1`, *x.PlanID).Scan(&personal) != nil || !personal {
				writeErr(w, http.StatusBadRequest, "pay.item_unavailable", "商品不存在或已下架")
				return
			}
		}
		if left, err := stockLeft(ctx, tx, x.ID, ""); err != nil || left <= 0 {
			writeErr(w, http.StatusConflict, "pay.sold_out", "商品已售罄")
			return
		}
	}
	var pending, today int
	_ = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='pending' AND expires_at > now()), count(*) FILTER (WHERE created_at > now() - interval '1 day')
		FROM payment_orders WHERE user_id=$1`, c.UserID).Scan(&pending, &today)
	if pending >= ps.MaxPending {
		writeErr(w, http.StatusConflict, "pay.too_many_pending", fmt.Sprintf("你有 %d 笔未支付的订单，请先完成或取消后再下单", pending))
		return
	}
	if today >= ps.PerDay {
		writeErr(w, http.StatusTooManyRequests, "pay.too_many", "今天下单次数已达上限，请明天再试")
		return
	}
	bought, first := s.userItemState(ctx, tx, c.UserID, x)
	if x.PerUserLimit > 0 && bought >= x.PerUserLimit {
		writeErr(w, http.StatusConflict, "pay.limit_reached", fmt.Sprintf("该商品每人限购 %d 次", x.PerUserLimit))
		return
	}
	if x.Kind == kindReset && x.ResetMaxPer7d > 0 {
		var n int
		_ = tx.QueryRow(ctx, `SELECT count(*) FROM payment_orders WHERE user_id=$1 AND kind='reset_card'
			AND (status IN ('paid','refunding','failed') AND paid_at > now() - interval '7 days' OR status='pending' AND expires_at > now())`, c.UserID).Scan(&n)
		if n >= x.ResetMaxPer7d {
			writeErr(w, http.StatusTooManyRequests, "pay.reset_limit", fmt.Sprintf("重置卡每 7 天最多购买 %d 张，请稍后再试", x.ResetMaxPer7d))
			return
		}
	}
	amount, _ := salePrice(ctx, tx, x, policy.price(c.UserID, x, first))
	if policy.Enabled {
		reason := ""
		for _, method := range strings.Fields(policy.BlockedMethods) {
			if method == in.Method {
				reason = "method"
			}
		}
		if policy.MaxOrder > 0 && amount > policy.MaxOrder {
			reason = "amount"
		}
		if policy.MaxDaily > 0 {
			var reserved int64
			if tx.QueryRow(ctx, "SELECT COALESCE(sum(amount_cents),0) FROM payment_orders WHERE user_id=$1 AND created_at>now()-interval '24 hours' AND (paid_at IS NOT NULL OR (status='pending' AND expires_at>now()))", c.UserID).Scan(&reserved) != nil || reserved+amount > policy.MaxDaily {
				reason = "daily"
			}
		}
		if reason != "" {
			if !policy.Observe {
				_ = tx.Rollback(ctx)
			}
			if !s.riskDecision(w, r, policy, "payment", c.UserID, reason) {
				return
			}
		}
	}
	snap := itemSnap{ItemID: x.ID, Kind: x.Kind, Name: x.Name, PlanID: sv(x.PlanID), PlanName: x.PlanName, PlanDays: x.PlanDays, FaceMicro: x.FaceMicro,
		BonusMicro: x.BonusMicro, PriceCents: x.PriceCents, PayCents: amount, FirstOrder: first, ResetMaxPer7d: x.ResetMaxPer7d, PerUserLimit: x.PerUserLimit}
	snapB, _ := json.Marshal(snap)
	o := &payOrder{OutTradeNo: newOutTradeNo()}
	ip := clientIP(r)
	err = tx.QueryRow(ctx, `INSERT INTO payment_orders (out_trade_no, user_id, org_id, item_id, item_snapshot, kind, face_micro, bonus_micro, channel_id, method,
		amount_cents, client, client_ip, device, return_to, expires_at)
		VALUES ($1,$2,$3::uuid,$4::uuid,$5,$6,$7,$8,$9::uuid,$10,$11,$12,$13,$14,$15, now() + make_interval(mins => $16)) RETURNING id::text`,
		o.OutTradeNo, c.UserID, nullIfEmpty(c.OrgID), nullIfEmpty(x.ID), snapB, x.Kind, x.FaceMicro, x.BonusMicro, ch.ID, in.Method, amount, clientFrom(ctx), ip, device, returnTo,
		ps.OrderExpireMinutes).Scan(&o.ID)
	if err == nil && quote != nil {
		qb, _ := json.Marshal(quote)
		_, err = tx.Exec(ctx, `UPDATE payment_orders SET target_type='team', target_id=$2::uuid, action=$3, seats=$4, unit_price_cents=$5, period_start=$6, period_end=$7, quote=$8 WHERE id=$1::uuid`,
			o.ID, quote.TeamID, quote.Action, quote.Seats, quote.UnitPriceCents, quote.PeriodStart, quote.PeriodEnd, qb)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}

	base := s.payBaseURL(ctx, r)
	cctx, cancel := context.WithTimeout(ctx, payHTTPTimeout)
	defer cancel()
	res, err := prov.CreateOrder(cctx, payment.CreateRequest{OutTradeNo: o.OutTradeNo, Method: in.Method, Name: x.Name, AmountCent: amount,
		NotifyURL: base + payNotifyPath, ReturnURL: base + payReturnPath + o.ID, ClientIP: ip, Device: device})
	if err != nil {
		reason := "下单失败：" + trunc(err.Error(), 200)
		_, _ = s.DB.Exec(ctx, `UPDATE payment_orders SET status='closed', closed_at=now(), fail_reason=$2, updated_at=now() WHERE id=$1::uuid AND status='pending'`, o.ID, reason)
		s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, "create", ip, false, "", map[string]string{"error": trunc(err.Error(), 200)}, "create_failed")
		writeErr(w, http.StatusServiceUnavailable, "pay.gateway_error", "支付网关暂时不可用，请稍后再试或换一种支付方式")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE payment_orders SET gateway_trade_no=NULLIF($2,''), pay_url=NULLIF($3,''), qrcode=NULLIF($4,''), urlscheme=NULLIF($5,''), updated_at=now()
		WHERE id=$1::uuid`, o.ID, res.TradeNo, res.PayURL, res.QRCode, res.URLScheme)
	s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, "create", ip, true, "", map[string]string{"mode": res.Mode, "tradeNo": res.TradeNo}, "created")
	s.audit(r, "payment.order_create", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "item": x.Name, "amountCents": amount, "method": in.Method})
	o, _ = s.loadPayOrder(ctx, s.DB, "o.id::text=$1", o.ID)
	out := o.view(w, false)
	out["mode"] = res.Mode
	writeJSON(w, http.StatusCreated, out)
}

// myPayOrder：GET /payments/orders/{id} —— 只能看自己的订单；待支付订单被轮询时节流地主动查单（单飞，同一订单 5 秒内最多查一次）。
func (s *Server) myPayOrder(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	o, err := s.loadPayOrder(ctx, s.DB, "(o.id::text=$1 OR o.out_trade_no=$1)", id)
	if err != nil || sv(o.UserID) != uid {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	if o.Status == "pending" && (o.LastQueryAt == nil || time.Since(*o.LastQueryAt) >= 5*time.Second) && time.Since(o.CreatedAt) >= 3*time.Second {
		s.syncOrderOnce(ctx, o.ID, "query")
		if o2, err := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", o.ID); err == nil {
			o = o2
		}
	}
	writeJSON(w, http.StatusOK, o.view(w, false))
}

// myPayOrders：GET /payments/orders —— 我的订单（最近 50 条）。
func (s *Server) myPayOrders(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT `+payOrderCols+` FROM payment_orders o WHERE o.user_id=$1 ORDER BY o.created_at DESC LIMIT 50`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if o, err := scanPayOrder(rows); err == nil {
			out = append(out, o.view(w, false))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// cancelPayOrder：POST /payments/orders/{id}/cancel —— 取消待支付订单（之后若仍收到付款，按迟到支付照常发放）。
func (s *Server) cancelPayOrder(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	ctx := r.Context()
	tag, err := s.DB.Exec(ctx, `UPDATE payment_orders SET status='closed', closed_at=now(), fail_reason='用户取消', updated_at=now()
		WHERE id::text=$1 AND user_id=$2 AND status='pending' AND review_reason IS NULL`, chi.URLParam(r, "id"), uid)
	if err != nil || tag.RowsAffected() == 0 {
		if o, lerr := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", chi.URLParam(r, "id")); lerr == nil && sv(o.UserID) == uid && o.underReview() {
			writeErr(w, http.StatusConflict, "pay.under_review", "这笔付款正在由管理员核对，不能取消；请不要再次付款")
			return
		}
		writeErr(w, http.StatusConflict, "pay.not_cancelable", "订单不存在或不是待支付状态")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// payReturn：GET /payments/return/{id}（易支付 return_url 落地，公开）—— 只做跳转，不发放；前端回到页面后轮询订单状态。
func (s *Server) payReturn(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	target := "/app/"
	var rt string
	if s.DB.QueryRow(ctx, `SELECT return_to FROM payment_orders WHERE id::text=$1`, id).Scan(&rt) == nil && rt != "" {
		target = rt
	}
	sep := "?"
	if strings.Contains(target, "?") {
		sep = "&"
	}
	http.Redirect(w, r, target+sep+"payOrder="+url.QueryEscape(id), http.StatusFound)
}

// ---------- 异步通知 ----------

// payNotify：GET|POST /payments/notify/epay（公开，不需要登录；严格验签）。成功处理输出 success，否则 fail（网关会重试）。
func (s *Server) payNotify(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ip := clientIP(r)
	ack := func(ok bool) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		if ok {
			_, _ = w.Write([]byte("success"))
		} else {
			_, _ = w.Write([]byte("fail"))
		}
	}
	// 不在验签前按 IP 拒绝：网关的回调都来自少数几个地址，被人冒用或集中到达时会挡住真的回调。
	// 没有通过验签的请求只限制写库次数（noise），不影响正常回调。
	noise := func() bool { ok, _ := s.limiter.allow("paynotify-bad:"+ip, 20); return ok }
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		ack(false)
		return
	}
	params := url.Values{}
	for k, v := range r.Form { // r.Form：POST 表单在前、查询串在后，取第一个 = POST 优先
		if len(v) > 0 {
			params.Set(k, v[0])
		}
	}
	raw := map[string]string{}
	for k := range params {
		raw[k] = params.Get(k)
	}
	safe := payment.SafeParams(raw)
	outNo := params.Get("out_trade_no")
	o, oerr := s.loadPayOrder(ctx, s.DB, "o.out_trade_no=$1", outNo)

	// 找渠道：订单所属渠道；订单不存在时按 pid 找（只为验签后记录 unknown_order）
	var ch *payChannel
	if oerr == nil && o.ChannelID != nil {
		ch, _ = s.loadPayChan(ctx, *o.ChannelID)
	} else {
		ch, _ = scanPayChan(s.DB.QueryRow(ctx, `SELECT `+payChanCols+` FROM payment_channels WHERE pid=$1 AND key_enc<>'' ORDER BY enabled DESC, sort LIMIT 1`, params.Get("pid")))
	}
	orderID := ""
	if oerr == nil {
		orderID = o.ID
	}
	if ch == nil {
		if noise() {
			s.payEvent(ctx, dbExec{s}, orderID, "", "notify", ip, false, "", safe, "unknown_channel")
		}
		ack(false)
		return
	}
	if !ipAllowed(ch.Opts.NotifyIPAllow, ip) {
		if noise() {
			s.payEvent(ctx, dbExec{s}, orderID, ch.ID, "notify", ip, false, "", safe, "ip_denied")
			s.auditSystem(ctx, "payment.notify_ip_denied", "payment_channel", ch.ID, map[string]any{"ip": ip, "outTradeNo": trunc(outNo, 40)})
		}
		ack(false)
		return
	}
	prov, err := s.payProvider(ch)
	if err != nil {
		ack(false)
		return
	}
	n, err := prov.VerifyNotify(params)
	if err != nil {
		if noise() {
			s.payEvent(ctx, dbExec{s}, orderID, ch.ID, "notify", ip, false, "", safe, "bad_sign")
			s.auditSystem(ctx, "payment.notify_bad_sign", "payment_channel", ch.ID, map[string]any{"ip": ip, "outTradeNo": trunc(outNo, 40)})
		}
		ack(false)
		return
	}
	if n.PID != ch.PID {
		s.payEvent(ctx, dbExec{s}, orderID, ch.ID, "notify", ip, true, "", safe, "pid_mismatch")
		s.auditSystem(ctx, "payment.notify_pid_mismatch", "payment_channel", ch.ID, map[string]any{"ip": ip, "outTradeNo": trunc(outNo, 40)})
		ack(false)
		return
	}
	if oerr != nil {
		s.payEvent(ctx, dbExec{s}, "", ch.ID, "notify", ip, true, "", safe, "unknown_order")
		s.auditSystem(ctx, "payment.notify_unknown_order", "payment_channel", ch.ID, map[string]any{"outTradeNo": trunc(outNo, 40), "money": n.Money})
		ack(true) // 已验签：不是我们的订单，不让网关反复重试
		return
	}
	if !n.Success() {
		s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, "notify", ip, true, "", safe, "status_ignored")
		ack(true)
		return
	}
	if n.AmountCent != o.AmountCents {
		s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, "notify", ip, true, "", safe, "amount_mismatch")
		s.auditSystem(ctx, "payment.amount_mismatch", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "expectedCents": o.AmountCents, "money": n.Money, "source": "notify"})
		s.flagOrder(ctx, dbExec{s}, o.ID, "回调金额与订单不一致："+trunc(n.Money, 20)+" / "+yuan(o.AmountCents))
		ack(true) // 不发放，等人工处理；不让网关反复重试
		return
	}
	info := paidInfo{TradeNo: n.TradeNo, Type: n.Type, AmountCents: n.AmountCent, Source: "notify", IP: ip, Payload: safe}
	if ch.Opts.verifyByQuery() && o.Status != "paid" && o.Status != "refunding" && o.Status != "refunded" && o.Status != "failed" {
		qctx, cancel := context.WithTimeout(ctx, payHTTPTimeout)
		q, err := prov.QueryOrder(qctx, o.OutTradeNo)
		cancel()
		if err != nil || !q.Found || !q.Paid || q.AmountCent != o.AmountCents {
			res := "query_unconfirmed"
			if err == nil && q.Found && q.Paid && q.AmountCent != o.AmountCents {
				res = "amount_mismatch"
				s.auditSystem(ctx, "payment.amount_mismatch", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "expectedCents": o.AmountCents, "money": q.Money, "source": "notify_query"})
			}
			s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, "notify", ip, true, "", safe, res)
			ack(false) // 交给网关重试与对账任务
			return
		}
		info.ApiTradeNo = q.ApiTradeNo
	}
	res, err := s.applyPaid(ctx, o.ID, info)
	if err != nil {
		ack(false)
		return
	}
	_ = res
	ack(true)
}

// ---------- 入账与发放 ----------

type paidInfo struct {
	TradeNo, ApiTradeNo, Type string
	AmountCents               int64
	Source                    string // notify | query | reconcile | admin
	IP                        string
	Payload                   map[string]string
	Actor                     string // 管理员补单时的操作者
}

// applyPaid 把订单标记为已支付并在同一事务内发放。返回 applied | late_paid | duplicate | fulfill_failed | amount_mismatch | trade_conflict。
func (s *Server) applyPaid(ctx context.Context, orderID string, info paidInfo) (string, error) {
	gctx := withBillingCfg(ctx, s.billingCfg(ctx)) // 只用于事务内的发放
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer tx.Rollback(ctx)
	o, err := s.loadPayOrder(ctx, tx, "o.id::text=$1 FOR UPDATE", orderID)
	if err != nil {
		return "", err
	}
	chID := sv(o.ChannelID)
	te := txExec{tx}
	if info.AmountCents != o.AmountCents {
		s.payEvent(ctx, te, o.ID, chID, info.Source, info.IP, true, "", info.Payload, "amount_mismatch")
		s.flagOrder(ctx, te, o.ID, "实付金额与订单不一致："+yuan(info.AmountCents)+" / "+yuan(o.AmountCents))
		_ = tx.Commit(ctx)
		s.auditSystem(ctx, "payment.amount_mismatch", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "expectedCents": o.AmountCents, "gotCents": info.AmountCents, "source": info.Source})
		return "amount_mismatch", nil
	}
	if o.Status != "pending" && o.Status != "closed" { // 已支付 / 退款中 / 已退款 / 发放失败：重复通知
		res := "duplicate"
		if info.TradeNo != "" && o.GatewayTradeNo != nil && *o.GatewayTradeNo != info.TradeNo {
			res = "trade_conflict" // 同一订单收到另一笔网关交易：可能重复付款，人工处理
			s.flagOrder(ctx, te, o.ID, "收到另一笔网关交易 "+trunc(info.TradeNo, 64)+"，用户可能重复付款，请到网关核对")
		}
		s.payEvent(ctx, te, o.ID, chID, info.Source, info.IP, true, "", info.Payload, res)
		_ = tx.Commit(ctx)
		if res == "trade_conflict" {
			s.auditSystem(ctx, "payment.trade_conflict", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "tradeNo": trunc(info.TradeNo, 64)})
		}
		return res, nil
	}
	// 幂等键：一笔订单只能有一个“入账”事件
	if !s.payEvent(ctx, te, o.ID, chID, info.Source, info.IP, true, "paid:"+o.ID, info.Payload, "applied") {
		if err := tx.Commit(ctx); err != nil { // 事件写入出错（不是重复）：事务已中止，让网关重试
			return "", err
		}
		return "duplicate", nil
	}
	late := o.Status == "closed" || time.Now().After(o.ExpiresAt)
	tradeNo := info.TradeNo
	if tradeNo == "" {
		tradeNo = sv(o.GatewayTradeNo)
	}
	if _, err := tx.Exec(ctx, `UPDATE payment_orders SET status='paid', paid_cents=$2, paid_at=now(), gateway_trade_no=NULLIF($3,''), api_trade_no=COALESCE(NULLIF($4,''), api_trade_no),
		late=$5, closed_at=NULL, updated_at=now() WHERE id=$1::uuid`, o.ID, info.AmountCents, tradeNo, info.ApiTradeNo, late); err != nil {
		_ = tx.Rollback(ctx)
		if !isUnique(err) { // 瞬时数据库错误：不能当成已处理，让网关重试
			return "", err
		}
		// 网关单号已被另一订单占用（唯一索引）：疑似重放到别的单
		s.payEvent(ctx, dbExec{s}, o.ID, chID, info.Source, info.IP, true, "", info.Payload, "trade_conflict")
		s.flagOrder(ctx, dbExec{s}, o.ID, "网关单号 "+trunc(tradeNo, 64)+" 已用在另一笔订单上，请到网关核对")
		s.auditSystem(ctx, "payment.trade_conflict", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "tradeNo": trunc(tradeNo, 64)})
		return "trade_conflict", nil
	}
	result := "applied"
	if late {
		result = "late_paid"
		_, _ = tx.Exec(ctx, `UPDATE payment_events SET result='late_paid' WHERE dedup_key=$1`, "paid:"+o.ID)
	}
	// 发放：在保存点里做，失败只回滚发放，订单记为 failed（钱已收到，等管理员补单）
	ref, ferr := map[string]any(nil), s.checkPurchaseRules(ctx, tx, o)
	if ferr == nil {
		o.PaidCents = &info.AmountCents
		now := time.Now()
		o.PaidAt = &now
		ref, ferr = s.fulfillOrder(gctx, tx, o)
	}
	var transient errRetry
	if errors.As(ferr, &transient) { // 瞬时故障：什么都不写，让网关重试或等对账任务
		return "", ferr
	}
	if ferr != nil {
		s.flagOrder(ctx, te, o.ID, "已收款但没有自动发放："+ferr.Error())
		_, _ = tx.Exec(ctx, `UPDATE payment_orders SET status='failed', fail_reason=$2, updated_at=now() WHERE id=$1::uuid`, o.ID, "发放失败："+ferr.Error())
		result = "fulfill_failed"
		_, _ = tx.Exec(ctx, `UPDATE payment_events SET result='fulfill_failed' WHERE dedup_key=$1`, "paid:"+o.ID)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	detail := map[string]any{"outTradeNo": o.OutTradeNo, "amountCents": info.AmountCents, "source": info.Source, "kind": o.Kind, "late": late}
	if ref != nil {
		detail["effect"] = ref["effect"]
	}
	actor := info.Actor
	s.auditAs(ctx, actor, sv(o.OrgID), "payment.paid", "payment_order", o.ID, detail)
	if o.UserID != nil {
		s.accountNotice(ctx, *o.UserID, "payment.paid")
	}
	if late {
		s.auditSystem(ctx, "payment.late_paid", "payment_order", o.ID, detail)
	}
	if ferr != nil {
		s.auditSystem(ctx, "payment.fulfill_failed", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "error": ferr.Error()})
	}
	return result, nil
}

// errRetry 包住“稍后重试就可能成功”的错误（数据库故障等），不能当成已处理。
type errRetry struct{ error }

func (e errRetry) Unwrap() error { return e.error }

// checkPurchaseRules 在入账时再核对一次限购、首单价和库存：下单后取消再付款、过期后才付款的订单都会绕过下单时的检查。
// 不符合的订单照常记收款，但不自动发放，由管理员决定补单还是退款。
func (s *Server) checkPurchaseRules(ctx context.Context, tx pgx.Tx, o *payOrder) error {
	if o.UserID == nil || o.ItemID == nil {
		return nil // 注销的用户由 fulfillOrder 处理；商品已删除时按下单时的快照发放
	}
	if err := lockUser(ctx, tx, *o.UserID); err != nil {
		return errRetry{err}
	}
	if o.Snap.PerUserLimit > 0 || o.Snap.FirstOrder || o.Kind == kindReset && o.Snap.ResetMaxPer7d > 0 {
		var got, resets int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE item_id::text=$2), count(*) FILTER (WHERE kind='reset_card' AND status<>'refunded' AND fulfilled_at > now() - interval '7 days')
			FROM payment_orders WHERE user_id=$1::uuid AND id<>$3::uuid AND fulfilled_at IS NOT NULL`, *o.UserID, *o.ItemID, o.ID).Scan(&got, &resets); err != nil {
			return errRetry{err}
		}
		switch {
		case o.Snap.PerUserLimit > 0 && got >= o.Snap.PerUserLimit:
			return errGrant(fmt.Sprintf("超过每人限购 %d 次", o.Snap.PerUserLimit))
		case o.Snap.FirstOrder && got > 0:
			return errGrant("首单价只能享受一次，用户已买过该商品")
		case o.Kind == kindReset && o.Snap.ResetMaxPer7d > 0 && resets >= o.Snap.ResetMaxPer7d:
			return errGrant(fmt.Sprintf("超过每 7 天 %d 张重置卡的限制", o.Snap.ResetMaxPer7d))
		}
	}
	if _, err := tx.Exec(ctx, `SELECT 1 FROM price_items WHERE id=$1::uuid FOR UPDATE`, *o.ItemID); err != nil {
		return errRetry{err}
	}
	left, err := stockLeft(ctx, tx, *o.ItemID, o.ID)
	if err != nil {
		return errRetry{err}
	}
	if left <= 0 {
		return errGrant("库存不足")
	}
	return nil
}

// fulfillOrder 在事务里（保存点）发放订单内容；成功写 fulfilled_at / fulfill_ref 并扣库存。
func (s *Server) fulfillOrder(ctx context.Context, tx pgx.Tx, o *payOrder) (map[string]any, error) {
	if o.UserID == nil {
		return nil, errGrant("用户已注销")
	}
	sp, err := tx.Begin(ctx) // 保存点
	if err != nil {
		return nil, err
	}
	defer sp.Rollback(ctx)
	src := grantSrc{Source: "order", OrderID: o.ID, OrderNo: o.OutTradeNo}
	var res map[string]any
	if h, ok := s.orderHandler(o.Kind); ok {
		if err := lockUser(ctx, sp, *o.UserID); err != nil { // 顺序：订单、用户、团队
			return nil, errRetry{err}
		}
		eff, err := h.Apply(ctx, sp, o.frozen())
		var hold OrderHold
		if errors.As(err, &hold) {
			return nil, hold
		}
		if err != nil {
			return nil, errRetry{err}
		}
		ref := map[string]any{}
		if eff != nil {
			for k, v := range eff.Ref {
				ref[k] = v
			}
			ref["effect"], ref["targetId"] = eff.Text, eff.TargetID
		}
		return ref, s.markFulfilled(ctx, sp, o, ref)
	}
	switch o.Kind {
	case kindPlanSub:
		res, err = s.grantPlan(ctx, sp, *o.UserID, o.Snap.PlanID, o.Snap.PlanDays, o.BonusMicro, src)
	case kindCredits:
		res, err = s.grantCredits(ctx, sp, *o.UserID, o.FaceMicro+o.BonusMicro, src)
		if err == nil && o.BonusMicro > 0 {
			res["effect"] = fmt.Sprint(res["effect"]) + "（含赠送 " + s.billingCfg(ctx).Symbol + trimFloat(amtOf(o.BonusMicro)) + "）"
		}
	case kindReset:
		res, err = s.grantReset(ctx, sp, *o.UserID)
		if err == nil {
			_, _ = sp.Exec(ctx, `INSERT INTO audit_logs (actor_id,action,target_type,target_id,detail) VALUES ($1::uuid,'user.reset_limits','user',$2,'{"source":"order"}')`, *o.UserID, *o.UserID)
		}
	default:
		err = errGrant("未知商品类型")
	}
	if err != nil {
		return nil, err
	}
	ref := map[string]any{"effect": res["effect"]}
	for _, k := range []string{"subscriptionId", "endsAt", "planId", "balanceAmount", "limitsResetAt", "amount"} {
		if v, ok := res[k]; ok {
			ref[k] = v
		}
	}
	return ref, s.markFulfilled(ctx, sp, o, ref)
}

// markFulfilled 写发放结果、扣库存并提交保存点。
func (s *Server) markFulfilled(ctx context.Context, sp pgx.Tx, o *payOrder, ref map[string]any) error {
	rb, _ := json.Marshal(ref)
	if _, err := sp.Exec(ctx, `UPDATE payment_orders SET fulfilled_at=now(), fulfill_ref=$2, fail_reason=NULL, review_reason=NULL, review_at=NULL, updated_at=now() WHERE id=$1::uuid`, o.ID, rb); err != nil {
		return errRetry{err}
	}
	if o.ItemID != nil {
		if _, err := sp.Exec(ctx, `UPDATE price_items SET stock=GREATEST(stock-1,0) WHERE id=$1::uuid AND stock IS NOT NULL`, *o.ItemID); err != nil {
			return errRetry{err}
		}
	}
	if err := sp.Commit(ctx); err != nil {
		return errRetry{err}
	}
	return nil
}

// ---------- 主动查单 ----------

var orderSync sync.Map // 订单 id → *sync.Mutex（单飞：同一订单同一时刻只查一次）

// syncOrderOnce 主动查单：网关确认已支付且金额一致则入账。返回网关结果（nil = 未查 / 出错）与错误说明。
func (s *Server) syncOrderOnce(ctx context.Context, orderID, source string) (*payment.QueryResult, string) {
	mu, _ := orderSync.LoadOrStore(orderID, &sync.Mutex{})
	m := mu.(*sync.Mutex)
	if !m.TryLock() {
		return nil, "正在查询中"
	}
	defer m.Unlock()
	defer orderSync.Delete(orderID)
	o, err := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", orderID)
	if err != nil || o.ChannelID == nil {
		return nil, "订单不存在"
	}
	if source == "query" && o.LastQueryAt != nil && time.Since(*o.LastQueryAt) < 5*time.Second {
		return nil, "查询过于频繁"
	}
	_, _ = s.DB.Exec(ctx, `UPDATE payment_orders SET last_query_at=now() WHERE id=$1::uuid`, o.ID)
	ch, err := s.loadPayChan(ctx, *o.ChannelID)
	if err != nil {
		return nil, "支付渠道不存在"
	}
	prov, err := s.payProvider(ch)
	if err != nil {
		return nil, err.Error()
	}
	qctx, cancel := context.WithTimeout(ctx, payHTTPTimeout)
	defer cancel()
	q, err := prov.QueryOrder(qctx, o.OutTradeNo)
	if err != nil {
		s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, source, "", false, "", map[string]string{"error": trunc(err.Error(), 200)}, "query_error")
		return nil, err.Error()
	}
	if !q.Found || !q.Paid {
		if source != "query" { // 用户轮询的“未支付”结果不逐条记事件，避免刷表
			s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, source, "", true, "", q.Raw, "not_paid")
		}
		return q, ""
	}
	if q.AmountCent != o.AmountCents {
		s.payEvent(ctx, dbExec{s}, o.ID, ch.ID, source, "", true, "", q.Raw, "amount_mismatch")
		s.auditSystem(ctx, "payment.amount_mismatch", "payment_order", o.ID, map[string]any{"outTradeNo": o.OutTradeNo, "expectedCents": o.AmountCents, "money": q.Money, "source": source})
		s.flagOrder(ctx, dbExec{s}, o.ID, "网关查到的实付金额与订单不一致："+trunc(q.Money, 20)+" / "+yuan(o.AmountCents))
		return q, "金额与订单不一致"
	}
	if o.Status == "pending" || o.Status == "closed" {
		if _, err := s.applyPaid(ctx, o.ID, paidInfo{TradeNo: q.TradeNo, ApiTradeNo: q.ApiTradeNo, Type: q.Type, AmountCents: q.AmountCent, Source: source, Payload: q.Raw}); err != nil {
			return q, "入账失败"
		}
	}
	return q, ""
}

// stockLeft：商品还能卖几份（库存减去其他人未过期的待支付订单）；不限库存时返回 1。except 是要排除的订单。
func stockLeft(ctx context.Context, q pgxQuerier, itemID, except string) (n int, err error) {
	err = q.QueryRow(ctx, `SELECT CASE WHEN i.stock IS NULL THEN 1 ELSE i.stock - (SELECT count(*) FROM payment_orders o
		WHERE o.item_id=i.id AND o.status='pending' AND o.expires_at > now() AND o.id::text<>$2) END::int FROM price_items i WHERE i.id::text=$1`, itemID, except).Scan(&n)
	return
}

// ---------- 小工具 ----------

type pgconnTag interface{ RowsAffected() int64 }

// dbExec / txExec 把连接池与事务包装成 payEvent 需要的 Exec。
type dbExec struct{ s *Server }

func (d dbExec) Exec(ctx context.Context, sql string, args ...any) (pgconnTag, error) {
	return d.s.DB.Exec(ctx, sql, args...)
}

type txExec struct{ tx pgx.Tx }

func (t txExec) Exec(ctx context.Context, sql string, args ...any) (pgconnTag, error) {
	return t.tx.Exec(ctx, sql, args...)
}

// auditAs 写审计（后台任务 / 回调：actor 为空 = 系统）。
func (s *Server) auditAs(ctx context.Context, actor, orgID, action, tType, tID string, detail any) {
	d, _ := json.Marshal(detail)
	if detail == nil {
		d = []byte("{}")
	}
	_, _ = s.DB.Exec(ctx, `INSERT INTO audit_logs (actor_id,action,target_type,target_id,detail,org_id) VALUES ($1::uuid,$2,$3,$4,$5,$6::uuid)`,
		nullIfEmpty(actor), action, tType, tID, d, nullIfEmpty(orgID))
}
