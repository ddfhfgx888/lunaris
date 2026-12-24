package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
)

// 管理端浏览 OpenRouter 模型：
//   GET /platform/channels/{id}/openrouter/models?q=&vendor=&variant=&page=&pageSize=&refresh=1
//   GET /platform/channels/{id}/openrouter/models/{vendor}/{slug}/endpoints
// 上游列表按渠道缓存 10 分钟（refresh=1 强制刷新）。价格换算成本平台单位：币种 / 百万 tokens（× 渠道加价倍率 × usdRate）。

type orCacheEntry struct {
	at   time.Time
	body []byte
}

type orCacheStore struct {
	mu sync.Mutex
	m  map[string]orCacheEntry
}

var orCache = &orCacheStore{m: map[string]orCacheEntry{}}

func (c *orCacheStore) get(k string) ([]byte, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.m[k]
	if !ok || time.Since(e.at) > orCacheTTL {
		return nil, false
	}
	return e.body, true
}

func (c *orCacheStore) put(k string, b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) > 500 { // 防止端点缓存无限增长
		c.m = map[string]orCacheEntry{}
	}
	c.m[k] = orCacheEntry{at: time.Now(), body: b}
}

func (c *orCacheStore) reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m = map[string]orCacheEntry{}
}

// cachedORGet 读取渠道 base 下的一个公开接口（带缓存）。
func (s *Server) cachedORGet(ctx context.Context, c *chanUp, path string, refresh bool) ([]byte, bool, *apiFail) {
	k := c.ID + "|" + path
	if !refresh {
		if b, ok := orCache.get(k); ok {
			return b, true, nil
		}
	}
	h := map[string]string{}
	if key := s.chanKey(c); key != "" {
		h["Authorization"] = "Bearer " + key
	}
	st, body, f := s.upstreamGET(ctx, strings.TrimRight(c.Base, "/")+path, h)
	if f != nil {
		return nil, false, f
	}
	if st != http.StatusOK {
		return nil, false, statusFail("OpenRouter 请求", st, body)
	}
	orCache.put(k, body)
	return body, false, nil
}

func (s *Server) openRouterChannel(w http.ResponseWriter, r *http.Request) *chanUp {
	c, err := s.loadChanUp(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return nil
	}
	if c.Type != upOpenRouter {
		writeErr(w, http.StatusBadRequest, "channel.not_openrouter", "该渠道的上游类型不是 OpenRouter")
		return nil
	}
	return c
}

// orPriceJSON 把 OpenRouter 的 pricing（美元 / token）换成本平台单位（币种 / 百万 tokens）。
func orPriceJSON(p map[string]any, markup, usd float64) map[string]any {
	out := map[string]any{"inputPerM": nil, "outputPerM": nil, "cacheReadPerM": nil, "cacheWritePerM": nil, "variable": false}
	for k, f := range map[string]string{"prompt": "inputPerM", "completion": "outputPerM", "input_cache_read": "cacheReadPerM", "input_cache_write": "cacheWritePerM"} {
		if v, ok := orPrice(p, k); ok {
			out[f] = perMillion(v, markup, usd)
		} else if _, has := p[k]; has && (k == "prompt" || k == "completion") {
			out["variable"] = true // -1 等：价格不固定
		}
	}
	return out
}

// paramSummary 摘出管理员关心的几项参数支持情况。
func paramSummary(ps []string) map[string]bool {
	has := func(xs ...string) bool {
		return slices.ContainsFunc(xs, func(x string) bool { return slices.Contains(ps, x) })
	}
	return map[string]bool{"tools": has("tools"), "reasoning": has("reasoning", "include_reasoning", "reasoning_effort"),
		"structuredOutputs": has("structured_outputs", "response_format"), "temperature": has("temperature"), "maxTokens": has("max_tokens", "max_completion_tokens")}
}

type orListItem struct {
	ID         string          `json:"id"`
	Vendor     string          `json:"vendor"`
	BaseName   string          `json:"baseName"`
	Variant    string          `json:"variant"`
	Variants   []string        `json:"variants"`
	Name       string          `json:"name"`
	Slug       string          `json:"suggestedSlug"`
	Context    int             `json:"contextLength"`
	MaxOutput  int             `json:"maxOutput"`
	InputMods  []string        `json:"inputModalities"`
	OutputMods []string        `json:"outputModalities"`
	Pricing    map[string]any  `json:"pricing"`
	Params     map[string]bool `json:"params"`
	Reasoning  bool            `json:"reasoning"`
	Imported   bool            `json:"imported"`
	ImportedAs string          `json:"importedAs,omitempty"`
	Created    int64           `json:"created"`
}

