package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// ---------- 纯函数 ----------

func logItem(id int, typ int, model string, quota float64, prompt, completion int, createdAt int64, other map[string]any) map[string]any {
	o, _ := json.Marshal(other)
	raw, _ := json.Marshal(map[string]any{"id": id, "type": typ, "model_name": model, "quota": quota, "prompt_tokens": prompt, "completion_tokens": completion, "created_at": createdAt, "other": string(o)})
	var m map[string]any // 和真实响应一样，数字都是 float64
	_ = json.Unmarshal(raw, &m)
	return m
}

func TestParseLogItems(t *testing.T) {
	items := []map[string]any{
		// 很便宜：日志里 quota 取整成 0，用倍率重算小数额度 (9 + 2×4) × 0.05 × 0.1 = 0.085
		logItem(1, 2, "gpt-4.1-nano", 0, 9, 2, 100, map[string]any{"request_id": "r1", "model_ratio": 0.05, "completion_ratio": 4, "group_ratio": 0.1, "model_price": -1, "cache_tokens": 0, "user_group_ratio": -1}),
		// 额度较大：直接用日志里的整数，不重算
		logItem(2, 2, "m", 7000, 1000, 100, 100, map[string]any{"request_id": "r2", "model_ratio": 1, "completion_ratio": 4, "group_ratio": 0.5, "model_price": -1}),
		// 按次计价（图片）：0.15 × 500000 × 0.26471 = 19853，没有分组倍率记录
		logItem(3, 2, "img", 19853, 53, 1290, 100, map[string]any{"request_id": "r3", "model_price": 0.15, "group_ratio": 0.26471}),
		// 重算结果和日志对不上（含缓存创建等附加项）：不采用重算
		logItem(4, 2, "m", 10, 100, 100, 100, map[string]any{"request_id": "r4", "model_ratio": 1, "completion_ratio": 4, "group_ratio": 0.5, "model_price": -1}),
		// 错误日志不是消费
		logItem(5, 5, "m", 0, 0, 0, 100, map[string]any{"request_id": "r5"}),
	}
	got := parseLogItems(items)
	if len(got) != 4 {
		t.Fatalf("应只保留消费日志: %+v", got)
	}
	if !near(got[0].Quota, 0.085) || got[0].GroupRatio != 0.1 || got[0].RequestID != "r1" {
		t.Errorf("小额度应重算: %+v", got[0])
	}
	if got[1].Quota != 7000 || got[1].GroupRatio != 0.5 {
		t.Errorf("大额度用日志整数: %+v", got[1])
	}
	if got[2].Quota != 19853 || got[2].GroupRatio != 0 {
		t.Errorf("按次计价不记分组倍率: %+v", got[2])
	}
	if got[3].Quota != 10 {
		t.Errorf("对不上不采用重算: %+v", got[3])
	}
	// 0.085 额度 = 0.085/500000 美元 × 7.2 × 1e6 ≈ 1.22 微单位
	if m := upstreamMicro(got[0].Quota, 7.2); m != 1 {
		t.Errorf("upstreamMicro = %d", m)
	}
	if pg, msg := parseLogPage([]byte(`{"success":true,"data":[{"id":1}]}`)); pg == nil || len(pg.Items) != 1 {
		t.Errorf("One API 的数组格式: %v %s", pg, msg)
	}
	if pg, msg := parseLogPage([]byte(`{"success":false,"message":"record not found"}`)); pg != nil || msg != "record not found" {
		t.Errorf("失败应带上游消息: %v %s", pg, msg)
	}
}

