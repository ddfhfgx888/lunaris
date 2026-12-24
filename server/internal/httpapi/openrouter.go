package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// OpenRouter 上游（upstream_type = openrouter）。事实依据见 docs/openrouter-notes.md：
//   - 请求头：HTTP-Referer（站点地址，可选）与 X-Title / X-OpenRouter-Title（应用名，可选）；
//   - 请求体：provider 对象（provider 路由偏好）；usage:{include:true}（文档称已弃用、现总是返回 usage.cost，保留无害）；
//   - usage.cost：本次实际扣费（OpenRouter 额度，1 额度 = 1 美元），直接记为上游实际花费（精确匹配，无需拉日志）；
//   - GET {base}/models：公开的模型与价格目录（价格为“美元 / token”的字符串）；
//   - GET {base}/credits（需要管理密钥）或 GET {base}/key：余额。

const upOpenRouter = "openrouter"

var validUpstreamTypes = []string{"openai", "newapi", "oneapi", upOpenRouter}

// ---------- provider 偏好 ----------

// orMaxPrice：最高单价（美元 / 百万 tokens），超过的上游不会被使用。
type orMaxPrice struct {
	Prompt     *float64 `json:"prompt,omitempty"`
	Completion *float64 `json:"completion,omitempty"`
}

// orProvider 是 OpenRouter 请求体里的 provider 对象（字段名与 OpenRouter 一致）。所有字段可选，零值 = 不限制。
type orProvider struct {
	Order             []string    `json:"order,omitempty"`
	Only              []string    `json:"only,omitempty"`
	Ignore            []string    `json:"ignore,omitempty"`
	AllowFallbacks    *bool       `json:"allow_fallbacks,omitempty"`
	RequireParameters *bool       `json:"require_parameters,omitempty"`
	DataCollection    string      `json:"data_collection,omitempty"` // allow | deny
	ZDR               *bool       `json:"zdr,omitempty"`
	Quantizations     []string    `json:"quantizations,omitempty"`
	Sort              string      `json:"sort,omitempty"` // price | throughput | latency
	MaxPrice          *orMaxPrice `json:"max_price,omitempty"`
}

