package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 预设库的“一键更新”：联网取 LiteLLM / models.dev / OpenRouter 公开的模型事实（上下文长度、最大输出、能力），
// 合并成覆盖层存进 settings（键 model_presets_overlay）并立刻生效。覆盖层只补全 / 修正事实数据，
// 不会改动内置规则里精心整理的思考档位、采样范围和可见度。

const (
	presetOverlayKey     = "model_presets_overlay"
	presetRefreshTimeout = 15 * time.Second
	presetSourceMaxBytes = 64 << 20
)

// presetSourceURLs 是三个联网来源（测试里会换成假数据源）。顺序即合并时的优先顺序。
var presetSourceNames = []string{"litellm", "models.dev", "openrouter"}
var presetSourceURLs = map[string]string{
	"litellm":    "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json",
	"models.dev": "https://models.dev/api.json",
	"openrouter": "https://openrouter.ai/api/v1/models",
}

// ---------- 覆盖层 ----------

// overlayEntry 是一个模型名（规整并统一 . _ 为 - 之后）的事实修正；零值字段表示“不改”。
type overlayEntry struct {
	ContextWindow int      `json:"contextWindow,omitempty"`
	MaxOutput     int      `json:"maxOutput,omitempty"`
	AddCaps       []string `json:"addCaps,omitempty"`
	Kind          string   `json:"kind,omitempty"`
	Modalities    []string `json:"inputModalities,omitempty"`
	Sources       []string `json:"sources,omitempty"`
}

type presetRefreshSource struct {
	Name  string `json:"name"`
	OK    bool   `json:"ok"`
	Count int    `json:"count"`
	Error string `json:"error,omitempty"`
}

type presetOverlay struct {
	Prices    map[string]priceUSD     `json:"prices,omitempty"` // presetKey → 参考单价（美元 / 百万 tokens）
	// PriceSources：presetKey → 给出参考单价的聚合库（litellm | models.dev）。旧覆盖层没有这一项：其价格可能来自 OpenRouter 目录，不再采用。
	PriceSources map[string]string `json:"priceSources,omitempty"`
	UpdatedAt string                  `json:"updatedAt"`
	Sources   []presetRefreshSource   `json:"sources"`
	Total     int                     `json:"total"`
	Updated   int                     `json:"updated"`
	Entries   map[string]overlayEntry `json:"entries"`
}

var (
	overlayPtr   atomic.Pointer[presetOverlay]
	overlayMu    sync.Mutex
	overlayStamp time.Time // 最近一次从数据库读到的 settings.updated_at
	overlayLoad  bool      // 是否已经尝试从数据库读过
)

func currentPresetOverlay() *presetOverlay { return overlayPtr.Load() }

// apply 把修正套到基础规则上（base 为 nil 时按事实合成一条）。返回新对象，不改 base。
func (e overlayEntry) apply(base *modelPreset, n string) *modelPreset {
	var p modelPreset
	if base != nil {
		p = *base
		p.Capabilities = slices.Clone(base.Capabilities)
		p.Source = slices.Clone(base.Source)
	} else {
		p = modelPreset{ID: "overlay:" + presetKey(n), Family: n, Vendor: "overlay", Kind: "chat", ThinkingVisibility: "none", InputModalities: []string{"text"}}
		if e.Kind != "" {
			p.Kind = e.Kind
		}
		if len(e.Modalities) > 0 {
			p.InputModalities = slices.Clone(e.Modalities)
		}
	}
	if e.ContextWindow > 0 {
		p.ContextWindow = e.ContextWindow
	}
	if e.MaxOutput > 0 {
		p.MaxOutput = e.MaxOutput
	}
	if p.kind() == "chat" {
		for _, c := range e.AddCaps {
			if !slices.Contains(p.Capabilities, c) {
				p.Capabilities = append(p.Capabilities, c)
			}
		}
		if slices.Contains(e.AddCaps, "vision") && !slices.Contains(p.InputModalities, "image") {
			p.InputModalities = append(slices.Clone(p.InputModalities), "image")
		}
	} else if base == nil {
		p.Capabilities = []string{p.Kind}
	}
	for _, s := range e.Sources {
		if !slices.Contains(p.Source, s) {
			p.Source = append(p.Source, s)
		}
	}
	p.overlay = true
	return &p
}

