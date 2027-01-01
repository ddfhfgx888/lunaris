package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
)

var tokenRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,32}$`)

type focusPref struct {
	Enabled         bool `json:"enabled"`
	StartHour       int  `json:"startHour"`
	EndHour         int  `json:"endHour"`
	ReminderMinutes int  `json:"reminderMinutes"`
	BreakEvery      int  `json:"breakEvery"`
}

// extPrefsIn 是 PUT /me/preferences 里除 memory / toolApproval 之外的界面与专注偏好。
// 值为空字符串表示清除该项（回到默认）。
type extPrefsIn struct {
	Focus         *focusPref `json:"focus"`
	Locale        *string    `json:"locale"`
	Voice         *string    `json:"voice"`
	DictationLang *string    `json:"dictationLang"`
	FontUI        *string    `json:"fontUi"`
	FontReply     *string    `json:"fontReply"`
	Motion        *string    `json:"motion"`
	SearchMode    *string    `json:"searchMode"` // 联网搜索：auto | on | off，空字符串恢复默认 auto

	SearchHistory     *bool              `json:"searchHistory"`
	RenewalReminder   *bool              `json:"renewalReminder"`
	GenerateFromChats *bool              `json:"generateFromChats"`
	IncludeSensitive  *bool              `json:"includeSensitive"`
	DefaultModels     *map[string]string `json:"defaultModels"`
	ModelLines        *map[string]string `json:"modelLines"`        // 按模型记住的线路：slug → 线路 id | "auto"；空字符串删除该项（见 routing_lines.go）
	AutoImageGen      *bool              `json:"autoImageGen"`      // 对话中自动生图，默认开
	AllowExtraUsage   *bool              `json:"allowExtraUsage"`   // 套餐窗口用完后允许使用额外用量积分，默认关
	RemoteSaveResults *bool              `json:"remoteSaveResults"` // 远程控制的结果是否保存到历史（截断版），默认开；关闭后只存摘要
	CodeEngine        *string            `json:"codeEngine"`        // Code 默认引擎：opencode | pi | builtin，空恢复默认
}

// validate 返回要写入的键值（nil 值表示删除该键）与错误信息（空表示通过）。
func (p extPrefsIn) validate() (map[string]any, string) {
	set := map[string]any{}
	str := func(key string, v *string, re *regexp.Regexp, msg string) string {
		if v == nil {
			return ""
		}
		if *v == "" {
			set[key] = nil
			return ""
		}
		if !re.MatchString(*v) {
			return msg
		}
		set[key] = *v
		return ""
	}
	for _, e := range []string{
		str("locale", p.Locale, langRe, "locale 应为语言代码，如 zh-CN 或 en"),
		str("voice", p.Voice, tokenRe, "voice 只能含字母、数字和 _.:-，最长 32"),
		str("dictationLang", p.DictationLang, langRe, "dictationLang 应为语言代码，如 zh 或 en"),
		str("fontUi", p.FontUI, tokenRe, "fontUi 只能含字母、数字和 _.:-，最长 32"),
		str("fontReply", p.FontReply, tokenRe, "fontReply 只能含字母、数字和 _.:-，最长 32"),
		str("motion", p.Motion, tokenRe, "motion 只能含字母、数字和 _.:-，最长 32"),
	} {
		if e != "" {
			return nil, e
		}
	}
	if p.SearchMode != nil {
		switch *p.SearchMode {
		case "":
			set["searchMode"] = nil
		case searchAuto, searchOn, searchOff:
			set["searchMode"] = *p.SearchMode
		default:
			return nil, "searchMode 只能是 auto、on 或 off"
		}
	}
	if p.CodeEngine != nil {
		switch *p.CodeEngine {
		case "":
			set["codeEngine"] = nil
		case "opencode", "pi", "builtin":
			set["codeEngine"] = *p.CodeEngine
		default:
			return nil, "codeEngine 只能是 opencode、pi 或 builtin"
		}
	}
	for k, v := range map[string]*bool{"searchHistory": p.SearchHistory, "renewalReminder": p.RenewalReminder, "generateFromChats": p.GenerateFromChats, "includeSensitive": p.IncludeSensitive, "allowExtraUsage": p.AllowExtraUsage, "autoImageGen": p.AutoImageGen, "remoteSaveResults": p.RemoteSaveResults} {
		if v != nil {
			set[k] = *v
		}
	}
	if f := p.Focus; f != nil {
		if f.StartHour < 0 || f.StartHour > 23 || f.EndHour < 0 || f.EndHour > 23 {
			return nil, "focus.startHour / endHour 需在 0 到 23 之间"
		}
		if f.ReminderMinutes < 0 || f.ReminderMinutes > 480 || f.BreakEvery < 0 || f.BreakEvery > 480 {
			return nil, "focus.reminderMinutes / breakEvery 需在 0 到 480 之间（0 表示关闭）"
		}
		set["focus"] = f
	}
	return set, ""
}

// applyExtPrefs 把校验过的偏好合并进 users.preferences（值为 nil 的键被删除）。
func (s *Server) applyExtPrefs(ctx context.Context, uid string, set map[string]any) {
	if len(set) == 0 {
		return
	}
	patch, del := map[string]any{}, []string{}
	for k, v := range set {
		if v == nil {
			del = append(del, k)
		} else {
			patch[k] = v
		}
	}
	b, _ := json.Marshal(patch)
	_, _ = s.DB.Exec(ctx, `UPDATE users SET preferences = (preferences || $2::jsonb) - $3::text[] WHERE id=$1`, uid, b, del)
}

// mePrefs 是 GET /me 返回的 preferences：memory / toolApproval 为生效值，其余为已保存的界面与专注偏好。
func (s *Server) mePrefs(ctx context.Context, uid string, memory bool, toolApproval string) map[string]any {
	out := s.userPrefsMap(ctx, uid)
	out["memory"], out["toolApproval"] = memory, toolApproval
	out["personalization"] = s.persSummary(ctx, uid) // 摘要（不含自定义提示词全文）；完整配置见 GET /me/personalization
	if m, _ := out["searchMode"].(string); !validSearchMode(m) {
		out["searchMode"] = searchAuto
	}
	for k, def := range map[string]bool{"searchHistory": true, "renewalReminder": true, "generateFromChats": true, "includeSensitive": false, "allowExtraUsage": false, "autoImageGen": true, "remoteSaveResults": true} {
		if _, ok := out[k].(bool); !ok {
			out[k] = def
		}
	}
	return out
}
