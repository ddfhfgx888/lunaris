package httpapi

import (
	"context"
	"strings"
	"testing"
)

func TestInviteCodesAndRewards(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	reg := func(email, code string) (int, map[string]any) {
		body := map[string]string{"email": email, "password": "password1"}
		if code != "" {
			body["inviteCode"] = code
		}
		c, b := e.call("POST", api5+"/auth/register", "", body)
		return c, jsonOf[map[string]any](b)
	}
	uidOf := func(email string) string {
		var id string
		_ = e.s.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, email).Scan(&id)
		return id
	}
	bal := func(email string) int64 {
		var b int64
		_ = e.s.DB.QueryRow(ctx, `SELECT COALESCE((SELECT balance_micro FROM credit_accounts WHERE user_id=u.id),0) FROM users u WHERE email=$1`, email).Scan(&b)
		return b
	}
	put := func(key string, v any) int {
		c, _ := e.call("PUT", api5+"/platform/settings/"+key, admin, v)
		return c
	}
	if c := put("invite_rewards", map[string]any{"inviterTrigger": "x"}); c != 400 {
		t.Fatalf("非法 trigger 应 400: %d", c)
	}
	if c := put("invite_rewards", map[string]any{"inviteeCredits": 5, "inviterCredits": 10, "delayHours": 0, "ipDailyLimit": 2, "inviterMaxRewards": 1, "personalCodes": true}); c != 204 {
		t.Fatalf("保存奖励规则: %d", c)
	}

	// 邀请人与个人邀请码
	c, b := reg("inviter@x.com", "")
	if c != 201 {
		t.Fatalf("注册邀请人: %d %v", c, b)
	}
	inviterTok := b["accessToken"].(string)
	mi := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/invite", inviterTok, nil)))
	code, _ := mi["code"].(string)
	if mi["enabled"] != true || len(code) != 8 || mi["path"] != "/invite/"+code {
		t.Fatalf("我的邀请码: %v", mi)
	}
	if again := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/invite", inviterTok, nil))); again["code"] != code {
		t.Fatal("个人邀请码应固定")
	}
	pub := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/invites/"+strings.ToLower(code), "", nil)))
	if pub["valid"] != true || pub["kind"] != "personal" || rnum(pub, "bonusAmount") != 5 || pub["inviter"] == nil {
		t.Fatalf("公开校验（大小写不敏感）: %v", pub)
	}
	if bad := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/invites/NOPE1234", "", nil))); bad["valid"] != false {
		t.Fatalf("不存在的码: %v", bad)
	}
	if c, b := reg("x@x.com", "NOPE1234"); c != 400 || b["code"] != "invite.code_invalid" {
		t.Fatalf("无效码注册应 400: %d %v", c, b)
	}

	// 被邀请人注册即得 5；邀请关系写入
	if c, b := reg("u2@x.com", code); c != 201 {
		t.Fatalf("u2: %d %v", c, b)
	}
	var invitedBy string
	_ = e.s.DB.QueryRow(ctx, `SELECT COALESCE(invited_by::text,'') FROM users WHERE email='u2@x.com'`).Scan(&invitedBy)
	if invitedBy != uidOf("inviter@x.com") || bal("u2@x.com") != 5_000_000 {
		t.Fatalf("invited_by=%s balance=%d", invitedBy, bal("u2@x.com"))
	}
	var reason string
	_ = e.s.DB.QueryRow(ctx, `SELECT reason FROM credit_ledger WHERE user_id=$1 ORDER BY id DESC LIMIT 1`, uidOf("u2@x.com")).Scan(&reason)
	if reason != "invite_reward" {
		t.Fatalf("流水来源: %s", reason)
	}
	// 邀请人奖励：被邀请人还没使用 → 不发；使用后发 10
	if n := e.s.processInviteRewards(ctx); n != 0 || bal("inviter@x.com") != 0 {
		t.Fatalf("未使用不应发放: %d", n)
	}
	insUsage(t, e, usageIns{user: uidOf("u2@x.com"), model: "demo", cost: 1})
	if n := e.s.processInviteRewards(ctx); n != 1 || bal("inviter@x.com") != 10_000_000 {
		t.Fatalf("首次使用后应发放: %d %d", n, bal("inviter@x.com"))
	}
	// 第 2 个：同 IP 第 2 个仍可领；邀请人已达上限 1 → capped
	if c, _ := reg("u3@x.com", code); c != 201 || bal("u3@x.com") != 5_000_000 {
		t.Fatalf("u3: %d %d", c, bal("u3@x.com"))
	}
	insUsage(t, e, usageIns{user: uidOf("u3@x.com"), model: "demo", cost: 1})
	e.s.processInviteRewards(ctx)
	var st string
	_ = e.s.DB.QueryRow(ctx, `SELECT inviter_status FROM invite_signups WHERE user_id=$1`, uidOf("u3@x.com")).Scan(&st)
	if st != "capped" || bal("inviter@x.com") != 10_000_000 {
		t.Fatalf("上限: %s %d", st, bal("inviter@x.com"))
	}
	// 第 3 个：同 IP 24 小时内已 2 个 → 不发
	if c, _ := reg("u4@x.com", code); c != 201 || bal("u4@x.com") != 0 {
		t.Fatalf("u4 同 IP 超限应不发: %d %d", c, bal("u4@x.com"))
	}
	_ = e.s.DB.QueryRow(ctx, `SELECT invitee_status||'/'||inviter_status FROM invite_signups WHERE user_id=$1`, uidOf("u4@x.com")).Scan(&st)
	if st != "skipped/skipped" {
		t.Fatalf("u4 状态: %s", st)
	}
	mi = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/invite", inviterTok, nil)))
	stats := mi["stats"].(map[string]any)
	if rnum(stats, "registered") != 3 || rnum(stats, "used") != 2 || rnum(stats, "paid") != 0 || rnum(stats, "rewardAmount") != 10 || len(mi["invitees"].([]any)) != 3 {
		t.Fatalf("邀请统计: %v", mi)
	}
	if em := mi["invitees"].([]any)[0].(map[string]any)["email"].(string); !strings.Contains(em, "***") {
		t.Fatalf("邮箱应打码: %s", em)
	}

	// 管理员批量码：2 次、赠送 3、试用套餐 7 天、渠道标签
	planID := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/plans", admin, map[string]any{"name": "试用", "quotaAmount": 1}))).ID
	if planID == "" {
		t.Fatal("没有套餐")
	}
	if c, _ := e.call("POST", api5+"/platform/invites", admin, map[string]any{"count": 2, "trialDays": 7}); c != 400 {
		t.Fatalf("试用缺套餐应 400: %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/invites", inviterTok, map[string]any{"count": 1}); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	c, b2 := e.call("POST", api5+"/platform/invites", admin, map[string]any{"count": 1, "code": "promo-2026", "maxUses": 2, "bonusAmount": 3,
		"trialPlanId": planID, "trialDays": 7, "channel": "小红书", "note": "测试", "validDays": 30})
	if c != 201 {
		t.Fatalf("生成: %d %s", c, b2)
	}
	if c, _ := e.call("POST", api5+"/platform/invites", admin, map[string]any{"code": "PROMO-2026"}); c != 409 {
		t.Fatalf("重复自定义码应 409: %d", c)
	}
	if c, _ := reg("Foo.Bar+1@gmail.com", "promo-2026"); c != 201 || bal("foo.bar+1@gmail.com") != 8_000_000 {
		t.Fatalf("管理员码: %d %d", c, bal("foo.bar+1@gmail.com"))
	}
	var subs int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM subscriptions WHERE user_id=$1 AND source='invite' AND ends_at > now() + interval '6 days'`, uidOf("foo.bar+1@gmail.com")).Scan(&subs)
	if subs != 1 {
		t.Fatal("应有试用订阅")
	}
	// 删号后用同一 gmail（规范化相同）再注册：不再发
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM users WHERE email='foo.bar+1@gmail.com'`)
	if c, _ := reg("foobar@gmail.com", "PROMO-2026"); c != 201 || bal("foobar@gmail.com") != 0 {
		t.Fatalf("邮箱去重: %d %d", c, bal("foobar@gmail.com"))
	}
	if c, b := reg("z@x.com", "PROMO-2026"); c != 400 || !strings.Contains(b["message"].(string), "次数已满") {
		t.Fatalf("次数用完: %d %v", c, b)
	}

	// 管理端列表 / 明细 / 渠道 / 停用
	lst := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/invites?kind=admin", admin, nil)))
	rows := lst["data"].([]any)
	if len(rows) != 1 {
		t.Fatalf("列表: %v", lst)
	}
	row := rows[0].(map[string]any)
	if row["status"] != "exhausted" || rnum(row, "usedCount") != 2 || rnum(row, "signups") != 2 || row["channel"] != "小红书" || row["trialDays"] != 7.0 {
		t.Fatalf("码: %v", row)
	}
	pc, pb := e.call("PATCH", api5+"/platform/invites/"+row["id"].(string), admin, map[string]any{"disabled": true, "maxUses": 0})
	if pc != 200 || jsonOf[map[string]any](pb)["status"] != "disabled" {
		t.Fatalf("PATCH: %d %s", pc, pb)
	}
	if c, _ := e.call("POST", api5+"/platform/invites/batches/"+row["batchId"].(string)+"/disable", admin, nil); c != 200 {
		t.Fatalf("停用批次: %d", c)
	}
	sg := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/invites/signups", admin, nil)))
	if sg["total"] != 5.0 {
		t.Fatalf("明细: %v", sg)
	}
	_, csvB := e.call("GET", api5+"/platform/invites/signups?format=csv", admin, nil)
	if !strings.Contains(string(csvB), "邀请人奖励状态") || strings.Count(string(csvB), "\n") != 6 {
		t.Fatalf("CSV: %s", csvB)
	}
	chs := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/invites/channels", admin, nil)))["data"].([]any)
	found := map[string]map[string]any{}
	for _, x := range chs {
		m := x.(map[string]any)
		found[m["channel"].(string)] = m
	}
	if found["用户邀请"]["registered"] != 3.0 || found["用户邀请"]["used"] != 2.0 || found["小红书"]["registered"] != 2.0 {
		t.Fatalf("渠道: %v", chs)
	}

	// 仅邀请码注册
	if c := put("registration", "invite_only"); c != 204 {
		t.Fatalf("invite_only: %d", c)
	}
	if bs := bootstrapOf(e); bs["registration"] != "invite_only" {
		t.Fatalf("bootstrap: %v", bs["registration"])
	}
	if c, b := reg("n1@x.com", ""); c != 403 || b["code"] != "auth.invite_required" {
		t.Fatalf("无码应 403: %d %v", c, b)
	}
	if c, _ := reg("n2@x.com", code); c != 201 {
		t.Fatalf("凭码注册: %d", c)
	}
	// 关闭个人邀请码
	put("invite_rewards", map[string]any{"personalCodes": false})
	if mi := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/invite", inviterTok, nil))); mi["enabled"] != false || mi["code"] != nil {
		t.Fatalf("关闭后: %v", mi)
	}
	if c, _ := reg("n3@x.com", code); c != 400 {
		t.Fatalf("关闭后个人码应不可用: %d", c)
	}
}

func TestInviteNormEmail(t *testing.T) {
	for in, want := range map[string]string{"A.B+x@Gmail.com": "ab@gmail.com", "a.b+1@googlemail.com": "ab@gmail.com", "a.b+1@qq.com": "a.b@qq.com"} {
		if got := inviteNormEmail(in); got != want {
			t.Fatalf("%s → %s want %s", in, got, want)
		}
	}
	if normInviteCode(" ab cd12 ") != "ABCD12" || normInviteCode("a") != "" || normInviteCode("ab$cd") != "" {
		t.Fatal("normInviteCode")
	}
}
