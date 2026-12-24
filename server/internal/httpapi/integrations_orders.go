package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/mailer"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 外部订单的发货、退款、补查与人工处理。
//
//   - 每笔外部订单在 integration_orders 里只有一行；锁住对接行后先查有没有这一行，再在同一事务里写入并发放。
//   - 对不上配置的付款记为 pending_review，回复网关“已收到”，由管理员核对后发放或关闭。
//   - Stripe / Lemon Squeezy / Paddle / 码支付 不会把回复转给买家，兑换码要用邮件发给买家；发不了邮件时留在后台由管理员转交。

type extOrder struct {
	ID, IntegrationID, ExtID, PayRef, State, Review, SKU, ProductID, Currency, Email, Effect, Source string
	Qty, Total, Refunded                                                                             int64
	PaidMicro                                                                                        *int64
	UserID, BatchID, SubID                                                                           *string
	CodesEnc                                                                                         []byte
	MailedAt, FulfilledAt                                                                            *time.Time
	CreatedAt                                                                                        time.Time
	Kind, IntegrationName                                                                            string
}

const extOrderCols = `o.id::text, o.integration_id::text, o.external_order_id, o.payment_ref, o.state, o.review_reason, o.sku, o.product_id, o.currency, o.email, o.effect, o.source,
	o.quantity::bigint, o.total_minor, o.refunded_minor, o.paid_micro, o.user_id::text, o.batch_id::text, o.subscription_id::text, o.codes_enc, o.mailed_at, o.fulfilled_at, o.created_at, i.kind, i.name`

const extOrderFrom = ` FROM integration_orders o JOIN payment_integrations i ON i.id=o.integration_id `

func scanExtOrder(row pgx.Row) (*extOrder, error) {
	var o extOrder
	err := row.Scan(&o.ID, &o.IntegrationID, &o.ExtID, &o.PayRef, &o.State, &o.Review, &o.SKU, &o.ProductID, &o.Currency, &o.Email, &o.Effect, &o.Source,
		&o.Qty, &o.Total, &o.Refunded, &o.PaidMicro, &o.UserID, &o.BatchID, &o.SubID, &o.CodesEnc, &o.MailedAt, &o.FulfilledAt, &o.CreatedAt, &o.Kind, &o.IntegrationName)
	return &o, err
}

func (o *extOrder) json() map[string]any {
	d, ok := minorDigits(o.Kind, o.Currency)
	if !ok {
		d = 2
	}
	return map[string]any{"id": o.ID, "integrationId": o.IntegrationID, "integrationName": o.IntegrationName, "kind": o.Kind, "externalOrderId": o.ExtID, "paymentRef": o.PayRef,
		"state": o.State, "reviewReason": o.Review, "sku": o.SKU, "productId": o.ProductID, "quantity": o.Qty, "currency": o.Currency,
		"total": minorText(o.Total, d), "refunded": minorText(o.Refunded, d), "email": o.Email, "userId": o.UserID, "hasCodes": len(o.CodesEnc) > 0,
		"effect": o.Effect, "source": o.Source, "mailedAt": o.MailedAt, "fulfilledAt": o.FulfilledAt, "createdAt": o.CreatedAt}
}

func (s *Server) extCodes(o *extOrder) []string {
	if len(o.CodesEnc) == 0 {
		return nil
	}
	plain, err := s.Vault.Open(o.CodesEnc)
	if err != nil || plain == "" {
		return nil
	}
	return strings.Split(plain, "\n")
}

type extResult struct {
	Order     *extOrder // 忽略的事件为 nil
	Status    string    // fulfilled | duplicate | pending_review | refunded | review | ignored
	Message   string
	delivered bool
}

// reply：发卡平台 / 自定义回调要靠回复拿到兑换码；支付网关只需要知道已收到。
func (s *Server) extReply(row *integrationRow, res *extResult) map[string]any {
	o := res.Order
	m := map[string]any{"ok": true, "fulfilled": o != nil && o.State == "fulfilled" && (res.Status == "fulfilled" || res.Status == "duplicate")}
	if res.Message != "" {
		m["message"] = res.Message
	}
	if o == nil || strictKinds[row.Kind] {
		return m
	}
	m["externalOrderId"], m["sku"] = o.ExtID, o.SKU
	if o.State == "pending_review" {
		m["pendingReview"], m["message"] = true, "已收到，等待管理员核对："+o.Review
	}
	if m["fulfilled"] == true {
		if codes := s.extCodes(o); len(codes) > 0 {
			m["mode"], m["codes"], m["cardText"] = "issue_code", codes, strings.Join(codes, "\n")
		} else {
			m["mode"], m["email"], m["effect"] = "credit_user", o.Email, o.Effect
		}
	}
	return m
}

type extExec interface {
	Exec(context.Context, string, ...any) (pgconnTag, error)
}

const extPayloadMax = 64 << 10

// logExt 写一条回调日志，并更新对接的最近状态。日志里不放兑换码。
func (s *Server) logExt(ctx context.Context, q extExec, row *integrationRow, extID, typ, status string, verified bool, ip string, payload []byte, result string) error {
	if len(payload) > extPayloadMax {
		payload = []byte(`{"truncated":true}`)
	}
	if len(payload) == 0 || !json.Valid(payload) {
		payload = []byte(`{}`)
	}
	if _, err := q.Exec(ctx, `INSERT INTO integration_events (integration_id, external_order_id, event_type, status, verified, remote_ip, payload, result) VALUES ($1::uuid,$2,$3,$4,$5,$6,$7::jsonb,$8)`,
		row.ID, trunc(extID, 200), trunc(typ, 80), status, verified, ip, string(jsonbSafe(payload)), trunc(result, 300)); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `UPDATE payment_integrations SET last_event_at=now(), last_status=$2 WHERE id=$1::uuid`, row.ID, status)
	return err
}

