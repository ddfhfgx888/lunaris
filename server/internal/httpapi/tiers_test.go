package httpapi

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

// 六档会员、滚动窗口限额、额外用量、模型分档的测试（沿用 m3 / m5 的 env 辅助）。

type tEnv struct {
	*env
	ch, admin string
}

// tSetup：管理员 + 渠道 + 两个对话模型 demo / think（名称推断出的 minTier 都是 pro）。
// demo 的单价设成 100 / 100（币种单位 / 每百万 tokens），"cachecase" 一次对话的用量是 1000 输入 + 100 输出，费用 = 1100 × 100 = 110000 微单位 = 0.11。
func tSetup(t *testing.T) *tEnv {
	e, ch, tok := m5Setup(t)
	te := &tEnv{env: e, ch: ch, admin: tok}
	mid := modelIDOf(t, e, tok, "demo")
	if c, b := e.call("PATCH", api5+"/platform/models/"+mid, tok, map[string]any{"priceInputPerM": 100, "priceOutputPerM": 100}); c != 204 {
		t.Fatalf("设单价: %d %s", c, b)
	}
	return te
}

func (e *tEnv) plan(t *testing.T, body map[string]any) map[string]any {
	t.Helper()
	c, b := e.call("POST", api5+"/platform/plans", e.admin, body)
	if c != 201 {
		t.Fatalf("建套餐: %d %s", c, b)
	}
	return jsonOf[map[string]any](b)
}

func (e *tEnv) patchPlan(t *testing.T, id string, body map[string]any) {
	t.Helper()
	if c, b := e.call("PATCH", api5+"/platform/plans/"+id, e.admin, body); c != 200 {
		t.Fatalf("改套餐: %d %s", c, b)
	}
}

func (e *tEnv) user(t *testing.T, email string) (tok, uid string) {
	t.Helper()
	tok = extUser(t, e.env, e.admin, email)
	uid = jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID
	return
}

func (e *tEnv) send(tok, model, text string) (int, map[string]any, string) {
	c, b := e.call("POST", api5+"/chats/"+newChat5(e.env, tok)+"/messages", tok, map[string]any{"text": text, "model": model})
	var m map[string]any
	if c != 200 {
		m = jsonOf[map[string]any](b)
	}
	return c, m, string(b)
}

func (e *tEnv) mePlan(tok string) map[string]any {
	return jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/plan", tok, nil)))
}

func (e *tEnv) redeem(t *testing.T, tok string, batch map[string]any) (int, map[string]any) {
	t.Helper()
	batch["name"] = "t"
	if _, ok := batch["count"]; !ok {
		batch["count"] = 1
	}
	c, b := e.call("POST", api5+"/platform/redeem-batches", e.admin, batch)
	if c != 201 {
		t.Fatalf("建批次: %d %s", c, b)
	}
	code := jsonOf[struct{ Codes []string }](b).Codes[0]
	rc, rb := e.call("POST", api5+"/redeem", tok, map[string]string{"code": code})
	return rc, jsonOf[map[string]any](rb)
}

func costOf(e *tEnv, uid string) int64 {
	var n int64
	_ = e.s.DB.QueryRow(context.Background(), `SELECT COALESCE(sum(cost_micro),0) FROM usage_records WHERE user_id=$1`, uid).Scan(&n)
	return n
}

// ---------- 纯函数 ----------

func TestInferMinTier(t *testing.T) {
	for name, want := range map[string]string{
		"claude-haiku-5.5": "free", "gemini-3.5-flash-lite": "free", "gpt-5-nano": "free", "gpt-4o-mini": "free", "o4-mini": "free", "gpt-image-1-mini": "free",
		"gemini-3.8-flash": "plus", "claude-sonnet-5.5": "plus", "kimi-k2.8": "plus", "moonshot-v1": "plus", "deepseek-chat": "plus", "qwen-plus": "plus", "qwen3-turbo": "plus", "grok-4-mini": "plus",
		"claude-opus-5": "pro", "gpt-5": "pro", "gemini-3.5-pro": "pro", "deepseek-reasoner": "pro", "qwen3-max": "pro", "MiniMax-M2": "pro", "grok-4": "pro", "gemini-3": "pro",
	} {
		if got := inferMinTier(name, nil); got != want {
			t.Errorf("inferMinTier(%q) = %s，期望 %s", name, got, want)
		}
	}
	if inferMinTier("whisper-1", []string{"transcription"}) != "free" || inferMinTier("tts-1", []string{"tts"}) != "free" || inferMinTier("gpt-image-1-mini", []string{"image_gen"}) != "free" {
		t.Error("非聊天类（基础档）应为 free")
	}
	if inferMinTier("gpt-image-2", []string{"image_gen"}) != "pro" {
		t.Error("高级档生图模型应从 pro 起")
	}
	for name, want := range map[string]string{"gpt-image-1-mini": "basic", "gemini-2.5-flash-image": "basic", "gpt-image-1": "advanced", "gpt-image-2": "advanced", "imagen-4": "advanced"} {
		if got := inferImageTier(name); got != want {
			t.Errorf("inferImageTier(%q) = %s，期望 %s", name, got, want)
		}
	}
	if tierRank("free") != 0 || tierRank("plus") != 1 || tierRank("pro") != 2 || tierRank("??") != 2 {
		t.Error("tierRank")
	}
}

