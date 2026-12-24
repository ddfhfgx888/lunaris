package httpapi

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 发卡网站与外部收款网关的对接配置。验签与解析见 integrations_parse.go，发货与退款见 integrations_orders.go。
//   - 发卡平台：独角数卡 (card_dujiaoka)、异次元发卡 (card_acg)、通用发卡网 (card_generic)
//   - 聚合支付：彩虹易支付 (epay)、码支付/V免签 (codepay)、Stripe (stripe)、Lemon Squeezy (lemonsqueezy)、Paddle (paddle)、自定义 Webhook (custom_webhook)

type integrationAdapterSpec struct {
	Kind        string   `json:"kind"`
	Category    string   `json:"category"` // card_platform | payment_aggregator
	Name        string   `json:"name"`
	ShortDesc   string   `json:"shortDesc"`
	Status      string   `json:"status"` // built_in | webhook_ready
	SignMethod  string   `json:"signMethod"`
	WebhookPath string   `json:"webhookPath"` // 含 {id} 占位
	Fields      []string `json:"fields"`
	SampleJSON  string   `json:"sampleJson"`
}

var integrationAdapters = []integrationAdapterSpec{
	{
		Kind: "card_dujiaoka", Category: "card_platform", Name: "独角数卡 (Dujiaoka)",
		ShortDesc: "未核对：没有找到独角数卡官方公开的回调格式。请由你自己的中转程序按下面的格式签名后发送。",
		Status:    "webhook_ready", SignMethod: "X-Lunaris-Signature: sha256=HMAC-SHA256(请求体)",
		WebhookPath: "/api/v1/webhooks/card-platform/{id}",
		Fields:      []string{"endpointUrl", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"externalOrderId":"DJK202612060001","sku":"pro-30d","email":"buyer@example.com","quantity":1,"paidAmount":29.9}`,
	},
	{
		Kind: "card_acg", Category: "card_platform", Name: "异次元发卡 (ACG-Faka)",
		ShortDesc: "未核对：没有找到异次元发卡官方公开的回调格式。请由你自己的中转程序按下面的格式签名后发送。",
		Status:    "webhook_ready", SignMethod: "X-Lunaris-Signature: sha256=HMAC-SHA256(请求体)",
		WebhookPath: "/api/v1/webhooks/card-platform/{id}",
		Fields:      []string{"endpointUrl", "merchantId", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"externalOrderId":"ACG202612060001","sku":"pro-30d","email":"buyer@example.com","quantity":1,"paidAmount":29.9}`,
	},
	{
		Kind: "card_generic", Category: "card_platform", Name: "通用发卡网 / 萌次元 / 自建商店",
		ShortDesc: "由你自己的服务器按下面的格式签名后发送，同一订单只发放一次。",
		Status:    "webhook_ready", SignMethod: "X-Lunaris-Signature: sha256=HMAC-SHA256(请求体)",
		WebhookPath: "/api/v1/webhooks/card-platform/{id}",
		Fields:      []string{"endpointUrl", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"externalOrderId":"CARD-0001","sku":"pro-30d","email":"user@example.com","quantity":1,"paidAmount":29.9}`,
	},
	{
		Kind: "epay", Category: "payment_aggregator", Name: "易支付 / 彩虹易支付",
		ShortDesc: "已在「支付与订单」内置完整下单、查单与退款链路，支持支付宝 / 微信收款。",
		Status:    "built_in", SignMethod: "MD5（内置，V1 接口）",
		WebhookPath: "/api/v1/payments/notify/epay",
		Fields:      []string{"endpointUrl", "merchantId", "secret"},
		SampleJSON:  `{"pid":"1001","out_trade_no":"LX20261206...","trade_status":"TRADE_SUCCESS","money":"29.90"}`,
	},
	{
		Kind: "codepay", Category: "payment_aggregator", Name: "码支付 / V免签 (CodePay / VMQ)",
		ShortDesc: "个人收款码监控。下单时的 param 必须等于这里的商品编码，签名密钥填 V免签 后台的通讯密钥。",
		Status:    "webhook_ready", SignMethod: "MD5 (payId + param + type + price + reallyPrice + key)",
		WebhookPath: "/api/v1/webhooks/payment/codepay/{id}",
		Fields:      []string{"endpointUrl", "webhookSecret", "skuMap"},
		SampleJSON:  `GET ?payId=20260001&param=pro-30d&type=1&price=29.90&reallyPrice=29.90&sign=…`,
	},
	{
		Kind: "stripe", Category: "payment_aggregator", Name: "Stripe Checkout / Billing",
		ShortDesc: "一次性付款（Checkout 与付款链接）。不支持自动续费订阅。",
		Status:    "webhook_ready", SignMethod: "Stripe-Signature (t=...,v1=HMAC-SHA256)",
		WebhookPath: "/api/v1/webhooks/payment/stripe/{id}",
		Fields:      []string{"secret", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"id":"evt_…","type":"checkout.session.completed","data":{"object":{"id":"cs_…","mode":"payment","payment_status":"paid","payment_link":"plink_…","currency":"usd","amount_subtotal":2990}}}`,
	},
	{
		Kind: "lemonsqueezy", Category: "payment_aggregator", Name: "Lemon Squeezy (MoR)",
		ShortDesc: "一次性付款。官方已停止新注册，并公告将在 2027 年 3 月 31 日关闭。",
		Status:    "webhook_ready", SignMethod: "X-Signature (HMAC-SHA256 hex)",
		WebhookPath: "/api/v1/webhooks/payment/lemonsqueezy/{id}",
		Fields:      []string{"merchantId", "secret", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"meta":{"event_name":"order_created"},"data":{"type":"orders","id":"1","attributes":{"store_id":1,"status":"paid","currency":"USD","subtotal":2990,"total":2990,"first_order_item":{"variant_id":1}}}}`,
	},
	{
		Kind: "paddle", Category: "payment_aggregator", Name: "Paddle Billing",
		ShortDesc: "一次性付款。不支持自动续费订阅。",
		Status:    "webhook_ready", SignMethod: "Paddle-Signature (ts=...;h1=HMAC-SHA256)",
		WebhookPath: "/api/v1/webhooks/payment/paddle/{id}",
		Fields:      []string{"secret", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"event_type":"transaction.completed","data":{"id":"txn_…","status":"completed","currency_code":"USD","details":{"line_items":[{"price_id":"pri_…","quantity":1}]}}}`,
	},
	{
		Kind: "custom_webhook", Category: "payment_aggregator", Name: "自定义聚合支付网关",
		ShortDesc: "由你自己的收银台或中转程序按下面的格式签名后发送，同一订单只发放一次。",
		Status:    "webhook_ready", SignMethod: "X-Lunaris-Signature: sha256=HMAC-SHA256(请求体)",
		WebhookPath: "/api/v1/webhooks/payment/custom_webhook/{id}",
		Fields:      []string{"endpointUrl", "merchantId", "secret", "webhookSecret", "fulfillMode", "skuMap"},
		SampleJSON:  `{"externalOrderId":"PAY-20260001","sku":"pro-30d","email":"buyer@example.com","paidAmount":29.9}`,
	},
}