var (
	orQuantizations = []string{"int4", "int8", "fp4", "mxfp4", "nvfp4", "fp6", "fp8", "mxfp8", "fp16", "bf16", "fp32", "unknown"}
	orSorts         = []string{"price", "throughput", "latency"}
	orProviderSlug  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/ -]{0,79}$`)
)

func (p *orProvider) empty() bool {
	return p == nil || (len(p.Order) == 0 && len(p.Only) == 0 && len(p.Ignore) == 0 && p.AllowFallbacks == nil && p.RequireParameters == nil &&
		p.DataCollection == "" && p.ZDR == nil && len(p.Quantizations) == 0 && p.Sort == "" && (p.MaxPrice == nil || (p.MaxPrice.Prompt == nil && p.MaxPrice.Completion == nil)))
}

// validate 校验并规整（去空白、去重、量化与排序转小写）；返回中文错误说明。
func (p *orProvider) validate(where string) string {
	if p == nil {
		return ""
	}
	clean := func(name string, in []string) ([]string, string) {
		if len(in) > 50 {
			return nil, fmt.Sprintf("%s.%s 最多 50 项", where, name)
		}
		out := []string{}
		for _, v := range in {
			v = strings.TrimSpace(v)
			if v == "" {
				continue
			}
			if !orProviderSlug.MatchString(v) {
				return nil, fmt.Sprintf("%s.%s 里的上游名「%s」格式不正确（只能是字母、数字与 . _ - / 空格）", where, name, trunc(v, 40))
			}
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		return out, ""
	}
	var msg string
	if p.Order, msg = clean("order", p.Order); msg != "" {
		return msg
	}
	if p.Only, msg = clean("only", p.Only); msg != "" {
		return msg
	}
	if p.Ignore, msg = clean("ignore", p.Ignore); msg != "" {
		return msg
	}
	for _, o := range p.Only {
		if slices.ContainsFunc(p.Ignore, func(x string) bool { return strings.EqualFold(x, o) }) {
			return fmt.Sprintf("%s：上游「%s」不能同时在“只用”和“排除”里", where, o)
		}
	}
	p.DataCollection = strings.ToLower(strings.TrimSpace(p.DataCollection))
	if p.DataCollection != "" && p.DataCollection != "allow" && p.DataCollection != "deny" {
		return where + ".data_collection 只能是 allow（允许上游留存数据）或 deny（只用不留存数据的上游）"
	}
	p.Sort = strings.ToLower(strings.TrimSpace(p.Sort))
	if p.Sort != "" && !slices.Contains(orSorts, p.Sort) {
		return where + ".sort 只能是 price（价格优先）、throughput（吞吐优先）或 latency（延迟优先）"
	}
	qs := []string{}
	for _, q := range p.Quantizations {
		q = strings.ToLower(strings.TrimSpace(q))
		if q == "" {
			continue
		}
		if !slices.Contains(orQuantizations, q) {
			return fmt.Sprintf("%s.quantizations 不支持「%s」，可选：%s", where, trunc(q, 20), strings.Join(orQuantizations, "、"))
		}
		if !slices.Contains(qs, q) {
			qs = append(qs, q)
		}
	}
	p.Quantizations = qs
	if p.MaxPrice != nil {
		for _, v := range []*float64{p.MaxPrice.Prompt, p.MaxPrice.Completion} {
			if v != nil && (math.IsNaN(*v) || *v < 0 || *v > 100000) {
				return where + ".max_price 的单价需在 0 到 100000（美元 / 百万 tokens）之间"
			}
		}
		if p.MaxPrice.Prompt == nil && p.MaxPrice.Completion == nil {
			p.MaxPrice = nil
		}
	}
	return ""
}

// mergeProvider：路由级偏好覆盖渠道级（逐字段：路由里设置了的字段替换渠道的同名字段）。
func mergeProvider(ch, rt *orProvider) *orProvider {
	if ch.empty() && rt.empty() {
		return nil
	}
	out := orProvider{}
	if ch != nil {
		out = *ch
	}
	if rt != nil {
		if len(rt.Order) > 0 {
			out.Order = rt.Order
		}
		if len(rt.Only) > 0 {
			out.Only = rt.Only
		}
		if len(rt.Ignore) > 0 {
			out.Ignore = rt.Ignore
		}
		if rt.AllowFallbacks != nil {
			out.AllowFallbacks = rt.AllowFallbacks
		}
		if rt.RequireParameters != nil {
			out.RequireParameters = rt.RequireParameters
		}
		if rt.DataCollection != "" {
			out.DataCollection = rt.DataCollection
		}
		if rt.ZDR != nil {
			out.ZDR = rt.ZDR
		}
		if len(rt.Quantizations) > 0 {
			out.Quantizations = rt.Quantizations
		}
		if rt.Sort != "" {
			out.Sort = rt.Sort
		}
		if rt.MaxPrice != nil {
			out.MaxPrice = rt.MaxPrice
		}
	}
	return &out
}

// ---------- 渠道 / 路由的附加配置 ----------

// chanExtra 是 channels.extra：OpenRouter 的请求头与渠道级 provider 偏好。
type chanExtra struct {
	HTTPReferer string      `json:"httpReferer,omitempty"`
	XTitle      string      `json:"xTitle,omitempty"`
	Provider    *orProvider `json:"provider,omitempty"`
	// Cfg：非 OpenAI 协议的附加配置（区域、项目、部署名映射等），见 providers.go
	Cfg *provCfg `json:"cfg,omitempty"`
}

func parseChanExtra(b []byte) chanExtra {
	var e chanExtra
	if len(b) > 0 {
		_ = json.Unmarshal(b, &e)
	}
	return e
}

// validateChanExtra 校验管理员提交的渠道附加配置。
func validateChanExtra(raw json.RawMessage, provider string) ([]byte, string) {
	var e chanExtra
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if dec.Decode(&e) != nil {
		return nil, "extra 只能包含 httpReferer、xTitle、provider、cfg，且格式要正确"
	}
	e.HTTPReferer, e.XTitle = strings.TrimSpace(e.HTTPReferer), strings.TrimSpace(e.XTitle)
	if e.HTTPReferer != "" {
		u, err := url.Parse(e.HTTPReferer)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || len(e.HTTPReferer) > 200 {
			return nil, "extra.httpReferer 需是 http(s) 开头的站点地址（不超过 200 字）"
		}
	}
	if len([]rune(e.XTitle)) > 60 || strings.ContainsAny(e.XTitle, "\r\n") {
		return nil, "extra.xTitle 不超过 60 个字，且不能换行"
	}
	if msg := e.Cfg.validate(provider); msg != "" {
		return nil, msg
	}
	if msg := e.Provider.validate("extra.provider"); msg != "" {
		return nil, msg
	}
	if e.Provider.empty() {
		e.Provider = nil
	}
	b, _ := json.Marshal(e)
	return b, ""
}

// routeExtra 是 model_routes.extra：路由级 provider 偏好（覆盖渠道级）。
type routeExtra struct {
	Provider *orProvider `json:"provider,omitempty"`
}

func parseRouteExtra(b []byte) routeExtra {
	var e routeExtra
	if len(b) > 0 {
		_ = json.Unmarshal(b, &e)
	}
	return e
}

// siteURL 取平台设置 brand.siteUrl（OpenRouter 渠道没配置 HTTP-Referer 时使用；没有则不发）。
func (s *Server) siteURL(ctx context.Context) string {
	var v string
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(value->>'siteUrl','') FROM settings WHERE key='brand'`).Scan(&v)
	if u, err := url.Parse(strings.TrimSpace(v)); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return strings.TrimSpace(v)
	}
	return ""
}

