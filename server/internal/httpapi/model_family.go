package httpapi

import (
	"context"
	"regexp"
	"slices"
	"strings"
)

// 模型家族与类别：分流规则（routing_rules.go）按它们匹配模型。
//   family：openai-gpt、claude、gemini、gemma、grok、kimi、deepseek、qwen、glm、minimax、mimo、hunyuan、seed、doubao、ernie、step、llama、mistral、cohere、other
//   class ：closed（闭源）| open-cn（国产开源）| open-other（其它开源 / 开放权重）| unknown
// 判断顺序：管理员覆盖（models.family_override / class_override）> 名称规则（slug、上游名，先命中先用）> 预设库 vendor > other / unknown。
// 说明：Kimi（月之暗面）按管理员的分流矩阵单独成族，不算“国产开源”（class = open-other），默认模板对它单独写规则。
//       Qwen / 通义按管理员要求整体视为国产开源（含只提供 API 的 qwen-max 等）；需要时在模型上覆盖。

const (
	classClosed    = "closed"
	classOpenCN    = "open-cn"
	classOpenOther = "open-other"
	classUnknown   = "unknown"
)

var modelClasses = []string{classClosed, classOpenCN, classOpenOther, classUnknown}

// familyRules：顺序有意义（deepseek 蒸馏自 qwen / llama 的名字归 deepseek；gpt-oss 先于 gpt；doubao 先于 seed）。
var familyRules = []struct {
	re            *regexp.Regexp
	family, class string
}{
	{regexp.MustCompile(`deepseek`), "deepseek", classOpenCN},
	{regexp.MustCompile(`kimi|moonshot`), "kimi", classOpenOther},
	{regexp.MustCompile(`qwen|qwq|tongyi`), "qwen", classOpenCN},
	{regexp.MustCompile(`glm|zhipu|z-ai/`), "glm", classOpenCN},
	{regexp.MustCompile(`minimax|abab`), "minimax", classOpenCN},
	{regexp.MustCompile(`mimo|xiaomi`), "mimo", classOpenCN},
	{regexp.MustCompile(`hunyuan|tencent`), "hunyuan", classOpenCN},
	{regexp.MustCompile(`doubao`), "doubao", classClosed},
	{regexp.MustCompile(`bytedance|(^|[/_.-])seed([/_.:-]|$)`), "seed", classOpenCN},
	{regexp.MustCompile(`ernie|wenxin|baidu`), "ernie", classOpenCN},
	{regexp.MustCompile(`stepfun|(^|/)step-`), "step", classOpenCN},
	{regexp.MustCompile(`gpt-oss`), "openai-gpt", classOpenOther},
	{regexp.MustCompile(`claude|anthropic`), "claude", classClosed},
	{regexp.MustCompile(`gemini`), "gemini", classClosed},
	{regexp.MustCompile(`gemma`), "gemma", classOpenOther},
	{regexp.MustCompile(`grok|x-ai/|(^|/)xai`), "grok", classClosed},
	{regexp.MustCompile(`chatgpt|gpt|(^|[^a-z0-9])o[1-9]([^a-z0-9]|$)|openai/`), "openai-gpt", classClosed},
	{regexp.MustCompile(`llama`), "llama", classOpenOther},
	{regexp.MustCompile(`mistral|mixtral|codestral|magistral|devstral|ministral`), "mistral", classOpenOther},
	{regexp.MustCompile(`command-|cohere`), "cohere", classClosed},
}

// vendorFamilies：预设库 vendor（presets/*.json 的文件名）→ 家族与类别，名称规则都没命中时使用。
var vendorFamilies = map[string][2]string{
	"openai": {"openai-gpt", classClosed}, "anthropic": {"claude", classClosed}, "google": {"gemini", classClosed}, "xai": {"grok", classClosed},
	"deepseek": {"deepseek", classOpenCN}, "qwen": {"qwen", classOpenCN}, "zhipu": {"glm", classOpenCN}, "minimax": {"minimax", classOpenCN},
	"moonshot": {"kimi", classOpenOther}, "tencent": {"hunyuan", classOpenCN}, "doubao": {"doubao", classClosed}, "baidu": {"ernie", classOpenCN},
	"meta": {"llama", classOpenOther}, "mistral": {"mistral", classOpenOther},
}