func TestMatchLogs(t *testing.T) {
	now := time.Now()
	logs := []upLog{
		{ID: 1, RequestID: "A", Model: "m", Quota: 10, Prompt: 100, Completion: 20, CreatedAt: now.Unix()},
		{ID: 2, RequestID: "B", Model: "m", Quota: 20, Prompt: 100, Completion: 20, CreatedAt: now.Add(-time.Minute).Unix()},
		{ID: 3, RequestID: "C", Model: "m", Quota: 30, Prompt: 50, Completion: 5, CreatedAt: now.Unix()},
		{ID: 4, RequestID: "D", Model: "m", Quota: 40, Prompt: 7, Completion: 7, CreatedAt: now.Unix()},
		{ID: 5, RequestID: "E", Model: "other-model", Quota: 50, Prompt: 100, Completion: 20, CreatedAt: now.Unix()},
	}
	recs := []pendingRec{
		{ID: 1, CreatedAt: now, Model: "m", In: 100, Out: 20, ReqIDs: "zz|A"}, // 第二个候选命中 A
		{ID: 2, CreatedAt: now, Model: "M", In: 100, Out: 20},                 // 没有请求 ID：近似，A 已被占用 → B（模型名忽略大小写）
		{ID: 3, CreatedAt: now, Model: "m", In: 100, Out: 21},                 // tokens 对不上：不匹配
		{ID: 4, CreatedAt: now.Add(-time.Hour), Model: "m", In: 50, Out: 5},   // 时间差太大：不匹配
		{ID: 5, CreatedAt: now, Model: "m", In: 50, Out: 5, ReqIDs: "nope"},   // 请求 ID 找不到，退回近似 → C
		{ID: 6, CreatedAt: now, Model: "m", In: 7, Out: 7, ReqIDs: "D,nope2"}, // 多轮调用有一轮找不到：整体不匹配
		{ID: 7, CreatedAt: now, Model: "m", In: 100, Out: 20, ReqIDs: "A"},    // A 已被记录 1 占用
	}
	ms := matchLogs(recs, logs, map[string]bool{}, 3*time.Minute)
	by := map[int64]costMatch{}
	for _, m := range ms {
		by[m.RecID] = m
	}
	if len(ms) != 3 || by[1].Kind != "exact" || by[1].Quota != 10 || by[1].ReqIDs != "A" {
		t.Fatalf("记录 1 应精确匹配 A: %+v", ms)
	}
	if by[2].Kind != "approx" || by[2].Quota != 20 {
		t.Errorf("记录 2 应近似匹配 B: %+v", by[2])
	}
	if by[5].Kind != "approx" || by[5].Quota != 30 {
		t.Errorf("记录 5 应退回近似匹配 C: %+v", by[5])
	}
	for _, id := range []int64{3, 4, 6, 7} {
		if _, ok := by[id]; ok {
			t.Errorf("记录 %d 不应匹配: %+v", id, by[id])
		}
	}
	// 已经被别的记录占用的请求 ID 不再使用
	ms = matchLogs(recs[:1], logs, map[string]bool{"A": true}, 3*time.Minute)
	if len(ms) != 1 || ms[0].Kind != "approx" || ms[0].Quota != 20 {
		t.Errorf("A 被占用后应退回近似匹配 B: %+v", ms)
	}
	// 多轮调用全部找到：额度相加，分组倍率按额度加权
	logs2 := []upLog{{ID: 1, RequestID: "x1", Quota: 10, GroupRatio: 1}, {ID: 2, RequestID: "x2", Quota: 30, GroupRatio: 0.5}}
	ms = matchLogs([]pendingRec{{ID: 9, CreatedAt: now, ReqIDs: "x1,x2"}}, logs2, nil, time.Minute)
	if len(ms) != 1 || ms[0].Quota != 40 || !near(ms[0].GroupRatio, 0.625) || ms[0].ReqIDs != "x1,x2" {
		t.Errorf("多轮: %+v", ms)
	}
}

func TestTrueUpTarget(t *testing.T) {
	if trueUpTarget(360, 252, 1.5) != 378 || trueUpTarget(360, 126, 1.5) != 189 {
		t.Error("补正金额 = 上游花费 × markup")
	}
	if trueUpTarget(360, 0, 1) != 1 { // 上游取整成 0 也至少 1 微单位
		t.Error("至少 1 微单位")
	}
	if trueUpTarget(0, 500, 2) != 0 { // 本平台免费的模型不补正
		t.Error("免费模型不补正")
	}
}

func TestComputeActual(t *testing.T) {
	up := &upItem{Name: "m", Kind: "chat", In: 4.2, Out: 16.8, HasPrice: true}
	cur := curPrice{InputPerM: 2, OutputPerM: 8}
	o := actualOpts{Days: 7, Threshold: 0.1, Markup: 1.5}
	// 三条记录：上游花费 252 / 504 / 126 微单位，分组倍率 0.5 / 1 / 0.25 → 有效倍率 882 ÷ 1512
	a := &actualAgg{Samples: 3, In: 300, Out: 60, UpMicro: 882, ListMicro: 1080, RatioN: 3, RatioUpMicro: 882, BaseMicro: 1512}
	ap := computeActual(a, up, 1, cur, o)
	if ap == nil || ap.Basis != "ratio" || !ap.Usable || ap.EffectiveRatio == nil || !near(*ap.EffectiveRatio, 0.583333) {
		t.Fatalf("ratio: %+v", ap)
	}
	if !near(*ap.InputPerM, 2.45) || !near(*ap.OutputPerM, 9.8) || ap.CacheReadPerM != nil {
		t.Errorf("实际单价: %v %v", *ap.InputPerM, *ap.OutputPerM)
	}
	// 公示综合价 (300×4.2+60×16.8)/360 = 6.3；实际 882×1.5/360 = 3.675 → −41.67%
	if !near(ap.PublishedBlend, 6.3) || !near(ap.BlendedPerM, 3.675) || ap.DiffPublished > -0.41 || ap.DiffPublished < -0.42 || !ap.Flagged {
		t.Errorf("对比: %+v", ap)
	}
	// 阈值放宽到 50% 就不标红
	o2 := o
	o2.Threshold = 0.5
	if computeActual(a, up, 1, cur, o2).Flagged {
		t.Error("差异未超过阈值不应标红")
	}
	// 公示价所用分组倍率 0.5 时，实际单价按 有效倍率 ÷ 0.5 缩放
	up2 := &upItem{In: 2.1, Out: 8.4, HasPrice: true}
	if ap2 := computeActual(a, up2, 0.5, cur, o); !near(*ap2.InputPerM, 2.45) {
		t.Errorf("按公示分组倍率折算: %v", *ap2.InputPerM)
	}
	// 样本太少：不可用于覆盖
	a2 := *a
	a2.Samples, a2.RatioN = 2, 2
	if ap3 := computeActual(&a2, up, 1, cur, o); ap3.Usable || ap3.Note == "" {
		t.Errorf("样本不足: %+v", ap3)
	}
	// 没有分组倍率：只给综合单价
	a3 := &actualAgg{Samples: 5, In: 300, Out: 60, UpMicro: 882}
	if ap4 := computeActual(a3, up, 1, cur, o); ap4.Basis != "blended" || ap4.Usable || ap4.InputPerM != nil || ap4.BlendedPerM == 0 || ap4.Note == "" {
		t.Errorf("blended: %+v", ap4)
	}
	if computeActual(nil, up, 1, cur, o) != nil {
		t.Error("没有样本应为 nil")
	}
}

