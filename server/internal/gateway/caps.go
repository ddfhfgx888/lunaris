package gateway

// 模型能力表（数据，不是散落在适配器里的 if）：每条规则按模型名（正则，不区分大小写）匹配，说明该模型接受哪种思考参数、
// 档位怎么映射、是否接受 temperature / top_p、输出上限参数名。
//
//   - 内置规则在 modelcaps.json（随版本更新，写明依据与核对日期）；
//   - 管理员可在渠道配置里加覆盖规则（extra.cfg.caps），优先于内置规则，不用改代码；
//   - 匹配不到任何规则（未知模型）：只发请求里明确设置的参数，不替用户猜思考写法；
//   - 模型不接受的参数不会发出去，并记入 Request.Dropped（管理员在“测试渠道”里能看到，服务端日志也会提示一次）。

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

//go:embed modelcaps.json
var builtinCapsJSON []byte

// Caps 描述一个模型接受的参数。零值 = 未知：只发明确设置的参数。
type Caps struct {
	// Thinking：""（未知）| none（模型不思考，不发思考参数）| budget（token 预算）| level（档位名）| adaptive（Claude 自适应思考 + effort）
	Thinking string `json:"thinking,omitempty"`
	// Levels：本平台的档位（minimal/low/medium/high/xhigh/max）→ 厂商的档位值（level / adaptive 用）
	Levels map[string]string `json:"levels,omitempty"`
	// Budgets：档位 → 思考预算 token 数（budget 用）；MinBudget / MaxBudget 为夹取范围（0 = 不限）
	Budgets   map[string]int `json:"budgets,omitempty"`
	MinBudget int            `json:"minBudget,omitempty"`
	MaxBudget int            `json:"maxBudget,omitempty"`
	// Off：怎么关闭思考："omit"（不发思考字段即关闭）| "budget0"（预算 0）| "min"（取最小预算）| "level:X"（用档位 X，模型不能完全关闭）| ""（不能关，按“最低档”处理）
	Off string `json:"off,omitempty"`
	// Temperature / TopP：false = 模型不接受，不发；nil/true = 明确设置了才发。
	Temperature *bool `json:"temperature,omitempty"`
	TopP        *bool `json:"topP,omitempty"`
	// ThinkingDropsSampling：开启思考时不接受 temperature / top_p
	ThinkingDropsSampling bool `json:"thinkingDropsSampling,omitempty"`
	// ThoughtSignature：模型要求回传上一轮工具调用的 thoughtSignature（Gemini 3 及以后）；历史里缺签名时用占位值
	ThoughtSignature bool `json:"thoughtSignature,omitempty"`
	// API：该模型要求 / 偏好的接口：responses = 函数工具只能走 /v1/responses（自动模式下直连 OpenAI / Azure 会改走 Responses）
	API string `json:"api,omitempty"`
	// ToolsEffort：走 chat/completions 带工具时需要显式给的 reasoning_effort（如部分 GPT-6 模型要 "none"）；只在请求没设思考档位时补
	ToolsEffort string `json:"toolsEffort,omitempty"`
	// MaxTokensParam：输出上限的参数名（OpenAI 协议默认 max_tokens；推理模型用 max_completion_tokens）
	MaxTokensParam string `json:"maxTokensParam,omitempty"`
}

// CapRule 是一条按模型名匹配的规则。
type CapRule struct {
	Match string `json:"match"`
	Note  string `json:"note,omitempty"` // 依据 / 核对日期（内置规则必填）
	Caps  Caps   `json:"caps"`
	re    *regexp.Regexp
}

var (
	builtinOnce  sync.Once
	builtinRules []CapRule
)

func loadBuiltin() []CapRule {
	builtinOnce.Do(func() {
		var rs []CapRule
		if err := json.Unmarshal(builtinCapsJSON, &rs); err != nil {
			panic("gateway: modelcaps.json 无法解析：" + err.Error())
		}
		for i := range rs {
			rs[i].re = regexp.MustCompile("(?i)" + rs[i].Match)
		}
		builtinRules = rs
	})
	return builtinRules
}

