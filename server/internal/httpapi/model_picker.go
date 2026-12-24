package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// 模型选择器展示（平台设置 model_picker，见 api/CHANGES.md “模型选择器展示配置”一节）。
//
// 选择器默认只列“常用”，其余折叠在“更多模型”。常用列表由服务端集中决定：
//   - pinned（管理员排好序的模型 slug，最多 12 个）非空时：按 pinned 的顺序展示；该用户不可用（套餐不含 / 档位不够 / 没有可用路由）的跳过，
//     并用同厂商里最新的、未被 pinned 的可用模型替补；
//   - pinned 为空（自动规则）时：每个厂商取最新的 perVendorFallback 个（0 = 自动：厂商不超过 3 个时取 2 个，否则 1 个）；
//   - 总数不超过 maxCommon；showRecent 为 true 时客户端再把本机最近使用的（≤5）并入；hideLocked 为 true 时锁定模型只出现在折叠区。
// 模型上的“设为推荐”（featured）与 pinned 是同一件事：打开 = 加到 pinned 末尾，关闭 = 从 pinned 移除；保存 pinned 时 featured 随之同步。
// GET /models 每项返回 featured（在 pinned 里）与 pickerRank（在该用户常用列表里的序号，从 1 起；不在常用里为 null），顶层返回 picker 配置摘要。

const (
	pickerMaxPinned  = 12
	pickerMaxCommon  = 30
	pickerRecentMax  = 5
	pickerDefCommon  = 12
	settingKeyPicker = "model_picker"
)

// 默认厂商顺序（与 Web 选择器原来的 VENDOR_ORDER 一致）
var defaultVendorOrder = []string{"anthropic", "openai", "google", "deepseek", "moonshot", "minimax", "qwen", "zhipu", "xai"}

type pickerCfg struct {
	Pinned            []string          `json:"pinned"`
	MaxCommon         int               `json:"maxCommon"`
	PerVendorFallback int               `json:"perVendorFallback"` // 0 = 自动（1 或 2）
	ShowRecent        bool              `json:"showRecent"`
	HideLocked        bool              `json:"hideLocked"`
	VendorOrder       []string          `json:"vendorOrder"`
	GroupLabels       map[string]string `json:"groupLabels"` // 可选：common / more / locked / 厂商 id → 显示名
}

func defaultPickerCfg() pickerCfg {
	return pickerCfg{Pinned: []string{}, MaxCommon: pickerDefCommon, ShowRecent: true, HideLocked: true, VendorOrder: slices.Clone(defaultVendorOrder), GroupLabels: map[string]string{}}
}

func (s *Server) pickerConfig(ctx context.Context) pickerCfg {
	cfg := defaultPickerCfg()
	if s.DB == nil {
		return cfg
	}
	var raw []byte
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, settingKeyPicker).Scan(&raw) != nil {
		return cfg
	}
	var in struct {
		Pinned            []string          `json:"pinned"`
		MaxCommon         *int              `json:"maxCommon"`
		PerVendorFallback *int              `json:"perVendorFallback"`
		ShowRecent        *bool             `json:"showRecent"`
		HideLocked        *bool             `json:"hideLocked"`
		VendorOrder       []string          `json:"vendorOrder"`
		GroupLabels       map[string]string `json:"groupLabels"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return cfg
	}
	if in.Pinned != nil {
		cfg.Pinned = in.Pinned
	}
	if in.MaxCommon != nil && *in.MaxCommon >= 1 && *in.MaxCommon <= pickerMaxCommon {
		cfg.MaxCommon = *in.MaxCommon
	}
	if in.PerVendorFallback != nil && *in.PerVendorFallback >= 0 && *in.PerVendorFallback <= 5 {
		cfg.PerVendorFallback = *in.PerVendorFallback
	}
	if in.ShowRecent != nil {
		cfg.ShowRecent = *in.ShowRecent
	}
	if in.HideLocked != nil {
		cfg.HideLocked = *in.HideLocked
	}
	if len(in.VendorOrder) > 0 {
		cfg.VendorOrder = in.VendorOrder
	}
	if in.GroupLabels != nil {
		cfg.GroupLabels = in.GroupLabels
	}
	return cfg
}

var pickerKeyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,39}$`)

