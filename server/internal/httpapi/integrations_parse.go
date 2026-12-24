package httpapi

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// 外部回调的验签与解析。各网关的字段、来源网址和读取日期见 docs/payments-verification.md。
//
// 原则：
//   - 每种对接只接受它自己的签名方式，验签用原始请求体，常量时间比较。
//   - 买了什么只看网关给出的商品编号（Stripe price / payment link、Lemon Squeezy variant、Paddle price）；
//     metadata / custom_data 由结账链接带入，买家可以改，不用来决定发什么。
//   - 解析不出来、或与后台配置对不上的付款都转人工，不猜。

const (
	extSigTolerance = 5 * time.Minute // 时间戳允许的偏差；重放由数据库里的订单唯一约束挡住
	extMaxQuantity  = 100
	codepayMaxDrift = 10 // V免签 为区分同时付款的人，会把实付金额按 0.01 上下调整，最多 10 次
)

// strictKinds：由支付网关直接回调的对接，必须配置商品编号、价格和币种。
var strictKinds = map[string]bool{"stripe": true, "lemonsqueezy": true, "paddle": true, "codepay": true}

func hmacHex(secret string, parts ...[]byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	for _, p := range parts {
		m.Write(p)
	}
	return hex.EncodeToString(m.Sum(nil))
}

// verifyExtSignature 验签；失败时返回写进日志的原因（不含密钥与签名原文）。
func verifyExtSignature(kind, secret string, allowPlain bool, r *http.Request, body []byte, now time.Time) string {
	if secret == "" {
		return "没有配置签名密钥"
	}
	switch kind {
	case "stripe":
		return verifyTimedSignature(r.Header.Get("Stripe-Signature"), ",", "t", "v1", ".", secret, body, now)
	case "paddle":
		return verifyTimedSignature(r.Header.Get("Paddle-Signature"), ";", "ts", "h1", ":", secret, body, now)
	case "lemonsqueezy":
		sig := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Signature")))
		if sig == "" {
			return "缺少 X-Signature"
		}
		if !hmac.Equal([]byte(sig), []byte(hmacHex(secret, body))) {
			return "X-Signature 与内容不符（密钥不一致，或内容被改动）"
		}
		return ""
	case "codepay":
		q := r.URL.Query()
		sum := md5.Sum([]byte(q.Get("payId") + q.Get("param") + q.Get("type") + q.Get("price") + q.Get("reallyPrice") + secret))
		sign := strings.ToLower(strings.TrimSpace(q.Get("sign")))
		if sign == "" {
			return "缺少 sign"
		}
		if subtle.ConstantTimeCompare([]byte(sign), []byte(hex.EncodeToString(sum[:]))) != 1 {
			return "sign 不符（通讯密钥不一致，或参数被改动）"
		}
		return ""
	case "card_dujiaoka", "card_acg", "card_generic", "custom_webhook":
		if sig := strings.TrimSpace(r.Header.Get("X-Lunaris-Signature")); sig != "" {
			sig = strings.ToLower(strings.TrimPrefix(sig, "sha256="))
			if !hmac.Equal([]byte(sig), []byte(hmacHex(secret, body))) {
				return "X-Lunaris-Signature 与内容不符"
			}
			return ""
		}
		tok := strings.TrimSpace(r.Header.Get("X-Webhook-Secret"))
		if a := r.Header.Get("Authorization"); tok == "" && strings.HasPrefix(a, "Bearer ") {
			tok = strings.TrimSpace(strings.TrimPrefix(a, "Bearer "))
		}
		if tok == "" {
			return "缺少 X-Lunaris-Signature"
		}
		if !allowPlain {
			return "没有允许在请求头里直接传密钥，请改用 X-Lunaris-Signature"
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(secret)) != 1 {
			return "请求头里的密钥不正确"
		}
		return ""
	}
	return "该类型不接收回调"
}

// verifyTimedSignature：形如 t=…,v1=…,v1=… 的签名头。换密钥期间会同时带多个签名，任意一个对得上即可；其它名称的条目忽略。
func verifyTimedSignature(hdr, sep, tsKey, sigKey, join, secret string, body []byte, now time.Time) string {
	var ts string
	var sigs []string
	for _, part := range strings.Split(hdr, sep) {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch k {
		case tsKey:
			if ts != "" {
				return "签名头里有多个时间戳"
			}
			ts = v
		case sigKey:
			sigs = append(sigs, strings.ToLower(v))
		}
	}
	if ts == "" || len(sigs) == 0 {
		return "缺少签名头或格式不正确"
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return "签名头里的时间戳不正确"
	}
	want, ok := []byte(hmacHex(secret, []byte(ts), []byte(join), body)), false
	for _, x := range sigs {
		if hmac.Equal([]byte(x), want) {
			ok = true
		}
	}
	if !ok {
		return "签名与内容不符（密钥不一致，或内容被改动）"
	}
	if d := now.Sub(time.Unix(sec, 0)); d > extSigTolerance || d < -extSigTolerance {
		return fmt.Sprintf("签名时间与服务器时间相差 %d 秒，超过允许的 %d 秒；请检查服务器时间是否准确", int64(d/time.Second), int64(extSigTolerance/time.Second))
	}
	return ""
}