// handleIntegrationWebhook：
// POST /api/v1/webhooks/card-platform/{id}，POST / GET /api/v1/webhooks/payment/{provider}/{id}
// 回复只在事务提交之后发出；需要网关重试时回复 5xx。
func (s *Server) handleIntegrationWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "integration.not_found", "无效的回调入口")
		return
	}
	row, err := scanIntegration(s.DB.QueryRow(ctx, `SELECT `+integrationCols+` FROM payment_integrations WHERE id=$1::uuid`, id).Scan)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err != nil || !row.Enabled {
		writeErr(w, http.StatusNotFound, "integration.disabled", "对接未启用或不存在")
		return
	}
	prov := chi.URLParam(r, "provider")
	if prov != "" && prov != row.Kind || prov == "" && row.Category != "card_platform" {
		writeErr(w, http.StatusNotFound, "integration.mismatch", "回调通道类型不匹配")
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20+1))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "webhook.read_failed", "读取请求失败")
		return
	}
	if len(body) > 1<<20 {
		writeErr(w, http.StatusRequestEntityTooLarge, "webhook.too_large", "请求内容过大")
		return
	}
	if why := verifyExtSignature(row.Kind, s.extSignSecret(row), row.cfg().AllowPlainSecret, r, body, time.Now()); why != "" {
		// 没通过验签的内容不保存，只记原因；日志有频率上限，但不影响后面正常的回调
		if ok, _ := s.limiter.allow("exthook:"+row.ID, 5); ok {
			_ = s.logExt(ctx, dbExec{s}, row, "", "webhook", "rejected", false, clientIP(r), nil, "签名校验失败："+why)
		}
		writeErr(w, http.StatusUnauthorized, "webhook.signature_invalid", "签名校验失败")
		return
	}
	payload := body
	if row.Kind == "codepay" { // 签名只覆盖这几个 URL 参数，请求体与其它参数一律不看
		q := r.URL.Query()
		payload, _ = json.Marshal(map[string]string{"payId": q.Get("payId"), "param": q.Get("param"), "type": q.Get("type"), "price": q.Get("price"), "reallyPrice": q.Get("reallyPrice")})
	}
	ev, err := parseExtEvent(row.Kind, r, body)
	if err != nil {
		_ = s.logExt(ctx, dbExec{s}, row, "", "webhook", "failed", true, clientIP(r), payload, err.Error())
		writeErr(w, http.StatusBadRequest, "webhook.invalid", err.Error())
		return
	}
	res, err := s.processExt(ctx, row, ev, "webhook", clientIP(r), payload)
	if err != nil {
		log.Printf("外部订单处理失败（%s %s）：%v", row.Kind, ev.Type, err)
		_ = s.logExt(ctx, dbExec{s}, row, ev.ExtID, ev.Type, "failed", true, clientIP(r), payload, "处理失败，等待网关重发")
		writeErr(w, http.StatusInternalServerError, "webhook.fulfill_failed", "处理失败，请稍后重试")
		return
	}
	if row.Kind == "codepay" { // V免签 只认这个词，多一个字符都算失败
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = io.WriteString(w, "success")
		return
	}
	writeJSON(w, http.StatusOK, s.extReply(row, res))
}

// extSignSecret：验签密钥。Stripe / Lemon Squeezy / Paddle 的“密钥”是 API 密钥，不能拿来验签。
func (s *Server) extSignSecret(row *integrationRow) string {
	v := ""
	if len(row.WebhookSecret) > 0 {
		v, _ = s.Vault.Open(row.WebhookSecret)
	}
	if v == "" && !apiKinds[row.Kind] && len(row.SecretEnc) > 0 {
		v, _ = s.Vault.Open(row.SecretEnc)
	}
	return v
}

func extAppend(old, add string) string {
	if add == "" || strings.Contains(old, add) {
		return old
	}
	if old == "" {
		return trunc(add, 600)
	}
	return trunc(old+"；"+add, 600)
}

