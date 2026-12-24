package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// ---------- 不需要数据库 ----------

func TestParseORID(t *testing.T) {
	cases := []struct{ id, vendor, base, variants, slug string }{
		{"anthropic/claude-sonnet-5.5", "anthropic", "claude-sonnet-5.5", "", "claude-sonnet-5.5"},
		{"deepseek/deepseek-v4-flash:free", "deepseek", "deepseek-v4-flash", "free", "deepseek-v4-flash-free"},
		{"qwen/qwen3.8-max:thinking", "qwen", "qwen3.8-max", "thinking", "qwen3.8-max-thinking"},
		{"openai/gpt-5.4-mini:nitro", "openai", "gpt-5.4-mini", "nitro", "gpt-5.4-mini-nitro"},
		{"x/m:free:floor", "x", "m", "free,floor", "m-free-floor"},
		{"gpt-4o", "", "gpt-4o", "", "gpt-4o"},
		{"Google/Gemini-3.5-Flash", "Google", "Gemini-3.5-Flash", "", "gemini-3.5-flash"},
	}
	for _, c := range cases {
		o := parseORID(c.id)
		if o.Vendor != c.vendor || o.Base != c.base || strings.Join(o.Variants, ",") != c.variants || o.slug() != c.slug {
			t.Errorf("%s => %+v slug=%s", c.id, o, o.slug())
		}
		if strings.ContainsAny(o.slug(), "/:") {
			t.Errorf("slug 不应含 / 或 :：%s", o.slug())
		}
	}
	if n := orDisplayName("DeepSeek: DeepSeek V4 Flash (free)", parseORID("deepseek/deepseek-v4-flash:free")); n != "DeepSeek V4 Flash (free)" {
		t.Errorf("显示名：%s", n)
	}
	if n := orDisplayName("Qwen: Qwen3.8 Max", parseORID("qwen/qwen3.8-max:thinking")); n != "Qwen3.8 Max (thinking)" {
		t.Errorf("显示名补变体：%s", n)
	}
	if n := orDisplayName("", parseORID("a/b:nitro")); n != "b (nitro)" {
		t.Errorf("无名称：%s", n)
	}
}

func TestModelKeyMatching(t *testing.T) {
	same := [][2]string{
		{"anthropic/claude-sonnet-5.5", "claude-sonnet-5-5"},
		{"openai/gpt-5.4-mini", "gpt-5.4-mini"},
		{"google/gemini-3.5-flash", "Gemini-3_5-Flash"},
		{"x-ai/grok-4.7", "grok-4-7"},
		{"anthropic.claude-sonnet-5-5", "claude-sonnet-5.5"},
		{"openai/gpt-5.4-mini:nitro", "gpt-5.4-mini"}, // 路由变体不改变模型
	}
	for _, p := range same {
		if variantKey(p[0]) != variantKey(p[1]) {
			t.Errorf("%s 与 %s 应视为同一模型：%s / %s", p[0], p[1], variantKey(p[0]), variantKey(p[1]))
		}
	}
	if variantKey("deepseek/deepseek-v4-flash:free") == variantKey("deepseek-v4-flash") {
		t.Error(":free 是单独的模型，不应与基础模型相同")
	}
	names := []string{"openai/gpt-5.4-mini", "openai/gpt-5.4", "deepseek/deepseek-v4-flash", "deepseek/deepseek-v4-flash:free", "anthropic/claude-sonnet-5.5"}
	if got := matchUpstream([]string{variantKey("gpt-5.4-mini")}, names, nil, "gpt-5.4-mini"); got != "openai/gpt-5.4-mini" {
		t.Errorf("匹配：%s", got)
	}
	if got := matchUpstream([]string{variantKey("deepseek-v4-flash")}, names, nil, "deepseek-v4-flash"); got != "deepseek/deepseek-v4-flash" {
		t.Errorf("不应匹配到 :free：%s", got)
	}
	if got := matchUpstream([]string{variantKey("claude-sonnet-5-5")}, names, nil, "x"); got != "anthropic/claude-sonnet-5.5" {
		t.Errorf("版本点横线：%s", got)
	}
	if got := matchUpstream([]string{variantKey("nope")}, names, nil, "nope"); got != "" {
		t.Errorf("不存在的应为空：%s", got)
	}
	// 多个候选时优先已在用的名字
	if got := matchUpstream([]string{"m"}, []string{"a/m", "b/m"}, []string{"b/m"}, "m"); got != "b/m" {
		t.Errorf("优先已在用：%s", got)
	}
	// 预设匹配：带厂商前缀与版本点横线差异
	a, b := matchPreset("openai/gpt-4.1-mini"), matchPreset("gpt-4-1-mini")
	if a == nil || b == nil || a.Family != b.Family {
		t.Errorf("预设匹配应忽略前缀与点横线差异：%v %v", a, b)
	}
	if alts := versionAlts("claude-sonnet-5.5"); len(alts) != 1 || alts[0] != "claude-sonnet-5-5" {
		t.Errorf("versionAlts：%v", alts)
	}
}

