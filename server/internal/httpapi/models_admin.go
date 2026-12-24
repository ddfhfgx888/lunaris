package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// nullable 区分“没传”（Set=false）、“传了 null”（Set=true, Val=nil）和“传了值”。
type nullable[T any] struct {
	Set bool
	Val *T
}

func (n *nullable[T]) UnmarshalJSON(b []byte) error {
	n.Set = true
	if string(b) == "null" {
		n.Val = nil
		return nil
	}
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	n.Val = &v
	return nil
}

// modelFields 是创建 / 修改 / 导入模型时可以带的全部字段（都可选）。
type modelFields struct {
	DisplayName         *string                `json:"displayName"`
	Enabled             *bool                  `json:"enabled"`
	Featured            *bool                  `json:"featured"` // 推荐：模型选择器的“常用”里优先显示
	InputPrice          *float64               `json:"inputPrice"`  // 旧字段：积分 / 千 tokens，按 creditValue 换算
	OutputPrice         *float64               `json:"outputPrice"` // 旧字段
	PriceInputPerM      *float64               `json:"priceInputPerM"`
	PriceOutputPerM     *float64               `json:"priceOutputPerM"`
	PriceCacheReadPerM  nullable[float64]      `json:"priceCacheReadPerM"`
	PriceCacheWritePerM nullable[float64]      `json:"priceCacheWritePerM"`
	PricePerCall        *float64               `json:"pricePerCall"` // 听写 / 朗读：币种单位 / 次
	Capabilities        *[]string              `json:"capabilities"`
	ContextWindow       *int                   `json:"contextWindow"`
	MaxOutput           *int                   `json:"maxOutput"`
	TemperatureMin      nullable[float64]      `json:"temperatureMin"`
	TemperatureMax      nullable[float64]      `json:"temperatureMax"`
	TopPMin             nullable[float64]      `json:"topPMin"`
	TopPMax             nullable[float64]      `json:"topPMax"`
	SupportsStreaming   *bool                  `json:"supportsStreaming"`
	Reasoning           nullable[reasoningCfg] `json:"reasoning"`
	ThinkingVisibility  *string                `json:"thinkingVisibility"`
	InputModalities     *[]string              `json:"inputModalities"`
	Notes               *string                `json:"notes"`
	AllowedPlanIDs      *[]string              `json:"allowedPlanIds"`
	AllowedOrgIDs       *[]string              `json:"allowedOrgIds"`
	Media               nullable[mediaCfg]     `json:"media"`
	MinTier             *string                `json:"minTier"` // free | plus | pro
	IdentityVendor      *string                `json:"identityVendor"` // 身份提示词里的开发商；空字符串清除（回到按名称推断）
	IdentityName        *string                `json:"identityName"`   // 身份提示词里的型号名；空字符串清除（回到显示名）
	// DefaultRouteGroupID：模型的默认线路（路由组 id）；null 或空字符串 = 自动（按用途分流）。见 routing_lines.go
	DefaultRouteGroupID nullable[string] `json:"defaultRouteGroupId"`
	// 家族 / 类别覆盖（分流规则按它们匹配，见 model_family.go）；空字符串清除（回到自动判断）
	FamilyOverride *string `json:"familyOverride"`
	ClassOverride  *string `json:"classOverride"`
}

var (
	validVisibility = []string{"full", "summary", "none", "encrypted"}
	validModalities = []string{"text", "image", "audio", "video", "pdf", "file"}
	uuidRe          = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
)

// setter 拼装 UPDATE models 的 SET 子句（$1 固定是模型 id）。
type setter struct {
	sets []string
	args []any
}

func (st *setter) add(col string, v any, cast string) {
	st.args = append(st.args, v)
	st.sets = append(st.sets, fmt.Sprintf("%s=$%d%s", col, len(st.args), cast))
}

func (st *setter) null(col string) { st.sets = append(st.sets, col+"=NULL") }

func rangeErr(name string, v, lo, hi float64) string {
	return fmt.Sprintf("%s 需在 %g 到 %g 之间", name, lo, hi)
}