func TestValidateBillingCostBasis(t *testing.T) {
	norm, msg := validateBilling([]byte(`{"costBasis":"upstream"}`))
	if msg != "" || !strings.Contains(string(norm), `"costBasis":"upstream"`) {
		t.Fatalf("upstream: %s %s", norm, msg)
	}
	if _, msg := validateBilling([]byte(`{"costBasis":"x"}`)); msg == "" {
		t.Fatal("非法口径应报错")
	}
	// 没给 costBasis 时沿用原来的值
	norm, _ = validateBillingKeep([]byte(`{"usdRate":7}`), costBasisUpstream, usdRateFixed)
	if !strings.Contains(string(norm), `"costBasis":"upstream"`) {
		t.Fatalf("应沿用 upstream: %s", norm)
	}
	norm, _ = validateBilling([]byte(`{"usdRate":7}`))
	if !strings.Contains(string(norm), `"costBasis":"list"`) {
		t.Fatalf("默认 list: %s", norm)
	}
}

func TestRequestIDsOf(t *testing.T) {
	h := http.Header{}
	h.Set("X-Api-Request-Id", "api-1")
	h.Set("X-Oneapi-Request-Id", "one-1")
	h.Set("X-Request-Id", "azure")
	h.Set("X-New-Api-Request-Id", "one-1")
	got := gateway.RequestIDsOf(h)
	if strings.Join(got, "|") != "one-1|api-1" {
		t.Fatalf("候选 ID: %v", got)
	}
	// 密钥所在的 URL 查询串不能出现在错误信息里
	if stripQuery("https://x.test/api/log/token?key=sk-secret&p=1") != "https://x.test/api/log/token" {
		t.Fatal("stripQuery")
	}
}

// ---------- 假上游 ----------

type fakeLogAPI struct {
	mu         sync.Mutex
	logs       []map[string]any
	tokenOK    bool // /api/log/token 是否可用
	selfOK     bool // /api/log/self 是否可用
	chatN      int
	hits       map[string]int
	selfHeader http.Header
}

func (f *fakeLogAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hits == nil {
		f.hits = map[string]int{}
	}
	f.hits[r.URL.Path]++
	switch r.URL.Path {
	case "/v1/chat/completions":
		f.chatN++
		w.Header().Set("X-Oneapi-Request-Id", fmt.Sprintf("one-%d", f.chatN))
		w.Header().Set("X-Api-Request-Id", fmt.Sprintf("api-%d", f.chatN))
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "content": "ok"}}},
			"usage": map[string]any{"prompt_tokens": 100, "completion_tokens": 20}})
	case "/api/log/token":
		if !f.tokenOK || r.URL.Query().Get("key") != "sk-up" {
			writeJSON(w, 200, map[string]any{"success": false, "message": "record not found"})
			return
		}
		f.page(w, r, 1000)
	case "/api/log/self":
		f.selfHeader = r.Header.Clone()
		if !f.selfOK || r.Header.Get("Authorization") != "Bearer admin-tok" {
			writeJSON(w, 200, map[string]any{"success": false, "message": "无权进行此操作，access token 无效"})
			return
		}
		f.page(w, r, 100)
	case "/api/pricing":
		writeJSON(w, 200, map[string]any{"success": true, "data": []any{map[string]any{"model_name": "up-cm", "quota_type": 0, "model_ratio": 0.2, "completion_ratio": 4, "enable_groups": []string{"g1"}}},
			"group_ratio": map[string]float64{"g1": 1, "g2": 0.5}})
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeLogAPI) page(w http.ResponseWriter, r *http.Request, max int) {
	p, _ := strconv.Atoi(r.URL.Query().Get("p"))
	size, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
	if p < 1 {
		p = 1
	}
	if size < 1 || size > max {
		size = max
	}
	since, _ := strconv.ParseInt(r.URL.Query().Get("start_timestamp"), 10, 64)
	var all []map[string]any
	for _, it := range f.logs {
		if int64(fnum(it, "created_at")) >= since {
			all = append(all, it)
		}
	}
	lo, hi := (p-1)*size, min(len(all), p*size)
	items := []map[string]any{}
	if lo < len(all) {
		items = all[lo:hi]
	}
	writeJSON(w, 200, map[string]any{"success": true, "data": map[string]any{"items": items, "total": len(all), "page": p, "page_size": size}})
}