// normalizeORModel 把一个 OpenRouter 模型整理成管理端列表项。
func normalizeORModel(m orModel, markup, usd float64) orListItem {
	o := parseORID(m.ID)
	it := orListItem{ID: m.ID, Vendor: o.Vendor, BaseName: o.Base, Variants: nonNil(o.Variants), Slug: o.slug(),
		Pricing: orPriceJSON(m.Pricing, markup, usd), Params: paramSummary(m.SupportedParameters), InputMods: []string{}, OutputMods: []string{}}
	if len(o.Variants) > 0 {
		it.Variant = o.Variants[0]
	}
	name := m.Name
	if name == "" {
		name = m.DisplayName
	}
	it.Name = orDisplayName(name, o)
	switch {
	case m.ContextLength != nil:
		it.Context = *m.ContextLength
	case m.MaxInput != nil:
		it.Context = *m.MaxInput
	}
	if m.TopProvider != nil {
		if m.TopProvider.MaxCompletionTokens != nil {
			it.MaxOutput = *m.TopProvider.MaxCompletionTokens
		}
		if it.Context == 0 && m.TopProvider.ContextLength != nil {
			it.Context = *m.TopProvider.ContextLength
		}
	}
	if m.Architecture != nil {
		it.InputMods, it.OutputMods = nonNil(m.Architecture.InputModalities), nonNil(m.Architecture.OutputModalities)
	}
	it.Reasoning = it.Params["reasoning"] || (len(m.Reasoning) > 0 && string(m.Reasoning) != "null") || slices.Contains(o.Variants, "thinking")
	if n, ok := numOf(m.Created); ok {
		it.Created = int64(n)
	}
	return it
}

// filterORItems 按关键词（id / 名称，空格分隔的多个词须都命中）、厂商、变体过滤。variant=none 表示不带变体的。
func filterORItems(items []orListItem, q, vendor, variant string) []orListItem {
	words := strings.Fields(strings.ToLower(q))
	out := []orListItem{}
	for _, it := range items {
		if vendor != "" && !strings.EqualFold(it.Vendor, vendor) {
			continue
		}
		switch {
		case variant == "none" && len(it.Variants) > 0:
			continue
		case variant != "" && variant != "none" && !slices.Contains(it.Variants, strings.ToLower(variant)):
			continue
		}
		hay := strings.ToLower(it.ID + " " + it.Name)
		ok := true
		for _, w := range words {
			if !strings.Contains(hay, w) {
				ok = false
				break
			}
		}
		if ok {
			out = append(out, it)
		}
	}
	return out
}