// BuiltinCapRules 返回内置规则（只读副本，供管理端展示）。
func BuiltinCapRules() []CapRule {
	src := loadBuiltin()
	out := make([]CapRule, len(src))
	copy(out, src)
	return out
}

// ValidateCapRule 校验管理员提交的覆盖规则。
func ValidateCapRule(r CapRule) error {
	if strings.TrimSpace(r.Match) == "" || len(r.Match) > 200 {
		return fmt.Errorf("match 不能为空且不超过 200 字")
	}
	if _, err := regexp.Compile("(?i)" + r.Match); err != nil {
		return fmt.Errorf("match 不是有效的正则：%v", err)
	}
	switch r.Caps.Thinking {
	case "", "none", "budget", "level", "adaptive":
	default:
		return fmt.Errorf("thinking 只能是 none、budget、level 或 adaptive")
	}
	if o := r.Caps.Off; o != "" && o != "omit" && o != "budget0" && o != "min" && !strings.HasPrefix(o, "level:") {
		return fmt.Errorf("off 只能是 omit、budget0、min 或 level:<档位>")
	}
	for k, v := range r.Caps.Budgets {
		if v < 0 || v > 1<<20 || k == "" {
			return fmt.Errorf("budgets 的预算需在 0 到 1048576 之间")
		}
	}
	return nil
}

// ResolveCaps 按模型名找规则：覆盖规则先于内置规则，同一组里先匹配到的生效。找不到返回零值（未知模型）。
func ResolveCaps(model string, overrides []CapRule) (Caps, bool) {
	m := strings.ToLower(model)
	for _, r := range overrides {
		re, err := regexp.Compile("(?i)" + r.Match)
		if err == nil && re.MatchString(m) {
			return r.Caps, true
		}
	}
	for _, r := range loadBuiltin() {
		if r.re.MatchString(m) {
			return r.Caps, true
		}
	}
	return Caps{}, false
}

func compileRule(match string) (*regexp.Regexp, error) { return regexp.Compile("(?i)" + match) }

func (r Request) caps() Caps {
	c, _ := ResolveCaps(r.Model, r.CapRules)
	return c
}

// drop 记录一个被省略的参数（附原因）。
func (r Request) drop(param, why string) {
	if r.Dropped != nil {
		*r.Dropped = append(*r.Dropped, param+"："+why)
	}
}

// DroppedParams 试着构造一次带 temperature、top_p 与思考档位的请求（不发送），返回这个模型会被省略的参数，供“测试渠道”展示。
func DroppedParams(r Request) []string {
	temp, topP := 1.0, 0.9
	var dropped []string
	r.Temperature, r.TopP, r.Reasoning, r.ReasoningEffort, r.MaxTokens, r.Dropped = &temp, &topP, nil, "medium", 32000, &dropped
	switch {
	case r.Provider == ProviderAnthropic, r.Provider == ProviderVertex && isClaudeModel(r.Model):
		buildAnthropicBody(r, false)
	case r.Provider == ProviderGemini, r.Provider == ProviderVertex:
		buildVertexBody(r)
	case r.Provider == ProviderBedrock:
		buildBedrockBody(r)
	case useResponses(r):
		buildResponsesBody(r)
	default:
		buildBody(r)
	}
	return dropped
}

// thinkingPlan 是换算后的思考设置。
type thinkingPlan struct {
	Mode   string // ""（不发）| budget | level | adaptive | auto（只开启，不指定档位 / 预算）
	Budget int
	Level  string
	On     bool // 思考是否开启（用于决定采样参数）
}