// brandName 取平台品牌名（OpenRouter 的 X-Title 默认值）。
func (s *Server) brandName(ctx context.Context) string {
	var v string
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(value->>'name','') FROM settings WHERE key='brand'`).Scan(&v)
	if v = strings.TrimSpace(v); v != "" && !strings.ContainsAny(v, "\r\n") {
		return trunc(v, 60)
	}
	return "Lunaris"
}

// fillOpenRouterDefaults 给 OpenRouter 候选补上默认请求头（站点地址、品牌名），每次解析路由时最多查一次设置。
func (s *Server) fillOpenRouterDefaults(ctx context.Context, cands []routeCand) {
	var ref, title string
	loaded := false
	for i := range cands {
		c := &cands[i]
		if c.UpstreamType != upOpenRouter {
			continue
		}
		if !loaded {
			ref, title, loaded = s.siteURL(ctx), s.brandName(ctx), true
		}
		if c.Extra.HTTPReferer == "" {
			c.Extra.HTTPReferer = ref
		}
		if c.Extra.XTitle == "" {
			c.Extra.XTitle = title
		}
	}
}

// openRouterHeaders 是发给 OpenRouter 的应用标识请求头（不含密钥）。
func openRouterHeaders(e chanExtra) map[string]string {
	h := map[string]string{}
	title := e.XTitle
	if title == "" {
		title = "Lunaris"
	}
	h["X-Title"], h["X-OpenRouter-Title"] = title, title
	if e.HTTPReferer != "" {
		h["HTTP-Referer"] = e.HTTPReferer
	}
	return h
}

// providerBody 把 provider 偏好转成请求体里的对象（nil = 不带）。
func providerBody(p *orProvider) map[string]any {
	if p.empty() {
		return nil
	}
	b, _ := json.Marshal(p)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return m
}

// decorateRequest 按渠道类型补充请求：OpenRouter 加应用标识头、usage.include 与 provider 偏好；其它上游原样返回。
func decorateRequest(req gateway.Request, c routeCand) gateway.Request {
	if c.Provider != "" && c.Provider != gateway.ProviderOpenAI { // 非 OpenAI 协议：协议与配置交给网关适配器
		req.Provider, req.Cfg = c.Provider, c.Extra.Cfg.gw()
		if c.Extra.Cfg != nil {
			req.CapRules = c.Extra.Cfg.Caps
		}
		return req
	}
	if c.Extra.Cfg != nil { // OpenAI 兼容渠道上的接口选择（auto / responses / chat）与能力覆盖
		req.Cfg, req.CapRules = c.Extra.Cfg.gw(), c.Extra.Cfg.Caps
	}
	if c.UpstreamType != upOpenRouter {
		return req
	}
	req.KeepReasoningDetails = true // OpenRouter：工具循环里原样回传 reasoning_details
	req.Headers = openRouterHeaders(c.Extra)
	extra := map[string]any{"usage": map[string]any{"include": true}}
	if pb := providerBody(mergeProvider(c.Extra.Provider, c.RouteProvider)); pb != nil {
		extra["provider"] = pb
	}
	req.ExtraBody = extra
	return req
}

// ---------- 价格目录 ----------

// orModel 是 GET {base}/models 里的一个模型（只取用得到的字段；字段名以 OpenRouter 文档为准）。
type orModel struct {
	ID            string `json:"id"`
	CanonicalSlug string `json:"canonical_slug"`
	Name          string `json:"name"`
	DisplayName   string `json:"display_name"` // 兼容另一种列表格式
	Created       any    `json:"created"`
	Description   string `json:"description"`
	ContextLength *int   `json:"context_length"`
	MaxInput      *int   `json:"max_input_tokens"`
	Architecture  *struct {
		Modality         string   `json:"modality"`
		InputModalities  []string `json:"input_modalities"`
		OutputModalities []string `json:"output_modalities"`
		Tokenizer        string   `json:"tokenizer"`
	} `json:"architecture"`
	Pricing     map[string]any `json:"pricing"`
	TopProvider *struct {
		ContextLength       *int `json:"context_length"`
		MaxCompletionTokens *int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	SupportedParameters []string        `json:"supported_parameters"`
	Reasoning           json.RawMessage `json:"reasoning"`
}

func parseORModels(body []byte) ([]orModel, *apiFail) {
	var d struct {
		Data []orModel `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "OpenRouter 返回的模型列表无法解析")
	}
	return d.Data, nil
}

