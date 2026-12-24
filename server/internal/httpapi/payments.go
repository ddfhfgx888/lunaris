package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
	"github.com/lunaris-ai/lunaris/server/internal/payment"
)

// 在线支付（易支付 Epay V1 / MD5）：支付渠道、价目表、购买设置（迁移 00042，见 api/CHANGES.md 第 71 节）。
//
//   - 支付渠道：网关地址、商户号 pid、商户密钥（Vault 加密，只写不读，不进日志 / 审计 / 响应）、开放的支付方式、下单方式（mapi / submit）。
//   - 价目表：售价（人民币分）、套餐订阅 / 积分包 / 重置卡；全部由管理员设置，初始为空；“示例价目”只生成禁用的占位模板。
//   - 订单、回调、发放、对账、退款见 payments_orders.go / payments_admin.go。
//
// 金额：订单一律用整数“分”；发放的额度是平台币种微单位（face / bonus）。收益页把订单实收按 1 分 = 10000 微单位折算（平台币种为 CNY 时精确）。

const (
	microPerCent   = 10_000
	keyPayments    = "payments"
	payNotifyPath  = "/api/v1/payments/notify/epay"
	payReturnPath  = "/api/v1/payments/return/"
	payHTTPTimeout = 15 * time.Second
)

// 价目类型
const (
	kindPlanSub = "plan_subscription"
	kindCredits = "credits_pack"
	kindReset   = "reset_card"
)

const defaultPayNotice = "积分 7 天内未使用可申请退款，套餐订阅不退。\n本站暂不提供发票。\n支付遇到问题（已扣款未到账等）请联系管理员并提供订单号。"

// paySettings 是平台设置 payments（只通过 /platform/payments/settings 读写）。
type paySettings struct {
	Notice             string `json:"notice"`             // 购买须知（展示用，后台可编辑）
	PublicBaseURL      string `json:"publicBaseUrl"`      // 回调 / 跳转用的站点根地址，如 https://chat.example.com；空 = 用 brand.siteUrl 或请求地址推导
	OrderExpireMinutes int    `json:"orderExpireMinutes"` // 订单有效期，默认 30
	PerMinute          int    `json:"perMinute"`          // 每用户每分钟下单数，默认 5
	PerDay             int    `json:"perDay"`             // 每用户每天下单数，默认 30
	MaxPending         int    `json:"maxPending"`         // 每用户同时未支付订单上限，默认 3
}

func defaultPaySettings() paySettings {
	return paySettings{Notice: defaultPayNotice, OrderExpireMinutes: 30, PerMinute: 5, PerDay: 30, MaxPending: 3}
}

func (s *Server) paySettings(ctx context.Context) paySettings {
	p := defaultPaySettings()
	var raw json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, keyPayments).Scan(&raw) == nil {
		var in paySettings
		if json.Unmarshal(raw, &in) == nil {
			p.Notice, p.PublicBaseURL = in.Notice, in.PublicBaseURL
			if in.OrderExpireMinutes > 0 {
				p.OrderExpireMinutes = in.OrderExpireMinutes
			}
			if in.PerMinute > 0 {
				p.PerMinute = in.PerMinute
			}
			if in.PerDay > 0 {
				p.PerDay = in.PerDay
			}
			if in.MaxPending > 0 {
				p.MaxPending = in.MaxPending
			}
		}
	}
	return p
}

// ---------- 渠道 ----------

type payChanOpts struct {
	Protocol      string   `json:"protocol"`      // v1（MD5）；v2（RSA）待支持
	PayMode       string   `json:"payMode"`       // mapi（默认）| submit
	VerifyByQuery *bool    `json:"verifyByQuery"` // 回调验签后再查单确认（默认开）
	RefundAPI     bool     `json:"refundApi"`     // 允许调用 act=refund（需商户在网关后台开通）
	RefundOK      string   `json:"refundOk"`      // act=refund 表示成功的 code：auto（默认）| 0 | 1
	NotifyIPAllow []string `json:"notifyIpAllow"` // 回调来源 IP 白名单（空 = 不限；验签才是主防线）
}

func (o payChanOpts) verifyByQuery() bool { return o.VerifyByQuery == nil || *o.VerifyByQuery }

type payChannel struct {
	ID, Provider, Name, GatewayURL, PID, KeyEnc, SignType, FeeNote string
	Methods                                                        []string
	Enabled                                                        bool
	Opts                                                           payChanOpts
	Sort                                                           int
	CreatedAt, UpdatedAt                                           time.Time
}