func overlaySummary() map[string]any {
	ov := currentPresetOverlay()
	if ov == nil {
		return map[string]any{"active": false}
	}
	return map[string]any{
		"active":    true,
		"updatedAt": ov.UpdatedAt,
		"entries":   len(ov.Entries),
		"total":     ov.Total,
		"updated":   ov.Updated,
		"sources":   ov.Sources,
	}
}

// syncPresetOverlay 让内存里的覆盖层与数据库一致（多实例、重启后都靠它）：只在 settings.updated_at 变化时才重新读取。
func (s *Server) syncPresetOverlay(ctx context.Context) {
	overlayMu.Lock()
	defer overlayMu.Unlock()
	var stamp time.Time
	err := s.DB.QueryRow(ctx, `SELECT updated_at FROM settings WHERE key=$1`, presetOverlayKey).Scan(&stamp)
	if err != nil { // 没有这一行：覆盖层已清除
		if overlayLoad || overlayPtr.Load() != nil {
			overlayPtr.Store(nil)
		}
		overlayLoad, overlayStamp = true, time.Time{}
		return
	}
	if overlayLoad && stamp.Equal(overlayStamp) && overlayPtr.Load() != nil {
		return
	}
	var raw []byte
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, presetOverlayKey).Scan(&raw) != nil {
		return
	}
	var ov presetOverlay
	if json.Unmarshal(raw, &ov) != nil || ov.Entries == nil {
		overlayPtr.Store(nil)
	} else {
		overlayPtr.Store(&ov)
	}
	overlayLoad, overlayStamp = true, stamp
}

// ---------- 事实来源解析 ----------

type srcFact struct {
	name      string // 规整后的原始模型名（带点），用来匹配规则
	ctx, out  int
	vision    bool
	tools     bool
	reasoning bool
	web       bool
	kind      string
	mods      []string
	price     *priceUSD
}

func anyInt(v any) int {
	switch x := v.(type) {
	case float64:
		if x > 0 && x < 1e9 {
			return int(x)
		}
	case string:
		var f float64
		if _, err := fmt.Sscan(x, &f); err == nil && f > 0 && f < 1e9 {
			return int(f)
		}
	}
	return 0
}

func anyBool(v any) bool { b, _ := v.(bool); return b }