// orPrice 取 pricing 里的一项（字符串或数字，单位美元 / token）；缺失或负数（-1 表示价格不固定）返回 ok=false。
func orPrice(p map[string]any, k string) (float64, bool) {
	v, ok := p[k]
	if !ok || v == nil {
		return 0, false
	}
	var f float64
	switch x := v.(type) {
	case string:
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(x), 64); err != nil {
			return 0, false
		}
	case float64:
		f = x
	default:
		return 0, false
	}
	if math.IsNaN(f) || f < 0 {
		return 0, false
	}
	return f, true
}

// perMillion：美元 / token → 本币种 / 百万 tokens（乘 markup 与 usdRate）。
func perMillion(usdPerToken, markup, usdRate float64) float64 {
	return round6(usdPerToken * 1e6 * markup * usdRate)
}

// parseOpenRouterPricing 把 OpenRouter 的模型目录换算成与 New API 相同的 upCatalog（键为完整的 OpenRouter 模型 id）。
func parseOpenRouterPricing(body []byte, markup, usdRate float64) (*upCatalog, *apiFail) {
	list, f := parseORModels(body)
	if f != nil {
		return nil, f
	}
	cat := &upCatalog{Items: map[string]*upItem{}, Groups: map[string]float64{}, GroupRatio: 1}
	for _, m := range list {
		if m.ID == "" {
			continue
		}
		it := &upItem{Name: m.ID, Kind: "chat"}
		cat.Items[m.ID] = it
		in, okIn := orPrice(m.Pricing, "prompt")
		out, okOut := orPrice(m.Pricing, "completion")
		if !okIn || !okOut {
			if m.Pricing == nil {
				it.Note = "OpenRouter 没有给出价格"
			} else {
				it.Note = "OpenRouter 的价格不固定（按实际上游计价）"
			}
			continue
		}
		it.In, it.Out = perMillion(in, markup, usdRate), perMillion(out, markup, usdRate)
		if v, ok := orPrice(m.Pricing, "input_cache_read"); ok && v > 0 {
			x := perMillion(v, markup, usdRate)
			it.CacheRead = &x
		}
		if v, ok := orPrice(m.Pricing, "input_cache_write"); ok && v > 0 {
			x := perMillion(v, markup, usdRate)
			it.CacheWrite = &x
		}
		it.HasPrice = true
	}
	return cat, nil
}

