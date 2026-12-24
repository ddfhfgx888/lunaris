package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// “官方标价”价格表：从集中报价的聚合库下载一份完整价格表并缓存（settings.official_price_table），
// “按官方价覆盖”从这份缓存里按模型名匹配（名称规范化沿用预设库）。
//  - 主来源：LiteLLM 的 model_prices_and_context_window.json（只取厂商直连条目：无前缀的 id，或 openai / anthropic / gemini / deepseek / xai 等厂商前缀）；
//  - 补充：models.dev 的 api.json（只取厂商自己的 provider）；
//  - 不使用 OpenRouter 目录价（那是 OpenRouter 的售价）；LiteLLM 里 openrouter/、bedrock、azure 等转售条目也不采用。
// 对用户与界面只显示“官方标价（价格表更新于 …）”，来源名只在管理端作为“参考来源”出现。

const priceTableKey = "official_price_table"

// priceTableSources：按顺序合并，先到先得（测试里会替换成假地址）。
var priceTableSources = []struct{ Name, URL string }{
	{"litellm", "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"},
	{"models.dev", "https://models.dev/api.json"},
}

var priceTableRefreshEvery = 24 * time.Hour

type priceTableEntry struct {
	priceUSD
	Src string `json:"src"` // litellm | models.dev
	ID  string `json:"id"`  // 来源里的原始模型 id
}

type priceTable struct {
	UpdatedAt     string                     `json:"updatedAt"`
	LastAttemptAt string                     `json:"lastAttemptAt"`
	Sources       []presetRefreshSource      `json:"sources"`
	Prices        map[string]priceTableEntry `json:"prices"`
}

var (
	priceTablePtr    atomic.Pointer[priceTable]
	priceTableMu     sync.Mutex
	priceTableLoaded time.Time
)

func currentPriceTable() *priceTable { return priceTablePtr.Load() }

// ensurePriceTable 从数据库读缓存（最多 1 分钟读一次）。
func (s *Server) ensurePriceTable(ctx context.Context) *priceTable {
	if s.DB == nil {
		return currentPriceTable()
	}
	priceTableMu.Lock()
	defer priceTableMu.Unlock()
	if !priceTableLoaded.IsZero() && time.Since(priceTableLoaded) < time.Minute {
		return currentPriceTable()
	}
	var v []byte
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, priceTableKey).Scan(&v) == nil {
		var t priceTable
		if json.Unmarshal(v, &t) == nil {
			priceTablePtr.Store(&t)
		}
	} else {
		priceTablePtr.Store(nil)
	}
	priceTableLoaded = time.Now()
	return currentPriceTable()
}

func invalidatePriceTable() {
	priceTableMu.Lock()
	priceTableLoaded = time.Time{}
	priceTableMu.Unlock()
}

// LiteLLM 里可视为厂商官方价的 provider。
var liteLLMFirstParty = []string{"openai", "text-completion-openai", "anthropic", "gemini", "deepseek", "xai", "mistral", "dashscope", "moonshot", "zai",
	"volcengine", "minimax", "cohere_chat", "cohere", "perplexity"}

var dateSuffixRe = regexp.MustCompile(`-(\d{8}|\d{4}-\d{2}-\d{2}|\d{4})$`)

// priceKeys 是一个模型名在价格表里的候选键：规范化名、版本点 / 横线写法、去掉日期后缀。
func priceKeys(name string) []string {
	n := normalizeModelName(name)
	if n == "" {
		return nil
	}
	var out []string
	add := func(x string) {
		if k := presetKey(x); x != "" && !slices.Contains(out, k) {
			out = append(out, k)
		}
	}
	add(n)
	for _, a := range versionAlts(n) {
		add(a)
	}
	if d := dateSuffixRe.ReplaceAllString(n, ""); d != n {
		add(d)
	}
	add(strings.TrimSuffix(n, "-latest"))
	return out
}