type integrationSKUMap struct {
	SKU           string  `json:"sku"`           // 外部商品编码 / 价格 ID
	Label         string  `json:"label"`         // 备注名
	Kind          string  `json:"kind"`          // plan | credits | reset
	PlanID        string  `json:"planId"`        // kind=plan
	PlanDays      int     `json:"planDays"`      // kind=plan
	Amount        float64 `json:"amount"`        // kind=credits 面额
	PaidAmount    float64 `json:"paidAmount"`    // 每份折合平台币种的实收，只用于收益统计（回调没有金额、或付的是外币时）
	ProductID     string  `json:"productId"`     // 网关商品编号：Stripe price_/plink_、Lemon Squeezy variant 编号、Paddle pri_；空 = 用 SKU
	Currency      string  `json:"currency"`      // 售价币种
	Price         string  `json:"price"`         // 单价（不含另加的税、未打折），如 "9.90"
	AllowDiscount bool    `json:"allowDiscount"` // 用了折扣码也自动发放
}

type integrationRow struct {
	ID            string
	Kind          string
	Category      string
	Name          string
	Enabled       bool
	EndpointURL   string
	MerchantID    string
	SecretEnc     []byte
	WebhookSecret []byte
	FulfillMode   string
	Config        json.RawMessage
	SKUMap        []integrationSKUMap
	LastEventAt   *time.Time
	LastStatus    string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

func (s *Server) integrationBaseURL(r *http.Request) string {
	ctx := r.Context()
	if ps := s.paySettings(ctx); strings.TrimSpace(ps.PublicBaseURL) != "" {
		return strings.TrimRight(strings.TrimSpace(ps.PublicBaseURL), "/")
	}
	if b := s.brandConfig(ctx); b != nil {
		if u, _ := b["siteUrl"].(string); strings.TrimSpace(u) != "" {
			return strings.TrimRight(strings.TrimSpace(u), "/")
		}
	}
	scheme := "https"
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = strings.Split(proto, ",")[0]
	} else if r.TLS == nil && (strings.HasPrefix(r.Host, "localhost") || strings.HasPrefix(r.Host, "127.0.0.1")) {
		scheme = "http"
	}
	return scheme + "://" + r.Host
}