// ---------- 迁移：预置六档与回填规则 ----------

func migBlock(t *testing.T, tag string) string {
	t.Helper()
	raw, err := os.ReadFile("../db/migrations/00017_tiers_windows.sql")
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`(?s)-- @` + tag + `-begin\n(.*?)-- @` + tag + `-end`).FindSubmatch(raw)
	if m == nil {
		t.Fatalf("迁移里缺少 %s 段", tag)
	}
	return string(m[1])
}

func TestMigrationSeedPlansAndTiers(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	db := e.s.DB
	// 不用 TRUNCATE … CASCADE：会经由 invites 连 users 一起清空，管理员账号就不存在了
	for _, tb := range []string{"subscriptions", "redeem_codes", "redeem_batches", "plans"} {
		if _, err := db.Exec(ctx, "DELETE FROM "+tb); err != nil {
			t.Fatal(err)
		}
	}
	seed := migBlock(t, "seed")
	for i := 0; i < 2; i++ { // 幂等：执行两次结果相同
		if _, err := db.Exec(ctx, seed); err != nil {
			t.Fatalf("预置套餐: %v", err)
		}
	}
	var n int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM plans`).Scan(&n)
	if n != 6 {
		t.Fatalf("应有 6 档套餐，得到 %d", n)
	}
	type row struct {
		slug           string
		tier           int
		l5, l7         float64
		bd, b7, ad, a7 int
		def            bool
	}
	want := []row{
		{"free", 0, 1, 5, 0, 3, -1, -1, true}, {"plus", 1, 6, 30, 20, 0, -1, -1, false}, {"pro", 2, 30, 150, 100, 0, 30, 0, false},
		{"elite", 3, 150, 750, 0, 0, 0, 0, false}, {"ultra", 4, 600, 3000, 0, 0, 0, 0, false}, {"max", 5, 3000, 15000, 0, 0, 0, 0, false},
	}
	for _, w := range want {
		var g row
		g.slug = w.slug
		if err := db.QueryRow(ctx, `SELECT tier, limit_5h_micro/1e6, limit_7d_micro/1e6, img_basic_day, img_basic_7d, img_adv_day, img_adv_7d, is_default FROM plans WHERE slug=$1`, w.slug).
			Scan(&g.tier, &g.l5, &g.l7, &g.bd, &g.b7, &g.ad, &g.a7, &g.def); err != nil || g != w {
			t.Errorf("套餐 %s = %+v（%v），期望 %+v", w.slug, g, err, w)
		}
	}
	// 管理员改过的值，再次执行迁移不会被覆盖
	_, _ = db.Exec(ctx, `UPDATE plans SET limit_5h_micro=1 WHERE slug='pro'`)
	_, _ = db.Exec(ctx, seed)
	var l5 int64
	_ = db.QueryRow(ctx, `SELECT limit_5h_micro FROM plans WHERE slug='pro'`).Scan(&l5)
	if l5 != 1 {
		t.Errorf("迁移覆盖了管理员的改动: %d", l5)
	}
	// 用 slug 也能取到 / 修改套餐
	if c, b := e.call("PATCH", api5+"/platform/plans/pro", e.admin, map[string]any{"limit5hAmount": 31}); c != 200 || jsonOf[map[string]any](b)["limit5hAmount"] != 31.0 {
		t.Errorf("按 slug 修改: %d %s", c, b)
	}
	list := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/plans", e.admin, nil)))
	if len(list.Data) != 6 || list.Data[0]["slug"] == nil || list.Data[0]["imageQuota"] == nil || list.Data[0]["tier"] == nil {
		t.Errorf("/platform/plans 缺新字段: %v", list.Data)
	}

	// 回填 SQL 与 Go 里的 inferMinTier 规则一致
	names := []string{"claude-haiku-5.5", "gemini-3.5-flash-lite", "gpt-5-nano", "o4-mini", "gemini-3.8-flash", "claude-sonnet-5.5", "kimi-k2.8", "deepseek-chat", "qwen-plus",
		"grok-4-mini", "claude-opus-5", "gpt-5", "deepseek-reasoner", "MiniMax-M2", "gemini-3"}
	for _, nm := range names {
		if _, err := db.Exec(ctx, `INSERT INTO models (slug, display_name, channel_id, upstream_name) VALUES ($1,$1,$2,$1)`, nm, e.ch); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = db.Exec(ctx, `INSERT INTO models (slug, display_name, channel_id, upstream_name, capabilities) VALUES ('whisper-x','w',$1,'whisper-x',ARRAY['transcription'])`, e.ch)
	if _, err := db.Exec(ctx, migBlock(t, "tier")); err != nil {
		t.Fatal(err)
	}
	for _, nm := range append(names, "whisper-x") {
		var got string
		_ = db.QueryRow(ctx, `SELECT min_tier FROM models WHERE slug=$1`, nm).Scan(&got)
		caps := []string(nil)
		if nm == "whisper-x" {
			caps = []string{"transcription"}
		}
		if want := inferMinTier(nm, caps); got != want {
			t.Errorf("回填 %s = %s，Go 规则 = %s", nm, got, want)
		}
	}
}

// ---------- 滚动窗口 ----------

func TestRollingWindows(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	p := e.plan(t, map[string]any{"name": "W", "isDefault": true, "limit5hAmount": 0.2, "limit7dAmount": 0})
	pid := p["id"].(string)
	if p["tier"] != 2.0 || p["limit5hAmount"] != 0.2 || p["limit7dAmount"] != 0.0 {
		t.Fatalf("套餐字段: %v", p)
	}
	user, uid := e.user(t, "w@x.com")

	// 窗口内不扣余额（余额为 0 也能用）；每次 0.11
	for i := 0; i < 2; i++ { // 每次 0.11，第 2 次发完累计 0.22 ≥ 0.2
		if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
			t.Fatalf("第 %d 次应放行: %d %s", i+1, c, b)
		}
	}
	if bal := e.s.balanceMicro(ctx, uid); bal != 0 {
		t.Fatalf("窗口内不应扣余额: %d", bal)
	}
	if got := costOf(e, uid); got != 220000 {
		t.Fatalf("用量应照常记录: %d", got)
	}
	// 超过 5 小时限额 → 429 plan.limit_5h，带 resetAt
	c, m, b := e.send(user, "demo", "cachecase")
	if c != 429 || m["code"] != "plan.limit_5h" || m["resetAt"] == nil || m["window"] != "5h" || !strings.Contains(m["message"].(string), "额外用量") {
		t.Fatalf("超限应 429 plan.limit_5h: %d %s", c, b)
	}
	// /me/plan 的窗口进度
	mp := e.mePlan(user)
	w := mp["windows"].(map[string]any)["fiveHour"].(map[string]any)
	if w["limitAmount"] != 0.2 || w["usedAmount"] != 0.22 || w["exceeded"] != true || w["resetAt"] == nil || w["percent"] != 1.0 || w["remainingAmount"] != 0.0 {
		t.Fatalf("fiveHour: %v", w)
	}
	sd := mp["windows"].(map[string]any)["sevenDay"].(map[string]any)
	if sd["unlimited"] != true || sd["usedAmount"] != 0.22 || sd["remainingAmount"] != nil {
		t.Fatalf("sevenDay: %v", sd)
	}
	if mp["tier"] != 2.0 || mp["limit5hAmount"] != 0.2 || mp["extraUsage"].(map[string]any)["enabled"] != false || mp["extraCreditsAmount"] != 0.0 {
		t.Fatalf("/me/plan: %v", mp)
	}
	// resetAt = 最早一笔用量 + 5 小时
	var oldest time.Time
	_ = e.s.DB.QueryRow(ctx, `SELECT min(created_at) FROM usage_records WHERE user_id=$1`, uid).Scan(&oldest)
	got, _ := time.Parse(time.RFC3339Nano, w["resetAt"].(string))
	if d := got.Sub(oldest.Add(5 * time.Hour)); d < -time.Second || d > time.Second {
		t.Fatalf("resetAt 应为最早用量 + 5h，差 %v", d)
	}

	// 4 小时 50 分前的用量仍在窗口内；提示文字、API 与管理端统计用同一个窗口长度
	if w["windowHours"] != 5.0 || !strings.Contains(m["message"].(string), "5 小时") {
		t.Fatalf("窗口应为 5 小时: %v %v", w["windowHours"], m["message"])
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() - interval '290 minutes' WHERE user_id=$1`, uid)
	if c, _, b := e.send(user, "demo", "cachecase"); c != 429 {
		t.Fatalf("4 小时 50 分前的用量应仍计入: %d %s", c, b)
	}
	if got := e.s.userWindowUsed(ctx, []string{uid})[uid]; got != [2]int64{220000, 220000} {
		t.Fatalf("管理端窗口统计: %v", got)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() - interval '310 minutes' WHERE user_id=$1`, uid)
	if got := e.s.userWindowUsed(ctx, []string{uid})[uid]; got != [2]int64{0, 220000} {
		t.Fatalf("5 小时 10 分前的用量不应计入 5 小时窗口: %v", got)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() WHERE user_id=$1`, uid)

	// 滚出：把第一笔挪到 6 小时前，只剩 0.11 → 放行
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() - interval '6 hours' WHERE id IN (SELECT id FROM usage_records WHERE user_id=$1 ORDER BY id LIMIT 1)`, uid)
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
		t.Fatalf("旧用量滚出窗口后应放行: %d %s", c, b)
	}
	w = e.mePlan(user)["windows"].(map[string]any)["fiveHour"].(map[string]any)
	if w["usedAmount"] != 0.22 {
		t.Fatalf("滚出后窗口用量应为 0.22: %v", w)
	}

	// 管理员重置：窗口只统计重置之后的用量
	if c, b := e.call("POST", api5+"/platform/users/"+uid+"/reset-limits", e.admin, nil); c != 200 || jsonOf[map[string]any](b)["limitsResetAt"] == nil {
		t.Fatalf("reset-limits: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/platform/users/"+uid+"/reset-limits", user, nil); c != 403 {
		t.Fatalf("非管理员应 403: %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/users/00000000-0000-0000-0000-000000000000/reset-limits", e.admin, nil); c != 404 {
		t.Fatalf("用户不存在应 404: %d", c)
	}
	mp = e.mePlan(user)
	if w = mp["windows"].(map[string]any)["fiveHour"].(map[string]any); w["usedAmount"] != 0.0 || w["exceeded"] != false || mp["limitsResetAt"] == nil {
		t.Fatalf("重置后窗口应为 0: %v", w)
	}
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
		t.Fatalf("重置后应放行: %d %s", c, b)
	}

	// 7 天窗口：5 小时不限、7 天 0.15
	e.patchPlan(t, pid, map[string]any{"limit5hAmount": 0, "limit7dAmount": 0.15})
	_, _ = e.s.DB.Exec(ctx, `UPDATE users SET limits_reset_at=NULL WHERE id=$1`, uid)
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() - interval '2 days' WHERE user_id=$1`, uid) // 5 小时外、7 天内：共 0.44
	c, m, b = e.send(user, "demo", "cachecase")
	if c != 429 || m["code"] != "plan.limit_7d" || m["resetAt"] == nil {
		t.Fatalf("7 天窗口超限应 429 plan.limit_7d: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() - interval '8 days' WHERE user_id=$1`, uid)
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
		t.Fatalf("8 天前的用量不计: %d %s", c, b)
	}

	// 两个窗口都为 0 的套餐 = 旧的余额计费：余额为 0 → 402，有余额才能用且扣余额
	e.patchPlan(t, pid, map[string]any{"limit5hAmount": 0, "limit7dAmount": 0})
	if c, m, b := e.send(user, "demo", "hi"); c != 402 || m["code"] != "billing.insufficient" {
		t.Fatalf("无窗口限额应走余额计费: %d %s", c, b)
	}
	e.call("PATCH", api5+"/platform/users/"+uid, e.admin, map[string]any{"amountDelta": 1})
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 || e.s.balanceMicro(ctx, uid) != 1_000_000-110000 {
		t.Fatalf("旧余额计费应扣费: %d %s %d", c, b, e.s.balanceMicro(ctx, uid))
	}
	// 校验
	for _, bad := range []map[string]any{{"limit5hAmount": -1}, {"tier": 101}, {"imageQuota": map[string]any{"basicPerDay": -2}}, {"slug": "Bad Slug"}} {
		bad["name"] = "bad"
		if c, _ := e.call("POST", api5+"/platform/plans", e.admin, bad); c != 400 {
			t.Errorf("%v 应 400，得到 %d", bad, c)
		}
	}
}