// build 校验所有字段并生成 SET 子句；校验失败返回中文说明。
func (f *modelFields) build(cv float64) (*setter, string) {
	st := &setter{args: []any{nil}} // $1 = id
	if f.DisplayName != nil {
		n := strings.TrimSpace(*f.DisplayName)
		if n == "" || len([]rune(n)) > 100 {
			return nil, "displayName 不能为空，且不超过 100 个字"
		}
		st.add("display_name", n, "")
	}
	if f.Enabled != nil {
		st.add("enabled", *f.Enabled, "")
	}
	if f.Featured != nil {
		st.add("featured", *f.Featured, "")
	}
	if msg := f.buildPrices(st, cv); msg != "" {
		return nil, msg
	}
	if f.Capabilities != nil {
		list := []string{}
		for _, c := range *f.Capabilities {
			if !slices.Contains(validCapabilities, c) {
				return nil, "capabilities 只能包含 vision、tools、reasoning、web_search、transcription、tts、embedding、rerank、image_gen、video_gen、realtime、moderation"
			}
			if !slices.Contains(list, c) {
				list = append(list, c)
			}
		}
		st.add("capabilities", list, "::text[]")
	}
	if f.ContextWindow != nil {
		if *f.ContextWindow < 0 || *f.ContextWindow > 100_000_000 {
			return nil, "contextWindow 需在 0 到 100000000 之间"
		}
		st.add("context_window", *f.ContextWindow, "")
	}
	if f.MaxOutput != nil {
		if *f.MaxOutput < 0 || *f.MaxOutput > 10_000_000 {
			return nil, "maxOutput 需在 0 到 10000000 之间"
		}
		st.add("max_output", *f.MaxOutput, "")
	}
	rng := func(col, name string, n nullable[float64], lo, hi float64) string {
		if !n.Set {
			return ""
		}
		if n.Val == nil {
			st.null(col)
			return ""
		}
		if *n.Val < lo || *n.Val > hi {
			return rangeErr(name, *n.Val, lo, hi)
		}
		st.add(col, *n.Val, "")
		return ""
	}
	for _, e := range []string{
		rng("temperature_min", "temperatureMin", f.TemperatureMin, 0, 2),
		rng("temperature_max", "temperatureMax", f.TemperatureMax, 0, 2),
		rng("top_p_min", "topPMin", f.TopPMin, 0, 1),
		rng("top_p_max", "topPMax", f.TopPMax, 0, 1),
	} {
		if e != "" {
			return nil, e
		}
	}
	if f.TemperatureMin.Val != nil && f.TemperatureMax.Val != nil && *f.TemperatureMin.Val > *f.TemperatureMax.Val {
		return nil, "temperatureMin 不能大于 temperatureMax"
	}
	if f.TopPMin.Val != nil && f.TopPMax.Val != nil && *f.TopPMin.Val > *f.TopPMax.Val {
		return nil, "topPMin 不能大于 topPMax"
	}
	if f.SupportsStreaming != nil {
		st.add("supports_streaming", *f.SupportsStreaming, "")
	}
	if f.Reasoning.Set {
		if f.Reasoning.Val == nil {
			st.null("reasoning")
		} else {
			if err := f.Reasoning.Val.validate(); err != nil {
				return nil, err.Error()
			}
			b, _ := json.Marshal(f.Reasoning.Val)
			st.add("reasoning", b, "::jsonb")
		}
	}
	if f.ThinkingVisibility != nil {
		if !slices.Contains(validVisibility, *f.ThinkingVisibility) {
			return nil, "thinkingVisibility 只能是 full、summary、none 或 encrypted"
		}
		st.add("thinking_visibility", *f.ThinkingVisibility, "")
	}
	if f.InputModalities != nil {
		list := []string{}
		for _, c := range *f.InputModalities {
			if !slices.Contains(validModalities, c) {
				return nil, "inputModalities 只能包含 text、image、audio、video、pdf、file"
			}
			if !slices.Contains(list, c) {
				list = append(list, c)
			}
		}
		st.add("input_modalities", list, "::text[]")
	}
	if f.MinTier != nil {
		if !slices.Contains(minTiers, *f.MinTier) {
			return nil, "minTier 只能是 free、plus 或 pro"
		}
		st.add("min_tier", *f.MinTier, "")
	}
	for _, x := range []struct {
		col, name string
		v         *string
	}{{"identity_vendor", "identityVendor", f.IdentityVendor}, {"identity_name", "identityName", f.IdentityName}} {
		if x.v == nil {
			continue
		}
		n := strings.TrimSpace(*x.v)
		if len([]rune(n)) > 100 || strings.ContainsAny(n, "\r\n") {
			return nil, x.name + " 不超过 100 个字，且不能换行"
		}
		if n == "" {
			st.null(x.col)
		} else {
			st.add(x.col, n, "")
		}
	}
	if f.FamilyOverride != nil {
		v := strings.ToLower(strings.TrimSpace(*f.FamilyOverride))
		if !validFamilyOverride(v) {
			return nil, "familyOverride 只能含小写字母、数字和 _.-，最长 32"
		}
		if v == "" {
			st.null("family_override")
		} else {
			st.add("family_override", v, "")
		}
	}
	if f.ClassOverride != nil {
		v := strings.TrimSpace(*f.ClassOverride)
		if !validClassOverride(v) {
			return nil, "classOverride 只能是 closed、open-cn、open-other、unknown 或空"
		}
		if v == "" {
			st.null("class_override")
		} else {
			st.add("class_override", v, "")
		}
	}
	if f.DefaultRouteGroupID.Set {
		if v := f.DefaultRouteGroupID.Val; v == nil || *v == "" {
			st.null("default_route_group_id")
		} else if !uuidRe.MatchString(*v) {
			return nil, "defaultRouteGroupId 无效"
		} else {
			st.add("default_route_group_id", strings.ToLower(*v), "::uuid")
		}
	}
	if f.Notes != nil {
		if len([]rune(*f.Notes)) > 2000 {
			return nil, "notes 不超过 2000 个字"
		}
		st.add("notes", *f.Notes, "")
	}
	if f.Media.Set {
		if f.Media.Val == nil {
			st.null("media")
		} else {
			if err := f.Media.Val.validate(); err != nil {
				return nil, err.Error()
			}
			b, _ := json.Marshal(f.Media.Val)
			st.add("media", b, "::jsonb")
		}
	}
	for _, x := range []struct {
		col, name string
		v         *[]string
	}{{"allowed_plan_ids", "allowedPlanIds", f.AllowedPlanIDs}, {"allowed_org_ids", "allowedOrgIds", f.AllowedOrgIDs}} {
		if x.v == nil {
			continue
		}
		ids := []string{}
		for _, id := range *x.v {
			if !uuidRe.MatchString(id) {
				return nil, x.name + " 里有无效的 id"
			}
			if !slices.Contains(ids, strings.ToLower(id)) {
				ids = append(ids, strings.ToLower(id))
			}
		}
		st.add(x.col, ids, "::text[]::uuid[]")
	}
	return st, ""
}

