package httpapi

import (
	"context"
	"math"
	"strconv"
)

// priceUSD 是预设里的参考单价：美元 / 每百万 tokens；缓存价为空表示没有数据。
type priceUSD struct {
	In         float64  `json:"input"`
	Out        float64  `json:"output"`
	CacheRead  *float64 `json:"cacheRead,omitempty"`
	CacheWrite *float64 `json:"cacheWrite,omitempty"`
}

func numOf(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, !math.IsNaN(x)
	case string:
		f, err := strconv.ParseFloat(x, 64)
		return f, err == nil
	}
	return 0, false
}

func optNum(v any, mul float64) *float64 {
	if f, ok := numOf(v); ok && f > 0 {
		r := round6(f * mul)
		return &r
	}
	return nil
}

func mkPrice(in, out float64, cr, cw *float64) *priceUSD {
	if in <= 0 && out <= 0 {
		return nil
	}
	return &priceUSD{In: round6(in), Out: round6(out), CacheRead: cr, CacheWrite: cw}
}

// liteLLMPrice：input_cost_per_token（美元 / token）→ 美元 / 百万 tokens。
func liteLLMPrice(m map[string]any) *priceUSD {
	in, _ := numOf(m["input_cost_per_token"])
	out, _ := numOf(m["output_cost_per_token"])
	return mkPrice(in*1e6, out*1e6, optNum(m["cache_read_input_token_cost"], 1e6), optNum(m["cache_creation_input_token_cost"], 1e6))
}

// modelsDevPrice：cost.input / output / cache_read / cache_write 本来就是美元 / 百万 tokens。
func modelsDevPrice(m map[string]any) *priceUSD {
	c, _ := m["cost"].(map[string]any)
	if c == nil {
		return nil
	}
	in, _ := numOf(c["input"])
	out, _ := numOf(c["output"])
	return mkPrice(in, out, optNum(c["cache_read"], 1), optNum(c["cache_write"], 1))
}

// openRouterPrice：pricing.prompt / completion 是美元 / token 的字符串。
func openRouterPrice(m map[string]any) *priceUSD {
	c, _ := m["pricing"].(map[string]any)
	if c == nil {
		return nil
	}
	in, _ := numOf(c["prompt"])
	out, _ := numOf(c["completion"])
	return mkPrice(in*1e6, out*1e6, optNum(c["input_cache_read"], 1e6), optNum(c["input_cache_write"], 1e6))
}

// presetPriceUSD：先看内置规则自带的价格，再看联网更新的覆盖层（只采用官方标价来源，见 presetPriceInfo）。
func presetPriceUSD(name string, p *modelPreset) *priceUSD {
	pu, _ := presetPriceInfo(name, p)
	return pu
}

// officialPriceSource：可作为“官方标价”参考的数据来源。LiteLLM、models.dev 按厂商官网价整理；
// OpenRouter 目录价是 OpenRouter 的售价，不算官方标价。
func officialPriceSource(src string) bool { return src == "litellm" || src == "models.dev" }

// priceSourceLabel 是给管理员看的参考来源名（不出现 OpenRouter）。
func priceSourceLabel(src string) string {
	switch src {
	case "litellm":
		return "LiteLLM"
	case "models.dev":
		return "models.dev"
	case "preset":
		return "内置预设"
	}
	return ""
}

// presetPriceInfo 返回官方参考单价（美元 / 百万 tokens）与来源（preset | litellm | models.dev）；没有则 nil。
// 旧覆盖层（没有 priceSources）的价格可能取自 OpenRouter 目录，不再采用：请在预设库重新“一键更新”。
func presetPriceInfo(name string, p *modelPreset) (*priceUSD, string) {
	if p != nil && p.PriceUSD != nil {
		return p.PriceUSD, "preset"
	}
	if e, _ := officialPriceFor(currentPriceTable(), name); e != nil { // 官方标价价格表（“更新价格表”下载的 LiteLLM / models.dev）
		pu := e.priceUSD
		return &pu, e.Src
	}
	if ov := currentPresetOverlay(); ov != nil {
		k := presetKey(normalizeModelName(name))
		if pr, ok := ov.Prices[k]; ok && officialPriceSource(ov.PriceSources[k]) {
			return &pr, ov.PriceSources[k]
		}
	}
	return nil, ""
}

// priceSuggestion：把参考单价（美元）按 usdRate 换成当前币种的建议单价（币种单位 / 百万 tokens）；没有数据返回 nil。
func (s *Server) priceSuggestion(ctx context.Context, name string, p *modelPreset) map[string]any {
	s.ensurePriceTable(ctx)
	pu, src := presetPriceInfo(name, p)
	if pu == nil {
		return nil
	}
	cfg := s.billingCfg(ctx)
	conv := func(v *float64) any {
		if v == nil {
			return nil
		}
		return round6(*v * cfg.UsdRate)
	}
	return map[string]any{
		"priceInputPerM": round6(pu.In * cfg.UsdRate), "priceOutputPerM": round6(pu.Out * cfg.UsdRate),
		"priceCacheReadPerM": conv(pu.CacheRead), "priceCacheWritePerM": conv(pu.CacheWrite),
		"currency": cfg.Currency, "usdRate": cfg.UsdRate, "priceUsd": pu,
		"priceSource": "官方标价", "referenceSource": priceSourceLabel(src),
	}
}

// presetMinTier：按模型名与预设类型推断最低档位（非聊天类一律 free）。
func presetMinTier(name string, p *modelPreset) string {
	if p != nil && p.kind() != "chat" {
		return "free"
	}
	var caps []string
	if p != nil {
		caps = p.Capabilities
	}
	return inferMinTier(normalizeModelName(name), caps)
}

// presetJSON：预设建议 + 价格建议（预设没匹配到、但覆盖层里有价格时也给出）。
func (s *Server) presetJSON(ctx context.Context, name string, p *modelPreset) map[string]any {
	j := p.JSON()
	if j != nil {
		j["priceSuggestion"] = s.priceSuggestion(ctx, name, p)
		j["minTier"] = presetMinTier(name, p) // 套餐档位建议：管理员可在模型编辑里改
		if p.Media != nil && p.Media.kind() == mediaKindImage {
			m := *p.Media
			m.ImageTier = effImageTier(&m, name)
			j["media"] = &m
		}
	}
	return j
}

// applyPriceSuggestion 把建议单价填进导入字段（聊天类模型；已有显式价格的不覆盖）。
func (s *Server) applyPriceSuggestion(ctx context.Context, f *modelFields, name string, p *modelPreset) {
	if p != nil && p.kind() != "chat" {
		return
	}
	sg := s.priceSuggestion(ctx, name, p)
	if sg == nil || f.PriceInputPerM != nil || f.PriceOutputPerM != nil || f.InputPrice != nil || f.OutputPrice != nil {
		return
	}
	in, out := sg["priceInputPerM"].(float64), sg["priceOutputPerM"].(float64)
	f.PriceInputPerM, f.PriceOutputPerM = &in, &out
	if v, ok := sg["priceCacheReadPerM"].(float64); ok {
		f.PriceCacheReadPerM = nullable[float64]{Set: true, Val: &v}
	}
	if v, ok := sg["priceCacheWritePerM"].(float64); ok {
		f.PriceCacheWritePerM = nullable[float64]{Set: true, Val: &v}
	}
}