// processExt 处理一个已验签（或从网关 API 查到）的事件。返回错误 = 没有写入任何内容，应当重试。
func (s *Server) processExt(ctx context.Context, row *integrationRow, ev *extEvent, source, ip string, payload []byte) (*extResult, error) {
	if ev.Action == "ignore" {
		_, err := s.DB.Exec(ctx, `UPDATE payment_integrations SET last_event_at=now(), last_status='ignored' WHERE id=$1::uuid`, row.ID)
		return &extResult{Status: "ignored", Message: "忽略事件：" + strings.TrimSpace(ev.Type+" "+ev.Message)}, err
	}
	if ev.NeedLines {
		if key := s.extAPIKey(row); key != "" {
			var x stripeSession
			switch err := s.extGet(ctx, "stripe", key, "/v1/checkout/sessions/"+url.PathEscape(ev.ExtID)+"?expand[]=line_items", &x); {
			case errors.Is(err, errExtAuth):
				if ev.Hold == "" && len(ev.Lines[0].ProductIDs) == 0 {
					ev.Hold = "Stripe API 密钥无效或权限不足，查不到买了什么"
				}
			case err != nil:
				return nil, fmt.Errorf("查询 Stripe 订单：%w", err)
			case x.ID != ev.ExtID:
				return nil, errors.New("Stripe 返回了另一个会话")
			default:
				typ := ev.Type
				if ev = x.event(); ev.Action == "ignore" {
					return &extResult{Status: "ignored", Message: ev.Message}, nil
				}
				ev.Type = typ
			}
		}
	}
	// Paddle 的通知里没有买家邮箱，不查的话兑换码每次都要管理员转交。网关只等 5 秒，所以这里最多查 3 秒；暂时失败就让它重发
	if row.Kind == "paddle" && ev.Action == "paid" && source == "webhook" && !row.cfg().TestMode {
		if key := s.extAPIKey(row); key != "" {
			var x struct {
				Data paddleTxn `json:"data"`
			}
			qctx, cancel := context.WithTimeout(ctx, 3*time.Second)
			err := s.extGet(qctx, "paddle", key, "/transactions/"+url.PathEscape(ev.ExtID)+"?include=customer", &x)
			cancel()
			switch {
			case err == nil && x.Data.ID == ev.ExtID && x.Data.Customer != nil:
				ev.Email = strings.ToLower(strings.TrimSpace(x.Data.Customer.Email))
			case err != nil && !errors.Is(err, errExtAuth): // 密钥无效时照常发放，之后由管理员转交
				return nil, fmt.Errorf("查询 Paddle 买家邮箱：%w", err)
			}
		}
	}
	bcfg := s.billingCfg(ctx)
	gctx := withBillingCfg(ctx, bcfg)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	// 同一对接的事件排队处理：付款、退款可能同时或倒序到达
	var one int
	if err := tx.QueryRow(ctx, `SELECT 1 FROM payment_integrations WHERE id=$1::uuid FOR NO KEY UPDATE`, row.ID).Scan(&one); err != nil {
		return nil, err
	}
	var res *extResult
	if ev.Action == "paid" {
		res, err = s.extPaid(gctx, tx, row, ev, source, bcfg)
	} else {
		res, err = s.extRefundOrReview(gctx, tx, row, ev)
	}
	if err != nil {
		return nil, err
	}
	extID := ev.ExtID
	if res.Order != nil {
		extID = res.Order.ExtID
	}
	if source == "webhook" || res.Status != "duplicate" {
		if err := s.logExt(ctx, txExec{tx}, row, extID, ev.Type, res.Status, true, ip, payload, res.Message); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	if res.delivered {
		s.auditSystem(ctx, "integration.fulfill", "integration_order", res.Order.ID, map[string]any{"kind": row.Kind, "externalOrderId": res.Order.ExtID, "sku": res.Order.SKU, "quantity": res.Order.Qty})
		s.mailExtCodesAsync(res.Order)
	}
	return res, nil
}

func (s *Server) loadExtOrder(ctx context.Context, q pgxQuerier, where string, args ...any) (*extOrder, error) {
	return scanExtOrder(q.QueryRow(ctx, `SELECT `+extOrderCols+extOrderFrom+`WHERE `+where, args...))
}

func (s *Server) extPaid(ctx context.Context, tx pgx.Tx, row *integrationRow, ev *extEvent, source string, bcfg billingCfg) (*extResult, error) {
	if apiKinds[row.Kind] { // 同一个网关订单只发一次，即使建了两个指向同一账号的对接
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "extorder:"+row.Kind+":"+ev.ExtID); err != nil {
			return nil, err
		}
	}
	o, err := s.loadExtOrder(ctx, tx, `(o.integration_id=$1::uuid AND (o.external_order_id=$2 OR $3<>'' AND o.payment_ref=$3 OR $4<>'' AND o.dedup_key=$4)
		OR $5 AND i.kind=$6 AND o.external_order_id=$2) ORDER BY (o.integration_id=$1::uuid) DESC, (o.external_order_id=$2) DESC LIMIT 1 FOR UPDATE OF o`,
		row.ID, ev.ExtID, ev.PayRef, ev.DedupKey, apiKinds[row.Kind], row.Kind)
	if err == nil {
		return &extResult{Order: o, Status: "duplicate", Message: "这笔订单已经处理过"}, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	sku, qty, hold := matchExt(row, ev)
	if test := row.cfg().TestMode; hold == "" && ev.Test != nil && *ev.Test != test {
		hold = "这是测试付款，没有真实收款"
		if test {
			hold = "这是正式付款，而这个对接设置为只接收测试付款"
		}
	}
	var refunded int64
	var whole bool
	if err := tx.QueryRow(ctx, extRefundSum, row.ID, ev.ExtID, ev.PayRef).Scan(&refunded, &whole); err != nil {
		return nil, err
	}
	if refunded > 0 || whole {
		hold = extAppend("付款通知到达前已经收到退款", hold)
	}
	skuName, prod := "", ""
	if len(ev.Lines) > 0 {
		prod = strings.Join(ev.Lines[0].ProductIDs, " / ")
	}
	var paid *int64
	if sku != nil {
		skuName = sku.SKU
		paid = extPaidMicro(row, sku, ev, qty, bcfg)
	}
	var id string
	if err := tx.QueryRow(ctx, `INSERT INTO integration_orders (integration_id, external_order_id, payment_ref, dedup_key, state, review_reason, sku, product_id, quantity, currency, total_minor, refunded_minor, paid_micro, email, source)
		VALUES ($1::uuid,$2,$3,$4,'pending_review',$5,$6,$7,$8,$9,$10,$11,$12,$13,$14) RETURNING id::text`,
		row.ID, ev.ExtID, ev.PayRef, ev.DedupKey, trunc(hold, 600), skuName, trunc(prod, 200), min(qty, 1<<30), trunc(ev.Currency, 10), ev.Total, refunded, paid, trunc(ev.Email, 254), source).Scan(&id); err != nil {
		return nil, err
	}
	if o, err = s.loadExtOrder(ctx, tx, `o.id=$1::uuid`, id); err != nil {
		return nil, err
	}
	res := &extResult{Order: o, Status: "pending_review", Message: hold}
	if hold == "" {
		mode := row.FulfillMode
		if !strictKinds[row.Kind] && (ev.Mode == "issue_code" || ev.Mode == "credit_user") {
			mode = ev.Mode
		}
		if hold, err = s.deliverExt(ctx, tx, row, o, sku, mode); err != nil {
			return nil, err
		}
		if hold == "" {
			res.Status, res.Message, res.delivered = "fulfilled", "履约成功", true
		} else if _, err := tx.Exec(ctx, `UPDATE integration_orders SET review_reason=$2 WHERE id=$1::uuid`, id, hold); err != nil {
			return nil, err
		} else {
			res.Message = hold
		}
		if res.Order, err = s.loadExtOrder(ctx, tx, `o.id=$1::uuid`, id); err != nil {
			return nil, err
		}
	}
	return res, nil
}

// extPaidMicro 把实付折算成平台币种，用于收益统计。算不出来时返回空，不用外币数字冒充。
func extPaidMicro(row *integrationRow, sku *integrationSKUMap, ev *extEvent, qty int64, cfg billingCfg) *int64 {
	cur := cmpOr(ev.Currency, sku.currency(row.Kind))
	d, ok := minorDigits(row.Kind, cur)
	unit := int64(1_000_000)
	for i := 0; i < d; i++ {
		unit /= 10
	}
	var v int64
	switch {
	case ok && ev.Total > 0 && ev.Total < 1<<40 && (cur == cfg.Currency || cur == "" && !strictKinds[row.Kind]):
		v = ev.Total * unit
	case ok && ev.Total > 0 && ev.Total < 1<<40 && cur == "USD" && cfg.UsdRate > 0:
		v = int64(float64(ev.Total*unit)*cfg.UsdRate + 0.5)
	case sku.PaidAmount > 0:
		v = microOf(sku.PaidAmount) * qty
	default:
		return nil
	}
	return &v
}

// deliverExt 在事务里发放一笔订单。hold 非空 = 配置有问题，没有发放，应转人工。
func (s *Server) deliverExt(ctx context.Context, tx pgx.Tx, row *integrationRow, o *extOrder, sku *integrationSKUMap, mode string) (hold string, err error) {
	if o.Qty < 1 || o.Qty > extMaxQuantity {
		return fmt.Sprintf("数量 %d 超过上限 %d", o.Qty, extMaxQuantity), nil
	}
	var planID *string
	if sku.Kind == "plan" {
		var pid string
		if err := tx.QueryRow(ctx, `SELECT id::text FROM plans WHERE audience='personal' AND (id::text=$1 OR slug=$1) LIMIT 1`, sku.PlanID).Scan(&pid); errors.Is(err, pgx.ErrNoRows) {
			return "映射的套餐不存在：" + trunc(sku.PlanID, 60), nil
		} else if err != nil {
			return "", err
		}
		planID = &pid
	}
	uid := ""
	if mode == "credit_user" && o.Email != "" && !(sku.Kind == "reset" && o.Qty > 1) { // 多张重置卡直接生效只算一次，改发兑换码
		if err := tx.QueryRow(ctx, `SELECT id::text FROM users WHERE lower(email)=$1`, strings.ToLower(o.Email)).Scan(&uid); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return "", err
		}
	}
	n, amount, days, used := o.Qty, microOf(sku.Amount), sku.PlanDays, 0
	name := fmt.Sprintf("[%s] %s (%s)", row.Name, sku.SKU, o.ExtID)
	var paid *int64
	if o.PaidMicro != nil && sku.Kind != "reset" {
		v := *o.PaidMicro / n
		paid = &v
	}
	if uid != "" { // 直充：记成一张已兑换的码，收益统计才能算到这笔钱
		n, amount, days, used = 1, amount*o.Qty, days*int(o.Qty), 1
		name = fmt.Sprintf("[直充·%s] %s", row.Name, o.ExtID)
		if paid != nil {
			paid = o.PaidMicro
		}
	}
	switch sku.Kind {
	case "credits":
		days = 0
	case "plan":
		amount = 0
	case "reset":
		amount, days = 0, 0
	default:
		return "商品类型不正确", nil
	}
	var batchID string
	if err := tx.QueryRow(ctx, `INSERT INTO redeem_batches (name, type, credits, amount_micro, paid_micro, plan_id, plan_days, max_uses, reset_max_per_7d)
		VALUES ($1,$2,0,$3,$4,$5::uuid,$6,1,0) RETURNING id::text`, trunc(name, 80), sku.Kind, amount, paid, planID, days).Scan(&batchID); err != nil {
		return "", fmt.Errorf("创建卡密批次失败：%w", err)
	}
	var codes []string
	var codeID string
	for tries := 0; int64(len(codes)) < n; tries++ {
		if tries > int(n)+20 {
			return "", errors.New("生成卡密失败")
		}
		code := genCode("EXT")
		err := tx.QueryRow(ctx, `INSERT INTO redeem_codes (batch_id, code_hash, code_prefix, used_count) VALUES ($1::uuid,$2,$3,$4) ON CONFLICT DO NOTHING RETURNING id::text`,
			batchID, hashCode(code), code[:min(len(code), 8)], used).Scan(&codeID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("生成卡密失败：%w", err)
		}
		codes = append(codes, code)
	}
	if uid == "" {
		review := ""
		if strictKinds[row.Kind] && o.Email == "" {
			review = "网关没有给出买家邮箱，兑换码还没有交给买家，请查看兑换码并转交"
		}
		_, err := tx.Exec(ctx, `UPDATE integration_orders SET state='fulfilled', review_reason=$2, batch_id=$3::uuid, codes_enc=$4, effect=$5, sku=$6, quantity=$7, fulfilled_at=now(), updated_at=now() WHERE id=$1::uuid`,
			o.ID, review, batchID, s.Vault.Seal(strings.Join(codes, "\n")), fmt.Sprintf("已签发 %d 张兑换码", len(codes)), sku.SKU, o.Qty)
		return "", err
	}
	if err := lockUser(ctx, tx, uid); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO redemptions (code_id, user_id) VALUES ($1::uuid,$2::uuid)`, codeID, uid); err != nil {
		return "", err
	}
	src := grantSrc{Source: "integration", OrderNo: o.ExtID, BatchID: batchID, CodeID: codeID}
	var eff map[string]any
	switch sku.Kind {
	case "plan":
		eff, err = s.grantPlan(ctx, tx, uid, *planID, days, 0, src)
	case "credits":
		eff, err = s.grantCredits(ctx, tx, uid, amount, src)
	default:
		eff, err = s.grantReset(ctx, tx, uid)
	}
	if err != nil {
		return "", err
	}
	sub, _ := eff["subscriptionId"].(string)
	text, _ := eff["effect"].(string)
	_, err = tx.Exec(ctx, `UPDATE integration_orders SET state='fulfilled', review_reason='', batch_id=$2::uuid, subscription_id=$3::uuid, user_id=$4::uuid, effect=$5, sku=$6, quantity=$7, fulfilled_at=now(), updated_at=now() WHERE id=$1::uuid`,
		o.ID, batchID, nullIfEmpty(sub), uid, text, sku.SKU, o.Qty)
	return "", err
}

// ---------- 退款与争议 ----------

const extRefundSum = `SELECT COALESCE(sum(amount_minor),0)::bigint, COALESCE(bool_or(whole),false) FROM integration_refunds
	WHERE integration_id=$1::uuid AND ($2<>'' AND external_order_id=$2 OR $3<>'' AND payment_ref=$3)`

func (s *Server) extRefundOrReview(ctx context.Context, tx pgx.Tx, row *integrationRow, ev *extEvent) (*extResult, error) {
	if ev.Action == "refund" {
		if _, err := tx.Exec(ctx, `INSERT INTO integration_refunds (integration_id, external_order_id, payment_ref, ref, amount_minor, whole) VALUES ($1::uuid,$2,$3,$4,$5,$6)
			ON CONFLICT (integration_id, external_order_id, payment_ref, ref) DO UPDATE SET amount_minor=GREATEST(integration_refunds.amount_minor, EXCLUDED.amount_minor),
			whole=integration_refunds.whole OR EXCLUDED.whole, updated_at=now()`, row.ID, ev.ExtID, ev.PayRef, ev.Ref, max(0, ev.RefundMinor), ev.RefundWhole); err != nil {
			return nil, err
		}
	}
	o, err := s.loadExtOrder(ctx, tx, `o.integration_id=$1::uuid AND ($2<>'' AND o.external_order_id=$2 OR $3<>'' AND o.payment_ref=$3) LIMIT 1 FOR UPDATE OF o`, row.ID, ev.ExtID, ev.PayRef)
	if errors.Is(err, pgx.ErrNoRows) {
		return &extResult{Status: "review", Message: cmpOr(ev.Message, "收到退款") + "（还没有对应的订单，先记下）"}, nil
	}
	if err != nil {
		return nil, err
	}
	review, status, cum, state := extAppend(o.Review, ev.Message), "review", o.Refunded, o.State
	if ev.Action == "refund" {
		status = "refunded"
		var whole bool
		if err := tx.QueryRow(ctx, extRefundSum, row.ID, o.ExtID, o.PayRef).Scan(&cum, &whole); err != nil {
			return nil, err
		}
		if whole && o.Total > 0 || o.Total > 0 && cum > o.Total {
			cum = o.Total
		}
		full := whole || o.Total > 0 && cum >= o.Total
		switch {
		case ev.Currency != "" && o.Currency != "" && ev.Currency != o.Currency:
			review, cum = extAppend(review, "退款币种与订单不同，请人工核对"), o.Refunded
		case o.State == "pending_review":
			if full {
				state, review = "refunded", "" // 没有发放过，钱也退完了
			}
		case o.State == "fulfilled" && (cum > o.Refunded || full):
			msg, err := s.reclaimExt(ctx, tx, o, cum, full)
			if err != nil {
				return nil, err
			}
			if review = extAppend(review, msg); full {
				state = "refunded"
			}
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE integration_orders SET state=$2, review_reason=$3, refunded_minor=$4, updated_at=now() WHERE id=$1::uuid`, o.ID, state, review, cum); err != nil {
		return nil, err
	}
	if o, err = s.loadExtOrder(ctx, tx, `o.id=$1::uuid`, o.ID); err != nil {
		return nil, err
	}
	return &extResult{Order: o, Status: status, Message: cmpOr(ev.Message, cmpOr(review, "已按退款收回"))}, nil
}