// ---------- 额外用量 ----------

func TestExtraUsage(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	e.plan(t, map[string]any{"name": "W", "isDefault": true, "limit5hAmount": 0.1})
	user, uid := e.user(t, "x@x.com")

	if pref := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", user, nil)))["preferences"].(map[string]any); pref["allowExtraUsage"] != false {
		t.Fatalf("allowExtraUsage 默认应为 false: %v", pref)
	}
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 { // 0.11 ≥ 0.1：窗口内（发送前未超限）不扣余额
		t.Fatalf("首次: %d %s", c, b)
	}
	if e.s.balanceMicro(ctx, uid) != 0 {
		t.Fatal("窗口内不扣余额")
	}
	// 超限且未开启额外用量：429（即使有余额）
	redeemCredits := func(amount float64) {
		rc, rr := e.redeem(t, user, map[string]any{"kind": "credits", "amount": amount})
		if rc != 200 || rr["kind"] != "credits" || rr["extraCreditsAmount"] != amount {
			t.Fatalf("兑换积分码: %d %v", rc, rr)
		}
	}
	redeemCredits(1)
	c, m, b := e.send(user, "demo", "cachecase")
	if c != 429 || m["code"] != "plan.limit_5h" || m["extraUsageEnabled"] != false || m["extraCreditsAmount"] != 1.0 {
		t.Fatalf("未开启额外用量应 429: %d %s", c, b)
	}
	// 开启后继续：扣余额
	if c, b := e.call("PUT", api5+"/me/preferences", user, map[string]any{"allowExtraUsage": true}); c != 204 {
		t.Fatalf("开启额外用量: %d %s", c, b)
	}
	if mp := e.mePlan(user); mp["extraUsage"].(map[string]any)["enabled"] != true {
		t.Fatalf("/me/plan.extraUsage: %v", mp["extraUsage"])
	}
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
		t.Fatalf("开启额外用量后应放行: %d %s", c, b)
	}
	if bal := e.s.balanceMicro(ctx, uid); bal != 1_000_000-110000 {
		t.Fatalf("超限后应扣余额 0.11: %d", bal)
	}
	// 余额用完：429，并提示积分不足
	_, _ = e.s.DB.Exec(ctx, `UPDATE credit_accounts SET balance_micro=0, balance=0 WHERE user_id=$1`, uid)
	c, m, b = e.send(user, "demo", "cachecase")
	if c != 429 || m["extraUsageEnabled"] != true || !strings.Contains(m["message"].(string), "额外用量积分不足") {
		t.Fatalf("积分不足应 429: %d %s", c, b)
	}
	// 重置窗口后又回到窗口内：不扣余额
	redeemCredits(1)
	e.call("POST", api5+"/platform/users/"+uid+"/reset-limits", e.admin, nil)
	before := e.s.balanceMicro(ctx, uid)
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 || e.s.balanceMicro(ctx, uid) != before {
		t.Fatalf("窗口内不应扣额外用量积分: %d %s", c, b)
	}
	// /v1 同样受限：窗口已超限 + 额外用量关 → 429（OpenAI 风格）
	e.call("PUT", api5+"/me/preferences", user, map[string]any{"allowExtraUsage": false})
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user, map[string]any{"name": "k"}))).Key
	c, b2 := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "cachecase"}}})
	if c != 429 || !strings.Contains(string(b2), "plan.limit_5h") {
		t.Fatalf("/v1 超限应 429: %d %s", c, b2)
	}
	// 关闭"允许额外用量"的偏好校验：非布尔 400
	if c, _ := e.call("PUT", api5+"/me/preferences", user, map[string]any{"allowExtraUsage": "yes"}); c != 400 {
		t.Fatalf("非布尔应 400: %d", c)
	}
}