// validate 校验并规范化（去重、去空白）。slug 是否存在由调用方查库。
func (c *pickerCfg) validate() string {
	seen := map[string]bool{}
	var pins []string
	for _, p := range c.Pinned {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		pins = append(pins, p)
	}
	if len(pins) > pickerMaxPinned {
		return "常用模型最多 12 个"
	}
	if pins == nil {
		pins = []string{}
	}
	c.Pinned = pins
	if c.MaxCommon == 0 {
		c.MaxCommon = pickerDefCommon
	}
	if c.MaxCommon < 1 || c.MaxCommon > pickerMaxCommon {
		return "maxCommon 需在 1 到 30 之间"
	}
	if c.PerVendorFallback < 0 || c.PerVendorFallback > 5 {
		return "perVendorFallback 需在 0 到 5 之间（0 = 自动）"
	}
	var vo []string
	for _, v := range c.VendorOrder {
		v = strings.ToLower(strings.TrimSpace(v))
		if v == "" || slices.Contains(vo, v) {
			continue
		}
		if !pickerKeyRe.MatchString(v) {
			return "vendorOrder 里的厂商 id 只能是小写字母、数字、- _ ."
		}
		vo = append(vo, v)
	}
	if len(vo) > 40 {
		return "vendorOrder 最多 40 项"
	}
	if len(vo) == 0 {
		vo = slices.Clone(defaultVendorOrder)
	}
	c.VendorOrder = vo
	if c.GroupLabels == nil {
		c.GroupLabels = map[string]string{}
	}
	if len(c.GroupLabels) > 50 {
		return "groupLabels 最多 50 项"
	}
	for k, v := range c.GroupLabels {
		v = strings.TrimSpace(v)
		if !pickerKeyRe.MatchString(k) || len([]rune(v)) > 20 {
			return "groupLabels 的键只能是小写字母、数字、- _ .，显示名不超过 20 个字"
		}
		if v == "" {
			delete(c.GroupLabels, k)
		} else {
			c.GroupLabels[k] = v
		}
	}
	return ""
}

func (c pickerCfg) summary() map[string]any {
	mode := "auto"
	if len(c.Pinned) > 0 {
		mode = "pinned"
	}
	return map[string]any{"mode": mode, "maxCommon": c.MaxCommon, "perVendorFallback": c.PerVendorFallback, "showRecent": c.ShowRecent, "hideLocked": c.HideLocked,
		"vendorOrder": c.VendorOrder, "groupLabels": c.GroupLabels, "recentMax": pickerRecentMax}
}

func (c pickerCfg) vendorRank(v string) int {
	if i := slices.Index(c.VendorOrder, v); i >= 0 {
		return i
	}
	if v == "" || v == "other" {
		return 1000
	}
	return 100
}

// ---------- “最新”的判断（与 Web 原来的 cmpNewest 一致：名称里第一段数字逐段比较，大的新）----------

var pickerVerRe = regexp.MustCompile(`\d+(?:[.-]\d+)*`)

func pickerVersion(id, name string) []int {
	m := pickerVerRe.FindString(id + " " + name)
	if m == "" {
		return nil
	}
	var out []int
	for _, p := range strings.FieldsFunc(m, func(r rune) bool { return r == '.' || r == '-' }) {
		n, _ := strconv.Atoi(p)
		out = append(out, n)
	}
	return out
}

func pickerNewer(aID, aName, bID, bName string) bool {
	x, y := pickerVersion(aID, aName), pickerVersion(bID, bName)
	for i := 0; i < max(len(x), len(y)); i++ {
		xi, yi := -1, -1
		if i < len(x) {
			xi = x[i]
		}
		if i < len(y) {
			yi = y[i]
		}
		if xi != yi {
			return xi > yi
		}
	}
	return aName < bName
}

// ---------- 常用列表 ----------

type pickEntry struct {
	Slug, Name, Vendor string
	Locked             bool
}

type pickResult struct {
	Slug, Source string // source: pinned | substitute | auto
	For          string // substitute：替补的是哪个 pinned
}

type pickSkip struct {
	Slug, Reason string
}