func anyStrings(v any) []string {
	l, _ := v.([]any)
	out := []string{}
	for _, x := range l {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func lenientUnmarshal(b []byte, v any) error {
	err := json.Unmarshal(b, v)
	var ute *json.UnmarshalTypeError
	if errors.As(err, &ute) {
		return nil // 个别字段类型不对不影响其它条目
	}
	return err
}

func parseLiteLLM(b []byte) (map[string]srcFact, error) {
	var raw map[string]map[string]any
	if err := lenientUnmarshal(b, &raw); err != nil {
		return nil, errors.New("返回的不是有效的 JSON")
	}
	modes := map[string]string{"chat": "chat", "completion": "chat", "responses": "chat", "embedding": "embedding", "rerank": "rerank",
		"image_generation": "image_gen", "video_generation": "video_gen", "audio_transcription": "transcription", "audio_speech": "tts", "moderation": "moderation"}
	out := map[string]srcFact{}
	prefixed := map[string]bool{}
	for id, m := range raw {
		if id == "sample_spec" || bedrockPrefixRe.MatchString(strings.ToLower(id)) {
			continue
		}
		n := normalizeModelName(id)
		if n == "" {
			continue
		}
		k := presetKey(n)
		pre := strings.Contains(id, "/")
		if _, ok := out[k]; ok && !(prefixed[k] && !pre) {
			continue
		}
		ctx := anyInt(m["max_input_tokens"])
		if ctx == 0 {
			ctx = anyInt(m["max_tokens"])
		}
		kind := modes[fmt.Sprint(m["mode"])]
		if kind == "" {
			kind = "chat"
		}
		f := srcFact{name: n, ctx: ctx, out: anyInt(m["max_output_tokens"]), vision: anyBool(m["supports_vision"]), tools: anyBool(m["supports_function_calling"]),
			reasoning: anyBool(m["supports_reasoning"]), web: anyBool(m["supports_web_search"]), kind: kind}
		f.price = liteLLMPrice(m)
		out[k], prefixed[k] = f, pre
	}
	if len(out) == 0 {
		return nil, errors.New("没有解析到任何模型")
	}
	return out, nil
}

var modelsDevFirstParty = []string{"openai", "anthropic", "google", "deepseek", "alibaba", "zhipuai", "moonshotai", "xai", "mistral", "meta", "minimax", "bytedance", "baidu", "tencent"}

func parseModelsDev(b []byte) (map[string]srcFact, error) {
	var raw map[string]struct {
		Models map[string]map[string]any `json:"models"`
	}
	if err := lenientUnmarshal(b, &raw); err != nil {
		return nil, errors.New("返回的不是有效的 JSON")
	}
	provs := make([]string, 0, len(raw))
	for p := range raw {
		provs = append(provs, p)
	}
	rank := func(p string) int {
		if i := slices.Index(modelsDevFirstParty, p); i >= 0 {
			return i
		}
		return 99
	}
	sort.Slice(provs, func(i, j int) bool {
		if ri, rj := rank(provs[i]), rank(provs[j]); ri != rj {
			return ri < rj
		}
		return provs[i] < provs[j]
	})
	out := map[string]srcFact{}
	for _, p := range provs {
		for id, m := range raw[p].Models {
			n := normalizeModelName(id)
			if n == "" {
				continue
			}
			k := presetKey(n)
			if _, ok := out[k]; ok {
				continue
			}
			lim, _ := m["limit"].(map[string]any)
			mod, _ := m["modalities"].(map[string]any)
			in, outm := anyStrings(mod["input"]), anyStrings(mod["output"])
			kind := "chat"
			switch {
			case slices.Contains(outm, "video"):
				kind = "video_gen"
			case slices.Contains(outm, "image") && !slices.Contains(outm, "text"):
				kind = "image_gen"
			case slices.Contains(outm, "audio") && !slices.Contains(outm, "text"):
				kind = "tts"
			}
			out[k] = srcFact{name: n, ctx: anyInt(lim["context"]), out: anyInt(lim["output"]), vision: slices.Contains(in, "image"),
				tools: anyBool(m["tool_call"]), reasoning: anyBool(m["reasoning"]), kind: kind, mods: in, price: modelsDevPrice(m)}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("没有解析到任何模型")
	}
	return out, nil
}

func parseOpenRouter(b []byte) (map[string]srcFact, error) {
	var raw struct {
		Data []map[string]any `json:"data"`
	}
	if err := lenientUnmarshal(b, &raw); err != nil {
		return nil, errors.New("返回的不是有效的 JSON")
	}
	out := map[string]srcFact{}
	for _, m := range raw.Data {
		id, _ := m["id"].(string)
		n := normalizeModelName(id)
		if n == "" {
			continue
		}
		k := presetKey(n)
		if _, ok := out[k]; ok {
			continue
		}
		arch, _ := m["architecture"].(map[string]any)
		top, _ := m["top_provider"].(map[string]any)
		in, outm := anyStrings(arch["input_modalities"]), anyStrings(arch["output_modalities"])
		sp := anyStrings(m["supported_parameters"])
		kind := "chat"
		if len(outm) > 0 && !slices.Contains(outm, "text") {
			kind = "image_gen"
		}
		out[k] = srcFact{name: n, ctx: anyInt(m["context_length"]), out: anyInt(top["max_completion_tokens"]), vision: slices.Contains(in, "image"),
			tools: slices.Contains(sp, "tools"), reasoning: slices.Contains(sp, "reasoning") || slices.Contains(sp, "include_reasoning"), kind: kind, mods: in, price: openRouterPrice(m)}
	}
	if len(out) == 0 {
		return nil, errors.New("没有解析到任何模型")
	}
	return out, nil
}

// fetchPresetSource 下载一个来源（走防 SSRF 的客户端，15 秒超时），返回可直接给管理员看的中文错误。
func (s *Server) fetchPresetSource(ctx context.Context, url string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, presetRefreshTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("来源地址无效")
	}
	req.Header.Set("Accept", "application/json")
	resp, err := netguard.Client(presetRefreshTimeout, s.AllowPrivateNet).Do(req)
	if err != nil {
		var ne net.Error
		switch {
		case errors.Is(err, netguard.ErrBlocked):
			return nil, errors.New("来源地址被安全策略拒绝")
		case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
			return nil, errors.New("请求超时（15 秒）")
		}
		return nil, errors.New("无法连接：" + trunc(err.Error(), 160))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, presetSourceMaxBytes))
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return nil, errors.New("下载超时（15 秒）")
		}
		return nil, errors.New("读取失败：" + trunc(err.Error(), 160))
	}
	return body, nil
}