func integrationWebhookURL(base, category, kind, id string) string {
	if kind == "epay" {
		return base + "/api/v1/payments/notify/epay"
	}
	if category == "card_platform" {
		return base + "/api/v1/webhooks/card-platform/" + id
	}
	return base + "/api/v1/webhooks/payment/" + kind + "/" + id
}

func (row *integrationRow) json(base string) map[string]any {
	var cfg map[string]any
	_ = json.Unmarshal(row.Config, &cfg)
	if cfg == nil {
		cfg = map[string]any{}
	}
	skus := row.SKUMap
	if skus == nil {
		skus = []integrationSKUMap{}
	}
	problems := []string{} // 会让付款转为待处理的配置问题
	for i := range skus {
		if p := skus[i].problem(row.Kind); p != "" {
			problems = append(problems, p)
		}
	}
	if len(row.WebhookSecret) == 0 && (apiKinds[row.Kind] || len(row.SecretEnc) == 0) {
		problems = append(problems, "没有配置签名密钥")
	}
	if row.Kind == "lemonsqueezy" && row.MerchantID == "" {
		problems = append(problems, "没有填写店铺编号，无法确认是不是你的店铺")
	}
	return map[string]any{
		"id":               row.ID,
		"kind":             row.Kind,
		"category":         row.Category,
		"name":             row.Name,
		"enabled":          row.Enabled,
		"endpointUrl":      row.EndpointURL,
		"merchantId":       row.MerchantID,
		"hasSecret":        len(row.SecretEnc) > 0,
		"hasWebhookSecret": len(row.WebhookSecret) > 0,
		"fulfillMode":      row.FulfillMode,
		"config":           cfg,
		"skuMap":           skus,
		"problems":         problems,
		"webhookUrl":       integrationWebhookURL(base, row.Category, row.Kind, row.ID),
		"lastEventAt":      row.LastEventAt,
		"lastStatus":       row.LastStatus,
		"createdAt":        row.CreatedAt,
		"updatedAt":        row.UpdatedAt,
	}
}

// adaptersFor：按回复语言翻译说明。
func adaptersFor(w http.ResponseWriter) []integrationAdapterSpec {
	out := append([]integrationAdapterSpec(nil), integrationAdapters...)
	for i := range out {
		out[i].Name, out[i].ShortDesc, out[i].SignMethod = i18n.For(w, out[i].Name), i18n.For(w, out[i].ShortDesc), i18n.For(w, out[i].SignMethod)
	}
	return out
}

