package httpapi

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 默认模型：用户偏好（/me/preferences 的 defaultModels.{kind}，只读）→ 平台默认（settings.defaults.{kind}）→ 第一个可用模型。
// 用户偏好的读写与 GET /me/default-models 在 prefs_defaults.go。

var defaultModelKinds = []string{"chat", "title", "summary", "research", "subagent", "transcribe", "speech", "image", "video"}

// kindCapability：transcribe / speech 需要对应的专用能力，其它类型不能选专用模型。
func kindCapability(kind string) string {
	switch kind {
	case "transcribe":
		return "transcription"
	case "speech":
		return "tts"
	case "image":
		return "image_gen"
	case "video":
		return "video_gen"
	}
	return ""
}

// platformDefaults 读取 settings.defaults；没有则为空。
func (s *Server) platformDefaults(ctx context.Context) map[string]string {
	var v json.RawMessage
	out := map[string]string{}
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='defaults'`).Scan(&v) == nil {
		_ = json.Unmarshal(v, &out)
	}
	return out
}

// modelUsable：模型启用、至少一条路由对该用户 / 组织可用、模型没有限制该用户的套餐 / 组织、套餐的模型列表允许，且类型与 kind 相符。
func (s *Server) modelUsable(ctx context.Context, slug, kind, userID, orgID string) bool {
	if slug == "" {
		return false
	}
	var caps []string
	var ok bool
	err := s.DB.QueryRow(ctx,
		`SELECT m.capabilities, `+modelAllowedSQL+` AND `+routeUsableSQL+` FROM models m WHERE m.slug=$3 AND m.enabled`,
		nullIfEmpty(s.planIDFor(ctx, userID, orgID)), nullIfEmpty(orgID), slug).Scan(&caps, &ok)
	if err != nil || !ok {
		return false
	}
	return modelFitsKind(caps, kind) && s.modelAllowed(ctx, userID, orgID, slug)
}

func modelFitsKind(caps []string, kind string) bool {
	if need := kindCapability(kind); need != "" {
		return slices.Contains(caps, need)
	}
	return !slices.ContainsFunc(caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) })
}

// resolveDefaultModel 返回该用户在某类用途（chat、title、summary、research、transcribe、speech）下应使用的模型 slug；没有可用模型时返回空。
func (s *Server) resolveDefaultModel(ctx context.Context, userID, kind string) string {
	orgID := ""
	if c, _ := ctx.Value(ctxKey{}).(*auth.Claims); c != nil {
		orgID = c.OrgID
	}
	if orgID == "" {
		_ = s.DB.QueryRow(ctx, `SELECT COALESCE(last_org_id::text,'') FROM users WHERE id=$1`, userID).Scan(&orgID)
	}
	var pref *string
	_ = s.DB.QueryRow(ctx, `SELECT preferences->'defaultModels'->>$2 FROM users WHERE id=$1`, userID, kind).Scan(&pref)
	if pref != nil && s.modelUsable(ctx, *pref, kind, userID, orgID) {
		return *pref
	}
	if d := s.planDefaults(ctx, s.planIDFor(ctx, userID, orgID))[kind]; s.modelUsable(ctx, d, kind, userID, orgID) {
		return d
	}
	if d := s.platformDefaults(ctx)[kind]; s.modelUsable(ctx, d, kind, userID, orgID) {
		return d
	}
	// 兜底排序：优先低档位与性价比合理的日常模型，避免误落到按字母/创建时间排在最前的高价旗舰（如 claude-fable-5.2）
	rows, err := s.DB.Query(ctx, `SELECT m.slug FROM models m WHERE m.enabled AND `+routeAnySQL+` AND ($1='' OR $1 = ANY(m.capabilities))
		ORDER BY CASE m.min_tier WHEN 'free' THEN 0 WHEN 'plus' THEN 1 ELSE 2 END,
		         m.featured DESC,
		         (m.price_input_per_m + m.price_output_per_m) ASC,
		         m.created_at, m.slug`, kindCapability(kind))
	if err != nil {
		return ""
	}
	var slugs []string
	for rows.Next() {
		var sl string
		if rows.Scan(&sl) == nil {
			slugs = append(slugs, sl)
		}
	}
	rows.Close()
	for _, sl := range slugs {
		if s.modelUsable(ctx, sl, kind, userID, orgID) {
			return sl
		}
	}
	return ""
}

// pickAudioModel 从听写 / 朗读候选里选出第一个可用的模型，并返回它对该用户可用的路由。
// preferred 非空时只考虑该模型；为空时优先用 kind（transcribe / speech）的默认模型。
func (s *Server) pickAudioModel(ctx context.Context, cands []transcribeModel, userID, orgID, kind, preferred string) (*transcribeModel, []routeCand) {
	order := slices.Clone(cands)
	if preferred == "" {
		if d := s.resolveDefaultModel(ctx, userID, kind); d != "" {
			slices.SortStableFunc(order, func(a, b transcribeModel) int {
				switch {
				case a.Slug == d && b.Slug != d:
					return -1
				case b.Slug == d && a.Slug != d:
					return 1
				}
				return 0
			})
		}
	}
	planID := s.planIDFor(ctx, userID, orgID)
	for i := range order {
		m := &order[i]
		if (preferred != "" && m.Slug != preferred) || !s.modelAllowed(ctx, userID, orgID, m.Slug) {
			continue
		}
		if mi, err := s.loadModel(ctx, m.Slug); err != nil || mi.restricted(planID, orgID) {
			continue
		}
		if routes, err := s.resolveRoutes(ctx, m.Slug, userID, orgID); err == nil && len(routes) > 0 {
			return m, routes
		}
	}
	return nil, nil
}