// reclaimExt 按累计退款 cum（full = 全部）收回这一单发放的内容，返回需要人工处理的说明。
func (s *Server) reclaimExt(ctx context.Context, tx pgx.Tx, o *extOrder, cum int64, full bool) (string, error) {
	if o.BatchID == nil {
		return "已退款；这笔订单是升级前发放的，请手动收回", nil
	}
	if !full && o.Total <= 0 {
		return "收到部分退款，但不知道订单总额，请手动处理", nil
	}
	total := max(1, o.Total)
	if full {
		cum = total
	}
	msg, left := "", int64(1) // left：仍然有效的份数，收益按它分摊
	if o.UserID == nil {
		left = o.Qty
		want := mulDiv(o.Qty, cum, total, false)
		if !full && mulDiv(want, total, max(1, o.Qty), false) != cum {
			msg = "部分退款不是整张兑换码的金额，请核对"
		}
		rows, err := tx.Query(ctx, `SELECT id::text, used_count, disabled FROM redeem_codes WHERE batch_id=$1::uuid ORDER BY id FOR UPDATE`, *o.BatchID)
		if err != nil {
			return "", err
		}
		var free []string
		var used, off int64
		for rows.Next() {
			var id string
			var n int
			var dis bool
			if err := rows.Scan(&id, &n, &dis); err != nil {
				rows.Close()
				return "", err
			}
			switch {
			case n > 0:
				used++
			case dis:
				off++
			default:
				free = append(free, id)
			}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return "", err
		}
		need := max(0, want-off)
		k := min(need, int64(len(free)))
		if k > 0 {
			if _, err := tx.Exec(ctx, `UPDATE redeem_codes SET disabled=true WHERE id=ANY($1::uuid[])`, free[:k]); err != nil {
				return "", err
			}
		}
		left = max(0, o.Qty-off-k)
		if need > k {
			msg = extAppend(msg, fmt.Sprintf("已退款，但有 %d 张兑换码已经被兑换，无法作废，请核对兑换的账号", need-k))
		}
	} else {
		if err := lockUser(ctx, tx, *o.UserID); err != nil {
			return "", err
		}
		var granted, back, bal int64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(delta_micro) FILTER (WHERE delta_micro>0),0)::bigint, COALESCE(-sum(delta_micro) FILTER (WHERE delta_micro<0 AND reason='refund'),0)::bigint,
			COALESCE((SELECT balance_micro FROM credit_accounts WHERE user_id=$2::uuid),0)::bigint FROM credit_ledger WHERE batch_id=$1::uuid AND user_id=$2::uuid`, *o.BatchID, *o.UserID).Scan(&granted, &back, &bal); err != nil {
			return "", err
		}
		take, short := reclaimFor(granted, back, bal, total, 0, cum)
		if take > 0 {
			if _, err := s.adjustBalanceRef(ctx, tx, *o.UserID, -take, "refund", "code", o.ExtID, *o.BatchID, ""); err != nil {
				return "", err
			}
		}
		if short > 0 {
			msg = fmt.Sprintf("已退款，但用户已用掉其中 %.2f 额度，收不回来", amtOf(short))
		}
		switch {
		case o.SubID != nil && full:
			if _, err := endPlanSubs(ctx, tx, *o.UserID, "id", *o.SubID); err != nil {
				return "", err
			}
		case o.SubID != nil:
			msg = extAppend(msg, "部分退款没有改动套餐；如需结束套餐请选择“收回”")
		case granted == 0 && full:
			msg = extAppend(msg, "已退款；重置卡已经生效，无法收回")
		}
	}
	if o.PaidMicro != nil {
		rest := *o.PaidMicro - mulDiv(*o.PaidMicro, cum, total, true)
		if _, err := tx.Exec(ctx, `UPDATE redeem_batches SET paid_micro=$2 WHERE id=$1::uuid AND type<>'reset'`, *o.BatchID, rest/max(1, left)); err != nil {
			return "", err
		}
	}
	return msg, nil
}

// ---------- 把兑换码发给买家 ----------

func (s *Server) mailExtCodesAsync(o *extOrder) {
	if o.Email == "" || len(o.CodesEnc) == 0 || !strictKinds[o.Kind] {
		return
	}
	s.syncWG.Add(1)
	go func() {
		defer s.syncWG.Done()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		_ = s.mailExtCodes(ctx, o)
	}()
}

// mailExtCodes 发一次；失败由每分钟的后台任务再试，共 3 次，之后标记给管理员。
func (s *Server) mailExtCodes(ctx context.Context, o *extOrder) error {
	cfg, _, ok := s.emailCfg(ctx)
	err := error(errMailDisabled)
	if ok {
		err = s.sendMailNow(ctx, cfg, extCodeMail(s.brandName(ctx), s.payBaseURL(ctx, nil), o.Email, s.extCodes(o)))
	}
	if err == nil {
		_, err = s.DB.Exec(ctx, `UPDATE integration_orders SET mailed_at=now(), review_reason=CASE WHEN review_reason LIKE '兑换码没有发给买家%' THEN '' ELSE review_reason END, updated_at=now() WHERE id=$1::uuid`, o.ID)
		return err
	}
	log.Printf("外部订单的兑换码邮件发送失败（%s）：%v", maskEmail(o.Email), err)
	why := "兑换码没有发给买家：邮件服务没有配置好，请查看兑换码并转交"
	if ok {
		why = "兑换码没有发给买家：邮件发送失败，请查看兑换码并转交"
	}
	_, _ = s.DB.Exec(ctx, `UPDATE integration_orders SET mail_tries=mail_tries+1, review_reason=CASE WHEN review_reason='' AND (mail_tries>=2 OR $3) THEN $2 ELSE review_reason END, updated_at=now() WHERE id=$1::uuid`, o.ID, why, !ok)
	return err
}

func extCodeMail(brand, base, to string, codes []string) mailer.Message {
	list := strings.Join(codes, "\n")
	text := "你购买的兑换码 / Your redeem code(s):\n\n" + list + "\n\n登录后在“兑换”里输入即可使用，每张只能用一次。\nSign in and enter the code under Redeem. Each code works once.\n"
	body := `<p>你购买的兑换码：<br>Your redeem code(s):</p><p style="font-family:monospace;font-size:16px;font-weight:600;margin:12px 0">` + strings.ReplaceAll(htmlEsc(list), "\n", "<br>") +
		`</p><p>登录后在“兑换”里输入即可使用，每张只能用一次。<br>Sign in and enter the code under Redeem. Each code works once.</p>`
	if base != "" {
		text += base + "\n"
		body += `<p><a href="` + htmlEsc(base) + `" style="color:#c96442">` + htmlEsc(base) + `</a></p>`
	}
	return mailer.Message{To: to, Subject: brand + " 兑换码 / Redeem code", Text: text + "\n— " + brand, HTML: mailHTML(brand, "兑换码 / Redeem code", body)}
}

// ---------- 网关 API（查明细、补查、检查配置；只读，不会扣款或退款）----------

// apiKinds：可以用 API 密钥查询的网关。地址固定，不接受后台填写。
var apiKinds = map[string]bool{"stripe": true, "lemonsqueezy": true, "paddle": true}

var extAPIBase = map[string]string{"stripe": "https://api.stripe.com", "lemonsqueezy": "https://api.lemonsqueezy.com", "paddle": "https://api.paddle.com"}

var errExtAuth = errors.New("API 密钥无效或权限不足")

func (s *Server) extAPIKey(row *integrationRow) string {
	if !apiKinds[row.Kind] || len(row.SecretEnc) == 0 {
		return ""
	}
	k, _ := s.Vault.Open(row.SecretEnc)
	return k
}

func (s *Server) extGet(ctx context.Context, kind, key, path string, v any) error {
	return s.extGetIn(ctx, 7*time.Second, kind, key, path, v) // Stripe 的结账页最多等回调 10 秒
}

func (s *Server) extGetIn(ctx context.Context, timeout time.Duration, kind, key, path string, v any) error {
	base := extAPIBase[kind]
	if b := s.extAPI[kind]; b != "" { // 只在测试里设置
		base = b
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	switch kind {
	case "lemonsqueezy":
		req.Header.Set("Accept", "application/vnd.api+json")
	case "paddle":
		req.Header.Set("Paddle-Version", "1")
	}
	c := netguard.Client(timeout, s.AllowPrivateNet)
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse } // 请求头里有密钥，不跟随跳转
	resp, err := c.Do(req)
	if err != nil {
		return errors.New("连接网关失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return errExtAuth
	}
	if resp.StatusCode != 200 {
		return fmt.Errorf("网关返回状态码 %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return errors.New("读取网关回复失败")
	}
	if json.Unmarshal(b, v) != nil {
		return errors.New("网关回复的格式不正确")
	}
	return nil
}

// extPullPages：一次补查最多翻多少页。每页 Stripe、Lemon Squeezy 100 笔，Paddle 30 笔。
const (
	extPullPages   = 200
	extPageTimeout = 20 * time.Second
)

// extRecent 从新到旧逐页列出 since 之后的已付款订单与退款，每页交给 fn 处理。翻页方式按各家文档：
// Stripe 用 has_more + starting_after，Paddle 用 has_more + after，Lemon Squeezy 用 page[number] + meta.page.lastPage。
// 返回 capped=true 表示翻到上限还没有翻完。
func (s *Server) extRecent(ctx context.Context, row *integrationRow, key string, since time.Time, size, pages int, fn func([]*extEvent) error) (capped bool, err error) {
	cursor := ""
	for page := 1; page <= pages; page++ {
		evs, next, err := s.extPage(ctx, row, key, since, size, page, cursor)
		if err != nil {
			return false, err
		}
		for _, ev := range evs {
			if ev.Type == "" {
				ev.Type = "pull"
			}
		}
		if err := fn(evs); err != nil {
			return false, err
		}
		if next == "" {
			return false, nil
		}
		if next == cursor {
			return false, errors.New("网关返回的翻页位置没有变化")
		}
		cursor = next
	}
	return true, nil
}

// extPage 读一页。next 是下一页的位置，空 = 已经翻完。
func (s *Server) extPage(ctx context.Context, row *integrationRow, key string, since time.Time, size, page int, cursor string) (out []*extEvent, next string, err error) {
	switch row.Kind {
	case "stripe":
		var l struct {
			HasMore bool `json:"has_more"`
			Data    []struct {
				stripeSession
				Created int64 `json:"created"`
			} `json:"data"`
		}
		path := fmt.Sprintf("/v1/checkout/sessions?limit=%d&status=complete&expand[]=data.line_items&created[gte]=%d", min(size, 100), since.Unix())
		if cursor != "" {
			path += "&starting_after=" + url.QueryEscape(cursor)
		}
		if err := s.extGetIn(ctx, extPageTimeout, row.Kind, key, path, &l); err != nil {
			return nil, "", err
		}
		for i := range l.Data {
			if l.Data[i].Created >= since.Unix() {
				out = append(out, l.Data[i].event())
			}
		}
		if n := len(l.Data); n > 0 && l.HasMore {
			next = l.Data[n-1].ID
		}
	case "lemonsqueezy":
		if row.MerchantID == "" {
			return nil, "", errors.New("没有填写店铺编号")
		}
		var l struct {
			Data []lemonOrder `json:"data"`
			Meta struct {
				Page struct {
					Last int `json:"lastPage"`
				} `json:"page"`
			} `json:"meta"`
		}
		if err := s.extGetIn(ctx, extPageTimeout, row.Kind, key, fmt.Sprintf("/v1/orders?filter[store_id]=%s&page[size]=%d&page[number]=%d", url.QueryEscape(row.MerchantID), min(size, 100), page), &l); err != nil {
			return nil, "", err
		}
		older := false // 按创建时间从新到旧排列，遇到更早的就不用再翻；没有按时间筛选的参数
		for i := range l.Data {
			d := &l.Data[i]
			at, err := time.Parse(time.RFC3339, d.Attributes.CreatedAt)
			if err != nil {
				continue
			}
			if at.Before(since) {
				older = true
				continue
			}
			out = append(out, d.event())
			if a := d.Attributes; a.RefundedMinor.V > 0 || a.Status == "refunded" {
				out = append(out, &extEvent{Action: "refund", ExtID: string(d.ID), Test: a.TestMode, Currency: strings.ToUpper(a.Currency), Ref: "refund", RefundMinor: a.RefundedMinor.V, RefundWhole: a.Status == "refunded"})
			}
		}
		if len(l.Data) > 0 && !older && page < l.Meta.Page.Last {
			next = strconv.Itoa(page + 1)
		}
	case "paddle":
		var l struct {
			Data []struct {
				paddleTxn
				CreatedAt string `json:"created_at"`
			} `json:"data"`
			Meta struct {
				Pagination struct {
					HasMore bool `json:"has_more"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		path := fmt.Sprintf("/transactions?status=completed&include=customer&order_by=created_at[DESC]&created_at[GTE]=%s&per_page=%d", url.QueryEscape(since.UTC().Format(time.RFC3339)), min(size, 30))
		if cursor != "" { // 只取编号自己拼地址，不直接访问回复里的 next 链接：请求头里有密钥
			path += "&after=" + url.QueryEscape(cursor)
		}
		if err := s.extGetIn(ctx, extPageTimeout, row.Kind, key, path, &l); err != nil {
			return nil, "", err
		}
		for i := range l.Data {
			if at, err := time.Parse(time.RFC3339, l.Data[i].CreatedAt); err == nil && !at.Before(since) {
				out = append(out, l.Data[i].event())
			}
		}
		if n := len(l.Data); n > 0 && l.Meta.Pagination.HasMore {
			next = l.Data[n-1].ID
		}
	}
	return out, next, nil
}