// effectivePinned：pinned + 旧数据里打了 featured 标记但不在 pinned 里的模型（按厂商顺序与新旧追加在末尾）。
func (s *Server) effectivePinned(ctx context.Context, cfg pickerCfg) []string {
	out := slices.Clone(cfg.Pinned)
	rows, err := s.DB.Query(ctx, `SELECT slug, display_name FROM models WHERE featured AND enabled`)
	if err != nil {
		return out
	}
	type fm struct{ slug, name, vendor string }
	var extra []fm
	for rows.Next() {
		var x fm
		if rows.Scan(&x.slug, &x.name) == nil && !slices.Contains(out, x.slug) {
			extra = append(extra, x)
		}
	}
	rows.Close()
	if len(extra) == 0 {
		return out
	}
	vend := s.vendorsOf(ctx, func() []string {
		var ss []string
		for _, e := range extra {
			ss = append(ss, e.slug)
		}
		return ss
	}())
	sort.SliceStable(extra, func(i, j int) bool {
		vi, vj := cfg.vendorRank(vend[extra[i].slug]), cfg.vendorRank(vend[extra[j].slug])
		if vi != vj {
			return vi < vj
		}
		return pickerNewer(extra[i].slug, extra[i].name, extra[j].slug, extra[j].name)
	})
	for _, e := range extra {
		out = append(out, e.slug)
	}
	return out
}

// vendorsOf：模型 slug → 选择器厂商 id（与 addPickerMeta 相同的判断）。
func (s *Server) vendorsOf(ctx context.Context, slugs []string) map[string]string {
	items := make([]map[string]any, 0, len(slugs))
	for _, sl := range slugs {
		items = append(items, map[string]any{"id": sl})
	}
	s.addPickerMeta(ctx, items)
	out := map[string]string{}
	for _, it := range items {
		out[it["id"].(string)], _ = it["vendor"].(string)
	}
	return out
}

