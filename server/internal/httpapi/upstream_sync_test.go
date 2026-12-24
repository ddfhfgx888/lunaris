package httpapi

import (
	"context"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
)

func near(a, b float64) bool { return math.Abs(a-b) < 1e-6 }

func fixture(t *testing.T) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/newapi_pricing.json")
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// 用 New API 的 /api/pricing 响应样例验证解析与换算。
func TestParseNewAPIPricing(t *testing.T) {
	cat, f := parseNewAPIPricing(fixture(t), "Anthropic-Claude-1", 1, 7)
	if f != nil {
		t.Fatal(f.Msg)
	}
	// claude-opus-5-5：model_ratio 2、completion_ratio 5、cache_ratio 0.05、cache_creation_5m_ratio 1.25，分组倍率 1.1
	// 输入 = 2×2×1.1 = 4.4 美元 → ×7 = 30.8；输出 ×5；缓存读 ×0.05；缓存写 ×1.25
	c := cat.Items["claude-opus-5-5"]
	if c == nil || !c.HasPrice || !near(c.In, 30.8) || !near(c.Out, 154) || c.CacheRead == nil || !near(*c.CacheRead, 1.54) || c.CacheWrite == nil || !near(*c.CacheWrite, 38.5) {
		t.Fatalf("claude: %+v", c)
	}
	// 不在所选分组内
	if g := cat.Items["gpt-4o"]; g == nil || g.HasPrice || !strings.Contains(g.Note, "不在所选分组") {
		t.Fatalf("gpt-4o 应标注不在分组内: %+v", g)
	}
	// 聊天模型按次计价：跳过
	if p := cat.Items["synthetic-chat-per-call"]; p == nil || p.HasPrice || p.Note != "上游按次计价，不适用" {
		t.Fatalf("聊天按次计价应跳过: %+v", p)
	}
	if cat.Groups["Anthropic-Claude-1"] != 1.1 {
		t.Fatalf("分组倍率: %v", cat.Groups)
	}

	// markup 与另一个分组：gpt-6-sol 同时有 cache_creation_ratio（缓存写）
	cat, _ = parseNewAPIPricing(fixture(t), "Azure-Gpt-2", 1.5, 7)
	s := cat.Items["gpt-6-sol"] // model_ratio 1, 分组 0.1 → 输入 = 1×2×0.1×1.5 = 0.3 美元 → 2.1
	if s == nil || !s.HasPrice || !near(s.In, 2.1) || !near(s.Out, 10.5) || s.CacheRead == nil || !near(*s.CacheRead, 0.21) || s.CacheWrite == nil || !near(*s.CacheWrite, 2.625) {
		t.Fatalf("gpt-6-sol: %+v", s)
	}
	// 按次计价的图片：model_price × 分组倍率 × markup × usdRate
	cat, _ = parseNewAPIPricing(fixture(t), "Gpt-Image-1", 1, 7)
	img := cat.Items["gpt-image-2-c"] // 0.12 × 0.07353 × 7
	if img == nil || img.Kind != "image" || !img.HasPrice || !near(img.Unit, 0.061765) {
		t.Fatalf("图片按次: %+v", img)
	}
	// 视频按次计价：不适用
	cat, _ = parseNewAPIPricing(fixture(t), "", 1, 7)
	if v := cat.Items["grok-imagine-video-1.5-preview"]; v == nil || v.HasPrice || v.Kind != "other" {
		t.Fatalf("视频按次: %+v", v)
	}
	// 不指定分组：倍率 1
	if g := cat.Items["gpt-4o"]; !near(g.In, 17.5) || !near(g.Out, 70) || g.CacheRead == nil || !near(*g.CacheRead, 8.75) || g.CacheWrite != nil {
		t.Fatalf("基础价: %+v", g)
	}
	if _, f := parseNewAPIPricing(fixture(t), "不存在", 1, 7); f == nil || f.Code != "sync.invalid_group" {
		t.Fatalf("不存在的分组应报错")
	}
	if _, f := parseNewAPIPricing([]byte(`{"x":1}`), "", 1, 7); f == nil {
		t.Fatalf("格式不对应报错")
	}
}