// fetchOpenRouterModelsRaw 读取 GET {base}/models（公开接口；有 Key 时带上）。
func (s *Server) fetchOpenRouterModelsRaw(ctx context.Context, c *chanUp) ([]byte, *apiFail) {
	h := map[string]string{}
	if key := s.chanKey(c); key != "" {
		h["Authorization"] = "Bearer " + key
	}
	st, body, f := s.upstreamGET(ctx, strings.TrimRight(c.Base, "/")+"/models", h)
	if f != nil {
		return nil, f
	}
	if st != http.StatusOK {
		return nil, statusFail("模型列表请求", st, body)
	}
	return body, nil
}

// ---------- 余额 ----------

// openRouterBalance：优先用管理密钥（渠道的“管理令牌”）读 GET {base}/credits（total_credits / total_usage）；
// 没有管理密钥或被拒绝时，用渠道 Key 读 GET {base}/key（limit / usage / limit_remaining，只代表这个 Key 的额度）。
func (s *Server) openRouterBalance(ctx context.Context, c *chanUp, mk func(total, used float64, src string) *balanceSnap) (*balanceSnap, *apiFail) {
	base := strings.TrimRight(c.Base, "/")
	var firstErr *apiFail
	try := func(tok, path, what string) ([]byte, bool) {
		st, body, f := s.upstreamGET(ctx, base+path, map[string]string{"Authorization": "Bearer " + tok})
		if f == nil && st != http.StatusOK {
			f = statusFail(what, st, body)
		}
		if f != nil {
			if firstErr == nil {
				f.Msg = scrub(f.Msg, tok)
				firstErr = f
			}
			return nil, false
		}
		return body, true
	}
	tok, key := s.chanToken(c), s.chanKey(c)
	for _, t := range []string{tok, key} {
		if t == "" {
			continue
		}
		if body, ok := try(t, "/credits", "密钥"); ok {
			if snap := parseORCredits(body, mk); snap != nil {
				return snap, nil
			}
			if firstErr == nil {
				firstErr = fail(http.StatusBadGateway, "upstream.failed", "OpenRouter 返回的余额无法解析")
			}
		}
		if t == tok && key != "" {
			continue // /key 只对普通 Key 有意义
		}
	}
	if key != "" {
		if body, ok := try(key, "/key", "渠道的 Key"); ok {
			if snap := parseORKey(body, mk); snap != nil {
				return snap, nil
			}
		}
	}
	if firstErr == nil {
		firstErr = fail(http.StatusBadRequest, "channel.no_key", "渠道没有可用的 Key")
	}
	return nil, firstErr
}