// parseReasoning 取出请求里明确设置的思考档位 / 预算。
func parseReasoning(r Request) (effort string, budget int, auto bool) {
	budget = -1
	if r.Reasoning != nil {
		switch r.Reasoning.Param {
		case "reasoning_effort":
			effort, _ = r.Reasoning.Value.(string)
		case "thinking_budget":
			switch n := r.Reasoning.Value.(type) {
			case int:
				budget = n
			case int64:
				budget = int(n)
			case float64:
				budget = int(n)
			}
			if budget == 0 {
				effort = "none"
			}
		case "enable_thinking", "thinking_type":
			if b, ok := r.Reasoning.Value.(bool); ok {
				if b {
					auto = true
				} else {
					effort = "none"
				}
			}
		}
	} else {
		effort = r.ReasoningEffort
	}
	return strings.ToLower(strings.TrimSpace(effort)), budget, auto
}

func isOff(effort string) bool { return effort == "none" || effort == "off" || effort == "disabled" }

// planThinking 把“明确设置的思考档位 / 预算”按模型能力换成该模型接受的写法。
func (c Caps) planThinking(r Request) thinkingPlan {
	effort, budget, auto := parseReasoning(r)
	if effort == "" && budget < 0 && !auto {
		return thinkingPlan{} // 没设置：不发，用模型默认
	}
	mode := c.Thinking
	switch mode {
	case "none":
		r.drop("thinking", "该模型的能力表标明它不接受思考参数")
		return thinkingPlan{}
	case "":
		// 未知模型：只有明确的“预算数”才照字面发（档位名的含义因模型而异，不猜）
		if budget > 0 {
			return thinkingPlan{Mode: "budget", Budget: budget, On: true}
		}
		if auto {
			return thinkingPlan{Mode: "auto", On: true}
		}
		r.drop("thinking", "未知模型：能力表里没有它的思考写法，已省略；可在渠道配置里添加覆盖规则")
		return thinkingPlan{}
	}
	if auto && effort == "" && budget < 0 {
		return thinkingPlan{Mode: "auto", On: true}
	}
	if isOff(effort) {
		switch {
		case c.Off == "omit":
			return thinkingPlan{}
		case c.Off == "budget0":
			return thinkingPlan{Mode: "budget", Budget: 0}
		case c.Off == "min":
			return thinkingPlan{Mode: "budget", Budget: c.MinBudget, On: true}
		case strings.HasPrefix(c.Off, "level:"):
			return thinkingPlan{Mode: mode, Level: strings.TrimPrefix(c.Off, "level:"), On: true}
		}
		effort = "minimal" // 不能关闭：用最低档
	}
	switch mode {
	case "budget":
		if budget < 0 {
			b, ok := c.Budgets[effort]
			if !ok {
				b = c.Budgets["high"]
				if effort != "" {
					r.drop("thinking 档位 "+effort, "能力表没有这一档，改用 high")
				}
			}
			budget = b
		}
		if c.MaxBudget > 0 && budget > c.MaxBudget {
			budget = c.MaxBudget
		}
		if budget < c.MinBudget {
			budget = c.MinBudget
		}
		return thinkingPlan{Mode: "budget", Budget: budget, On: budget > 0}
	default: // level / adaptive
		if effort == "" { // 只给了预算：按大小换成档位
			switch {
			case budget <= 2048:
				effort = "low"
			case budget <= 12288:
				effort = "medium"
			default:
				effort = "high"
			}
		}
		lv, ok := c.Levels[effort]
		if !ok {
			lv = c.Levels["high"]
			r.drop("thinking 档位 "+effort, "能力表没有这一档，改用 high")
		}
		return thinkingPlan{Mode: mode, Level: lv, On: true}
	}
}

// allowTemperature / allowTopP：该模型此刻是否接受这些采样参数；不接受时记录被省略。
func (c Caps) allowSampling(r Request, thinking bool) (temp, topP bool) {
	temp, topP = r.Temperature != nil, r.TopP != nil
	if temp && ((c.Temperature != nil && !*c.Temperature) || (thinking && c.ThinkingDropsSampling)) {
		temp = false
		r.drop("temperature", "该模型（或开启思考时）不接受")
	}
	if topP && ((c.TopP != nil && !*c.TopP) || (thinking && c.ThinkingDropsSampling)) {
		topP = false
		r.drop("top_p", "该模型（或开启思考时）不接受")
	}
	return
}
