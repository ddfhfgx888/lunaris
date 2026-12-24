package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 上游同步（One API / New API）：拉价格并换算成本平台的单价、拉余额快照、定时自动同步。
// 换算：输入价(美元/百万 tokens) = model_ratio × 2 × 分组倍率 × markup；输出价 = 输入价 × completion_ratio；
// 缓存读价 = 输入价 × cache_ratio；缓存写价 = 输入价 × 缓存写倍率；再乘 usdRate 得币种价。

var syncCheckInterval = 10 * time.Minute

const (
	upstreamTimeout = 15 * time.Second
	newAPIQuotaUnit = 500000.0 // New API / One API：500000 额度 = 1 美元
)

type apiFail struct {
	Status    int
	Code, Msg string
}

func (f *apiFail) Error() string { return f.Msg }

func fail(status int, code, msg string) *apiFail { return &apiFail{status, code, msg} }

// ---------- 渠道的上游配置 ----------

type syncSettings struct {
	AutoHours  int             `json:"autoHours"`
	Mode       string          `json:"mode"`
	Group      string          `json:"group"`
	Markup     float64         `json:"markup"`
	// ApplyToSellPrice：同步上游价格时是否覆盖模型的展示 / 扣费单价。默认 false：只把上游价格存为“上游参考成本价”
	// （channel_cost_prices，用于对账与收益估算），展示价与扣费按官方标价（见“按官方价覆盖”）。
	ApplyToSellPrice bool       `json:"applyToSellPrice"`
	LastSyncAt string          `json:"lastSyncAt,omitempty"`
	LastResult json.RawMessage `json:"lastResult,omitempty"`
	// LastCostResult 是最近一次“拉上游日志回填实际花费”的结果（服务端维护）。
	LastCostResult json.RawMessage `json:"lastCostResult,omitempty"`
}

func (c syncSettings) withDefaults() syncSettings {
	if c.Mode != "overwrite" {
		c.Mode = "fill"
	}
	if c.Markup <= 0 {
		c.Markup = 1
	}
	return c
}

// validateSyncSettings 校验管理员提交的同步设置，保留服务端维护的 lastSyncAt / lastResult。
func validateSyncSettings(in json.RawMessage, old syncSettings) (syncSettings, string) {
	var v struct {
		AutoHours *int     `json:"autoHours"`
		Mode      *string  `json:"mode"`
		Group     *string  `json:"group"`
		Markup    *float64 `json:"markup"`
		Sell      *bool    `json:"applyToSellPrice"`
	}
	if json.Unmarshal(in, &v) != nil {
		return old, "syncSettings 必须是对象"
	}
	out := old
	if v.AutoHours != nil {
		if *v.AutoHours < 0 || *v.AutoHours > 720 {
			return old, "syncSettings.autoHours 需在 0 到 720 之间（0 = 不自动同步）"
		}
		out.AutoHours = *v.AutoHours
	}
	if v.Mode != nil {
		if *v.Mode != "fill" && *v.Mode != "overwrite" {
			return old, "syncSettings.mode 只能是 fill 或 overwrite"
		}
		out.Mode = *v.Mode
	}
	if v.Group != nil {
		if len([]rune(*v.Group)) > 100 {
			return old, "syncSettings.group 不超过 100 个字"
		}
		out.Group = strings.TrimSpace(*v.Group)
	}
	if v.Markup != nil {
		if math.IsNaN(*v.Markup) || *v.Markup < 0.01 || *v.Markup > 100 {
			return old, "syncSettings.markup 需在 0.01 到 100 之间"
		}
		out.Markup = *v.Markup
	}
	if v.Sell != nil {
		out.ApplyToSellPrice = *v.Sell
	}
	return out.withDefaults(), ""
}

type chanUp struct {
	ID, Name, Base, Type, UserID string
	Keys                         [][]byte
	TokenEnc                     []byte
	Sync                         syncSettings
}

func (s *Server) loadChanUp(ctx context.Context, id string) (*chanUp, error) {
	if !uuidRe.MatchString(id) {
		return nil, errors.New("not found")
	}
	c := &chanUp{ID: id}
	var raw []byte
	err := s.DB.QueryRow(ctx, `SELECT name, base_url, keys_enc, upstream_type, upstream_token_enc, upstream_user_id, sync_settings FROM channels WHERE id=$1`, id).
		Scan(&c.Name, &c.Base, &c.Keys, &c.Type, &c.TokenEnc, &c.UserID, &raw)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(raw, &c.Sync)
	c.Sync = c.Sync.withDefaults()
	return c, nil
}

func (s *Server) chanKey(c *chanUp) string {
	for _, k := range c.Keys {
		if v, err := s.Vault.Open(k); err == nil {
			return v
		}
	}
	return ""
}

func (s *Server) chanToken(c *chanUp) string {
	if len(c.TokenEnc) == 0 {
		return ""
	}
	v, _ := s.Vault.Open(c.TokenEnc)
	return v
}

// origin：Base URL 去掉末尾的 /v1。
func originOf(base string) string {
	return strings.TrimSuffix(strings.TrimRight(base, "/"), "/v1")
}

// ---------- 出站请求 ----------