func bp(v bool) *bool { return &v }

func TestORProvider(t *testing.T) {
	p := &orProvider{Sort: " Price ", Quantizations: []string{"FP8", "bf16", "fp8"}, Only: []string{"DeepSeek", " "}, DataCollection: "Deny", AllowFallbacks: bp(false)}
	if msg := p.validate("provider"); msg != "" {
		t.Fatal(msg)
	}
	if p.Sort != "price" || strings.Join(p.Quantizations, ",") != "fp8,bf16" || len(p.Only) != 1 || p.DataCollection != "deny" {
		t.Fatalf("规整：%+v", p)
	}
	for _, bad := range []*orProvider{
		{Sort: "fastest"}, {Quantizations: []string{"int3"}}, {DataCollection: "maybe"},
		{Only: []string{"A"}, Ignore: []string{"a"}}, {Order: []string{"bad;name"}},
		{MaxPrice: &orMaxPrice{Prompt: f64(-1)}},
	} {
		if bad.validate("provider") == "" {
			t.Errorf("应拒绝 %+v", bad)
		}
	}
	// 路由级覆盖渠道级（逐字段）
	ch := &orProvider{Sort: "price", Quantizations: []string{"fp8"}, DataCollection: "deny"}
	rt := &orProvider{Sort: "latency", Only: []string{"Anthropic"}}
	m := mergeProvider(ch, rt)
	if m.Sort != "latency" || m.Quantizations[0] != "fp8" || m.Only[0] != "Anthropic" || m.DataCollection != "deny" {
		t.Fatalf("合并：%+v", m)
	}
	if mergeProvider(nil, &orProvider{}) != nil || providerBody(nil) != nil {
		t.Fatal("都为空时不带 provider")
	}
	body := providerBody(m)
	if body["sort"] != "latency" || body["data_collection"] != "deny" {
		t.Fatalf("请求体字段名应与 OpenRouter 一致：%v", body)
	}
	if _, has := body["allow_fallbacks"]; has {
		t.Fatal("没设置的字段不应出现")
	}
	// 非 OpenRouter 渠道不改请求
	req := decorateRequest(gateway.Request{Model: "x"}, routeCand{UpstreamType: "newapi", Extra: chanExtra{Provider: ch}})
	if req.Headers != nil || req.ExtraBody != nil {
		t.Fatal("非 OpenRouter 渠道不应带 OpenRouter 字段")
	}
	req = decorateRequest(gateway.Request{Model: "x"}, routeCand{UpstreamType: upOpenRouter, Extra: chanExtra{XTitle: "T"}})
	if req.Headers["X-Title"] != "T" || req.Headers["HTTP-Referer"] != "" || req.ExtraBody["usage"] == nil || req.ExtraBody["provider"] != nil {
		t.Fatalf("OpenRouter 请求：%+v", req)
	}
	// 渠道附加配置校验
	if _, msg := validateChanExtra([]byte(`{"httpReferer":"ftp://x"}`), "openai"); msg == "" {
		t.Error("Referer 必须是 http(s)")
	}
	if _, msg := validateChanExtra([]byte(`{"foo":1}`), "openai"); msg == "" {
		t.Error("未知字段应拒绝")
	}
	if b, msg := validateChanExtra([]byte(`{"xTitle":"Lunaris","provider":{}}`), "openai"); msg != "" || string(b) != `{"xTitle":"Lunaris"}` {
		t.Errorf("空 provider 应去掉：%s %s", b, msg)
	}
}