func adapterByKind(kind string) (*integrationAdapterSpec, bool) {
	for i := range integrationAdapters {
		if integrationAdapters[i].Kind == kind {
			return &integrationAdapters[i], true
		}
	}
	return nil, false
}

func scanIntegration(scan func(dest ...any) error) (*integrationRow, error) {
	row := &integrationRow{}
	var skuRaw []byte
	if err := scan(&row.ID, &row.Kind, &row.Category, &row.Name, &row.Enabled, &row.EndpointURL, &row.MerchantID,
		&row.SecretEnc, &row.WebhookSecret, &row.FulfillMode, &row.Config, &skuRaw,
		&row.LastEventAt, &row.LastStatus, &row.CreatedAt, &row.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(skuRaw, &row.SKUMap)
	return row, nil
}

const integrationCols = `id::text, kind, category, name, enabled, endpoint_url, merchant_id, secret_enc, webhook_secret_enc, fulfill_mode, config, sku_map, last_event_at, last_status, created_at, updated_at`

// listIntegrationAdapters：GET /platform/integrations/adapters
func (s *Server) listIntegrationAdapters(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"data": adaptersFor(w), "baseUrl": s.integrationBaseURL(r)})
}

// listIntegrations：GET /platform/integrations
func (s *Server) listIntegrations(w http.ResponseWriter, r *http.Request) {
	base := s.integrationBaseURL(r)
	rows, err := s.DB.Query(r.Context(), `SELECT `+integrationCols+` FROM payment_integrations ORDER BY category ASC, created_at DESC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取对接列表失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		row, err := scanIntegration(rows.Scan)
		if err == nil {
			out = append(out, trFields(w, row.json(base), "problems"))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "adapters": adaptersFor(w), "baseUrl": base})
}

type integrationInput struct {
	Kind          string              `json:"kind"`
	Name          string              `json:"name"`
	Enabled       *bool               `json:"enabled"`
	EndpointURL   *string             `json:"endpointUrl"`
	MerchantID    *string             `json:"merchantId"`
	Secret        *string             `json:"secret"`
	WebhookSecret *string             `json:"webhookSecret"`
	FulfillMode   *string             `json:"fulfillMode"`
	Config        map[string]any      `json:"config"`
	SKUMap        []integrationSKUMap `json:"skuMap"`
}

func validateSKUMap(kind string, items []integrationSKUMap) string {
	if len(items) > 200 {
		return "商品最多 200 个"
	}
	seen := map[string]bool{}
	for i := range items {
		it := &items[i]
		it.SKU, it.ProductID, it.PlanID = strings.TrimSpace(it.SKU), strings.TrimSpace(it.ProductID), strings.TrimSpace(it.PlanID)
		it.Currency, it.Price = strings.ToUpper(strings.TrimSpace(it.Currency)), strings.TrimSpace(it.Price)
		if it.SKU == "" {
			return "SKU 编码不能为空"
		}
		if len(it.SKU) > 100 || len(it.ProductID) > 100 {
			return "SKU 编码或商品编号过长"
		}
		keys := []string{"s:" + strings.ToLower(it.SKU)}
		if it.ProductID != "" {
			keys = append(keys, "p:"+it.ProductID)
		}
		for _, k := range keys {
			if seen[k] {
				return "SKU 编码或商品编号重复：" + k[2:]
			}
			seen[k] = true
		}
		if it.Currency != "" && !currencyRe.MatchString(it.Currency) {
			return "币种应为 3 位字母代码，如 USD"
		}
		if it.Price != "" {
			d, ok := minorDigits(kind, it.currency(kind))
			if !ok {
				return "这个币种不支持自动核对：" + it.Currency
			}
			if v, ok := parseMinor(it.Price, d); !ok || v <= 0 {
				return "价格格式不正确：" + trunc(it.Price, 30)
			}
		}
		if it.PaidAmount < 0 || it.PaidAmount > 1e6 || it.Amount < 0 || it.Amount > 1e6 || it.PlanDays > 3650 {
			return "金额或天数超出范围"
		}
		switch it.Kind {
		case "plan":
			if strings.TrimSpace(it.PlanID) == "" || it.PlanDays <= 0 {
				return "套餐 SKU 需指定套餐和有效天数"
			}
		case "credits":
			if it.Amount <= 0 {
				return "积分 SKU 需指定大于 0 的面额"
			}
		case "reset":
		default:
			return "SKU 类型必须是 plan、credits 或 reset"
		}
	}
	return ""
}

// checkIntegration：保存前检查；enabled 时要求能验签。
func checkIntegration(kind, endpointURL, merchantID string) string {
	if endpointURL != "" {
		if u, err := url.Parse(endpointURL); err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" || u.User != nil {
			return "网站地址格式不正确，应形如 https://shop.example.com"
		}
	}
	if kind == "lemonsqueezy" && merchantID != "" && !gatewayIDRe[kind].MatchString(merchantID) {
		return "店铺编号应为数字"
	}
	return ""
}

// createIntegration：POST /platform/integrations
func (s *Server) createIntegration(w http.ResponseWriter, r *http.Request) {
	var in integrationInput
	if !decode(w, r, &in) {
		return
	}
	spec, ok := adapterByKind(strings.TrimSpace(in.Kind))
	if !ok {
		writeErr(w, http.StatusBadRequest, "integration.invalid_kind", "不支持的对接类型")
		return
	}
	if spec.Kind == "epay" {
		writeErr(w, http.StatusBadRequest, "integration.invalid_kind", "易支付请在「支付与订单」里添加渠道")
		return
	}
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = spec.Name
	}
	fulfillMode := "issue_code"
	if spec.Category == "payment_aggregator" {
		fulfillMode = "credit_user"
	}
	if in.FulfillMode != nil && (*in.FulfillMode == "issue_code" || *in.FulfillMode == "credit_user") {
		fulfillMode = *in.FulfillMode
	}
	if msg := validateSKUMap(spec.Kind, in.SKUMap); msg != "" {
		writeErr(w, http.StatusBadRequest, "integration.invalid_sku", msg)
		return
	}
	var secEnc, whEnc []byte
	if in.Secret != nil && strings.TrimSpace(*in.Secret) != "" {
		secEnc = s.Vault.Seal(strings.TrimSpace(*in.Secret))
	}
	// 若未手填 webhookSecret，自动生成一个 32 字节随机密钥并返回一次
	generatedSecret := ""
	if in.WebhookSecret != nil && strings.TrimSpace(*in.WebhookSecret) != "" {
		whEnc = s.Vault.Seal(strings.TrimSpace(*in.WebhookSecret))
	} else if !strictKinds[spec.Kind] { // 支付网关的密钥由网关给出，不能自己生成
		generatedSecret = "lxwh_" + randToken(24)
		whEnc = s.Vault.Seal(generatedSecret)
	}
	enabled := false
	if in.Enabled != nil {
		enabled = *in.Enabled
	}
	endpointURL, merchantID := "", ""
	if in.EndpointURL != nil {
		endpointURL = strings.TrimSpace(*in.EndpointURL)
	}
	if in.MerchantID != nil {
		merchantID = strings.TrimSpace(*in.MerchantID)
	}
	if msg := checkIntegration(spec.Kind, endpointURL, merchantID); msg != "" {
		writeErr(w, http.StatusBadRequest, "integration.invalid", msg)
		return
	}
	cfgBytes, _ := json.Marshal(in.Config)
	if len(cfgBytes) == 0 || string(cfgBytes) == "null" {
		cfgBytes = []byte("{}")
	}
	skuBytes, _ := json.Marshal(in.SKUMap)
	if len(skuBytes) == 0 || string(skuBytes) == "null" {
		skuBytes = []byte("[]")
	}

	row, err := scanIntegration(s.DB.QueryRow(r.Context(), `
		INSERT INTO payment_integrations (kind, category, name, enabled, endpoint_url, merchant_id, secret_enc, webhook_secret_enc, fulfill_mode, config, sku_map)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) RETURNING `+integrationCols,
		spec.Kind, spec.Category, name, enabled, endpointURL, merchantID, secEnc, whEnc, fulfillMode, cfgBytes, skuBytes).Scan)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建对接失败")
		return
	}
	s.audit(r, "integration.create", "payment_integration", row.ID, map[string]any{"kind": row.Kind, "name": row.Name})
	out := trFields(w, row.json(s.integrationBaseURL(r)), "problems")
	if generatedSecret != "" {
		out["generatedWebhookSecret"] = generatedSecret
	}
	writeJSON(w, http.StatusCreated, out)
}

// patchIntegration：PATCH /platform/integrations/{id}
func (s *Server) patchIntegration(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "ID 无效")
		return
	}
	cur, err := scanIntegration(s.DB.QueryRow(r.Context(), `SELECT `+integrationCols+` FROM payment_integrations WHERE id=$1::uuid`, id).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "integration.not_found", "对接配置不存在")
		return
	}
	var in integrationInput
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Name) != "" {
		cur.Name = strings.TrimSpace(in.Name)
	}
	if in.Enabled != nil {
		cur.Enabled = *in.Enabled
	}
	if in.EndpointURL != nil {
		cur.EndpointURL = strings.TrimSpace(*in.EndpointURL)
	}
	if in.MerchantID != nil {
		cur.MerchantID = strings.TrimSpace(*in.MerchantID)
	}
	if in.Secret != nil && strings.TrimSpace(*in.Secret) != "" {
		cur.SecretEnc = s.Vault.Seal(strings.TrimSpace(*in.Secret))
	}
	if in.WebhookSecret != nil && strings.TrimSpace(*in.WebhookSecret) != "" {
		cur.WebhookSecret = s.Vault.Seal(strings.TrimSpace(*in.WebhookSecret))
	}
	if in.FulfillMode != nil && (*in.FulfillMode == "issue_code" || *in.FulfillMode == "credit_user") {
		cur.FulfillMode = *in.FulfillMode
	}
	if in.Config != nil {
		cur.Config, _ = json.Marshal(in.Config)
	}
	if in.SKUMap != nil {
		if msg := validateSKUMap(cur.Kind, in.SKUMap); msg != "" {
			writeErr(w, http.StatusBadRequest, "integration.invalid_sku", msg)
			return
		}
		cur.SKUMap = in.SKUMap
	}
	if msg := checkIntegration(cur.Kind, cur.EndpointURL, cur.MerchantID); msg != "" {
		writeErr(w, http.StatusBadRequest, "integration.invalid", msg)
		return
	}
	skuBytes, _ := json.Marshal(cur.SKUMap)
	if len(skuBytes) == 0 || string(skuBytes) == "null" {
		skuBytes = []byte("[]")
	}
	row, err := scanIntegration(s.DB.QueryRow(r.Context(), `
		UPDATE payment_integrations
		SET name=$2, enabled=$3, endpoint_url=$4, merchant_id=$5, secret_enc=$6, webhook_secret_enc=$7, fulfill_mode=$8, config=$9, sku_map=$10, updated_at=now()
		WHERE id=$1::uuid RETURNING `+integrationCols,
		id, cur.Name, cur.Enabled, cur.EndpointURL, cur.MerchantID, cur.SecretEnc, cur.WebhookSecret, cur.FulfillMode, cur.Config, skuBytes).Scan)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "更新对接失败")
		return
	}
	s.audit(r, "integration.update", "payment_integration", id, map[string]any{"name": row.Name, "enabled": row.Enabled})
	writeJSON(w, http.StatusOK, trFields(w, row.json(s.integrationBaseURL(r)), "problems"))
}

// deleteIntegration：DELETE /platform/integrations/{id}
func (s *Server) deleteIntegration(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "ID 无效")
		return
	}
	// 有订单的对接只能停用：订单记录是判断“这笔有没有发过货”的依据，删掉后网关重发就会再发一次
	var orders int
	if err := s.DB.QueryRow(r.Context(), `SELECT count(*) FROM integration_orders WHERE integration_id=$1::uuid`, id).Scan(&orders); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if orders > 0 {
		writeErr(w, http.StatusConflict, "integration.has_orders", "这个对接已经有订单记录，不能删除，请改为停用")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM payment_integrations WHERE id=$1::uuid AND NOT EXISTS (SELECT 1 FROM integration_orders WHERE integration_id=$1::uuid)`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "integration.not_found", "对接配置不存在")
		return
	}
	s.audit(r, "integration.delete", "payment_integration", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// testIntegration：POST /platform/integrations/{id}/test —— 检查配置。只读：不产生订单、不发放、不扣款。
func (s *Server) testIntegration(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "ID 无效")
		return
	}
	row, err := scanIntegration(s.DB.QueryRow(ctx, `SELECT `+integrationCols+` FROM payment_integrations WHERE id=$1::uuid`, id).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "integration.not_found", "对接配置不存在")
		return
	}
	hookURL := integrationWebhookURL(s.integrationBaseURL(r), row.Category, row.Kind, row.ID)
	ok := true
	checks := []map[string]any{}
	add := func(level, msg string) { // ok | warn | error
		if level == "error" {
			ok = false
		}
		checks = append(checks, map[string]any{"level": level, "message": i18n.For(w, msg)})
	}
	if row.Enabled {
		add("ok", "对接已启用")
	} else {
		add("error", "对接没有启用，收到的通知会被拒绝")
	}
	secret := s.extSignSecret(row)
	if secret != "" {
		add("ok", "签名密钥已填写；是否与网关一致，要收到第一条通知才能确认")
	} else {
		add("error", "没有配置签名密钥")
	}
	if strings.HasPrefix(hookURL, "https://") {
		add("ok", "回调地址使用 https")
	} else {
		add("error", "回调地址不是 https，请在支付设置里填写网站的公开地址")
	}
	if len(row.SKUMap) == 0 {
		add("error", "还没有配置商品，所有付款都会转为待处理")
	}
	for i := range row.SKUMap {
		m := &row.SKUMap[i]
		p := m.problem(row.Kind)
		if p == "" && m.Kind == "plan" {
			var n int
			if err := s.DB.QueryRow(ctx, `SELECT count(*) FROM plans WHERE audience='personal' AND (id::text=$1 OR slug=$1)`, m.PlanID).Scan(&n); err != nil || n == 0 {
				p = "映射的套餐不存在：" + trunc(m.PlanID, 60)
			}
		}
		if p != "" {
			add("error", p)
		} else {
			add("ok", fmt.Sprintf("商品「%s」配置完整", m.SKU))
		}
	}
	if strictKinds[row.Kind] {
		if s.emailEnabled(ctx) {
			add("ok", "邮件服务已配置，兑换码会发到买家邮箱")
		} else {
			add("warn", "邮件服务没有配置：签发的兑换码只能由你在后台查看后转交")
		}
	}
	if row.Kind == "lemonsqueezy" && row.MerchantID == "" {
		add("error", "没有填写店铺编号，无法确认是不是你的店铺")
	}
	if apiKinds[row.Kind] {
		switch key := s.extAPIKey(row); {
		case key == "" && row.Kind == "stripe":
			add("warn", "没有填写 API 密钥：只有付款链接（plink_…）能自动核对商品，漏掉的通知也不会自动补查")
		case key == "":
			if row.Kind == "paddle" {
				add("warn", "没有填写 API 密钥：Paddle 的通知里没有买家邮箱，兑换码要由你转交，漏掉的通知也不会自动补查")
			} else {
				add("warn", "没有填写 API 密钥：漏掉的通知不会自动补查")
			}
		case row.Kind == "paddle" && row.cfg().TestMode:
			add("warn", "测试模式下不检查 Paddle 的 API 密钥，也不自动补查")
		default:
			if _, _, err := s.extPage(ctx, row, key, time.Now(), 1, 1, ""); err != nil {
				add("error", "API 密钥检查失败："+i18n.For(w, err.Error()))
			} else {
				add("ok", "API 密钥可用")
			}
		}
	}
	if row.cfg().TestMode {
		add("warn", "现在只接收测试付款，正式付款会转为待处理")
	}
	if row.cfg().AllowPlainSecret && row.Category == "card_platform" || row.cfg().AllowPlainSecret && row.Kind == "custom_webhook" {
		add("warn", "允许在请求头里直接传密钥，建议改用 X-Lunaris-Signature 后关闭")
	}
	out := map[string]any{"ok": ok, "checks": checks, "webhookUrl": hookURL, "hasSecret": secret != "", "skuCount": len(row.SKUMap)}
	if !strictKinds[row.Kind] && secret != "" { // 由管理员自己的服务器签名的回调：给一个可以照抄的例子
		sku, amount := "pro-30d", 29.9
		if len(row.SKUMap) > 0 {
			sku, amount = row.SKUMap[0].SKU, row.SKUMap[0].PaidAmount
		}
		sample, _ := json.Marshal(map[string]any{"externalOrderId": fmt.Sprintf("TEST-%d", time.Now().Unix()), "sku": sku, "email": "user@example.com", "quantity": 1, "paidAmount": amount})
		out["sampleBody"], out["sampleSig"] = string(sample), "sha256="+hmacHex(secret, sample)
	}
	status := "self_test_ok"
	if !ok {
		status = "self_test_failed"
	}
	_, _ = s.DB.Exec(ctx, `UPDATE payment_integrations SET last_status=$2 WHERE id=$1::uuid`, row.ID, status)
	writeJSON(w, http.StatusOK, out)
}

