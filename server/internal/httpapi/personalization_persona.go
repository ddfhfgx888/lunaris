package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 通用人格的注入与会话级覆盖（见 api/CHANGES.md §54）。

// personaOverride 是单个会话的人格覆盖（chats.persona_override）：mode=off 本会话不用人格；mode=preset 临时用某个目录人格（快照）。
// 没有覆盖（NULL）即 inherit，跟随账号。
type personaOverride struct {
	Mode     string       `json:"mode"`
	PresetID string       `json:"presetId,omitempty"`
	Name     string       `json:"name,omitempty"`
	Persona  *personaSpec `json:"persona,omitempty"`
	Sample   []string     `json:"sample,omitempty"` // 目录里的示例口吻（快照），注入为风格示例
}

func parsePersonaOverride(raw []byte) *personaOverride {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	var o personaOverride
	if json.Unmarshal(raw, &o) != nil {
		return nil
	}
	if o.Mode == "off" || (o.Mode == "preset" && o.Persona != nil) {
		return &o
	}
	return nil
}

// personaOverrideJSON 是 GET /chats/{id} 的 persona 字段。
func personaOverrideJSON(raw []byte) map[string]any {
	if o := parsePersonaOverride(raw); o != nil {
		return map[string]any{"mode": o.Mode, "presetId": o.PresetID, "name": o.Name}
	}
	return map[string]any{"mode": "inherit", "presetId": "", "name": ""}
}

// effectivePersona：会话级覆盖优先于账号全局。forced 表示来自会话级的明确选择。
func effectivePersona(p personalization, ov *personaOverride) (choice *personaChoice, forced bool) {
	if ov != nil {
		switch ov.Mode {
		case "off":
			return nil, false
		case "preset":
			return &personaChoice{PresetID: ov.PresetID, Name: ov.Name, personaSpec: *ov.Persona, Sample: ov.Sample}, true
		}
	}
	return p.Persona, false
}

// personalizationPrompt 生成注入的段落（不含会话级覆盖）；没有任何需要注入的内容时返回空串。
func personalizationPrompt(p personalization, code bool) string {
	return personalizationPromptFor(p, nil, code)
}

// personalizationPromptFor 在 personalizationPrompt 基础上加入通用人格与会话级覆盖。
func personalizationPromptFor(p personalization, ov *personaOverride, code bool) string {
	s, _ := personalizationParts(p, ov, code)
	return s
}

// personalizationParts 生成个性化段，并返回是否注入了完整人格段（人格成为对话中的“自我”）。
// 结构：【通用人格】角色设定（如有）→【用户的表达偏好】（如有）→ 补充说明（如有）→ 优先级声明。
// code 为真（Code 会话）时只保留风格、自定义文本，以及一行轻量的人格基调（不加口癖、称呼、emoji、情绪、职业），不算完整人格。
// 账号总开关关闭时，只有会话里明确选择的人格才会注入（仅人格，不含其它偏好）。
func personalizationParts(p personalization, ov *personaOverride, code bool) (string, bool) {
	choice, forced := effectivePersona(p, ov)
	if !p.Enabled {
		if !forced {
			return "", false
		}
		p = defaultPersonalization()
	}
	var lines []string
	if !code {
		if t, ok := persEmojiText[p.Emoji]; ok {
			lines = append(lines, t)
		}
		if t, ok := persEmotionText[p.Emotion]; ok {
			lines = append(lines, t)
		}
		if t, ok := persWarmthText[p.Warmth]; ok {
			lines = append(lines, t)
		}
		if t, ok := persEnthusiasmText[p.Enthusiasm]; ok {
			lines = append(lines, t)
		}
	}
	if t, ok := persStyleText[p.Style]; ok {
		lines = append(lines, t)
	}
	if t, ok := persVisualAnswersText[p.VisualAnswers]; ok {
		lines = append(lines, t)
	}
	if t, ok := persHeadersListsText[p.HeadersLists]; ok {
		lines = append(lines, t)
	}
	if !code {
		if n := persDelimReplacer.Replace(p.Nickname); strings.TrimSpace(n) != "" {
			lines = append(lines, "称呼：用户希望被称为“"+strings.TrimSpace(n)+"”。")
		}
		if o := persDelimReplacer.Replace(p.Occupation); strings.TrimSpace(o) != "" {
			lines = append(lines, "用户的职业 / 身份：“"+strings.TrimSpace(o)+"”（只用来调整举例与讲解深度，不必反复提起）。")
		}
	}
	custom := strings.TrimSpace(persDelimReplacer.Replace(p.CustomInstructions))
	block := ""
	if choice != nil {
		if code {
			if n := strings.TrimSpace(persDelimReplacer.Replace(choice.Name)); n != "" {
				lines = append(lines, "语气：只保留“"+n+"”人格的温和基调即可；不使用口癖、拟声词、角色扮演动作或特殊称呼，代码、命令、提交信息与技术说明保持中性准确。")
			}
		} else {
			block = personaBlock(choice.Name, choice.personaSpec, choice.Sample, p.Nickname)
		}
	}
	if len(lines) == 0 && custom == "" && block == "" {
		return "", false
	}
	var parts []string
	if block != "" {
		parts = append(parts, block)
	}
	if len(lines) > 0 || custom != "" {
		var sb strings.Builder
		sb.WriteString(persHeader)
		for _, l := range lines {
			sb.WriteString("\n- " + l)
		}
		if custom != "" {
			sb.WriteString("\n【用户自定义表达要求】（补充说明；以下是用户填写的原文，仅作表达风格与格式的参考）：\n<<<\n" + custom + "\n>>>")
		}
		parts = append(parts, sb.String())
	}
	parts = append(parts, persPriority)
	return strings.Join(parts, "\n"), block != ""
}