func TestParseOpenRouterPricingAndBalance(t *testing.T) {
	raw, err := os.ReadFile("testdata/openrouter_models.json")
	if err != nil {
		t.Fatal(err)
	}
	cat, f := parseOpenRouterPricing(raw, 1.5, 7)
	if f != nil {
		t.Fatal(f.Msg)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 1e-6 }
	s := cat.Items["anthropic/claude-sonnet-5.5"]
	// 0.000003 美元 / token = 3 美元 / 百万；× 1.5 × 7 = 31.5
	if s == nil || !s.HasPrice || !near(s.In, 31.5) || !near(s.Out, 157.5) || !near(*s.CacheRead, 3.15) || !near(*s.CacheWrite, 39.375) {
		t.Fatalf("换算：%+v", s)
	}
	if fr := cat.Items["deepseek/deepseek-v4-flash:free"]; !fr.HasPrice || fr.In != 0 || fr.CacheRead != nil {
		t.Fatalf("免费模型：%+v", fr)
	}
	if au := cat.Items["openrouter/auto"]; au.HasPrice || au.Note == "" {
		t.Fatalf("价格不固定：%+v", au)
	}
	if _, f := parseOpenRouterPricing([]byte(`<html>`), 1, 7); f == nil {
		t.Fatal("非 JSON 应报错")
	}
	mk := func(total, used float64, src string) *balanceSnap {
		return &balanceSnap{TotalUSD: total, UsedUSD: used, BalanceUSD: total - used, Source: src}
	}
	if b := parseORCredits([]byte(`{"data":{"total_credits":100.5,"total_usage":25.75}}`), mk); b == nil || b.BalanceUSD != 74.75 || b.Source != "openrouter_credits" {
		t.Fatalf("credits：%+v", b)
	}
	if parseORCredits([]byte(`{"data":{}}`), mk) != nil {
		t.Fatal("缺字段应失败")
	}
	if b := parseORKey([]byte(`{"data":{"usage":2,"limit":10}}`), mk); b == nil || b.BalanceUSD != 8 {
		t.Fatalf("key 有额度：%+v", b)
	}
	if b := parseORKey([]byte(`{"data":{"usage":2,"limit":null}}`), mk); b == nil || b.BalanceUSD != 0 || b.Note == "" {
		t.Fatalf("key 不限额：%+v", b)
	}
}

func TestNormalizeORModelsAndFilter(t *testing.T) {
	raw, _ := os.ReadFile("testdata/openrouter_models.json")
	list, f := parseORModels(raw)
	if f != nil {
		t.Fatal(f.Msg)
	}
	var items []orListItem
	for _, m := range list {
		items = append(items, normalizeORModel(m, 1, 7))
	}
	s := items[0]
	if s.Vendor != "anthropic" || s.BaseName != "claude-sonnet-5.5" || s.Name != "Claude Sonnet 5.5" || s.Context != 1000000 || s.MaxOutput != 64000 || !s.Reasoning || !s.Params["tools"] {
		t.Fatalf("规范化：%+v", s)
	}
	if v, _ := s.Pricing["inputPerM"].(float64); math.Abs(v-21) > 1e-6 {
		t.Fatalf("价格：%v", s.Pricing)
	}
	if got := filterORItems(items, "deepseek", "", ""); len(got) != 2 {
		t.Fatalf("搜索：%d", len(got))
	}
	if got := filterORItems(items, "", "deepseek", "free"); len(got) != 1 || got[0].Variant != "free" {
		t.Fatalf("变体：%+v", got)
	}
	if got := filterORItems(items, "", "deepseek", "none"); len(got) != 1 || got[0].ID != "deepseek/deepseek-v4-flash" {
		t.Fatalf("无变体：%+v", got)
	}
	if got := filterORItems(items, "qwen max", "", "thinking"); len(got) != 1 || !got[0].Reasoning {
		t.Fatalf("多词搜索 + thinking：%+v", got)
	}
	ep, _ := os.ReadFile("testdata/openrouter_endpoints.json")
	out, f := normalizeOREndpoints(ep, 1, 7)
	if f != nil {
		t.Fatal(f.Msg)
	}
	if fmt.Sprint(out["quantizations"]) != "[bf16 fp4 fp8]" || len(out["endpoints"].([]map[string]any)) != 3 {
		t.Fatalf("端点：%v", out)
	}
}

