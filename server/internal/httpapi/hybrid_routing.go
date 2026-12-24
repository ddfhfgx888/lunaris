package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"
)

// 混合模式（对外模型名 "auto"）：用户选“混合模式”后，服务端按每条消息的任务类型自动分工到不同模型，
// 例如寒暄 / 简单问答走快而便宜的模型，复杂推理走强模型，带图片走能看图的模型，编程走编程模型。
//   - 只用规则判断（沿用自动思考档位的 autoTier），不额外调用模型，不花 token；
//   - 每个“槽位”是一个按优先级排列的候选模型清单；取第一个“该用户当前能用”的（套餐 / 档位 / 组织 / 路由 / 额度都满足）。
//     所以同一份配置对不同档位的用户自然得到不同模型：free 用户的 strong 槽位会落到清单里他能用的那个；
//   - 计费、限额、消息记录都按“实际选中的模型”走，和用户手动选该模型完全一样；
//   - 选中结果通过 SSE 事件 model.routed 告诉客户端（模型、槽位、原因），客户端可以展示“本条由 X 回答”。

const hybridSlug = "auto"

const (
	slotFast     = "fast"     // 寒暄、极短的简单问题、标题 / 摘要这类轻任务
	slotStandard = "standard" // 日常问答、写作、翻译
	slotStrong   = "strong"   // 复杂推理、数学、长材料、研究模式
	slotCode     = "code"     // 编程、Code 会话
	slotVision   = "vision"   // 带图片，且上面几个槽位里没有能看图的候选时的兜底
)

var hybridSlots = []string{slotFast, slotStandard, slotStrong, slotCode, slotVision}

type hybridCfg struct {
	Enabled     bool                `json:"enabled"`
	DisplayName string              `json:"displayName"`
	Sensitivity string              `json:"sensitivity"` // low（更省，少用强模型）| balanced | high（更多用强模型）
	Slots       map[string][]string `json:"slots"`
}

func defaultHybrid() hybridCfg {
	return hybridCfg{Enabled: false, DisplayName: "混合模式", Sensitivity: "balanced", Slots: map[string][]string{}}
}