func parseLiteLLMPrices(b []byte) (map[string]priceTableEntry, error) {
	var raw map[string]map[string]any
	if err := lenientUnmarshal(b, &raw); err != nil {
		return nil, errors.New("返回的不是有效的 JSON")
	}
	ids := make([]string, 0, len(raw))
	for id := range raw {
		ids = append(ids, id)
	}
	// 无前缀的厂商直连条目优先，其次厂商前缀条目；同级按 id 排序，结果确定
	rank := func(id string) int {
		if strings.Contains(id, "/") {
			return 1
		}
		return 0
	}
	sort.Slice(ids, func(i, j int) bool {
		if ri, rj := rank(ids[i]), rank(ids[j]); ri != rj {
			return ri < rj
		}
		return ids[i] < ids[j]
	})
	out := map[string]priceTableEntry{}
	aliases := map[string]priceTableEntry{}
	for _, id := range ids {
		m := raw[id]
		low := strings.ToLower(id)
		prov := strings.ToLower(strings.TrimSpace(anyStr(m["litellm_provider"])))
		if id == "sample_spec" || strings.HasPrefix(low, "openrouter/") || prov == "openrouter" || !slices.Contains(liteLLMFirstParty, prov) {
			continue
		}
		if mode := anyStr(m["mode"]); mode != "" && mode != "chat" && mode != "completion" && mode != "responses" {
			continue
		}
		p := liteLLMPrice(m)
		if p == nil {
			continue
		}
		e := priceTableEntry{priceUSD: *p, Src: "litellm", ID: id}
		n := normalizeModelName(id)
		if n == "" {
			continue
		}
		if k := presetKey(n); out[k].ID == "" {
			out[k] = e
		}
		if d := dateSuffixRe.ReplaceAllString(n, ""); d != n {
			if k := presetKey(d); aliases[k].ID == "" {
				aliases[k] = e
			}
		}
	}
	for k, e := range aliases { // 去掉日期后缀的别名：只在没有同名条目时补上
		if out[k].ID == "" {
			out[k] = e
		}
	}
	if len(out) == 0 {
		return nil, errors.New("没有解析到任何价格")
	}
	return out, nil
}

func anyStr(v any) string {
	s, _ := v.(string)
	return s
}