// sweepIntegrations（后台每分钟）：补发没有寄出的兑换码邮件；用网关 API 补查漏掉的付款（每 10 分钟，连续失败时拉长到 1 小时）。
func (s *Server) sweepIntegrations(ctx context.Context) {
	if s.DB == nil || !s.extBusy.CompareAndSwap(false, true) {
		return
	}
	defer s.extBusy.Store(false)
	var mails []*extOrder
	if rows, err := s.DB.Query(ctx, `SELECT `+extOrderCols+extOrderFrom+`WHERE o.state='fulfilled' AND o.codes_enc IS NOT NULL AND o.mailed_at IS NULL AND o.email<>'' AND o.review_reason='' AND o.mail_tries<3
		AND i.kind IN ('stripe','lemonsqueezy','paddle','codepay') AND o.updated_at < now()-interval '1 minute' ORDER BY o.updated_at LIMIT 20`); err == nil {
		for rows.Next() {
			if o, err := scanExtOrder(rows); err == nil {
				mails = append(mails, o)
			}
		}
		rows.Close()
	}
	for _, o := range mails {
		_ = s.mailExtCodes(ctx, o)
	}
	rows, err := s.DB.Query(ctx, `UPDATE payment_integrations SET last_pull_at=now() WHERE enabled AND kind IN ('stripe','lemonsqueezy','paddle') AND secret_enc IS NOT NULL AND length(secret_enc)>0
		AND (last_pull_at IS NULL OR last_pull_at < now()-LEAST(interval '10 minutes'*(1+pull_fails), interval '1 hour'))
		RETURNING `+integrationCols+`, GREATEST(pull_from, now()-interval '3 days')`)
	if err != nil {
		return
	}
	type job struct {
		row   *integrationRow
		since time.Time
	}
	var jobs []job
	for rows.Next() {
		var j job
		if j.row, err = scanIntegration(func(dest ...any) error { return rows.Scan(append(dest, &j.since)...) }); err == nil {
			jobs = append(jobs, j)
		}
	}
	rows.Close()
	for _, j := range jobs {
		if err := s.pullIntegration(ctx, j.row, j.since); err != nil {
			log.Printf("外部订单补查失败（%s）：%v", j.row.Kind, err)
			_, _ = s.DB.Exec(ctx, `UPDATE payment_integrations SET pull_fails=LEAST(pull_fails+1,100), last_status='pull_failed' WHERE id=$1::uuid`, j.row.ID)
			continue
		}
		_, _ = s.DB.Exec(ctx, `UPDATE payment_integrations SET pull_fails=0 WHERE id=$1::uuid`, j.row.ID)
	}
}