// computeCommon 按配置算出一个用户（可用模型列表 avail）的常用列表与被跳过的 pinned。
func computeCommon(cfg pickerCfg, pinned []string, avail []pickEntry, vendorOfPinned map[string]string) ([]pickResult, []pickSkip) {
	by := map[string]pickEntry{}
	for _, e := range avail {
		by[e.Slug] = e
	}
	usable := func(e pickEntry) bool { return !e.Locked || !cfg.HideLocked }
	var out []pickResult
	var skips []pickSkip
	taken := map[string]bool{}
	newestOf := func(vendor string) *pickEntry {
		var best *pickEntry
		for i := range avail {
			e := avail[i]
			if e.Vendor != vendor || e.Locked || taken[e.Slug] || slices.Contains(pinned, e.Slug) {
				continue
			}
			if best == nil || pickerNewer(e.Slug, e.Name, best.Slug, best.Name) {
				best = &avail[i]
			}
		}
		return best
	}
	if len(pinned) > 0 {
		for _, p := range pinned {
			if len(out) >= cfg.MaxCommon {
				break
			}
			if e, ok := by[p]; ok && usable(e) && !taken[p] {
				out = append(out, pickResult{Slug: p, Source: "pinned"})
				taken[p] = true
				continue
			}
			reason := "not_available" // 该用户的套餐不含、限组织、没有可用路由或模型已停用
			if e, ok := by[p]; ok && e.Locked {
				reason = "locked"
			}
			skips = append(skips, pickSkip{Slug: p, Reason: reason})
			if v := vendorOfPinned[p]; v != "" {
				if sub := newestOf(v); sub != nil {
					out = append(out, pickResult{Slug: sub.Slug, Source: "substitute", For: p})
					taken[sub.Slug] = true
				}
			}
		}
		return out, skips
	}
	// 自动规则：每个厂商取最新的 N 个
	vendors := map[string][]pickEntry{}
	for _, e := range avail {
		if e.Locked {
			continue
		}
		v := e.Vendor
		if v == "" {
			v = "other"
		}
		vendors[v] = append(vendors[v], e)
	}
	var named []string
	for v := range vendors {
		if v != "other" {
			named = append(named, v)
		}
	}
	per := cfg.PerVendorFallback
	if per == 0 {
		per = 1
		if len(named) <= 3 {
			per = 2
		}
	}
	keys := named
	if len(keys) == 0 {
		keys, per = []string{"other"}, max(per, 4)
	}
	sort.Slice(keys, func(i, j int) bool {
		if ri, rj := cfg.vendorRank(keys[i]), cfg.vendorRank(keys[j]); ri != rj {
			return ri < rj
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys {
		list := vendors[k]
		sort.Slice(list, func(i, j int) bool { return pickerNewer(list[i].Slug, list[i].Name, list[j].Slug, list[j].Name) })
		for i := 0; i < per && i < len(list) && len(out) < cfg.MaxCommon; i++ {
			out = append(out, pickResult{Slug: list[i].Slug, Source: "auto"})
		}
	}
	return out, nil
}

// applyPicker 给 GET /models 的条目补 featured / pickerRank，返回配置摘要（放在响应顶层 picker）。items 已经过 addPickerMeta。
func (s *Server) applyPicker(ctx context.Context, items []map[string]any) map[string]any {
	cfg := s.pickerConfig(ctx)
	pinned := s.effectivePinned(ctx, cfg)
	var avail []pickEntry
	for _, it := range items {
		id, _ := it["id"].(string)
		name, _ := it["displayName"].(string)
		v, _ := it["vendor"].(string)
		locked, _ := it["locked"].(bool)
		avail = append(avail, pickEntry{Slug: id, Name: name, Vendor: v, Locked: locked})
	}
	common, _ := computeCommon(cfg, pinned, avail, s.vendorsOf(ctx, pinned))
	rank := map[string]int{}
	for i, c := range common {
		rank[c.Slug] = i + 1
	}
	for _, it := range items {
		id, _ := it["id"].(string)
		it["featured"] = slices.Contains(pinned, id)
		if r, ok := rank[id]; ok {
			it["pickerRank"] = r
		} else {
			it["pickerRank"] = nil
		}
	}
	sum := cfg.summary()
	if len(pinned) > 0 {
		sum["mode"] = "pinned"
	}
	return sum
}

// ---------- 管理端 ----------

// pickerModels：已启用的聊天模型（管理端选择用）。
func (s *Server) pickerModels(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.DB.Query(ctx, `SELECT m.slug, m.display_name, m.min_tier FROM models m WHERE m.enabled AND NOT (m.capabilities && `+nonChatCapsSQL+`) ORDER BY m.display_name`)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		var slug, name, tier string
		if rows.Scan(&slug, &name, &tier) == nil {
			out = append(out, map[string]any{"id": slug, "displayName": name, "minTier": tier})
		}
	}
	rows.Close()
	s.addPickerMeta(ctx, out)
	return out, nil
}

// getModelPicker：GET /platform/model-picker
func (s *Server) getModelPicker(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.pickerConfig(ctx)
	models, err := s.pickerModels(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"config": cfg, "effectivePinned": s.effectivePinned(ctx, cfg), "summary": cfg.summary(), "models": models,
		"defaults": defaultPickerCfg(), "limits": map[string]any{"maxPinned": pickerMaxPinned, "maxCommon": pickerMaxCommon}})
}

// putModelPicker：PUT /platform/model-picker —— 保存配置；pinned 必须是已启用的聊天模型。保存后 models.featured 与 pinned 同步（在 pinned 里 = 推荐）。
func (s *Server) putModelPicker(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	in := defaultPickerCfg()
	if !decode(w, r, &in) {
		return
	}
	if msg := in.validate(); msg != "" {
		writeErr(w, http.StatusBadRequest, "setting.invalid", msg)
		return
	}
	if len(in.Pinned) > 0 {
		var ok []string
		rows, err := s.DB.Query(ctx, `SELECT slug FROM models m WHERE slug = ANY($1) AND enabled AND NOT (m.capabilities && `+nonChatCapsSQL+`)`, in.Pinned)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		for rows.Next() {
			var sl string
			if rows.Scan(&sl) == nil {
				ok = append(ok, sl)
			}
		}
		rows.Close()
		for _, p := range in.Pinned {
			if !slices.Contains(ok, p) {
				writeErr(w, http.StatusBadRequest, "setting.invalid", "模型 "+p+" 不存在、未启用或不是聊天模型")
				return
			}
		}
	}
	b, _ := json.Marshal(in)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, settingKeyPicker, b); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if _, err := tx.Exec(ctx, `UPDATE models SET featured = (slug = ANY($1)) WHERE featured <> (slug = ANY($1))`, in.Pinned); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "settings.model_picker", "setting", settingKeyPicker, in)
	writeJSON(w, http.StatusOK, map[string]any{"config": in, "effectivePinned": in.Pinned, "summary": in.summary()})
}

