package httpapi

import (
	"context"
	"encoding/csv"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type usageIns struct {
	user, model, ch, up string
	in, out, cr, cw     int
	cost                int64
	upc                 any
	status              string
	ago                 time.Duration
	at                  *time.Time
}

func insUsage(t *testing.T, e *env, x usageIns) {
	t.Helper()
	if x.status == "" {
		x.status = "done"
	}
	var chArg any
	if x.ch != "" {
		chArg = x.ch
	}
	at := time.Now().Add(-x.ago - time.Minute)
	if x.at != nil {
		at = *x.at
	}
	if _, err := e.s.DB.Exec(context.Background(), `INSERT INTO usage_records (org_id,user_id,model_slug,input_tokens,output_tokens,cached_input_tokens,cache_write_tokens,cost_micro,status,channel_id,upstream_model,upstream_cost_micro,created_at)
		VALUES (gen_random_uuid(),$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`, x.user, x.model, x.in, x.out, x.cr, x.cw, x.cost, x.status, chArg, x.up, x.upc, at); err != nil {
		t.Fatal(err)
	}
}

func rnum(m map[string]any, k string) float64 {
	v, _ := m[k].(float64)
	return v
}

func ruID(e *env, tok string) string {
	return jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID
}

func TestRevenueUsersModelsOverview(t *testing.T) {
	e, chA, admin := m5Setup(t)
	ctx := context.Background()
	u1 := extUser(t, e, admin, "u1@x.com")
	u2 := extUser(t, e, admin, "u2@x.com")
	u3 := extUser(t, e, admin, "u3@x.com")
	id1, id2, id3 := ruID(e, u1), ruID(e, u2), ruID(e, u3)
	chB := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "B", "baseUrl": "http://127.0.0.1:1", "keys": []string{"k"}}))).ID
	// 匹配率的分母只算支持读取实际花费的渠道（§77）：把本用例的渠道都设为 New API 类型
	if _, err := e.s.DB.Exec(ctx, `UPDATE channels SET upstream_type='newapi'`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DB.Exec(ctx, `INSERT INTO channel_cost_prices (channel_id, upstream_name, input_per_m, output_per_m) VALUES ($1,'up-m2',10,30)`, chB); err != nil {
		t.Fatal(err)
	}
	// 一个 100 面值、实收 50 的积分码：比例 0.5
	b := jsonOf[struct{ Codes []string }](mustBody(e.call("POST", api5+"/platform/redeem-batches", admin, map[string]any{"name": "b", "kind": "credits", "amount": 100, "paidAmount": 50, "count": 1})))
	e.call("POST", api5+"/redeem", u1, map[string]string{"code": b.Codes[0]})

	// u1：A/up/m1 已匹配（带缓存）；B/UP-M2/m1 未匹配（有成本价）；A/up2/m2 已匹配
	insUsage(t, e, usageIns{user: id1, model: "m1", ch: chA, up: "up", in: 1000, out: 200, cr: 300, cw: 100, cost: 2_000_000, upc: 400_000})
	insUsage(t, e, usageIns{user: id1, model: "m1", ch: chB, up: "UP-M2", in: 1000, out: 1000, cost: 1_000_000})
	insUsage(t, e, usageIns{user: id1, model: "m2", ch: chA, up: "up2", cost: 500_000, upc: 100_000})
	// u2：1 条已匹配；区间外 1 条
	insUsage(t, e, usageIns{user: id2, model: "m1", ch: chA, up: "up", in: 5000, out: 500, cost: 4_000_000, upc: 1_000_000})
	insUsage(t, e, usageIns{user: id2, model: "m1", ch: chA, up: "up", cost: 9_000_000, upc: 1, ago: 40 * 24 * time.Hour})
	// u3：0 元记录（收入 0 → 利润率为空）
	insUsage(t, e, usageIns{user: id3, model: "m2", ch: chA, up: "up2", in: 10, out: 10, cost: 0})

	get := func(path string, tok string) (int, map[string]any) {
		c, body := e.call("GET", api5+"/platform/revenue"+path, tok, nil)
		return c, jsonOf[map[string]any](body)
	}
	list := func(path string) ([]map[string]any, map[string]any) {
		c, m := get(path, admin)
		if c != 200 {
			t.Fatalf("%s: %d %v", path, c, m)
		}
		var rows []map[string]any
		for _, x := range m["data"].([]any) {
			rows = append(rows, x.(map[string]any))
		}
		return rows, m
	}

	// ---- 用户汇总 ----
	rows, top := list("/users")
	if len(rows) != 3 || rows[0]["email"] != "u2@x.com" || rows[1]["email"] != "u1@x.com" || rows[2]["email"] != "u3@x.com" || top["total"] != 3.0 {
		t.Fatalf("默认按消耗降序: %v", rows)
	}
	r1 := rows[1]
	if rnum(r1, "requests") != 3 || !near(rnum(r1, "consumedAmount"), 3.5) || !near(rnum(r1, "upstreamCostAmount"), 0.5) || rnum(r1, "unmatchedRequests") != 1 ||
		!near(rnum(r1, "unmatchedEstimateAmount"), 0.04) || !near(rnum(r1, "totalCostAmount"), 0.54) || !near(rnum(r1, "revenueAmount"), 1.75) ||
		!near(rnum(r1, "profitAmount"), 1.21) || !near(rnum(r1, "profitMargin"), 0.6914) || rnum(r1, "inputTokens") != 2000 || rnum(r1, "freshInputTokens") != 1600 ||
		rnum(r1, "outputTokens") != 1200 || rnum(r1, "cacheReadTokens") != 300 || rnum(r1, "cacheWriteTokens") != 100 || rnum(r1, "matchRate") != 0.6667 || r1["plan"] == nil || r1["plan"] == "" {
		t.Fatalf("u1 汇总: %v", r1)
	}
	if r2 := rows[0]; !near(rnum(r2, "consumedAmount"), 4) || !near(rnum(r2, "profitAmount"), 1) || rnum(r2, "profitMargin") != 0.5 || rnum(r2, "unmatchedRequests") != 0 {
		t.Fatalf("u2 汇总（区间外不计）: %v", r2)
	}
	if r3 := rows[2]; r3["profitMargin"] != nil || rnum(r3, "requests") != 1 || rnum(r3, "unmatchedRequests") != 0 || rnum(r3, "freshInputTokens") != 10 {
		t.Fatalf("收入为 0 时利润率应为 null，0 元记录不算未匹配: %v", r3)
	}
	tot := top["totals"].(map[string]any)
	if !near(rnum(tot, "consumedAmount"), 7.5) || rnum(tot, "requests") != 5 || !near(rnum(tot, "profitAmount"), 3.75-1.54) {
		t.Fatalf("合计: %v", tot)
	}
	// 排序：利润 / 利润率 / 邮箱 / 请求数
	order := func(q string) string {
		rs, _ := list("/users" + q)
		var out []string
		for _, r := range rs {
			out = append(out, strings.TrimSuffix(r["email"].(string), "@x.com"))
		}
		return strings.Join(out, ",")
	}
	for q, want := range map[string]string{
		"?sort=profit": "u1,u2,u3", "?sort=profit&order=asc": "u3,u2,u1", "?sort=margin": "u1,u2,u3", "?sort=margin&order=asc": "u2,u1,u3",
		"?sort=email": "u1,u2,u3", "?sort=email&order=desc": "u3,u2,u1", "?sort=requests": "u1,u2,u3", "?sort=cost": "u2,u1,u3", "?sort=cacheRead": "u1,u2,u3",
		"?sort=input": "u2,u1,u3", "?sort=output": "u1,u2,u3", "?sort=cacheWrite": "u1,u2,u3",
	} {
		if got := order(q); got != want {
			t.Fatalf("%s 顺序 %s，应为 %s", q, got, want)
		}
	}
	// 分页与搜索
	pg, pm := list("/users?pageSize=1&page=2")
	if len(pg) != 1 || pg[0]["email"] != "u1@x.com" || pm["total"] != 3.0 || pg[0]["rank"] != 2.0 {
		t.Fatalf("分页: %v %v", pg, pm)
	}
	if pg, _ := list("/users?pageSize=2&page=2"); len(pg) != 1 || pg[0]["email"] != "u3@x.com" {
		t.Fatalf("最后一页: %v", pg)
	}
	if pg, _ := list("/users?page=9"); len(pg) != 0 {
		t.Fatalf("超页应为空: %v", pg)
	}
	if sr, sm := list("/users?q=U1@"); len(sr) != 1 || sr[0]["email"] != "u1@x.com" || !near(rnum(sm["totals"].(map[string]any), "consumedAmount"), 3.5) {
		t.Fatalf("搜索（忽略大小写，合计随过滤）: %v %v", sr, sm["totals"])
	}
	if sr, _ := list("/users?q=%25"); len(sr) != 0 {
		t.Fatalf("通配符不应被当作模式: %v", sr)
	}

	// ---- 单个用户明细：渠道 × 上游模型 × 平台模型 ----
	c, bd := get("/users/"+id1+"/breakdown?recent=2", admin)
	if c != 200 {
		t.Fatalf("breakdown: %d %v", c, bd)
	}
	items := bd["items"].([]any)
	if len(items) != 3 || bd["user"].(map[string]any)["email"] != "u1@x.com" {
		t.Fatalf("明细行数: %v", bd)
	}
	i0, i1, i2 := items[0].(map[string]any), items[1].(map[string]any), items[2].(map[string]any)
	if i0["channelName"] != "t" || i0["upstreamModel"] != "up" || i0["model"] != "m1" || !near(rnum(i0, "consumedAmount"), 2) || !near(rnum(i0, "profitAmount"), 0.6) || rnum(i0, "profitMargin") != 0.6 ||
		rnum(i0, "cacheReadTokens") != 300 || rnum(i0, "freshInputTokens") != 600 {
		t.Fatalf("A/up/m1: %v", i0)
	}
	if i1["channelName"] != "B" || i1["upstreamModel"] != "UP-M2" || rnum(i1, "matchedRequests") != 0 || rnum(i1, "unmatchedRequests") != 1 || !near(rnum(i1, "unmatchedEstimateAmount"), 0.04) ||
		!near(rnum(i1, "profitAmount"), 0.46) || rnum(i1, "matchRate") != 0 {
		t.Fatalf("B/UP-M2/m1: %v", i1)
	}
	if i2["upstreamModel"] != "up2" || i2["model"] != "m2" || !near(rnum(i2, "profitAmount"), 0.25-0.1) {
		t.Fatalf("A/up2/m2: %v", i2)
	}
	btot := bd["total"].(map[string]any)
	if !near(rnum(btot, "consumedAmount"), 3.5) || !near(rnum(btot, "profitAmount"), 1.21) {
		t.Fatalf("明细合计应等于汇总行: %v", btot)
	}
	var itemSum float64
	for _, x := range items {
		itemSum += rnum(x.(map[string]any), "consumedAmount")
	}
	if !near(itemSum, 3.5) {
		t.Fatalf("明细加总 %v", itemSum)
	}
	ser := bd["series"].([]any)
	if len(ser) != 30 || !near(rnum(ser[29].(map[string]any), "consumedAmount"), 3.5) || ser[0].(map[string]any)["profitMargin"] != nil {
		t.Fatalf("按天趋势: %d %v", len(ser), ser[29])
	}
	if rec := bd["recent"].([]any); len(rec) != 2 {
		t.Fatalf("最近请求: %v", rec)
	} else if rr := rec[0].(map[string]any); rr["channelName"] == nil || rr["status"] != "done" {
		t.Fatalf("最近请求字段: %v", rr)
	}
	if c, bd := get("/users/"+id3+"/breakdown?recent=0", admin); c != 200 || len(bd["recent"].([]any)) != 0 || len(bd["items"].([]any)) != 1 {
		t.Fatalf("recent=0: %d %v", c, bd)
	}
	if c, _ := get("/users/00000000-0000-0000-0000-000000000000/breakdown", admin); c != 404 {
		t.Fatalf("不存在的用户应 404: %d", c)
	}
	if c, _ := get("/users/not-a-uuid/breakdown", admin); c != 404 {
		t.Fatalf("非法 id 应 404: %d", c)
	}

	// ---- CSV ----
	cc, raw := e.call("GET", api5+"/platform/revenue/users/export.csv?sort=consumed", admin, nil)
	if cc != 200 || !strings.HasPrefix(string(raw), "\xEF\xBB\xBF用户,") {
		t.Fatalf("csv: %d %q", cc, raw)
	}
	recs, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(raw), "\xEF\xBB\xBF"))).ReadAll()
	if err != nil || len(recs) != 4 || len(recs[0]) != 17 {
		t.Fatalf("csv 解析: %v %v", err, recs)
	}
	want := []string{"u1@x.com", "", "", "3", "1600", "1200", "300", "100", "3.500000", "0.500000", "1", "0.040000", "0.540000", "1.750000", "1.210000", "69.14%", "66.67%"}
	for i, w := range want {
		if i == 2 { // 套餐名取决于默认套餐，不为空即可
			if recs[2][2] == "" {
				t.Fatalf("套餐列为空")
			}
			continue
		}
		if recs[2][i] != w {
			t.Fatalf("csv u1 第 %d 列 %q，应为 %q（%v）", i, recs[2][i], w, recs[2])
		}
	}
	if recs[1][0] != "u2@x.com" || recs[3][15] != "" {
		t.Fatalf("csv 排序 / 空利润率: %v %v", recs[1], recs[3])
	}
	_, raw = e.call("GET", api5+"/platform/revenue/users/export.csv?q=u3", admin, nil)
	if r2, _ := csv.NewReader(strings.NewReader(strings.TrimPrefix(string(raw), "\xEF\xBB\xBF"))).ReadAll(); len(r2) != 2 {
		t.Fatalf("csv 过滤: %q", raw)
	}
	if csvSafe("=cmd") != "'=cmd" || csvSafe("a@b") != "a@b" {
		t.Fatal("csv 公式注入防护")
	}

	// ---- 按模型 ----
	ms, mm := list("/models")
	if len(ms) != 2 || ms[0]["model"] != "m1" || !near(rnum(ms[0], "consumedAmount"), 7) || rnum(ms[0], "requests") != 3 || !near(rnum(mm["total"].(map[string]any), "consumedAmount"), 7.5) {
		t.Fatalf("按模型: %v", ms)
	}
	chs := ms[0]["channels"].([]any)
	if len(chs) != 2 {
		t.Fatalf("m1 渠道分布: %v", chs)
	}
	c0, c1 := chs[0].(map[string]any), chs[1].(map[string]any)
	if c0["channelName"] != "t" || c0["upstreamModel"] != "up" || !near(rnum(c0, "consumedAmount"), 6) || !near(rnum(c0, "profitAmount"), 3-1.4) || c1["channelName"] != "B" || rnum(c1, "unmatchedRequests") != 1 ||
		!near(rnum(c0, "share"), 0.8571) {
		t.Fatalf("m1 渠道: %v / %v", c0, c1)
	}
	if ms, _ := list("/models?q=m2"); len(ms) != 1 || ms[0]["model"] != "m2" || !near(rnum(ms[0], "consumedAmount"), 0.5) || rnum(ms[0], "requests") != 2 {
		t.Fatalf("按模型搜索: %v", ms)
	}

	// ---- 矩阵 ----
	_, mx := get("/matrix", admin)
	cells := mx["cells"].([]any)
	if len(mx["channels"].([]any)) != 2 || len(mx["models"].([]any)) != 2 || len(cells) != 3 {
		t.Fatalf("矩阵: %v", mx)
	}
	_, mx = get("/matrix?limit=1", admin)
	if len(mx["models"].([]any)) != 1 || len(mx["cells"].([]any)) != 2 {
		t.Fatalf("limit=1: %v", mx)
	}
	if ch0 := mx["channels"].([]any)[0].(map[string]any); ch0["channelName"] != "t" || ch0["otherModels"] == nil || !near(rnum(ch0["otherModels"].(map[string]any), "consumedAmount"), 0.5) || !near(rnum(ch0, "consumedAmount"), 6.5) {
		t.Fatalf("其余模型并入 otherModels: %v", ch0)
	}

	// ---- 总览 ----
	ov := func(q string) map[string]any {
		c, m := get("/overview?"+q, admin)
		if c != 200 {
			t.Fatalf("overview: %d %v", c, m)
		}
		return m
	}
	o := ov("fresh=1")
	per := o["periods"].(map[string]any)
	for _, k := range []string{"today", "7d", "30d"} {
		p := per[k].(map[string]any)
		if !near(rnum(p, "consumedAmount"), 7.5) || rnum(p, "activeUsers") != 3 || rnum(p, "requests") != 5 || !near(rnum(p, "profitAmount"), 3.75-1.54) || rnum(p, "cacheReadTokens") != 300 {
			t.Fatalf("总览 %s: %v", k, p)
		}
	}
	osr := o["series"].([]any)
	if len(osr) != 30 || !near(rnum(osr[29].(map[string]any), "consumedAmount"), 7.5) || rnum(osr[0].(map[string]any), "requests") != 0 {
		t.Fatalf("总览趋势: %d", len(osr))
	}
	tp := o["top"].(map[string]any)
	if tu := tp["users"].([]any); len(tu) != 3 || tu[0].(map[string]any)["email"] != "u2@x.com" {
		t.Fatalf("Top 用户: %v", tp["users"])
	}
	if tm := tp["models"].([]any); tm[0].(map[string]any)["model"] != "m1" {
		t.Fatalf("Top 模型: %v", tm)
	}
	if tc := tp["channels"].([]any); tc[0].(map[string]any)["channelName"] != "t" {
		t.Fatalf("Top 渠道: %v", tc)
	}
	codes := func(o map[string]any) map[string]map[string]any {
		out := map[string]map[string]any{}
		for _, a := range o["alerts"].([]any) {
			am := a.(map[string]any)
			out[am["code"].(string)+"|"+am["title"].(string)] = am
		}
		return out
	}
	has := func(o map[string]any, code string) bool {
		for k := range codes(o) {
			if strings.HasPrefix(k, code+"|") {
				return true
			}
		}
		return false
	}
	if !has(o, "unpriced_models") || has(o, "unmatched_high") || has(o, "failure_rate_high") || has(o, "ratio_default") {
		t.Fatalf("初始异常提示: %v", o["alerts"])
	}
	// 英文界面：提示翻成英文，且不与中文共用缓存
	rq := httptest.NewRequest("GET", api5+"/platform/revenue/overview", nil)
	rq.Header.Set("Authorization", "Bearer "+admin)
	rq.Header.Set("Accept-Language", "en-US")
	rw := httptest.NewRecorder()
	e.srv.Config.Handler.ServeHTTP(rw, rq)
	if b := rw.Body.String(); rw.Header().Get("X-Cache") != "miss" || !strings.Contains(b, "Some enabled models have no price") || strings.Contains(b, "单价为 0") {
		t.Fatalf("英文提示: %s %s", rw.Header().Get("X-Cache"), b)
	}
	// 短期缓存：不带 fresh 时拿到旧值；fresh=1 刷新
	insUsage(t, e, usageIns{user: id3, model: "m2", ch: chA, up: "up2", cost: 1_000_000, upc: 1})
	if p := ovMap(ov("")).get7(t); !near(p, 7.5) {
		t.Fatalf("缓存内应返回旧值: %v", p)
	}
	if p := ovMap(ov("fresh=1")).get7(t); !near(p, 8.5) {
		t.Fatalf("fresh 应刷新: %v", p)
	}
	// 未匹配多、失败多、渠道余额低
	for i := 0; i < 20; i++ {
		insUsage(t, e, usageIns{user: id3, model: "m2", ch: chA, up: "up2", cost: 1000, status: "error"})
	}
	snap := func(ch string, bal float64) {
		if _, err := e.s.DB.Exec(ctx, `UPDATE channels SET upstream_balance=jsonb_build_object('balance',$2::float8,'currency','CNY','fetchedAt','2026-01-01T00:00:00Z') WHERE id=$1`, ch, bal); err != nil {
			t.Fatal(err)
		}
	}
	snap(chA, 0)
	snap(chB, 0.2)
	o = ov("fresh=1&top=30d")
	if !has(o, "unmatched_high") || !has(o, "failure_rate_high") || o["top"].(map[string]any)["period"] != "30d" {
		t.Fatalf("异常提示: %v", o["alerts"])
	}
	var gotA, gotB string
	for _, a := range o["alerts"].([]any) {
		am := a.(map[string]any)
		if am["code"] == "channel_balance_low" {
			if strings.Contains(am["title"].(string), "「t」") {
				gotA = am["level"].(string)
			} else if strings.Contains(am["title"].(string), "「B」") {
				gotB = am["level"].(string)
			}
		}
	}
	if gotA != "danger" || gotB != "warn" {
		t.Fatalf("渠道余额提示: A=%q B=%q %v", gotA, gotB, o["alerts"])
	}

	// ---- 参数与权限 ----
	for _, q := range []string{
		"/users?sort=bad", "/users?order=up", "/users?pageSize=0", "/users?pageSize=201", "/users?page=0", "/users?from=2026-13-01", "/users?from=2026-02-01&to=2026-01-01",
		"/users/export.csv?sort=bad", "/users/" + id1 + "/breakdown?recent=101", "/users/" + id1 + "/breakdown?to=x", "/models?limit=0", "/models?from=bad", "/matrix?limit=0", "/matrix?limit=101", "/overview?top=year",
	} {
		if c, _ := get(q, admin); c != 400 {
			t.Fatalf("%s 应 400: %d", q, c)
		}
	}
	for _, p := range []string{"/users", "/users/export.csv", "/users/" + id1 + "/breakdown", "/models", "/matrix", "/overview"} {
		if c, _ := get(p, u1); c != 403 {
			t.Fatalf("%s 普通用户应 403: %d", p, c)
		}
		if c, _ := e.call("GET", api5+"/platform/revenue"+p, "", nil); c != 401 {
			t.Fatalf("%s 未登录应 401: %d", p, c)
		}
	}
}

