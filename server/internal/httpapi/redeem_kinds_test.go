package httpapi

import (
	"context"
	"testing"
)

// 三类兑换码（套餐激活码 / 额外用量积分码 / 重置卡）与重置卡规则。

func (e *tEnv) batch(t *testing.T, body map[string]any) (int, map[string]any) {
	t.Helper()
	body["name"] = "b"
	c, b := e.call("POST", api5+"/platform/redeem-batches", e.admin, body)
	return c, jsonOf[map[string]any](b)
}

func (e *tEnv) use(tok, code string) (int, map[string]any) {
	c, b := e.call("POST", api5+"/redeem", tok, map[string]string{"code": code})
	return c, jsonOf[map[string]any](b)
}

func codesOf(m map[string]any) []string {
	out := []string{}
	for _, c := range m["codes"].([]any) {
		out = append(out, c.(string))
	}
	return out
}

func TestRedeemKinds(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	e.call("PATCH", api5+"/platform/models/"+modelIDOf(t, e.env, e.admin, "demo"), e.admin, map[string]any{"minTier": "free"}) // 本测试不关心模型分档
	e.plan(t, map[string]any{"name": "F", "isDefault": true, "tier": 0, "slug": "k-free", "limit5hAmount": 0.1})
	e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "k-plus", "limit5hAmount": 5})
	user, uid := e.user(t, "k@x.com")

	// 参数校验：kind 非法、积分码缺面额、套餐码缺套餐 / 天数、套餐不存在
	for _, bad := range []map[string]any{
		{"kind": "gift", "count": 1}, {"kind": "credits", "count": 1}, {"kind": "plan", "count": 1, "planDays": 30},
		{"kind": "plan", "count": 1, "planId": "nope", "planDays": 30}, {"kind": "reset", "count": 0}, {"kind": "reset", "count": 1, "resetMaxPer7d": -1},
	} {
		if c, _ := e.batch(t, bad); c != 400 {
			t.Errorf("%v 应 400，得到 %d", bad, c)
		}
	}

	// ① 额外用量积分码（kind=credits；旧的 type=credits + credits 积分仍可用）
	c, cb := e.batch(t, map[string]any{"kind": "credits", "amount": 3, "count": 2})
	if c != 201 || cb["kind"] != "credits" || len(codesOf(cb)) != 2 {
		t.Fatalf("建积分码批次: %d %v", c, cb)
	}
	rc, rr := e.use(user, codesOf(cb)[0])
	if rc != 200 || rr["kind"] != "credits" || rr["type"] != "credits" || rr["amount"] != 3.0 || rr["extraCreditsAmount"] != 3.0 || rr["balanceAmount"] != 3.0 || rr["effect"] == nil {
		t.Fatalf("兑换积分码: %d %v", rc, rr)
	}
	if c, _ := e.batch(t, map[string]any{"type": "credits", "credits": 100, "count": 1}); c != 201 {
		t.Fatalf("旧参数应兼容: %d", c)
	}
	for _, path := range []string{"/me", "/usage", "/me/plan"} {
		if got := jsonOf[map[string]any](mustBody(e.call("GET", api5+path, user, nil))); got["extraCreditsAmount"] != 3.0 || got["balanceAmount"] != 3.0 {
			t.Errorf("%s 应同时返回 extraCreditsAmount 与旧的 balanceAmount: %v", path, got)
		}
	}
	// 兑换后窗口内不扣：套餐码不再需要余额才能用
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 || e.s.balanceMicro(ctx, uid) != 3_000_000 {
		t.Fatalf("窗口内用量不扣积分: %d %s %d", c, b, e.s.balanceMicro(ctx, uid))
	}

	// ② 套餐激活码（planId 可用 slug）：设为某档，带天数
	c, pb := e.batch(t, map[string]any{"kind": "plan", "planId": "k-plus", "planDays": 7, "count": 1})
	if c != 201 || pb["kind"] != "plan" {
		t.Fatalf("建套餐码: %d %v", c, pb)
	}
	rc, rr = e.use(user, codesOf(pb)[0])
	if rc != 200 || rr["kind"] != "plan" || rr["plan"] != "Plus" || rr["endsAt"] == nil || rr["effect"] == nil {
		t.Fatalf("兑换套餐码: %d %v", rc, rr)
	}
	if mp := e.mePlan(user); mp["slug"] != "k-plus" || mp["tier"] != 1.0 {
		t.Fatalf("兑换后应是 plus: %v", mp)
	}
	// 用完不能再用 / 同一用户不能重复
	if rc, rr = e.use(user, codesOf(pb)[0]); rc != 410 {
		t.Fatalf("套餐码用完: %d %v", rc, rr)
	}
	// 到期回落默认套餐
	_, _ = e.s.DB.Exec(ctx, `UPDATE subscriptions SET ends_at=now()-interval '1 second' WHERE user_id=$1`, uid)
	if mp := e.mePlan(user); mp["slug"] != "k-free" {
		t.Fatalf("到期应回落 free: %v", mp)
	}

	// ③ 重置卡：每用户每 7 天最多 1 张
	c, rb := e.batch(t, map[string]any{"kind": "reset", "count": 3, "resetMaxPer7d": 1})
	if c != 201 || rb["kind"] != "reset" {
		t.Fatalf("建重置卡: %d %v", c, rb)
	}
	cards := codesOf(rb)
	_, _ = e.s.DB.Exec(ctx, `UPDATE users SET limits_reset_at=now() WHERE id=$1`, uid) // 前面的用量不算
	// 先把 free 的 5 小时窗口（0.1）用满
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
		t.Fatalf("第一次: %d %s", c, b)
	}
	if c, m, _ := e.send(user, "demo", "cachecase"); c != 429 || m["code"] != "plan.limit_5h" {
		t.Fatalf("窗口应已用满: %d %v", c, m)
	}
	rc, rr = e.use(user, cards[0])
	if rc != 200 || rr["kind"] != "reset" || rr["limitsResetAt"] == nil || rr["effect"] == nil {
		t.Fatalf("兑换重置卡: %d %v", rc, rr)
	}
	if w := e.mePlan(user)["windows"].(map[string]any)["fiveHour"].(map[string]any); w["usedAmount"] != 0.0 {
		t.Fatalf("重置后窗口应清零: %v", w)
	}
	if c, _, b := e.send(user, "demo", "cachecase"); c != 200 {
		t.Fatalf("重置后继续使用: %d %s", c, b)
	}
	if rc, rr = e.use(user, cards[1]); rc != 429 || rr["code"] != "redeem.reset_limit" {
		t.Fatalf("每 7 天最多 1 张: %d %v", rc, rr)
	}
	// 另一个用户不受影响；超过 7 天后同一用户又可以用
	other, _ := e.user(t, "k2@x.com")
	if rc, rr = e.use(other, cards[1]); rc != 200 {
		t.Fatalf("其他用户可用: %d %v", rc, rr)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE redemptions SET redeemed_at=now()-interval '8 days' WHERE user_id=$1`, uid)
	if rc, rr = e.use(user, cards[2]); rc != 200 {
		t.Fatalf("7 天后可再用: %d %v", rc, rr)
	}
	// 重置卡不改余额
	if e.s.balanceMicro(ctx, uid) != 3_000_000 {
		t.Fatalf("重置卡不应改动额外用量积分: %d", e.s.balanceMicro(ctx, uid))
	}

	// 列表：按 kind 过滤并返回 kind / resetMaxPer7d
	list := func(q string) []map[string]any {
		return jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/redeem-batches"+q, e.admin, nil))).Data
	}
	if got := list(""); len(got) != 4 {
		t.Fatalf("全部批次: %d", len(got))
	}
	for kind, n := range map[string]int{"credits": 2, "plan": 1, "reset": 1} {
		got := list("?kind=" + kind)
		if len(got) != n || got[0]["kind"] != kind {
			t.Errorf("kind=%s: %v", kind, got)
		}
	}
	if got := list("?kind=reset"); got[0]["resetMaxPer7d"] != 1.0 || got[0]["used"] != 3.0 {
		t.Errorf("重置卡批次字段: %v", got[0])
	}
	if got := list("?kind=plan"); got[0]["planId"] != "k-plus" {
		t.Errorf("套餐码批次应带 planId: %v", got[0])
	}
	if c, _ := e.call("GET", api5+"/platform/redeem-batches?kind=zzz", e.admin, nil); c != 400 {
		t.Errorf("kind 非法应 400: %d", c)
	}
}