func (f *fakeLogAPI) addLog(item map[string]any) {
	f.mu.Lock()
	f.logs = append(f.logs, item)
	f.mu.Unlock()
}

// 一条典型的上游消费日志：100 输入 + 20 输出 = (100 + 20×4) × 0.2 × gr 额度。
func tokLog(id int, rid string, gr float64, at int64) map[string]any {
	q := 180 * 0.2 * gr
	return logItem(id, 2, "up-cm", float64(int(q+0.5)), 100, 20, at, map[string]any{"request_id": rid, "model_ratio": 0.2, "completion_ratio": 4, "group_ratio": gr, "model_price": -1, "user_group_ratio": -1})
}

// ---------- 端到端 ----------

func TestUpstreamCostSync(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	db := e.s.DB
	fake := &fakeLogAPI{tokenOK: true} // 阶段一：管理令牌的 log/self 不可用 → 回退到 Key 的 log/token
	up := httptest.NewServer(fake)
	defer up.Close()

	if c, b := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7}); c != 204 {
		t.Fatalf("billing: %d %s", c, b)
	}
	c, b := e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "cost", "baseUrl": up.URL + "/v1", "keys": []string{"sk-up"},
		"upstreamType": "newapi", "upstreamToken": "admin-tok", "upstreamUserId": "42", "syncSettings": map[string]any{"group": "g1", "markup": 1.5}})
	if c != 201 {
		t.Fatalf("建渠道: %d %s", c, b)
	}
	chID := jsonOf[struct{ ID string }](b).ID
	if c, b := e.call("POST", api5+"/platform/models", admin, map[string]any{"slug": "cm", "channelId": chID, "upstreamName": "up-cm", "priceInputPerM": 2, "priceOutputPerM": 8}); c != 201 {
		t.Fatalf("建模型: %d %s", c, b)
	}
	user := extUser(t, e, admin, "b@x.com")
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil))).ID
	redeemAmount(t, e, admin, user, map[string]any{"amount": 5})
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user, map[string]any{"name": "cli"}))).Key
	chat := func(k string) {
		t.Helper()
		if c, b := e.call("POST", "/v1/chat/completions", k, map[string]any{"model": "cm", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}); c != 200 {
			t.Fatalf("/v1: %d %s", c, b)
		}
	}
	// 回填前先让记录“老”一点（同步只处理 3 秒前的记录）
	age := func() {
		_, _ = db.Exec(ctx, `UPDATE usage_records SET created_at = created_at - interval '1 minute' WHERE channel_id IS NOT NULL AND upstream_cost_micro IS NULL AND created_at > now() - interval '30 seconds'`)
	}
	ago := func() int64 { return time.Now().Add(-time.Minute).Unix() }
	type rec struct {
		ID                      int64
		Cost, List, Charged, TU int64
		Up                      *int64
		Match, ReqIDs, UpModel  string
		Credits                 int64
	}
	recs := func() []rec {
		rows, err := db.Query(ctx, `SELECT id, cost_micro, COALESCE(list_cost_micro,-1), charged_micro, true_up_micro, upstream_cost_micro, upstream_match, upstream_request_id, upstream_model, credits
			FROM usage_records WHERE user_id=$1 ORDER BY id`, uid)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []rec
		for rows.Next() {
			var r rec
			if err := rows.Scan(&r.ID, &r.Cost, &r.List, &r.Charged, &r.TU, &r.Up, &r.Match, &r.ReqIDs, &r.UpModel, &r.Credits); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	sync := func() costSyncResult {
		t.Helper()
		c, b := e.call("POST", api5+"/platform/channels/"+chID+"/upstream/costs/sync", admin, nil)
		if c != 200 {
			t.Fatalf("同步实际花费: %d %s", c, b)
		}
		return jsonOf[costSyncResult](b)
	}

	// ===== 阶段一：list 口径，用 Key 读 /api/log/token =====
	before := e.s.balanceMicro(ctx, uid)
	chat(key)
	chat(key)
	chat(key)
	rs := recs()
	if len(rs) != 3 {
		t.Fatalf("应有 3 条用量: %+v", rs)
	}
	// 请求时记下渠道、上游模型名、请求 ID 候选（响应头）
	if rs[0].UpModel != "up-cm" || rs[0].ReqIDs != "one-1|api-1" || rs[1].ReqIDs != "one-2|api-2" || rs[0].Cost != 360 || rs[0].List != 360 || rs[0].Charged != 360 {
		t.Fatalf("记录上游信息: %+v", rs[0])
	}
	var chanOfRec string
	_ = db.QueryRow(ctx, `SELECT channel_id::text FROM usage_records WHERE id=$1`, rs[0].ID).Scan(&chanOfRec)
	if chanOfRec != chID {
		t.Fatalf("channel_id = %s", chanOfRec)
	}
	age()
	if fake.hits["/api/log/self"] != 0 {
		t.Fatalf("阶段一不应已读过 log/self: %v", fake.hits)
	}
	// 日志：1 按 one-1 精确（gr 0.5 → 额度 18）；2 只有 api-2 候选命中（gr 1 → 36）；3 请求 ID 不同，靠模型 + tokens + 时间近似（gr 0.25 → 9）
	fake.addLog(tokLog(11, "one-1", 0.5, ago()))
	fake.addLog(tokLog(12, "api-2", 1, ago()))
	fake.addLog(tokLog(13, "zzz-3", 0.25, ago()))
	// 干扰项：错误日志、输入 tokens 对不上的消费日志
	fake.addLog(logItem(14, 5, "up-cm", 0, 0, 0, ago(), map[string]any{"request_id": "err"}))
	fake.addLog(logItem(15, 2, "up-cm", 99, 101, 20, ago(), map[string]any{"request_id": "other"}))

	res := sync()
	if res.Source != "token_key" || res.Pending != 3 || res.Matched != 3 || res.Exact != 2 || res.Approx != 1 || res.Unmatched != 0 || res.Logs != 4 || res.TrueUps != 0 || res.Basis != "list" {
		t.Fatalf("同步结果: %+v", res)
	}
	rs = recs()
	// 额度 18 / 36 / 9 → ÷500000 × 7 × 1e6 = 252 / 504 / 126 微单位
	wantUp := []int64{252, 504, 126}
	wantMatch := []string{"exact", "exact", "approx"}
	for i, r := range rs {
		if r.Up == nil || *r.Up != wantUp[i] || r.Match != wantMatch[i] || r.Cost != 360 || r.Charged != 360 || r.TU != 0 {
			t.Fatalf("list 口径记录 %d: %+v", i, r)
		}
	}
	if rs[0].ReqIDs != "one-1" || rs[1].ReqIDs != "api-2" || rs[2].ReqIDs != "zzz-3" {
		t.Fatalf("匹配后应记下日志里的请求 ID: %v %v %v", rs[0].ReqIDs, rs[1].ReqIDs, rs[2].ReqIDs)
	}
	if bal := e.s.balanceMicro(ctx, uid); bal != before-3*360 {
		t.Fatalf("list 口径不应改余额: %d", bal)
	}
	// 幂等：再同步一次，没有待匹配的了
	if again := sync(); again.Pending != 0 || again.Matched != 0 {
		t.Fatalf("重复同步: %+v", again)
	}
	var nUpAudit int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='channel.upstream_cost_sync'`).Scan(&nUpAudit)
	if nUpAudit != 1 {
		t.Fatalf("匹配到才写审计，且只写一次: %d", nUpAudit)
	}

	// 价格预览：实际折算价（最近 7 天 3 条样本）
	pv := jsonOf[struct {
		Data       []map[string]any
		ActualDays int
		Threshold  float64
		CostBasis  string
	}](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview", admin, nil)))
	if pv.ActualDays != 7 || pv.Threshold != 0.1 || pv.CostBasis != "list" || len(pv.Data) != 1 {
		t.Fatalf("预览: %+v", pv)
	}
	row := pv.Data[0]
	act := row["actual"].(map[string]any)
	// 公示价（g1 倍率 1，markup 1.5）：输入 0.2×2×1.5×7 = 4.2，输出 16.8；实际有效倍率 882÷1512
	if !near(row["upstream"].(map[string]any)["inputPerM"].(float64), 4.2) || act["basis"] != "ratio" || act["usable"] != true || act["flagged"] != true || act["samples"] != 3.0 ||
		!near(act["inputPerM"].(float64), 2.45) || !near(act["outputPerM"].(float64), 9.8) || !near(act["effectiveRatio"].(float64), 0.583333) {
		t.Fatalf("实际折算价: %v", act)
	}
	// 阈值放宽 → 不标红；参数非法 → 400
	pv2 := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview?threshold=0.5&actualDays=30", admin, nil)))
	if pv2.Data[0]["actual"].(map[string]any)["flagged"] != false {
		t.Fatalf("阈值 50%% 不应标红: %v", pv2.Data[0]["actual"])
	}
	if c, _ := e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/preview?actualDays=0", admin, nil); c != 400 {
		t.Fatalf("actualDays 非法应 400: %d", c)
	}
	// 应用（不用实际价）：overwrite 写公示价 4.2；再用实际折算价覆盖 → 2.45
	mprice := func() float64 {
		var v float64
		_ = db.QueryRow(ctx, `SELECT price_input_per_m::float8 FROM models WHERE slug='cm'`).Scan(&v)
		return v
	}
	e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite", "applyToSellPrice": true})
	if !near(mprice(), 4.2) {
		t.Fatalf("公示价应用: %v", mprice())
	}
	if c, b := e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite", "useActual": true, "actualDays": 400}); c != 400 {
		t.Fatalf("actualDays 非法应 400: %d %s", c, b)
	}
	res2 := jsonOf[applyResult](mustBody(e.call("POST", api5+"/platform/channels/"+chID+"/upstream/pricing/apply", admin, map[string]any{"mode": "overwrite", "useActual": true, "applyToSellPrice": true})))
	if res2.Updated != 1 || !near(mprice(), 2.45) {
		t.Fatalf("用实际折算价覆盖: %+v %v", res2, mprice())
	}
	e.call("PATCH", api5+"/platform/models/"+modelIDOf(t, e, admin, "cm"), admin, map[string]any{"priceInputPerM": 2, "priceOutputPerM": 8, "priceCacheReadPerM": nil, "priceCacheWritePerM": nil})
	// 对账（list 口径）：3 条全匹配，公示价估算 1080 对实际 882
	ov := jsonOf[struct {
		CostBasis        string
		UpstreamBalances []map[string]any
	}](mustBody(e.call("GET", api5+"/platform/billing/overview?days=7", admin, nil)))
	var rc map[string]any
	for _, x := range ov.UpstreamBalances {
		if x["channelId"] == chID {
			rc, _ = x["reconcile"].(map[string]any)
		}
	}
	if rc == nil || rc["totalRequests"] != 3.0 || rc["matchedRequests"] != 3.0 || rc["exactRequests"] != 2.0 || rc["approxRequests"] != 1.0 || rc["matchRate"] != 1.0 ||
		!near(rc["upstreamCostAmount"].(float64), 0.000882) || !near(rc["billedAmount"].(float64), 0.00108) || !near(rc["diffAmount"].(float64), 0.000198) ||
		!near(rc["listEstimateAmount"].(float64), 0.00108) || rc["trueUpAmount"] != 0.0 || ov.CostBasis != "list" {
		t.Fatalf("对账: %v", rc)
	}

	// ===== 阶段二：upstream 口径，管理令牌的 /api/log/self 优先（Key 的 log/token 也不可用）=====
	if c, b := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7, "costBasis": "upstream"}); c != 204 {
		t.Fatalf("切口径: %d %s", c, b)
	}
	// 只改币种汇率、不带 costBasis 时沿用 upstream
	if c, _ := e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7}); c != 204 || e.s.billingCfg(ctx).CostBasis != "upstream" {
		var raw string
		_ = db.QueryRow(ctx, `SELECT value::text FROM settings WHERE key='billing'`).Scan(&raw)
		t.Fatalf("不带 costBasis 应沿用: %s %s", e.s.billingCfg(ctx).CostBasis, raw)
	}
	fake.mu.Lock()
	fake.tokenOK, fake.selfOK = false, true
	fake.mu.Unlock()
	bal0 := e.s.balanceMicro(ctx, uid)
	chat(key)
	chat(key)
	chat(key)
	age()
	fake.addLog(tokLog(21, "one-4", 0.5, ago()))  // 252
	fake.addLog(tokLog(22, "one-5", 1, ago()))    // 504
	fake.addLog(tokLog(23, "one-6", 0.25, ago())) // 126
	res = sync()
	if res.Source != "log_self" || res.Matched != 3 || res.Exact != 3 || res.TrueUps != 3 || res.Basis != "upstream" {
		t.Fatalf("upstream 口径同步: %+v", res)
	}
	if h := fake.selfHeader; h.Get("Authorization") != "Bearer admin-tok" || h.Get("New-Api-User") != "42" {
		t.Fatalf("log/self 请求头: %v", h)
	}
	rs = recs()[3:]
	// 补正后金额 = 上游实际 × markup 1.5：378 / 756 / 189（原 360），差额 +18 / +396 / −171
	wantCost, wantTU := []int64{378, 756, 189}, []int64{18, 396, -171}
	var sumTU int64
	for i, r := range rs {
		if r.Cost != wantCost[i] || r.TU != wantTU[i] || r.List != 360 || r.Charged != wantCost[i] || r.Up == nil || *r.Up != wantUp[i] || r.Credits != 0 {
			t.Fatalf("补正后记录 %d: %+v", i, r)
		}
		sumTU += r.TU
	}
	if bal := e.s.balanceMicro(ctx, uid); bal != bal0-3*360-sumTU {
		t.Fatalf("余额应补收差额 %d: 前 %d 后 %d", sumTU, bal0, bal)
	}
	var nTU int
	var tuSum int64
	_ = db.QueryRow(ctx, `SELECT count(*), COALESCE(sum(delta_micro),0) FROM credit_ledger WHERE user_id=$1 AND reason='usage_trueup'`, uid).Scan(&nTU, &tuSum)
	if nTU != 3 || tuSum != -sumTU {
		t.Fatalf("补正流水: %d 条，合计 %d", nTU, tuSum)
	}
	var detail []byte
	_ = db.QueryRow(ctx, `SELECT detail FROM audit_logs WHERE action='channel.upstream_cost_sync' ORDER BY id DESC LIMIT 1`).Scan(&detail)
	if !strings.Contains(string(detail), `"trueUps": 3`) || strings.Contains(string(detail), "sk-up") || strings.Contains(string(detail), "admin-tok") {
		t.Fatalf("审计: %s", detail)
	}
	// 幂等：再同步不会二次补正
	if again := sync(); again.Pending != 0 || again.TrueUps != 0 {
		t.Fatalf("重复同步: %+v", again)
	}
	if bal := e.s.balanceMicro(ctx, uid); bal != bal0-3*360-sumTU {
		t.Fatalf("重复同步不应再改余额: %d", bal)
	}
	if got := recs()[3:]; got[0].Cost != 378 || got[1].TU != 396 {
		t.Fatalf("重复同步不应改记录: %+v", got)
	}
	// 阶段一的记录（list 口径下匹配的）不会被追溯补正
	if r0 := recs()[0]; r0.Cost != 360 || r0.TU != 0 {
		t.Fatalf("list 口径下已匹配的记录不应被追溯补正: %+v", r0)
	}
	// 匹配不到日志的记录保持预估值
	chat(key)
	age()
	res = sync()
	if res.Pending != 1 || res.Matched != 0 || res.Unmatched != 1 {
		t.Fatalf("没有日志: %+v", res)
	}
	if r := recs()[6]; r.Up != nil || r.Cost != 360 || r.TU != 0 || r.Match != "" {
		t.Fatalf("匹配不到的记录保持预估值: %+v", r)
	}
	// 对账里匹配率 = 6/7
	ov = jsonOf[struct {
		CostBasis        string
		UpstreamBalances []map[string]any
	}](mustBody(e.call("GET", api5+"/platform/billing/overview?days=7", admin, nil)))
	for _, x := range ov.UpstreamBalances {
		if x["channelId"] == chID {
			rc, _ = x["reconcile"].(map[string]any)
		}
	}
	if rc == nil || rc["totalRequests"] != 7.0 || rc["matchedRequests"] != 6.0 || !near(rc["matchRate"].(float64), 6.0/7) || rc["trueUpAmount"] != 0.000243 || ov.CostBasis != "upstream" {
		t.Fatalf("对账（upstream）: %v", rc)
	}

	// ===== 阶段三：套餐窗口内只记用量不扣余额；补正后窗口占用随之变化，余额不动 =====
	if c, b := e.call("POST", api5+"/platform/plans", admin, map[string]any{"name": "Win", "isDefault": true, "limit5hAmount": 100}); c != 201 {
		t.Fatalf("建套餐: %d %s", c, b)
	}
	user2 := extUser(t, e, admin, "c@x.com")
	uid2 := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user2, nil))).ID
	key2 := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user2, map[string]any{"name": "cli"}))).Key
	chat(key2) // one-8（one-7 是上一条没匹配上的）
	age()
	fake.addLog(tokLog(31, "one-8", 0.5, ago())) // 252 → 378
	w0 := e.s.windowStat(ctx, uid2, "5h", window5h, 0, nil).UsedMicro
	if w0 != 360 {
		t.Fatalf("补正前窗口占用 %d", w0)
	}
	sync()
	var cost2, charged2, tu2 int64
	_ = db.QueryRow(ctx, `SELECT cost_micro, charged_micro, true_up_micro FROM usage_records WHERE user_id=$1`, uid2).Scan(&cost2, &charged2, &tu2)
	if cost2 != 378 || charged2 != 0 || tu2 != 18 {
		t.Fatalf("窗口内记录: cost=%d charged=%d tu=%d", cost2, charged2, tu2)
	}
	if w1 := e.s.windowStat(ctx, uid2, "5h", window5h, 0, nil).UsedMicro; w1 != 378 {
		t.Fatalf("补正后窗口占用应为 378: %d", w1)
	}
	if e.s.balanceMicro(ctx, uid2) != 0 {
		t.Fatalf("窗口内的用量不应动余额")
	}
	var n2 int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM credit_ledger WHERE user_id=$1`, uid2).Scan(&n2)
	if n2 != 0 {
		t.Fatalf("没扣过余额就不写补正流水: %d", n2)
	}

	// 权限与错误：普通用户 403；不存在的渠道 404
	if c, _ := e.call("POST", api5+"/platform/channels/"+chID+"/upstream/costs/sync", user, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/channels/00000000-0000-0000-0000-000000000000/upstream/costs/sync", admin, nil); c != 404 {
		t.Fatalf("不存在的渠道应 404: %d", c)
	}
}