func (s *Server) upstreamGET(ctx context.Context, rawURL string, headers map[string]string) (int, []byte, *apiFail) {
	ctx, cancel := context.WithTimeout(ctx, upstreamTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, nil, fail(http.StatusBadRequest, "channel.invalid", "渠道的 Base URL 无效")
	}
	req.Header.Set("Accept", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := netguard.Client(upstreamTimeout, s.AllowPrivateNet).Do(req)
	if err != nil {
		var ne net.Error
		switch {
		case errors.Is(err, netguard.ErrBlocked):
			return 0, nil, fail(http.StatusBadGateway, "upstream.blocked", msgPrivateNet)
		case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
			return 0, nil, fail(http.StatusBadGateway, "upstream.timeout", "请求上游超时（15 秒），请检查渠道地址是否可达")
		}
		return 0, nil, fail(http.StatusBadGateway, "upstream.unreachable", "无法连接上游："+trunc(strings.ReplaceAll(err.Error(), rawURL, stripQuery(rawURL)), 160))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return resp.StatusCode, body, nil
}

// stripQuery 去掉 URL 的查询串（查询串里可能带渠道 Key，不能出现在错误信息里）。
func stripQuery(raw string) string {
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		return raw[:i]
	}
	return raw
}

func statusFail(what string, status int, body []byte) *apiFail {
	switch {
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return fail(http.StatusBadGateway, "upstream.rejected", fmt.Sprintf("上游拒绝了%s（HTTP %d），请检查是否有效", what, status))
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		return fail(http.StatusBadGateway, "upstream.unsupported", fmt.Sprintf("上游不支持该接口（HTTP %d）", status))
	}
	return fail(http.StatusBadGateway, "upstream.failed", fmt.Sprintf("上游返回 HTTP %d：%s", status, trunc(scrubSecretsForLog(string(body)), 160)))
}

// ---------- 余额 ----------

type balanceSnap struct {
	BalanceUSD float64 `json:"balanceUSD"`
	UsedUSD    float64 `json:"usedUSD"`
	TotalUSD   float64 `json:"totalUSD"`
	Balance    float64 `json:"balance"`
	Used       float64 `json:"used"`
	Currency   string  `json:"currency"`
	FetchedAt  string  `json:"fetchedAt"`
	Source     string  `json:"source"` // dashboard | user_self | openrouter_credits | openrouter_key
	Note       string  `json:"note,omitempty"`
}

func numField(m map[string]any, k string) float64 {
	f, _ := numOf(m[k])
	return f
}

func (s *Server) fetchBalance(ctx context.Context, c *chanUp) (*balanceSnap, *apiFail) {
	cfg := s.billingCfg(ctx)
	mk := func(totalUSD, usedUSD float64, src string) *balanceSnap {
		return &balanceSnap{BalanceUSD: round6(totalUSD - usedUSD), UsedUSD: round6(usedUSD), TotalUSD: round6(totalUSD),
			Balance: round6((totalUSD - usedUSD) * cfg.UsdRate), Used: round6(usedUSD * cfg.UsdRate), Currency: cfg.Currency,
			FetchedAt: time.Now().UTC().Format(time.RFC3339), Source: src}
	}
	if c.Type == upOpenRouter {
		return s.openRouterBalance(ctx, c, mk)
	}
	// 有管理令牌时优先用账户额度（/api/user/self）；渠道 Key 的 dashboard 只是令牌额度，作为回退
	var selfErr *apiFail
	if tok := s.chanToken(c); tok != "" && (c.Type == "newapi" || c.Type == "oneapi") {
		snap, f := s.userSelfBalance(ctx, c, tok, mk)
		if f == nil {
			return snap, nil
		}
		selfErr = f
	}
	var dashErr *apiFail
	if key := s.chanKey(c); key == "" {
		dashErr = fail(http.StatusBadRequest, "channel.no_key", "渠道没有可用的 Key")
	} else {
		snap, f := s.dashboardBalance(ctx, c, key, mk)
		if f == nil {
			return snap, nil
		}
		dashErr = f
	}
	if selfErr != nil {
		return nil, selfErr
	}
	return nil, dashErr
}

func (s *Server) userSelfBalance(ctx context.Context, c *chanUp, tok string, mk func(total, used float64, src string) *balanceSnap) (*balanceSnap, *apiFail) {
	h := map[string]string{"Authorization": "Bearer " + tok}
	if c.UserID != "" {
		h["New-Api-User"] = c.UserID
	}
	st, body, f := s.upstreamGET(ctx, originOf(c.Base)+"/api/user/self", h)
	if f != nil {
		return nil, f
	}
	if st != http.StatusOK {
		return nil, statusFail("管理令牌", st, body)
	}
	var d struct {
		Success *bool          `json:"success"`
		Message string         `json:"message"`
		Data    map[string]any `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil || (d.Success != nil && !*d.Success) {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "上游返回的用户信息无法解析："+trunc(d.Message, 120))
	}
	quota, used := numField(d.Data, "quota"), numField(d.Data, "used_quota")
	return mk((quota+used)/newAPIQuotaUnit, used/newAPIQuotaUnit, "user_self"), nil
}

// dashboardBalance：OpenAI 兼容的 /dashboard/billing/subscription 与 /dashboard/billing/usage（total_usage 单位是美分）。
func (s *Server) dashboardBalance(ctx context.Context, c *chanUp, key string, mk func(total, used float64, src string) *balanceSnap) (*balanceSnap, *apiFail) {
	h := map[string]string{"Authorization": "Bearer " + key}
	base := strings.TrimRight(c.Base, "/")
	st, body, f := s.upstreamGET(ctx, base+"/dashboard/billing/subscription", h)
	if f != nil {
		return nil, f
	}
	if st != http.StatusOK {
		return nil, statusFail("渠道的 Key", st, body)
	}
	var sub map[string]any
	if json.Unmarshal(body, &sub) != nil {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "上游返回的订阅信息无法解析")
	}
	total := numField(sub, "hard_limit_usd")
	if total == 0 {
		total = numField(sub, "system_hard_limit_usd")
	}
	now := time.Now().UTC()
	q := url.Values{"start_date": {now.AddDate(0, 0, -99).Format("2006-01-02")}, "end_date": {now.AddDate(0, 0, 1).Format("2006-01-02")}}
	st, body, f = s.upstreamGET(ctx, base+"/dashboard/billing/usage?"+q.Encode(), h)
	if f != nil {
		return nil, f
	}
	if st != http.StatusOK {
		return nil, statusFail("渠道的 Key", st, body)
	}
	var us map[string]any
	if json.Unmarshal(body, &us) != nil {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "上游返回的用量信息无法解析")
	}
	return mk(total, numField(us, "total_usage")/100, "dashboard"), nil
}

func (s *Server) saveBalance(ctx context.Context, id string, snap *balanceSnap) {
	b, _ := json.Marshal(snap)
	_, _ = s.DB.Exec(ctx, `UPDATE channels SET upstream_balance=$2 WHERE id=$1`, id, b)
}

// upstreamBalance：POST /platform/channels/{id}/upstream/balance
func (s *Server) upstreamBalance(w http.ResponseWriter, r *http.Request) {
	c, err := s.loadChanUp(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	snap, f := s.fetchBalance(r.Context(), c)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	s.saveBalance(r.Context(), c.ID, snap)
	s.audit(r, "channel.upstream_balance", "channel", c.ID, map[string]any{"source": snap.Source})
	writeJSON(w, http.StatusOK, snap)
}

// ---------- 价格目录 ----------

// upItem 是上游一个模型换算后的价格（已乘分组倍率、markup 和 usdRate，币种单位）。
type upItem struct {
	Name       string
	Kind       string // chat | image | other
	In, Out    float64
	CacheRead  *float64
	CacheWrite *float64
	Unit       float64 // 图片：每张
	HasPrice   bool
	Note       string
}

type upCatalog struct {
	Items      map[string]*upItem
	Groups     map[string]float64
	GroupRatio float64 // 公示价所用的分组倍率（没选分组 = 1）
}

func ratioPtr(base float64, r float64, ok bool) *float64 {
	if !ok || r <= 0 {
		return nil
	}
	v := round6(base * r)
	return &v
}

func optF(m map[string]any, k string) (float64, bool) {
	v, ok := m[k]
	if !ok || v == nil {
		return 0, false
	}
	return numOf(v)
}

// parseNewAPIPricing 解析 New API 的 /api/pricing。group 为空时按倍率 1（基础价）。
func parseNewAPIPricing(body []byte, group string, markup, usdRate float64) (*upCatalog, *apiFail) {
	var d struct {
		Data       []map[string]any   `json:"data"`
		GroupRatio map[string]float64 `json:"group_ratio"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "上游返回的价格表无法解析（不是 New API 的 /api/pricing 格式）")
	}
	gr := 1.0
	if group != "" {
		v, ok := d.GroupRatio[group]
		if !ok {
			return nil, fail(http.StatusBadRequest, "sync.invalid_group", "上游没有名为 "+group+" 的分组")
		}
		gr = v
	}
	cat := &upCatalog{Items: map[string]*upItem{}, Groups: d.GroupRatio, GroupRatio: gr}
	for _, m := range d.Data {
		name, _ := m["model_name"].(string)
		if name == "" {
			continue
		}
		it := &upItem{Name: name, Kind: "chat"}
		cat.Items[name] = it
		tags, _ := m["tags"].(string)
		mtype, _ := m["model_type"].(string)
		isImage := strings.Contains(mtype, "图像") || strings.Contains(tags, "绘")
		if g, _ := m["enable_groups"].([]any); group != "" && len(g) > 0 {
			in := false
			for _, x := range g {
				if x == group {
					in = true
				}
			}
			if !in {
				it.Note = "该模型不在所选分组（" + group + "）内"
				if isImage {
					it.Kind = "image"
				}
				continue
			}
		}
		qt, _ := numOf(m["quota_type"])
		if qt == 1 { // 按次计价
			price, _ := numOf(m["model_price"])
			if isImage && price > 0 {
				it.Kind, it.Unit, it.HasPrice = "image", round6(price*gr*markup*usdRate), true
				continue
			}
			it.Kind = "other"
			it.Note = "上游按次计价，不适用"
			continue
		}
		ratio, _ := numOf(m["model_ratio"])
		if ratio <= 0 {
			it.Note = "上游没有给出价格"
			continue
		}
		inUSD := ratio * 2 * gr * markup
		it.In = round6(inUSD * usdRate)
		if c, ok := optF(m, "completion_ratio"); ok && c > 0 {
			it.Out = round6(inUSD * c * usdRate)
		} else {
			it.Out = it.In
		}
		cr, ok := optF(m, "cache_ratio")
		it.CacheRead = ratioPtr(inUSD*usdRate, cr, ok)
		var cw float64
		var okw bool
		for _, k := range []string{"create_cache_ratio", "cache_creation_ratio", "cache_creation_5m_ratio"} {
			if cw, okw = optF(m, k); okw && cw > 0 {
				break
			}
		}
		it.CacheWrite = ratioPtr(inUSD*usdRate, cw, okw)
		it.HasPrice = true
	}
	return cat, nil
}