// listIntegrationEvents：GET /platform/integrations/{id}/events
func (s *Server) listIntegrationEvents(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "ID 无效")
		return
	}
	rows, err := s.DB.Query(r.Context(), `
		SELECT id, external_order_id, event_type, status, verified, remote_ip, payload, response, result, created_at
		FROM integration_events WHERE integration_id=$1::uuid ORDER BY id DESC LIMIT 50`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取回调日志失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var eid int64
		var oid, et, st, ip, res string
		var ver bool
		var payload, resp json.RawMessage
		var at time.Time
		if rows.Scan(&eid, &oid, &et, &st, &ver, &ip, &payload, &resp, &res, &at) == nil {
			out = append(out, map[string]any{
				"id": eid, "externalOrderId": oid, "eventType": et, "status": st,
				"verified": ver, "ip": ip, "payload": payload, "response": resp, "result": trReason(w, res), "createdAt": at,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

var jsonEscapeRe = regexp.MustCompile(`\\(?:u0000|.)`)

// jsonbSafe 把合法 JSON 整理成 PostgreSQL jsonb 能存的写法：无效 UTF-8、孤立代理对与 \u0000 换成 U+FFFD。
func jsonbSafe(raw []byte) []byte {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) != nil {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return jsonEscapeRe.ReplaceAllFunc(out, func(m []byte) []byte {
		if string(m) == `\u0000` {
			return []byte(`\ufffd`)
		}
		return m
	})
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch x := v.(type) {
			case string:
				if strings.TrimSpace(x) != "" {
					return strings.TrimSpace(x)
				}
			case float64:
				return strconv.FormatFloat(x, 'f', -1, 64)
			}
		}
	}
	return ""
}

func firstNum(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if v, ok := m[k]; ok && v != nil {
			switch x := v.(type) {
			case float64:
				if x > 0 {
					return x
				}
			case string:
				if f, err := strconv.ParseFloat(strings.TrimSpace(x), 64); err == nil && f > 0 {
					return f
				}
			}
		}
	}
	return 0
}