func (s *Server) pullIntegration(ctx context.Context, row *integrationRow, since time.Time) error {
	key := s.extAPIKey(row)
	if key == "" || row.Kind == "paddle" && row.cfg().TestMode { // Paddle 沙盒的 API 地址没有在官方页面上核对到
		return nil
	}
	var firstErr error
	capped, err := s.extRecent(ctx, row, key, since, 100, extPullPages, func(evs []*extEvent) error { return s.pullEvents(ctx, row, evs, &firstErr) })
	if err != nil {
		return err
	}
	if capped {
		log.Printf("外部订单补查（%s，对接 %s）翻到 %d 页的上限还没有翻完，更早的订单这次没有检查", row.Kind, row.ID, extPullPages)
	}
	return firstErr
}

// pullEvents 处理补查到的一页。单笔处理失败记到 firstErr，不影响其它订单；返回错误 = 数据库不可用，停止补查。
func (s *Server) pullEvents(ctx context.Context, row *integrationRow, evs []*extEvent, firstErr *error) error {
	for _, ev := range evs {
		if ev.Action == "ignore" {
			continue
		}
		var known bool
		var refunded int64
		if err := s.DB.QueryRow(ctx, `SELECT count(*)>0, COALESCE(max(o.refunded_minor),0)::bigint FROM integration_orders o JOIN payment_integrations i ON i.id=o.integration_id WHERE i.kind=$1 AND o.external_order_id=$2`,
			row.Kind, ev.ExtID).Scan(&known, &refunded); err != nil {
			return err
		}
		if ev.Action == "paid" {
			// 同一账号可能还卖别的东西：补查时只处理后台配置过的商品
			if known || ev.Test != nil && *ev.Test != row.cfg().TestMode {
				continue
			}
			if sku, _, _ := matchExt(row, ev); sku == nil {
				continue
			}
		} else if !known || ev.RefundMinor <= refunded {
			continue
		}
		if _, err := s.processExt(ctx, row, ev, "pull", "", nil); err != nil && *firstErr == nil {
			*firstErr = err
		}
	}
	return nil
}

