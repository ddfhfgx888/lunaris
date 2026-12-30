package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOperatorDaily(t *testing.T) {
	e, admin, _ := authSetup(t)
	ctx := context.Background()
	user := pwRegister(t, e, "gift@example.test", "newpass112").AccessToken
	_, err := e.s.DB.Exec(ctx, "UPDATE users SET email_verified_at=now() WHERE email='gift@example.test'")
	if err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "example.test") || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("provider boundary")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"select\":[-1,0,0,1000]}"}}]}`)
	}))
	defer mock.Close()
	t.Setenv("LUNARIS_OPS_AI_URL", mock.URL)
	t.Setenv("LUNARIS_OPS_AI_KEY", "test")
	t.Setenv("LUNARIS_OPS_AI_MODEL", "fixture")
	p := operatorPolicy{Enabled: true, Mode: "auto", Grants: map[string]bool{"credits": true}, Brief: "welcome", Limit: 5, Gift: 2, Discount: 20, Hours: 12, Markup: 5, Change: 10}
	path := api5 + "/platform/operator"
	if code, _ := e.call("PUT", path, user, p); code == 200 {
		t.Fatal("unauthorized")
	}
	if code, data := e.call("PUT", path, admin, p); code != 200 {
		t.Fatal(code, string(data))
	}
	run := func(preview bool) {
		code, data := e.call("POST", path, admin, map[string]bool{"preview": preview})
		if code != 200 || !strings.Contains(string(data), `"choices":[{`) {
			t.Fatal(code, string(data))
		}
	}
	gifts := func() []struct{ Code string } {
		code, data := e.call("GET", api5+"/me/gifts", user, nil)
		if code != 200 {
			t.Fatal(code)
		}
		var body struct{ Gifts []struct{ Code string } }
		json.Unmarshal(data, &body)
		return body.Gifts
	}
	run(true)
	if len(gifts()) > 0 {
		t.Fatal("preview wrote")
	}
	run(false)
	g := gifts()
	if len(g) != 1 {
		var report string
		e.s.DB.QueryRow(ctx, "SELECT report::text FROM operator_runs ORDER BY id DESC LIMIT 1").Scan(&report)
		t.Fatal(report)
	}
	if e.s.runOperator(ctx, false, false) != 0 {
		t.Fatal("daily duplicate")
	}
	body := map[string]string{"code": g[0].Code}
	if code, _ := e.call("POST", api5+"/redeem", admin, body); code == 200 {
		t.Fatal("transfer")
	}
	if code, data := e.call("POST", api5+"/redeem", user, body); code != 200 || len(gifts()) != 0 {
		t.Fatal(code, string(data))
	}
}

func TestOperatorSale(t *testing.T) {
	e, _, _ := paySetup(t)
	ctx := context.Background()
	e.plan(t, map[string]any{"name": "F", "isDefault": true, "tier": 0, "slug": "pay-free"})
	e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "pay-plus", "limit5hAmount": 5})
	user, _ := e.user(t, "buyer@x.com")
	item := e.item(t, map[string]any{"kind": "plan_subscription", "name": "Plus", "planId": "pay-plus", "planDays": 30, "price": "20"})
	p := operatorPolicy{Enabled: true, Mode: "auto", Grants: map[string]bool{"sale": true, "plan": true}, Brief: "", Limit: 5, Gift: 2, Discount: 20, Hours: 12, Markup: 5, Change: 10}
	if err := e.s.saveSetting(ctx, operatorKey, p); err != nil {
		t.Fatal(err)
	}
	var run int64
	if err := e.s.DB.QueryRow(ctx, "INSERT INTO operator_runs(preview) VALUES(false) RETURNING id").Scan(&run); err != nil {
		t.Fatal(err)
	}
	b := e.s.billingCfg(ctx)
	choices, err := e.s.operatorChoices(ctx, p, nil, b)
	if err != nil || len(choices) != 3 || choices[0].Target != item {
		t.Fatal(err, choices)
	}
	if !e.s.applyOperator(ctx, run, p, choices[0], b) || e.s.applyOperator(ctx, run, p, choices[1], b) {
		t.Fatal("sale conflict")
	}
	check := func(want float64) {
		st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/store", user, nil)))
		if st["items"].([]any)[0].(map[string]any)["payCents"] != want {
			t.Fatal(st)
		}
	}
	check(1600)
	if code, o := e.order(user, item, "wxpay"); code != 201 || o["amountCents"] != 1600.0 {
		t.Fatal(code, o)
	}
	if code, data := e.call("DELETE", api5+"/platform/operator", e.admin, map[string]any{"run": run, "target": item}); code != 200 {
		t.Fatal(code, string(data))
	}
	check(2000)
	_, _ = e.s.DB.Exec(ctx, "UPDATE operator_actions SET created=now()-interval '8 days' WHERE run_id=$1", run)
	if !e.s.applyOperator(ctx, run, p, choices[1], b) {
		t.Fatal("plan")
	}
	check(1800)
	p.Grants = map[string]bool{"price": true, "restrict": true, "approve": true}
	if err = e.s.saveSetting(ctx, operatorKey, p); err != nil {
		t.Fatal(err)
	}
	_, err = e.s.DB.Exec(ctx, "INSERT INTO models (slug,display_name,channel_id,upstream_name,price_input_per_m,price_output_per_m) VALUES ('ops-model','test',$1,'ops-model',10,20)", e.ch)
	if err != nil {
		t.Fatal(err)
	}
	b.UsdRate = 1
	table := &priceTable{Prices: map[string]priceTableEntry{"ops-model": {priceUSD: priceUSD{In: 10, Out: 20}}}}
	_, err = e.s.DB.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,target_type) SELECT id,'risk.trigger','chat' FROM users CROSS JOIN generate_series(1,3) WHERE email='buyer@x.com'")
	if err != nil {
		t.Fatal(err)
	}
	_, uid := e.user(t, "waiting@x.com")
	_, err = e.s.DB.Exec(ctx, "UPDATE users SET status='pending' WHERE id=$1", uid)
	if err != nil {
		t.Fatal(err)
	}
	options, err := e.s.operatorChoices(ctx, p, table, b)
	if err != nil || len(options) != 3 {
		t.Fatal(options, err)
	}
	for _, choice := range options {
		if !e.s.applyOperator(ctx, run, p, choice, b) {
			t.Fatal(choice)
		}
	}
	if code, _ := e.order(user, item, "wxpay"); code != 403 {
		t.Fatal("restriction", code)
	}
	var total float64
	if err = e.s.DB.QueryRow(ctx, "SELECT (price_input_per_m+price_output_per_m)::float8 FROM models WHERE slug='ops-model'").Scan(&total); err != nil || total != 31.5 {
		t.Fatal(total, err)
	}
}

func TestOperatorAutonomyCatalog(t *testing.T) {
	e, admin, _ := authSetup(t)
	ctx := context.Background()

	// 创建两个活跃渠道（主渠道 priority=10，备用渠道 priority=0）
	keyEnc := e.s.Vault.Seal("sk-test-key")
	var ch1, ch2 string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO channels (name, base_url, provider, upstream_type, keys_enc, priority, weight, status) VALUES ('PrimaryChan','https://primary.example/v1','openai','openai',$1,10,1,'active') RETURNING id::text`, [][]byte{keyEnc}).Scan(&ch1); err != nil {
		t.Fatal(err)
	}
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO channels (name, base_url, provider, upstream_type, keys_enc, priority, weight, status) VALUES ('BackupChan','https://backup.example/v1','openai','openai',$1,0,1,'active') RETURNING id::text`, [][]byte{keyEnc}).Scan(&ch2); err != nil {
		t.Fatal(err)
	}
	// 已有模型 existing-gpt 仅挂在 PrimaryChan，且为 0 定价（应触发 route_add + init_price）
	var existID string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO models (slug, display_name, channel_id, upstream_name, capabilities, enabled, min_tier, price_input_per_m, price_output_per_m) VALUES ('existing-gpt','Existing GPT',$1,'existing-gpt',ARRAY['chat','tools'],true,'pro',0,0) RETURNING id::text`, ch1).Scan(&existID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO model_routes (model_id, channel_id, upstream_name, priority, weight, enabled) VALUES ($1,$2,'existing-gpt',10,1,true)`, existID, ch1); err != nil {
		t.Fatal(err)
	}
	// 一个无活跃路由的死模型（应触发 retire）
	var deadID string
	if err := e.s.DB.QueryRow(ctx, `INSERT INTO models (slug, display_name, channel_id, upstream_name, capabilities, enabled, min_tier, price_input_per_m, price_output_per_m) VALUES ('dead-model','Dead Model',$1,'dead-model',ARRAY['chat'],true,'free',1,2) RETURNING id::text`, ch1).Scan(&deadID); err != nil {
		t.Fatal(err)
	}
	// defaults 指向 dead-model（应触发 default_fix）
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('defaults', '{"chat":"dead-model"}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}

	// 注入确定性搜索与渠道列表 Hook
	oldSearch, oldChan := operatorWebSearchHook, operatorChanModelsHook
	defer func() {
		operatorWebSearchHook = oldSearch
		operatorChanModelsHook = oldChan
	}()
	operatorWebSearchHook = func(ctx context.Context, query string) ([]searchResult, error) {
		return []searchResult{{
			Title:   "Official Model Pricing & Specs",
			URL:     "https://docs.example.ai/pricing",
			Snippet: "brand-new-pro costs $3 per 1M input tokens and $15 per 1M output tokens with 200K context.",
		}}, nil
	}
	operatorChanModelsHook = func(ctx context.Context, cf *chanFull) ([]string, error) {
		if cf.ID == ch1 {
			return []string{"existing-gpt", "brand-new-pro"}, nil
		}
		return []string{"existing-gpt", "brand-new-pro"}, nil
	}

	// 模拟运营 AI 响应（支持研究提取、精选编排与最终勾选）
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		body := string(b)
		var content string
		switch {
		case strings.Contains(body, "technical pricing & model catalog analyst"):
			content = `{"displayName":"Brand New Pro","contextWindow":200000,"maxOutput":32768,"capabilities":["chat","tools","vision","reasoning"],"priceInputUsd":3.0,"priceOutputUsd":15.0,"pricePerCallUsd":0,"recommendedTier":"plus","featured":true,"summary":"新一代全能推理主力模型"}`
		case strings.Contains(body, "summarize live AI model release"):
			content = `{"items":[{"topic":"Brand New Pro","summary":"发布新一代 200K 推理模型","priceHint":"$3/$15 per 1M","sourceUrl":"https://docs.example.ai/pricing"}]}`
		case strings.Contains(body, "curate the pinned featured model selector"):
			content = `{"pinned":["existing-gpt"],"reason":"保留健康在线主力模型"}`
		default:
			content = `{"select":[0,1,2,3,4,5,6,7,8,9]}`
		}
		resp, _ := json.Marshal(map[string]any{"choices": []map[string]any{{"message": map[string]string{"content": content}}}})
		w.Write(resp)
	}))
	defer mock.Close()
	t.Setenv("LUNARIS_OPS_AI_URL", mock.URL)
	t.Setenv("LUNARIS_OPS_AI_MODEL", "mock-helium")

	p := operatorPolicy{
		Enabled: true,
		Grants: map[string]bool{
			"discover": true, "research": true, "scope": true, "picker": true, "health": true,
		},
		Brief: "自动发现新模型、联网调研定价并维护模型选择器",
		Limit: 20, Gift: 2, Discount: 15, Hours: 24, Markup: 20, Change: 15,
	}
	if code, data := e.call("PUT", api5+"/platform/operator", admin, p); code != 200 {
		t.Fatal(code, string(data))
	}
	code, data := e.call("POST", api5+"/platform/operator", admin, map[string]bool{"preview": false})
	if code != 200 {
		t.Fatal(code, string(data))
	}

	// 验证 1：brand-new-pro 已自动发现入库，且拥有主备两条路由 + 联网调研定价 + 推荐档位
	var newID, newTier string
	var newIn, newOut float64
	var newEnabled bool
	if err := e.s.DB.QueryRow(ctx, `SELECT id::text, min_tier, price_input_per_m::float8, price_output_per_m::float8, enabled FROM models WHERE slug='brand-new-pro'`).Scan(&newID, &newTier, &newIn, &newOut, &newEnabled); err != nil {
		t.Fatalf("brand-new-pro not created: %v; resp=%s", err, string(data))
	}
	if newTier != "plus" || newIn <= 0 || newOut <= 0 || !newEnabled {
		t.Fatalf("unexpected discovered model: tier=%s in=%v out=%v enabled=%v", newTier, newIn, newOut, newEnabled)
	}
	var routeCnt int
	if err := e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1`, newID).Scan(&routeCnt); err != nil || routeCnt != 2 {
		t.Fatalf("expected 2 failover routes on brand-new-pro, got %d (%v)", routeCnt, err)
	}

	// 验证 2：existing-gpt 自动补齐了 BackupChan 故障转移路由 + 首次定价
	var existRoutes int
	if err := e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1`, existID).Scan(&existRoutes); err != nil || existRoutes != 2 {
		t.Fatalf("expected 2 routes on existing-gpt, got %d (%v)", existRoutes, err)
	}
	var existIn float64
	if err := e.s.DB.QueryRow(ctx, `SELECT price_input_per_m::float8 FROM models WHERE id=$1`, existID).Scan(&existIn); err != nil || existIn <= 0 {
		t.Fatalf("expected existing-gpt init_price > 0, got %v (%v)", existIn, err)
	}

	// 验证 3：dead-model 已被自动下线
	var deadEnabled bool
	if err := e.s.DB.QueryRow(ctx, `SELECT enabled FROM models WHERE id=$1`, deadID).Scan(&deadEnabled); err != nil || deadEnabled {
		t.Fatalf("expected dead-model retired, enabled=%v (%v)", deadEnabled, err)
	}

	// 验证 4：model_picker 与 defaults 已自动修复更新
	cfg := e.s.pickerConfig(ctx)
	if len(cfg.Pinned) == 0 || cfg.Pinned[0] != "existing-gpt" {
		t.Fatalf("unexpected picker pinned: %+v", cfg.Pinned)
	}
	var defChat string
	if err := e.s.DB.QueryRow(ctx, `SELECT value->>'chat' FROM settings WHERE key='defaults'`).Scan(&defChat); err != nil || defChat != "existing-gpt" {
		t.Fatalf("expected defaults.chat fixed to existing-gpt, got %q (%v)", defChat, err)
	}

	// 验证 5：交互式一键联网调研端点 POST /platform/operator/research
	rcode, rdata := e.call("POST", api5+"/platform/operator/research", admin, map[string]any{
		"query": "brand-new-pro",
		"slug":  "brand-new-pro",
		"apply": true,
	})
	if rcode != 200 || !strings.Contains(string(rdata), `"applied":true`) {
		t.Fatalf("research endpoint failed: %d %s", rcode, string(rdata))
	}
}

func TestOperatorAutonomyHelpers(t *testing.T) {
	// 验证全部 23 项权限与双轨模式（auto / confirm）校验
	p := operatorPolicy{
		Enabled: true,
		Mode:    "auto",
		Grants: map[string]bool{
			"library": true, "price": true, "approve": true, "restrict": true,
			"credits": true, "reset": true, "plan": true, "sale": true,
			"discover": true, "research": true, "scope": true, "picker": true, "health": true,
			"quota_scale": true, "quota_boost": true, "quota_reset": true, "plan_quota": true,
			"announce": true, "model_promo": true, "risk_ops": true, "channel_ops": true,
			"reg_guard": true, "support_ops": true,
		},
		Limit: 20, Gift: 2, Discount: 15, Hours: 24, Markup: 25, Change: 15,
	}
	if !p.valid() || p.effectiveMode() != "auto" {
		t.Fatal("expected full 23-grant auto policy to be valid")
	}
	p.Mode = "confirm"
	if !p.valid() || p.effectiveMode() != "confirm" {
		t.Fatal("expected confirm mode to be valid")
	}
	p.Mode = "invalid_mode"
	if p.valid() {
		t.Fatal("expected invalid mode to fail validation")
	}
	if operatorGrantForKind("route_add") != "discover" || operatorGrantForKind("init_price") != "scope" || operatorGrantForKind("default_fix") != "picker" {
		t.Fatal("unexpected grant mapping")
	}
	// 验证价格与上下文安全钳位
	sp := clampResearchedSpec("gpt-7-ultra", &researchedModelSpec{
		DisplayName:     "",
		ContextWindow:   99999999,
		MaxOutput:       50,
		Capabilities:    []string{"chat", "vision", "invalid_cap"},
		PriceInputUSD:   9999,
		PriceOutputUSD:  -5,
		RecommendedTier: "superadmin",
	})
	if sp.DisplayName != "GPT 7 Ultra" || sp.ContextWindow != 128000 || sp.MaxOutput != 16384 || sp.PriceInputUSD != 0 || sp.PriceOutputUSD != 0 {
		t.Fatalf("clamp failed: %+v", sp)
	}
	if len(sp.Capabilities) != 2 || sp.RecommendedTier == "superadmin" {
		t.Fatalf("capability/tier clamp failed: %+v", sp)
	}
	// 验证档位推导
	if recommendModelTier("flash-lite", []string{"chat"}, 0.2, 0.8) != "free" {
		t.Fatal("expected free tier")
	}
	if recommendModelTier("sonnet-next", []string{"chat"}, 3.0, 15.0) != "plus" {
		t.Fatal("expected plus tier")
	}
	if recommendModelTier("opus-flagship", []string{"chat"}, 15.0, 75.0) != "pro" {
		t.Fatal("expected pro tier")
	}
	if recommendModelTier("ultra-max", []string{"chat"}, 30.0, 120.0) != "max" {
		t.Fatal("expected max tier")
	}
	// 验证 DuckDuckGo URL 拆包与 Markdown JSON 抽取
	if got := unwrapDDGURL("//duckduckgo.com/l/?uddg=https%3A%2F%2Fopenai.com%2Fpricing&rut=abc"); got != "https://openai.com/pricing" {
		t.Fatalf("unwrapDDGURL=%q", got)
	}
	if got := string(extractOperatorJSON("```json\n{\"select\":[1,2]}\n```")); got != `{"select":[1,2]}` {
		t.Fatalf("extractOperatorJSON=%q", got)
	}
}