func (s *Server) hybridConfig(ctx context.Context) hybridCfg {
	cfg := defaultHybrid()
	var v json.RawMessage
	if s.DB == nil || s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='hybrid_routing'`).Scan(&v) != nil {
		return cfg
	}
	var in hybridCfg
	if json.Unmarshal(v, &in) != nil {
		return cfg
	}
	cfg.Enabled = in.Enabled
	if in.DisplayName != "" {
		cfg.DisplayName = in.DisplayName
	}
	if in.Sensitivity == "low" || in.Sensitivity == "high" {
		cfg.Sensitivity = in.Sensitivity
	}
	if in.Slots != nil {
		cfg.Slots = in.Slots
	}
	return cfg
}

// validateHybridRouting 校验并规范化平台设置 hybrid_routing。
func validateHybridRouting(v json.RawMessage) (json.RawMessage, string) {
	const usage = "hybrid_routing 应形如 {\"enabled\": true, \"displayName\": \"混合模式\", \"sensitivity\": \"balanced\", \"slots\": {\"fast\": [\"模型\"], \"standard\": [], \"strong\": [], \"code\": [], \"vision\": []}}"
	var in struct {
		Enabled     *bool               `json:"enabled"`
		DisplayName *string             `json:"displayName"`
		Sensitivity *string             `json:"sensitivity"`
		Slots       map[string][]string `json:"slots"`
	}
	dec := json.NewDecoder(strings.NewReader(string(v)))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil {
		return nil, usage
	}
	cfg := defaultHybrid()
	if in.Enabled != nil {
		cfg.Enabled = *in.Enabled
	}
	if in.DisplayName != nil {
		n := strings.TrimSpace(*in.DisplayName)
		if n == "" || utf8.RuneCountInString(n) > 40 {
			return nil, "displayName 不能为空，且不超过 40 个字"
		}
		cfg.DisplayName = n
	}
	if in.Sensitivity != nil {
		if !slices.Contains([]string{"low", "balanced", "high"}, *in.Sensitivity) {
			return nil, "sensitivity 只能是 low / balanced / high"
		}
		cfg.Sensitivity = *in.Sensitivity
	}
	for slot, list := range in.Slots {
		if !slices.Contains(hybridSlots, slot) {
			return nil, "slots 不支持的槽位：" + slot + "（可用：" + strings.Join(hybridSlots, "、") + "）"
		}
		if len(list) > 8 {
			return nil, slot + " 最多 8 个候选模型"
		}
		clean := []string{}
		for _, m := range list {
			m = strings.TrimSpace(m)
			if m == "" || m == hybridSlug {
				return nil, slot + " 的候选模型不能为空，也不能是 " + hybridSlug
			}
			if !slices.Contains(clean, m) {
				clean = append(clean, m)
			}
		}
		cfg.Slots[slot] = clean
	}
	if cfg.Enabled && len(cfg.Slots[slotStandard]) == 0 {
		return nil, "启用混合模式至少要配置 standard 槽位（其它槽位缺候选时都会回退到它）"
	}
	b, _ := json.Marshal(cfg)
	return b, ""
}

// ---------- 任务分类 ----------

type hybridSignal struct {
	Text     string
	Images   bool // 本条消息带图片
	Files    bool
	Research bool
	Tools    bool
	CodeMode bool // Code 会话
}

type hybridDecision struct {
	Slot   string
	Tier   int
	Reason string
}

// classifyHybrid 把一条消息归到槽位。tier 沿用 autoTier 的 0..4。
func classifyHybrid(sg hybridSignal, sensitivity string) hybridDecision {
	tier := autoTier(sg.Text, sg.Files || sg.Images, sg.Research, sg.Tools)
	switch sensitivity {
	case "high":
		tier++
	case "low":
		tier--
	}
	tier = max(0, min(4, tier))
	switch {
	case sg.CodeMode:
		return hybridDecision{slotCode, tier, "Code 会话"}
	case sg.Research:
		return hybridDecision{slotStrong, tier, "研究模式"}
	case reCode.MatchString(sg.Text) && tier >= 2:
		return hybridDecision{slotCode, tier, "编程任务"}
	case len(reHard.FindAllString(sg.Text, -1)) >= 2:
		return hybridDecision{slotStrong, tier, "多步推理"}
	case tier >= 3:
		return hybridDecision{slotStrong, tier, "复杂任务"}
	case tier == 0:
		return hybridDecision{slotFast, tier, "简单对话"}
	default:
		return hybridDecision{slotStandard, tier, "日常任务"}
	}
}

// 槽位没有可用候选时依次回退的槽位。
func hybridFallback(slot string) []string {
	switch slot {
	case slotFast:
		return []string{slotStandard, slotStrong}
	case slotStrong:
		return []string{slotStandard, slotFast}
	case slotCode:
		return []string{slotStrong, slotStandard, slotFast}
	default:
		return []string{slotStrong, slotFast}
	}
}

type hybridPick struct {
	Model  *modelInfo
	Slot   string // 实际取到候选的槽位
	Want   string // 分类得到的槽位
	Tier   int
	Reason string
	Next   []*hybridPick // 备选模型（按同一挑选顺序，最多 hybridMaxRetries 个）：本模型在任何输出前失败时依次换用
}

// 选中的模型在输出任何内容前失败时，最多再换这么多个模型。
const hybridMaxRetries = 2

// pickHybrid 在配置里为本次请求选模型。load 返回“当前用户能用”的模型（不可用返回 nil）。
// 带图片：先要求候选能看图，找不到再用 vision 槽位。估算输入超过模型上下文窗口的候选跳过。
func pickHybrid(cfg hybridCfg, sg hybridSignal, load func(slug string) *modelInfo) *hybridPick {
	d := classifyHybrid(sg, cfg.Sensitivity)
	estTokens := utf8.RuneCountInString(sg.Text)/2 + 1
	fits := func(m *modelInfo) bool {
		if sg.Images && !modelVision(m) {
			return false
		}
		return m.ContextWindow <= 0 || estTokens*12/10 < m.ContextWindow
	}
	var first *hybridPick
	seen := map[string]bool{}
	// add 按挑选顺序收集可用模型：第一个是本次选中的，其余是备选；收够后返回 true
	add := func(slot, reason string) bool {
		for _, slug := range cfg.Slots[slot] {
			if seen[slug] {
				continue
			}
			seen[slug] = true
			m := load(slug)
			if m == nil || !fits(m) {
				continue
			}
			p := &hybridPick{Model: m, Slot: slot, Want: d.Slot, Tier: d.Tier, Reason: reason}
			if first == nil {
				first = p
			} else {
				first.Next = append(first.Next, p)
			}
			if len(first.Next) >= hybridMaxRetries {
				return true
			}
		}
		return false
	}
	for _, slot := range append([]string{d.Slot}, hybridFallback(d.Slot)...) {
		if add(slot, d.Reason) {
			return first
		}
	}
	if sg.Images {
		add(slotVision, d.Reason+"，含图片")
	}
	return first
}

// ---------- 接入生成流程 ----------

// resolveHybridModel：in.Model 是混合模式时返回实际模型 slug 与选择说明；不是混合模式原样返回。
func (s *Server) resolveHybridModel(ctx context.Context, in *sendReq, uid, orgID string, codeMode bool) (*hybridPick, *genFail) {
	cfg := s.hybridConfig(ctx)
	if !cfg.Enabled {
		return nil, failf(http.StatusBadRequest, "model.unavailable", "混合模式当前未开启")
	}
	sg := hybridSignal{Text: in.Text, Files: len(in.FileIDs) > 0, Research: in.Research,
		Tools: len(in.Tools) > 0 || len(in.MCPIDs) > 0, CodeMode: codeMode}
	if len(in.FileIDs) > 0 {
		var n int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM files WHERE id::text = ANY($1) AND owner_id=$2 AND mime LIKE 'image/%'`, in.FileIDs, uid).Scan(&n)
		sg.Images = n > 0
	}
	affordable := s.billGate(ctx, uid, orgID, 0) == nil // 额度用完时只选免费模型
	pick := pickHybrid(cfg, sg, func(slug string) *modelInfo {
		if !s.modelUsable(ctx, slug, "chat", uid, orgID) {
			return nil
		}
		m, err := s.loadModel(ctx, slug)
		if err != nil || m.restricted(s.planIDFor(ctx, uid, orgID), orgID) || (!affordable && !m.Price.free()) {
			return nil
		}
		// 被“模型临时调整”整体停用的不选（按档位停用的在发送时判断）
		if adj := s.matchModelAdjustment(ctx, uid, s.planIDFor(ctx, uid, orgID), slug, "", false); adj != nil && adj.AccessMode == "deny" {
			return nil
		}
		return m
	})
	if pick == nil {
		return nil, failf(http.StatusBadRequest, "model.unavailable", "混合模式下没有适合当前套餐的可用模型，请手动选择模型")
	}
	return pick, nil
}

func (p *hybridPick) routedEvent() map[string]any {
	return map[string]any{"requested": hybridSlug, "model": p.Model.Slug, "displayName": p.Model.DisplayName,
		"slot": p.Slot, "reason": p.Reason, "tier": p.Tier}
}

// kindIsChat：模型列表只在聊天类列表里放混合模式（媒体类列表在上面已经提前返回，这里恒为 true，留作显式意图）。
func kindIsChat(r *http.Request) bool { k := r.URL.Query().Get("kind"); return k == "" || k == "chat" }
