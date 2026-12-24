package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 自动思考档位：effort="auto" 时，服务端按问题难度在该模型自己的档位清单里挑一档。
// 只用规则判断（不额外调用模型，不花 token）；管理员可在 settings.auto_effort 里关闭或调整灵敏度。

type autoEffortCfg struct {
	Enabled     bool   `json:"enabled"`
	Sensitivity string `json:"sensitivity"` // low（更省）| balanced | high（更积极地多想）
}

func (s *Server) autoEffortConfig(ctx context.Context) autoEffortCfg {
	cfg := autoEffortCfg{Enabled: true, Sensitivity: "balanced"}
	var v json.RawMessage
	if s.DB != nil && s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='auto_effort'`).Scan(&v) == nil {
		var in struct {
			Enabled     *bool  `json:"enabled"`
			Sensitivity string `json:"sensitivity"`
		}
		if json.Unmarshal(v, &in) == nil {
			if in.Enabled != nil {
				cfg.Enabled = *in.Enabled
			}
			if in.Sensitivity == "low" || in.Sensitivity == "high" {
				cfg.Sensitivity = in.Sensitivity
			}
		}
	}
	return cfg
}

var (
	reHard   = regexp.MustCompile(`(?i)(证明|推导|求解|计算|算法|复杂度|优化|架构|设计一个|重构|调试|报错|异常|堆栈|并发|死锁|正则|sql|prove|derive|algorithm|complexity|refactor|debug|stack ?trace|exception|optimi[sz]e|architecture|step[- ]by[- ]step|一步一步|分步|逐步|多步|严谨|详细分析|对比分析|权衡|方案)`)
	reCode   = regexp.MustCompile("(?s)```|\\bfunc \\b|\\bdef \\b|\\bclass \\b|#include|=>|\\bSELECT\\b.+\\bFROM\\b|\\bimport \\w+")
	reMath   = regexp.MustCompile(`(\d+\s*[\+\-\*/\^×÷=]\s*\d+|∑|∫|√|\\frac|\\sum|方程|矩阵|概率|导数|积分)`)
	reSimple = regexp.MustCompile(`(?i)^(你好|您好|嗨|哈喽|在吗|谢谢|多谢|好的|嗯|哦|ok|okay|hi|hello|hey|thanks|thank you|早上好|晚上好|晚安|再见|bye)[\s!！。.,，~～]*$`)
)

// autoTier 返回 0..4 的难度等级：0 = 寒暄或极短的简单问题，4 = 很复杂（代码、数学、多步推理、长材料）。
func autoTier(text string, hasFiles, research, tools bool) int {
	t := strings.TrimSpace(text)
	n := utf8.RuneCountInString(t)
	if n == 0 {
		return 1
	}
	if reSimple.MatchString(t) {
		return 0
	}
	score := 0
	switch {
	case n > 1500:
		score += 3
	case n > 400:
		score += 2
	case n > 120:
		score++
	}
	if reCode.MatchString(t) {
		score += 2
	}
	if reMath.MatchString(t) {
		score += 2
	}
	if hits := len(reHard.FindAllString(t, -1)); hits >= 2 {
		score += 2
	} else if hits == 1 {
		score++
	}
	if strings.Count(t, "\n") >= 6 {
		score++
	}
	if hasFiles || tools {
		score++
	}
	if research {
		score += 3
	}
	if n <= 12 && score == 0 {
		return 0
	}
	if score > 4 {
		score = 4
	}
	if score == 0 {
		return 1
	}
	return score
}

// offLevel：档位表示“关闭思考”（id 是 none / off / disabled，或值是 none / off / false / 0）。
func offLevel(l reasoningLevel) bool {
	if l.ID == "none" || l.ID == "off" || l.ID == "disabled" {
		return true
	}
	switch v := l.Value.(type) {
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "none", "off", "disabled", "false":
			return true
		}
	case bool:
		return !v
	case float64:
		return v == 0
	case int:
		return v == 0
	}
	return false
}

// pickAutoLevel 在模型的档位里按难度等级选一档，返回档位 id；没有可选档位返回空串。
// 等级 0 优先选“关闭”档（没有就选最低档）；其它等级把“开启的档位”按顺序均分。
func pickAutoLevel(levels []reasoningLevel, tier int, sensitivity string) string {
	if len(levels) == 0 {
		return ""
	}
	switch sensitivity {
	case "high":
		tier++
	case "low":
		tier--
	}
	if tier < 0 {
		tier = 0
	}
	if tier > 4 {
		tier = 4
	}
	var off *reasoningLevel
	var on []reasoningLevel
	for i := range levels {
		if off == nil && offLevel(levels[i]) {
			off = &levels[i]
			continue
		}
		on = append(on, levels[i])
	}
	if tier == 0 {
		if off != nil {
			return off.ID
		}
		return levels[0].ID
	}
	if len(on) == 0 {
		return levels[0].ID
	}
	idx := (tier - 1) * (len(on) - 1) / 3 // tier 1..4 → 0..len-1
	return on[idx].ID
}

// reasoningInfoMap 是 reasoning.info 事件和消息里 reasoningInfo 的内容；自动档位时才附带实际用的档位（effort）和 auto 标记，旧客户端不受影响。
func reasoningInfoMap(visibility string, used bool, effort string, auto bool) map[string]any {
	m := map[string]any{"visibility": visibility, "used": used}
	if auto {
		m["effort"], m["auto"] = effort, true
	}
	return m
}