// parseORCredits 解析 {"data":{"total_credits":X,"total_usage":Y}}（单位：OpenRouter 额度 = 美元）。
func parseORCredits(body []byte, mk func(total, used float64, src string) *balanceSnap) *balanceSnap {
	var d struct {
		Data map[string]any `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil {
		return nil
	}
	total, ok1 := numOf(d.Data["total_credits"])
	used, ok2 := numOf(d.Data["total_usage"])
	if !ok1 || !ok2 {
		return nil
	}
	return mk(total, used, "openrouter_credits")
}

// parseORKey 解析 GET /key：{"data":{"usage":..., "limit": number|null, "limit_remaining": number|null}}。
// limit 为 null（不限额的 Key）时无法得知账户余额，余额记为 0 并在 note 里说明。
func parseORKey(body []byte, mk func(total, used float64, src string) *balanceSnap) *balanceSnap {
	var d struct {
		Data map[string]any `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil {
		return nil
	}
	used, ok := numOf(d.Data["usage"])
	if !ok {
		return nil
	}
	if limit, ok := numOf(d.Data["limit"]); ok && d.Data["limit"] != nil {
		snap := mk(limit, used, "openrouter_key")
		return snap
	}
	snap := mk(used, used, "openrouter_key")
	snap.Note = "这个 Key 没有设置额度上限，无法得知账户余额；在渠道的“管理令牌”里填 OpenRouter 的管理密钥（Management Key）后可读取账户总余额"
	return snap
}

// ---------- 上游实际花费（usage.cost） ----------

// recordExactCost：OpenRouter 渠道且每一轮调用都带了 usage.cost 时，直接把它记为这条用量记录的上游实际花费（精确匹配），
// costBasis=upstream 时同时做差额补正。与日志匹配共用 applyCostMatch，因此重复执行是幂等的。
func (s *Server) recordExactCost(ctx context.Context, recID int64, ref upRef) {
	if recID == 0 || ref.CostUSD == nil || ref.ChannelID == "" {
		return
	}
	var typ string
	var syncRaw []byte
	if s.DB.QueryRow(ctx, `SELECT upstream_type, sync_settings FROM channels WHERE id=$1`, ref.ChannelID).Scan(&typ, &syncRaw) != nil || typ != upOpenRouter {
		return
	}
	var ss syncSettings
	_ = json.Unmarshal(syncRaw, &ss)
	ss = ss.withDefaults()
	cfg := s.billingCfg(ctx)
	um := int64(math.Round(*ref.CostUSD * cfg.UsdRate * microPerUnit))
	_, _, _, _, _ = s.applyCostMatch(ctx, cfg, costMatch{RecID: recID, Kind: "exact", ReqIDs: ref.RequestIDs}, um, ss.Markup)
}

// ---------- 模型 id ----------

// orCatalogVariants / orRoutingVariants：OpenRouter 模型 id 的变体后缀（vendor/model[:variant...]）。
// 目录变体是单独的模型条目（有自己的价格与端点）；路由变体只改变上游排序，价格与元信息沿用基础模型。
var (
	orCatalogVariants = []string{"free", "batch", "thinking", "extended"}
	orRoutingVariants = []string{"nitro", "floor", "exacto", "online"}
)

// orID 是解析后的 OpenRouter 模型 id。
type orID struct {
	Vendor   string   // anthropic
	Base     string   // claude-sonnet-5.5（去掉厂商前缀与变体）
	Variants []string // free、thinking、nitro……（按出现顺序）
}

// parseORID 解析 vendor/model[:variant[:variant]]；没有斜杠时 Vendor 为空。
func parseORID(id string) orID {
	id = strings.TrimSpace(id)
	var out orID
	parts := strings.Split(id, ":")
	path := parts[0]
	for _, v := range parts[1:] {
		if v = strings.ToLower(strings.TrimSpace(v)); v != "" {
			out.Variants = append(out.Variants, v)
		}
	}
	if i := strings.LastIndex(path, "/"); i >= 0 {
		out.Vendor, out.Base = path[:i], path[i+1:]
	} else {
		out.Base = path
	}
	return out
}

// slug 生成对用户展示的模型名：去掉厂商前缀，变体写成 -free / -thinking 等后缀（不含斜杠与冒号）。
func (o orID) slug() string {
	s := o.Base
	for _, v := range o.Variants {
		s += "-" + v
	}
	return strings.ToLower(s)
}

// displayName：OpenRouter 的名称（如 “Anthropic: Claude Sonnet 5.5”）去掉厂商前缀；变体加括号说明。
func orDisplayName(name string, o orID) string {
	n := strings.TrimSpace(name)
	if i := strings.Index(n, ": "); i > 0 && i < 40 {
		n = n[i+2:]
	}
	if n == "" {
		n = o.Base
	}
	for _, v := range o.Variants {
		tag := "(" + v + ")"
		if !strings.Contains(strings.ToLower(n), strings.ToLower(tag)) && !strings.Contains(strings.ToLower(n), "("+v) {
			n += " " + tag
		}
	}
	return n
}

// modelKey 是跨上游比对模型名用的规范键：去厂商前缀、去 :变体、转小写、. _ 统一为 -（claude-sonnet-5.5 ≡ claude-sonnet-5-5）。
func modelKey(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if i := strings.Index(n, ":"); i >= 0 {
		n = n[:i]
	}
	if i := strings.LastIndex(n, "/"); i >= 0 {
		n = n[i+1:]
	}
	n = bedrockPrefixRe.ReplaceAllString(n, "")
	return strings.NewReplacer(".", "-", "_", "-", " ", "-").Replace(n)
}

// variantKey 是带变体的规范键（free 变体与基础模型不是同一个模型）。
func variantKey(name string) string {
	o := parseORID(strings.ToLower(name))
	k := modelKey(o.Base)
	for _, v := range o.Variants {
		if slices.Contains(orCatalogVariants, v) {
			k += ":" + v
		}
	}
	return k
}

var orCacheTTL = 10 * time.Minute