func TestParseOneAPIOptions(t *testing.T) {
	body := `{"success":true,"data":[{"key":"ModelRatio","value":"{\"gpt-4o\":1.25,\"free\":0}"},{"key":"CompletionRatio","value":"{\"gpt-4o\":4}"},{"key":"GroupRatio","value":"{\"default\":1,\"vip\":0.5}"},{"key":"Other","value":"x"}]}`
	cat, f := parseOneAPIOptions([]byte(body), "vip", 1, 7)
	if f != nil {
		t.Fatal(f.Msg)
	}
	if g := cat.Items["gpt-4o"]; !near(g.In, 8.75) || !near(g.Out, 35) || !g.HasPrice {
		t.Fatalf("one api: %+v", g)
	}
	if cat.Items["free"].HasPrice {
		t.Fatal("比例为 0 不应有价格")
	}
	if _, f := parseOneAPIOptions([]byte(`{"data":[]}`), "", 1, 7); f == nil {
		t.Fatal("没有 ModelRatio 应报错")
	}
}

type fakeNewAPI struct {
	mu        sync.Mutex
	dashboard bool // dashboard 接口是否可用
	userSelf  bool
	oneAPI    bool
	headers   http.Header // 最近一次管理接口收到的头
	hits      map[string]int
}

func (f *fakeNewAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hits == nil {
		f.hits = map[string]int{}
	}
	f.hits[r.URL.Path]++
	switch {
	case r.URL.Path == "/api/pricing":
		w.Header().Set("Content-Type", "application/json")
		b, _ := os.ReadFile("testdata/newapi_pricing.json")
		_, _ = w.Write(b)
	case r.URL.Path == "/api/option/":
		f.headers = r.Header.Clone()
		if r.Header.Get("Authorization") != "Bearer admin-tok" {
			http.Error(w, "no", 401)
			return
		}
		writeJSON(w, 200, map[string]any{"success": true, "data": []any{
			map[string]any{"key": "ModelRatio", "value": `{"gpt-4o":1.25}`}, map[string]any{"key": "CompletionRatio", "value": `{"gpt-4o":4}`},
			map[string]any{"key": "GroupRatio", "value": `{"default":1}`}}})
	case r.URL.Path == "/v1/dashboard/billing/subscription":
		if !f.dashboard || r.Header.Get("Authorization") != "Bearer sk-up" {
			http.Error(w, "no", 401)
			return
		}
		writeJSON(w, 200, map[string]any{"hard_limit_usd": 100.0, "system_hard_limit_usd": 100.0})
	case r.URL.Path == "/v1/dashboard/billing/usage":
		if r.URL.Query().Get("start_date") == "" || r.URL.Query().Get("end_date") == "" {
			http.Error(w, "dates", 400)
			return
		}
		writeJSON(w, 200, map[string]any{"total_usage": 2500.0})
	case r.URL.Path == "/api/user/self":
		f.headers = r.Header.Clone()
		if !f.userSelf || r.Header.Get("Authorization") != "Bearer admin-tok" {
			http.Error(w, "no", 401)
			return
		}
		writeJSON(w, 200, map[string]any{"success": true, "data": map[string]any{"quota": 1500000, "used_quota": 500000}})
	default:
		http.NotFound(w, r)
	}
}