// parseOneAPIOptions 解析 One API 的 /api/option/：ModelRatio、CompletionRatio、GroupRatio（以及可选的 CacheRatio）是 JSON 字符串选项。
func parseOneAPIOptions(body []byte, group string, markup, usdRate float64) (*upCatalog, *apiFail) {
	var d struct {
		Data []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "上游返回的选项无法解析（不是 One API 的 /api/option/ 格式）")
	}
	opts := map[string]map[string]float64{}
	for _, o := range d.Data {
		switch o.Key {
		case "ModelRatio", "CompletionRatio", "GroupRatio", "CacheRatio":
			m := map[string]float64{}
			if json.Unmarshal([]byte(o.Value), &m) == nil {
				opts[o.Key] = m
			}
		}
	}
	if len(opts["ModelRatio"]) == 0 {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "上游没有 ModelRatio 选项（管理令牌权限不足？）")
	}
	gr := 1.0
	if group != "" {
		v, ok := opts["GroupRatio"][group]
		if !ok {
			return nil, fail(http.StatusBadRequest, "sync.invalid_group", "上游没有名为 "+group+" 的分组")
		}
		gr = v
	}
	cat := &upCatalog{Items: map[string]*upItem{}, Groups: opts["GroupRatio"], GroupRatio: gr}
	for name, ratio := range opts["ModelRatio"] {
		it := &upItem{Name: name, Kind: "chat"}
		cat.Items[name] = it
		if ratio <= 0 {
			it.Note = "上游没有给出价格"
			continue
		}
		inUSD := ratio * 2 * gr * markup
		it.In = round6(inUSD * usdRate)
		c := opts["CompletionRatio"][name]
		if c <= 0 {
			c = 1
		}
		it.Out = round6(inUSD * c * usdRate)
		if cr := opts["CacheRatio"][name]; cr > 0 {
			it.CacheRead = ratioPtr(inUSD*usdRate, cr, true)
		}
		it.HasPrice = true
	}
	return cat, nil
}