const payChanCols = `id::text, provider, name, gateway_url, pid, key_enc, sign_type, fee_note, methods, enabled, options, sort, created_at, updated_at`

func scanPayChan(row pgx.Row) (*payChannel, error) {
	var c payChannel
	var opts json.RawMessage
	if err := row.Scan(&c.ID, &c.Provider, &c.Name, &c.GatewayURL, &c.PID, &c.KeyEnc, &c.SignType, &c.FeeNote, &c.Methods, &c.Enabled, &opts, &c.Sort, &c.CreatedAt, &c.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal(opts, &c.Opts)
	if c.Opts.PayMode == "" {
		c.Opts.PayMode = "mapi"
	}
	if c.Opts.RefundOK == "" {
		c.Opts.RefundOK = "auto"
	}
	if c.Opts.Protocol == "" {
		c.Opts.Protocol = "v1"
	}
	return &c, nil
}

func (s *Server) loadPayChan(ctx context.Context, id string) (*payChannel, error) {
	return scanPayChan(s.DB.QueryRow(ctx, `SELECT `+payChanCols+` FROM payment_channels WHERE id::text=$1`, id))
}

// payProvider 用渠道配置构造适配器（解密商户密钥；只在内存里用）。
func (s *Server) payProvider(c *payChannel) (payment.Provider, error) {
	key, ok := s.unseal(c.KeyEnc)
	if !ok || key == "" {
		return nil, errors.New("商户密钥未设置")
	}
	if c.GatewayURL == "" || c.PID == "" {
		return nil, errors.New("网关地址或商户号未设置")
	}
	return &payment.Epay{Gateway: c.GatewayURL, PID: c.PID, Key: key, PayMode: c.Opts.PayMode, MethodList: c.Methods, RefundAPI: c.Opts.RefundAPI, RefundOK: c.Opts.RefundOK,
		HTTP: netguard.Client(payHTTPTimeout, s.AllowPrivateNet)}, nil
}

// activePayChan：开放了 method 的启用渠道（按 sort 取第一个）。
func (s *Server) activePayChan(ctx context.Context, method string) *payChannel {
	c, err := scanPayChan(s.DB.QueryRow(ctx, `SELECT `+payChanCols+` FROM payment_channels
		WHERE enabled AND $1 = ANY(methods) AND key_enc<>'' AND gateway_url<>'' AND pid<>'' ORDER BY sort, created_at LIMIT 1`, method))
	if err != nil {
		return nil
	}
	return c
}

// enabledPayMethods：所有启用渠道开放的支付方式（去重，按 alipay、wxpay 顺序）。
func (s *Server) enabledPayMethods(ctx context.Context) []string {
	out := []string{}
	if s.billingCfg(ctx).Disabled { // 计费关闭时不卖任何东西
		return out
	}
	for _, m := range []string{payment.MethodAlipay, payment.MethodWxpay} {
		if s.activePayChan(ctx, m) != nil {
			out = append(out, m)
		}
	}
	return out
}

func (c *payChannel) json(notifyURL string) map[string]any {
	ips := c.Opts.NotifyIPAllow
	if ips == nil {
		ips = []string{}
	}
	return map[string]any{"id": c.ID, "provider": c.Provider, "name": c.Name, "gatewayUrl": c.GatewayURL, "pid": c.PID, "keySet": c.KeyEnc != "",
		"signType": c.SignType, "methods": c.Methods, "enabled": c.Enabled, "feeNote": c.FeeNote, "sort": c.Sort,
		"protocol": c.Opts.Protocol, "payMode": c.Opts.PayMode, "verifyByQuery": c.Opts.verifyByQuery(), "refundApi": c.Opts.RefundAPI, "refundOk": c.Opts.RefundOK, "notifyIpAllow": ips,
		"notifyUrl": notifyURL, "createdAt": c.CreatedAt, "updatedAt": c.UpdatedAt}
}

// payBaseURL：回调 / 跳转用的站点根地址（不含末尾 /）。优先 payments.publicBaseUrl，其次 brand.siteUrl 的源，最后按请求推导。
func (s *Server) payBaseURL(ctx context.Context, r *http.Request) string {
	if b := strings.TrimRight(strings.TrimSpace(s.paySettings(ctx).PublicBaseURL), "/"); b != "" {
		return b
	}
	if su := s.siteURL(ctx); su != "" {
		if u, err := url.Parse(su); err == nil && u.Scheme != "" && u.Host != "" {
			return u.Scheme + "://" + u.Host
		}
	}
	if r == nil {
		return ""
	}
	return strings.TrimSuffix(defaultRedirectURI(r, "x"), "/api/v1/auth/oauth/x/callback")
}

func (s *Server) validGatewayURL(raw string) (string, string) {
	u := payment.NormalizeGateway(raw)
	if u == "" {
		return "", ""
	}
	p, err := url.Parse(u)
	if err != nil || p.Host == "" || p.User != nil || p.RawQuery != "" || p.Fragment != "" {
		return "", "网关地址格式不正确，应形如 https://pay.example.com"
	}
	if p.Scheme != "https" && !(s.AllowPrivateNet && p.Scheme == "http") {
		return "", "网关地址必须是 https://（查单 / 退款请求里带商户密钥）"
	}
	return u, ""
}

var validPayMethods = map[string]bool{payment.MethodAlipay: true, payment.MethodWxpay: true}

type payChanIn struct {
	Name          *string   `json:"name"`
	GatewayURL    *string   `json:"gatewayUrl"`
	PID           *string   `json:"pid"`
	Key           *string   `json:"key"`
	ClearKey      bool      `json:"clearKey"`
	Methods       *[]string `json:"methods"`
	Enabled       *bool     `json:"enabled"`
	FeeNote       *string   `json:"feeNote"`
	Sort          *int      `json:"sort"`
	Protocol      *string   `json:"protocol"`
	PayMode       *string   `json:"payMode"`
	VerifyByQuery *bool     `json:"verifyByQuery"`
	RefundAPI     *bool     `json:"refundApi"`
	RefundOK      *string   `json:"refundOk"`
	NotifyIPAllow *[]string `json:"notifyIpAllow"`
}

// applyPayChanIn 把请求合并进渠道；返回中文错误与“密钥是否被修改”。
func (s *Server) applyPayChanIn(c *payChannel, in payChanIn) (string, bool) {
	keyChanged := false
	if in.Name != nil {
		c.Name = strings.TrimSpace(*in.Name)
	}
	if c.Name == "" || len([]rune(c.Name)) > 60 {
		return "名称不能为空，最长 60 字", false
	}
	if in.GatewayURL != nil {
		u, msg := s.validGatewayURL(*in.GatewayURL)
		if msg != "" {
			return msg, false
		}
		c.GatewayURL = u
	}
	if in.PID != nil {
		c.PID = strings.TrimSpace(*in.PID)
		if len(c.PID) > 64 || strings.ContainsAny(c.PID, " &=?#") {
			return "商户号格式不正确", false
		}
	}
	if in.Key != nil && strings.TrimSpace(*in.Key) != "" {
		k := strings.TrimSpace(*in.Key)
		if len(k) > 256 {
			return "商户密钥过长", false
		}
		c.KeyEnc, keyChanged = s.seal(k), true
	}
	if in.ClearKey {
		c.KeyEnc, keyChanged = "", true
	}
	if in.Methods != nil {
		ms := []string{}
		seen := map[string]bool{}
		for _, m := range *in.Methods {
			if !validPayMethods[m] {
				return "支付方式只能是 alipay（支付宝）或 wxpay（微信支付）", false
			}
			if !seen[m] {
				seen[m] = true
				ms = append(ms, m)
			}
		}
		c.Methods = ms
	}
	if in.FeeNote != nil {
		c.FeeNote = trunc(strings.TrimSpace(*in.FeeNote), 200)
	}
	if in.Sort != nil {
		c.Sort = *in.Sort
	}
	if in.Protocol != nil {
		if *in.Protocol != "v1" {
			return "目前只支持易支付 V1（MD5 签名）；V2（RSA）待支持", false
		}
		c.Opts.Protocol = *in.Protocol
	}
	if in.PayMode != nil {
		if *in.PayMode != "mapi" && *in.PayMode != "submit" {
			return "下单方式只能是 mapi（接口下单，返回二维码 / 链接）或 submit（页面跳转）", false
		}
		c.Opts.PayMode = *in.PayMode
	}
	if in.VerifyByQuery != nil {
		v := *in.VerifyByQuery
		c.Opts.VerifyByQuery = &v
	}
	if in.RefundAPI != nil {
		c.Opts.RefundAPI = *in.RefundAPI
	}
	if in.RefundOK != nil {
		if *in.RefundOK != "auto" && *in.RefundOK != "0" && *in.RefundOK != "1" {
			return "退款成功代码只能是 auto（自动判断）、0 或 1", false
		}
		c.Opts.RefundOK = *in.RefundOK
	}
	if in.NotifyIPAllow != nil {
		ips := []string{}
		for _, x := range *in.NotifyIPAllow {
			x = strings.TrimSpace(x)
			if x == "" {
				continue
			}
			if !validIPOrCIDR(x) {
				return "回调 IP 白名单格式不正确：" + trunc(x, 40), false
			}
			ips = append(ips, x)
		}
		c.Opts.NotifyIPAllow = ips
	}
	if in.Enabled != nil {
		c.Enabled = *in.Enabled
	}
	if c.Enabled {
		switch {
		case c.GatewayURL == "":
			return "启用前请填写网关地址", false
		case c.PID == "":
			return "启用前请填写商户号", false
		case c.KeyEnc == "":
			return "启用前请填写商户密钥", false
		case len(c.Methods) == 0:
			return "启用前请至少开放一种支付方式", false
		}
	}
	return "", keyChanged
}

func (s *Server) listPayChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT `+payChanCols+` FROM payment_channels ORDER BY sort, created_at`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var list []*payChannel
	for rows.Next() {
		if c, err := scanPayChan(rows); err == nil {
			list = append(list, c)
		}
	}
	rows.Close() // 先还连接再读设置，避免占着一条等另一条
	notify := s.payBaseURL(ctx, r) + payNotifyPath
	out := []map[string]any{}
	for _, c := range list {
		out = append(out, c.json(notify))
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "notifyUrl": notify})
}

func (s *Server) savePayChan(ctx context.Context, c *payChannel) error {
	opts, _ := json.Marshal(c.Opts)
	if c.ID == "" {
		return s.DB.QueryRow(ctx, `INSERT INTO payment_channels (provider,name,gateway_url,pid,key_enc,sign_type,fee_note,methods,enabled,options,sort)
			VALUES ('epay',$1,$2,$3,$4,'MD5',$5,$6,$7,$8,$9) RETURNING id::text`, c.Name, c.GatewayURL, c.PID, c.KeyEnc, c.FeeNote, c.Methods, c.Enabled, opts, c.Sort).Scan(&c.ID)
	}
	_, err := s.DB.Exec(ctx, `UPDATE payment_channels SET name=$2, gateway_url=$3, pid=$4, key_enc=$5, fee_note=$6, methods=$7, enabled=$8, options=$9, sort=$10, updated_at=now()
		WHERE id::text=$1`, c.ID, c.Name, c.GatewayURL, c.PID, c.KeyEnc, c.FeeNote, c.Methods, c.Enabled, opts, c.Sort)
	return err
}

// 审计详情：不含密钥，只记“是否修改了密钥”。
func payChanAudit(c *payChannel, keyChanged bool) map[string]any {
	return map[string]any{"name": c.Name, "gatewayUrl": c.GatewayURL, "pid": c.PID, "methods": c.Methods, "enabled": c.Enabled, "payMode": c.Opts.PayMode,
		"verifyByQuery": c.Opts.verifyByQuery(), "refundApi": c.Opts.RefundAPI, "keyChanged": keyChanged}
}

func (s *Server) createPayChannel(w http.ResponseWriter, r *http.Request) {
	var in payChanIn
	if !decode(w, r, &in) {
		return
	}
	c := &payChannel{Provider: "epay", SignType: "MD5", Methods: []string{payment.MethodAlipay, payment.MethodWxpay}, Opts: payChanOpts{Protocol: "v1", PayMode: "mapi", RefundOK: "auto"}}
	if in.Name == nil {
		n := "易支付"
		in.Name = &n
	}
	msg, keyChanged := s.applyPayChanIn(c, in)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "payment.invalid", msg)
		return
	}
	if err := s.savePayChan(r.Context(), c); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "payment.channel_create", "payment_channel", c.ID, payChanAudit(c, keyChanged))
	c, _ = s.loadPayChan(r.Context(), c.ID)
	writeJSON(w, http.StatusCreated, c.json(s.payBaseURL(r.Context(), r)+payNotifyPath))
}

func (s *Server) patchPayChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.loadPayChan(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "payment.channel_not_found", "支付渠道不存在")
		return
	}
	var in payChanIn
	if !decode(w, r, &in) {
		return
	}
	msg, keyChanged := s.applyPayChanIn(c, in)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "payment.invalid", msg)
		return
	}
	if err := s.savePayChan(ctx, c); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "payment.channel_update", "payment_channel", c.ID, payChanAudit(c, keyChanged))
	c, _ = s.loadPayChan(ctx, c.ID)
	writeJSON(w, http.StatusOK, c.json(s.payBaseURL(ctx, r)+payNotifyPath))
}

func (s *Server) deletePayChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	var n int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM payment_orders WHERE channel_id::text=$1`, id).Scan(&n)
	if n > 0 {
		writeErr(w, http.StatusConflict, "payment.channel_in_use", "该渠道已有订单，不能删除；请改为停用")
		return
	}
	tag, err := s.DB.Exec(ctx, `DELETE FROM payment_channels WHERE id::text=$1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "payment.channel_not_found", "支付渠道不存在")
		return
	}
	s.audit(r, "payment.channel_delete", "payment_channel", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// testPayChannel：POST /platform/payments/channels/{id}/test —— 调用商户信息接口（api.php?act=query）检查网关地址、商户号与密钥。不返回密钥。
func (s *Server) testPayChannel(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.loadPayChan(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "payment.channel_not_found", "支付渠道不存在")
		return
	}
	out := map[string]any{"ok": false, "notifyUrl": s.payBaseURL(ctx, r) + payNotifyPath}
	p, err := s.payProvider(c)
	if err != nil {
		out["message"] = err.Error()
		writeJSON(w, http.StatusOK, out)
		return
	}
	tctx, cancel := context.WithTimeout(ctx, payHTTPTimeout)
	defer cancel()
	res, err := p.Probe(tctx)
	if err != nil {
		out["message"] = err.Error()
	} else {
		out["ok"], out["message"], out["merchant"] = res.OK, res.Msg, res.Fields
		if !res.OK && res.Msg == "" {
			out["message"] = "网关返回失败（请检查商户号与密钥）"
		} else if res.OK && res.Msg == "" {
			out["message"] = "连接成功"
		}
	}
	s.audit(r, "payment.channel_test", "payment_channel", c.ID, map[string]any{"ok": out["ok"]})
	writeJSON(w, http.StatusOK, out)
}

// ---------- 购买设置 ----------

func (s *Server) getPaySettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := s.paySettings(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"notice": p.Notice, "publicBaseUrl": p.PublicBaseURL, "orderExpireMinutes": p.OrderExpireMinutes,
		"perMinute": p.PerMinute, "perDay": p.PerDay, "maxPending": p.MaxPending, "effectiveBaseUrl": s.payBaseURL(ctx, r),
		"notifyUrl": s.payBaseURL(ctx, r) + payNotifyPath, "defaultNotice": defaultPayNotice})
}

func (s *Server) putPaySettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	p := s.paySettings(ctx)
	var in struct {
		Notice             *string `json:"notice"`
		PublicBaseURL      *string `json:"publicBaseUrl"`
		OrderExpireMinutes *int    `json:"orderExpireMinutes"`
		PerMinute          *int    `json:"perMinute"`
		PerDay             *int    `json:"perDay"`
		MaxPending         *int    `json:"maxPending"`
	}
	if !decode(w, r, &in) {
		return
	}
	bad := func(msg string) { writeErr(w, http.StatusBadRequest, "payment.invalid", msg) }
	if in.Notice != nil {
		if len([]rune(*in.Notice)) > 4000 {
			bad("购买须知最长 4000 字")
			return
		}
		p.Notice = *in.Notice
	}
	if in.PublicBaseURL != nil {
		v := strings.TrimRight(strings.TrimSpace(*in.PublicBaseURL), "/")
		if v != "" {
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path != "" || u.RawQuery != "" {
				bad("站点地址应形如 https://lunaris.example.com（不含路径）")
				return
			}
		}
		p.PublicBaseURL = v
	}
	for _, x := range []struct {
		v        *int
		dst      *int
		min, max int
		name     string
	}{{in.OrderExpireMinutes, &p.OrderExpireMinutes, 5, 1440, "订单有效期（分钟）"}, {in.PerMinute, &p.PerMinute, 1, 60, "每分钟下单数"},
		{in.PerDay, &p.PerDay, 1, 1000, "每天下单数"}, {in.MaxPending, &p.MaxPending, 1, 20, "未支付订单上限"}} {
		if x.v != nil {
			if *x.v < x.min || *x.v > x.max {
				bad(x.name + "超出范围")
				return
			}
			*x.dst = *x.v
		}
	}
	if err := s.saveSetting(ctx, keyPayments, p); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "payment.settings_update", "setting", keyPayments, map[string]any{"publicBaseUrl": p.PublicBaseURL, "orderExpireMinutes": p.OrderExpireMinutes,
		"perMinute": p.PerMinute, "perDay": p.PerDay, "maxPending": p.MaxPending, "noticeChanged": in.Notice != nil})
	s.getPaySettings(w, r)
}
