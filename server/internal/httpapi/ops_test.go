package httpapi

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestOpsDashboard(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	put := func(key string, v any) {
		if c, b := e.call("PUT", api5+"/platform/settings/"+key, admin, v); c != 204 {
			t.Fatalf("设置 %s: %d %s", key, c, b)
		}
	}
	put("invite_rewards", map[string]any{"inviteeCredits": 0, "inviterCredits": 0})
	reg := func(email, code string) string {
		body := map[string]string{"email": email, "password": "password1"}
		if code != "" {
			body["inviteCode"] = code
		}
		c, b := e.call("POST", api5+"/auth/register", "", body)
		if c != 201 {
			t.Fatalf("注册 %s: %d %s", email, c, b)
		}
		return jsonOf[tokenPair](b).AccessToken
	}
	invTok := reg("inviter@x.com", "")
	code := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/invite", invTok, nil)))["code"].(string)
	e.call("GET", api5+"/invites/"+code, "", nil)
	e.call("GET", api5+"/invites/"+code, "", nil)
	e.call("POST", api5+"/platform/invites", admin, map[string]any{"code": "DOUYIN-1", "maxUses": 0, "channel": "抖音"})
	u2Tok := reg("u2@x.com", code)
	reg("u3@x.com", "DOUYIN-1")
	reg("u4@x.com", "")
	id := func(email string) string {
		var s string
		_ = e.s.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE email=$1`, email).Scan(&s)
		return s
	}
	now := time.Now().In(cnZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, cnZone)
	d0 := today.AddDate(0, 0, -10)
	for _, em := range []string{"inviter@x.com", "u2@x.com", "u3@x.com", "u4@x.com"} {
		_, _ = e.s.DB.Exec(ctx, `UPDATE users SET created_at=$2 WHERE email=$1`, em, d0)
	}
	ins := func(email, client, scene, status string, at time.Time, cost int64, upc any, latency, calls, errs int) {
		t.Helper()
		if _, err := e.s.DB.Exec(ctx, `INSERT INTO usage_records (org_id,user_id,model_slug,input_tokens,output_tokens,cost_micro,status,upstream_cost_micro,created_at,client,scene,latency_ms,tool_calls,tool_errors)
			VALUES (gen_random_uuid(),$1,$2,100,50,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, id(email), map[bool]string{true: "demo", false: "think"}[scene != "code"], cost, status, upc, at, client, scene, latency, calls, errs); err != nil {
			t.Fatal(err)
		}
	}
	ins("u2@x.com", "web", "chat", "done", d0.Add(time.Hour), 1_000_000, int64(500_000), 1000, 4, 1)
	ins("u2@x.com", "web", "chat", "done", d0.AddDate(0, 0, 1), 1_000_000, int64(500_000), 3000, 0, 0)
	ins("u2@x.com", "android", "code", "error", d0.AddDate(0, 0, 7), 0, nil, 500, 0, 0)
	ins("u3@x.com", "api", "api", "done", d0.AddDate(0, 0, 1), 500_000, nil, 2000, 0, 0)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO ops_rejections (user_id, model_slug, scene, client, code, created_at) VALUES ($1,'demo','chat','web','plan.limit_window',$2)`, id("u3@x.com"), d0.AddDate(0, 0, 2))
	// u2 付费：面值 100、实收 50 的积分码
	b := jsonOf[struct{ Codes []string }](mustBody(e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "b", "kind": "credits", "amount": 100, "paidAmount": 50, "count": 1})))
	if c, bb := e.call("POST", api5+"/redeem", u2Tok, map[string]string{"code": b.Codes[0]}); c != 200 {
		t.Fatalf("兑换: %d %s", c, bb)
	}
	rng := "?from=" + d0.AddDate(0, 0, -1).Format("2006-01-02") + "&to=" + today.Format("2006-01-02")
	get := func(path string) map[string]any {
		t.Helper()
		c, body := e.call("GET", api5+"/platform/ops"+path, admin, nil)
		if c != 200 {
			t.Fatalf("%s: %d %s", path, c, body)
		}
		return jsonOf[map[string]any](body)
	}
	arr := func(v any) []map[string]any {
		var out []map[string]any
		for _, x := range v.([]any) {
			out = append(out, x.(map[string]any))
		}
		return out
	}

	// ---- 漏斗 ----
	f := get("/funnel" + rng)
	st := arr(f["stages"])
	if rnum(st[0], "count") != 2 || rnum(st[1], "count") != 4 || rnum(st[1], "invitedCount") != 2 || rnum(st[2], "count") != 2 || rnum(st[2], "rate") != 0.5 ||
		rnum(st[3], "count") != 1 || rnum(st[3], "rate") != 0.5 || rnum(st[3], "overallRate") != 0.25 {
		t.Fatalf("漏斗: %v", st)
	}
	srcs := map[string]map[string]any{}
	for _, x := range arr(f["bySource"]) {
		srcs[x["source"].(string)] = x
	}
	if rnum(srcs["自然注册"], "registered") != 2 || rnum(srcs["用户邀请"], "paid") != 1 || rnum(srcs["抖音"], "activated") != 1 {
		t.Fatalf("按来源: %v", srcs)
	}
	if fp := get("/funnel" + rng + "&source=personal"); rnum(arr(fp["stages"])[1], "count") != 1 {
		t.Fatalf("personal: %v", fp["stages"])
	}
	if fc := get("/funnel" + rng + "&channel=" + "%E6%8A%96%E9%9F%B3"); rnum(arr(fc["stages"])[1], "count") != 1 || rnum(arr(fc["stages"])[0], "count") != 0 {
		t.Fatalf("渠道: %v", fc["stages"])
	}

	// ---- 留存 ----
	rt := get("/retention" + rng)
	coh := arr(rt["cohorts"])
	if len(coh) != 1 || coh[0]["cohort"] != d0.Format("2006-01-02") || rnum(coh[0], "users") != 4 || rnum(coh[0], "d1") != 0.5 || rnum(coh[0], "d7") != 0.25 ||
		coh[0]["d30"] != nil || rnum(coh[0], "activeDay0") != 1 {
		t.Fatalf("留存: %v", coh)
	}
	if wk := get("/retention" + rng + "&granularity=week"); len(arr(wk["cohorts"])) != 1 {
		t.Fatalf("按周: %v", wk)
	}

	// ---- 拆分 ----
	bd := get("/breakdown" + rng + "&by=client")
	rows := map[string]map[string]any{}
	for _, x := range arr(bd["data"]) {
		rows[x["key"].(string)] = x
	}
	if rnum(rows["web"], "consumedAmount") != 2 || rnum(rows["web"], "users") != 1 || rows["web"]["label"] != "网页端" || rnum(rows["api"], "consumedAmount") != 0.5 ||
		rnum(rows["android"], "successRate") != 0 || len(rows) != 3 {
		t.Fatalf("按客户端: %v", rows)
	}
	sp := get("/breakdown" + rng + "&by=client&split=scene")
	if len(arr(sp["data"])) != 3 || arr(sp["data"])[0]["splitKey"] == nil {
		t.Fatalf("客户端×场景: %v", sp["data"])
	}
	if pl := get("/breakdown" + rng + "&by=plan"); len(arr(pl["data"])) == 0 {
		t.Fatalf("按套餐: %v", pl)
	}
	_, csvB := e.call("GET", api5+"/platform/ops/breakdown"+rng+"&by=scene&format=csv", admin, nil)
	if !strings.Contains(string(csvB), "Code 会话") || !strings.HasPrefix(string(csvB), "\xEF\xBB\xBF维度") {
		t.Fatalf("CSV: %s", csvB)
	}

	// ---- 质量 ----
	q := get("/quality" + rng + "&by=scene")
	qs := map[string]map[string]any{}
	for _, x := range arr(q["data"]) {
		qs[x["key"].(string)] = x
	}
	if rnum(qs["chat"], "done") != 2 || rnum(qs["chat"], "limited") != 1 || rnum(qs["chat"], "successRate") != 0.6667 || rnum(qs["chat"], "latencyP50Ms") != 2000 ||
		rnum(qs["chat"], "toolSuccessRate") != 0.75 || rnum(qs["code"], "error") != 1 {
		t.Fatalf("质量: %v", qs)
	}
	if cd := q["code"].(map[string]any); rnum(cd, "failed") != 1 || rnum(cd, "completionRate") != 0 {
		t.Fatalf("Code 会话: %v", cd)
	}
	if tot := q["total"].(map[string]any); rnum(tot, "requests") != 4 || rnum(tot, "limited") != 1 {
		t.Fatalf("质量合计: %v", tot)
	}

	// ---- 总览 / 付费画像 ----
	ov := get("/overview" + rng)
	cards := ov["cards"].(map[string]any)
	if rnum(cards, "newUsers") != 4 || rnum(cards, "newInvitedUsers") != 2 || rnum(cards, "activationRate") != 0.5 || rnum(cards, "paidUsersEver") != 1 ||
		rnum(cards, "activeUsers") != 2 || rnum(cards, "freeCostShare") != 0.3333 || rnum(cards, "cashAmount") != 50 || rnum(cards, "payingLtvAmount") != 50 {
		t.Fatalf("总览: %v", cards)
	}
	if tu := arr(ov["topCostUsers"]); len(tu) != 2 || tu[0]["email"] != "u2@x.com" || tu[0]["paid"] != true {
		t.Fatalf("成本最高用户: %v", tu)
	}
	if len(arr(ov["topCostModels"])) != 2 || len(arr(ov["plans"])) == 0 {
		t.Fatalf("模型 / 套餐: %v", ov)
	}

	// ---- 客户画像 ----
	pf := get("/users/" + id("u2@x.com") + "/profile" + rng)
	src := pf["source"].(map[string]any)
	lc := pf["lifecycle"].(map[string]any)
	if src["label"] != "用户邀请" || src["inviterEmail"] != "inviter@x.com" || lc["firstPaidAt"] == nil || rnum(lc, "activeDays") != 3 || rnum(lc, "cashAmount") != 50 ||
		len(arr(pf["clients"])) != 2 || len(arr(pf["scenes"])) != 2 || len(arr(pf["payments"])) != 1 || rnum(pf["summary"].(map[string]any), "requests") != 3 {
		t.Fatalf("画像: %v", pf)
	}
	if pi := get("/users/" + id("inviter@x.com") + "/profile" + rng); rnum(pi["lifecycle"].(map[string]any), "invitees") != 1 {
		t.Fatalf("邀请人画像: %v", pi["lifecycle"])
	}

	// ---- 权限与参数 ----
	if c, _ := e.call("GET", api5+"/platform/ops/overview", u2Tok, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	for _, p := range []string{"/breakdown?by=x", "/breakdown?by=client&split=client", "/quality?by=plan", "/retention?granularity=month", "/funnel?source=x", "/funnel?from=bad"} {
		if c, _ := e.call("GET", api5+"/platform/ops"+p, admin, nil); c != 400 {
			t.Fatalf("%s 应 400: %d", p, c)
		}
	}
	if c, _ := e.call("GET", api5+"/platform/ops/users/00000000-0000-0000-0000-000000000000/profile", admin, nil); c != 404 {
		t.Fatalf("不存在用户应 404: %d", c)
	}
}