func (s *Server) fetchCatalog(ctx context.Context, c *chanUp, group string, markup float64) (*upCatalog, *apiFail) {
	usd := s.billingCfg(ctx).UsdRate
	switch c.Type {
	case "newapi":
		st, body, f := s.upstreamGET(ctx, originOf(c.Base)+"/api/pricing", nil)
		if f != nil {
			return nil, f
		}
		if st != http.StatusOK {
			return nil, statusFail("价格接口请求", st, body)
		}
		return parseNewAPIPricing(body, group, markup, usd)
	case "oneapi":
		tok := s.chanToken(c)
		if tok == "" {
			return nil, fail(http.StatusBadRequest, "sync.need_token", "One API 需要管理令牌才能同步价格")
		}
		h := map[string]string{"Authorization": "Bearer " + tok}
		if c.UserID != "" {
			h["New-Api-User"] = c.UserID
		}
		st, body, f := s.upstreamGET(ctx, originOf(c.Base)+"/api/option/", h)
		if f != nil {
			return nil, f
		}
		if st != http.StatusOK {
			return nil, statusFail("管理令牌", st, body)
		}
		return parseOneAPIOptions(body, group, markup, usd)
	case upOpenRouter:
		if group != "" {
			return nil, fail(http.StatusBadRequest, "sync.invalid_group", "OpenRouter 没有分组倍率，请把分组留空")
		}
		body, f := s.fetchOpenRouterModelsRaw(ctx, c)
		if f != nil {
			return nil, f
		}
		return parseOpenRouterPricing(body, markup, usd)
	}
	return nil, fail(http.StatusBadRequest, "sync.unsupported", "该渠道的上游类型是 openai，不支持同步价格；请先把上游类型设为 newapi、oneapi 或 openrouter")
}

// ---------- 与本渠道已导入模型对比 ----------

type curPrice struct {
	InputPerM      float64  `json:"inputPerM"`
	OutputPerM     float64  `json:"outputPerM"`
	CacheReadPerM  *float64 `json:"cacheReadPerM"`
	CacheWritePerM *float64 `json:"cacheWritePerM"`
	UnitPrice      float64  `json:"unitPrice"`
}