// list 口径不受影响：不带上游日志的渠道、openai 类型的渠道，记录照常，定时任务不会去请求它们。
func TestCostSyncListModeUntouched(t *testing.T) {
	e, _, admin := m5Setup(t)
	ctx := context.Background()
	e.call("PUT", api5+"/platform/settings/billing", admin, map[string]any{"usdRate": 7.2})
	fake := &fakeLogAPI{tokenOK: true}
	up := httptest.NewServer(fake)
	defer up.Close()
	c, b := e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "plain", "baseUrl": up.URL + "/v1", "keys": []string{"sk-up"}})
	if c != 201 {
		t.Fatalf("建渠道: %d %s", c, b)
	}
	chID := jsonOf[struct{ ID string }](b).ID
	e.call("POST", api5+"/platform/models", admin, map[string]any{"slug": "cm", "channelId": chID, "upstreamName": "up-cm", "priceInputPerM": 2, "priceOutputPerM": 8})
	user := extUser(t, e, admin, "b@x.com")
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", user, nil))).ID
	redeemAmount(t, e, admin, user, map[string]any{"amount": 5})
	key := jsonOf[struct{ Key string }](mustBody(e.call("POST", api5+"/api-keys", user, map[string]any{"name": "cli"}))).Key
	if c, b := e.call("POST", "/v1/chat/completions", key, map[string]any{"model": "cm", "messages": []any{map[string]any{"role": "user", "content": "hi"}}}); c != 200 {
		t.Fatalf("/v1: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = created_at - interval '1 minute'`)
	fake.addLog(tokLog(1, "one-1", 0.5, time.Now().Add(-time.Minute).Unix()))
	if n := e.s.runCostSyncs(ctx); n != 0 { // openai 类型的渠道不参与定时任务
		t.Fatalf("openai 类型渠道不应自动同步: %d", n)
	}
	if fake.hits["/api/log/token"] != 0 {
		t.Fatalf("不应请求日志接口: %v", fake.hits)
	}
	var cost int64
	var upc *int64
	_ = e.s.DB.QueryRow(ctx, `SELECT cost_micro, upstream_cost_micro FROM usage_records WHERE user_id=$1`, uid).Scan(&cost, &upc)
	if cost != 360 || upc != nil || e.s.billingCfg(ctx).CostBasis != "list" {
		t.Fatalf("list 口径记录: %d %v", cost, upc)
	}
	// 切成 newapi 后定时任务会拉一次并回填（list 口径不改金额）
	e.call("PATCH", api5+"/platform/channels/"+chID, admin, map[string]any{"upstreamType": "newapi"})
	if n := e.s.runCostSyncs(ctx); n != 1 {
		t.Fatalf("newapi 渠道应参与定时任务: %d", n)
	}
	_ = e.s.DB.QueryRow(ctx, `SELECT cost_micro, upstream_cost_micro FROM usage_records WHERE user_id=$1`, uid).Scan(&cost, &upc)
	if cost != 360 || upc == nil || *upc != 259 { // 18 额度 ÷ 500000 × 7.2 × 1e6
		t.Fatalf("回填后: %d %v", cost, upc)
	}
	// 手动同步 openai 类型也允许（显式操作），上游不支持时返回中文错误且不泄露 Key
	e.call("PATCH", api5+"/platform/channels/"+chID, admin, map[string]any{"upstreamType": "openai"})
	fake.mu.Lock()
	fake.tokenOK = false
	fake.mu.Unlock()
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET upstream_cost_micro=NULL, upstream_match=''`)
	c, b = e.call("POST", api5+"/platform/channels/"+chID+"/upstream/costs/sync", admin, nil)
	if c != 502 || strings.Contains(string(b), "sk-up") {
		t.Fatalf("日志不可用应 502 且不含 Key: %d %s", c, b)
	}
}

// 连不上上游时，错误信息里不能带出 URL 查询串里的 Key。
func TestCostSyncErrorDoesNotLeakKey(t *testing.T) {
	e, _, admin := m5Setup(t)
	dead := httptest.NewServer(http.NotFoundHandler())
	base := dead.URL
	dead.Close() // 端口已关闭，连接会失败
	c, b := e.call("POST", api5+"/platform/channels", admin, map[string]any{"name": "dead", "baseUrl": base + "/v1", "keys": []string{"sk-very-secret"}, "upstreamType": "newapi"})
	if c != 201 {
		t.Fatalf("建渠道: %d %s", c, b)
	}
	chID := jsonOf[struct{ ID string }](b).ID
	ch, err := e.s.loadChanUp(context.Background(), chID)
	if err != nil {
		t.Fatal(err)
	}
	_, _, f := e.s.fetchUpstreamLogs(context.Background(), ch, 0)
	if f == nil {
		t.Fatal("应失败")
	}
	if strings.Contains(f.Msg, "sk-very-secret") || strings.Contains(f.Msg, "key=") {
		t.Fatalf("错误信息泄露了 Key: %s", f.Msg)
	}
}