func TestGatewayUsageCostAndExtras(t *testing.T) {
	if u := gateway.ParseUsage([]byte(`{"prompt_tokens":10,"completion_tokens":5,"cost":0.0123,"prompt_tokens_details":{"cached_tokens":2,"cache_write_tokens":3}}`)); u == nil || u.Cost == nil || *u.Cost != 0.0123 || u.CacheWrite != 3 {
		t.Fatalf("usage.cost：%+v", u)
	}
	var got atomic.Value
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		b["_title"] = r.Header.Get("X-Title")
		b["_auth"] = r.Header.Get("Authorization")
		got.Store(b)
		sseChunks(w, `{"choices":[{"delta":{"content":"x"}}]}`, `{"choices":[{"delta":{}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"cost":0.5}}`)
	}))
	defer up.Close()
	ch := make(chan gateway.Event, 8)
	go gateway.Stream(t.Context(), gateway.Request{BaseURL: up.URL, APIKey: "k", Model: "m", Headers: map[string]string{"X-Title": "T", "Authorization": "evil"},
		ExtraBody: map[string]any{"usage": map[string]any{"include": true}, "model": "hijack"}}, ch)
	var cost *float64
	for e := range ch {
		if e.Usage != nil {
			cost = e.Usage.Cost
		}
	}
	b := got.Load().(map[string]any)
	if b["model"] != "m" || b["usage"] == nil || b["_title"] != "T" || b["_auth"] != "Bearer k" {
		t.Fatalf("附加字段不应覆盖已有字段：%v", b)
	}
	if cost == nil || *cost != 0.5 {
		t.Fatal("流式最后一块的 usage.cost 应被解析")
	}
}

// ---------- 端到端：OpenRouter 渠道 ----------

type fakeOR struct {
	srv        *httptest.Server
	modelsHits atomic.Int32
	mu         sync.Mutex
	chats      []map[string]any
	headers    []http.Header
}

