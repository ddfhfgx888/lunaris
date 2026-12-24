package httpapi

import (
	"context"
	"testing"
)

// 图片单独额度（基础 / 高级两类，每天 / 每 7 天，0 不限，-1 不可用）。

func TestImageQuota(t *testing.T) {
	m := newMEnv(t)
	ctx := context.Background()
	m.model(t, "gpt-image-1-mini", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia}) // 名称推断为 basic
	m.model(t, "gpt-image-1", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia})      // advanced
	// 显式 imageTier 优先于名称推断；非法值 400
	if c, b := m.call("POST", api5+"/platform/models", m.tok, map[string]any{"slug": "bad-tier", "channelId": m.good, "upstreamName": "x", "capabilities": []string{"image_gen"},
		"media": map[string]any{"adapter": "openai_images", "imageTier": "ultra"}}); c != 400 {
		t.Fatalf("非法 imageTier 应 400: %d %s", c, b)
	}
	explicit := map[string]any{}
	for k, v := range imgMedia {
		explicit[k] = v
	}
	explicit["imageTier"] = "basic"
	m.model(t, "pretty-render", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": explicit})

	pid := m.mkPlan(t, map[string]any{"name": "Img", "isDefault": true, "limit5hAmount": 100,
		"imageQuota": map[string]any{"basicPerDay": 2, "basicPer7d": 0, "advancedPerDay": -1, "advancedPer7d": -1}})
	gen := func(model string, n int) (int, []byte) {
		return m.create(m.tok, map[string]any{"kind": "image", "model": model, "prompt": "p", "params": map[string]any{"n": n}})
	}
	mustOK := func(model string, n int) {
		t.Helper()
		c, b := gen(model, n)
		if c != 202 {
			t.Fatalf("%s×%d 应放行: %d %s", model, n, c, b)
		}
		m.wait(t, m.tok, jsonOf[struct{ ID string }](b).ID, "succeeded")
	}

	// 一次请求的张数超过剩余额度也拒绝
	c, b := gen("gpt-image-1-mini", 3)
	wantErr(t, "3 张超过每天 2 张", c, b, 429, "plan.image_quota")
	mustOK("gpt-image-1-mini", 1)
	mustOK("pretty-render", 1) // 显式 basic，与上面共用基础额度
	c, b = gen("gpt-image-1-mini", 1)
	wantErr(t, "基础额度用完", c, b, 429, "plan.image_quota")
	if r := jsonOf[map[string]any](b); r["tier"] != "basic" || r["window"] != "day" || r["limit"] != 2.0 || r["used"] != 2.0 || r["resetAt"] == nil {
		t.Fatalf("429 字段: %s", b)
	}
	// 高级模型：套餐不含（-1）→ 403 plan.image_quota
	c, b = gen("gpt-image-1", 1)
	wantErr(t, "高级不可用", c, b, 403, "plan.image_quota")
	// 图片照常按金额计入窗口：2 张 × 0.02
	mp := m.call2(t, "/me/plan")
	imgs := mp["images"].(map[string]any)
	bd := imgs["basic"].(map[string]any)["perDay"].(map[string]any)
	if bd["limit"] != 2.0 || bd["used"] != 2.0 || bd["remaining"] != 0.0 || bd["resetAt"] == nil {
		t.Fatalf("images.basic.perDay: %v", bd)
	}
	if b7 := imgs["basic"].(map[string]any)["per7d"].(map[string]any); b7["unlimited"] != true || b7["used"] != 2.0 {
		t.Fatalf("images.basic.per7d: %v", b7)
	}
	if ad := imgs["advanced"].(map[string]any)["perDay"].(map[string]any); ad["unavailable"] != true || ad["limit"] != -1.0 {
		t.Fatalf("images.advanced: %v", ad)
	}
	if w := mp["windows"].(map[string]any)["fiveHour"].(map[string]any); w["usedAmount"] != 0.04 {
		t.Fatalf("图片应计入窗口金额: %v", w)
	}
	var tiers []string
	rows, _ := m.s.DB.Query(ctx, `SELECT image_tier FROM generations WHERE user_id=$1 ORDER BY created_at`, m.uid)
	for rows.Next() {
		var s string
		_ = rows.Scan(&s)
		tiers = append(tiers, s)
	}
	rows.Close()
	if len(tiers) != 2 || tiers[0] != "basic" || tiers[1] != "basic" {
		t.Fatalf("generations.image_tier: %v", tiers)
	}

	// 滚动：把这两张挪到 2 天前 → 每天额度恢复
	_, _ = m.s.DB.Exec(ctx, `UPDATE generations SET created_at=now()-interval '2 days' WHERE user_id=$1`, m.uid)
	mustOK("gpt-image-1-mini", 1)

	// 每 7 天额度：基础每天不限、每 7 天 3 张；高级每 7 天 1 张
	m.patchPlan(t, pid, map[string]any{"imageQuota": map[string]any{"basicPerDay": 0, "basicPer7d": 3, "advancedPerDay": 0, "advancedPer7d": 1}})
	// 7 天内已有 3 张（2 天前的 2 张 + 刚才 1 张），正好用满
	c, b = gen("gpt-image-1-mini", 1)
	wantErr(t, "7 天额度用满", c, b, 429, "plan.image_quota")
	if r := jsonOf[map[string]any](b); r["window"] != "7d" || r["limit"] != 3.0 {
		t.Fatalf("7d 字段: %s", b)
	}
	mustOK("gpt-image-1", 1)
	c, b = gen("gpt-image-1", 1)
	wantErr(t, "高级 7 天额度", c, b, 429, "plan.image_quota")
	// 超过 7 天的不计
	_, _ = m.s.DB.Exec(ctx, `UPDATE generations SET created_at=now()-interval '8 days' WHERE user_id=$1`, m.uid)
	mustOK("gpt-image-1", 1)

	// 0 = 不限
	m.patchPlan(t, pid, map[string]any{"imageQuota": map[string]any{"basicPerDay": 0, "basicPer7d": 0, "advancedPerDay": 0, "advancedPer7d": 0}})
	mustOK("gpt-image-1", 3)
	mustOK("gpt-image-1-mini", 3)

	// 图片金额同样受窗口限额约束：超限 429 plan.limit_5h（不是图片额度错误）
	_, _ = m.s.DB.Exec(ctx, `DELETE FROM generations WHERE user_id=$1`, m.uid)
	m.patchPlan(t, pid, map[string]any{"limit5hAmount": 0.05})
	m.call("POST", api5+"/platform/users/"+m.uid+"/reset-limits", m.tok, nil)
	mustOK("gpt-image-1-mini", 3) // 0.06 ≥ 0.05：这次放行，之后超限
	c, b = gen("gpt-image-1-mini", 1)
	wantErr(t, "图片金额窗口超限", c, b, 429, "plan.limit_5h")

	// 用户端模型列表带 imageTier
	list := jsonOf[struct{ Data []map[string]any }](mustBody(m.call("GET", api5+"/models?kind=image", m.tok, nil)))
	got := map[string]string{}
	for _, it := range list.Data {
		got[it["id"].(string)], _ = it["media"].(map[string]any)["imageTier"].(string)
	}
	if got["gpt-image-1-mini"] != "basic" || got["gpt-image-1"] != "advanced" || got["pretty-render"] != "basic" {
		t.Fatalf("/models?kind=image imageTier: %v", got)
	}
}

func (m *mEnv) call2(t *testing.T, path string) map[string]any {
	t.Helper()
	c, b := m.call("GET", api5+path, m.tok, nil)
	if c != 200 {
		t.Fatalf("GET %s: %d %s", path, c, b)
	}
	return jsonOf[map[string]any](b)
}