// previewModelPicker：GET /platform/model-picker/preview?plan=<id|slug> —— 某个套餐的用户会看到的常用列表（不传 = 默认套餐）。
func (s *Server) previewModelPicker(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	planKey := strings.TrimSpace(r.URL.Query().Get("plan"))
	var g effPlan
	var p *planRow
	var err error
	if planKey == "" {
		p, err = scanPlan(s.DB.QueryRow(ctx, `SELECT `+planCols+` FROM plans p WHERE p.is_default LIMIT 1`))
	} else {
		p, err = scanPlan(s.DB.QueryRow(ctx, `SELECT `+planCols+` FROM plans p WHERE p.id::text=$1 OR p.slug=$1 LIMIT 1`, planKey))
		if err != nil {
			writeErr(w, http.StatusNotFound, "plan.not_found", "套餐不存在")
			return
		}
	}
	if err == nil {
		g = effPlan{planRow: p}
	}
	planID := ""
	if g.planRow != nil {
		planID = g.ID
	}
	rows, err := s.DB.Query(ctx, `SELECT m.slug, m.display_name, m.min_tier FROM models m
		WHERE m.enabled AND NOT (m.capabilities && `+nonChatCapsSQL+`) AND `+modelAllowedSQL+` AND `+routeUsableSQL+` ORDER BY m.display_name`, nullIfEmpty(planID), nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	items := []map[string]any{}
	for rows.Next() {
		var slug, name, tier string
		if rows.Scan(&slug, &name, &tier) != nil || !g.modelListed(slug) {
			continue
		}
		items = append(items, map[string]any{"id": slug, "displayName": name, "locked": !g.tierOK(tier), "minTier": tier})
	}
	rows.Close()
	s.addPickerMeta(ctx, items)
	cfg := s.pickerConfig(ctx)
	pinned := s.effectivePinned(ctx, cfg)
	var avail []pickEntry
	byID := map[string]map[string]any{}
	for _, it := range items {
		id := it["id"].(string)
		byID[id] = it
		v, _ := it["vendor"].(string)
		avail = append(avail, pickEntry{Slug: id, Name: it["displayName"].(string), Vendor: v, Locked: it["locked"].(bool)})
	}
	common, skips := computeCommon(cfg, pinned, avail, s.vendorsOf(ctx, pinned))
	list := []map[string]any{}
	for i, c := range common {
		it := byID[c.Slug]
		list = append(list, map[string]any{"rank": i + 1, "id": c.Slug, "displayName": it["displayName"], "vendor": it["vendor"], "vendorLabel": it["vendorLabel"],
			"locked": it["locked"], "source": c.Source, "substituteFor": c.For})
	}
	sk := []map[string]any{}
	for _, x := range skips {
		sk = append(sk, map[string]any{"id": x.Slug, "reason": x.Reason})
	}
	plan := map[string]any(nil)
	if g.planRow != nil {
		plan = map[string]any{"id": g.ID, "name": g.Name, "slug": g.Slug, "tier": g.Tier}
	}
	writeJSON(w, http.StatusOK, map[string]any{"plan": plan, "common": list, "skipped": sk, "available": len(items), "summary": cfg.summary(),
		"note": "不含用户本机的“最近使用”（showRecent 开启时客户端会并入最多 5 个）与当前选中的模型。"})
}

// syncFeaturedToPicker：模型的“设为推荐”开关变化时，同步 pinned（打开 = 加到末尾，关闭 = 移除）。
func (s *Server) syncFeaturedToPicker(ctx context.Context, slug string, featured bool) {
	cfg := s.pickerConfig(ctx)
	has := slices.Contains(cfg.Pinned, slug)
	switch {
	case featured && !has:
		if len(cfg.Pinned) >= pickerMaxPinned {
			return // 已满 12 个：只保留 featured 标记（effectivePinned 仍会把它追加在末尾，但常用总数受 maxCommon 限制）
		}
		cfg.Pinned = append(cfg.Pinned, slug)
	case !featured && has:
		cfg.Pinned = slices.DeleteFunc(cfg.Pinned, func(x string) bool { return x == slug })
	default:
		return
	}
	b, _ := json.Marshal(cfg)
	_, _ = s.DB.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, settingKeyPicker, b)
}