// ---------- 合并 ----------

type factGroup struct {
	name  string
	facts []srcFact // 与 srcLabels 一一对应
	srcs  []string
}

// consensus 在多个来源给出的数值里挑一个：有两个及以上来源一致的用一致值（agreed=true），否则取第一个来源的值。
func consensus(vals []int) (v int, agreed bool) {
	cnt := map[int]int{}
	first := 0
	for _, x := range vals {
		if x <= 0 {
			continue
		}
		if first == 0 {
			first = x
		}
		cnt[x]++
	}
	best, bc := 0, 0
	for _, x := range vals { // 保持来源顺序，出现次数相同取靠前的
		if x > 0 && cnt[x] > bc {
			best, bc = x, cnt[x]
		}
	}
	if bc >= 2 {
		return best, true
	}
	return first, false
}

// buildOverlay 把各来源的事实合并成覆盖层：只保留相对内置规则“有补全或修正”的条目。
func buildOverlay(parsed map[string]map[string]srcFact, results []presetRefreshSource, now time.Time) *presetOverlay {
	groups := map[string]*factGroup{}
	for _, src := range presetSourceNames {
		for k, f := range parsed[src] {
			g := groups[k]
			if g == nil {
				g = &factGroup{name: f.name}
				groups[k] = g
			}
			g.facts, g.srcs = append(g.facts, f), append(g.srcs, src)
		}
	}
	lib := builtinPresets()
	ov := &presetOverlay{UpdatedAt: now.UTC().Format(time.RFC3339), Sources: results, Total: len(groups), Entries: map[string]overlayEntry{}}
	for k, g := range groups {
		ctxs, outs := []int{}, []int{}
		var vision, tools, reasoning bool
		for _, f := range g.facts {
			ctxs, outs = append(ctxs, f.ctx), append(outs, f.out)
			vision, tools, reasoning = vision || f.vision, tools || f.tools, reasoning || f.reasoning
		}
		ctx, ctxAgreed := consensus(ctxs)
		out, outAgreed := consensus(outs)
		base := lib.match(g.name)
		kind := g.facts[0].kind
		var e overlayEntry
		if base == nil {
			if ctx == 0 && out == 0 && !vision && !tools && !reasoning {
				continue
			}
			e = overlayEntry{ContextWindow: ctx, MaxOutput: out, Kind: kind}
			if kind != "chat" { // 非聊天模型的“最大输出”常是向量维度之类，不采用
				e.MaxOutput = 0
				if kind != "embedding" && kind != "rerank" {
					e.ContextWindow = 0
				}
			}
			if g.facts[0].mods != nil {
				e.Modalities = mapModalities(g.facts[0].mods)
			}
		} else {
			if base.kind() != "chat" || kind != "chat" {
				continue
			}
			if ctx > 0 && (base.ContextWindow == 0 || (ctxAgreed && ctx != base.ContextWindow)) {
				e.ContextWindow = ctx
			}
			if out > 0 && (base.MaxOutput == 0 || (outAgreed && out != base.MaxOutput)) {
				e.MaxOutput = out
			}
			// 输出上限不应超过上下文
			if lim := max(base.ContextWindow, e.ContextWindow); lim > 0 && e.MaxOutput > lim {
				e.MaxOutput = 0
			}
		}
		if kind == "chat" {
			for _, c := range []struct {
				name string
				on   bool
			}{{"vision", vision}, {"tools", tools}, {"reasoning", reasoning}} {
				if c.on && (base == nil || !slices.Contains(base.Capabilities, c.name)) {
					e.AddCaps = append(e.AddCaps, c.name)
				}
			}
		}
		if e.ContextWindow == 0 && e.MaxOutput == 0 && len(e.AddCaps) == 0 && base != nil {
			continue
		}
		e.Sources = slices.Clone(g.srcs)
		ov.Entries[k] = e
	}
	ov.Updated = len(ov.Entries)
	// 参考单价（官方标价）：按来源顺序取第一个给出价格的；只采用以厂商官网价为准的聚合库（LiteLLM、models.dev），
	// 不采用 OpenRouter 目录价（它是 OpenRouter 自己的售价，可能与厂商官网不同）。只有 OpenRouter 有价的模型不给参考价，由管理员手填。
	ov.Prices = map[string]priceUSD{}
	ov.PriceSources = map[string]string{}
	for k, g := range groups {
		for i, f := range g.facts {
			if f.price != nil && f.kind == "chat" && officialPriceSource(g.srcs[i]) {
				ov.Prices[k] = *f.price
				ov.PriceSources[k] = g.srcs[i]
				break
			}
		}
	}
	return ov
}