// ---------- 创建模型 ----------

type modelIn struct {
	Slug         string `json:"slug"`
	ChannelID    string `json:"channelId"`
	UpstreamName string `json:"upstreamName"`
	modelFields
}

func (s *Server) createModel(w http.ResponseWriter, r *http.Request) {
	var in modelIn
	if !decode(w, r, &in) {
		return
	}
	in.Slug = strings.TrimSpace(in.Slug)
	if in.Slug == "" || in.ChannelID == "" || strings.TrimSpace(in.UpstreamName) == "" {
		writeErr(w, http.StatusBadRequest, "model.invalid", "slug、渠道和上游模型名必填")
		return
	}
	if len([]rune(in.Slug)) > 100 {
		writeErr(w, http.StatusBadRequest, "model.invalid", "slug 不超过 100 个字")
		return
	}
	if in.DisplayName == nil || strings.TrimSpace(*in.DisplayName) == "" {
		d := in.Slug
		in.DisplayName = &d
	}
	in.modelFields.defaultMinTier(in.Slug + " " + in.UpstreamName)
	st, msg := in.modelFields.build(s.billingCfg(r.Context()).CreditValue)
	if msg == "" {
		msg = s.checkDefaultLine(r.Context(), &in.modelFields)
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "model.invalid", msg)
		return
	}
	tx, err := s.DB.Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(r.Context())
	id, err := insertModel(r.Context(), tx, in.Slug, in.ChannelID, strings.TrimSpace(in.UpstreamName), st)
	if err != nil {
		writeErr(w, http.StatusConflict, "model.conflict", "模型名已存在或渠道不存在")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "model.create", "model", id, map[string]any{"slug": in.Slug})
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// defaultMinTier：新建模型没有显式给 minTier 时，按名称与能力推断。
func (f *modelFields) defaultMinTier(name string) {
	if f.MinTier != nil {
		return
	}
	var caps []string
	if f.Capabilities != nil {
		caps = *f.Capabilities
	}
	t := inferMinTier(name, caps)
	f.MinTier = &t
}

