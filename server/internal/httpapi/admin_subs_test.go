package httpapi

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// 管理端：用户列表扩展、订阅管理、用户详情、模型图片档生效值、/pricing includeLocked。

type subRowT struct {
	ID, UserID, Email, PlanID, PlanSlug, PlanName, Source, Note, Status string
	Tier                                                                int
	EndsAt                                                              time.Time
	CanceledAt                                                          *time.Time
}

func (e *tEnv) subList(t *testing.T, query string) (total int, rows []subRowT) {
	t.Helper()
	c, b := e.call("GET", api5+"/platform/subscriptions"+query, e.admin, nil)
	if c != 200 {
		t.Fatalf("订阅列表 %s: %d %s", query, c, b)
	}
	r := jsonOf[struct {
		Data  []subRowT
		Total int
	}](b)
	return r.Total, r.Data
}

func (e *tEnv) auditActions(t *testing.T, action string) []map[string]any {
	t.Helper()
	c, b := e.call("GET", api5+"/platform/audit?action="+action, e.admin, nil)
	if c != 200 {
		t.Fatalf("审计: %d %s", c, b)
	}
	return jsonOf[struct{ Data []map[string]any }](b).Data
}

func TestAdminSubscriptions(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	free := e.plan(t, map[string]any{"name": "Free", "isDefault": true, "tier": 0, "slug": "s-free", "limit5hAmount": 1, "limit7dAmount": 5})
	plus := e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "s-plus", "limit5hAmount": 6, "limit7dAmount": 30})
	pro := e.plan(t, map[string]any{"name": "Pro", "tier": 2, "slug": "s-pro", "limit5hAmount": 30, "limit7dAmount": 150})
	user, uid := e.user(t, "sub@x.com")
	_, uid2 := e.user(t, "other@x.com")
	subURL := func(id string) string { return api5 + "/platform/users/" + id + "/subscription" }

	// 权限：普通用户一律 403
	for _, req := range [][2]string{{"GET", "/platform/subscriptions"}, {"GET", "/platform/users/" + uid}, {"POST", "/platform/users/" + uid + "/subscription"}, {"DELETE", "/platform/users/" + uid + "/subscription"}} {
		if c, b := e.call(req[0], api5+req[1], user, map[string]any{"slug": "s-plus", "days": 3}); c != 403 {
			t.Errorf("%s %s 普通用户应 403，得到 %d %s", req[0], req[1], c, b)
		}
	}
	if c, _ := e.call("GET", api5+"/platform/subscriptions", "", nil); c != 401 {
		t.Errorf("未登录应 401: %d", c)
	}

	// 参数校验
	for name, body := range map[string]map[string]any{
		"缺套餐":     {"days": 3},
		"套餐不存在":   {"slug": "nope", "days": 3},
		"缺天数":     {"slug": "s-plus"},
		"过去的到期时间": {"slug": "s-plus", "expiresAt": time.Now().Add(-time.Hour).Format(time.RFC3339)},
		"超过 10 年": {"slug": "s-plus", "days": 4000},
		"备注过长":    {"slug": "s-plus", "days": 3, "note": strings.Repeat("x", 201)},
	} {
		if c, b := e.call("POST", subURL(uid), e.admin, body); c != 400 || errCode(b) != "subscription.invalid" {
			t.Errorf("%s 应 400 subscription.invalid: %d %s", name, c, b)
		}
	}
	if c, b := e.call("POST", subURL("00000000-0000-0000-0000-000000000000"), e.admin, map[string]any{"slug": "s-plus", "days": 3}); c != 404 || errCode(b) != "user.not_found" {
		t.Errorf("用户不存在应 404: %d %s", c, b)
	}

	// 初始：没有订阅，落在默认套餐 free
	if p := e.mePlan(user); p["slug"] != "s-free" {
		t.Fatalf("初始应是 free: %v", p["slug"])
	}

	// 指定 plus（用 slug，30 天，带备注）
	c, b := e.call("POST", subURL(uid), e.admin, map[string]any{"slug": "s-plus", "days": 30, "note": "运营补偿"})
	if c != 201 {
		t.Fatalf("指定套餐: %d %s", c, b)
	}
	made := jsonOf[struct {
		Subscription subRowT
		Replaced     int
	}](b)
	if made.Subscription.PlanSlug != "s-plus" || made.Subscription.Source != "admin" || made.Subscription.Note != "运营补偿" || made.Subscription.Status != "active" || made.Replaced != 0 {
		t.Fatalf("订阅返回: %s", b)
	}
	if d := time.Until(made.Subscription.EndsAt); d < 29*24*time.Hour || d > 31*24*time.Hour {
		t.Fatalf("到期时间应约 30 天后: %v", made.Subscription.EndsAt)
	}
	if p := e.mePlan(user); p["slug"] != "s-plus" || p["tier"] != 1.0 {
		t.Fatalf("指定后应是 plus: %v", p)
	}

	// 更换为 pro（用 planId + expiresAt）：旧订阅被取消，只剩一条有效订阅
	exp := time.Now().Add(10 * 24 * time.Hour).UTC().Format(time.RFC3339)
	c, b = e.call("POST", subURL(uid), e.admin, map[string]any{"planId": pro["id"], "expiresAt": exp})
	if c != 201 || jsonOf[struct{ Replaced int }](b).Replaced != 1 {
		t.Fatalf("更换套餐: %d %s", c, b)
	}
	if p := e.mePlan(user); p["slug"] != "s-pro" {
		t.Fatalf("更换后应是 pro: %v", p["slug"])
	}
	// 即使换成低档也以新套餐为准（不是 tier 最高者）
	if c, b = e.call("POST", subURL(uid), e.admin, map[string]any{"slug": "s-plus", "days": 5}); c != 201 {
		t.Fatalf("降档: %d %s", c, b)
	}
	if p := e.mePlan(user); p["slug"] != "s-plus" {
		t.Fatalf("降档后应是 plus: %v", p["slug"])
	}
	e.call("POST", subURL(uid2), e.admin, map[string]any{"slug": "s-pro", "days": 7})

	// 列表与过滤
	total, all := e.subList(t, "")
	if total != 4 || len(all) != 4 {
		t.Fatalf("全部订阅应 4 条: %d %d", total, len(all))
	}
	if n, rows := e.subList(t, "?status=active"); n != 2 || len(rows) != 2 {
		t.Fatalf("有效订阅应 2 条: %d", n)
	}
	if n, rows := e.subList(t, "?status=canceled"); n != 2 || len(rows) != 2 {
		t.Fatalf("已取消应 2 条（两次被更换）: %d", n)
	}
	if n, _ := e.subList(t, "?status=expired"); n != 0 {
		t.Fatalf("没有自然到期的: %d", n)
	}
	if n, rows := e.subList(t, "?userId="+uid2); n != 1 || rows[0].Email != "other@x.com" || rows[0].PlanSlug != "s-pro" {
		t.Fatalf("按用户过滤: %d %+v", n, rows)
	}
	if n, _ := e.subList(t, "?q=SUB@"); n != 3 {
		t.Fatalf("按邮箱过滤: %d", n)
	}
	if n, _ := e.subList(t, "?planId=s-pro&status=active"); n != 1 {
		t.Fatalf("按套餐 slug + 状态过滤: %d", n)
	}
	if n, _ := e.subList(t, "?planId="+fmt.Sprint(plus["id"])); n != 2 {
		t.Fatalf("按套餐 uuid 过滤: %d", n)
	}
	if n, _ := e.subList(t, "?planId=missing"); n != 0 {
		t.Fatalf("不存在的套餐应为空: %d", n)
	}
	if n, rows := e.subList(t, "?limit=2&offset=3"); n != 4 || len(rows) != 1 {
		t.Fatalf("分页: total=%d rows=%d", n, len(rows))
	}
	for _, bad := range []string{"?status=zzz", "?userId=abc"} {
		if c, _ := e.call("GET", api5+"/platform/subscriptions"+bad, e.admin, nil); c != 400 {
			t.Errorf("%s 应 400: %d", bad, c)
		}
	}

	// 取消：立即回落 free；再取消是幂等的 canceled=0
	c, b = e.call("DELETE", subURL(uid), e.admin, nil)
	if c != 200 || jsonOf[struct{ Canceled int }](b).Canceled != 1 {
		t.Fatalf("取消: %d %s", c, b)
	}
	if p := e.mePlan(user); p["slug"] != "s-free" {
		t.Fatalf("取消后应回落 free: %v", p["slug"])
	}
	c, b = e.call("DELETE", subURL(uid), e.admin, nil)
	if c != 200 || jsonOf[struct{ Canceled int }](b).Canceled != 0 {
		t.Fatalf("重复取消: %d %s", c, b)
	}
	if c, _ := e.call("DELETE", subURL("00000000-0000-0000-0000-000000000000"), e.admin, nil); c != 404 {
		t.Errorf("取消不存在的用户应 404: %d", c)
	}

	// 自然到期回落：把订阅的 ends_at 改到过去，状态 expired，用户回落 free
	if c, _ := e.call("POST", subURL(uid), e.admin, map[string]any{"slug": "s-pro", "days": 2}); c != 201 {
		t.Fatal("再次指定失败")
	}
	if _, err := e.s.DB.Exec(ctx, `UPDATE subscriptions SET ends_at=now()-interval '1 minute' WHERE user_id=$1 AND canceled_at IS NULL`, uid); err != nil {
		t.Fatal(err)
	}
	if p := e.mePlan(user); p["slug"] != "s-free" {
		t.Fatalf("到期后应回落 free: %v", p["slug"])
	}
	if n, rows := e.subList(t, "?status=expired"); n != 1 || rows[0].Status != "expired" || rows[0].CanceledAt != nil {
		t.Fatalf("到期状态: %d %+v", n, rows)
	}

	// 审计：3 次指定 + 1 次再指定 = 4 次 set（uid 3 次 + uid2 1 次 + 再次 1 次 = 5），取消 1 次（幂等的第二次不写）
	if n := len(e.auditActions(t, "user.subscription_set")); n != 5 {
		t.Errorf("user.subscription_set 审计应 5 条: %d", n)
	}
	cancels := e.auditActions(t, "user.subscription_cancel")
	if len(cancels) != 1 || cancels[0]["targetId"] != uid || cancels[0]["targetType"] != "user" {
		t.Errorf("user.subscription_cancel 审计: %v", cancels)
	}
	sets := e.auditActions(t, "user.subscription_set")
	d, _ := sets[len(sets)-1]["detail"].(map[string]any)
	if d == nil || d["planSlug"] == nil || d["email"] != "sub@x.com" && d["email"] != "other@x.com" {
		t.Errorf("审计 detail: %v", sets[len(sets)-1])
	}
	_ = free
}