func (s *Server) openRouterModels(w http.ResponseWriter, r *http.Request) {
	c := s.openRouterChannel(w, r)
	if c == nil {
		return
	}
	ctx := r.Context()
	qv := r.URL.Query()
	body, cached, f := s.cachedORGet(ctx, c, "/models", qv.Get("refresh") == "1")
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	list, f := parseORModels(body)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	page, _ := strconv.Atoi(qv.Get("page"))
	size, _ := strconv.Atoi(qv.Get("pageSize"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	imported := map[string]string{}
	if rows, err := s.DB.Query(ctx, `SELECT lower(r.upstream_name), m.slug FROM model_routes r JOIN models m ON m.id=r.model_id WHERE r.channel_id=$1`, c.ID); err == nil {
		for rows.Next() {
			var n, slug string
			if rows.Scan(&n, &slug) == nil {
				imported[n] = slug
			}
		}
		rows.Close()
	}
	usd := s.billingCfg(ctx).UsdRate
	all := make([]orListItem, 0, len(list))
	vendors, variants := map[string]int{}, map[string]int{}
	for _, m := range list {
		if m.ID == "" {
			continue
		}
		it := normalizeORModel(m, c.Sync.Markup, usd)
		if slug, ok := imported[strings.ToLower(m.ID)]; ok {
			it.Imported, it.ImportedAs = true, slug
		}
		all = append(all, it)
		vendors[it.Vendor]++
		for _, v := range it.Variants {
			variants[v]++
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	hits := filterORItems(all, qv.Get("q"), qv.Get("vendor"), qv.Get("variant"))
	start := min((page-1)*size, len(hits))
	end := min(start+size, len(hits))
	count := func(m map[string]int) []map[string]any {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		out := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			out = append(out, map[string]any{"name": k, "count": m[k]})
		}
		return out
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": hits[start:end], "total": len(hits), "page": page, "pageSize": size,
		"vendors": count(vendors), "variants": count(variants), "cached": cached, "currency": s.currencyOf(ctx), "markup": c.Sync.Markup})
}

// orEndpoint 是 endpoints 接口里的一个上游端点（字段名以 OpenRouter 的实际响应为准）。
type orEndpoint struct {
	Name                string         `json:"name"`
	ProviderName        string         `json:"provider_name"`
	Tag                 string         `json:"tag"`
	Quantization        string         `json:"quantization"`
	ContextLength       *int           `json:"context_length"`
	MaxCompletionTokens *int           `json:"max_completion_tokens"`
	Pricing             map[string]any `json:"pricing"`
	SupportedParameters []string       `json:"supported_parameters"`
	Status              any            `json:"status"`
	Uptime30m           *float64       `json:"uptime_last_30m"`
	Latency30m          any            `json:"latency_last_30m"`
	Throughput30m       any            `json:"throughput_last_30m"`
}

// normalizeOREndpoints 解析 {"data":{"id","name","endpoints":[...]}}。
func normalizeOREndpoints(body []byte, markup, usd float64) (map[string]any, *apiFail) {
	var d struct {
		Data *struct {
			ID        string       `json:"id"`
			Name      string       `json:"name"`
			Endpoints []orEndpoint `json:"endpoints"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data == nil {
		return nil, fail(http.StatusBadGateway, "upstream.failed", "OpenRouter 返回的端点列表无法解析")
	}
	eps := []map[string]any{}
	quants, providers := []string{}, []string{}
	for _, e := range d.Data.Endpoints {
		q := strings.ToLower(e.Quantization)
		if q == "" {
			q = "unknown"
		}
		if !slices.Contains(quants, q) {
			quants = append(quants, q)
		}
		if e.ProviderName != "" && !slices.Contains(providers, e.ProviderName) {
			providers = append(providers, e.ProviderName)
		}
		eps = append(eps, map[string]any{"provider": e.ProviderName, "tag": e.Tag, "name": e.Name, "quantization": q,
			"contextLength": nz(e.ContextLength), "maxOutput": nz(e.MaxCompletionTokens), "pricing": orPriceJSON(e.Pricing, markup, usd),
			"uptime30m": nz(e.Uptime30m), "latency30m": e.Latency30m, "throughput30m": e.Throughput30m, "status": e.Status,
			"params": paramSummary(e.SupportedParameters)})
	}
	slices.Sort(quants)
	return map[string]any{"id": d.Data.ID, "name": d.Data.Name, "endpoints": eps, "quantizations": quants, "providers": providers}, nil
}

var orPathPart = func(s string) bool {
	return s != "" && len(s) <= 120 && !strings.ContainsAny(s, "/?#\\ ") && s != "." && s != ".."
}

func (s *Server) openRouterEndpoints(w http.ResponseWriter, r *http.Request) {
	c := s.openRouterChannel(w, r)
	if c == nil {
		return
	}
	vendor, slug := chi.URLParam(r, "vendor"), chi.URLParam(r, "slug")
	if v, err := url.PathUnescape(vendor); err == nil {
		vendor = v
	}
	if v, err := url.PathUnescape(slug); err == nil {
		slug = v
	}
	if !orPathPart(vendor) || !orPathPart(slug) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "模型 id 格式不正确（应为 厂商/模型名）")
		return
	}
	body, cached, f := s.cachedORGet(r.Context(), c, "/models/"+url.PathEscape(vendor)+"/"+url.PathEscape(slug)+"/endpoints", r.URL.Query().Get("refresh") == "1")
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	out, f := normalizeOREndpoints(body, c.Sync.Markup, s.billingCfg(r.Context()).UsdRate)
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	out["cached"], out["currency"] = cached, s.currencyOf(r.Context())
	writeJSON(w, http.StatusOK, out)
}

// orCatalogFor 返回渠道缓存中的 OpenRouter 模型（id → 模型）；没有缓存时去拉一次，失败返回 nil（导入时只是少了名称与价格）。
func (s *Server) orCatalogFor(ctx context.Context, c *chanUp) map[string]orModel {
	body, _, f := s.cachedORGet(ctx, c, "/models", false)
	if f != nil {
		return nil
	}
	list, f := parseORModels(body)
	if f != nil {
		return nil
	}
	out := make(map[string]orModel, len(list))
	for _, m := range list {
		out[m.ID] = m
	}
	return out
}