// ---------- 宽松的 JSON 类型 ----------

// flexInt 接受数字或字符串写法的整数金额；有小数时四舍五入（Lemon Squeezy 官方示例里出现过小数）。
type flexInt struct {
	V  int64
	OK bool
}

func (f *flexInt) UnmarshalJSON(b []byte) error {
	t := strings.Trim(strings.TrimSpace(string(b)), `"`)
	*f = flexInt{}
	if v, err := strconv.ParseInt(t, 10, 64); err == nil {
		*f = flexInt{v, true}
	} else if x, err := strconv.ParseFloat(t, 64); err == nil && math.Abs(x) < 1e15 {
		*f = flexInt{int64(math.Round(x)), true}
	}
	return nil
}

// flexStr 接受字符串或数字写法的编号。
type flexStr string

func (f *flexStr) UnmarshalJSON(b []byte) error {
	t := strings.TrimSpace(string(b))
	var s string
	switch {
	case t == "null" || t == "" || t[0] == '{' || t[0] == '[':
		*f = ""
	case json.Unmarshal(b, &s) == nil:
		*f = flexStr(strings.TrimSpace(s))
	default:
		*f = flexStr(t)
	}
	return nil
}

// ---------- 金额 ----------

var (
	stripeZeroDecimal = codeSet("BIF CLP DJF GNF JPY KMF KRW MGA PYG RWF VND VUV XAF XOF XPF") // ISK 与 UGX 按两位小数传
	paddleZeroDecimal = codeSet("CLP JPY KRW VND")
	threeDecimal      = codeSet("BHD IQD JOD KWD LYD OMR TND")
)

func codeSet(s string) map[string]bool {
	m := map[string]bool{}
	for _, x := range strings.Fields(s) {
		m[x] = true
	}
	return m
}

// minorDigits：该网关传这个币种时用几位小数。三位小数的币种没有在官方页面上核对到规则，不支持。
func minorDigits(kind, currency string) (int, bool) {
	switch {
	case threeDecimal[currency]:
		return 0, false
	case kind == "stripe" && stripeZeroDecimal[currency], kind == "paddle" && paddleZeroDecimal[currency]:
		return 0, true
	case kind == "lemonsqueezy" && (stripeZeroDecimal[currency] || paddleZeroDecimal[currency]):
		return 0, false // Lemon Squeezy 文档没有说明这类币种怎么传
	}
	return 2, true
}

var decimalRe = regexp.MustCompile(`^\d{1,12}(\.\d{1,6})?$`)

