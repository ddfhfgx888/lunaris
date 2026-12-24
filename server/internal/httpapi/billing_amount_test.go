package httpapi

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
)

// ---------- 纯函数：费用计算与换算 ----------

func TestCostMicro(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	p := modelPrice{In: 2, Out: 8, CacheRead: f(0.5), CacheWrite: f(2.5)}
	// 非缓存 300×2 + 缓存读 600×0.5 + 缓存写 100×2.5 + 输出 100×8 = 600+300+250+800
	if got := costMicro(usageCounts{In: 1000, Out: 100, Cached: 600, CacheWrite: 100}, p); got != 1950 {
		t.Errorf("含缓存读写的费用 = %d，期望 1950", got)
	}
	// 缓存价为空：按输入价计
	p2 := modelPrice{In: 2, Out: 8}
	if got := costMicro(usageCounts{In: 1000, Out: 100, Cached: 600, CacheWrite: 100}, p2); got != 2000+800 {
		t.Errorf("缓存价为空应按输入价: %d", got)
	}
	// 价格极低：有消耗至少 1 微单位
	if got := costMicro(usageCounts{In: 1, Out: 0}, modelPrice{In: 0.1}); got != 1 {
		t.Errorf("至少 1 微单位: %d", got)
	}
	// 价格全 0：不扣费
	if got := costMicro(usageCounts{In: 100000, Out: 100000, Cached: 5}, modelPrice{}); got != 0 {
		t.Errorf("免费模型应为 0: %d", got)
	}
	// 没有消耗：0
	if got := costMicro(usageCounts{}, p); got != 0 {
		t.Errorf("无消耗应为 0: %d", got)
	}
	// 缓存数超过输入总数时，非缓存部分不为负
	if got := costMicro(usageCounts{In: 10, Cached: 50}, modelPrice{In: 4, CacheRead: f(1)}); got != 50 {
		t.Errorf("非缓存输入应夹到 0: %d", got)
	}
}

func TestBillingConversions(t *testing.T) {
	c := defaultBilling()
	if c.credits(10000) != 1 || c.credits(4999) != 0 || c.credits(5000) != 1 || c.credits(-15000) != -2 {
		t.Errorf("微单位 → 积分四舍五入不对")
	}
	if c.microFromCredits(250) != 2_500_000 {
		t.Errorf("积分 → 微单位不对")
	}
	if microOf(0.000001) != 1 || microOf(1.234567) != 1_234_567 || amtOf(1_234_567) != 1.234567 || amtOf(300000) != 0.3 {
		t.Errorf("金额换算不对")
	}
	for _, bad := range []string{`{"currency":"cny"}`, `{"currency":"CNY","creditValue":0}`, `{"usdRate":-1}`, `{"symbol":""}`, `{"symbol":"abcde"}`, `[]`} {
		if _, msg := validateBilling([]byte(bad)); msg == "" {
			t.Errorf("%s 应校验失败", bad)
		}
	}
	norm, msg := validateBilling([]byte(`{"currency":"USD","usdRate":1}`))
	if msg != "" || !strings.Contains(string(norm), `"symbol":"$"`) || !strings.Contains(string(norm), `"creditValue":0.01`) {
		t.Errorf("换币种应补符号并沿用默认面值: %s %s", norm, msg)
	}
}