func TestAdminUserListAndDetail(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	e.plan(t, map[string]any{"name": "Free", "isDefault": true, "tier": 0, "slug": "u-free", "limit5hAmount": 1, "limit7dAmount": 5})
	e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "u-plus", "limit5hAmount": 6, "limit7dAmount": 0})
	userA, ida := e.user(t, "a2@x.com")
	_, idb := e.user(t, "b2@x.com")
	_, idc := e.user(t, "c2@x.com")
	e.call("POST", api5+"/platform/users/"+idb+"/subscription", e.admin, map[string]any{"slug": "u-plus", "days": 20})

	// 用量：a 近期 0.4、8 小时前 0.5（只在 7 天窗口）；b 近期 2；c 无用量；b 有额外用量积分 3
	ins := func(uid string, cost int64, ago string) {
		if _, err := e.s.DB.Exec(ctx, `INSERT INTO usage_records (org_id,user_id,model_slug,cost_micro,status,created_at)
			SELECT org_id, $1, 'demo', $2, 'done', now()-$3::interval FROM org_members WHERE user_id=$1 LIMIT 1`, uid, cost, ago); err != nil {
			t.Fatal(err)
		}
	}
	ins(ida, 400000, "1 hour")
	ins(ida, 500000, "8 hours")
	ins(idb, 2000000, "30 minutes")
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance, balance_micro) VALUES ($1, 0, 3000000)`, idb); err != nil {
		t.Fatal(err)
	}

	code, body := e.call("GET", api5+"/platform/users?q=2@x.com", e.admin, nil)
	if code != 200 {
		t.Fatalf("用户列表: %d %s", code, body)
	}
	type win struct {
		UsedAmount, LimitAmount, Percent float64
		Unlimited                        bool
	}
	type userT struct {
		ID, Email          string
		ExtraCreditsAmount float64
		PlanEndsAt         *time.Time
		LimitsResetAt      *time.Time
		Plan               *struct {
			ID, Slug, Name string
			Tier           int
			IsDefault      bool
		}
		Windows struct{ FiveHour, SevenDay win }
	}
	list := jsonOf[struct{ Data []userT }](body).Data
	by := map[string]userT{}
	for _, u := range list {
		by[u.Email] = u
	}
	ua, ub, uc := by["a2@x.com"], by["b2@x.com"], by["c2@x.com"]
	if ua.Plan == nil || ua.Plan.Slug != "u-free" || !ua.Plan.IsDefault || ua.PlanEndsAt != nil || ua.Plan.Tier != 0 || ua.Plan.Name != "Free" || ua.Plan.ID == "" {
		t.Fatalf("a 的套餐应是默认 free: %+v", ua.Plan)
	}
	if w := ua.Windows.FiveHour; w.UsedAmount != 0.4 || w.LimitAmount != 1 || w.Percent != 0.4 || w.Unlimited {
		t.Fatalf("a 的 5h 窗口: %+v", w)
	}
	if w := ua.Windows.SevenDay; w.UsedAmount != 0.9 || w.LimitAmount != 5 {
		t.Fatalf("a 的 7d 窗口: %+v", w)
	}
	if ub.Plan == nil || ub.Plan.Slug != "u-plus" || ub.Plan.IsDefault || ub.PlanEndsAt == nil || ub.ExtraCreditsAmount != 3 {
		t.Fatalf("b 的套餐 / 到期 / 额外积分: %+v %v %v", ub.Plan, ub.PlanEndsAt, ub.ExtraCreditsAmount)
	}
	if w := ub.Windows.FiveHour; w.UsedAmount != 2 || w.LimitAmount != 6 {
		t.Fatalf("b 的 5h: %+v", w)
	}
	if w := ub.Windows.SevenDay; !w.Unlimited || w.UsedAmount != 2 {
		t.Fatalf("b 的 7d 不限但应显示已用: %+v", w)
	}
	if w := uc.Windows.FiveHour; w.UsedAmount != 0 || uc.ExtraCreditsAmount != 0 {
		t.Fatalf("c: %+v", uc)
	}

	// 重置限额后窗口从 0 算起，limitsResetAt 出现
	if c, b := e.call("POST", api5+"/platform/users/"+ida+"/reset-limits", e.admin, nil); c != 200 {
		t.Fatalf("重置: %d %s", c, b)
	}
	list = jsonOf[struct{ Data []userT }](mustBody(e.call("GET", api5+"/platform/users?q=a2@x.com", e.admin, nil))).Data
	if len(list) != 1 || list[0].Windows.FiveHour.UsedAmount != 0 || list[0].Windows.SevenDay.UsedAmount != 0 || list[0].LimitsResetAt == nil {
		t.Fatalf("重置后: %+v", list)
	}

	// 没有任何套餐（删掉默认）时：plan 为 null，窗口不限
	if _, err := e.s.DB.Exec(ctx, `UPDATE plans SET is_default=false`); err != nil {
		t.Fatal(err)
	}
	list = jsonOf[struct{ Data []userT }](mustBody(e.call("GET", api5+"/platform/users?q=c2@x.com", e.admin, nil))).Data
	if len(list) != 1 || list[0].Plan != nil || !list[0].Windows.FiveHour.Unlimited {
		t.Fatalf("无套餐: %+v", list)
	}
	if _, err := e.s.DB.Exec(ctx, `UPDATE plans SET is_default=true WHERE slug='u-free'`); err != nil {
		t.Fatal(err)
	}

	// 详情
	if c, b := e.call("GET", api5+"/platform/users/"+idb, userA, nil); c != 403 {
		t.Fatalf("普通用户看详情应 403: %d %s", c, b)
	}
	if c, _ := e.call("GET", api5+"/platform/users/00000000-0000-0000-0000-000000000000", e.admin, nil); c != 404 {
		t.Fatalf("不存在应 404: %d", c)
	}
	if c, _ := e.call("GET", api5+"/platform/users/not-a-uuid", e.admin, nil); c != 404 {
		t.Fatalf("非法 id 应 404: %d", c)
	}
	d := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/users/"+idb, e.admin, nil)))
	plan, _ := d["plan"].(map[string]any)
	if d["email"] != "b2@x.com" || d["status"] != "active" || d["banned"] != false || plan["slug"] != "u-plus" || plan["endsAt"] == nil {
		t.Fatalf("详情基本信息 / 套餐: %v", d)
	}
	if subs, _ := d["subscriptions"].([]any); len(subs) != 1 {
		t.Fatalf("详情订阅历史: %v", d["subscriptions"])
	}
	wins := d["windows"].(map[string]any)
	if f := wins["fiveHour"].(map[string]any); f["usedAmount"] != 2.0 || f["limitAmount"] != 6.0 || f["resetAt"] == nil {
		t.Fatalf("详情 5h: %v", f)
	}
	if d["extraCreditsAmount"] != 3.0 || d["extraUsage"].(map[string]any)["enabled"] != false {
		t.Fatalf("详情额外用量: %v", d["extraUsage"])
	}
	if imgs, _ := d["images"].(map[string]any); imgs["basic"] == nil || imgs["advanced"] == nil {
		t.Fatalf("详情图片额度: %v", d["images"])
	}
	u30 := d["usage30d"].(map[string]any)
	if u30["requests"] != 1.0 || u30["costAmount"] != 2.0 || len(u30["topModels"].([]any)) != 1 {
		t.Fatalf("详情用量摘要: %v", u30)
	}
	if ru, _ := d["recentUsage"].([]any); len(ru) != 1 {
		t.Fatalf("最近用量: %v", d["recentUsage"])
	}
	if d["login"] == nil || d["ledger"] == nil {
		t.Fatalf("详情缺登录 / 账单: %v", d)
	}
	// 封禁状态
	e.call("PATCH", api5+"/platform/users/"+idc, e.admin, map[string]any{"status": "disabled"})
	if d := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/users/"+idc, e.admin, nil))); d["banned"] != true || d["status"] != "disabled" {
		t.Fatalf("封禁状态: %v", d)
	}
}

func TestAdminModelImageTierAndPricingLocked(t *testing.T) {
	e := tSetup(t)
	e.plan(t, map[string]any{"name": "Free", "isDefault": true, "tier": 0, "slug": "p-free", "limit5hAmount": 1})
	e.plan(t, map[string]any{"name": "Pro", "tier": 2, "slug": "p-pro", "limit5hAmount": 30})
	user, _ := e.user(t, "pr@x.com")

	media := map[string]any{"adapter": "openai_images", "unitPrice": 0.02}
	mk := func(slug string, extra map[string]any) string {
		body := map[string]any{"slug": slug, "channelId": e.ch, "upstreamName": slug, "capabilities": []string{"image_gen"}, "media": media}
		for k, v := range extra {
			body[k] = v
		}
		c, b := e.call("POST", api5+"/platform/models", e.admin, body)
		if c != 201 {
			t.Fatalf("建图片模型 %s: %d %s", slug, c, b)
		}
		return jsonOf[struct{ ID string }](b).ID
	}
	mk("pic-mini", nil) // 名称推断 basic
	mk("pic-big", nil)  // 推断 advanced
	explicit := map[string]any{"adapter": "openai_images", "unitPrice": 0.02, "imageTier": "basic"}
	mk("pic-explicit", map[string]any{"media": explicit}) // 显式 basic 覆盖推断
	lockedImg := mk("pic-locked", nil)
	if c, b := e.call("PATCH", api5+"/platform/models/"+lockedImg, e.admin, map[string]any{"minTier": "pro"}); c != 204 {
		t.Fatalf("改 minTier: %d %s", c, b)
	}

	// 管理端模型列表：图片模型带 imageTierEffective，聊天模型没有
	list := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models", e.admin, nil))).Data
	got := map[string]any{}
	for _, m := range list {
		got[m["slug"].(string)] = m["imageTierEffective"]
	}
	if got["pic-mini"] != "basic" || got["pic-big"] != "advanced" || got["pic-explicit"] != "basic" || got["demo"] != nil {
		t.Fatalf("imageTierEffective: %v", got)
	}

	// /pricing：默认不含锁定模型；includeLocked=1 带 locked / needTier / needPlan（聊天模型与图片模型）
	type item struct {
		ID, Kind, ImageTier, NeedTier string
		Locked                        bool
		NeedPlan                      *struct {
			ID, Name string
			Tier     int
		}
	}
	ids := func(q string) map[string]item {
		r := jsonOf[struct{ Data []item }](mustBody(e.call("GET", api5+"/pricing"+q, user, nil)))
		out := map[string]item{}
		for _, it := range r.Data {
			out[it.ID] = it
		}
		return out
	}
	base := ids("")
	if _, ok := base["demo"]; ok {
		t.Fatalf("默认不应含锁定的 demo: %v", base)
	}
	if _, ok := base["pic-locked"]; ok {
		t.Fatalf("默认不应含锁定的图片模型")
	}
	if it := base["pic-mini"]; it.Kind != "image" || it.Locked || it.ImageTier != "basic" {
		t.Fatalf("pic-mini: %+v", it)
	}
	all := ids("?includeLocked=1")
	if it := all["demo"]; !it.Locked || it.NeedTier != "pro" || it.NeedPlan == nil || it.NeedPlan.ID != "p-pro" || it.NeedPlan.Tier != 2 {
		t.Fatalf("includeLocked 的 demo: %+v", it)
	}
	if it := all["pic-locked"]; !it.Locked || it.Kind != "image" || it.NeedTier != "pro" || it.NeedPlan == nil {
		t.Fatalf("includeLocked 的图片模型: %+v", it)
	}
	if len(all) <= len(base) {
		t.Fatalf("includeLocked 应多出锁定模型: %d vs %d", len(all), len(base))
	}
	// /models?kind=image：默认不含锁定的生图模型；includeLocked=1 保留并带 locked / needTier / needPlan
	imgs := func(q string) map[string]item {
		r := jsonOf[struct{ Data []item }](mustBody(e.call("GET", api5+"/models?kind=image"+q, user, nil)))
		out := map[string]item{}
		for _, it := range r.Data {
			out[it.ID] = it
		}
		return out
	}
	if _, ok := imgs("")["pic-locked"]; ok {
		t.Fatal("/models?kind=image 默认不应含锁定的生图模型")
	}
	if it := imgs("&includeLocked=1")["pic-locked"]; !it.Locked || it.NeedTier != "pro" || it.NeedPlan == nil || it.NeedPlan.ID != "p-pro" {
		t.Fatalf("includeLocked 的生图模型: %+v", it)
	}
	if it := imgs("&includeLocked=1")["pic-mini"]; it.Locked {
		t.Fatalf("基础档生图模型不应锁定: %+v", it)
	}
	// 升级到 pro 后不再锁定
	e.call("POST", api5+"/platform/users/"+jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil))).ID+"/subscription", e.admin, map[string]any{"slug": "p-pro", "days": 3})
	if it := ids("?includeLocked=1")["demo"]; it.Locked || it.NeedPlan != nil {
		t.Fatalf("pro 用户 demo 不应锁定: %+v", it)
	}
}
