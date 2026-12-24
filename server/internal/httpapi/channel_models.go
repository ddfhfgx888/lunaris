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
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

const fetchModelsTimeout = 15 * time.Second

// parseUpstreamModels 兼容 OpenAI 的 {"data":[{"id":..}]}、Ollama / Gemini 风格的 {"models":[{"name"|"model"|"id":..}]}，以及直接的数组 / 字符串数组。
func parseUpstreamModels(body []byte) ([]string, error) {
	var top any
	if err := json.Unmarshal(body, &top); err != nil {
		return nil, errors.New("上游返回的不是有效的 JSON")
	}
	var list []any
	switch v := top.(type) {
	case []any:
		list = v
	case map[string]any:
		for _, k := range []string{"data", "models", "result", "items"} {
			if l, ok := v[k].([]any); ok {
				list = l
				break
			}
		}
		if list == nil {
			return nil, errors.New("上游返回的内容里没有模型列表（既无 data 也无 models）")
		}
	default:
		return nil, errors.New("上游返回的内容无法识别")
	}
	seen := map[string]bool{}
	out := []string{}
	for _, it := range list {
		name := ""
		switch x := it.(type) {
		case string:
			name = x
		case map[string]any:
			for _, k := range []string{"id", "model", "name"} {
				if s, _ := x[k].(string); s != "" {
					name = s
					break
				}
			}
		}
		name = strings.TrimPrefix(strings.TrimSpace(name), "models/")
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	return out, nil
}

// fetchUpstreamModels 用渠道的 Key 调用 GET {base}/models。失败时返回可以直接给管理员看的中文说明。
func (s *Server) fetchUpstreamModels(ctx context.Context, baseURL, apiKey string) ([]string, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchModelsTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/models", nil)
	if err != nil {
		return nil, errors.New("渠道的 Base URL 无效")
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	req.Header.Set("Accept", "application/json")
	resp, err := netguard.Client(fetchModelsTimeout, s.AllowPrivateNet).Do(req)
	if err != nil {
		var ne net.Error
		switch {
		case errors.Is(err, netguard.ErrBlocked):
			return nil, errors.New(msgPrivateNet)
		case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
			return nil, errors.New("请求上游超时（15 秒），请检查渠道地址是否可达")
		}
		return nil, errors.New("无法连接上游：" + trunc(err.Error(), 160))
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("上游拒绝了渠道的 Key（HTTP %d），请检查 Key 是否有效", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed:
		return nil, errors.New("上游不支持 /models 接口（HTTP " + fmt.Sprint(resp.StatusCode) + "），请手动添加模型")
	case resp.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("上游返回 HTTP %d：%s", resp.StatusCode, trunc(scrubSecretsForLog(string(body)), 160))
	}
	return parseUpstreamModels(body)
}

// channelForFetch 读取渠道的地址与第一个能解密的 Key。
func (s *Server) channelForFetch(w http.ResponseWriter, r *http.Request) (id, base, key string, ok bool) {
	id = chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	var keys [][]byte
	if err := s.DB.QueryRow(r.Context(), `SELECT base_url, keys_enc FROM channels WHERE id=$1`, id).Scan(&base, &keys); err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	for _, k := range keys {
		if v, err := s.Vault.Open(k); err == nil {
			key = v
			break
		}
	}
	if key == "" {
		writeErr(w, http.StatusBadRequest, "channel.no_key", "渠道没有可用的 Key")
		return
	}
	return id, base, key, true
}

// fetchChannelModels：POST /platform/channels/{id}/fetch-models
func (s *Server) fetchChannelModels(w http.ResponseWriter, r *http.Request) {
	id, _, key, ok := s.channelForFetch(w, r)
	if !ok {
		return
	}
	s.syncPresetOverlay(r.Context())
	cf, cerr := s.loadChanFull(r.Context(), id)
	if cerr != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	names, err := s.listProviderModels(r.Context(), cf, key)
	if err != nil {
		writeErr(w, http.StatusBadGateway, "channel.fetch_failed", err.Error())
		return
	}
	imported := map[string]bool{}
	if rows, err := s.DB.Query(r.Context(), `SELECT upstream_name FROM model_routes WHERE channel_id=$1`, id); err == nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				imported[n] = true
			}
		}
		rows.Close()
	}
	slices.Sort(names)
	out := make([]map[string]any, 0, len(names))
	for _, n := range names {
		if pr := matchPreset(n); pr != nil && pr.kind() == "video_gen" && !s.videoEnabled(r.Context()) {
			continue // 视频生成总开关关闭：不展示视频模型
		}
		out = append(out, map[string]any{"upstreamName": n, "alreadyImported": imported[n], "preset": s.presetJSON(r.Context(), n, matchPreset(n)), "priceSuggestion": s.priceSuggestion(r.Context(), n, matchPreset(n))})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

type importItem struct {
	UpstreamName string       `json:"upstreamName"`
	Slug         string       `json:"slug"`
	DisplayName  string       `json:"displayName"`
	Params       *modelFields `json:"params"`
	// Purposes / Provider：同时设置新建路由的用途与（OpenRouter）provider 偏好；都可选
	Purposes []string    `json:"purposes"`
	Provider *orProvider `json:"provider"`
}

// presetFields 把预设换成与手动填写相同的字段结构。
func presetFields(p *modelPreset) *modelFields {
	f := &modelFields{}
	if p == nil {
		return f
	}
	cw, mo := p.ContextWindow, p.MaxOutput
	f.ContextWindow, f.MaxOutput = &cw, &mo
	if st := p.streaming(); !st {
		f.SupportsStreaming = &st
	}
	if p.Notes != "" {
		n := p.Notes
		f.Notes = &n
	}
	caps := slices.Clone(nonNil(p.Capabilities))
	f.Capabilities = &caps
	mods := slices.Clone(nonNil(p.InputModalities))
	f.InputModalities = &mods
	vis := p.visibility()
	f.ThinkingVisibility = &vis
	if p.Media != nil {
		m := *p.Media
		f.Media = nullable[mediaCfg]{Set: true, Val: &m}
	}
	if p.Reasoning != nil {
		c := *p.Reasoning
		c.Levels = slices.Clone(c.Levels)
		f.Reasoning = nullable[reasoningCfg]{Set: true, Val: &c}
	}
	for _, x := range []struct {
		dst *nullable[float64]
		src *float64
	}{{&f.TemperatureMin, p.TemperatureMin}, {&f.TemperatureMax, p.TemperatureMax}, {&f.TopPMin, p.TopPMin}, {&f.TopPMax, p.TopPMax}} {
		if x.src != nil {
			x.dst.Set, x.dst.Val = true, x.src
		}
	}
	return f
}

// importChannelModels：POST /platform/channels/{id}/import-models
// 请求体是 [{upstreamName, slug?, displayName?, params?}] 或 {"models": [...]}。没给 params 的按预设自动补全。
func (s *Server) importChannelModels(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var raw json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	var items []importItem
	if json.Unmarshal(raw, &items) != nil {
		var wrap struct {
			Models []importItem `json:"models"`
		}
		if json.Unmarshal(raw, &wrap) != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
			return
		}
		items = wrap.Models
	}
	if len(items) == 0 || len(items) > 200 {
		writeErr(w, http.StatusBadRequest, "request.invalid", "一次导入 1 到 200 个模型")
		return
	}
	ctx := r.Context()
	s.syncPresetOverlay(ctx)
	cu, err := s.loadChanUp(ctx, id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	for i := range items {
		var msg string
		if items[i].Purposes, msg = normPurposes(items[i].Purposes); msg != "" {
			writeErr(w, http.StatusBadRequest, "request.invalid", msg)
			return
		}
		if msg = items[i].Provider.validate("provider"); msg != "" {
			writeErr(w, http.StatusBadRequest, "request.invalid", msg)
			return
		}
	}
	// OpenRouter：模型 id 带厂商前缀与变体（vendor/model[:variant]），默认 slug 去前缀、变体写成 -free 等后缀，名称与价格取自它的模型目录
	var orCat map[string]orModel
	if cu.Type == upOpenRouter {
		orCat = s.orCatalogFor(ctx, cu)
	}
	bill := s.billingCfg(ctx)
	usdRate := bill.UsdRate
	orCosts := map[string]*upItem{}
	imported := map[string]bool{}
	if rows, err := s.DB.Query(ctx, `SELECT upstream_name FROM model_routes WHERE channel_id=$1`, id); err == nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				imported[n] = true
			}
		}
		rows.Close()
	}
	taken := map[string]bool{}
	if rows, err := s.DB.Query(ctx, `SELECT slug FROM models`); err == nil {
		for rows.Next() {
			var n string
			if rows.Scan(&n) == nil {
				taken[n] = true
			}
		}
		rows.Close()
	}

	created := []map[string]any{}
	skipped := []map[string]any{}
	skip := func(name, code, why string) {
		skipped = append(skipped, map[string]any{"upstreamName": name, "code": code, "reason": why})
	}
	// 预设与价格建议要读设置和价格表，在开事务之前算好（见 rowQuerier）
	presets, suggested := make([]*modelPreset, len(items)), make([]*modelFields, len(items))
	for i, it := range items {
		if up := strings.TrimSpace(it.UpstreamName); it.Params == nil && up != "" {
			presets[i] = matchPreset(up)
			suggested[i] = presetFields(presets[i])
			if cu.Type != upOpenRouter { // OpenRouter 渠道导入的模型不带任何价格，统一由“按官方价覆盖”定价
				s.applyPriceSuggestion(ctx, suggested[i], up, presets[i])
			}
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	for i, it := range items {
		up := strings.TrimSpace(it.UpstreamName)
		if up == "" || len([]rune(up)) > 200 {
			skip(up, "invalid", "上游模型名为空或过长")
			continue
		}
		if imported[up] {
			skip(up, "already_imported", "该渠道已导入过这个上游模型")
			continue
		}
		f := it.Params
		var preset *modelPreset
		orm, isOR := orCat[up]
		needsPricing := false
		if f == nil {
			preset, f = presets[i], suggested[i]
			if preset != nil && !preset.enabledByDefault() { // 嵌入 / 绘图 / 视频 / 重排等非聊天模型默认不启用
				off := false
				f.Enabled = &off
			}
			if isOR { // OpenRouter 目录价是 OpenRouter 的售价 = 本平台的上游成本：只存为参考成本价，不作展示 / 扣费单价
				if c := orCostItem(orm, cu.Sync.Markup, usdRate); c != nil {
					orCosts[up] = c
				}
			}
			isChat := preset == nil || preset.kind() == "chat"
			if !bill.Disabled && isChat && (f.PriceInputPerM == nil || *f.PriceInputPerM <= 0) && (f.PriceOutputPerM == nil || *f.PriceOutputPerM <= 0) {
				needsPricing = true
				if cu.Type == upOpenRouter { // 未定价的聊天模型扣费为 0：先不启用，定价后再在模型页启用
					off := false
					f.Enabled = &off
				}
			}
		}
		if cu.Type == upOpenRouter && strings.TrimSpace(it.DisplayName) == "" {
			o := parseORID(up)
			name := ""
			if isOR {
				name = orm.Name
				if name == "" {
					name = orm.DisplayName
				}
			}
			it.DisplayName = orDisplayName(name, o)
		}
		dn := strings.TrimSpace(it.DisplayName)
		if dn == "" && f.DisplayName != nil {
			dn = strings.TrimSpace(*f.DisplayName)
		}
		if dn == "" {
			dn = up
		}
		f.DisplayName = &dn
		f.defaultMinTier(up + " " + strings.TrimSpace(it.Slug))
		st, msg := f.build(bill.CreditValue)
		if msg != "" {
			skip(up, "invalid", msg)
			continue
		}
		base := strings.TrimSpace(it.Slug)
		if base == "" {
			base = up
			if cu.Type == upOpenRouter {
				base = parseORID(up).slug()
			}
		}
		if len([]rune(base)) > 100 {
			skip(up, "invalid", "slug 不超过 100 个字")
			continue
		}
		slug := base
		for n := 2; taken[slug]; n++ { // slug 冲突时自动加后缀
			slug = fmt.Sprintf("%s-%d", base, n)
		}
		if _, err := tx.Exec(ctx, `SAVEPOINT imp`); err != nil {
			break
		}
		mid, err := insertModel(ctx, tx, slug, id, up, st)
		if err != nil {
			_, _ = tx.Exec(ctx, `ROLLBACK TO SAVEPOINT imp`)
			skip(up, "failed", "写入失败")
			continue
		}
		if len(it.Purposes) > 0 || !it.Provider.empty() {
			x := routeIn{Provider: it.Provider}
			if _, err := tx.Exec(ctx, `UPDATE model_routes SET purposes=$2, extra=$3 WHERE model_id=$1`, mid, it.Purposes, x.extraJSON()); err != nil {
				_, _ = tx.Exec(ctx, `ROLLBACK TO SAVEPOINT imp`)
				skip(up, "failed", "写入路由失败")
				continue
			}
		}
		_, _ = tx.Exec(ctx, `RELEASE SAVEPOINT imp`)
		taken[slug], imported[up] = true, true
		item := map[string]any{"upstreamName": up, "id": mid, "slug": slug, "displayName": dn, "slugChanged": slug != base, "enabled": f.Enabled == nil || *f.Enabled}
		if preset != nil {
			item["matchedRule"], item["kind"] = preset.ID, preset.kind()
			if !preset.enabledByDefault() {
				item["note"] = "这是" + presetKindLabel(preset.kind()) + "模型，已按预设默认不启用；需要时在模型页手动启用"
			}
		}
		if needsPricing {
			item["needsPricing"] = true
			if cu.Type == upOpenRouter {
				item["note"] = "未定价：已先不启用。请在模型页点“按官方价覆盖”（或手动填写单价）后再启用"
			} else {
				item["note"] = "未定价：当前单价为 0，用户使用不扣费。请在模型页点“按官方价覆盖”或手动填写单价"
			}
		}
		created = append(created, item)
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for up, c := range orCosts {
		if imported[up] {
			_ = s.saveCostPrice(ctx, id, up, "chat", upOpenRouter, c)
		}
	}
	s.audit(r, "channel.import_models", "channel", id, map[string]any{"created": len(created), "skipped": len(skipped)})
	writeJSON(w, http.StatusOK, map[string]any{"created": created, "skipped": skipped})
}

// orCostItem 把 OpenRouter 目录价换成本平台单位，作为参考成本价（价格不固定或缺失时为 nil）。
func orCostItem(m orModel, markup, usdRate float64) *upItem {
	f := &modelFields{}
	applyORPrice(f, m, markup, usdRate)
	if f.PriceInputPerM == nil {
		return nil
	}
	return &upItem{In: *f.PriceInputPerM, Out: *f.PriceOutputPerM, CacheRead: f.PriceCacheReadPerM.Val, CacheWrite: f.PriceCacheWritePerM.Val, HasPrice: true, Kind: "chat"}
}

// applyORPrice 用 OpenRouter 模型目录里的价格换算单价（价格不固定或缺失时不动）。只用于参考成本价，不再写进模型的展示 / 扣费单价。
func applyORPrice(f *modelFields, m orModel, markup, usdRate float64) {
	in, ok1 := orPrice(m.Pricing, "prompt")
	out, ok2 := orPrice(m.Pricing, "completion")
	if !ok1 || !ok2 {
		return
	}
	a, b := perMillion(in, markup, usdRate), perMillion(out, markup, usdRate)
	f.PriceInputPerM, f.PriceOutputPerM = &a, &b
	if v, ok := orPrice(m.Pricing, "input_cache_read"); ok && v > 0 {
		x := perMillion(v, markup, usdRate)
		f.PriceCacheReadPerM = nullable[float64]{Set: true, Val: &x}
	}
	if v, ok := orPrice(m.Pricing, "input_cache_write"); ok && v > 0 {
		x := perMillion(v, markup, usdRate)
		f.PriceCacheWritePerM = nullable[float64]{Set: true, Val: &x}
	}
}
