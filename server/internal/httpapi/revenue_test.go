package httpapi

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// list 口径：扣费 = 模型配置单价 × tokens；上游实际花费（New API 日志）照常回填，且不改金额、不改余额。
func TestListBillingUsesConfiguredPrice(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7, "usdRateMode": "fixed"})
	fake := &fakeLogAPI{tokenOK: true}
	up := httptest.NewServer(fake)
	defer up.Close()
	chID := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "lux", "baseUrl": up.URL + "/v1", "keys": []string{"sk-up"}, "upstreamType": "newapi"}))).ID
	e.call("POST", api5+"/platform/models", admin, map[string]any{"slug": "cm", "channelId": chID, "upstreamName": "up-cm", "priceInputPerM": 2, "priceOutputPerM": 8})
	user := extUser(t, e, admin, "b@x.com")
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil))).ID
	redeemAmount(t, e, admin, user, map[string]any{"amount": 5})
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user, map[string]any{"name": "cli"}))).Key
	if c, b := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "cm", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}); c != 200 {
		t.Fatalf("/v1: %d %s", c, b)
	}
	// 100 输入 × 2 + 20 输出 × 8 = 360 微单位（与配置单价完全一致）
	var cost, charged int64
	_ = e.s.DB.QueryRow(ctx, `SELECT cost_micro, charged_micro FROM usage_records WHERE user_id=$1`, uid).Scan(&cost, &charged)
	if cost != costMicro(usageCounts{In: 100, Out: 20}, modelPrice{In: 2, Out: 8}) || cost != 360 || charged != 360 || e.s.balanceMicro(ctx, uid) != 5_000_000-360 {
		t.Fatalf("list 口径扣费: cost=%d charged=%d bal=%d", cost, charged, e.s.balanceMicro(ctx, uid))
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = created_at - interval '1 minute'`)
	fake.addLog(tokLog(1, "one-1", 0.5, time.Now().Add(-time.Minute).Unix()))
	if n := e.s.runCostSyncs(ctx); n != 1 {
		t.Fatalf("应同步 1 个渠道: %d", n)
	}
	var upc *int64
	_ = e.s.DB.QueryRow(ctx, `SELECT cost_micro, charged_micro, upstream_cost_micro FROM usage_records WHERE user_id=$1`, uid).Scan(&cost, &charged, &upc)
	if cost != 360 || charged != 360 || upc == nil || *upc != 252 || e.s.balanceMicro(ctx, uid) != 5_000_000-360 { // 18 额度 ÷ 500000 × 7 × 1e6
		t.Fatalf("回填实际花费后金额与余额不应变化: cost=%d upc=%v bal=%d", cost, upc, e.s.balanceMicro(ctx, uid))
	}
}

// ---------- 官方价格表与按官方价覆盖 ----------

const fakeLiteLLMPrices = `{
 "sample_spec": {"input_cost_per_token": 1},
 "gpt-x": {"litellm_provider": "openai", "mode": "chat", "input_cost_per_token": 0.000001, "output_cost_per_token": 0.000004, "cache_read_input_token_cost": 0.0000001},
 "gpt-x-2025-01-01": {"litellm_provider": "openai", "mode": "chat", "input_cost_per_token": 0.000009, "output_cost_per_token": 0.000009},
 "claude-y-20250101": {"litellm_provider": "anthropic", "mode": "chat", "input_cost_per_token": 0.000003, "output_cost_per_token": 0.000015},
 "openrouter/moonshotai/kimi-only": {"litellm_provider": "openrouter", "mode": "chat", "input_cost_per_token": 0.000001, "output_cost_per_token": 0.000002},
 "bedrock/claude-z": {"litellm_provider": "bedrock", "mode": "chat", "input_cost_per_token": 0.000001, "output_cost_per_token": 0.000002},
 "dall-e-3": {"litellm_provider": "openai", "mode": "image_generation", "output_cost_per_image": 0.04}
}`

const fakeModelsDevPrices = `{
 "zhipuai": {"models": {"glm-z": {"cost": {"input": 0.5, "output": 2}, "modalities": {"input": ["text"], "output": ["text"]}}}},
 "openrouter": {"models": {"kimi-only": {"cost": {"input": 1, "output": 2}, "modalities": {"input": ["text"], "output": ["text"]}}}}
}`

type fakePriceSrc struct {
	mu   sync.Mutex
	fx   string // /fx 返回的 JSON
	fail bool
}

func (f *fakePriceSrc) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		http.Error(w, "down", 500)
		return
	}
	switch r.URL.Path {
	case "/litellm.json":
		_, _ = w.Write([]byte(fakeLiteLLMPrices))
	case "/models.json":
		_, _ = w.Write([]byte(fakeModelsDevPrices))
	case "/fx":
		_, _ = w.Write([]byte(f.fx))
	default:
		http.NotFound(w, r)
	}
}

func usePriceFakes(t *testing.T) *fakePriceSrc {
	f := &fakePriceSrc{fx: `{"result":"success","rates":{"CNY":7.1,"USD":1}}`}
	srv := httptest.NewServer(f)
	oldP, oldF := priceTableSources, fxSources
	priceTableSources = []struct{ Name, URL string }{{"litellm", srv.URL + "/litellm.json"}, {"models.dev", srv.URL + "/models.json"}}
	fxSources = []struct{ Name, URL string }{{"open.er-api.com", srv.URL + "/fx"}}
	t.Cleanup(func() {
		priceTableSources, fxSources = oldP, oldF
		srv.Close()
		invalidatePriceTable()
		priceTablePtr.Store(nil)
	})
	return f
}

func TestPriceTableParsing(t *testing.T) {
	m, err := parseLiteLLMPrices([]byte(fakeLiteLLMPrices))
	if err != nil {
		t.Fatal(err)
	}
	if e := m["gpt-x"]; e.ID != "gpt-x" || !near(e.In, 1) || !near(e.Out, 4) || e.CacheRead == nil || !near(*e.CacheRead, 0.1) {
		t.Fatalf("gpt-x 应取无日期的厂商条目: %+v", e)
	}
	if e := m["claude-y"]; e.ID != "claude-y-20250101" { // 去掉日期后缀的别名
		t.Fatalf("日期别名: %+v", e)
	}
	for _, k := range []string{"kimi-only", "claude-z", "dall-e-3"} {
		if _, ok := m[k]; ok {
			t.Fatalf("%s 不应进入官方价格表（OpenRouter / 转售 / 非聊天）", k)
		}
	}
	d, err := parseModelsDevPrices([]byte(fakeModelsDevPrices))
	if err != nil || d["glm-z"].ID != "glm-z" {
		t.Fatalf("models.dev: %v %+v", err, d)
	}
	if _, ok := d["kimi-only"]; ok {
		t.Fatal("models.dev 的 openrouter provider 不应采用")
	}
	if ks := priceKeys("openai/GPT-5.5-2025-08-07"); !strings.Contains(strings.Join(ks, ","), "gpt-5-5") {
		t.Fatalf("候选键: %v", ks)
	}
}

func TestOfficialPriceOverride(t *testing.T) {
	e, ch, admin := m5Setup(t)
	ctx := context.Background()
	usePriceFakes(t)
	if c, b := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7, "usdRateMode": "fixed"}); c != 204 {
		t.Fatalf("billing: %d %s", c, b)
	}
	mk := func(slug, up string, extra map[string]any) string {
		body := map[string]any{"slug": slug, "channelId": ch, "upstreamName": up}
		for k, v := range extra {
			body[k] = v
		}
		c, b := e.call("POST", api5+"/platform/models", admin, body)
		if c != 201 {
			t.Fatalf("建模型 %s: %d %s", slug, c, b)
		}
		return jsonOf[struct{ ID string }](b).ID
	}
	mk("gpt-x", "openai/gpt-x", nil)                                                              // 未定价 → fill 补上
	mk("claude-y", "claude-y", map[string]any{"priceInputPerM": 1, "priceOutputPerM": 2})         // 已有价 → fill 不动，overwrite 覆盖
	mk("my-glm", "zhipu/glm-z", nil)                                                              // 按路由上游名匹配 models.dev
	mk("kimi-only", "moonshotai/kimi-only", map[string]any{"priceInputPerM": 3, "priceOutputPerM": 3}) // 只有 OpenRouter 有价 → 需手填
	mk("img", "dall-e-3", map[string]any{"capabilities": []string{"image_gen"}, "media": map[string]any{"adapter": "openai_images", "sizes": []string{"1024x1024"}, "maxImages": 1}})
	user := extUser(t, e, admin, "u@x.com")

	// 价格表还没下载：全部列为需手填
	type ovResp struct {
		DryRun     bool
		UsdRate    float64
		PriceTable map[string]any
		Data       []officialRow
		Missing    []missingRow
		Summary    map[string]float64
	}
	pv := jsonOf[ovResp](mustBody(e.call("POST", api5+"/platform/models/prices/official", admin, map[string]any{})))
	if !pv.DryRun || len(pv.Data) != 0 || len(pv.Missing) < 4 {
		t.Fatalf("无价格表时: %+v", pv)
	}
	// 更新价格表
	c, b := e.call("POST", api5+"/platform/models/prices/table/refresh", admin, nil)
	if c != 200 || jsonOf[map[string]any](b)["count"].(float64) < 3 || !strings.Contains(string(b), "官方标价（价格表更新于") {
		t.Fatalf("更新价格表: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/platform/models/prices/table/refresh", user, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	// dryRun（缺省）：预览不写库
	raw := mustBody(e.call("POST", api5+"/platform/models/prices/official", admin, map[string]any{"mode": "fill"}))
	if strings.Contains(strings.ToLower(string(raw)), "openrouter") {
		t.Fatalf("价格来源不应出现 OpenRouter: %s", raw)
	}
	pv = jsonOf[ovResp](raw)
	row := func(slug string) *officialRow {
		for i := range pv.Data {
			if pv.Data[i].Slug == slug {
				return &pv.Data[i]
			}
		}
		return nil
	}
	miss := func(slug string) *missingRow {
		for i := range pv.Missing {
			if pv.Missing[i].Slug == slug {
				return &pv.Missing[i]
			}
		}
		return nil
	}
	g := row("gpt-x")
	if g == nil || g.Action != "update" || !near(g.Official.InputPerM, 7) || !near(g.Official.OutputPerM, 28) || g.Official.CacheReadPerM == nil || !near(*g.Official.CacheReadPerM, 0.7) ||
		!g.Unpriced || g.PriceSource != "官方标价" || g.RefSource != "LiteLLM" {
		t.Fatalf("gpt-x 预览: %+v", g)
	}
	if cy := row("claude-y"); cy == nil || cy.Action != "unchanged" || !near(cy.Official.InputPerM, 21) || cy.Diff["inputPct"].(float64) != 20 {
		t.Fatalf("claude-y fill 不应改已有价: %+v", cy)
	}
	if gl := row("my-glm"); gl == nil || !near(gl.Official.InputPerM, 3.5) || gl.RefSource != "models.dev" || gl.MatchedName != "zhipu/glm-z" {
		t.Fatalf("glm 按上游名匹配 models.dev: %+v", gl)
	}
	if k := miss("kimi-only"); k == nil || !strings.Contains(k.Reason, "手动填写") {
		t.Fatalf("只有 OpenRouter 有价的模型应列为需手填: %+v", pv.Missing)
	}
	if im := miss("img"); im == nil || im.Kind != "image" {
		t.Fatalf("图片模型应列为需手填: %+v", pv.Missing)
	}
	price := func(slug string) (float64, float64) {
		var in, out float64
		_ = e.s.DB.QueryRow(ctx, `SELECT price_input_per_m::float8, price_output_per_m::float8 FROM models WHERE slug=$1`, slug).Scan(&in, &out)
		return in, out
	}
	if in, _ := price("gpt-x"); in != 0 {
		t.Fatalf("dryRun 不应写库: %v", in)
	}
	// fill：只补空
	r := jsonOf[ovResp](mustBody(e.call("POST", api5+"/platform/models/prices/official", admin, map[string]any{"mode": "fill", "dryRun": false})))
	if r.DryRun || r.Summary["update"] != 2 {
		t.Fatalf("fill: %+v", r.Summary)
	}
	if in, out := price("gpt-x"); !near(in, 7) || !near(out, 28) {
		t.Fatalf("fill 后 gpt-x: %v %v", in, out)
	}
	if in, _ := price("claude-y"); in != 1 {
		t.Fatalf("fill 不应覆盖已有价: %v", in)
	}
	// overwrite：覆盖为官方价；只指定一个模型
	e.call("POST", api5+"/platform/models/prices/official", admin, map[string]any{"mode": "overwrite", "dryRun": false, "models": []string{"claude-y"}})
	if in, out := price("claude-y"); !near(in, 21) || !near(out, 105) {
		t.Fatalf("overwrite 后 claude-y: %v %v", in, out)
	}
	if in, _ := price("kimi-only"); in != 3 {
		t.Fatalf("没有官方价的模型不应被改: %v", in)
	}
	if c, _ := e.call("POST", api5+"/platform/models/prices/official", admin, map[string]any{"mode": "x"}); c != 400 {
		t.Fatalf("非法 mode 应 400: %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/models/prices/official", user, map[string]any{}); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	// 实时汇率：auto 模式取到 7.1 后，覆盖预览按 7.1 换算
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7, "usdRateMode": "auto"})
	fx := jsonOf[map[string]any](mustBody(e.call("POST", api5+"/platform/billing/fx/refresh", admin, nil)))
	if fx["effectiveRate"] != 7.1 || fx["effectiveSource"] != "auto" || fx["ok"] != true || fx["source"] != "open.er-api.com" || fx["fixedRate"] != 7.0 {
		t.Fatalf("实时汇率: %v", fx)
	}
	pv = jsonOf[ovResp](mustBody(e.call("POST", api5+"/platform/models/prices/official", admin, map[string]any{"mode": "overwrite"})))
	if g := row("gpt-x"); pv.UsdRate != 7.1 || g == nil || !near(g.Official.InputPerM, 7.1) || g.Action != "update" {
		t.Fatalf("按新汇率换算: %v %+v", pv.UsdRate, g)
	}
	// 扣费单价不随汇率变化（只在点覆盖时生效）
	if in, _ := price("gpt-x"); !near(in, 7) {
		t.Fatalf("汇率变化不应改已有单价: %v", in)
	}
}

func TestFxRateFallback(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	f := usePriceFakes(t)
	if _, err := parseFxCNY([]byte(`{"rates":{"CNY":12}}`)); err == nil {
		t.Fatal("超出 5~9 的汇率应拒绝")
	}
	if r, err := parseFxCNY([]byte(`{"amount":1,"base":"USD","rates":{"CNY":7.05}}`)); err != nil || r != 7.05 {
		t.Fatalf("frankfurter 格式: %v %v", r, err)
	}
	// 默认 auto；没有取过汇率时用配置的固定值（默认 7）
	if cfg := e.s.billingCfg(ctx); cfg.UsdRateMode != "auto" || cfg.UsdRate != 7 {
		t.Fatalf("默认汇率: %+v", cfg)
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRateMode": "x"}); c != 400 {
		t.Fatalf("非法 usdRateMode 应 400: %d", c)
	}
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 6.9})
	f.mu.Lock()
	f.fx = `{"result":"success","rates":{"CNY":12.5}}` // 异常值
	f.mu.Unlock()
	fx := jsonOf[map[string]any](mustBody(e.call("POST", api5+"/platform/billing/fx/refresh", admin, nil)))
	if fx["effectiveRate"] != 6.9 || fx["ok"] != false || fx["effectiveSource"] != "fixed" || !strings.Contains(fx["error"].(string), "异常") {
		t.Fatalf("异常值应回退到配置的固定值: %v", fx)
	}
	f.mu.Lock()
	f.fx = `{"result":"success","rates":{"CNY":7.2}}`
	f.mu.Unlock()
	e.call("POST", api5+"/platform/billing/fx/refresh", admin, nil)
	if r := e.s.billingCfg(ctx).UsdRate; r != 7.2 {
		t.Fatalf("取到正常值后生效: %v", r)
	}
	f.mu.Lock()
	f.fail = true
	f.mu.Unlock()
	fx = jsonOf[map[string]any](mustBody(e.call("POST", api5+"/platform/billing/fx/refresh", admin, nil)))
	if fx["effectiveRate"] != 6.9 || fx["rate"] != 7.2 { // 取不到 → 回退到固定值；上次成功值仅展示
		t.Fatalf("取不到应回退到固定值: %v", fx)
	}
	// 保存币种等其它设置不会把 auto 模式重置；切到 fixed 后只用固定值
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 6.8})
	if e.s.billingCfg(ctx).UsdRateMode != "auto" {
		t.Fatal("不带 usdRateMode 时应沿用 auto")
	}
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 6.8, "usdRateMode": "fixed"})
	if fx := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/billing/fx", admin, nil))); fx["mode"] != "fixed" || fx["effectiveRate"] != 6.8 {
		t.Fatalf("fixed: %v", fx)
	}
	// 定时：fixed 模式不取
	if e.s.runFxIfDue(ctx) {
		t.Fatal("fixed 模式不应自动取汇率")
	}
	user := extUser(t, e, admin, "u@x.com")
	if c, _ := e.call("GET", api5+"/platform/billing/fx", user, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
}

// 渠道“同步上游价格”默认不覆盖展示价，只存参考成本价；applyToSellPrice=true 才覆盖。
func TestUpstreamSyncKeepsSellPrice(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7, "usdRateMode": "fixed"})
	up := httptest.NewServer(&fakeNewAPI{dashboard: true})
	defer up.Close()
	chID := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "newapi", "baseUrl": up.URL + "/v1", "keys": []string{"sk-up"},
		"upstreamType": "newapi", "syncSettings": map[string]any{"group": "Anthropic-Claude-1", "mode": "overwrite"}}))).ID
	e.call("POST", api5+"/platform/models", admin, map[string]any{"slug": "opus", "channelId": chID, "upstreamName": "claude-opus-5-5", "priceInputPerM": 35, "priceOutputPerM": 175})
	price := func() float64 {
		var v float64
		_ = e.s.DB.QueryRow(ctx, `SELECT price_input_per_m::float8 FROM models WHERE slug='opus'`).Scan(&v)
		return v
	}
	cost := func() (float64, float64, string) {
		var in, out float64
		var src string
		_ = e.s.DB.QueryRow(ctx, `SELECT input_per_m::float8, output_per_m::float8, source FROM channel_cost_prices WHERE channel_id=$1 AND upstream_name='claude-opus-5-5'`, chID).Scan(&in, &out, &src)
		return in, out, src
	}
	pv := jsonOf[struct {
		Data             []map[string]any
		ApplyToSellPrice bool
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview", admin, nil)))
	if pv.ApplyToSellPrice || pv.Data[0]["currentCost"] != nil || pv.Data[0]["costChanged"] != true {
		t.Fatalf("预览: %+v", pv)
	}
	res := jsonOf[applyResult](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite"})))
	if res.Updated != 0 || res.CostSaved != 1 || res.ApplyToSellPrice || price() != 35 {
		t.Fatalf("默认不覆盖展示价: %+v %v", res, price())
	}
	if in, out, src := cost(); !near(in, 30.8) || !near(out, 154) || src != "newapi" {
		t.Fatalf("参考成本价: %v %v %s", in, out, src)
	}
	pv2 := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview", admin, nil)))
	if cc, _ := pv2.Data[0]["currentCost"].(map[string]any); cc == nil || !near(cc["inputPerM"].(float64), 30.8) || pv2.Data[0]["costChanged"] != false {
		t.Fatalf("预览应显示已存的成本价: %v", pv2.Data[0])
	}
	// 自动同步（默认设置）同样不覆盖
	e.call("PATCH", api5+"/platform/channels/"+chID, admin, map[string]any{"syncSettings": map[string]any{"autoHours": 6}})
	if n := e.s.runDueSyncs(ctx); n != 1 || price() != 35 {
		t.Fatalf("自动同步不应覆盖展示价: %d %v", n, price())
	}
	// 显式 applyToSellPrice=true 才覆盖
	res = jsonOf[applyResult](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite", "applyToSellPrice": true})))
	if res.Updated != 1 || !near(price(), 30.8) {
		t.Fatalf("applyToSellPrice=true: %+v %v", res, price())
	}
	// 渠道设置回显
	for _, x := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/channels", admin, nil))).Data {
		if x["id"] == chID && x["syncSettings"].(map[string]any)["applyToSellPrice"] != false {
			t.Fatalf("同步设置应回显 applyToSellPrice=false: %v", x["syncSettings"])
		}
	}
	// 路由整体替换后成本价仍在（按 渠道 + 上游名 存）
	mid := modelIDOf(t, e, admin, "opus")
	e.call("PUT", api5+"/platform/models/"+mid+"/routes", admin, []map[string]any{{"channelId": chID, "upstreamName": "claude-opus-5-5"}})
	if in, _, _ := cost(); !near(in, 30.8) {
		t.Fatalf("改路由后成本价应保留: %v", in)
	}
}

// ---------- 兑换码批次的实收 ----------

func TestBatchPaidAmount(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	user := extUser(t, e, admin, "u@x.com")
	mkb := func(body map[string]any) (int, map[string]any) {
		c, b := e.call("POST", api5+"/platform/redeem-batches", admin, body)
		return c, jsonOf[map[string]any](b)
	}
	c, b1 := mkb(map[string]any{"name": "5 元卡", "kind": "credits", "faceAmount": 100, "paidAmount": 5, "count": 1})
	if c != 201 || b1["faceAmount"] != 100.0 || b1["paidAmount"] != 5.0 {
		t.Fatalf("建批次: %d %v", c, b1)
	}
	_, b2 := mkb(map[string]any{"name": "老卡", "kind": "credits", "amount": 50, "count": 1})
	if b2["paidAmount"] != nil {
		t.Fatalf("没填实收应为 null: %v", b2)
	}
	if c, _ := mkb(map[string]any{"name": "x", "kind": "credits", "amount": 1, "paidAmount": -1, "count": 1}); c != 400 {
		t.Fatalf("负实收应 400: %d", c)
	}
	plan := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/plans", admin, map[string]any{"name": "P1"}))).ID
	if c, bp := mkb(map[string]any{"name": "月卡", "kind": "plan", "planId": plan, "planDays": 30, "paidAmount": 30, "count": 1}); c != 201 || bp["paidAmount"] != 30.0 {
		t.Fatalf("套餐码可选实收: %d %v", c, bp)
	}
	list := func() map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, x := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/redeem-batches", admin, nil))).Data {
			out[x["name"].(string)] = x
		}
		return out
	}
	l := list()
	if x := l["5 元卡"]; x["paidRatio"] != 0.05 || x["paidSet"] != true || x["faceAmount"] != 100.0 {
		t.Fatalf("5 元卡: %v", x)
	}
	if x := l["老卡"]; x["paidRatio"] != 1.0 || x["paidSet"] != false || x["effectivePaidAmount"] != 50.0 {
		t.Fatalf("老批次缺省按面值: %v", x)
	}
	if x := l["月卡"]; x["paidAmount"] != 30.0 || x["paidRatio"] != nil {
		t.Fatalf("月卡: %v", x)
	}
	// 事后编辑实收；null 恢复缺省
	id2 := b2["id"].(string)
	if c, b := e.call("PATCH", api5+"/platform/redeem-batches/"+id2, admin, map[string]any{"paidAmount": 2.5}); c != 200 || jsonOf[map[string]any](b)["paidRatio"] != 0.05 {
		t.Fatalf("编辑实收: %d %s", c, b)
	}
	if c, b := e.call("PATCH", api5+"/platform/redeem-batches/"+id2, admin, map[string]any{"paidAmount": nil}); c != 200 || jsonOf[map[string]any](b)["paidRatio"] != 1.0 {
		t.Fatalf("清除实收: %d %s", c, b)
	}
	if c, _ := e.call("PATCH", api5+"/platform/redeem-batches/"+id2, admin, map[string]any{"paidAmount": -3}); c != 400 {
		t.Fatalf("负数应 400: %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/platform/redeem-batches/00000000-0000-0000-0000-000000000000", admin, map[string]any{"paidAmount": 1}); c != 404 {
		t.Fatalf("不存在应 404: %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/platform/redeem-batches/"+id2, user, map[string]any{"paidAmount": 1}); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	// 兑换后余额流水记下来源批次；余额仍是面值（官方额度口径）
	code := b1["codes"].([]any)[0].(string)
	if c, b := e.call("POST", api5+"/redeem", user, map[string]string{"code": code}); c != 200 || jsonOf[map[string]any](b)["balanceAmount"] != 100.0 {
		t.Fatalf("兑换: %d %s", c, b)
	}
	var batch string
	_ = e.s.DB.QueryRow(ctx, `SELECT batch_id::text FROM credit_ledger WHERE reason='redeem' ORDER BY id DESC LIMIT 1`).Scan(&batch)
	if batch != b1["id"] {
		t.Fatalf("流水应记来源批次: %s", batch)
	}
}

// ---------- 收益 ----------

func TestRevenue(t *testing.T) {
	e, chA, admin := m5Setup(t)
	ctx := context.Background()
	db := e.s.DB
	u1 := extUser(t, e, admin, "u1@x.com")
	u2 := extUser(t, e, admin, "u2@x.com")
	id1 := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", u1, nil))).ID
	id2 := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", u2, nil))).ID
	chB := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "B", "baseUrl": "http://127.0.0.1:1", "keys": []string{"k"}}))).ID
	// 匹配率的分母只算支持读取实际花费的渠道（§77）：把本用例的渠道都设为 New API 类型
	if _, err := e.s.DB.Exec(ctx, `UPDATE channels SET upstream_type='newapi'`); err != nil {
		t.Fatal(err)
	}

	type sum struct {
		ConsumedAmount, UpstreamCostAmount, UnmatchedEstimateAmount, TotalCostAmount, GrossMarginAmount, RevenueAmount, ProfitAmount float64
		MatchedGrossMarginAmount, ProfitMatchedOnlyAmount                                                                           float64
		MatchedRequests, UnmatchedRequests, Requests                                                                                int
		MatchRate                                                                                                                   *float64
		Ratio                                                                                                                       map[string]any
		Recharge, Issued, Liability                                                                                                 map[string]float64
	}
	get := func() sum {
		c, b := e.call("GET", api5+"/platform/revenue/summary", admin, nil)
		if c != 200 {
			t.Fatalf("summary: %d %s", c, b)
		}
		return jsonOf[sum](b)
	}
	// 边界：没有任何充值与用量 → 比例按 1 并标注，匹配率为空
	s0 := get()
	if s0.Ratio["ratio"] != 1.0 || s0.Ratio["isDefault"] != true || !strings.Contains(s0.Ratio["note"].(string), "按 1") || s0.MatchRate != nil || s0.ConsumedAmount != 0 {
		t.Fatalf("无充值: %+v", s0)
	}

	// 两个 credits 批次：100 面值实收 5；100 面值未填实收（按面值）
	mk := func(name string, extra map[string]any) (string, string) {
		body := map[string]any{"name": name, "kind": "credits", "amount": 100, "count": 1}
		for k, v := range extra {
			body[k] = v
		}
		x := jsonOf[struct {
			ID    string
			Codes []string
		}](mustBody(e.call("POST", api5+"/platform/redeem-batches", admin, body)))
		return x.ID, x.Codes[0]
	}
	_, c1 := mk("b1", map[string]any{"paidAmount": 5})
	bid2, c2 := mk("b2", nil)
	e.call("POST", api5+"/redeem", u1, map[string]string{"code": c1})
	e.call("POST", api5+"/redeem", u2, map[string]string{"code": c2})

	// 用量（直接构造）：A 渠道 2 条已匹配；B 渠道 1 条未匹配（有参考成本价）；1 条 0 元；1 条在统计区间外
	ins := func(uid, model, ch, upModel string, in, out int, cost int64, upc any, ago time.Duration) {
		if _, err := db.Exec(ctx, `INSERT INTO usage_records (org_id,user_id,model_slug,input_tokens,output_tokens,cost_micro,status,channel_id,upstream_model,upstream_cost_micro,created_at)
			VALUES (gen_random_uuid(),$1,$2,$3,$4,$5,'done',$6,$7,$8, now() - $9::interval)`, uid, model, in, out, cost, ch, upModel, upc, ago.String()); err != nil {
			t.Fatal(err)
		}
	}
	ins(id1, "m1", chA, "up", 0, 0, 1_000_000, 100_000, time.Minute)
	ins(id1, "m1", chA, "up", 0, 0, 2_000_000, 300_000, time.Minute)
	ins(id2, "m2", chB, "UP-M2", 1000, 1000, 500_000, nil, time.Minute)
	ins(id2, "m2", chB, "UP-M2", 0, 0, 0, nil, time.Minute)
	ins(id1, "m1", chA, "up", 0, 0, 9_000_000, 1, 40*24*time.Hour)
	if _, err := db.Exec(ctx, `INSERT INTO channel_cost_prices (channel_id, upstream_name, input_per_m, output_per_m) VALUES ($1,'up-m2',10,30)`, chB); err != nil {
		t.Fatal(err)
	}

	s1 := get()
	// 消耗 3.5；真实成本 0.4；未匹配 1 条，估算 1000×10 + 1000×30 = 0.04；匹配率 2/3；比例 (5+100)/200 = 0.525
	if !near(s1.ConsumedAmount, 3.5) || !near(s1.UpstreamCostAmount, 0.4) || s1.UnmatchedRequests != 1 || !near(s1.UnmatchedEstimateAmount, 0.04) ||
		s1.MatchedRequests != 2 || s1.MatchRate == nil || *s1.MatchRate != 0.6667 || s1.Requests != 4 {
		t.Fatalf("消耗 / 成本 / 匹配: %+v", s1)
	}
	if !near(s1.TotalCostAmount, 0.44) || !near(s1.GrossMarginAmount, 3.06) || !near(s1.MatchedGrossMarginAmount, 2.6) {
		t.Fatalf("毛差: %+v", s1)
	}
	if s1.Ratio["ratio"] != 0.525 || s1.Ratio["isDefault"] != false || !near(s1.RevenueAmount, 1.8375) || !near(s1.ProfitAmount, 1.3975) {
		t.Fatalf("收入 / 利润: %+v", s1)
	}
	if !near(s1.Recharge["paidAmount"], 105) || !near(s1.Recharge["creditsFaceAmount"], 200) || !near(s1.Issued["redeemAmount"], 200) ||
		!near(s1.Liability["unusedBalanceAmount"], 200) || !near(s1.Liability["unusedBalancePaidAmount"], 105) {
		t.Fatalf("充值 / 发放 / 负债: %+v %+v %+v", s1.Recharge, s1.Issued, s1.Liability)
	}
	// 编辑 b2 的实收为 5 → 比例 0.05，收入 0.175，利润 0.175 − 0.44
	e.call("PATCH", api5+"/platform/redeem-batches/"+bid2, admin, map[string]any{"paidAmount": 5})
	s2 := get()
	if s2.Ratio["ratio"] != 0.05 || !near(s2.RevenueAmount, 0.175) || !near(s2.ProfitAmount, 0.175-0.44) || !near(s2.ProfitMatchedOnlyAmount, 0.15-0.4) || !near(s2.Recharge["paidAmount"], 10) {
		t.Fatalf("编辑实收后: %+v", s2)
	}

	// 趋势：按天补齐，今天的点有数据
	today := time.Now().In(cnZone).Format("2006-01-02")
	from := time.Now().In(cnZone).AddDate(0, 0, -2).Format("2006-01-02")
	ser := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/revenue/series?from="+from+"&to="+today, admin, nil)))
	if len(ser.Data) != 3 || ser.Data[2]["period"] != today || !near(ser.Data[2]["consumedAmount"].(float64), 3.5) || ser.Data[0]["consumedAmount"] != 0.0 {
		t.Fatalf("趋势: %v", ser.Data)
	}
	mon := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/revenue/series?granularity=month&from="+time.Now().In(cnZone).AddDate(0, -2, 0).Format("2006-01-02")+"&to="+today, admin, nil)))
	if len(mon.Data) < 3 || !near(mon.Data[len(mon.Data)-1]["consumedAmount"].(float64), 3.5) {
		t.Fatalf("按月: %v", mon.Data)
	}

	// 分组
	bd := func(by string) []map[string]any {
		c, b := e.call("GET", api5+"/platform/revenue/breakdown?groupBy="+by, admin, nil)
		if c != 200 {
			t.Fatalf("breakdown %s: %d %s", by, c, b)
		}
		return jsonOf[struct{ Data []map[string]any }](b).Data
	}
	ch := bd("channel")
	if len(ch) != 2 || ch[0]["key"] != chA || !near(ch[0]["consumedAmount"].(float64), 3) || !near(ch[0]["upstreamCostAmount"].(float64), 0.4) || ch[0]["matchRate"] != 1.0 ||
		ch[1]["key"] != chB || ch[1]["label"] != "B" || ch[1]["matchRate"] != 0.0 || !near(ch[1]["unmatchedEstimateAmount"].(float64), 0.04) || ch[0]["share"] != 0.8571 {
		t.Fatalf("按渠道: %v", ch)
	}
	if m := bd("model"); len(m) != 2 || m[0]["key"] != "m1" || m[1]["key"] != "m2" || !near(m[1]["consumedAmount"].(float64), 0.5) {
		t.Fatalf("按模型: %v", m)
	}
	if u := bd("user"); u[0]["label"] != "u1@x.com" {
		t.Fatalf("按用户: %v", u)
	}
	if p := bd("plan"); len(p) != 1 || p[0]["label"] != "无套餐" {
		t.Fatalf("按套餐: %v", p)
	}
	if l := bd("line"); l[0]["label"] != "自动" {
		t.Fatalf("按线路: %v", l)
	}
	// 参数与权限
	for _, q := range []string{"/summary?from=2026-13-01", "/series?granularity=week", "/breakdown?groupBy=x", "/summary?from=2026-02-01&to=2026-01-01", "/breakdown?limit=0"} {
		if c, _ := e.call("GET", api5+"/platform/revenue"+q, admin, nil); c != 400 {
			t.Fatalf("%s 应 400: %d", q, c)
		}
	}
	for _, p := range []string{"/summary", "/series", "/breakdown"} {
		if c, _ := e.call("GET", api5+"/platform/revenue"+p, u1, nil); c != 403 {
			t.Fatalf("%s 普通用户应 403: %d", p, c)
		}
	}
	_ = math.Abs
}

// 模型列表的“未定价”标记：只是警告，不改变计费行为。
func TestUnpricedFlag(t *testing.T) {
	e, ch, admin := m5Setup(t)
	e.call("POST", api5+"/platform/models", admin, map[string]any{"slug": "priced", "channelId": ch, "upstreamName": "p", "priceInputPerM": 1, "priceOutputPerM": 1})
	for _, m := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models", admin, nil))).Data {
		want := m["slug"] != "priced"
		if m["unpriced"] != want {
			t.Fatalf("%v unpriced=%v", m["slug"], m["unpriced"])
		}
	}
}