func TestUpstreamSync(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	user := extUser(t, e, admin, "b@x.com")
	if c, b := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7}); c != 204 {
		t.Fatalf("billing: %d %s", c, b)
	}
	fake := &fakeNewAPI{dashboard: true}
	up := httptest.NewServer(fake)
	defer up.Close()

	c, b := e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "newapi", "baseUrl": up.URL + "/v1", "keys": []string{"sk-up"},
		"upstreamType": "newapi", "upstreamToken": "admin-tok", "upstreamUserId": "42", "syncSettings": map[string]any{"group": "Anthropic-Claude-1", "mode": "fill", "markup": 1}})
	if c != 201 {
		t.Fatalf("建渠道: %d %s", c, b)
	}
	chID := jsonOf[struct{ ID string }](b).ID
	if c, _ := e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "x", "baseUrl": up.URL, "keys": []string{"k"}, "upstreamType": "foo"}); c != 400 {
		t.Fatalf("上游类型非法应 400，得到 %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/platform/channels/"+chID, admin, map[string]any{"syncSettings": map[string]any{"markup": 0}}); c != 400 {
		t.Fatalf("markup 非法应 400，得到 %d", c)
	}

	// 令牌永不回显
	cb := mustBody(e.call("GET", api5+"/platform/channels", admin, nil))
	if strings.Contains(string(cb), "admin-tok") || strings.Contains(string(cb), "upstreamToken") {
		t.Fatalf("管理令牌不应回显: %s", cb)
	}
	var ch map[string]any
	for _, x := range jsonOf[struct{ Data []map[string]any }](cb).Data {
		if x["id"] == chID {
			ch = x
		}
	}
	if ch["upstreamType"] != "newapi" || ch["hasUpstreamToken"] != true || ch["upstreamUserId"] != "42" || ch["syncSettings"].(map[string]any)["group"] != "Anthropic-Claude-1" {
		t.Fatalf("渠道字段: %v", ch)
	}

	// 本渠道的模型：聊天（有旧价）、聊天（价格为空）、图片、上游没有的
	mk := func(slug, upstream string, extra map[string]any) string {
		body := map[string]any{"slug": slug, "channelId": chID, "upstreamName": upstream}
		for k, v := range extra {
			body[k] = v
		}
		c, b := e.call("POST", api5+"/platform/models", admin, body)
		if c != 201 {
			t.Fatalf("建模型 %s: %d %s", slug, c, b)
		}
		return jsonOf[struct{ ID string }](b).ID
	}
	opus := mk("opus", "claude-opus-5-5", map[string]any{"priceInputPerM": 1, "priceOutputPerM": 0})
	mk("g6", "gpt-6-sol", nil)
	mk("ghost", "no-such-model", nil)
	mk("gpt4o", "gpt-4o", nil)
	imgMedia := map[string]any{"adapter": "openai_images", "sizes": []string{"1024x1024"}, "maxImages": 2, "unitPrice": 0.5}
	mk("img", "gpt-image-2-c", map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia})

	// 预览（分组 Anthropic-Claude-1 来自同步设置；参数覆盖成 Gpt-Image-1 看图片）
	pv := jsonOf[struct {
		Data   []map[string]any
		Groups []map[string]any
		Group  string
		Markup float64
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview", admin, nil)))
	row := func(model string) map[string]any {
		for _, r := range pv.Data {
			if r["model"] == model {
				return r
			}
		}
		t.Fatalf("预览里没有 %s: %v", model, pv.Data)
		return nil
	}
	if pv.Group != "Anthropic-Claude-1" || pv.Markup != 1 || len(pv.Groups) < 10 {
		t.Fatalf("预览参数/分组列表: %v %v %d", pv.Group, pv.Markup, len(pv.Groups))
	}
	o := row("opus")
	if o["changed"] != true || !near(o["upstream"].(map[string]any)["inputPerM"].(float64), 30.8) || o["current"].(map[string]any)["inputPerM"] != 1.0 {
		t.Fatalf("opus: %v", o)
	}
	if g := row("ghost"); g["changed"] != false || g["note"] != "上游没有这个模型" || g["upstream"] != nil {
		t.Fatalf("ghost: %v", g)
	}
	if g := row("gpt4o"); g["changed"] != false || !strings.Contains(g["note"].(string), "不在所选分组") {
		t.Fatalf("gpt4o: %v", g)
	}
	if g := row("img"); g["note"] == nil || !strings.Contains(g["note"].(string), "不在所选分组") {
		t.Fatalf("img 不在 Anthropic 分组内: %v", g)
	}

	// 应用 fill：只补空价格——输入价已有（保持 1），输出价、缓存读写补上
	res := jsonOf[struct {
		Updated, Skipped int
		Details          []map[string]any
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "fill", "applyToSellPrice": true})))
	if res.Updated != 1 {
		t.Fatalf("fill 应只更新 opus: %+v", res)
	}
	mrow := func() map[string]any {
		for _, m := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models", admin, nil))).Data {
			if m["id"] == opus {
				return m
			}
		}
		return nil
	}
	m := mrow()
	if m["priceInputPerM"] != 1.0 || !near(m["priceOutputPerM"].(float64), 154) || !near(m["priceCacheReadPerM"].(float64), 1.54) || !near(m["priceCacheWritePerM"].(float64), 38.5) {
		t.Fatalf("fill 后: %v", m)
	}
	// 应用 overwrite：覆盖输入价
	res = jsonOf[struct {
		Updated, Skipped int
		Details          []map[string]any
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite", "applyToSellPrice": true, "models": []string{"claude-opus-5-5"}})))
	if res.Updated != 1 || !near(mrow()["priceInputPerM"].(float64), 30.8) {
		t.Fatalf("overwrite: %+v %v", res, mrow())
	}
	// 再预览：opus 已无变化
	pv.Data = nil
	pv = jsonOf[struct {
		Data   []map[string]any
		Groups []map[string]any
		Group  string
		Markup float64
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview", admin, nil)))
	if row("opus")["changed"] != false {
		t.Fatalf("应用后不应再有变化: %v", row("opus"))
	}

	// 图片：换分组后按次价格同步（单价 0.061765），overwrite 写进 media.unitPrice
	e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "fill", "applyToSellPrice": true, "group": "Gpt-Image-1"})
	var unit float64
	_ = e.s.DB.QueryRow(ctx, `SELECT (media->>'unitPrice')::float8 FROM models WHERE slug='img'`).Scan(&unit)
	if unit != 0.5 {
		t.Fatalf("fill 不应覆盖已有图片单价: %v", unit)
	}
	e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite", "applyToSellPrice": true, "group": "Gpt-Image-1", "models": []string{"gpt-image-2-c"}})
	_ = e.s.DB.QueryRow(ctx, `SELECT (media->>'unitPrice')::float8 FROM models WHERE slug='img'`).Scan(&unit)
	if !near(unit, 0.061765) {
		t.Fatalf("图片单价应同步为按次价: %v", unit)
	}
	if c, b := e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview?group=nope", admin, nil); c != 400 {
		t.Fatalf("不存在的分组应 400: %d %s", c, b)
	}

	// 余额：dashboard 优先（总额 100，已用 2500 美分 = 25 → 余额 75 美元 = 525 元）
	bal := jsonOf[map[string]any](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/balance", admin, nil)))
	if bal["source"] != "dashboard" || bal["balanceUSD"] != 75.0 || bal["usedUSD"] != 25.0 || bal["totalUSD"] != 100.0 || bal["balance"] != 525.0 || bal["currency"] != "CNY" || bal["fetchedAt"] == nil {
		t.Fatalf("dashboard 余额: %v", bal)
	}
	// dashboard 不可用 → 用管理令牌的 /api/user/self（500000 额度 = 1 美元）
	fake.mu.Lock()
	fake.dashboard, fake.userSelf = false, true
	fake.mu.Unlock()
	bal = jsonOf[map[string]any](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/balance", admin, nil)))
	if bal["source"] != "user_self" || bal["balanceUSD"] != 3.0 || bal["usedUSD"] != 1.0 || bal["totalUSD"] != 4.0 || bal["balance"] != 21.0 {
		t.Fatalf("user/self 余额: %v", bal)
	}
	if fake.headers.Get("New-Api-User") != "42" {
		t.Fatalf("应带 New-Api-User 头: %v", fake.headers)
	}
	// 快照随渠道列表返回
	for _, x := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/channels", admin, nil))).Data {
		if x["id"] == chID && (x["upstreamBalance"] == nil || x["upstreamBalance"].(map[string]any)["source"] != "user_self") {
			t.Fatalf("渠道列表缺余额快照: %v", x["upstreamBalance"])
		}
	}
	// 都不可用 → 明确的中文错误
	fake.mu.Lock()
	fake.userSelf = false
	fake.mu.Unlock()
	if c, b := e.call("POST", api5+"/platform/channels/"+chID+"/upstream/balance", admin, nil); c != 502 || !strings.Contains(string(b), "拒绝") {
		t.Fatalf("上游拒绝应 502 并说明: %d %s", c, b)
	}

	// 非平台管理员不能访问；不存在的渠道 404
	for _, p := range []string{"/upstream/balance", "/upstream/pricing/preview", "/upstream/pricing/apply"} {
		if c, _ := e.call("POST", api5+"/platform/channels/"+chID+p, user, nil); c != 403 {
			t.Fatalf("%s 普通用户应 403，得到 %d", p, c)
		}
	}
	if c, _ := e.call("POST", api5+"/platform/channels/00000000-0000-0000-0000-000000000000/upstream/balance", admin, nil); c != 404 {
		t.Fatalf("不存在的渠道应 404，得到 %d", c)
	}

	// openai 类型的渠道不支持同步价格；One API 没有令牌 → 400 提示；有令牌 → 解析 /api/option/
	oc := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "plain", "baseUrl": up.URL + "/v1", "keys": []string{"sk-up"}}))).ID
	if c, b := e.call("POST", api5+"/platform/channels/"+oc+"/upstream/pricing/preview", admin, nil); c != 400 || !strings.Contains(string(b), "sync.unsupported") {
		t.Fatalf("openai 类型: %d %s", c, b)
	}
	e.call("PATCH", api5+"/platform/channels/"+oc, admin, map[string]any{"upstreamType": "oneapi"})
	if c, b := e.call("POST", api5+"/platform/channels/"+oc+"/upstream/pricing/preview", admin, nil); c != 400 || !strings.Contains(string(b), "One API 需要管理令牌才能同步价格") {
		t.Fatalf("One API 无令牌: %d %s", c, b)
	}
	e.call("PATCH", api5+"/platform/channels/"+oc, admin, map[string]any{"upstreamToken": "admin-tok"})
	if c, b := e.call("POST", api5+"/platform/channels/"+oc+"/upstream/pricing/preview", admin, nil); c != 200 {
		t.Fatalf("One API 有令牌: %d %s", c, b)
	}
	e.call("PATCH", api5+"/platform/channels/"+oc, admin, map[string]any{"upstreamToken": "wrong"})
	if c, b := e.call("POST", api5+"/platform/channels/"+oc+"/upstream/pricing/preview", admin, nil); c != 502 || !strings.Contains(string(b), "拒绝") {
		t.Fatalf("令牌被拒: %d %s", c, b)
	}
	e.call("PATCH", api5+"/platform/channels/"+oc, admin, map[string]any{"upstreamToken": ""})
	if c, _ := e.call("POST", api5+"/platform/channels/"+oc+"/upstream/pricing/preview", admin, nil); c != 400 {
		t.Fatalf("清除令牌后应回到 400，得到 %d", c)
	}

	// 定时同步：autoHours>0 且到期才触发；一次触发后写入 lastResult / 余额快照，下一次不到期
	fake.mu.Lock()
	fake.dashboard = true
	fake.mu.Unlock()
	e.call("PATCH", api5+"/platform/models/"+opus, admin, map[string]any{"priceInputPerM": 5})
	if n := e.s.runDueSyncs(ctx); n != 0 {
		t.Fatalf("没开自动同步不应触发: %d", n)
	}
	e.call("PATCH", api5+"/platform/channels/"+chID, admin, map[string]any{"syncSettings": map[string]any{"autoHours": 6, "mode": "overwrite", "applyToSellPrice": true}})
	if n := e.s.runDueSyncs(ctx); n != 1 {
		t.Fatalf("应触发 1 次: %d", n)
	}
	if n := e.s.runDueSyncs(ctx); n != 0 {
		t.Fatalf("未到期不应再触发: %d", n)
	}
	var lastRaw string
	_ = e.s.DB.QueryRow(ctx, `SELECT sync_settings::text FROM channels WHERE id=$1`, chID).Scan(&lastRaw)
	if !strings.Contains(lastRaw, `"lastResult"`) || !strings.Contains(lastRaw, `"updated": 1`) || !strings.Contains(lastRaw, `"lastSyncAt"`) || !strings.Contains(lastRaw, `"balanceOk": true`) {
		t.Fatalf("lastResult: %s", lastRaw)
	}
	if !near(mrow()["priceInputPerM"].(float64), 30.8) {
		t.Fatalf("自动同步应按 overwrite 覆盖价格: %v", mrow()["priceInputPerM"])
	}
	// 到期判断：把 lastSyncAt 改到 7 小时前
	_, _ = e.s.DB.Exec(ctx, `UPDATE channels SET sync_settings = sync_settings || jsonb_build_object('lastSyncAt', to_char((now()-interval '7 hours') AT TIME ZONE 'UTC','YYYY-MM-DD"T"HH24:MI:SS"Z"')) WHERE id=$1`, chID)
	if n := e.s.runDueSyncs(ctx); n != 1 {
		t.Fatalf("过期后应再触发: %d", n)
	}
	// 修改同步设置不应抹掉服务端维护的 lastResult
	e.call("PATCH", api5+"/platform/channels/"+chID, admin, map[string]any{"syncSettings": map[string]any{"autoHours": 12, "lastResult": "hack"}})
	_ = e.s.DB.QueryRow(ctx, `SELECT sync_settings::text FROM channels WHERE id=$1`, chID).Scan(&lastRaw)
	if strings.Contains(lastRaw, "hack") || !strings.Contains(lastRaw, `"lastResult"`) || !strings.Contains(lastRaw, `"autoHours": 12`) {
		t.Fatalf("同步设置合并: %s", lastRaw)
	}
}