// insertModel 创建模型与它的默认路由，并应用其余字段。
func insertModel(ctx context.Context, tx pgx.Tx, slug, channelID, upstream string, st *setter) (string, error) {
	var id string
	var prio, weight int
	if err := tx.QueryRow(ctx, `SELECT priority, weight FROM channels WHERE id=$1`, channelID).Scan(&prio, &weight); err != nil {
		return "", err
	}
	if err := tx.QueryRow(ctx,
		`INSERT INTO models (slug,display_name,channel_id,upstream_name,min_tier) VALUES ($1,$1,$2,$3,$4) RETURNING id`, slug, channelID, upstream, inferMinTier(slug+" "+upstream, nil)).Scan(&id); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO model_routes (model_id,channel_id,upstream_name,priority,weight) VALUES ($1,$2,$3,$4,$5)`, id, channelID, upstream, prio, weight); err != nil {
		return "", err
	}
	if st != nil && len(st.sets) > 0 {
		st.args[0] = id
		if _, err := tx.Exec(ctx, `UPDATE models SET `+strings.Join(st.sets, ", ")+` WHERE id=$1`, st.args...); err != nil {
			return "", err
		}
	}
	return id, nil
}

// ---------- 修改 / 删除模型 ----------

func (s *Server) patchModel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in modelFields
	if !decode(w, r, &in) {
		return
	}
	st, msg := in.build(s.billingCfg(r.Context()).CreditValue)
	if msg == "" {
		msg = s.checkDefaultLine(r.Context(), &in)
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "model.invalid", msg)
		return
	}
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	var exists bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM models WHERE id=$1)`, id).Scan(&exists)
	if !exists {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	if len(st.sets) > 0 {
		st.args[0] = id
		if _, err := s.DB.Exec(r.Context(), `UPDATE models SET `+strings.Join(st.sets, ", ")+` WHERE id=$1`, st.args...); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	}
	if in.Featured != nil { // “设为推荐”与模型选择器的 pinned 是同一件事：打开 = 加到末尾，关闭 = 移除（model_picker.go）
		var slug string
		if s.DB.QueryRow(r.Context(), `SELECT slug FROM models WHERE id=$1`, id).Scan(&slug) == nil {
			s.syncFeaturedToPicker(r.Context(), slug, *in.Featured)
		}
	}
	s.audit(r, "model.update", "model", id, in)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) deleteModel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	tag, _ := s.DB.Exec(r.Context(), `DELETE FROM models WHERE id=$1`, id)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	s.audit(r, "model.delete", "model", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 管理端列表 ----------

func nz[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

// adminModelJSON：管理端看到的完整模型配置（含思考档位的 value / param）。
func adminModelJSON(m *modelInfo, enabled bool, channelID *string, upstream string, cv float64) map[string]any {
	var rc any
	if len(m.ReasoningRaw) > 0 {
		rc = json.RawMessage(m.ReasoningRaw)
	}
	prices := priceJSON(m.Price, m.PerCall, m.Caps, cv)
	var media any
	if len(m.MediaRaw) > 0 {
		media = json.RawMessage(m.MediaRaw)
	}
	j := map[string]any{
		"media": media,
		"id":    m.ID, "slug": m.Slug, "displayName": m.DisplayName, "enabled": enabled, "channelId": channelID, "upstreamName": upstream,
		"capabilities":  nonNil(m.Caps),
		"contextWindow": m.ContextWindow, "maxOutput": m.MaxOutput,
		"temperatureMin": nz(m.TempMin), "temperatureMax": nz(m.TempMax), "topPMin": nz(m.TopPMin), "topPMax": nz(m.TopPMax),
		"supportsStreaming": m.Streaming, "reasoning": rc, "thinkingVisibility": m.Visibility,
		"inputModalities": nonNil(m.Modalities), "notes": m.Notes,
		"allowedPlanIds": nonNil(m.AllowedPlans), "allowedOrgIds": nonNil(m.AllowedOrgs), "minTier": m.MinTier,
	}
	for k, v := range prices {
		j[k] = v
	}
	if slices.Contains(m.Caps, "image_gen") { // 图片模型的生效档位：显式配置优先，否则按名称推断（与生成时一致）
		j["imageTierEffective"] = effImageTier(m.effectiveMedia(mediaKindImage, upstream), m.Slug, upstream)
	}
	return j
}

// listPlatformModels：GET /platform/models，所有模型（含禁用）及其路由。
func (s *Server) listPlatformModels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cv := s.billingCfg(ctx).CreditValue
	rows, err := s.DB.Query(ctx, `SELECT `+modelCols+`, m.enabled, m.channel_id::text, m.upstream_name FROM models m ORDER BY m.created_at, m.slug`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var out []map[string]any
	byID := map[string]map[string]any{}
	for rows.Next() {
		m := &modelInfo{}
		var enabled bool
		var ch *string
		var up string
		if rows.Scan(&m.ID, &m.Slug, &m.DisplayName, &m.Caps, &m.Price.In, &m.Price.Out, &m.Price.CacheRead, &m.Price.CacheWrite, &m.PerCall, &m.ContextWindow, &m.MaxOutput,
			&m.TempMin, &m.TempMax, &m.TopPMin, &m.TopPMax, &m.Streaming, &m.ReasoningRaw, &m.Visibility,
			&m.Modalities, &m.Notes, &m.AllowedPlans, &m.AllowedOrgs, &m.MediaRaw, &m.MinTier, &enabled, &ch, &up) == nil {
			j := adminModelJSON(m, enabled, ch, up, cv)
			j["identityVendor"], j["identityName"], j["defaultRouteGroupId"] = "", "", nil
			j["routes"] = []map[string]any{}
			out = append(out, j)
			byID[m.ID] = j
		}
	}
	rows.Close()
	if routes, err := s.loadRoutes(ctx, ""); err == nil {
		for mid, rs := range routes {
			if j := byID[mid]; j != nil {
				j["routes"] = rs
			}
		}
	}
	if ir, err := s.DB.Query(ctx, `SELECT id::text, COALESCE(identity_vendor,''), COALESCE(identity_name,''), default_route_group_id::text, family_override, class_override, upstream_name, featured FROM models`); err == nil {
		for ir.Next() {
			var id, v, n, up string
			var dl, fo, co *string
			var feat bool
			if ir.Scan(&id, &v, &n, &dl, &fo, &co, &up, &feat) == nil && byID[id] != nil {
				byID[id]["featured"] = feat
				byID[id]["identityVendor"], byID[id]["identityName"] = v, n
				byID[id]["defaultRouteGroupId"] = dl
				// 家族 / 类别（分流规则用）：生效值与管理员覆盖
				fam, cls, _ := effectiveFamily(fo, co, byID[id]["slug"].(string), up)
				byID[id]["family"], byID[id]["class"], byID[id]["familyOverride"], byID[id]["classOverride"] = fam, cls, fo, co
			}
		}
		ir.Close()
	}
	if out == nil {
		out = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "currency": s.currencyOf(ctx)})
}

// loadRoutes 返回 model_id → 路由列表；modelID 非空时只取该模型。
func (s *Server) loadRoutes(ctx context.Context, modelID string) (map[string][]map[string]any, error) {
	q := `SELECT r.model_id::text, r.id::text, r.channel_id::text, c.name, r.upstream_name, r.priority, r.weight, r.enabled, r.plan_ids::text[], r.org_ids::text[],
	             r.purposes, r.managed, r.extra, c.upstream_type
	      FROM model_routes r JOIN channels c ON c.id=r.channel_id`
	var args []any
	if modelID != "" {
		q += ` WHERE r.model_id=$1`
		args = append(args, modelID)
	}
	rows, err := s.DB.Query(ctx, q+` ORDER BY r.priority DESC, r.weight DESC, r.created_at, r.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]map[string]any{}
	for rows.Next() {
		var mid, id, ch, chName, up string
		var prio, weight int
		var en bool
		var plans, orgs, purposes []string
		var managed, upType string
		var extra []byte
		if rows.Scan(&mid, &id, &ch, &chName, &up, &prio, &weight, &en, &plans, &orgs, &purposes, &managed, &extra, &upType) == nil {
			var prov any
			if p := parseRouteExtra(extra).Provider; !p.empty() {
				prov = p
			}
			out[mid] = append(out[mid], map[string]any{"id": id, "channelId": ch, "channelName": chName, "upstreamName": up,
				"priority": prio, "weight": weight, "enabled": en, "planIds": nonNil(plans), "orgIds": nonNil(orgs),
				"purposes": nonNil(purposes), "managed": managed, "auto": managed != "", "provider": prov, "channelType": upType})
		}
	}
	return out, rows.Err()
}

// ---------- 路由 ----------

func (s *Server) getModelRoutes(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	var exists bool
	_ = s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM models WHERE id=$1)`, id).Scan(&exists)
	if !exists {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	routes, err := s.loadRoutes(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	data := routes[id]
	if data == nil {
		data = []map[string]any{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

type routeIn struct {
	ChannelID    string   `json:"channelId"`
	UpstreamName string   `json:"upstreamName"`
	Priority     int      `json:"priority"`
	Weight       int      `json:"weight"`
	Enabled      *bool    `json:"enabled"`
	PlanIDs      []string `json:"planIds"`
	OrgIDs       []string `json:"orgIds"`
	// Purposes：空 = 全部用途；可选 chat、code、auxiliary
	Purposes []string `json:"purposes"`
	// Managed：'' = 手工；'auto:chat' / 'auto:code' = 批量分流管理（管理端原样回传即可保留标记）
	Managed string `json:"managed"`
	// Provider：路由级 OpenRouter provider 偏好（覆盖渠道级）；null = 不设置
	Provider *orProvider `json:"provider"`
}

// normPurposes 校验并去重用途；全选三种等同于“全部用途”（空数组）。
func normPurposes(in []string) ([]string, string) {
	out := []string{}
	for _, p := range in {
		p = strings.TrimSpace(p)
		if !slices.Contains(validPurposes, p) {
			return nil, "purposes 只能包含 chat（日常对话）、code（Code 与长程任务）、auxiliary（辅助调用）"
		}
		if !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if len(out) == len(validPurposes) {
		out = []string{}
	}
	slices.SortFunc(out, func(a, b string) int { return slices.Index(validPurposes, a) - slices.Index(validPurposes, b) })
	return out, ""
}

func (x *routeIn) extraJSON() []byte {
	if x.Provider.empty() {
		return []byte("{}")
	}
	b, _ := json.Marshal(routeExtra{Provider: x.Provider})
	return b
}

// putModelRoutes：PUT /platform/models/{id}/routes，整体替换。请求体可以是 {"routes":[...]} 或直接是数组。
func (s *Server) putModelRoutes(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var raw json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	var in []routeIn
	if json.Unmarshal(raw, &in) != nil {
		var wrap struct {
			Routes []routeIn `json:"routes"`
		}
		if json.Unmarshal(raw, &wrap) != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
			return
		}
		in = wrap.Routes
	}
	if len(in) == 0 || len(in) > 20 {
		writeErr(w, http.StatusBadRequest, "routes.invalid", "路由需要 1 到 20 条")
		return
	}
	for i := range in {
		x := &in[i]
		x.UpstreamName = strings.TrimSpace(x.UpstreamName)
		if !uuidRe.MatchString(x.ChannelID) || x.UpstreamName == "" {
			writeErr(w, http.StatusBadRequest, "routes.invalid", "每条路由都需要渠道和上游模型名")
			return
		}
		if x.Weight < 1 {
			x.Weight = 1
		}
		if x.Weight > 10000 || x.Priority < -1000000 || x.Priority > 1000000 {
			writeErr(w, http.StatusBadRequest, "routes.invalid", "权重需在 1 到 10000 之间，优先级需在 ±1000000 之间")
			return
		}
		var pm string
		if x.Purposes, pm = normPurposes(x.Purposes); pm != "" {
			writeErr(w, http.StatusBadRequest, "routes.invalid", pm)
			return
		}
		if x.Managed != "" && x.Managed != "auto:chat" && x.Managed != "auto:code" && x.Managed != managedBackup {
			writeErr(w, http.StatusBadRequest, "routes.invalid", "managed 只能是空、auto:chat、auto:code 或 auto:backup")
			return
		}
		if pm = x.Provider.validate("provider"); pm != "" {
			writeErr(w, http.StatusBadRequest, "routes.invalid", pm)
			return
		}
		x.PlanIDs, x.OrgIDs = lowerIDs(x.PlanIDs), lowerIDs(x.OrgIDs)
		for _, u := range append(slices.Clone(x.PlanIDs), x.OrgIDs...) {
			if !uuidRe.MatchString(u) {
				writeErr(w, http.StatusBadRequest, "routes.invalid", "planIds / orgIds 里有无效的 id")
				return
			}
		}
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	var exists bool
	_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM models WHERE id=$1)`, id).Scan(&exists)
	if !exists {
		writeErr(w, http.StatusNotFound, "model.not_found", "模型不存在")
		return
	}
	if _, err := tx.Exec(ctx, `DELETE FROM model_routes WHERE model_id=$1`, id); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for _, x := range in {
		en := x.Enabled == nil || *x.Enabled
		if _, err := tx.Exec(ctx,
			`INSERT INTO model_routes (model_id,channel_id,upstream_name,priority,weight,enabled,plan_ids,org_ids,purposes,managed,extra)
			 VALUES ($1,$2,$3,$4,$5,$6,$7::text[]::uuid[],$8::text[]::uuid[],$9,$10,$11)`,
			id, x.ChannelID, x.UpstreamName, x.Priority, x.Weight, en, nonNil(x.PlanIDs), nonNil(x.OrgIDs), x.Purposes, x.Managed, x.extraJSON()); err != nil {
			writeErr(w, http.StatusBadRequest, "routes.invalid", "渠道不存在")
			return
		}
	}
	syncDefaultRoute(ctx, tx, id)
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "model.routes", "model", id, map[string]any{"routes": len(in)})
	s.getModelRoutes(w, r)
}

func lowerIDs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, v := range in {
		out = append(out, strings.ToLower(strings.TrimSpace(v)))
	}
	return out
}

// syncDefaultRoute 让 models.channel_id / upstream_name 跟随排在最前的启用路由（给老接口 / 老客户端看）。
func syncDefaultRoute(ctx context.Context, tx pgx.Tx, modelID string) {
	_, _ = tx.Exec(ctx,
		`UPDATE models SET channel_id=t.channel_id, upstream_name=t.upstream_name
		 FROM (SELECT channel_id, upstream_name FROM model_routes WHERE model_id=$1 ORDER BY enabled DESC, priority DESC, weight DESC, created_at LIMIT 1) t
		 WHERE models.id=$1`, modelID)
}

// ---------- 渠道 ----------

func (s *Server) listChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cv := s.billingCfg(ctx).CreditValue
	rows, err := s.DB.Query(ctx,
		`SELECT id, name, base_url, cardinality(keys_enc), priority, weight, status, created_at,
		        upstream_type, upstream_token_enc IS NOT NULL, upstream_user_id, sync_settings, upstream_balance, extra, provider FROM channels ORDER BY priority DESC, created_at`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	idx := map[string]map[string]any{}
	for rows.Next() {
		var id, name, base, status string
		var nkeys, prio, weight int
		var created any
		var upType, upUser, provider string
		var hasTok bool
		var syncRaw, balRaw, extraRaw []byte
		if rows.Scan(&id, &name, &base, &nkeys, &prio, &weight, &status, &created, &upType, &hasTok, &upUser, &syncRaw, &balRaw, &extraRaw, &provider) == nil {
			j := map[string]any{"id": id, "name": name, "baseUrl": base, "keyCount": nkeys,
				"priority": prio, "weight": weight, "status": status, "createdAt": created, "models": []map[string]any{},
				"upstreamType": upType, "provider": provider, "hasUpstreamToken": hasTok, "upstreamUserId": upUser,
				"syncSettings": rawOrNil(syncRaw, map[string]any{}), "upstreamBalance": rawOrNil(balRaw, nil), "extra": rawOrNil(extraRaw, map[string]any{})}
			out = append(out, j)
			idx[id] = j
		}
	}
	rows.Close()
	mrows, err := s.DB.Query(ctx,
		`SELECT r.channel_id::text, m.id, m.slug, m.display_name, r.upstream_name, m.enabled, m.price_input_per_m::float8, m.price_output_per_m::float8, m.price_cache_read_per_m::float8, m.price_cache_write_per_m::float8, m.price_per_call::float8, m.capabilities,
		        m.context_window, m.max_output, m.thinking_visibility, r.enabled, r.priority, r.weight
		 FROM model_routes r JOIN models m ON m.id=r.model_id ORDER BY m.created_at, m.slug`)
	if err == nil {
		defer mrows.Close()
		for mrows.Next() {
			var ch, id, slug, name, up, vis string
			var en, ren bool
			var pr modelPrice
			var perCall float64
			var caps []string
			var cw, mo, rp, rw int
			if mrows.Scan(&ch, &id, &slug, &name, &up, &en, &pr.In, &pr.Out, &pr.CacheRead, &pr.CacheWrite, &perCall, &caps, &cw, &mo, &vis, &ren, &rp, &rw) == nil && idx[ch] != nil {
				mj := map[string]any{"id": id, "slug": slug, "displayName": name,
					"upstreamName": up, "enabled": en, "capabilities": nonNil(caps),
					"contextWindow": cw, "maxOutput": mo, "thinkingVisibility": vis, "routeEnabled": ren, "routePriority": rp, "routeWeight": rw}
				for k, v := range priceJSON(pr, perCall, caps, cv) {
					mj[k] = v
				}
				idx[ch]["models"] = append(idx[ch]["models"].([]map[string]any), mj)
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "currency": s.currencyOf(ctx)})
}

// patchChannel：PATCH /platform/channels/{id}。keys 非空时整体替换 Key 列表。
func (s *Server) patchChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Name     *string   `json:"name"`
		BaseURL  *string   `json:"baseUrl"`
		Keys     *[]string `json:"keys"`
		Priority *int      `json:"priority"`
		Weight   *int      `json:"weight"`
		Status   *string   `json:"status"`
		Provider *string   `json:"provider"`
		upstreamIn
	}
	if !decode(w, r, &in) {
		return
	}
	var curProvider string
	var curExtra []byte
	if s.DB.QueryRow(r.Context(), `SELECT provider, extra FROM channels WHERE id=$1`, id).Scan(&curProvider, &curExtra) != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	provider := curProvider
	if in.Provider != nil && *in.Provider != "" {
		provider = *in.Provider
	}
	if !slices.Contains(validProviders, provider) {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "provider 只能是 openai、gemini、anthropic、vertex、azure 或 bedrock")
		return
	}
	var provArg any
	if in.Provider != nil && *in.Provider != "" {
		provArg = provider
	}
	if provider != gateway.ProviderOpenAI && in.UpstreamType != nil && *in.UpstreamType != "" && *in.UpstreamType != "openai" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "非 OpenAI 协议的渠道不能同时设置 New API / One API / OpenRouter 上游类型")
		return
	}
	var oldSync syncSettings
	if cu, err := s.loadChanUp(r.Context(), id); err == nil {
		oldSync = cu.Sync
	}
	upType, tokenSet, token, upUser, settings, msg := in.upstreamIn.resolve(s, oldSync)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
		return
	}
	var extraArg any
	if len(in.Extra) > 0 && string(in.Extra) != "null" {
		eb, m := validateChanExtra(in.Extra, provider)
		if m != "" {
			writeErr(w, http.StatusBadRequest, "channel.invalid", m)
			return
		}
		extraArg = eb
	}
	var tokenArg any
	if token != nil {
		tokenArg = token
	}
	var base any
	if in.BaseURL != nil {
		if msg := s.checkProviderBase(provider, *in.BaseURL); msg != "" {
			writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
			return
		}
		base = strings.TrimRight(strings.TrimSpace(*in.BaseURL), "/")
	}
	if (in.Name != nil && strings.TrimSpace(*in.Name) == "") || (in.Weight != nil && *in.Weight < 1) ||
		(in.Status != nil && *in.Status != "active" && *in.Status != "disabled") {
		writeErr(w, http.StatusBadRequest, "channel.invalid", "名称不能为空，权重不小于 1，状态只能是 active 或 disabled")
		return
	}
	var keys any
	if in.Keys != nil {
		enc := [][]byte{}
		cfg := parseChanExtra(curExtra).Cfg
		if len(in.Extra) > 0 && string(in.Extra) != "null" {
			cfg = parseChanExtra(in.Extra).Cfg
		}
		for _, k := range *in.Keys {
			if k = strings.TrimSpace(k); k != "" {
				if msg := validateProviderKey(provider, k, cfg); msg != "" {
					writeErr(w, http.StatusBadRequest, "channel.invalid", msg)
					return
				}
				enc = append(enc, s.Vault.Seal(k))
			}
		}
		if len(enc) > 0 {
			keys = enc
		}
	}
	tag, err := s.DB.Exec(r.Context(),
		`UPDATE channels SET name=COALESCE($2,name), base_url=COALESCE($3,base_url), keys_enc=COALESCE($4::bytea[],keys_enc),
		   priority=COALESCE($5,priority), weight=COALESCE($6,weight), status=COALESCE($7,status),
		   upstream_type=COALESCE($8,upstream_type), upstream_user_id=COALESCE($9,upstream_user_id),
		   upstream_token_enc=CASE WHEN $10::boolean THEN $11::bytea ELSE upstream_token_enc END,
		   sync_settings=CASE WHEN $12::jsonb IS NULL THEN sync_settings ELSE sync_settings || $12::jsonb END,
		   extra=COALESCE($13::jsonb, extra), provider=COALESCE($14,provider) WHERE id=$1`,
		id, in.Name, base, keys, in.Priority, in.Weight, in.Status, upType, upUser, tokenSet, tokenArg, settings, extraArg, provArg)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	s.audit(r, "channel.update", "channel", id, map[string]any{"name": in.Name, "baseUrl": in.BaseURL, "status": in.Status, "keysReplaced": keys != nil, "upstreamType": upType, "tokenChanged": tokenSet, "syncSettings": in.SyncSettings, "extraChanged": extraArg != nil})
	w.WriteHeader(http.StatusNoContent)
}

// deleteChannel：删除渠道及其路由；因此失去全部路由的模型一并删除（与旧行为一致），还有其它路由的模型保留。
func (s *Server) deleteChannel(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	ctx := r.Context()
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var affected []string
	if rows, err := tx.Query(ctx, `SELECT DISTINCT model_id::text FROM model_routes WHERE channel_id=$1`, id); err == nil {
		for rows.Next() {
			var m string
			if rows.Scan(&m) == nil {
				affected = append(affected, m)
			}
		}
		rows.Close()
	}
	_, _ = tx.Exec(ctx, `DELETE FROM channels WHERE id=$1`, id)
	for _, m := range affected {
		var left int
		_ = tx.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1`, m).Scan(&left)
		if left == 0 {
			_, _ = tx.Exec(ctx, `DELETE FROM models WHERE id=$1`, m)
		} else {
			syncDefaultRoute(ctx, tx, m)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "channel.delete", "channel", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- 用户可见的模型列表 ----------

func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	if kind := r.URL.Query().Get("kind"); kind != "" && kind != "chat" {
		s.listMediaModels(w, r, kind)
		return
	}
	planID := s.planIDFor(ctx, c.UserID, c.OrgID)
	rows, err := s.DB.Query(ctx,
		`SELECT `+modelCols+` FROM models m
		 WHERE m.enabled AND NOT (m.capabilities && `+nonChatCapsSQL+`) AND `+modelAllowedSQL+` AND `+routeUsableSQL+` ORDER BY m.display_name`,
		nullIfEmpty(planID), nullIfEmpty(c.OrgID))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	models := scanModels(rows)
	// 套餐的“可用模型”清单（plans.allowed_models，空 = 不限）：发送时由 modelAllowed 拦截，列表里也要同步过滤，否则用户能选到发不出去的模型
	gate := s.planGate(ctx, c.UserID, c.OrgID)
	includeLocked := r.URL.Query().Get("includeLocked") == "1" // 带上档位不够的模型（locked:true），客户端显示“升级后可用”
	autoOn := s.autoEffortConfig(ctx).Enabled
	adjs := s.loadActiveAdjustmentsForUser(ctx, c.UserID)
	out := []map[string]any{}
	needPlans := map[string]any{}
	modelIDs, itemByID := map[string]string{}, map[string]map[string]any{}
	for _, m := range models {
		adj := pickAdjustment(adjs, planID, c.UserID, m.Slug, "", true)
		if gate.modelOff(m.Slug) || (!gate.modelListed(m.Slug) && (adj == nil || adj.AccessMode != "allow")) {
			continue
		}
		locked := !gate.tierOK(m.MinTier)
		lockReason := ""
		if adj != nil {
			switch adj.AccessMode {
			case "allow":
				locked = false
			case "deny":
				if len(adj.Efforts) == 0 {
					locked = true
					lockReason = cmpOr(adj.DenyReason, "该模型当前临时暂停使用")
				}
			}
		}
		if locked && !includeLocked {
			continue
		}
		rc := m.reasoning()
		rng := func(lo, hi *float64) any {
			if lo == nil && hi == nil {
				return nil
			}
			return map[string]any{"min": nz(lo), "max": nz(hi)}
		}
		item := map[string]any{
			"id": m.Slug, "displayName": m.DisplayName, "capabilities": nonNil(m.Caps), "contextWindow": m.ContextWindow,
			"maxOutput": m.MaxOutput, "efforts": nonNil(rc.levelIDs()), "reasoning": rc.publicJSON(),
			"thinkingVisibility": m.Visibility, "inputModalities": nonNil(m.Modalities), "supportsStreaming": m.Streaming,
			"temperature": rng(m.TempMin, m.TempMax), "topP": rng(m.TopPMin, m.TopPMax),
			"minTier": m.MinTier, "locked": locked,
		}
		if adj != nil && adj.AccessMode != "deny" && (adj.DiscountRate != nil || adj.AccessMode == "allow" || adj.effectiveBadge() != "") {
			item["promo"] = adj.publicPromoJSON(m.Price)
		}
		// 默认思考档位：有档位且平台开启自动判断 → "auto"；否则模型自己的默认档（没有则空）
		switch {
		case rc.Type != "none" && len(rc.Levels) > 0 && autoOn:
			item["defaultEffort"] = "auto"
		case rc.Type != "none" && len(rc.Levels) > 0 && rc.Default != "":
			item["defaultEffort"] = rc.Default
		default:
			item["defaultEffort"] = ""
		}
		if locked {
			if lockReason != "" {
				item["lockReason"] = lockReason
			} else {
				item["needTier"] = m.MinTier
				if _, ok := needPlans[m.MinTier]; !ok {
					needPlans[m.MinTier] = s.needPlanIn(ctx, gate, m.MinTier)
				}
				item["needPlan"] = needPlans[m.MinTier]
			}
		}
		out = append(out, item)
		modelIDs[m.ID] = m.Slug
		itemByID[m.ID] = item
	}
	// 混合模式：开启且当前用户至少有一个可用候选时，在列表最前面放一个虚拟模型 "auto"
	if hc := s.hybridConfig(ctx); hc.Enabled && kindIsChat(r) {
		if p, _ := s.resolveHybridModel(ctx, &sendReq{Text: "你好，帮我看看这个问题"}, c.UserID, c.OrgID, false); p != nil {
			out = append([]map[string]any{{"id": hybridSlug, "displayName": i18n.For(w, hc.DisplayName), "capabilities": []string{"chat"},
				"contextWindow": 0, "maxOutput": 0, "efforts": []string{}, "reasoning": nil, "thinkingVisibility": "none",
				"inputModalities": []string{"text", "image"}, "supportsStreaming": true, "temperature": nil, "topP": nil,
				"minTier": "free", "locked": false, "defaultEffort": "auto", "hybrid": true,
				"description": i18n.For(w, "按任务自动分工：简单问题用快模型，复杂推理、编程、看图自动换合适的模型")}}, out...)
		}
	}
	// 线路（见 routing_lines.go）：平台设置 line_select 关闭时普通用户不返回 lines / defaultLine；管理员始终返回
	admin := isPlatformAdmin(c)
	if admin || s.lineSelectEnabled(ctx) {
		for mid, v := range s.linesForModels(ctx, c.UserID, s.planIDFor(ctx, c.UserID, c.OrgID), c.OrgID, admin, modelIDs) {
			itemByID[mid]["lines"], itemByID[mid]["defaultLine"] = v.Lines, v.DefaultLine
		}
	}
	s.addPickerMeta(ctx, out)
	picker := s.applyPicker(ctx, out) // featured / pickerRank 与顶层 picker 配置摘要（model_picker.go）
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "picker": picker})
}
