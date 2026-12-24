package httpapi

import (
	"context"
	"strings"
	"testing"
)

func TestPricingListAndPlatformStats(t *testing.T) {
	e, chID, admin := m5Setup(t)
	ctx := context.Background()
	user := extUser(t, e, admin, "b@x.com")
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil))).ID
	adminID := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", admin, nil))).ID

	mk := func(body map[string]any) {
		t.Helper()
		body["channelId"] = chID
		if c, b := e.call("POST", api5+"/platform/models", admin, body); c != 201 {
			t.Fatalf("建模型 %v: %d %s", body["slug"], c, b)
		}
	}
	mk(map[string]any{"slug": "img", "upstreamName": "img-up", "capabilities": []string{"image_gen"}, "media": map[string]any{"adapter": "openai_images", "sizes": []string{"1024x1024"}, "maxImages": 2, "unitPrice": 0.03}})
	mk(map[string]any{"slug": "vid", "upstreamName": "vid-up", "capabilities": []string{"video_gen"}, "media": map[string]any{"adapter": "ark_tasks", "durations": []int{5}, "unitPrice": 0.01}})
	mk(map[string]any{"slug": "whisper", "upstreamName": "w", "capabilities": []string{"transcription"}, "pricePerCall": 0.05})
	mk(map[string]any{"slug": "voice", "upstreamName": "v", "capabilities": []string{"tts"}, "pricePerCall": 0.04})
	mk(map[string]any{"slug": "emb", "upstreamName": "e", "capabilities": []string{"embedding"}})
	mk(map[string]any{"slug": "secret", "upstreamName": "s", "allowedOrgIds": []string{"11111111-1111-1111-1111-111111111111"}})
	mk(map[string]any{"slug": "off", "upstreamName": "o", "enabled": false})
	did := modelIDOf(t, e, admin, "demo")
	e.call("PATCH", api5+"/platform/models/"+did, admin, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8, "priceCacheReadPerM": 0.5})

	type item struct {
		ID, Kind, Unit                          string
		PriceInputPerM, PriceOutputPerM         float64
		PriceCacheReadPerM, PriceCacheWritePerM float64
		UnitPrice                               float64
	}
	get := func(tok string) (map[string]item, string, string) {
		c, b := e.call("GET", api5+"/pricing", tok, nil)
		if c != 200 {
			t.Fatalf("/pricing: %d %s", c, b)
		}
		r := jsonOf[struct {
			Currency string
			Data     []item
		}](b)
		m := map[string]item{}
		for _, it := range r.Data {
			m[it.ID] = it
		}
		return m, r.Currency, string(b)
	}
	if c, _ := e.call("GET", api5+"/pricing", "", nil); c != 401 {
		t.Fatalf("未登录应 401: %d", c)
	}
	// 视频总开关关闭
	_, _ = e.s.DB.Exec(ctx, `UPDATE settings SET value='{"enabled": false}' WHERE key='video_generation'`)
	m, cur, body := get(user)
	if cur != "CNY" || m["demo"].Kind != "chat" || m["demo"].PriceInputPerM != 2 || m["demo"].PriceOutputPerM != 8 || m["demo"].PriceCacheReadPerM != 0.5 || m["demo"].PriceCacheWritePerM != 2 {
		t.Fatalf("聊天模型价目: %+v %s", m["demo"], cur)
	}
	if m["img"].Kind != "image" || m["img"].UnitPrice != 0.03 || m["img"].Unit != "张" || m["whisper"].Kind != "transcribe" || m["whisper"].UnitPrice != 0.05 || m["voice"].Kind != "speech" || m["voice"].UnitPrice != 0.04 {
		t.Fatalf("媒体/语音价目: %+v", m)
	}
	for _, hidden := range []string{"vid", "emb", "secret", "off"} {
		if _, ok := m[hidden]; ok {
			t.Fatalf("%s 不应出现在价目表", hidden)
		}
	}
	if strings.Contains(body, "channel") || strings.Contains(body, chID) || strings.Contains(body, "upstream") {
		t.Fatalf("不应返回渠道信息: %s", body)
	}
	// 视频开关打开后出现，单位为秒
	_, _ = e.s.DB.Exec(ctx, `UPDATE settings SET value='{"enabled": true}' WHERE key='video_generation'`)
	if m, _, _ = get(user); m["vid"].Kind != "video" || m["vid"].Unit != "秒" || m["vid"].UnitPrice != 0.01 {
		t.Fatalf("视频: %+v", m["vid"])
	}
	// 套餐限定可用模型
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO plans (name, allowed_models) VALUES ('only-demo', ARRAY['demo'])`)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, ends_at) SELECT $1, id, now()+interval '1 day' FROM plans WHERE name='only-demo'`, uid)
	if m, _, _ = get(user); len(m) != 1 || m["demo"].ID == "" {
		t.Fatalf("套餐限定后只应有 demo: %v", m)
	}
	if m, _, _ = get(admin); len(m) < 5 {
		t.Fatalf("管理员无套餐限制: %v", m)
	}

	// ---- 排行与概览 ----
	for id := range map[string]bool{adminID: true, uid: true} {
		_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance, balance_micro) VALUES ($1, 1000, 10000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=10000000, balance=1000`, id)
	}
	send := func(tok, text string) {
		t.Helper()
		if c, b := e.call("POST", api5+"/chats/"+newChat5(e, tok)+"/messages", tok, map[string]any{"text": text, "model": "demo"}); c != 200 {
			t.Fatalf("对话: %d %s", c, b)
		}
	}
	send(admin, "cachecase") // 1900 微单位（缓存读价 0.5，缓存写价按输入价）
	send(admin, "hi")        // 3 输入×2 + 1 输出×8 = 14
	send(user, "hi")         // 14
	rk := jsonOf[struct {
		By            string
		Days          int
		Currency      string
		TotalAmount   float64
		TotalRequests int
		Data          []struct {
			Rank              int
			Email, Model      string
			Requests          int
			InputTokens       int
			CachedInputTokens int
			CacheHitRate      float64
			CostAmount        float64
			Share             float64
		}
	}](mustBody(e.call("GET", api5+"/platform/usage/ranking?days=7&by=user", admin, nil)))
	if rk.By != "user" || rk.Currency != "CNY" || rk.TotalRequests != 3 || rk.TotalAmount != 0.001928 || len(rk.Data) != 2 {
		t.Fatalf("按用户排行: %+v", rk)
	}
	if r0 := rk.Data[0]; r0.Rank != 1 || r0.Email != "a@x.com" || r0.Requests != 2 || r0.CostAmount != 0.001914 || r0.CachedInputTokens != 600 || r0.InputTokens != 1003 ||
		r0.CacheHitRate < 0.598 || r0.CacheHitRate > 0.599 || r0.Share < 0.99 || r0.Share > 0.9929 {
		t.Fatalf("第一名: %+v", r0)
	}
	rm := jsonOf[struct {
		Data []struct {
			Model      string
			Requests   int
			CostAmount float64
			Share      float64
		}
	}](mustBody(e.call("GET", api5+"/platform/usage/ranking?by=model&limit=1", admin, nil)))
	if len(rm.Data) != 1 || rm.Data[0].Model != "demo" || rm.Data[0].Requests != 3 || rm.Data[0].Share != 1 {
		t.Fatalf("按模型排行: %+v", rm)
	}
	for _, bad := range []string{"by=x", "days=0", "days=400", "limit=0", "limit=9999"} {
		if c, _ := e.call("GET", api5+"/platform/usage/ranking?"+bad, admin, nil); c != 400 {
			t.Fatalf("%s 应 400，得到 %d", bad, c)
		}
	}
	if c, _ := e.call("GET", api5+"/platform/usage/ranking", user, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}

	_, _ = e.s.DB.Exec(ctx, `UPDATE channels SET upstream_type='newapi', upstream_balance='{"balanceUSD":10,"balance":72,"currency":"CNY","source":"dashboard"}' WHERE id=$1`, chID)
	ov := jsonOf[struct {
		Days        int
		Currency    string
		TotalAmount float64
		Daily       []struct {
			Date     string
			Amount   float64
			Requests int
		}
		ByChannel []struct {
			ChannelID string
			Name      string
			Amount    float64
		}
		UpstreamBalances []struct {
			Name            string
			UpstreamType    string
			Snapshot        map[string]any
			LocalCostAmount float64
		}
		UserBalanceAmount float64
	}](mustBody(e.call("GET", api5+"/platform/billing/overview?days=7", admin, nil)))
	if ov.Days != 7 || ov.TotalAmount != 0.001928 || len(ov.Daily) != 7 || ov.Daily[6].Amount != 0.001928 || ov.Daily[0].Amount != 0 {
		t.Fatalf("概览总额/按天: %+v", ov)
	}
	if len(ov.ByChannel) != 1 || ov.ByChannel[0].ChannelID != chID || ov.ByChannel[0].Amount != 0.001928 {
		t.Fatalf("按渠道: %+v", ov.ByChannel)
	}
	if len(ov.UpstreamBalances) != 1 || ov.UpstreamBalances[0].UpstreamType != "newapi" || ov.UpstreamBalances[0].Snapshot["balance"] != 72.0 || ov.UpstreamBalances[0].LocalCostAmount != 0.001928 {
		t.Fatalf("上游余额对比: %+v", ov.UpstreamBalances)
	}
	if ov.UserBalanceAmount < 19.99 || ov.UserBalanceAmount > 20 {
		t.Fatalf("用户余额合计: %v", ov.UserBalanceAmount)
	}
	if c, _ := e.call("GET", api5+"/platform/billing/overview?days=0", admin, nil); c != 400 {
		t.Fatalf("days=0 应 400: %d", c)
	}
	if c, _ := e.call("GET", api5+"/platform/billing/overview", user, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
}
