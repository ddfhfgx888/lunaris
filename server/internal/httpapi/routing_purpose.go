package httpapi

import (
	"context"
	"encoding/json"
	"log"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 路由的“用途”维度：同一个模型可以按用途走不同渠道，例如日常对话走快的渠道、长程编程 / agent 任务走便宜但慢的渠道。
//   - 路由的 purposes 为空 = 全部用途；
//   - 选路由时先按本次请求的用途筛选：明确列出该用途的路由优先，其次是“全部用途”的路由（同一层内仍按分组、熔断、优先级、权重）；
//   - 筛选后为空就回退到全部路由（不让请求因为配置缺失而失败），并记日志；
//   - 用途匹配的路由全部失败后，可以再试其它用途的路由（crossPurposeFallback，默认开）。
// 媒体（图片、视频、听写、朗读）不受用途影响。

const (
	purposeChat = "chat"      // 日常对话
	purposeCode = "code"      // Code 会话与长程编程 / agent 任务
	purposeAux  = "auxiliary" // 标题、摘要、回顾、记忆、翻译等低成本辅助调用
)

var validPurposes = []string{purposeChat, purposeCode, purposeAux}

// maxCrossAttempts：跨用途回退最多再试几条路由（在 maxRouteAttempts 之外）。
const maxCrossAttempts = 2

// ---------- 设置 ----------

// routingPurposeCfg 是平台设置 routing_purpose。
type routingPurposeCfg struct {
	Enabled              bool `json:"enabled"`
	CodeTokenThreshold   int  `json:"codeTokenThreshold"`   // 工具循环中（或开放 API）估算输入 tokens 超过它就按 code
	CodeToolRounds       int  `json:"codeToolRounds"`       // 同一次回复里已完成这么多轮工具调用后，后续轮次按 code
	CrossPurposeFallback bool `json:"crossPurposeFallback"` // 用途匹配的路由全部失败后，允许试其它用途的路由
}

func defaultRoutingPurpose() routingPurposeCfg {
	return routingPurposeCfg{Enabled: true, CodeTokenThreshold: 60000, CodeToolRounds: 3, CrossPurposeFallback: true}
}

func (s *Server) routingPurposeConfig(ctx context.Context) routingPurposeCfg {
	cfg := defaultRoutingPurpose()
	var v json.RawMessage
	if s.DB == nil || s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='routing_purpose'`).Scan(&v) != nil {
		return cfg
	}
	var in struct {
		Enabled              *bool `json:"enabled"`
		CodeTokenThreshold   *int  `json:"codeTokenThreshold"`
		CodeToolRounds       *int  `json:"codeToolRounds"`
		CrossPurposeFallback *bool `json:"crossPurposeFallback"`
	}
	if json.Unmarshal(v, &in) != nil {
		return cfg
	}
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if in.CodeTokenThreshold != nil && *in.CodeTokenThreshold > 0 {
		cfg.CodeTokenThreshold = *in.CodeTokenThreshold
	}
	if in.CodeToolRounds != nil && *in.CodeToolRounds > 0 {
		cfg.CodeToolRounds = *in.CodeToolRounds
	}
	if in.CrossPurposeFallback != nil {
		cfg.CrossPurposeFallback = *in.CrossPurposeFallback
	}
	return cfg
}

// validateRoutingPurpose 校验 PUT /platform/settings/routing_purpose，缺省字段补默认值后返回规整的 JSON。
func validateRoutingPurpose(v json.RawMessage) (json.RawMessage, string) {
	var in struct {
		Enabled              *bool `json:"enabled"`
		CodeTokenThreshold   *int  `json:"codeTokenThreshold"`
		CodeToolRounds       *int  `json:"codeToolRounds"`
		CrossPurposeFallback *bool `json:"crossPurposeFallback"`
	}
	dec := json.NewDecoder(strings.NewReader(string(v)))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		return nil, "routing_purpose 应形如 {\"enabled\": true, \"codeTokenThreshold\": 60000, \"codeToolRounds\": 3, \"crossPurposeFallback\": true}"
	}
	cfg := defaultRoutingPurpose()
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if in.CodeTokenThreshold != nil {
		if *in.CodeTokenThreshold < 1000 || *in.CodeTokenThreshold > 2_000_000 {
			return nil, "codeTokenThreshold 需在 1000 到 2000000 之间"
		}
		cfg.CodeTokenThreshold = *in.CodeTokenThreshold
	}
	if in.CodeToolRounds != nil {
		if *in.CodeToolRounds < 1 || *in.CodeToolRounds > 50 {
			return nil, "codeToolRounds 需在 1 到 50 之间"
		}
		cfg.CodeToolRounds = *in.CodeToolRounds
	}
	if in.CrossPurposeFallback != nil {
		cfg.CrossPurposeFallback = *in.CrossPurposeFallback
	}
	b, _ := json.Marshal(cfg)
	return b, ""
}

// ---------- 用途判定 ----------

// purposeInput 描述一次上游调用的上下文（由调用方填写）。
type purposeInput struct {
	Internal    string // 内部辅助调用：title | summary | reflect | memory | translate……（非空即 auxiliary）
	CodeSession bool   // Code 会话
	// LocalToolsUsed：这次回复里已经实际调用过沙箱 / 本机 / 远程电脑工具（只是“提供了”这些工具不算）
	LocalToolsUsed bool
	AgentTask      bool   // 项目子线程或后台任务
	HasTools       bool   // 请求带工具
	ToolRoundsDone int    // 这次回复里已经完成的工具轮数（第一次调用为 0）
	EstInputTokens int    // 本次实际发给上游的消息（含历史、系统提示、工具结果）估算的输入 tokens；图片按固定值计
	UserText       string // 本轮用户消息（开放 API 判断“长代码块”）
	// API：开放 API（/v1，编码代理等）。对话路径的长输入只在连续工具循环中才升级；开放 API 没有这层上下文，长输入直接按 code
	API bool
}

// longInputMinRounds：对话路径里，长输入要在至少完成这么多轮工具调用之后才升级为 code（普通聊天的长历史 / 记忆 / 项目资料不升级）。
const longInputMinRounds = 2

// decidePurpose 返回本次调用的用途与原因（原因用于日志、用量记录与调试）。设置关闭时返回空用途（不按用途筛选）。
// 判定刻意保守：普通聊天只有真的用了沙箱 / 本机 / 远程电脑工具、或 Code 会话 / 项目子线程 / 后台任务时才算 code；
// 仅仅“提供了”工具、上传了图片、历史较长都不算。
func decidePurpose(in purposeInput, cfg routingPurposeCfg) (purpose, reason string) {
	if !cfg.Enabled {
		return "", "disabled"
	}
	switch {
	case in.Internal != "":
		return purposeAux, "internal:" + in.Internal
	case in.CodeSession:
		return purposeCode, "code_session"
	case in.AgentTask:
		return purposeCode, "agent_task"
	case in.LocalToolsUsed:
		return purposeCode, "local_tools_used"
	case in.HasTools && cfg.CodeToolRounds > 0 && in.ToolRoundsDone >= cfg.CodeToolRounds:
		return purposeCode, "tool_rounds"
	case cfg.CodeTokenThreshold > 0 && in.EstInputTokens > cfg.CodeTokenThreshold && (in.API || (in.HasTools && in.ToolRoundsDone >= longInputMinRounds)):
		return purposeCode, "long_input"
	case in.API && strings.Contains(in.UserText, "```") && cfg.CodeTokenThreshold > 0 && estimateTextTokens(in.UserText) >= cfg.CodeTokenThreshold/4:
		return purposeCode, "large_code_input"
	}
	return purposeChat, "default"
}

