package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// ---------- 思考档位 ----------

type reasoningLevel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	Value any    `json:"value,omitempty"`
}

// reasoningCfg 是 models.reasoning 的形状：
//
//	{"type":"effort|budget|toggle|none","levels":[{"id","label","value"}],"default":"medium","param":"reasoning_effort"}
type reasoningCfg struct {
	Type    string           `json:"type"`
	Levels  []reasoningLevel `json:"levels"`
	Default string           `json:"default,omitempty"`
	Param   string           `json:"param,omitempty"`
}

var (
	reasoningTypes  = []string{"effort", "budget", "toggle", "none"}
	reasoningParams = []string{"reasoning_effort", "thinking_budget", "enable_thinking", "thinking_type", "extra_body_merge"}
	levelIDRe       = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,32}$`)
	legacyEfforts   = []string{"low", "medium", "high"}
)

func defaultParam(typ string) string {
	switch typ {
	case "budget":
		return "thinking_budget"
	case "toggle":
		return "enable_thinking"
	}
	return "reasoning_effort"
}

// legacyReasoning：没有配置 reasoning、但具备 reasoning 能力的模型沿用旧的三档。
func legacyReasoning() *reasoningCfg {
	return &reasoningCfg{Type: "effort", Param: "reasoning_effort", Default: "medium", Levels: effortLevels("low", "medium", "high")}
}

func noReasoning() *reasoningCfg { return &reasoningCfg{Type: "none", Levels: []reasoningLevel{}} }

// validate 校验并规范化（补 label / param / value）。
func (c *reasoningCfg) validate() error {
	if !slices.Contains(reasoningTypes, c.Type) {
		return errors.New("reasoning.type 只能是 effort、budget、toggle 或 none")
	}
	if c.Type == "none" {
		c.Levels, c.Default, c.Param = []reasoningLevel{}, "", ""
		return nil
	}
	if c.Param == "" {
		c.Param = defaultParam(c.Type)
	}
	if !slices.Contains(reasoningParams, c.Param) {
		return errors.New("reasoning.param 只能是 reasoning_effort、thinking_budget、enable_thinking、thinking_type 或 extra_body_merge")
	}
	if len(c.Levels) == 0 || len(c.Levels) > 12 {
		return errors.New("reasoning.levels 需要 1 到 12 个档位")
	}
	seen := map[string]bool{}
	for i := range c.Levels {
		l := &c.Levels[i]
		l.ID = strings.TrimSpace(l.ID)
		if !levelIDRe.MatchString(l.ID) {
			return fmt.Errorf("档位 id %q 无效：只能含字母、数字和 _.-，最长 32", l.ID)
		}
		if seen[l.ID] {
			return fmt.Errorf("档位 id %q 重复", l.ID)
		}
		seen[l.ID] = true
		if l.Label = strings.TrimSpace(l.Label); l.Label == "" {
			l.Label = l.ID
		}
		if len([]rune(l.Label)) > 32 {
			return errors.New("档位名称不超过 32 个字")
		}
		switch c.Param {
		case "reasoning_effort":
			if l.Value == nil {
				l.Value = l.ID
			}
			if _, ok := l.Value.(string); !ok {
				return fmt.Errorf("档位 %q 的 value 必须是字符串", l.ID)
			}
		case "thinking_budget":
			n, ok := asInt(l.Value)
			if !ok || n < 0 || n > 1_000_000 {
				return fmt.Errorf("档位 %q 的 value 必须是 0 到 1000000 的整数（token 预算）", l.ID)
			}
			l.Value = n
		case "enable_thinking", "thinking_type":
			if l.Value == nil {
				l.Value = l.ID != "off"
			}
			if _, ok := l.Value.(bool); !ok {
				return fmt.Errorf("档位 %q 的 value 必须是 true 或 false", l.ID)
			}
		case "extra_body_merge":
			if _, ok := l.Value.(map[string]any); !ok {
				return fmt.Errorf("档位 %q 的 value 必须是对象（会合并进请求体）", l.ID)
			}
		}
	}
	if c.Default != "" && !seen[c.Default] {
		return errors.New("reasoning.default 必须是某个档位的 id")
	}
	return nil
}

func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case float64:
		if x == math.Trunc(x) {
			return int(x), true
		}
	case int:
		return x, true
	case json.Number:
		if n, err := x.Int64(); err == nil {
			return int(n), true
		}
	}
	return 0, false
}

func (c *reasoningCfg) level(id string) *reasoningLevel {
	for i := range c.Levels {
		if c.Levels[i].ID == id {
			return &c.Levels[i]
		}
	}
	return nil
}

// param 把档位换算成发给网关的参数；档位 value 表示“关闭”（toggle 的 false、预算 0）时返回 used=false。
func (c *reasoningCfg) param(id string) (p *gateway.ReasoningParam, used bool) {
	l := c.level(id)
	if l == nil || c.Type == "none" {
		return nil, false
	}
	p = &gateway.ReasoningParam{Param: c.Param, Value: l.Value}
	if p.Param == "" {
		p.Param = defaultParam(c.Type)
	}
	used = true
	if b, ok := l.Value.(bool); ok && !b {
		used = false
	}
	// 字符串形式的“关闭”档（none / off / disabled / false），例如 DeepSeek 的 reasoning_effort=none
	if sv, ok := l.Value.(string); ok {
		switch strings.ToLower(strings.TrimSpace(sv)) {
		case "none", "off", "disabled", "false":
			used = false
		}
	}
	if n, ok := asInt(l.Value); ok && n == 0 && p.Param == "thinking_budget" {
		used = false
		p = &gateway.ReasoningParam{Param: "extra_body_merge", Value: map[string]any{"thinking": map[string]any{"type": "disabled"}}}
	}
	return p, used
}

// publicJSON：给 GET /models 的形状，不含 value / param。
func (c *reasoningCfg) publicJSON() map[string]any {
	levels := make([]map[string]string, 0, len(c.Levels))
	for _, l := range c.Levels {
		levels = append(levels, map[string]string{"id": l.ID, "label": l.Label})
	}
	return map[string]any{"type": c.Type, "levels": levels, "default": c.Default}
}

func (c *reasoningCfg) levelIDs() []string {
	ids := make([]string, 0, len(c.Levels))
	for _, l := range c.Levels {
		ids = append(ids, l.ID)
	}
	return ids
}

// ---------- 模型 ----------

type modelInfo struct {
	ID, Slug, DisplayName string
	Caps                  []string
	Price                 modelPrice // 币种单位 / 每百万 tokens
	PerCall               float64    // 听写 / 朗读：币种单位 / 次
	ContextWindow         int
	MaxOutput             int
	TempMin, TempMax      *float64
	TopPMin, TopPMax      *float64
	Streaming             bool
	ReasoningRaw          []byte
	Visibility            string
	Modalities            []string
	Notes                 string
	AllowedPlans          []string
	AllowedOrgs           []string
	MediaRaw              []byte // models.media（图片 / 视频模型的媒体配置）
	MinTier               string // 最低档位：free | plus | pro
}

const modelCols = `m.id, m.slug, m.display_name, m.capabilities, m.price_input_per_m::float8, m.price_output_per_m::float8, m.price_cache_read_per_m::float8, m.price_cache_write_per_m::float8, m.price_per_call::float8, m.context_window, m.max_output,
 m.temperature_min::float8, m.temperature_max::float8, m.top_p_min::float8, m.top_p_max::float8, m.supports_streaming, m.reasoning, m.thinking_visibility,
 m.input_modalities, m.notes, m.allowed_plan_ids::text[], m.allowed_org_ids::text[], m.media, m.min_tier`

type rowScanner interface{ Scan(dest ...any) error }

func scanModel(r rowScanner) (*modelInfo, error) {
	m := &modelInfo{}
	err := r.Scan(&m.ID, &m.Slug, &m.DisplayName, &m.Caps, &m.Price.In, &m.Price.Out, &m.Price.CacheRead, &m.Price.CacheWrite, &m.PerCall, &m.ContextWindow, &m.MaxOutput,
		&m.TempMin, &m.TempMax, &m.TopPMin, &m.TopPMax, &m.Streaming, &m.ReasoningRaw, &m.Visibility,
		&m.Modalities, &m.Notes, &m.AllowedPlans, &m.AllowedOrgs, &m.MediaRaw, &m.MinTier)
	return m, err
}

// scanModels 把查询结果一次读完并立即归还连接，之后才能安全地做其他查询（见 rowQuerier）；读不出的行跳过。
func scanModels(rows pgx.Rows) []*modelInfo {
	defer rows.Close()
	var out []*modelInfo
	for rows.Next() {
		if m, err := scanModel(rows); err == nil {
			out = append(out, m)
		}
	}
	return out
}

// upModel 是带默认上游模型名的模型（查询列为 modelCols + m.upstream_name）。
type upModel struct {
	*modelInfo
	Upstream string
}

func scanUpModels(rows pgx.Rows) []upModel {
	defer rows.Close()
	var out []upModel
	for rows.Next() {
		var up string
		if m, err := scanModel(withExtra{rows, []any{&up}}); err == nil {
			out = append(out, upModel{m, up})
		}
	}
	return out
}

// loadModel 按对外名称取启用的模型（不检查渠道，路由由 resolveRoutes 负责）。
func (s *Server) loadModel(ctx context.Context, slug string) (*modelInfo, error) {
	return scanModel(s.DB.QueryRow(ctx, `SELECT `+modelCols+` FROM models m WHERE m.slug=$1 AND m.enabled`, slug))
}

// reasoning 返回生效的思考配置：显式配置优先；没配置但具备 reasoning 能力的沿用旧三档；否则无。
func (m *modelInfo) reasoning() *reasoningCfg {
	if len(m.ReasoningRaw) > 0 {
		var c reasoningCfg
		if json.Unmarshal(m.ReasoningRaw, &c) == nil && slices.Contains(reasoningTypes, c.Type) {
			if c.Levels == nil {
				c.Levels = []reasoningLevel{}
			}
			return &c
		}
	}
	if slices.Contains(m.Caps, "reasoning") {
		return legacyReasoning()
	}
	return noReasoning()
}

// clampF 把 v 夹到 [lo, hi]（任一端为空表示不限）。
func clampF(v float64, lo, hi *float64) float64 {
	if lo != nil && v < *lo {
		v = *lo
	}
	if hi != nil && v > *hi {
		v = *hi
	}
	return v
}

// clampTemp / clampTopP / clampMaxTokens：请求超出模型允许范围时夹到范围内，不报错。
func (m *modelInfo) clampTemp(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := clampF(*v, m.TempMin, m.TempMax)
	return &c
}

func (m *modelInfo) clampTopP(v *float64) *float64 {
	if v == nil {
		return nil
	}
	c := clampF(*v, m.TopPMin, m.TopPMax)
	return &c
}

func (m *modelInfo) clampMaxTokens(v int) int {
	if v <= 0 {
		return 0
	}
	if m.MaxOutput > 0 && v > m.MaxOutput {
		return m.MaxOutput
	}
	return v
}

// ---------- 可用性（套餐 / 组织限制）----------

// planIDFor 返回用户当前生效套餐的 id（没有则空）。
func (s *Server) planIDFor(ctx context.Context, userID, orgID string) string {
	if g := s.planGate(ctx, userID, orgID); g.planRow != nil {
		return g.ID
	}
	return ""
}

// restricted 为 true 表示该模型限制了套餐 / 组织，而当前用户不在范围内。
func (m *modelInfo) restricted(planID, orgID string) bool {
	if len(m.AllowedPlans) > 0 && !slices.Contains(m.AllowedPlans, planID) {
		return true
	}
	if len(m.AllowedOrgs) > 0 && !slices.Contains(m.AllowedOrgs, orgID) {
		return true
	}
	return false
}

// 与 modelInfo.restricted 等价的 SQL 条件：$1 = 套餐 id（可空），$2 = 组织 id（可空）。
const modelAllowedSQL = `(cardinality(m.allowed_plan_ids)=0 OR $1::uuid = ANY(m.allowed_plan_ids)) AND (cardinality(m.allowed_org_ids)=0 OR $2::uuid = ANY(m.allowed_org_ids))`

// 至少有一条对该用户可用的路由：$1 / $2 同上。
const routeUsableSQL = `EXISTS (SELECT 1 FROM model_routes r JOIN channels c ON c.id=r.channel_id
  WHERE r.model_id=m.id AND r.enabled AND c.status='active' AND cardinality(c.keys_enc)>0
    AND (cardinality(r.plan_ids)=0 OR $1::uuid = ANY(r.plan_ids)) AND (cardinality(r.org_ids)=0 OR $2::uuid = ANY(r.org_ids)))`

// 不看用户限制，只要有一条启用的路由即可。
const routeAnySQL = `EXISTS (SELECT 1 FROM model_routes r JOIN channels c ON c.id=r.channel_id
  WHERE r.model_id=m.id AND r.enabled AND c.status='active' AND cardinality(c.keys_enc)>0)`