type syncRow struct {
	Model        string    `json:"model"`
	UpstreamName string    `json:"upstreamName"`
	Current      curPrice  `json:"current"`
	Upstream     *curPrice `json:"upstream"`
	Changed      bool      `json:"changed"`
	Note         string    `json:"note,omitempty"`
	// Actual：最近 N 天已匹配记录算出的实际折算价（没有样本时为 null）
	Actual *actualPrice `json:"actual"`
	// CurrentCost：已保存的上游参考成本价（没有为 null）；CostChanged：这次同步会改变它
	CurrentCost *curPrice `json:"currentCost"`
	CostChanged bool      `json:"costChanged"`

	modelID string
	kind    string // chat | image | other
	up      *upItem
}

func samePrice(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return math.Abs(*a-*b) < 1e-6
}

func (s *Server) syncRows(ctx context.Context, c *chanUp, cat *upCatalog) ([]*syncRow, error) {
	return s.syncRowsOpt(ctx, c, cat, actualOpts{})
}

// syncRowsOpt 同 syncRows；opts.Days > 0 时给每个聊天模型算出实际折算价，opts.Use 时变化判断与应用都以实际折算价为准。
func (s *Server) syncRowsOpt(ctx context.Context, c *chanUp, cat *upCatalog, opts actualOpts) ([]*syncRow, error) {
	var aggs map[string]*actualAgg
	if opts.Days > 0 {
		aggs = s.actualByModel(ctx, c.ID, opts.Days)
	}
	rows, err := s.DB.Query(ctx,
		`SELECT m.id::text, m.slug, r.upstream_name, m.price_input_per_m::float8, m.price_output_per_m::float8, m.price_cache_read_per_m::float8, m.price_cache_write_per_m::float8,
		        m.capabilities, COALESCE((m.media->>'unitPrice')::float8, 0), m.media IS NOT NULL,
		        cp.channel_id IS NOT NULL, COALESCE(cp.input_per_m::float8,0), COALESCE(cp.output_per_m::float8,0), cp.cache_read_per_m::float8, cp.cache_write_per_m::float8, COALESCE(cp.unit_price::float8,0)
		 FROM model_routes r JOIN models m ON m.id=r.model_id
		 LEFT JOIN channel_cost_prices cp ON cp.channel_id=r.channel_id AND cp.upstream_name=lower(r.upstream_name)
		 WHERE r.channel_id=$1 ORDER BY m.slug, r.upstream_name`, c.ID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	lower := map[string]*upItem{}
	for n, it := range cat.Items {
		lower[strings.ToLower(n)] = it
	}
	var out []*syncRow
	for rows.Next() {
		row := &syncRow{}
		var caps []string
		var hasMedia, hasCost bool
		var cc curPrice
		if err := rows.Scan(&row.modelID, &row.Model, &row.UpstreamName, &row.Current.InputPerM, &row.Current.OutputPerM, &row.Current.CacheReadPerM, &row.Current.CacheWritePerM,
			&caps, &row.Current.UnitPrice, &hasMedia, &hasCost, &cc.InputPerM, &cc.OutputPerM, &cc.CacheReadPerM, &cc.CacheWritePerM, &cc.UnitPrice); err != nil {
			return nil, err
		}
		if hasCost {
			row.CurrentCost = &cc
		}
		switch {
		case slices.Contains(caps, "image_gen"):
			row.kind = "image"
		case slices.ContainsFunc(caps, func(x string) bool {
			return x == "video_gen" || x == "tts" || x == "transcription" || x == "embedding" || x == "rerank" || x == "realtime" || x == "moderation"
		}):
			row.kind = "other"
		default:
			row.kind = "chat"
		}
		it := cat.Items[row.UpstreamName]
		if it == nil {
			it = lower[strings.ToLower(row.UpstreamName)]
		}
		switch {
		case it == nil:
			row.Note = "上游没有这个模型"
		case row.kind == "other":
			row.Note = "该类模型的价格不通过上游同步"
		case it.Note != "":
			row.Note = it.Note
		case !it.HasPrice:
			row.Note = "上游没有给出价格"
		case it.Kind != row.kind:
			row.Note = "上游计价方式与本地模型类型不一致，已跳过"
		case row.kind == "image" && !hasMedia:
			row.Note = "该图片模型还没有媒体配置，请先补全"
		default:
			row.up = it
			u := &curPrice{}
			target := it // 变化判断 / 应用所依据的价格
			if row.kind == "chat" && aggs != nil {
				if ap := computeActual(aggs[strings.ToLower(row.UpstreamName)], it, cat.GroupRatio, row.Current, opts); ap != nil {
					row.Actual = ap
					if opts.Use && ap.Usable {
						target = ap.item
					}
				}
			}
			if row.kind == "image" {
				u.UnitPrice = it.Unit
				row.Changed = math.Abs(it.Unit-row.Current.UnitPrice) >= 1e-6
			} else {
				u.InputPerM, u.OutputPerM, u.CacheReadPerM, u.CacheWritePerM = it.In, it.Out, it.CacheRead, it.CacheWrite
				row.Changed = math.Abs(target.In-row.Current.InputPerM) >= 1e-6 || math.Abs(target.Out-row.Current.OutputPerM) >= 1e-6 ||
					(target.CacheRead != nil && !samePrice(target.CacheRead, row.Current.CacheReadPerM)) ||
					(target.CacheWrite != nil && !samePrice(target.CacheWrite, row.Current.CacheWritePerM))
				row.up = target
			}
			row.Upstream = u
			row.CostChanged = costDiffers(row.CurrentCost, row.kind, row.up)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// costDiffers：已保存的上游参考成本价与这次的上游价格是否不同（没有保存过算不同）。
func costDiffers(cur *curPrice, kind string, up *upItem) bool {
	if up == nil {
		return false
	}
	if cur == nil {
		return true
	}
	if kind == "image" {
		return math.Abs(cur.UnitPrice-up.Unit) >= 1e-6
	}
	return math.Abs(cur.InputPerM-up.In) >= 1e-6 || math.Abs(cur.OutputPerM-up.Out) >= 1e-6 || !samePrice(cur.CacheReadPerM, up.CacheRead) || !samePrice(cur.CacheWritePerM, up.CacheWrite)
}

// saveCostPrice 把上游价格存为该渠道 + 上游模型名的参考成本价（不影响展示 / 扣费单价）。
func (s *Server) saveCostPrice(ctx context.Context, channelID, upstreamName, kind, source string, up *upItem) error {
	var unit any
	in, out := up.In, up.Out
	cr, cw := up.CacheRead, up.CacheWrite
	if kind == "image" {
		unit, in, out, cr, cw = up.Unit, 0, 0, nil, nil
	}
	_, err := s.DB.Exec(ctx,
		`INSERT INTO channel_cost_prices (channel_id, upstream_name, input_per_m, output_per_m, cache_read_per_m, cache_write_per_m, unit_price, source, synced_at)
		 VALUES ($1, lower($2), $3, $4, $5, $6, $7, $8, now())
		 ON CONFLICT (channel_id, upstream_name) DO UPDATE SET input_per_m=EXCLUDED.input_per_m, output_per_m=EXCLUDED.output_per_m,
		   cache_read_per_m=EXCLUDED.cache_read_per_m, cache_write_per_m=EXCLUDED.cache_write_per_m, unit_price=EXCLUDED.unit_price, source=EXCLUDED.source, synced_at=now()`,
		channelID, upstreamName, in, out, cr, cw, unit, source)
	return err
}

// syncParams 取 group / markup：请求里给了就用，否则用渠道的同步设置。
func syncParams(c *chanUp, group *string, markup *float64) (string, float64, *apiFail) {
	g, m := c.Sync.Group, c.Sync.Markup
	if group != nil {
		g = strings.TrimSpace(*group)
	}
	if markup != nil {
		m = *markup
	}
	if math.IsNaN(m) || m < 0.01 || m > 100 {
		return "", 0, fail(http.StatusBadRequest, "sync.invalid", "markup 需在 0.01 到 100 之间")
	}
	return g, m, nil
}

func sortedGroups(g map[string]float64) []map[string]any {
	names := make([]string, 0, len(g))
	for n := range g {
		names = append(names, n)
	}
	slices.Sort(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		out = append(out, map[string]any{"name": n, "ratio": g[n]})
	}
	return out
}

// upstreamPricingPreview：POST /platform/channels/{id}/upstream/pricing/preview?group=&markup=
func (s *Server) upstreamPricingPreview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.loadChanUp(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	var gp *string
	if r.URL.Query().Has("group") {
		g := r.URL.Query().Get("group")
		gp = &g
	}
	var mp *float64
	if v := r.URL.Query().Get("markup"); v != "" {
		var f float64
		if _, err := fmt.Sscanf(v, "%g", &f); err != nil {
			writeErr(w, http.StatusBadRequest, "sync.invalid", "markup 不是有效数字")
			return
		}
		mp = &f
	}
	group, markup, f := syncParams(c, gp, mp)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	cat, f := s.fetchCatalog(ctx, c, group, markup)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	ao, okAO := parseActualOpts(r, markup)
	if !okAO {
		writeErr(w, http.StatusBadRequest, "sync.invalid", "actualDays 需在 1 到 90 之间，threshold 需在 0 到 100 之间")
		return
	}
	list, err := s.syncRowsOpt(ctx, c, cat, ao)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if list == nil {
		list = []*syncRow{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": list, "groups": sortedGroups(cat.Groups), "group": group, "markup": markup, "currency": s.currencyOf(ctx),
		"actualDays": ao.Days, "threshold": ao.Threshold, "costBasis": s.billingCfg(ctx).CostBasis, "applyToSellPrice": c.Sync.ApplyToSellPrice})
}

type applyResult struct {
	Updated int              `json:"updated"` // 覆盖了展示 / 扣费单价的模型数（applyToSellPrice=false 时为 0）
	Skipped int              `json:"skipped"`
	Details []map[string]any `json:"details"`
	// CostSaved：写入 / 更新了上游参考成本价的条数；ApplyToSellPrice：本次是否覆盖了展示价
	CostSaved        int  `json:"costSaved"`
	ApplyToSellPrice bool `json:"applyToSellPrice"`
}

// applyPricing 把上游价格存为参考成本价；sell=true 时同时写进本地模型单价（mode=fill 只补空价格，overwrite 覆盖）。names 为空 = 全部有变化的。
func (s *Server) applyPricing(ctx context.Context, c *chanUp, cat *upCatalog, mode string, names []string, sell bool) (*applyResult, error) {
	return s.applyPricingOpt(ctx, c, cat, mode, names, actualOpts{}, sell)
}

// applyPricingOpt 同 applyPricing；opts.Use 时用“实际折算价”（样本足够的聊天模型）代替上游公示价。
func (s *Server) applyPricingOpt(ctx context.Context, c *chanUp, cat *upCatalog, mode string, names []string, opts actualOpts, sell bool) (*applyResult, error) {
	list, err := s.syncRowsOpt(ctx, c, cat, opts)
	if err != nil {
		return nil, err
	}
	res := &applyResult{Details: []map[string]any{}, ApplyToSellPrice: sell}
	src := c.Type
	if opts.Use {
		src = "actual"
	}
	for _, row := range list { // 参考成本价：只要上游给了价格就保存（与是否覆盖展示价无关）
		if row.up == nil || (len(names) > 0 && !slices.Contains(names, row.UpstreamName)) || (len(names) == 0 && !row.CostChanged) {
			continue
		}
		if err := s.saveCostPrice(ctx, c.ID, row.UpstreamName, row.kind, src, row.up); err != nil {
			return res, err
		}
		res.CostSaved++
	}
	if !sell {
		for _, row := range list {
			if row.up == nil && (len(names) == 0 || slices.Contains(names, row.UpstreamName)) {
				res.Skipped++
				res.Details = append(res.Details, map[string]any{"model": row.Model, "upstreamName": row.UpstreamName, "status": "skipped", "reason": row.Note})
			} else if row.up != nil && (len(names) == 0 && row.CostChanged || slices.Contains(names, row.UpstreamName)) {
				res.Details = append(res.Details, map[string]any{"model": row.Model, "upstreamName": row.UpstreamName, "status": "cost_saved"})
			}
		}
		return res, nil
	}
	skip := func(row *syncRow, why string) {
		res.Skipped++
		res.Details = append(res.Details, map[string]any{"model": row.Model, "upstreamName": row.UpstreamName, "status": "skipped", "reason": why})
	}
	for _, row := range list {
		if len(names) > 0 && !slices.Contains(names, row.UpstreamName) {
			continue
		}
		if row.up == nil {
			skip(row, row.Note)
			continue
		}
		if len(names) == 0 && !row.Changed {
			continue
		}
		var sets []string
		var args []any
		set := func(col string, v any) {
			args = append(args, v)
			sets = append(sets, fmt.Sprintf("%s=$%d", col, len(args)+1))
		}
		fields := []string{}
		empty := func(cur float64) bool { return cur <= 0 }
		if row.kind == "image" {
			if (mode == "overwrite" && row.up.Unit != row.Current.UnitPrice) || (mode != "overwrite" && empty(row.Current.UnitPrice)) {
				fields = append(fields, "unitPrice")
			}
		} else {
			if (mode == "overwrite" && row.up.In != row.Current.InputPerM) || (mode != "overwrite" && empty(row.Current.InputPerM)) {
				set("price_input_per_m", row.up.In)
				fields = append(fields, "inputPerM")
			}
			if (mode == "overwrite" && row.up.Out != row.Current.OutputPerM) || (mode != "overwrite" && empty(row.Current.OutputPerM)) {
				set("price_output_per_m", row.up.Out)
				fields = append(fields, "outputPerM")
			}
			if row.up.CacheRead != nil && ((mode == "overwrite" && !samePrice(row.up.CacheRead, row.Current.CacheReadPerM)) || (mode != "overwrite" && row.Current.CacheReadPerM == nil)) {
				set("price_cache_read_per_m", *row.up.CacheRead)
				fields = append(fields, "cacheReadPerM")
			}
			if row.up.CacheWrite != nil && ((mode == "overwrite" && !samePrice(row.up.CacheWrite, row.Current.CacheWritePerM)) || (mode != "overwrite" && row.Current.CacheWritePerM == nil)) {
				set("price_cache_write_per_m", *row.up.CacheWrite)
				fields = append(fields, "cacheWritePerM")
			}
		}
		if len(fields) == 0 {
			skip(row, "没有需要更新的价格")
			continue
		}
		if row.kind == "image" {
			_, err = s.DB.Exec(ctx, `UPDATE models SET media=jsonb_set(media,'{unitPrice}',to_jsonb($2::numeric)) WHERE id=$1`, row.modelID, row.up.Unit)
		} else {
			_, err = s.DB.Exec(ctx, `UPDATE models SET `+strings.Join(sets, ",")+` WHERE id=$1`, append([]any{row.modelID}, args...)...)
		}
		if err != nil {
			return res, err
		}
		res.Updated++
		res.Details = append(res.Details, map[string]any{"model": row.Model, "upstreamName": row.UpstreamName, "status": "updated", "fields": fields})
	}
	return res, nil
}

// upstreamPricingApply：POST /platform/channels/{id}/upstream/pricing/apply {mode, models, group, markup}
func (s *Server) upstreamPricingApply(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	c, err := s.loadChanUp(ctx, chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	var in struct {
		Mode   string   `json:"mode"`
		Models []string `json:"models"`
		Group  *string  `json:"group"`
		Markup *float64 `json:"markup"`
		// UseActual：用最近 ActualDays 天已匹配记录算出的实际折算价代替公示价（样本不足的模型按公示价）
		UseActual  bool `json:"useActual"`
		ActualDays int  `json:"actualDays"`
		// ApplyToSellPrice：是否同时覆盖展示 / 扣费单价；缺省用渠道同步设置（默认 false，只存参考成本价）
		ApplyToSellPrice *bool `json:"applyToSellPrice"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Mode == "" {
		in.Mode = c.Sync.Mode
	}
	if in.Mode != "fill" && in.Mode != "overwrite" {
		writeErr(w, http.StatusBadRequest, "sync.invalid", "mode 只能是 fill 或 overwrite")
		return
	}
	group, markup, f := syncParams(c, in.Group, in.Markup)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	cat, f := s.fetchCatalog(ctx, c, group, markup)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	ao := actualOpts{Markup: markup}
	if in.UseActual {
		if in.ActualDays == 0 {
			in.ActualDays = 7
		}
		if in.ActualDays < 1 || in.ActualDays > 90 {
			writeErr(w, http.StatusBadRequest, "sync.invalid", "actualDays 需在 1 到 90 之间")
			return
		}
		ao = actualOpts{Days: in.ActualDays, Threshold: 0.1, Markup: markup, Use: true}
	}
	sell := c.Sync.ApplyToSellPrice
	if in.ApplyToSellPrice != nil {
		sell = *in.ApplyToSellPrice
	}
	res, err := s.applyPricingOpt(ctx, c, cat, in.Mode, in.Models, ao, sell)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "channel.upstream_pricing_apply", "channel", c.ID, map[string]any{"mode": in.Mode, "group": group, "markup": markup, "updated": res.Updated, "skipped": res.Skipped, "useActual": in.UseActual, "actualDays": ao.Days,
		"applyToSellPrice": sell, "costSaved": res.CostSaved})
	writeJSON(w, http.StatusOK, res)
}

// ---------- 定时同步 ----------

func (s *Server) auditSystem(ctx context.Context, action, tType, tID string, detail any) {
	d, _ := json.Marshal(detail)
	_, _ = s.DB.Exec(ctx, `INSERT INTO audit_logs (actor_id,action,target_type,target_id,detail) VALUES (NULL,$1,$2,$3,$4)`, action, tType, tID, d)
}

// syncChannelAuto 对一个渠道做一次自动同步：价格（按设置的模式）+ 余额快照，结果写入 sync_settings.lastResult。
func (s *Server) syncChannelAuto(ctx context.Context, id string) {
	c, err := s.loadChanUp(ctx, id)
	if err != nil {
		return
	}
	result := map[string]any{"at": time.Now().UTC().Format(time.RFC3339), "ok": true, "mode": c.Sync.Mode}
	setErr := func(k string, f *apiFail) {
		result["ok"] = false
		result[k] = f.Msg
	}
	if c.Type == "newapi" || c.Type == "oneapi" || c.Type == upOpenRouter {
		if cat, f := s.fetchCatalog(ctx, c, c.Sync.Group, c.Sync.Markup); f != nil {
			setErr("pricingError", f)
		} else if res, err := s.applyPricing(ctx, c, cat, c.Sync.Mode, nil, c.Sync.ApplyToSellPrice); err != nil {
			result["ok"], result["pricingError"] = false, "写入价格失败"
		} else {
			result["updated"], result["skipped"], result["costSaved"], result["applyToSellPrice"] = res.Updated, res.Skipped, res.CostSaved, res.ApplyToSellPrice
		}
	}
	if snap, f := s.fetchBalance(ctx, c); f != nil {
		setErr("balanceError", f)
	} else {
		s.saveBalance(ctx, id, snap)
		result["balanceOk"] = true
	}
	b, _ := json.Marshal(result)
	_, _ = s.DB.Exec(ctx, `UPDATE channels SET sync_settings = sync_settings || jsonb_build_object('lastResult', $2::jsonb) WHERE id=$1`, id, b)
	s.auditSystem(ctx, "channel.upstream_auto_sync", "channel", id, result)
}

// runDueSyncs 认领到期的渠道（原子地推进 lastSyncAt，多实例不会重复）并同步，返回本次同步的渠道数。
func (s *Server) runDueSyncs(ctx context.Context) int {
	rows, err := s.DB.Query(ctx,
		`UPDATE channels SET sync_settings = sync_settings || jsonb_build_object('lastSyncAt', to_char(now() AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"'))
		 WHERE status='active' AND COALESCE((sync_settings->>'autoHours')::int,0) > 0
		   AND (COALESCE(sync_settings->>'lastSyncAt','')='' OR (sync_settings->>'lastSyncAt')::timestamptz <= now() - make_interval(hours => (sync_settings->>'autoHours')::int))
		 RETURNING id::text`)
	if err != nil {
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		s.syncChannelAuto(ctx, id)
	}
	return len(ids)
}