// 迁移 00016 里“积分 → 金额”的换算语句：用 SQL 构造旧数据后原样执行，核对结果。
func TestMigrationConversion(t *testing.T) {
	e, _, tok := m5Setup(t)
	ctx := context.Background()
	db := e.s.DB
	raw, err := os.ReadFile("../db/migrations/00016_amount_billing.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)-- @convert-begin\n(.*?)-- @convert-end`).FindSubmatch(raw)
	if m == nil {
		t.Fatal("迁移里缺少换算段")
	}
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID
	exec := func(q string, a ...any) {
		t.Helper()
		if _, err := db.Exec(ctx, q, a...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	// 旧数据：只有旧列有值，金额列为 0
	exec(`UPDATE models SET input_price=2.5, output_price=10, price_input_per_m=0, price_output_per_m=0, price_per_call=0, media='{"adapter":"openai_images","unitPrice":3}' WHERE slug='demo'`)
	exec(`UPDATE models SET input_price=4, capabilities=ARRAY['transcription'], price_per_call=0 WHERE slug='think'`)
	exec(`INSERT INTO credit_accounts (user_id, balance, balance_micro) VALUES ($1, 250, 0) ON CONFLICT (user_id) DO UPDATE SET balance=250, balance_micro=0`, uid)
	exec(`INSERT INTO credit_ledger (user_id, delta, balance_after, reason) VALUES ($1, -7, 243, 'usage')`, uid)
	exec(`INSERT INTO plans (name, credits_per_cycle, quota_micro) VALUES ('old', 5000, 0)`)
	exec(`INSERT INTO redeem_batches (name, type, credits, amount_micro) VALUES ('oldb', 'credits', 100, 0)`)
	exec(`INSERT INTO usage_records (org_id,user_id,model_slug,credits,cost_micro,status) SELECT org_id,$1,'demo',12,0,'done' FROM org_members WHERE user_id=$1 LIMIT 1`, uid)

	if _, err := db.Exec(ctx, string(m[1])); err != nil {
		t.Fatalf("执行换算语句: %v", err)
	}
	var inM, outM, perCall float64
	if err := db.QueryRow(ctx, `SELECT price_input_per_m::float8, price_output_per_m::float8 FROM models WHERE slug='demo'`).Scan(&inM, &outM); err != nil || inM != 25 || outM != 100 {
		t.Errorf("每百万 tokens 单价应为 积分/千 ×1000×0.01: %v %v %v", inM, outM, err)
	}
	if err := db.QueryRow(ctx, `SELECT price_per_call::float8 FROM models WHERE slug='think'`).Scan(&perCall); err != nil || perCall != 0.04 {
		t.Errorf("听写 / 朗读的按次价应为 积分 ×0.01: %v %v", perCall, err)
	}
	var unit float64
	if err := db.QueryRow(ctx, `SELECT (media->>'unitPrice')::float8 FROM models WHERE slug='demo'`).Scan(&unit); err != nil || unit != 0.03 {
		t.Errorf("图片单价应 ×0.01: %v %v", unit, err)
	}
	var bal, delta, after, quota, amount, cost int64
	_ = db.QueryRow(ctx, `SELECT balance_micro FROM credit_accounts WHERE user_id=$1`, uid).Scan(&bal)
	_ = db.QueryRow(ctx, `SELECT delta_micro, balance_after_micro FROM credit_ledger WHERE user_id=$1`, uid).Scan(&delta, &after)
	_ = db.QueryRow(ctx, `SELECT quota_micro FROM plans WHERE name='old'`).Scan(&quota)
	_ = db.QueryRow(ctx, `SELECT amount_micro FROM redeem_batches WHERE name='oldb'`).Scan(&amount)
	_ = db.QueryRow(ctx, `SELECT cost_micro FROM usage_records WHERE user_id=$1`, uid).Scan(&cost)
	if bal != 2_500_000 || delta != -70_000 || after != 2_430_000 || quota != 50_000_000 || amount != 1_000_000 || cost != 120_000 {
		t.Errorf("余额/流水/额度/面额/用量换算不对: %d %d %d %d %d %d", bal, delta, after, quota, amount, cost)
	}
}

// ---------- 接口：按金额计费 ----------

func modelIDOf(t *testing.T, e *env, tok, slug string) string {
	t.Helper()
	list := jsonOf[struct{ Data []struct{ ID, Slug string } }](mustBody(e.call("GET", api5+"/platform/models", tok, nil)))
	for _, m := range list.Data {
		if m.Slug == slug {
			return m.ID
		}
	}
	t.Fatalf("没有模型 %s", slug)
	return ""
}

func redeemAmount(t *testing.T, e *env, adminTok, userTok string, body map[string]any) {
	t.Helper()
	body["type"], body["count"], body["name"] = "credits", 1, "t"
	c, b := e.call("POST", api5+"/platform/redeem-batches", adminTok, body)
	if c != 201 {
		t.Fatalf("建批次: %d %s", c, b)
	}
	code := jsonOf[struct{ Codes []string }](b).Codes[0]
	if c, b := e.call("POST", api5+"/redeem", userTok, map[string]string{"code": code}); c != 200 {
		t.Fatalf("兑换: %d %s", c, b)
	}
}

var usageEventRe = regexp.MustCompile(`event: usage\ndata: (\{.*\})`)

func TestAmountBillingFlow(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	user := extUser(t, e, admin, "b@x.com")
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil))).ID

	// 计费设置：默认值、校验、bootstrap
	if bs := bootstrapOf(e); bs["billing"].(map[string]any)["currency"] != "CNY" || bs["billing"].(map[string]any)["symbol"] != "¥" {
		t.Fatalf("bootstrap.billing: %v", bs["billing"])
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"currency": "yuan"}); c != 400 {
		t.Fatalf("币种非法应 400，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/billing", user, map[string]any{"currency": "USD"}); c != 403 {
		t.Fatalf("非平台管理员应 403，得到 %d", c)
	}
	if c, b := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"currency": "CNY", "symbol": "¥", "creditValue": 0.01, "usdRate": 7}); c != 204 {
		t.Fatalf("保存计费设置: %d %s", c, b)
	}

	// 模型单价：新字段读写、旧字段兼容换算
	mid := modelIDOf(t, e, admin, "demo")
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"priceInputPerM": -1}); c != 400 {
		t.Fatalf("负价格应 400: %d %s", c, b)
	}
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8, "priceCacheReadPerM": 0.5}); c != 204 {
		t.Fatalf("设置单价: %d %s", c, b)
	}
	find := func() map[string]any {
		for _, m := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models", admin, nil))).Data {
			if m["slug"] == "demo" {
				return m
			}
		}
		return nil
	}
	m := find()
	if m["priceInputPerM"] != 2.0 || m["priceOutputPerM"] != 8.0 || m["priceCacheReadPerM"] != 0.5 || m["priceCacheWritePerM"] != nil || m["inputPrice"] != 0.2 || m["outputPrice"] != 0.8 {
		t.Fatalf("模型价格字段: %v", m)
	}
	e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"inputPrice": 3, "outputPrice": 5}) // 旧字段：积分 / 千 tokens
	if m = find(); m["priceInputPerM"] != 30.0 || m["priceOutputPerM"] != 50.0 {
		t.Fatalf("旧字段应按 creditValue 换算: %v", m)
	}
	e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8, "priceCacheReadPerM": 0.5})

	// 余额为 0 → 402 billing.insufficient，新的提示语
	send := func(tok, text string) (int, string) {
		c, b := e.call("POST", api5+"/chats/"+newChat5(e, tok)+"/messages", tok, map[string]any{"text": text, "model": "demo"})
		return c, string(b)
	}
	if c, b := send(user, "hi"); c != 402 || !strings.Contains(b, "billing.insufficient") || !strings.Contains(b, "余额不足，请使用兑换码充值") {
		t.Fatalf("余额为 0 应 402: %d %s", c, b)
	}

	// 兑换 5.5 元（新字段 amount），也兼容旧 credits
	redeemAmount(t, e, admin, user, map[string]any{"amount": 5.5})
	me := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", user, nil)))
	if me["balanceAmount"] != 5.5 || me["balance"] != 550.0 || me["currency"] != "CNY" {
		t.Fatalf("/me: %v", me)
	}
	redeemAmount(t, e, admin, user, map[string]any{"credits": 50}) // 旧字段：50 积分 = 0.5 元
	if bal := e.s.balanceMicro(ctx, uid); bal != 6_000_000 {
		t.Fatalf("两次兑换后余额 %d", bal)
	}

	// 带缓存字段的一次对话：非缓存 300×2 + 缓存读 600×0.5 + 缓存写 100×2（缓存写价为空按输入价）+ 输出 100×8 = 1900 微单位
	c, body := send(user, "cachecase")
	if c != 200 {
		t.Fatalf("对话: %d %s", c, body)
	}
	mm := usageEventRe.FindStringSubmatch(body)
	if mm == nil {
		t.Fatalf("没有 usage 事件: %s", body)
	}
	ev := jsonOf[map[string]any](nil2b(mm[1]))
	if ev["costAmount"] != 0.0019 || ev["cachedInputTokens"] != 600.0 || ev["cacheWriteTokens"] != 100.0 || ev["inputTokens"] != 1000.0 ||
		ev["balanceAmount"] != 5.9981 || ev["currency"] != "CNY" || ev["credits"] != 0.0 || ev["balance"] != 600.0 {
		t.Fatalf("usage 事件: %v", ev)
	}
	var cached, cw int
	var cost, credits int64
	if err := e.s.DB.QueryRow(ctx, `SELECT cached_input_tokens, cache_write_tokens, cost_micro, credits FROM usage_records WHERE user_id=$1 ORDER BY id DESC LIMIT 1`, uid).Scan(&cached, &cw, &cost, &credits); err != nil ||
		cached != 600 || cw != 100 || cost != 1900 || credits != 0 {
		t.Fatalf("用量记录: %d %d %d %d %v", cached, cw, cost, credits, err)
	}
	var ledgerM, ledgerLegacy int64
	_ = e.s.DB.QueryRow(ctx, `SELECT delta_micro, delta FROM credit_ledger WHERE user_id=$1 AND reason='usage'`, uid).Scan(&ledgerM, &ledgerLegacy)
	if ledgerM != -1900 || ledgerLegacy != 0 {
		t.Fatalf("流水: %d %d", ledgerM, ledgerLegacy)
	}

	// 用量接口：新金额字段 + 旧字段
	us := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/usage", user, nil)))
	rec := us["records"].([]any)[0].(map[string]any)
	if us["balanceAmount"] != 5.9981 || us["currency"] != "CNY" || rec["costAmount"] != 0.0019 || rec["credits"] != 0.0 || rec["cachedInputTokens"] != 600.0 {
		t.Fatalf("/usage: %v", us)
	}
	sum := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/usage/summary?days=3", user, nil)))
	if tot := sum["totals"].(map[string]any); tot["costAmount"] != 0.0019 || tot["cachedInputTokens"] != 600.0 || tot["requests"] != 1.0 || sum["currency"] != "CNY" {
		t.Fatalf("/usage/summary: %v", sum)
	}
	hist := jsonOf[struct {
		Ledger []struct {
			Amount             float64
			BalanceAfterAmount float64
			Reason             string
		}
		Redemptions []struct {
			Amount float64
		}
		BalanceAmount float64
		Currency      string
	}](mustBody(e.call("GET", api5+"/billing/history", user, nil)))
	if hist.BalanceAmount != 5.9981 || hist.Currency != "CNY" || len(hist.Ledger) != 3 || hist.Ledger[0].Amount != -0.0019 || hist.Ledger[0].BalanceAfterAmount != 5.9981 || len(hist.Redemptions) != 2 {
		t.Fatalf("/billing/history: %+v", hist)
	}

	// 免费模型只记用量不扣费，余额为 0 也能用
	e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"priceInputPerM": 0, "priceOutputPerM": 0, "priceCacheReadPerM": nil})
	before := e.s.balanceMicro(ctx, uid)
	if c, b := send(user, "cachecase"); c != 200 || e.s.balanceMicro(ctx, uid) != before {
		t.Fatalf("免费模型不应扣费: %d %s", c, b)
	}
	e.call("PATCH", api5+"/platform/models/"+mid, admin, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8})

	// /v1：同样按金额结算（含缓存字段）；余额不足 402
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user, map[string]any{"name": "cli"}))).Key
	before = e.s.balanceMicro(ctx, uid)
	if c, b := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "cachecase"}}}); c != 200 {
		t.Fatalf("/v1: %d %s", c, b)
	}
	// 缓存价已清空 → 缓存读写都按输入价：非缓存 300×2 + 缓存读 600×2 + 缓存写 100×2 + 输出 100×8 = 2800
	if got := before - e.s.balanceMicro(ctx, uid); got != 2800 {
		t.Fatalf("/v1 扣费 %d，期望 2800", got)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE credit_accounts SET balance_micro=0, balance=0 WHERE user_id=$1`, uid)
	if c, b := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "x"}}}); c != 402 || !strings.Contains(string(b), "余额不足") {
		t.Fatalf("/v1 余额不足应 402: %d %s", c, b)
	}

	// 套餐额度（金额）与旧字段
	pc, pb := e.call("POST", api5+"/platform/plans", admin, map[string]any{"name": "基础", "quotaAmount": 3.25})
	if pc != 201 {
		t.Fatalf("建套餐: %d %s", pc, pb)
	}
	plan := jsonOf[map[string]any](pb)
	if plan["quotaAmount"] != 3.25 || plan["creditsPerCycle"] != 325.0 || plan["currency"] != "CNY" {
		t.Fatalf("套餐: %v", plan)
	}
	pb2 := mustBody(e.call("POST", api5+"/platform/plans", admin, map[string]any{"name": "旧", "creditsPerCycle": 500}))
	if p2 := jsonOf[map[string]any](pb2); p2["quotaAmount"] != 5.0 {
		t.Fatalf("旧字段套餐: %v", p2)
	}
	if c, _ := e.call("POST", api5+"/platform/plans", admin, map[string]any{"name": "负", "quotaAmount": -1}); c != 400 {
		t.Fatalf("负额度应 400，得到 %d", c)
	}
	cb := jsonOf[struct{ Codes []string }](mustBody(e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "p", "type": "plan", "planId": plan["id"], "planDays": 30, "count": 1})))
	rc, rb := e.call("POST", api5+"/redeem", user, map[string]string{"code": cb.Codes[0]})
	rr := jsonOf[map[string]any](rb)
	if rc != 200 || rr["quotaAmount"] != 3.25 || rr["balanceAmount"] != 3.25 || rr["credits"] != 325.0 || rr["balance"] != 325.0 {
		t.Fatalf("套餐码兑换: %d %s", rc, rb)
	}
	var grant int64
	_ = e.s.DB.QueryRow(ctx, `SELECT delta_micro FROM credit_ledger WHERE user_id=$1 AND reason='plan_grant'`, uid).Scan(&grant)
	if grant != 3_250_000 {
		t.Fatalf("plan_grant 应发放额度金额: %d", grant)
	}
	mp := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/plan", user, nil)))
	if mp["quotaAmount"] != 3.25 || mp["balanceAmount"] != 3.25 || mp["currency"] != "CNY" {
		t.Fatalf("/me/plan: %v", mp)
	}

	// 批次列表
	bl := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/redeem-batches", admin, nil)))
	found := false
	for _, b := range bl.Data {
		if b["amount"] == 5.5 && b["credits"] == 550.0 && b["currency"] == "CNY" {
			found = true
		}
	}
	if !found {
		t.Fatalf("批次列表缺金额字段: %v", bl.Data)
	}
	if c, _ := e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "x", "type": "credits", "count": 1}); c != 400 {
		t.Fatalf("充值码没有面额应 400，得到 %d", c)
	}

	// 管理员调整余额：amountDelta 与旧 creditsDelta
	e.call("PATCH", api5+"/platform/users/"+uid, admin, map[string]any{"amountDelta": 1.5})
	e.call("PATCH", api5+"/platform/users/"+uid, admin, map[string]any{"creditsDelta": -50})
	if bal := e.s.balanceMicro(ctx, uid); bal != 3_250_000+1_500_000-500_000 {
		t.Fatalf("调整后余额 %d", bal)
	}
	users := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/users", admin, nil)))
	for _, u := range users.Data {
		if u["id"] == uid && u["balanceAmount"] != 4.25 {
			t.Fatalf("用户列表余额: %v", u)
		}
	}

	// 组织控制台用量带金额
	cu := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/console/usage?days=7", user, nil)))
	if cu["currency"] != "CNY" || len(cu["members"].([]any)) == 0 || cu["members"].([]any)[0].(map[string]any)["costAmount"] == nil {
		t.Fatalf("/console/usage: %v", cu)
	}
}

func nil2b(s string) []byte { return []byte(s) }