var familyRe = regexp.MustCompile(`^[a-z0-9][a-z0-9_.-]{0,31}$`)

// modelFamily 按名称（依次：slug、上游名……）与预设库 vendor 判断家族与类别；presetVendor 为空时按第一个名称查预设库。
func modelFamily(presetVendor string, names ...string) (family, class string) {
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if n == "" {
			continue
		}
		for _, r := range familyRules {
			if r.re.MatchString(n) {
				return r.family, r.class
			}
		}
	}
	if presetVendor == "" {
		for _, n := range names {
			if p := matchPreset(n); p != nil {
				presetVendor = p.Vendor
				break
			}
		}
	}
	if v, ok := vendorFamilies[presetVendor]; ok {
		return v[0], v[1]
	}
	return "other", classUnknown
}

// effectiveFamily 叠加管理员覆盖。
func effectiveFamily(famOv, classOv *string, names ...string) (family, class string, overridden bool) {
	family, class = modelFamily("", names...)
	if famOv != nil && *famOv != "" {
		family, overridden = *famOv, true
	}
	if classOv != nil && *classOv != "" {
		class, overridden = *classOv, true
	}
	return
}

// validFamilyOverride / validClassOverride：PATCH 模型时校验覆盖值（空串 = 清除）。
func validFamilyOverride(v string) bool { return v == "" || familyRe.MatchString(v) }
func validClassOverride(v string) bool  { return v == "" || slices.Contains(modelClasses, v) }

// 模型选择器的厂商分组（GET /models、GET /models?kind=image 的 vendor / vendorLabel）：由模型家族映射而来。
var familyVendor = map[string][2]string{
	"claude": {"anthropic", "Anthropic"}, "openai-gpt": {"openai", "OpenAI"}, "gemini": {"google", "Google"}, "gemma": {"google", "Google"},
	"deepseek": {"deepseek", "DeepSeek"}, "kimi": {"moonshot", "Kimi / Moonshot"}, "minimax": {"minimax", "MiniMax"},
	"qwen": {"qwen", "通义千问"}, "glm": {"zhipu", "智谱"}, "grok": {"xai", "xAI"},
	"doubao": {"bytedance", "字节豆包"}, "seed": {"bytedance", "字节豆包"}, "llama": {"meta", "Meta"}, "mistral": {"mistral", "Mistral"},
}

// addPickerMeta 给模型列表项（item["id"] 是 slug）补 vendor / vendorLabel / family / featured。
func (s *Server) addPickerMeta(ctx context.Context, items []map[string]any) {
	slugs := make([]string, 0, len(items))
	byslug := map[string]map[string]any{}
	for _, it := range items {
		if id, ok := it["id"].(string); ok {
			slugs = append(slugs, id)
			byslug[id] = it
		}
	}
	for _, it := range items {
		it["vendor"], it["vendorLabel"], it["family"], it["featured"] = "other", "其它", "other", false
	}
	if len(slugs) == 0 {
		return
	}
	rows, err := s.DB.Query(ctx, `SELECT m.slug, m.family_override, m.featured, COALESCE(array_agg(r.upstream_name) FILTER (WHERE r.upstream_name IS NOT NULL), '{}')
		FROM models m LEFT JOIN model_routes r ON r.model_id = m.id WHERE m.slug = ANY($1) GROUP BY m.id`, slugs)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var slug string
		var fo *string
		var featured bool
		var ups []string
		if rows.Scan(&slug, &fo, &featured, &ups) != nil || byslug[slug] == nil {
			continue
		}
		fam, _, _ := effectiveFamily(fo, nil, append([]string{slug}, ups...)...)
		it := byslug[slug]
		it["family"], it["featured"] = fam, featured
		if v, ok := familyVendor[fam]; ok {
			it["vendor"], it["vendorLabel"] = v[0], v[1]
		}
	}
}