func newFakeOR(t *testing.T) *fakeOR {
	f := &fakeOR{}
	models, _ := os.ReadFile("testdata/openrouter_models.json")
	eps, _ := os.ReadFile("testdata/openrouter_endpoints.json")
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/chat/completions":
			var b map[string]any
			_ = json.NewDecoder(r.Body).Decode(&b)
			f.mu.Lock()
			f.chats, f.headers = append(f.chats, b), append(f.headers, r.Header.Clone())
			f.mu.Unlock()
			if b["stream"] == true {
				sseChunks(w, `{"id":"gen-1","model":"x","choices":[{"delta":{"content":"or-stream"}}]}`,
					`{"id":"gen-1","model":"x","choices":[{"delta":{}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.002,"cost_details":{"upstream_inference_cost":null}}}`)
				return
			}
			fmt.Fprint(w, `{"id":"gen-2","model":"x","choices":[{"message":{"role":"assistant","content":"or-whole"}}],"usage":{"prompt_tokens":10,"completion_tokens":2,"cost":0.003}}`)
		case r.URL.Path == "/api/v1/models":
			f.modelsHits.Add(1)
			_, _ = w.Write(models)
		case r.URL.Path == "/api/v1/models/deepseek/deepseek-v4-flash/endpoints":
			_, _ = w.Write(eps)
		case r.URL.Path == "/api/v1/credits":
			if r.Header.Get("Authorization") != "Bearer mgmt-key" {
				http.Error(w, `{"error":{"message":"Only management keys can perform this operation"}}`, 403)
				return
			}
			fmt.Fprint(w, `{"data":{"total_credits":20,"total_usage":5.5}}`)
		case r.URL.Path == "/api/v1/key":
			fmt.Fprint(w, `{"data":{"label":"k","usage":1.25,"limit":null,"is_free_tier":false}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeOR) lastChat() (map[string]any, http.Header) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.chats) == 0 {
		return nil, nil
	}
	return f.chats[len(f.chats)-1], f.headers[len(f.headers)-1]
}

func TestOpenRouterChannelEndToEnd(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	or := newFakeOR(t)
	e.call("PUT", api5+"/platform/settings/billing", e.tok, map[string]any{"usdRate": 7.2}) // 本用例的金额按 7.2 写
	base := or.srv.URL + "/api/v1"
	// 非法配置
	if c, _ := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "x", "baseUrl": base, "keys": []string{"k"}, "upstreamType": "openrouter",
		"extra": map[string]any{"provider": map[string]any{"sort": "fastest"}}}); c != 400 {
		t.Fatalf("非法 provider.sort 应 400：%d", c)
	}
	c, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "OpenRouter", "baseUrl": base, "keys": []string{"sk-or-test"}, "upstreamType": "openrouter",
		"upstreamToken": "mgmt-key", "extra": map[string]any{"xTitle": "MyApp", "httpReferer": "https://lunaris.example",
			"provider": map[string]any{"sort": "price", "quantizations": []string{"fp8", "BF16"}, "data_collection": "deny"}}})
	if c != 201 {
		t.Fatalf("建渠道：%d %s", c, b)
	}
	chOR := jsonOf[struct{ ID string }](b).ID
	list := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/channels", e.tok, nil)))
	if ex, _ := list.Data[0]["extra"].(map[string]any); list.Data[0]["upstreamType"] != "openrouter" || ex["xTitle"] != "MyApp" {
		t.Fatalf("渠道列表：%v", list.Data[0])
	}

	// 1) 流式对话：请求头、usage.include、provider（路由级覆盖渠道级）、usage.cost 记为上游实际花费
	redeemAmount(t, e.env, e.tok, e.tok, map[string]any{"amount": 50})
	mid := e.model(t, "sonnet", chOR, map[string]any{"priceInputPerM": 1, "priceOutputPerM": 1})
	e.routes(t, mid, map[string]any{"channelId": chOR, "upstreamName": "anthropic/claude-sonnet-5.5", "provider": map[string]any{"sort": "latency", "only": []string{"Anthropic"}}})
	if c, b := e.send("sonnet", nil); c != 200 || !strings.Contains(b, "or-stream") {
		t.Fatalf("对话：%d %s", c, b)
	}
	body, h := or.lastChat()
	prov, _ := body["provider"].(map[string]any)
	usage, _ := body["usage"].(map[string]any)
	if body["model"] != "anthropic/claude-sonnet-5.5" || usage["include"] != true || prov["sort"] != "latency" || fmt.Sprint(prov["only"]) != "[Anthropic]" ||
		fmt.Sprint(prov["quantizations"]) != "[fp8 bf16]" || prov["data_collection"] != "deny" {
		t.Fatalf("请求体：%v", body)
	}
	if h.Get("X-Title") != "MyApp" || h.Get("HTTP-Referer") != "https://lunaris.example" || h.Get("Authorization") != "Bearer sk-or-test" {
		t.Fatalf("请求头：%v", h)
	}
	type rec struct {
		up           *int64
		match        string
		cost, trueUp int64
		channel      string
	}
	lastRec := func() rec {
		var r rec
		_ = e.s.DB.QueryRow(ctx, `SELECT upstream_cost_micro, upstream_match, cost_micro, true_up_micro, COALESCE(channel_id::text,'') FROM usage_records ORDER BY id DESC LIMIT 1`).
			Scan(&r.up, &r.match, &r.cost, &r.trueUp, &r.channel)
		return r
	}
	r := lastRec()
	// 0.002 美元 × 7.2（默认汇率）= 0.0144 元 = 14400 微单位
	if r.up == nil || *r.up != 14400 || r.match != "exact" || r.channel != chOR || r.trueUp != 0 {
		t.Fatalf("流式实际花费：%+v %v", r, r.up)
	}

	// 2) 非流式模型同样记录（0.003 × 7.2 = 21600）
	mid2 := e.model(t, "sonnet-ns", chOR, map[string]any{"priceInputPerM": 1, "priceOutputPerM": 1, "supportsStreaming": false})
	e.routes(t, mid2, map[string]any{"channelId": chOR, "upstreamName": "anthropic/claude-sonnet-5.5"})
	if c, b := e.send("sonnet-ns", nil); c != 200 || !strings.Contains(b, "or-whole") {
		t.Fatalf("非流式：%d %s", c, b)
	}
	if r := lastRec(); r.up == nil || *r.up != 21600 || r.match != "exact" {
		t.Fatalf("非流式实际花费：%+v", r)
	}
	if body, _ := or.lastChat(); body["stream"] != false {
		t.Fatalf("应为非流式：%v", body)
	}

	// 3) costBasis=upstream：按实际花费 × markup 补正
	if c, b := e.call("PUT", api5+"/platform/settings/billing", e.tok, map[string]any{"costBasis": "upstream", "usdRate": 7.2}); c != 204 {
		t.Fatalf("billing：%d %s", c, b)
	}
	e.send("sonnet", nil)
	if r := lastRec(); r.up == nil || *r.up != 14400 || r.cost != 14400 || r.trueUp == 0 {
		t.Fatalf("补正：%+v", r)
	}
	_, _ = e.call("PUT", api5+"/platform/settings/billing", e.tok, map[string]any{"costBasis": "list", "usdRate": 7.2})

	// 4) 其它上游不带 OpenRouter 字段
	plain := okUp(t, "plain")
	chP := e.channel(t, "plain", plain.srv.URL)
	e.model(t, "plainm", chP, nil)
	e.send("plainm", nil)
	if pb := plain.last(); pb["usage"] != nil || pb["provider"] != nil {
		t.Fatalf("普通上游不应带 usage / provider：%v", pb)
	}

	// 5) 价格预览与应用（同一模型目录，单位换算 × usdRate 7.2）
	pv := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/pricing/preview", e.tok, nil)))
	if len(pv.Data) == 0 {
		t.Fatal("预览为空")
	}
	upP, _ := pv.Data[0]["upstream"].(map[string]any)
	if pv.Data[0]["upstreamName"] != "anthropic/claude-sonnet-5.5" || math.Abs(upP["inputPerM"].(float64)-21.6) > 1e-6 || math.Abs(upP["cacheWritePerM"].(float64)-27) > 1e-6 {
		t.Fatalf("预览：%v", pv.Data[0])
	}
	if c, b := e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/pricing/preview?group=g1", e.tok, nil); c != 400 {
		t.Fatalf("OpenRouter 不支持分组：%d %s", c, b)
	}
	ap := jsonOf[applyResult](mustBody(e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/pricing/apply", e.tok, map[string]any{"mode": "overwrite", "applyToSellPrice": true})))
	if ap.Updated != 2 {
		t.Fatalf("应用：%+v", ap)
	}
	var in, out float64
	_ = e.s.DB.QueryRow(ctx, `SELECT price_input_per_m::float8, price_output_per_m::float8 FROM models WHERE slug='sonnet'`).Scan(&in, &out)
	if math.Abs(in-21.6) > 1e-6 || math.Abs(out-108) > 1e-6 {
		t.Fatalf("应用后价格：%v %v", in, out)
	}

	// 6) 余额：管理密钥读 /credits；去掉管理密钥后用 Key 读 /key（不限额时给出说明）
	bal := jsonOf[balanceSnap](mustBody(e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/balance", e.tok, nil)))
	if bal.Source != "openrouter_credits" || bal.BalanceUSD != 14.5 || math.Abs(bal.Balance-14.5*7.2) > 1e-6 {
		t.Fatalf("余额：%+v", bal)
	}
	e.call("PATCH", api5+"/platform/channels/"+chOR, e.tok, map[string]any{"upstreamToken": ""})
	bal = jsonOf[balanceSnap](mustBody(e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/balance", e.tok, nil)))
	if bal.Source != "openrouter_key" || bal.UsedUSD != 1.25 || bal.Note == "" {
		t.Fatalf("Key 余额：%+v", bal)
	}

	// 7) 浏览模型：搜索、厂商、变体、分页、已导入标记、缓存
	type listResp struct {
		Data     []orListItem
		Total    int
		Cached   bool
		Vendors  []map[string]any
		Variants []map[string]any
	}
	hits0 := or.modelsHits.Load()
	lr := jsonOf[listResp](mustBody(e.call("GET", api5+"/platform/channels/"+chOR+"/openrouter/models?pageSize=2&page=2", e.tok, nil)))
	if lr.Total != 7 || len(lr.Data) != 2 || len(lr.Vendors) != 6 {
		t.Fatalf("分页：%+v", lr)
	}
	lr = jsonOf[listResp](mustBody(e.call("GET", api5+"/platform/channels/"+chOR+"/openrouter/models?q=sonnet", e.tok, nil)))
	if lr.Total != 1 || !lr.Data[0].Imported || lr.Data[0].ImportedAs == "" || !lr.Cached || or.modelsHits.Load() != hits0+1 {
		t.Fatalf("搜索 / 已导入 / 缓存：%+v hits=%d", lr, or.modelsHits.Load()-hits0)
	}
	lr = jsonOf[listResp](mustBody(e.call("GET", api5+"/platform/channels/"+chOR+"/openrouter/models?vendor=deepseek&variant=free", e.tok, nil)))
	if lr.Total != 1 || lr.Data[0].Slug != "deepseek-v4-flash-free" {
		t.Fatalf("变体筛选：%+v", lr)
	}
	e.call("GET", api5+"/platform/channels/"+chOR+"/openrouter/models?refresh=1", e.tok, nil)
	if or.modelsHits.Load() != hits0+2 {
		t.Fatalf("refresh=1 应重新拉取：%d", or.modelsHits.Load()-hits0)
	}
	ep := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/channels/"+chOR+"/openrouter/models/deepseek/deepseek-v4-flash/endpoints", e.tok, nil)))
	if fmt.Sprint(ep["quantizations"]) != "[bf16 fp4 fp8]" || len(ep["endpoints"].([]any)) != 3 {
		t.Fatalf("端点：%v", ep)
	}
	if c, _ := e.call("GET", api5+"/platform/channels/"+chP+"/openrouter/models", e.tok, nil); c != 400 {
		t.Fatalf("非 OpenRouter 渠道应 400：%d", c)
	}

	// 8) 导入：slug 去前缀、变体写成后缀、保证唯一；upstreamName 保留完整 id；同时套用用途与 provider；价格取自目录
	e.model(t, "kimi-k3.1", chP, nil) // 占用 slug
	if c, _ := e.call("POST", api5+"/platform/channels/"+chOR+"/import-models", e.tok, []any{map[string]any{"upstreamName": "x/y", "provider": map[string]any{"sort": "nope"}}}); c != 400 {
		t.Fatalf("非法 provider 应 400：%d", c)
	}
	imp := jsonOf[struct {
		Created []map[string]any
		Skipped []map[string]any
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chOR+"/import-models", e.tok, []any{
		map[string]any{"upstreamName": "deepseek/deepseek-v4-flash:free", "purposes": []string{"chat", "auxiliary"}, "provider": map[string]any{"ignore": []string{"Chutes"}, "quantizations": []string{"fp8"}}},
		map[string]any{"upstreamName": "deepseek/deepseek-v4-flash"},
		map[string]any{"upstreamName": "qwen/qwen3.8-max:thinking"},
		map[string]any{"upstreamName": "moonshotai/kimi-k3.1"},
	})))
	slugs := map[string]map[string]any{}
	for _, x := range imp.Created {
		slugs[x["upstreamName"].(string)] = x
	}
	if len(imp.Created) != 4 || slugs["deepseek/deepseek-v4-flash:free"]["slug"] != "deepseek-v4-flash-free" || slugs["deepseek/deepseek-v4-flash"]["slug"] != "deepseek-v4-flash" ||
		slugs["qwen/qwen3.8-max:thinking"]["slug"] != "qwen3.8-max-thinking" || slugs["moonshotai/kimi-k3.1"]["slug"] != "kimi-k3.1-2" {
		t.Fatalf("导入 slug：%+v %+v", imp.Created, imp.Skipped)
	}
	if slugs["deepseek/deepseek-v4-flash:free"]["displayName"] != "DeepSeek V4 Flash (free)" {
		t.Fatalf("显示名：%v", slugs["deepseek/deepseek-v4-flash:free"])
	}
	var purposes []string
	var extra []byte
	var up string
	_ = e.s.DB.QueryRow(ctx, `SELECT r.purposes, r.extra, r.upstream_name FROM model_routes r JOIN models m ON m.id=r.model_id WHERE m.slug='deepseek-v4-flash-free'`).Scan(&purposes, &extra, &up)
	if strings.Join(purposes, ",") != "chat,auxiliary" || !strings.Contains(strings.ReplaceAll(string(extra), " ", ""), `"ignore":["Chutes"]`) || up != "deepseek/deepseek-v4-flash:free" {
		t.Fatalf("导入的路由：%v %s %s", purposes, extra, up)
	}
	// 不带入 OpenRouter 目录价：单价留空（0）、先不启用、标“需定价”；目录价存为该渠道的参考成本价
	exec := func(q string) {
		if _, err := e.s.DB.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
		e.s.bill.mu.Lock()
		e.s.bill.at = time.Time{} // 清掉 5 秒缓存
		e.s.bill.mu.Unlock()
	}
	var en bool
	_ = e.s.DB.QueryRow(ctx, `SELECT price_input_per_m::float8, enabled FROM models WHERE slug='deepseek-v4-flash'`).Scan(&in, &en)
	if in != 0 || en || slugs["deepseek/deepseek-v4-flash"]["needsPricing"] != true {
		t.Fatalf("导入价格应留空且不启用：%v %v %v", in, en, slugs["deepseek/deepseek-v4-flash"])
	}
	// 计费关闭：没有单价也直接启用，不提示定价
	exec(`INSERT INTO settings (key,value) VALUES ('billing','{"disabled":true}') ON CONFLICT (key) DO UPDATE SET value=settings.value||'{"disabled":true}'`)
	off := jsonOf[struct{ Created []map[string]any }](mustBody(e.call("POST", api5+"/platform/channels/"+chOR+"/import-models", e.tok, []any{map[string]any{"upstreamName": "free/no-price"}})))
	if len(off.Created) != 1 || off.Created[0]["enabled"] != true || off.Created[0]["needsPricing"] != nil {
		t.Fatalf("计费关闭时导入应直接启用：%v", off)
	}
	exec(`UPDATE settings SET value=value||'{"disabled":false}' WHERE key='billing'`)
	var costIn float64
	_ = e.s.DB.QueryRow(ctx, `SELECT input_per_m::float8 FROM channel_cost_prices WHERE channel_id=$1 AND upstream_name='deepseek/deepseek-v4-flash'`, chOR).Scan(&costIn)
	if math.Abs(costIn-1.44) > 1e-6 {
		t.Fatalf("目录价应存为参考成本价：%v", costIn)
	}

	// 9) 开放 API 透传：不把 OpenRouter 的花费透传给 API 用户，但仍记为上游实际花费
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "cli"}))).Key
	if key == "" {
		t.Fatal("没有拿到 API Key")
	}
	{
		c, raw := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "sonnet-ns", "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
		if c != 200 || strings.Contains(string(raw), "cost") || !strings.Contains(string(raw), `"model":"sonnet-ns"`) {
			t.Fatalf("/v1 非流式：%d %s", c, raw)
		}
		if r := lastRec(); r.up == nil || *r.up != 21600 {
			t.Fatalf("/v1 实际花费：%+v", r)
		}
		c, raw = e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "sonnet", "stream": true, "messages": []any{map[string]any{"role": "user", "content": "hi"}}})
		if c != 200 || strings.Contains(string(raw), "cost") || !strings.Contains(string(raw), "or-stream") {
			t.Fatalf("/v1 流式：%d %s", c, raw)
		}
		if body, h := or.lastChat(); body["usage"] != nil || h.Get("X-Title") != "MyApp" || body["provider"] == nil {
			t.Fatalf("/v1 请求：%v", body)
		}
	}

	// 10) 普通用户无权访问
	user := extUser(t, e.env, e.tok, "u@x.com")
	if c, _ := e.call("GET", api5+"/platform/channels/"+chOR+"/openrouter/models", user, nil); c != 403 {
		t.Fatalf("普通用户应 403：%d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/routing_purpose", user, map[string]any{"enabled": false}); c != 403 {
		t.Fatalf("普通用户改设置应 403：%d", c)
	}
}
