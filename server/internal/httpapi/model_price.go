package httpapi

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"
)

// 模型单价字段（币种单位 / 每百万 tokens）；旧字段 inputPrice / outputPrice（积分 / 千 tokens）仍然接受，按 creditValue 换算。

func priceOK(name string, v *float64) string {
	if v != nil && (math.IsNaN(*v) || *v < 0 || *v > 1e9) {
		return name + " 需在 0 到 1000000000 之间"
	}
	return ""
}

// addExpr 往 SET 里加一个带 $n 占位符的表达式。
func (st *setter) addExpr(expr string, v any) {
	st.args = append(st.args, v)
	st.sets = append(st.sets, fmt.Sprintf(expr, len(st.args)))
}

func (f *modelFields) buildPrices(st *setter, cv float64) string {
	for _, e := range []string{
		priceOK("priceInputPerM", f.PriceInputPerM), priceOK("priceOutputPerM", f.PriceOutputPerM), priceOK("pricePerCall", f.PricePerCall),
		priceOK("priceCacheReadPerM", f.PriceCacheReadPerM.Val), priceOK("priceCacheWritePerM", f.PriceCacheWritePerM.Val),
	} {
		if e != "" {
			return e
		}
	}
	if (f.InputPrice != nil && (*f.InputPrice < 0 || math.IsNaN(*f.InputPrice))) || (f.OutputPrice != nil && (*f.OutputPrice < 0 || math.IsNaN(*f.OutputPrice))) {
		return "价格不能为负"
	}
	switch {
	case f.PriceInputPerM != nil:
		st.add("price_input_per_m", round6(*f.PriceInputPerM), "")
	case f.InputPrice != nil:
		st.add("price_input_per_m", round6(*f.InputPrice*1000*cv), "")
		// 听写 / 朗读的旧“积分 / 次”价格放在 inputPrice 里：按次计价的模型同步换成 price_per_call
		if f.PricePerCall == nil {
			st.addExpr("price_per_call=CASE WHEN capabilities && ARRAY['transcription','tts']::text[] THEN $%d::numeric ELSE price_per_call END", round6(*f.InputPrice*cv))
		}
	}
	switch {
	case f.PriceOutputPerM != nil:
		st.add("price_output_per_m", round6(*f.PriceOutputPerM), "")
	case f.OutputPrice != nil:
		st.add("price_output_per_m", round6(*f.OutputPrice*1000*cv), "")
	}
	for _, c := range []struct {
		col string
		n   nullable[float64]
	}{{"price_cache_read_per_m", f.PriceCacheReadPerM}, {"price_cache_write_per_m", f.PriceCacheWritePerM}} {
		if !c.n.Set {
			continue
		}
		if c.n.Val == nil {
			st.null(c.col)
		} else {
			st.add(c.col, round6(*c.n.Val), "")
		}
	}
	if f.PricePerCall != nil {
		st.add("price_per_call", round6(*f.PricePerCall), "")
	}
	return ""
}

// priceJSON 是管理端 / 渠道列表里模型的价格字段：新的金额口径 + 旧字段（由金额派生，一个版本后移除）。
func priceJSON(p modelPrice, perCall float64, caps []string, cv float64) map[string]any {
	out := map[string]any{
		"priceInputPerM": p.In, "priceOutputPerM": p.Out, "priceCacheReadPerM": nz(p.CacheRead), "priceCacheWritePerM": nz(p.CacheWrite),
		"pricePerCall": perCall,
	}
	if cv <= 0 {
		cv = 0.01
	}
	legacyIn := p.In / (1000 * cv)
	if slices.Contains(caps, "transcription") || slices.Contains(caps, "tts") {
		legacyIn = perCall / cv
	}
	// unpriced：未定价（单价全 0 → 用户使用不扣费）。只给管理端作警告标记，不改变计费行为。图片 / 视频看 media.unitPrice，这里不判断。
	switch {
	case slices.Contains(caps, "transcription") || slices.Contains(caps, "tts"):
		out["unpriced"] = perCall <= 0
	case slices.ContainsFunc(caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) }):
		out["unpriced"] = false
	default:
		out["unpriced"] = p.free()
	}
	out["inputPrice"] = math.Round(legacyIn*10000) / 10000
	out["outputPrice"] = math.Round(p.Out/(1000*cv)*10000) / 10000
	return out
}

// rawOrNil 把库里的 jsonb 原样输出；为空时给 def。
func rawOrNil(b []byte, def any) any {
	if len(b) == 0 {
		return def
	}
	return json.RawMessage(b)
}