func parseModelsDevPrices(b []byte) (map[string]priceTableEntry, error) {
	var raw map[string]struct {
		Models map[string]map[string]any `json:"models"`
	}
	if err := lenientUnmarshal(b, &raw); err != nil {
		return nil, errors.New("返回的不是有效的 JSON")
	}
	out := map[string]priceTableEntry{}
	for _, p := range modelsDevFirstParty { // 只取厂商自己的 provider（不含 openrouter 等转售方）
		prov, ok := raw[p]
		if !ok {
			continue
		}
		ids := make([]string, 0, len(prov.Models))
		for id := range prov.Models {
			ids = append(ids, id)
		}
		slices.Sort(ids)
		for _, id := range ids {
			m := prov.Models[id]
			mod, _ := m["modalities"].(map[string]any)
			if o := anyStrings(mod["output"]); len(o) > 0 && !slices.Contains(o, "text") {
				continue
			}
			pr := modelsDevPrice(m)
			if pr == nil {
				continue
			}
			n := normalizeModelName(id)
			if n == "" {
				continue
			}
			if k := presetKey(n); out[k].ID == "" {
				out[k] = priceTableEntry{priceUSD: *pr, Src: "models.dev", ID: id}
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("没有解析到任何价格")
	}
	return out, nil
}

// refreshPriceTable 下载全部来源并合并保存；全部失败时保留旧表，只记录这次尝试。
func (s *Server) refreshPriceTable(ctx context.Context) (*priceTable, error) {
	now := time.Now().UTC().Format(time.RFC3339)
	merged := map[string]priceTableEntry{}
	var infos []presetRefreshSource
	ok := 0
	for _, src := range priceTableSources {
		info := presetRefreshSource{Name: src.Name}
		body, err := s.fetchPresetSource(ctx, src.URL) // 防 SSRF 的出站客户端、15 秒超时、64MB 上限
		var got map[string]priceTableEntry
		if err == nil {
			if src.Name == "models.dev" {
				got, err = parseModelsDevPrices(body)
			} else {
				got, err = parseLiteLLMPrices(body)
			}
		}
		if err != nil {
			info.Error = err.Error()
		} else {
			info.OK, info.Count = true, len(got)
			ok++
			for k, e := range got {
				if _, dup := merged[k]; !dup {
					merged[k] = e
				}
			}
		}
		infos = append(infos, info)
	}
	old := s.ensurePriceTable(ctx)
	var t priceTable
	if ok == 0 {
		if old != nil {
			t = *old
		}
		t.LastAttemptAt, t.Sources = now, infos
		s.savePriceTable(ctx, &t)
		return &t, errors.New("所有来源都获取失败，价格表未改动")
	}
	t = priceTable{UpdatedAt: now, LastAttemptAt: now, Sources: infos, Prices: merged}
	s.savePriceTable(ctx, &t)
	return &t, nil
}

func (s *Server) savePriceTable(ctx context.Context, t *priceTable) {
	b, _ := json.Marshal(t)
	_, _ = s.DB.Exec(ctx, `INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, priceTableKey, b)
	invalidatePriceTable()
}

// runPriceTableIfDue：每天自动更新一次（随 10 分钟的上游同步 ticker 检查）。
func (s *Server) runPriceTableIfDue(ctx context.Context) bool {
	if t := s.ensurePriceTable(ctx); t != nil && t.LastAttemptAt != "" {
		if at, err := time.Parse(time.RFC3339, t.LastAttemptAt); err == nil && time.Since(at) < priceTableRefreshEvery {
			return false
		}
	}
	_, _ = s.refreshPriceTable(ctx)
	return true
}

// officialPriceFor 在价格表里找模型名（依次试候选写法），返回价格、命中的条目。
func officialPriceFor(t *priceTable, names ...string) (*priceTableEntry, string) {
	if t == nil {
		return nil, ""
	}
	for _, name := range names {
		for _, k := range priceKeys(name) {
			if e, ok := t.Prices[k]; ok {
				return &e, name
			}
		}
	}
	return nil, ""
}

func priceTableMeta(t *priceTable) map[string]any {
	if t == nil {
		return map[string]any{"updatedAt": nil, "lastAttemptAt": nil, "count": 0, "sources": []any{}, "label": "官方标价（价格表尚未下载）"}
	}
	label := "官方标价（价格表尚未下载）"
	if t.UpdatedAt != "" {
		if at, err := time.Parse(time.RFC3339, t.UpdatedAt); err == nil {
			label = "官方标价（价格表更新于 " + at.In(cnZone).Format("2006-01-02 15:04") + "）"
		}
	}
	srcs := make([]map[string]any, 0, len(t.Sources))
	for _, x := range t.Sources {
		srcs = append(srcs, map[string]any{"name": priceSourceLabel(x.Name), "ok": x.OK, "count": x.Count, "error": x.Error})
	}
	return map[string]any{"updatedAt": nz(strPtr(t.UpdatedAt)), "lastAttemptAt": nz(strPtr(t.LastAttemptAt)), "count": len(t.Prices), "sources": srcs, "label": label}
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// getPriceTable：GET /platform/models/prices/table —— 价格表状态。
func (s *Server) getPriceTable(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, priceTableMeta(s.ensurePriceTable(r.Context())))
}

// postPriceTableRefresh：POST /platform/models/prices/table/refresh —— 立即更新价格表。
func (s *Server) postPriceTableRefresh(w http.ResponseWriter, r *http.Request) {
	t, err := s.refreshPriceTable(r.Context())
	s.audit(r, "model.price_table_refresh", "setting", priceTableKey, map[string]any{"count": len(t.Prices), "ok": err == nil})
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"code": "prices.refresh_failed", "message": err.Error(), "table": priceTableMeta(t)})
		return
	}
	writeJSON(w, http.StatusOK, priceTableMeta(t))
}

// ---------- 按官方价覆盖模型单价 ----------

type officialRow struct {
	ID          string         `json:"id"`
	Slug        string         `json:"slug"`
	DisplayName string         `json:"displayName"`
	Kind        string         `json:"kind"`
	Enabled     bool           `json:"enabled"`
	MatchedName string         `json:"matchedName"`
	Current     curPrice       `json:"current"`
	Official    curPrice       `json:"official"`
	OfficialUSD priceUSD       `json:"officialUsd"`
	Diff        map[string]any `json:"diff"`
	Changed     bool           `json:"changed"`
	Action      string         `json:"action"` // update | unchanged
	Fields      []string       `json:"fields"`
	PriceSource string         `json:"priceSource"`     // 恒为“官方标价”
	RefSource   string         `json:"referenceSource"` // LiteLLM | models.dev（管理端参考）
	Unpriced    bool           `json:"unpriced"`        // 当前没有定价（全 0）
}

type missingRow struct {
	ID          string `json:"id"`
	Slug        string `json:"slug"`
	DisplayName string `json:"displayName"`
	Kind        string `json:"kind"`
	Enabled     bool   `json:"enabled"`
	Unpriced    bool   `json:"unpriced"`
	Reason      string `json:"reason"`
}

func pctDiff(cur, off float64) any {
	if cur <= 0 {
		return nil
	}
	return math.Round((off/cur-1)*10000) / 10000
}

// officialPrices：POST /platform/models/prices/official {dryRun, mode: fill|overwrite, models?: [id|slug]}
func (s *Server) officialPrices(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DryRun *bool    `json:"dryRun"`
		Mode   string   `json:"mode"`
		Models []string `json:"models"`
	}
	if !decode(w, r, &in) {
		return
	}
	dry := in.DryRun == nil || *in.DryRun // 缺省为预览，避免误写
	if in.Mode == "" {
		in.Mode = "fill"
	}
	if in.Mode != "fill" && in.Mode != "overwrite" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "mode 只能是 fill（只补空价格）或 overwrite（覆盖为官方价）")
		return
	}
	ctx := r.Context()
	cfg := s.billingCfg(ctx)
	table := s.ensurePriceTable(ctx)
	rows, err := s.DB.Query(ctx,
		`SELECT m.id::text, m.slug, m.display_name, m.enabled, m.capabilities, m.price_input_per_m::float8, m.price_output_per_m::float8,
		        m.price_cache_read_per_m::float8, m.price_cache_write_per_m::float8, m.price_per_call::float8, COALESCE((m.media->>'unitPrice')::float8,0),
		        COALESCE((SELECT array_agg(r.upstream_name ORDER BY r.priority DESC) FROM model_routes r WHERE r.model_id=m.id), '{}')
		 FROM models m ORDER BY m.slug`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type mrow struct {
		id, slug, name string
		enabled        bool
		caps, ups      []string
		cur            curPrice
		perCall        float64
	}
	var all []mrow
	for rows.Next() {
		var x mrow
		if rows.Scan(&x.id, &x.slug, &x.name, &x.enabled, &x.caps, &x.cur.InputPerM, &x.cur.OutputPerM, &x.cur.CacheReadPerM, &x.cur.CacheWritePerM, &x.perCall, &x.cur.UnitPrice, &x.ups) == nil {
			all = append(all, x)
		}
	}
	rows.Close()
	conv := func(v float64) float64 { return round6(v * cfg.UsdRate) }
	convP := func(v *float64) *float64 {
		if v == nil {
			return nil
		}
		x := conv(*v)
		return &x
	}
	data, missing := []officialRow{}, []missingRow{}
	updated, unchanged := 0, 0
	for _, m := range all {
		if len(in.Models) > 0 && !slices.Contains(in.Models, m.id) && !slices.Contains(in.Models, m.slug) {
			continue
		}
		kind := "chat"
		switch {
		case slices.Contains(m.caps, "image_gen"):
			kind = "image"
		case slices.Contains(m.caps, "video_gen"):
			kind = "video"
		case slices.Contains(m.caps, "tts"):
			kind = "speech"
		case slices.Contains(m.caps, "transcription"):
			kind = "transcribe"
		case slices.ContainsFunc(m.caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) }):
			continue // 嵌入 / 重排 / 审核等不参与计费
		}
		if kind != "chat" {
			unpriced := (kind == "image" || kind == "video") && m.cur.UnitPrice <= 0 || (kind == "speech" || kind == "transcribe") && m.perCall <= 0
			missing = append(missing, missingRow{ID: m.id, Slug: m.slug, DisplayName: m.name, Kind: kind, Enabled: m.enabled, Unpriced: unpriced,
				Reason: "按张 / 按次计价的模型没有统一的官方价格表，请手动填写"})
			continue
		}
		unpriced := m.cur.InputPerM <= 0 && m.cur.OutputPerM <= 0
		e, matched := officialPriceFor(table, append([]string{m.slug}, m.ups...)...)
		if e == nil {
			reason := "价格表里没有这个模型的官方标价，请手动填写"
			if table == nil {
				reason = "价格表尚未下载：请先点“更新价格表”，仍然没有的再手动填写"
			}
			missing = append(missing, missingRow{ID: m.id, Slug: m.slug, DisplayName: m.name, Kind: kind, Enabled: m.enabled, Unpriced: unpriced, Reason: reason})
			continue
		}
		off := curPrice{InputPerM: conv(e.In), OutputPerM: conv(e.Out), CacheReadPerM: convP(e.CacheRead), CacheWritePerM: convP(e.CacheWrite)}
		row := officialRow{ID: m.id, Slug: m.slug, DisplayName: m.name, Kind: kind, Enabled: m.enabled, MatchedName: matched, Current: m.cur, Official: off,
			OfficialUSD: e.priceUSD, PriceSource: "官方标价", RefSource: priceSourceLabel(e.Src), Unpriced: unpriced, Fields: []string{}}
		row.Diff = map[string]any{"inputPerM": round6(off.InputPerM - m.cur.InputPerM), "outputPerM": round6(off.OutputPerM - m.cur.OutputPerM),
			"inputPct": pctDiff(m.cur.InputPerM, off.InputPerM), "outputPct": pctDiff(m.cur.OutputPerM, off.OutputPerM)}
		st := &setter{}
		over := in.Mode == "overwrite"
		if (over && math.Abs(off.InputPerM-m.cur.InputPerM) >= 1e-6) || (!over && m.cur.InputPerM <= 0 && off.InputPerM > 0) {
			st.add("price_input_per_m", off.InputPerM, "")
			row.Fields = append(row.Fields, "inputPerM")
		}
		if (over && math.Abs(off.OutputPerM-m.cur.OutputPerM) >= 1e-6) || (!over && m.cur.OutputPerM <= 0 && off.OutputPerM > 0) {
			st.add("price_output_per_m", off.OutputPerM, "")
			row.Fields = append(row.Fields, "outputPerM")
		}
		if off.CacheReadPerM != nil && ((over && !samePrice(off.CacheReadPerM, m.cur.CacheReadPerM)) || (!over && m.cur.CacheReadPerM == nil)) {
			st.add("price_cache_read_per_m", *off.CacheReadPerM, "")
			row.Fields = append(row.Fields, "cacheReadPerM")
		}
		if off.CacheWritePerM != nil && ((over && !samePrice(off.CacheWritePerM, m.cur.CacheWritePerM)) || (!over && m.cur.CacheWritePerM == nil)) {
			st.add("price_cache_write_per_m", *off.CacheWritePerM, "")
			row.Fields = append(row.Fields, "cacheWritePerM")
		}
		row.Changed = len(row.Fields) > 0
		if row.Changed {
			row.Action = "update"
			updated++
			if !dry {
				if _, err := s.DB.Exec(ctx, `UPDATE models SET `+strings.Join(st.sets, ",")+` WHERE id=$`+itoa(len(st.args)+1), append(st.args, m.id)...); err != nil {
					writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
					return
				}
			}
		} else {
			row.Action = "unchanged"
			unchanged++
		}
		data = append(data, row)
	}
	if !dry {
		s.audit(r, "model.prices_official", "model", "", map[string]any{"mode": in.Mode, "updated": updated, "unchanged": unchanged, "missing": len(missing), "usdRate": cfg.UsdRate})
	}
	writeJSON(w, http.StatusOK, map[string]any{"dryRun": dry, "mode": in.Mode, "currency": cfg.Currency, "usdRate": cfg.UsdRate, "usdRateMode": cfg.UsdRateMode,
		"priceTable": priceTableMeta(table), "data": data, "missing": missing,
		"summary": map[string]any{"total": len(data) + len(missing), "update": updated, "unchanged": unchanged, "missing": len(missing)}})
}