// purposeOf 按平台设置判定用途（只用于记录，不选路由）。
func (s *Server) purposeOf(ctx context.Context, in purposeInput) (string, string) {
	return decidePurpose(in, s.routingPurposeConfig(ctx))
}

// estimateTextTokens 粗估文本的 tokens：ASCII 约 4 字符 1 token，其它字符（中文等）约 1 字 1 token。
func estimateTextTokens(s string) int {
	ascii, other := 0, 0
	for _, r := range s {
		if r < utf8.RuneSelf {
			ascii++
		} else {
			other++
		}
	}
	return ascii/4 + other
}

// imagePartTokens：多模态消息里一张图片按固定 tokens 计（上游实际按分辨率计费，约几百到一千多）。
// 以前按 base64 的 JSON 长度折算，一张手机照片就有几十万“tokens”，普通看图聊天被误判为长输入走了 code 渠道。
const imagePartTokens = 1000

// estimateTokens 粗估一组消息的输入 tokens（含工具调用参数；多模态内容按片段估算，图片按 imagePartTokens）。
func estimateTokens(msgs []gateway.Message) int {
	n := 0
	for _, m := range msgs {
		switch v := m.Content.(type) {
		case string:
			n += estimateTextTokens(v)
		case nil:
		case []map[string]any:
			for _, p := range v {
				n += partTokens(p)
			}
		case []any:
			for _, p := range v {
				if pm, ok := p.(map[string]any); ok {
					n += partTokens(pm)
				}
			}
		default:
			b, _ := json.Marshal(v)
			n += len(b) / 4
		}
		for _, tc := range m.ToolCalls {
			n += estimateTextTokens(tc.Function.Name) + estimateTextTokens(tc.Function.Arguments)
		}
		n += 4
	}
	return n
}