// parseMinor 把十进制金额精确换成最小单位；多余的小数位必须是 0。
func parseMinor(s string, digits int) (int64, bool) {
	s = strings.TrimSpace(s)
	if !decimalRe.MatchString(s) {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	for len(frac) < digits {
		frac += "0"
	}
	if strings.Trim(frac[digits:], "0") != "" {
		return 0, false
	}
	v, err := strconv.ParseInt(whole+frac[:digits], 10, 64)
	return v, err == nil
}

// ---------- 事件 ----------

type extLine struct {
	ProductIDs []string // 任一编号与配置相同即为该商品
	Qty        int64    // 0 = 网关没给，按 小计 ÷ 单价 推算
	Subtotal   int64    // 折扣和税之前
	Discount   int64
	Total      int64
}

type extEvent struct {
	Type          string
	Action        string // paid | refund | review | ignore
	ExtID, PayRef string
	DedupKey      string
	Test          *bool // nil = 网关没有标明
	Store         string
	Email         string
	Currency      string
	Lines         []extLine
	Total         int64
	HasPrice      bool   // 发卡平台 / 自定义回调：是否带了实付金额
	Hold          string // 非空 = 转人工的原因
	Message       string // 忽略或提示的说明
	Mode          string // 自定义回调可指定 issue_code / credit_user
	Ref           string // 退款 / 争议编号
	RefundMinor   int64  // Ref 的累计金额
	RefundWhole   bool
	NeedLines     bool // Stripe：回调里没有商品明细，要用 API 查
}

func ignoreEvent(t, msg string) *extEvent { return &extEvent{Type: t, Action: "ignore", Message: msg} }

// extParseError 是要让网关看到失败的解析错误（内容不完整、配置不对）。
type extParseError string

func (e extParseError) Error() string { return string(e) }

func parseExtEvent(kind string, r *http.Request, body []byte) (*extEvent, error) {
	switch kind {
	case "stripe":
		return parseStripeEvent(body)
	case "lemonsqueezy":
		return parseLemonEvent(body)
	case "paddle":
		return parsePaddleEvent(body)
	case "codepay":
		return parseCodepay(r.URL.Query())
	}
	return parseOperatorEvent(body)
}

// ---------- Stripe ----------

type stripeSession struct {
	ID             string  `json:"id"`
	Mode           string  `json:"mode"`
	PaymentStatus  string  `json:"payment_status"`
	Livemode       *bool   `json:"livemode"`
	PaymentIntent  flexRef `json:"payment_intent"`
	PaymentLink    flexRef `json:"payment_link"`
	Currency       string  `json:"currency"`
	AmountSubtotal flexInt `json:"amount_subtotal"`
	AmountTotal    flexInt `json:"amount_total"`
	TotalDetails   struct {
		Discount flexInt `json:"amount_discount"`
	} `json:"total_details"`
	CustomerEmail   string `json:"customer_email"`
	CustomerDetails *struct {
		Email string `json:"email"`
	} `json:"customer_details"`
	LineItems *struct {
		HasMore bool `json:"has_more"`
		Data    []struct {
			Price *struct {
				ID string `json:"id"`
			} `json:"price"`
			Quantity flexInt `json:"quantity"`
			Subtotal flexInt `json:"amount_subtotal"`
			Discount flexInt `json:"amount_discount"`
			Total    flexInt `json:"amount_total"`
			Currency string  `json:"currency"`
		} `json:"data"`
	} `json:"line_items"`
}

// flexRef：可能是编号，也可能是展开后的对象。
type flexRef string

func (f *flexRef) UnmarshalJSON(b []byte) error {
	var s string
	var o struct {
		ID string `json:"id"`
	}
	*f = ""
	if json.Unmarshal(b, &s) == nil {
		*f = flexRef(s)
	} else if json.Unmarshal(b, &o) == nil {
		*f = flexRef(o.ID)
	}
	return nil
}

func parseStripeEvent(body []byte) (*extEvent, error) {
	var e struct {
		ID     string `json:"id"`
		Object string `json:"object"`
		Type   string `json:"type"`
		Data   struct {
			Object json.RawMessage `json:"object"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &e) != nil || e.Type == "" {
		return nil, extParseError("不是 Stripe 事件")
	}
	if e.Object == "v2.core.event" || strings.HasPrefix(e.Type, "v1.") || strings.HasPrefix(e.Type, "v2.") {
		return nil, extParseError("收到的是精简事件（thin），里面没有订单内容；请在 Stripe 的 Webhook 设置里把内容样式改成快照（Snapshot）")
	}
	obj := e.Data.Object
	switch e.Type {
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
		var x stripeSession
		if json.Unmarshal(obj, &x) != nil || x.ID == "" {
			return nil, extParseError("事件里没有结账会话")
		}
		ev := x.event()
		ev.Type = e.Type
		return ev, nil
	case "checkout.session.async_payment_failed", "checkout.session.expired":
		return ignoreEvent(e.Type, "买家没有完成付款"), nil
	case "charge.refunded":
		var c struct {
			ID            string  `json:"id"`
			Livemode      *bool   `json:"livemode"`
			PaymentIntent flexRef `json:"payment_intent"`
			Refunded      flexInt `json:"amount_refunded"`
			Full          bool    `json:"refunded"`
			Currency      string  `json:"currency"`
		}
		if json.Unmarshal(obj, &c) != nil || c.PaymentIntent == "" {
			return ignoreEvent(e.Type, "退款没有关联付款编号"), nil
		}
		return &extEvent{Type: e.Type, Action: "refund", PayRef: string(c.PaymentIntent), Test: notBool(c.Livemode), Currency: strings.ToUpper(c.Currency),
			Ref: "refund:" + c.ID, RefundMinor: c.Refunded.V, RefundWhole: c.Full}, nil
	case "refund.failed":
		var x struct {
			PaymentIntent flexRef `json:"payment_intent"`
			Livemode      *bool   `json:"livemode"`
		}
		_ = json.Unmarshal(obj, &x)
		return &extEvent{Type: e.Type, Action: "review", PayRef: string(x.PaymentIntent), Test: notBool(x.Livemode), Message: "Stripe 通知一笔退款没有成功，请到 Stripe 后台核对"}, nil
	case "charge.dispute.created", "charge.dispute.closed":
		var d struct {
			ID            string  `json:"id"`
			Livemode      *bool   `json:"livemode"`
			PaymentIntent flexRef `json:"payment_intent"`
			Amount        flexInt `json:"amount"`
			Status        string  `json:"status"`
		}
		if json.Unmarshal(obj, &d) != nil || d.PaymentIntent == "" {
			return ignoreEvent(e.Type, "争议没有关联付款编号"), nil
		}
		ev := &extEvent{Type: e.Type, PayRef: string(d.PaymentIntent), Test: notBool(d.Livemode)}
		switch {
		case strings.HasPrefix(d.Status, "warning_"):
			ev.Action, ev.Message = "review", "收到付款查询（还不是拒付），请到 Stripe 后台处理"
		case d.Status == "won" || d.Status == "prevented":
			ev.Action, ev.Message = "review", "争议已结束且款项保留；之前收回的内容需要人工决定是否补发"
		default:
			ev.Action, ev.Ref, ev.RefundMinor = "refund", "dispute:"+d.ID, d.Amount.V
			ev.Message = "买家发起了拒付"
		}
		return ev, nil
	}
	return ignoreEvent(e.Type, ""), nil
}

func notBool(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := !*p
	return &v
}

func (x *stripeSession) event() *extEvent {
	ev := &extEvent{Action: "paid", ExtID: x.ID, PayRef: string(x.PaymentIntent), Test: notBool(x.Livemode), Currency: strings.ToUpper(x.Currency), Total: x.AmountTotal.V,
		Email: strings.ToLower(strings.TrimSpace(x.CustomerEmail))}
	if x.CustomerDetails != nil && x.CustomerDetails.Email != "" {
		ev.Email = strings.ToLower(strings.TrimSpace(x.CustomerDetails.Email))
	}
	switch {
	case x.PaymentStatus == "unpaid":
		return &extEvent{Action: "ignore", Message: "还没有付款（unpaid），等付款成功的通知"}
	case x.Mode == "setup":
		return &extEvent{Action: "ignore", Message: "只是保存支付方式，没有付款"}
	case x.Mode == "subscription":
		ev.Hold = "这是自动续费订阅，不支持自动发放"
	case x.PaymentStatus != "paid":
		ev.Hold = "付款状态不是 paid：" + trunc(x.PaymentStatus, 40)
	}
	if x.LineItems == nil {
		ev.NeedLines = true
		l := extLine{Subtotal: x.AmountSubtotal.V, Discount: x.TotalDetails.Discount.V, Total: x.AmountTotal.V}
		if x.PaymentLink != "" {
			l.ProductIDs = []string{string(x.PaymentLink)}
		}
		ev.Lines = []extLine{l}
		return ev
	}
	for _, it := range x.LineItems.Data {
		l := extLine{Qty: it.Quantity.V, Subtotal: it.Subtotal.V, Discount: it.Discount.V, Total: it.Total.V}
		if it.Price != nil {
			l.ProductIDs = append(l.ProductIDs, it.Price.ID)
		}
		if x.PaymentLink != "" {
			l.ProductIDs = append(l.ProductIDs, string(x.PaymentLink))
		}
		if c := strings.ToUpper(it.Currency); c != "" && c != ev.Currency {
			ev.Hold = "商品币种与订单币种不同"
		}
		ev.Lines = append(ev.Lines, l)
	}
	if x.LineItems.HasMore {
		ev.Hold = "订单里的商品太多"
	}
	return ev
}

// ---------- Lemon Squeezy ----------

type lemonOrder struct {
	ID         flexStr `json:"id"`
	Attributes struct {
		StoreID       flexStr `json:"store_id"`
		OrderID       flexStr `json:"order_id"` // 只有订阅账单对象才有
		UserEmail     string  `json:"user_email"`
		Currency      string  `json:"currency"`
		Subtotal      flexInt `json:"subtotal"`
		DiscountTotal flexInt `json:"discount_total"`
		Tax           flexInt `json:"tax"`
		Total         flexInt `json:"total"`
		Refunded      bool    `json:"refunded"`
		RefundedMinor flexInt `json:"refunded_amount"`
		Status        string  `json:"status"`
		CreatedAt     string  `json:"created_at"`
		TestMode      *bool   `json:"test_mode"`
		FirstItem     *struct {
			VariantID flexStr `json:"variant_id"`
		} `json:"first_order_item"`
	} `json:"attributes"`
	Type string `json:"type"`
}

func parseLemonEvent(body []byte) (*extEvent, error) {
	var e struct {
		Meta struct {
			Event string `json:"event_name"`
		} `json:"meta"`
		Data lemonOrder `json:"data"`
	}
	if json.Unmarshal(body, &e) != nil || e.Meta.Event == "" {
		return nil, extParseError("不是 Lemon Squeezy 事件")
	}
	a, t := e.Data.Attributes, e.Meta.Event
	if e.Data.Type != "" && e.Data.Type != "orders" {
		if strings.HasPrefix(t, "dispute_") {
			return ignoreEvent(t, "争议对应的是订阅账单，不支持自动处理"), nil
		}
		return ignoreEvent(t, ""), nil
	}
	switch t {
	case "order_created", "order_refunded", "dispute_created", "dispute_resolved":
		if e.Data.ID == "" {
			return nil, extParseError("事件里没有订单编号")
		}
	}
	base := &extEvent{Type: t, ExtID: string(e.Data.ID), Store: string(a.StoreID), Test: a.TestMode, Currency: strings.ToUpper(a.Currency)}
	switch t {
	case "order_created":
		ev := e.Data.event()
		ev.Type = t
		return ev, nil
	case "order_refunded":
		base.Action, base.Ref, base.RefundMinor, base.RefundWhole = "refund", "refund", a.RefundedMinor.V, a.Status == "refunded"
		if !a.RefundedMinor.OK || a.RefundedMinor.V <= 0 {
			base.RefundWhole = a.Status != "partial_refund"
			if !base.RefundWhole {
				base.Action, base.Message = "review", "收到部分退款通知，但没有退款金额，请到 Lemon Squeezy 后台核对"
			}
		}
		return base, nil
	case "dispute_created":
		base.Action, base.Ref, base.RefundWhole, base.Message = "refund", "dispute", true, "买家发起了拒付"
		return base, nil
	case "dispute_resolved":
		base.Action, base.Message = "review", "争议已结束（通知里没有写结果），请到 Lemon Squeezy 后台核对后决定是否补发"
		return base, nil
	}
	return ignoreEvent(t, ""), nil
}

func (d *lemonOrder) event() *extEvent {
	a := d.Attributes
	ev := &extEvent{Action: "paid", ExtID: string(d.ID), Store: string(a.StoreID), Test: a.TestMode, Currency: strings.ToUpper(a.Currency), Total: a.Total.V,
		Email: strings.ToLower(strings.TrimSpace(a.UserEmail))}
	switch a.Status {
	case "paid":
	case "failed":
		return &extEvent{Action: "ignore", Message: "付款失败"}
	case "refunded", "partial_refund":
		ev.Hold = "收到时订单已经退款"
	default:
		ev.Hold = "订单状态不是 paid：" + trunc(a.Status, 40)
	}
	l := extLine{Subtotal: a.Subtotal.V, Discount: a.DiscountTotal.V, Total: a.Total.V}
	if a.FirstItem != nil && a.FirstItem.VariantID != "" {
		l.ProductIDs = []string{string(a.FirstItem.VariantID)}
	}
	ev.Lines = []extLine{l}
	return ev
}

// ---------- Paddle ----------

type paddleTxn struct {
	ID             string  `json:"id"`
	Status         string  `json:"status"`
	Currency       string  `json:"currency_code"`
	Origin         string  `json:"origin"`
	SubscriptionID flexStr `json:"subscription_id"`
	Customer       *struct {
		Email string `json:"email"`
	} `json:"customer"`
	CustomData json.RawMessage `json:"custom_data"`
	Details    struct {
		Totals struct {
			Total    flexInt `json:"total"`
			Currency string  `json:"currency_code"`
		} `json:"totals"`
		LineItems []struct {
			PriceID  string  `json:"price_id"`
			Quantity flexInt `json:"quantity"`
			Totals   struct {
				Subtotal flexInt `json:"subtotal"`
				Discount flexInt `json:"discount"`
				Total    flexInt `json:"total"`
			} `json:"totals"`
		} `json:"line_items"`
	} `json:"details"`
}

func parsePaddleEvent(body []byte) (*extEvent, error) {
	var e struct {
		Type string          `json:"event_type"`
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &e) != nil || e.Type == "" {
		return nil, extParseError("不是 Paddle 事件")
	}
	switch e.Type {
	case "transaction.completed":
		var x paddleTxn
		if json.Unmarshal(e.Data, &x) != nil || x.ID == "" {
			return nil, extParseError("事件里没有交易编号")
		}
		ev := x.event()
		ev.Type = e.Type
		return ev, nil
	case "adjustment.created", "adjustment.updated":
		var a struct {
			ID            string `json:"id"`
			TransactionID string `json:"transaction_id"`
			Action        string `json:"action"`
			Status        string `json:"status"`
			Type          string `json:"type"`
			Currency      string `json:"currency_code"`
			Totals        struct {
				Total flexInt `json:"total"`
			} `json:"totals"`
		}
		if json.Unmarshal(e.Data, &a) != nil || a.ID == "" || a.TransactionID == "" {
			return nil, extParseError("事件里没有调整编号")
		}
		ev := &extEvent{Type: e.Type, ExtID: a.TransactionID, Currency: strings.ToUpper(a.Currency)}
		switch a.Action {
		case "refund", "chargeback":
			switch a.Status {
			case "approved":
				ev.Action, ev.Ref, ev.RefundMinor = "refund", a.ID, a.Totals.Total.V
				ev.RefundWhole = a.Type == "full"
				if a.Action == "chargeback" {
					ev.Message = "买家发起了拒付"
				}
			case "reversed":
				ev.Action, ev.Message = "review", "之前的退款或拒付已撤销，请决定是否补发"
			default: // pending_approval / rejected
				return ignoreEvent(e.Type, "退款还没有生效："+trunc(a.Status, 40)), nil
			}
		case "chargeback_warning":
			ev.Action, ev.Message = "review", "收到拒付预警，请到 Paddle 后台处理"
		case "chargeback_reverse", "chargeback_warning_reverse":
			ev.Action, ev.Message = "review", "拒付已撤销，请决定是否补发"
		default:
			return ignoreEvent(e.Type, "调整类型："+trunc(a.Action, 40)), nil
		}
		return ev, nil
	}
	return ignoreEvent(e.Type, ""), nil
}

func (x *paddleTxn) event() *extEvent {
	ev := &extEvent{Action: "paid", ExtID: x.ID, Currency: strings.ToUpper(x.Currency), Total: x.Details.Totals.Total.V}
	if x.Status != "completed" {
		return &extEvent{Action: "ignore", Message: "交易还没有完成"}
	}
	if x.SubscriptionID != "" || strings.HasPrefix(x.Origin, "subscription_") {
		ev.Hold = "这是自动续费订阅，不支持自动发放"
	}
	if x.Customer != nil {
		ev.Email = strings.ToLower(strings.TrimSpace(x.Customer.Email))
	} else { // 通知里没有买家邮箱；custom_data 只用作联系方式，不用来决定发什么
		var cd struct {
			Email string `json:"email"`
		}
		_ = json.Unmarshal(x.CustomData, &cd)
		ev.Email = strings.ToLower(strings.TrimSpace(cd.Email))
	}
	for _, it := range x.Details.LineItems {
		ev.Lines = append(ev.Lines, extLine{ProductIDs: []string{it.PriceID}, Qty: it.Quantity.V, Subtotal: it.Totals.Subtotal.V, Discount: it.Totals.Discount.V, Total: it.Totals.Total.V})
	}
	return ev
}

// ---------- 码支付 / V免签 ----------

var (
	codepayIDRe    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	codepayMoneyRe = regexp.MustCompile(`^\d{1,9}(\.\d{1,2})?$`)
)

func parseCodepay(q url.Values) (*extEvent, error) {
	id, param, typ, price, really := q.Get("payId"), q.Get("param"), q.Get("type"), q.Get("price"), q.Get("reallyPrice")
	// 签名是几个值直接相连，中间没有分隔：格式要严格，避免同一个签名换一种切法
	if !codepayIDRe.MatchString(id) {
		return nil, extParseError("payId 只能是字母、数字、- 和 _，最长 64 位")
	}
	if typ != "1" && typ != "2" || !codepayMoneyRe.MatchString(price) || !codepayMoneyRe.MatchString(really) || param == "" {
		return nil, extParseError("回调参数格式不正确")
	}
	p, _ := parseMinor(price, 2)
	rp, _ := parseMinor(really, 2)
	ev := &extEvent{Type: "notify", Action: "paid", ExtID: id, DedupKey: strings.ToLower(strings.TrimSpace(q.Get("sign"))), Currency: orderCurrency, Total: rp,
		Lines: []extLine{{ProductIDs: []string{param}, Qty: 1, Subtotal: p, Total: rp}}}
	if d := rp - p; d > codepayMaxDrift || d < -codepayMaxDrift {
		ev.Hold = fmt.Sprintf("实付 %s 与应付 %s 相差过大", really, price)
	}
	return ev, nil
}

// ---------- 发卡平台 / 自定义回调（由管理员自己的服务器签名）----------

func parseOperatorEvent(body []byte) (*extEvent, error) {
	var p map[string]any
	if json.Unmarshal(body, &p) != nil || p == nil {
		return nil, extParseError("请求体不是 JSON 对象")
	}
	ev := &extEvent{Type: cmpOr(firstStr(p, "event"), "webhook"), Action: "paid", ExtID: firstStr(p, "externalOrderId", "order_sn", "order_no", "trade_no", "payId", "id"),
		Email:    strings.ToLower(firstStr(p, "email", "customer_email", "user_email", "account")),
		Currency: strings.ToUpper(firstStr(p, "currency")), Mode: firstStr(p, "action", "fulfillMode")}
	if ev.ExtID == "" || len(ev.ExtID) > 200 {
		return nil, extParseError("回调缺少订单号")
	}
	money := func(keys ...string) (int64, bool) {
		v := firstStr(p, keys...)
		if v == "" {
			return 0, false
		}
		m, ok := parseMinor(v, 2)
		if !ok {
			ev.Hold = "金额格式不正确：" + trunc(v, 40)
		}
		return m, ok
	}
	if ev.Type == "refund" {
		ev.Action, ev.Ref = "refund", cmpOr(firstStr(p, "refundId"), "refund")
		amt, ok := money("refundAmount")
		ev.RefundMinor, ev.RefundWhole = amt, !ok
		if ev.Hold != "" {
			return nil, extParseError(ev.Hold)
		}
		return ev, nil
	}
	qty := int64(1)
	if q := firstStr(p, "quantity", "buy_amount", "num"); q != "" {
		n, err := strconv.ParseInt(q, 10, 64)
		if err != nil || n < 1 || n > extMaxQuantity {
			return nil, extParseError(fmt.Sprintf("数量应为 1 到 %d 的整数", extMaxQuantity))
		}
		qty = n
	}
	paid, ok := money("paidAmount", "reallyPrice", "actual_price", "price", "amount")
	ev.Total, ev.HasPrice = paid, ok
	ev.Lines = []extLine{{ProductIDs: []string{firstStr(p, "sku", "goods_id", "product_id", "commodity_id", "param")}, Qty: qty, Subtotal: paid, Total: paid}}
	return ev, nil
}

// ---------- 与后台配置核对 ----------

type extConfig struct {
	AllowPlainSecret bool `json:"allowPlainSecret"` // 允许在请求头里直接传密钥（只用于发卡平台 / 自定义回调）
	TestMode         bool `json:"testMode"`         // 只接收测试付款；默认只接收正式付款
}

func (row *integrationRow) cfg() (c extConfig) {
	_ = json.Unmarshal(row.Config, &c)
	return
}

func (m *integrationSKUMap) matchID(kind, id string) bool {
	id = strings.TrimSpace(id)
	want := strings.TrimSpace(cmpOr(m.ProductID, m.SKU))
	if id == "" || want == "" {
		return false
	}
	if strictKinds[kind] {
		return id == want
	}
	return strings.EqualFold(id, strings.TrimSpace(m.SKU)) || id == want
}

func (m *integrationSKUMap) currency(kind string) string {
	if m.Currency == "" && kind == "codepay" {
		return orderCurrency
	}
	return strings.ToUpper(m.Currency)
}

// skuProblem：这一行还缺什么，空 = 可以自动发放。
var gatewayIDRe = map[string]*regexp.Regexp{
	"stripe":       regexp.MustCompile(`^(price|plink)_[A-Za-z0-9]+$`),
	"lemonsqueezy": regexp.MustCompile(`^[0-9]+$`),
	"paddle":       regexp.MustCompile(`^pri_[a-z0-9]+$`),
}

func (m *integrationSKUMap) problem(kind string) string {
	name := cmpOr(m.SKU, m.ProductID)
	if !strictKinds[kind] {
		return ""
	}
	if re := gatewayIDRe[kind]; re != nil && !re.MatchString(strings.TrimSpace(cmpOr(m.ProductID, m.SKU))) {
		return fmt.Sprintf("商品「%s」没有填写正确的网关商品编号，付款会转为待处理", name)
	}
	cur := m.currency(kind)
	if m.Price == "" || cur == "" {
		return fmt.Sprintf("商品「%s」没有填写价格或币种，付款会转为待处理", name)
	}
	d, ok := minorDigits(kind, cur)
	if !ok {
		return fmt.Sprintf("商品「%s」的币种 %s 不支持自动核对", name, cur)
	}
	if v, ok := parseMinor(m.Price, d); !ok || v <= 0 {
		return fmt.Sprintf("商品「%s」的价格格式不正确", name)
	}
	return ""
}

// matchExt 找出买的是哪个商品、几份；对不上时返回转人工的原因。
func matchExt(row *integrationRow, ev *extEvent) (sku *integrationSKUMap, qty int64, problem string) {
	if len(ev.Lines) != 1 {
		return nil, 0, fmt.Sprintf("订单里有 %d 种商品，只支持一种", len(ev.Lines))
	}
	l := ev.Lines[0]
	qty = max(1, l.Qty)
	for i := range row.SKUMap {
		for _, id := range l.ProductIDs {
			if row.SKUMap[i].matchID(row.Kind, id) {
				sku = &row.SKUMap[i]
			}
		}
		if sku != nil {
			break
		}
	}
	if sku == nil {
		if ids := strings.Join(l.ProductIDs, " / "); ids != "" {
			return nil, qty, "没有配置这个商品：" + trunc(ids, 80)
		}
		if row.Kind == "stripe" {
			return nil, qty, "不知道买的是哪个商品：请填写 Stripe API 密钥，或改用付款链接（plink_…）并把它填成商品编号"
		}
		return nil, qty, "通知里没有商品编号"
	}
	if ev.Hold != "" {
		return sku, qty, ev.Hold
	}
	if row.Kind == "lemonsqueezy" {
		if row.MerchantID == "" {
			return sku, qty, "没有填写店铺编号，无法确认是不是你的店铺"
		}
		if ev.Store != row.MerchantID {
			return sku, qty, "店铺编号不符：" + trunc(ev.Store, 40)
		}
	}
	if strictKinds[row.Kind] {
		if p := sku.problem(row.Kind); p != "" {
			return sku, qty, p
		}
	} else if sku.Price == "" || !ev.HasPrice {
		return sku, qty, "" // 自己的服务器签名的回调：没有配置或没有传价格时不核对
	}
	cur := sku.currency(row.Kind)
	if ev.Currency != "" && cur != "" && ev.Currency != cur || ev.Currency == "" && strictKinds[row.Kind] {
		return sku, qty, fmt.Sprintf("币种不符：付的是 %s，应为 %s", cmpOr(ev.Currency, "未知"), cur)
	}
	digits, ok := minorDigits(row.Kind, cur)
	if !ok {
		digits = 2
	}
	price, ok := parseMinor(sku.Price, digits)
	if !ok || price <= 0 {
		return sku, qty, "后台填写的价格格式不正确"
	}
	if !strictKinds[row.Kind] {
		if l.Total < price*qty {
			return sku, qty, fmt.Sprintf("实付少于售价：付了 %s，应为 %s", minorText(l.Total, digits), minorText(price*qty, digits))
		}
		return sku, qty, ""
	}
	if l.Qty == 0 { // 网关没给数量：小计必须正好是单价的整数倍
		if l.Subtotal <= 0 || l.Subtotal%price != 0 {
			if g := l.Total + l.Discount; g > 0 && g%price == 0 { // 价格含税
				qty = g / price
			} else {
				return sku, 1, fmt.Sprintf("金额不符：小计 %s，单价 %s", minorText(l.Subtotal, digits), minorText(price, digits))
			}
		} else {
			qty = l.Subtotal / price
		}
	}
	if qty > extMaxQuantity {
		return sku, qty, fmt.Sprintf("数量 %d 超过上限 %d", qty, extMaxQuantity)
	}
	// 税另加时看小计；价格含税时小计已去掉税，看折扣前的总额
	if want := price * qty; l.Subtotal != want && l.Total+l.Discount != want {
		return sku, qty, fmt.Sprintf("金额不符：小计 %s，应为 %s", minorText(l.Subtotal, digits), minorText(want, digits))
	}
	if l.Discount != 0 && !sku.AllowDiscount {
		return sku, qty, fmt.Sprintf("用了 %s 的折扣，而这个商品没有允许折扣", minorText(l.Discount, digits))
	}
	return sku, qty, ""
}

func minorText(v int64, digits int) string {
	if digits == 0 {
		return strconv.FormatInt(v, 10)
	}
	return yuan(v)
}