// ---------- 管理员 ----------

// listIntegrationOrders：GET /platform/integrations/orders?review=true&state=&integrationId=&q=&page=&pageSize=
func (s *Server) listIntegrationOrders(w http.ResponseWriter, r *http.Request) {
	ctx, q := r.Context(), r.URL.Query()
	where, args := "true", []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where += " AND " + strings.ReplaceAll(cond, "?", fmt.Sprintf("$%d", len(args)))
	}
	if q.Get("review") == "true" {
		where += " AND o.review_reason<>''"
	}
	if v := q.Get("state"); v != "" {
		add("o.state=?", v)
	}
	if v := q.Get("integrationId"); v != "" {
		add("o.integration_id::text=?", v)
	}
	if v := strings.TrimSpace(q.Get("q")); v != "" {
		add("(o.external_order_id=? OR o.payment_ref=? OR lower(o.email)=lower(?))", v)
	}
	size, page := min(100, max(1, atoiOr(q.Get("pageSize"), 50))), min(10000, max(1, atoiOr(q.Get("page"), 1)))
	var total int
	if err := s.DB.QueryRow(ctx, `SELECT count(*)`+extOrderFrom+`WHERE `+where, args...).Scan(&total); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rows, err := s.DB.Query(ctx, `SELECT `+extOrderCols+extOrderFrom+`WHERE `+where+fmt.Sprintf(` ORDER BY o.created_at DESC, o.id LIMIT %d OFFSET %d`, size, (page-1)*size), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if o, err := scanExtOrder(rows); err == nil {
			out = append(out, trFields(w, o.json(), "reviewReason", "effect"))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "total": total, "page": page, "pageSize": size})
}