func partTokens(p map[string]any) int {
	switch p["type"] {
	case "text":
		t, _ := p["text"].(string)
		return estimateTextTokens(t)
	case "image_url", "input_image", "image":
		return imagePartTokens
	}
	b, _ := json.Marshal(p)
	return len(b) / 4
}

// ---------- 按用途选路由 ----------

// purposeRank：0 = 明确列出该用途，1 = 全部用途（purposes 为空），2 = 其它用途。
func purposeRank(c routeCand, purpose string) int {
	switch {
	case len(c.Purposes) == 0:
		return 1
	case slices.Contains(c.Purposes, purpose):
		return 0
	}
	return 2
}

// purposePick 是按用途筛选的结果（调试接口与日志用）。
type purposePick struct {
	Purpose  string
	Fallback string // "" | all_routes：没有匹配该用途的路由，回退到全部路由
	Primary  int    // 用途匹配的候选数
	Cross    int    // 跨用途回退候选数
}

// selectForPurpose 在已排好序的候选（分组、熔断、优先级、权重已处理）上按用途重排：
// 分组内优先于分组外 → 健康优先于熔断 → 明确用途优先于“全部用途”；其它用途的路由在 cross=true 时追加到末尾并标记 CrossPurpose。
// purpose 为空时原样返回。
func selectForPurpose(ordered []routeCand, purpose string, cross bool, b *breaker) ([]routeCand, purposePick) {
	pk := purposePick{Purpose: purpose}
	if purpose == "" || len(ordered) == 0 {
		pk.Primary = len(ordered)
		return ordered, pk
	}
	anyInGroup := slices.ContainsFunc(ordered, func(c routeCand) bool { return c.InGroup })
	var prim, other []routeCand
	for _, c := range ordered {
		c.CrossPurpose = false
		if purposeRank(c, purpose) == 2 {
			other = append(other, c)
		} else {
			prim = append(prim, c)
		}
	}
	if len(prim) == 0 { // 没有任何路由服务这个用途：回退到全部路由
		pk.Fallback, pk.Primary = "all_routes", len(other)
		return other, pk
	}
	key := func(c routeCand) int {
		k := 0
		if anyInGroup && !c.InGroup {
			k += 4
		}
		if b != nil && b.open(c.ChannelID) {
			k += 2
		}
		return k + purposeRank(c, purpose)
	}
	slices.SortStableFunc(prim, func(x, y routeCand) int { return key(x) - key(y) })
	pk.Primary = len(prim)
	if cross {
		for i := range other {
			other[i].CrossPurpose = true
		}
		prim = append(prim, other...)
		pk.Cross = len(other)
	}
	return prim, pk
}

// attemptPlan 决定实际尝试的候选：用途匹配（或未按用途筛选）的前 maxRouteAttempts 条，加上跨用途回退的前 maxCrossAttempts 条。
func attemptPlan(cands []routeCand) []routeCand {
	var prim, cross []routeCand
	for _, c := range cands {
		if c.CrossPurpose {
			if len(cross) < maxCrossAttempts {
				cross = append(cross, c)
			}
		} else if len(prim) < maxRouteAttempts {
			prim = append(prim, c)
		}
	}
	return append(prim, cross...)
}

// routesForPurpose 读取设置并按用途筛选候选；回退到全部路由时记日志。返回的 purposePick.Purpose 与 reason 用于记录（usage_records.purpose / purpose_reason）。
func (s *Server) routesForPurpose(ctx context.Context, cands []routeCand, model string, in purposeInput) ([]routeCand, purposePick, string) {
	cfg := s.routingPurposeConfig(ctx)
	purpose, reason := decidePurpose(in, cfg)
	out, pk := selectForPurpose(cands, purpose, cfg.CrossPurposeFallback, routeBreaker)
	if pk.Fallback != "" {
		reason += "+fallback_all_routes"
	}
	if pk.Fallback != "" {
		log.Printf("路由：模型 %s 没有用途为 %s 的路由（原因 %s），回退到全部 %d 条路由", model, purpose, reason, len(out))
	}
	return out, pk, reason
}