// ---------- 模型分档 ----------

func TestModelTiers(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	// 模型：haiku-5（名称推断 free）、think → 手动改成 plus、demo（pro）
	if c, b := e.call("POST", api5+"/platform/models", e.admin, map[string]any{"slug": "claude-haiku-5.5", "channelId": e.ch, "upstreamName": "up"}); c != 201 {
		t.Fatalf("建模型: %d %s", c, b)
	}
	// 未显式给 minTier 时按名称推断；非聊天类（听写）为 free
	if c, b := e.call("POST", api5+"/platform/models", e.admin, map[string]any{"slug": "my-whisper", "channelId": e.ch, "upstreamName": "w", "capabilities": []string{"transcription"}}); c != 201 {
		t.Fatalf("建听写模型: %d %s", c, b)
	}
	tierOf := func(slug string) string {
		var s string
		_ = e.s.DB.QueryRow(ctx, `SELECT min_tier FROM models WHERE slug=$1`, slug).Scan(&s)
		return s
	}
	if tierOf("claude-haiku-5.5") != "free" || tierOf("demo") != "pro" || tierOf("my-whisper") != "free" {
		t.Fatalf("创建时按名称推断: haiku=%s demo=%s whisper=%s", tierOf("claude-haiku-5.5"), tierOf("demo"), tierOf("my-whisper"))
	}
	thinkID := modelIDOf(t, e.env, e.admin, "think")
	if c, b := e.call("PATCH", api5+"/platform/models/"+thinkID, e.admin, map[string]any{"minTier": "gold"}); c != 400 {
		t.Fatalf("非法 minTier 应 400: %d %s", c, b)
	}
	if c, b := e.call("PATCH", api5+"/platform/models/"+thinkID, e.admin, map[string]any{"minTier": "plus"}); c != 204 {
		t.Fatalf("改 minTier: %d %s", c, b)
	}
	pm := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models", e.admin, nil)))
	for _, m := range pm.Data {
		if m["slug"] == "think" && m["minTier"] != "plus" {
			t.Fatalf("管理端应返回 minTier: %v", m)
		}
	}

	free := e.plan(t, map[string]any{"name": "F", "isDefault": true, "tier": 0, "slug": "t-free"})
	plus := e.plan(t, map[string]any{"name": "P", "tier": 1, "slug": "t-plus", "limit5hAmount": 10})
	e.plan(t, map[string]any{"name": "Pro", "tier": 2, "slug": "t-pro"})
	if c, _ := e.call("POST", api5+"/platform/plans", e.admin, map[string]any{"name": "dup", "slug": "t-pro"}); c != 409 {
		t.Fatalf("重复 slug 应 409: %d", c)
	}
	_ = free
	user, uid := e.user(t, "u@x.com")

	ids := func(path string) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, m := range jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+path, user, nil))).Data {
			out[m["id"].(string)] = m
		}
		return out
	}
	// free：只看得到 free 模型
	got := ids("/models")
	if len(got) != 1 || got["claude-haiku-5.5"] == nil || got["claude-haiku-5.5"]["minTier"] != "free" || got["claude-haiku-5.5"]["locked"] != false {
		t.Fatalf("free 套餐的 /models: %v", got)
	}
	// includeLocked=1：带上被挡住的，locked + needTier
	all := ids("/models?includeLocked=1")
	if len(all) != 3 || all["demo"]["locked"] != true || all["demo"]["needTier"] != "pro" || all["think"]["needTier"] != "plus" || all["claude-haiku-5.5"]["locked"] != false {
		t.Fatalf("includeLocked: %v", all)
	}
	if np := all["think"]["needPlan"].(map[string]any); np["id"] != "t-plus" || np["name"] != "P" {
		t.Fatalf("needPlan: %v", np)
	}
	// /pricing 同样过滤并带 minTier
	pr := ids("/pricing")
	if len(pr) != 2 || pr["claude-haiku-5.5"]["minTier"] != "free" || pr["my-whisper"] == nil { // 听写模型各档都可用
		t.Fatalf("/pricing: %v", pr)
	}
	// /me/plan：lockedModels
	mp := e.mePlan(user)
	locked := map[string]map[string]any{}
	for _, m := range mp["lockedModels"].([]any) {
		mm := m.(map[string]any)
		locked[mm["id"].(string)] = mm
	}
	if len(locked) != 2 || locked["demo"]["needTier"] != "pro" || locked["think"]["locked"] != true || locked["think"]["minTier"] != "plus" {
		t.Fatalf("/me/plan.lockedModels: %v", mp["lockedModels"])
	}
	// 对话：被挡 → 403 model.not_in_plan + locked + needTier
	c, m, b := e.send(user, "demo", "hi")
	if c != 403 || m["code"] != "model.not_in_plan" || m["locked"] != true || m["needTier"] != "pro" || m["needPlan"] == nil {
		t.Fatalf("free 用 pro 模型应 403: %d %s", c, b)
	}
	if c, _, b := e.send(user, "claude-haiku-5.5", "hi"); c != 200 {
		t.Fatalf("free 用 free 模型: %d %s", c, b)
	}
	// /v1 同样拒绝
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user, map[string]any{"name": "k"}))).Key
	if c, _ := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "demo", "messages": []any{map[string]any{"role": "user", "content": "x"}}}); c != 403 {
		t.Fatalf("/v1 应 403: %d", c)
	}

	// 兑换 plus 套餐码 → 升档后 think 可用，demo 仍锁；档位高的订阅优先
	rc, rr := e.redeem(t, user, map[string]any{"kind": "plan", "planId": "t-plus", "planDays": 30})
	if rc != 200 || rr["kind"] != "plan" || rr["plan"] != "P" || rr["effect"] == nil {
		t.Fatalf("兑换套餐码: %d %v", rc, rr)
	}
	if c, _, b := e.send(user, "think", "hi"); c != 200 {
		t.Fatalf("plus 用 plus 模型: %d %s", c, b)
	}
	if c, m, _ := e.send(user, "demo", "hi"); c != 403 || m["needTier"] != "pro" {
		t.Fatalf("plus 仍不能用 pro 模型: %d %v", c, m)
	}
	mp = e.mePlan(user)
	if mp["tier"] != 1.0 || mp["slug"] != "t-plus" || len(mp["lockedModels"].([]any)) != 1 {
		t.Fatalf("plus 的 /me/plan: %v", mp)
	}
	// 与白名单叠加：白名单非空时先按白名单
	e.patchPlan(t, plus["id"].(string), map[string]any{"tier": 2, "allowedModels": []string{"think"}})
	if c, m, _ := e.send(user, "demo", "hi"); c != 403 || m["locked"] != nil {
		t.Fatalf("白名单挡住的不是 locked: %d %v", c, m)
	}
	if len(ids("/models")) != 1 {
		t.Fatalf("白名单 + 档位叠加后只剩 think")
	}
	e.patchPlan(t, plus["id"].(string), map[string]any{"allowedModels": []string{}})
	if c, _, b := e.send(user, "demo", "hi"); c != 200 {
		t.Fatalf("tier 提到 2 后可用 pro 模型: %d %s", c, b)
	}
	// 订阅到期回落默认套餐（free）
	_, _ = e.s.DB.Exec(ctx, `UPDATE subscriptions SET ends_at = now() - interval '1 minute' WHERE user_id=$1`, uid)
	if mp = e.mePlan(user); mp["slug"] != "t-free" || mp["tier"] != 0.0 {
		t.Fatalf("到期应回落默认套餐: %v", mp)
	}
	if c, _, _ := e.send(user, "demo", "hi"); c != 403 {
		t.Fatalf("回落后 pro 模型再次被挡: %d", c)
	}
}

// 预设库按名称给出 minTier / imageTier 建议。
func TestPresetTierSuggestion(t *testing.T) {
	e := tSetup(t)
	get := func(name string) map[string]any {
		r := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/model-presets?name="+name, e.admin, nil)))
		p, _ := r["preset"].(map[string]any)
		return p
	}
	for name, want := range map[string]string{"claude-haiku-4-5": "free", "claude-sonnet-4-5": "plus", "gpt-4o-mini": "free", "deepseek-chat": "plus", "deepseek-reasoner": "pro"} {
		if p := get(name); p == nil || p["minTier"] != want {
			t.Errorf("%s 的 minTier 建议 = %v，期望 %s", name, p["minTier"], want)
		}
	}
	if p := get("gpt-image-1-mini"); p == nil || p["minTier"] != "free" || p["media"].(map[string]any)["imageTier"] != "basic" {
		t.Errorf("gpt-image-1-mini: %v", p)
	}
	if p := get("gpt-image-1"); p == nil || p["media"].(map[string]any)["imageTier"] != "advanced" {
		t.Errorf("gpt-image-1: %v", p)
	}
}