type ovMap map[string]any

func (m ovMap) get7(t *testing.T) float64 {
	return rnum(m["periods"].(map[string]any)["7d"].(map[string]any), "consumedAmount")
}

// 时间范围边界：北京时间 00:00:00 属于当天，前一秒属于前一天；含首尾两天。
func TestRevenueUsersRangeBoundary(t *testing.T) {
	e, chA, admin := m5Setup(t)
	u1 := extUser(t, e, admin, "u1@x.com")
	id1 := ruID(e, u1)
	now := time.Now().In(cnZone)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, cnZone)
	before, at := start.Add(-time.Second), start
	insUsage(t, e, usageIns{user: id1, model: "m1", ch: chA, up: "up", cost: 1_000_000, upc: 1, at: &before})
	insUsage(t, e, usageIns{user: id1, model: "m1", ch: chA, up: "up", cost: 2_000_000, upc: 1, at: &at})
	day := func(t time.Time) string { return t.Format("2006-01-02") }
	consumed := func(from, to string) float64 {
		c, b := e.call("GET", api5+"/platform/revenue/users?from="+from+"&to="+to, admin, nil)
		if c != 200 {
			t.Fatalf("%d %s", c, b)
		}
		d := jsonOf[struct{ Data []map[string]any }](b).Data
		if len(d) == 0 {
			return 0
		}
		return rnum(d[0], "consumedAmount")
	}
	today, yest := day(start), day(start.AddDate(0, 0, -1))
	if v := consumed(today, today); !near(v, 2) {
		t.Fatalf("今天应只含 00:00:00 的一条: %v", v)
	}
	if v := consumed(yest, yest); !near(v, 1) {
		t.Fatalf("昨天应含 23:59:59 的一条: %v", v)
	}
	if v := consumed(yest, today); !near(v, 3) {
		t.Fatalf("含首尾: %v", v)
	}
	if v := consumed(day(start.AddDate(0, 0, 1)), day(start.AddDate(0, 0, 1))); v != 0 {
		t.Fatalf("明天无数据: %v", v)
	}
	c, b := e.call("GET", api5+"/platform/revenue/users/"+id1+"/breakdown?from="+yest+"&to="+today, admin, nil)
	ser := jsonOf[struct{ Series []map[string]any }](b).Series
	if c != 200 || len(ser) != 2 || !near(rnum(ser[0], "consumedAmount"), 1) || !near(rnum(ser[1], "consumedAmount"), 2) {
		t.Fatalf("按天边界: %d %v", c, ser)
	}
}