func atoiOr(s string, d int) int {
	var n int
	if _, err := fmt.Sscanf(s, "%d", &n); err != nil {
		return d
	}
	return n
}

// integrationOrderCodes：POST /platform/integrations/orders/{id}/codes —— 查看签发的兑换码（写审计）。
func (s *Server) integrationOrderCodes(w http.ResponseWriter, r *http.Request) {
	o, err := s.loadExtOrder(r.Context(), s.DB, `o.id::text=$1`, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	s.audit(r, "integration.codes_view", "integration_order", o.ID, map[string]any{"externalOrderId": o.ExtID})
	w.Header().Set("Cache-Control", "no-store")
	codes := s.extCodes(o)
	if codes == nil {
		codes = []string{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"codes": codes})
}

// integrationOrderAction：POST /platform/integrations/orders/{id}/action {action, sku?, quantity?, email?, note?}
//
//	approve 核对无误，发放（可改商品、数量、邮箱） | dismiss 不发放，关闭 | resolve 已处理，清除提醒 | revoke 收回已发放的内容（不退钱） | resend 重新发送兑换码邮件
func (s *Server) integrationOrderAction(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Action   string `json:"action"`
		SKU      string `json:"sku"`
		Quantity int64  `json:"quantity"`
		Email    string `json:"email"`
		Note     string `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Note, in.Email = trunc(strings.TrimSpace(in.Note), 200), strings.ToLower(strings.TrimSpace(in.Email))
	bad := func(msg string) { writeErr(w, http.StatusBadRequest, "request.invalid", msg) }
	if in.Email != "" && (!strings.Contains(in.Email, "@") || len(in.Email) > 254 || strings.ContainsAny(in.Email, " \r\n,;<>")) {
		bad("邮箱格式不正确")
		return
	}
	if (in.Action == "dismiss" || in.Action == "resolve" || in.Action == "revoke") && in.Note == "" {
		bad("请填写处理说明（最长 200 字）")
		return
	}
	internal := func() { writeErr(w, http.StatusInternalServerError, "internal", "服务器错误") }
	gctx := withBillingCfg(ctx, s.billingCfg(ctx))
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		internal()
		return
	}
	defer tx.Rollback(ctx)
	id := chi.URLParam(r, "id")
	// 和回调一样先锁对接、再锁订单，避免互相等待
	row, err := scanIntegration(tx.QueryRow(ctx, `SELECT `+integrationCols+` FROM payment_integrations WHERE id=(SELECT integration_id FROM integration_orders WHERE id::text=$1) FOR NO KEY UPDATE`, id).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	o, err := s.loadExtOrder(ctx, tx, `o.id::text=$1 FOR UPDATE OF o`, id)
	if err != nil {
		internal()
		return
	}
	stateErr := func() { writeErr(w, http.StatusConflict, "pay.state_changed", "订单状态已变化，请刷新") }
	mail := false
	set := func(state, review string) error {
		_, err := tx.Exec(ctx, `UPDATE integration_orders SET state=$2, review_reason=$3, updated_at=now() WHERE id=$1::uuid`, o.ID, state, review)
		return err
	}
	switch in.Action {
	case "approve":
		if o.State != "pending_review" {
			stateErr()
			return
		}
		if o.Total > 0 && o.Refunded >= o.Total {
			writeErr(w, http.StatusConflict, "pay.not_fulfillable", "这笔订单已经全部退款，不能发放")
			return
		}
		name := cmpOr(strings.TrimSpace(in.SKU), o.SKU)
		var sku *integrationSKUMap
		for i := range row.SKUMap {
			if name != "" && row.SKUMap[i].SKU == name {
				sku = &row.SKUMap[i]
			}
		}
		if sku == nil {
			bad("请选择要发放的商品")
			return
		}
		if in.Quantity != 0 {
			o.Qty = in.Quantity
		}
		if in.Email != "" {
			o.Email = in.Email
			if _, err := tx.Exec(ctx, `UPDATE integration_orders SET email=$2 WHERE id=$1::uuid`, o.ID, in.Email); err != nil {
				internal()
				return
			}
		}
		hold, err := s.deliverExt(gctx, tx, row, o, sku, row.FulfillMode)
		if err != nil {
			internal()
			return
		}
		if hold != "" {
			bad(hold)
			return
		}
		mail = true
	case "dismiss":
		if o.State != "pending_review" {
			stateErr()
			return
		}
		err = set("dismissed", "")
	case "resolve":
		if o.State == "pending_review" || o.Review == "" {
			stateErr()
			return
		}
		err = set(o.State, "")
	case "revoke":
		if o.State != "fulfilled" {
			stateErr()
			return
		}
		var msg string
		o.PaidMicro = nil // 没有退钱，实收不变
		if msg, err = s.reclaimExt(gctx, tx, o, o.Total, true); err == nil {
			err = set("revoked", strings.ReplaceAll(msg, "已退款", "已收回"))
		}
	case "resend":
		if o.State != "fulfilled" || len(o.CodesEnc) == 0 {
			stateErr()
			return
		}
		if in.Email != "" {
			o.Email = in.Email
			_, err = tx.Exec(ctx, `UPDATE integration_orders SET email=$2 WHERE id=$1::uuid`, o.ID, in.Email)
		}
		if o.Email == "" {
			bad("请填写买家邮箱")
			return
		}
	default:
		bad("action 应为 approve、dismiss、resolve、revoke 或 resend")
		return
	}
	if err == nil {
		err = s.logExt(ctx, txExec{tx}, row, o.ExtID, "admin", in.Action, true, clientIP(r), nil, cmpOr(in.Note, "管理员操作"))
	}
	if err == nil {
		err = tx.Commit(ctx)
	}
	if err != nil {
		internal()
		return
	}
	s.audit(r, "integration.order_"+in.Action, "integration_order", o.ID, map[string]any{"externalOrderId": o.ExtID, "sku": cmpOr(in.SKU, o.SKU), "quantity": o.Qty, "note": in.Note, "reason": o.Review})
	if o, err = s.loadExtOrder(ctx, s.DB, `o.id::text=$1`, id); err != nil {
		internal()
		return
	}
	if mail {
		s.mailExtCodesAsync(o)
	}
	if in.Action == "resend" {
		if err := s.mailExtCodes(ctx, o); err != nil {
			writeErr(w, http.StatusBadGateway, "email.send_failed", "邮件没有发出去，请检查邮件设置，或查看兑换码后转交")
			return
		}
		o, _ = s.loadExtOrder(ctx, s.DB, `o.id::text=$1`, id)
	}
	writeJSON(w, http.StatusOK, trFields(w, o.json(), "reviewReason", "effect"))
}