func mapModalities(in []string) []string {
	out := []string{"text"}
	for _, m := range in {
		if slices.Contains(validModalities, m) && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

// ---------- 接口 ----------

// refreshModelPresets：POST /platform/model-presets/refresh
func (s *Server) refreshModelPresets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	type res struct {
		facts map[string]srcFact
		info  presetRefreshSource
	}
	results := make([]res, len(presetSourceNames))
	var wg sync.WaitGroup
	for i, name := range presetSourceNames {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rs := res{info: presetRefreshSource{Name: name}}
			body, err := s.fetchPresetSource(ctx, presetSourceURLs[name])
			if err == nil {
				switch name {
				case "litellm":
					rs.facts, err = parseLiteLLM(body)
				case "models.dev":
					rs.facts, err = parseModelsDev(body)
				default:
					rs.facts, err = parseOpenRouter(body)
				}
			}
			if err != nil {
				rs.info.Error = err.Error()
				rs.facts = nil
			} else {
				rs.info.OK, rs.info.Count = true, len(rs.facts)
			}
			results[i] = rs
		}()
	}
	wg.Wait()
	parsed := map[string]map[string]srcFact{}
	infos := make([]presetRefreshSource, 0, len(results))
	okCount := 0
	for i, rs := range results {
		infos = append(infos, rs.info)
		if rs.info.OK {
			okCount++
			parsed[presetSourceNames[i]] = rs.facts
		}
	}
	if okCount == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]any{"code": "presets.refresh_failed", "message": "所有来源都获取失败，预设库未改动", "sources": infos})
		return
	}
	ov := buildOverlay(parsed, infos, time.Now())
	b, err := json.Marshal(ov)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := s.DB.Exec(ctx, `INSERT INTO settings (key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=now()`, presetOverlayKey, b); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	overlayMu.Lock()
	overlayPtr.Store(ov)
	overlayLoad = false // 下次同步时按数据库的时间戳重新对齐
	overlayMu.Unlock()
	s.audit(r, "model_presets.refresh", "setting", presetOverlayKey, map[string]any{"sources": infos, "updated": ov.Updated, "total": ov.Total})
	writeJSON(w, http.StatusOK, map[string]any{
		"sources": infos, "updated": ov.Updated, "total": ov.Total, "updatedAt": ov.UpdatedAt, "rules": len(builtinPresets().rules),
	})
}

// clearPresetOverlay：DELETE /platform/model-presets/overlay —— 清除联网更新的覆盖层，恢复内置规则。
func (s *Server) clearPresetOverlay(w http.ResponseWriter, r *http.Request) {
	if _, err := s.DB.Exec(r.Context(), `DELETE FROM settings WHERE key=$1`, presetOverlayKey); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	overlayMu.Lock()
	overlayPtr.Store(nil)
	overlayLoad, overlayStamp = true, time.Time{}
	overlayMu.Unlock()
	s.audit(r, "model_presets.clear_overlay", "setting", presetOverlayKey, nil)
	w.WriteHeader(http.StatusNoContent)
}