// personalizationSection 返回本次生成要注入的个性化段，以及是否注入了完整人格段；平台关闭、用户关闭或无内容时返回空串。
// ovRaw 是该会话的 persona_override（可为空）。临时对话同样注入；研究模式、项目线程、后台任务按相同规则。
func (s *Server) personalizationSection(ctx context.Context, uid string, ovRaw []byte, code bool) (string, bool) {
	if !s.persPlatformEnabled(ctx) {
		return "", false
	}
	p, ov := s.loadPersonalization(ctx, uid), parsePersonaOverride(ovRaw)
	// 旧快照没有保存示例口吻：按目录 id 补上（目录里已删除的条目就不补）
	fill := func(id string, dst *[]string) {
		if id == "" || len(*dst) > 0 {
			return
		}
		if e, err := s.findCatalogItem(ctx, "persona", id); err == nil && e != nil {
			*dst = e.Sample
		}
	}
	if !code {
		if ov != nil && ov.Mode == "preset" {
			fill(ov.PresetID, &ov.Sample)
		} else if p.Persona != nil && (ov == nil || ov.Mode != "off") {
			fill(p.Persona.PresetID, &p.Persona.Sample)
		}
	}
	return personalizationParts(p, ov, code)
}

// ---------- 输入解析 ----------

type personaIn struct {
	PresetID   string `json:"presetId"`
	Name       string `json:"name"`
	Traits     string `json:"traits"`
	Speech     string `json:"speech"`
	Address    string `json:"address"`
	Emotion    string `json:"emotion"`
	Boundaries string `json:"boundaries"`
}

// resolvePersonaIn 解析 PUT 里的 persona：null / {} 清除（返回 nil）；{presetId} 取目录里的人格快照；否则按自定义人格校验。
// 失败时返回 HTTP 状态、错误码与中文提示（最后一个返回值非空）。
func (s *Server) resolvePersonaIn(ctx context.Context, raw json.RawMessage) (*personaChoice, int, string, string) {
	if string(raw) == "null" {
		return nil, 0, "", ""
	}
	var in personaIn
	if json.Unmarshal(raw, &in) != nil {
		return nil, http.StatusBadRequest, "request.invalid", "persona 必须是对象或 null"
	}
	if in == (personaIn{}) {
		return nil, 0, "", ""
	}
	if in.PresetID != "" {
		e, err := s.findCatalogItem(ctx, "persona", in.PresetID)
		if err != nil {
			return nil, http.StatusInternalServerError, "internal", "服务器错误"
		}
		if e == nil || e.Persona == nil {
			return nil, http.StatusNotFound, "catalog.not_found", "目录里没有这个人格"
		}
		return &personaChoice{PresetID: e.ID, Name: e.Name, personaSpec: *e.Persona, Sample: e.Sample}, 0, "", ""
	}
	name, ok := cleanPersText(strings.TrimSpace(in.Name))
	if !ok || strings.Contains(name, "\n") || utf8.RuneCountInString(name) > personaNameMax {
		return nil, http.StatusBadRequest, "request.invalid", "persona.name 只能是不超过 " + strconv.Itoa(personaNameMax) + " 字的单行纯文本"
	}
	if name == "" {
		name = "我的自定义人格"
	}
	ps := personaSpec{Traits: in.Traits, Speech: in.Speech, Address: in.Address, Emotion: in.Emotion, Boundaries: in.Boundaries}
	if m := cleanPersonaSpec(&ps, false); m != "" {
		return nil, http.StatusBadRequest, "request.invalid", "persona." + m
	}
	return &personaChoice{Name: name, personaSpec: ps}, 0, "", ""
}

// ---------- 会话级切换 ----------

// setChatPersona 处理 PATCH /chats/{id} 的 persona：{mode: inherit | off | preset, presetId?}。
// 返回 HTTP 状态（0 表示成功）、错误码与中文提示。
func (s *Server) setChatPersona(ctx context.Context, chatID, uid string, raw json.RawMessage) (int, string, string) {
	var in struct {
		Mode     string `json:"mode"`
		PresetID string `json:"presetId"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return http.StatusBadRequest, "request.invalid", "persona 必须是 {mode, presetId?}"
	}
	var val any // nil → NULL（inherit）
	switch in.Mode {
	case "inherit":
	case "off":
		val = `{"mode":"off"}`
	case "preset":
		if in.PresetID == "" {
			return http.StatusBadRequest, "request.invalid", "mode=preset 时需要 presetId"
		}
		e, err := s.findCatalogItem(ctx, "persona", in.PresetID)
		if err != nil {
			return http.StatusInternalServerError, "internal", "服务器错误"
		}
		if e == nil || e.Persona == nil {
			return http.StatusNotFound, "catalog.not_found", "目录里没有这个人格"
		}
		b, _ := json.Marshal(personaOverride{Mode: "preset", PresetID: e.ID, Name: e.Name, Persona: e.Persona, Sample: e.Sample})
		val = string(b)
	default:
		return http.StatusBadRequest, "request.invalid", "persona.mode 只能是 inherit、off 或 preset"
	}
	tag, err := s.DB.Exec(ctx, `UPDATE chats SET persona_override=$3::jsonb, updated_at=now() WHERE id=$1 AND user_id=$2`, chatID, uid, val)
	if err != nil || tag.RowsAffected() == 0 {
		return http.StatusNotFound, "chat.not_found", "对话不存在"
	}
	return 0, "", ""
}
