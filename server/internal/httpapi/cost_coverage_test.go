package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 响应头没有请求 ID 时，网关把响应体里的 id（OpenRouter 的 generation id）当作这一轮的请求 ID；BYOK 时 usage.cost 加上供应商推理费。
func TestGatewayBodyIDAndBYOK(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.RawQuery, "hdr") {
			w.Header().Set("X-Api-Request-Id", "hdr-1")
		}
		sseChunks(w, `{"id":"gen-abc","choices":[{"delta":{"content":"x"}}]}`, `{"id":"gen-abc","choices":[{"delta":{}}],"usage":{"prompt_tokens":1,"completion_tokens":1,"cost":0.1,"is_byok":true,"cost_details":{"upstream_inference_cost":0.9}}}`)
	}))
	defer up.Close()
	run := func(base string) (ids [][]string, cost *float64) {
		ch := make(chan gateway.Event, 8)
		go gateway.Stream(t.Context(), gateway.Request{BaseURL: base, APIKey: "k", Model: "m"}, ch)
		for e := range ch {
			if e.IsMeta() {
				ids = append(ids, e.RequestIDs)
			}
			if e.Usage != nil {
				cost = e.Usage.Cost
			}
		}
		return
	}
	ids, cost := run(up.URL)
	if len(ids) != 1 || ids[0][0] != "gen-abc" {
		t.Fatalf("应只发一次带 generation id 的元信息：%v", ids)
	}
	if cost == nil || *cost < 0.999 || *cost > 1.001 {
		t.Fatalf("BYOK 花费应为 0.1 + 0.9：%v", cost)
	}
	// 响应头有请求 ID 时不再用响应体 id
	if ids, _ := run(up.URL + "/x?hdr=1"); len(ids) != 1 || ids[0][0] != "hdr-1" {
		t.Fatalf("有响应头请求 ID 时：%v", ids)
	}
	if gateway.BodyID("a,b") != "" || gateway.BodyID(strings.Repeat("x", 81)) != "" || gateway.BodyID(" gen-1 ") != "gen-1" {
		t.Fatal("BodyID 校验")
	}
	// 收集器：某一轮没收到 usage.cost（被中断）时不记精确花费；跨渠道标记 mixed_channels
	var c upCollector
	c.add(gateway.Event{RequestIDs: []string{"gen-1"}, ChannelID: "A"})
	one := 0.1
	c.add(gateway.Event{Usage: &gateway.Usage{Cost: &one}, ChannelID: "A"})
	c.add(gateway.Event{RequestIDs: []string{"gen-2"}, ChannelID: "A"}) // 第二轮被中断，没有 usage
	if r := c.ref(); r.CostUSD != nil || r.RequestIDs != "gen-1,gen-2" {
		t.Fatalf("缺一轮 cost 不应记精确花费：%+v", r)
	}
	var m upCollector
	m.add(gateway.Event{RequestIDs: []string{"a"}, ChannelID: "A"})
	m.add(gateway.Event{RequestIDs: []string{"b"}, ChannelID: "B"})
	if r := m.ref(); r.Miss != missMixed {
		t.Fatalf("跨渠道：%+v", r)
	}
}

// matchLogsWhy 给出未匹配原因。
func TestMatchLogsWhy(t *testing.T) {
	now := time.Now()
	logs := []upLog{{ID: 1, RequestID: "r1", Model: "m", Prompt: 1, Completion: 1, CreatedAt: now.Unix()},
		{ID: 2, Model: "img", CreatedAt: now.Unix()}, {ID: 3, Model: "img", CreatedAt: now.Unix()}}
	recs := []pendingRec{
		{ID: 1, CreatedAt: now, Model: "m", In: 1, Out: 1, ReqIDs: "r1"},
		{ID: 2, CreatedAt: now, Model: "m", In: 5, Out: 5, ReqIDs: "nope"},
		{ID: 3, CreatedAt: now, Model: "m", ReqIDs: "r1,zz"},
		{ID: 4, CreatedAt: now, Model: "img"},
		{ID: 5, CreatedAt: now, Model: "m", In: 9, Out: 9},
	}
	ms, why := matchLogsWhy(recs, logs, nil, time.Minute)
	if len(ms) != 1 || ms[0].RecID != 1 {
		t.Fatalf("匹配：%+v", ms)
	}
	want := map[int64]string{2: missIDNotFound, 3: missMultiRound, 4: missAmbiguous, 5: missNoRequestID}
	for id, w := range want {
		if why[id] != w {
			t.Fatalf("记录 %d 原因应为 %s：%v", id, w, why)
		}
	}
}

// 改进的近似匹配：tokens 有小差异时唯一候选可配；3 分钟窗口内有歧义、但 10 秒内两边唯一时可配；真有歧义仍不配。
func TestMatchLogsApproxImproved(t *testing.T) {
	now := time.Now()
	at := func(sec int) int64 { return now.Add(time.Duration(sec) * time.Second).Unix() }
	logs := []upLog{
		{ID: 1, Model: "m", Prompt: 1003, Completion: 200, CreatedAt: at(2)},               // 与记录 1 差 3 个输入 token（< 1%）
		{ID: 2, Model: "img", CreatedAt: at(1)}, {ID: 3, Model: "img", CreatedAt: at(-90)}, // 记录 2：3 分钟内两个候选，10 秒内只有 1 个
		{ID: 4, Model: "tts", CreatedAt: at(1)}, {ID: 5, Model: "tts", CreatedAt: at(2)}, // 记录 3：10 秒内也有两个 → 歧义
		{ID: 6, Model: "m", Prompt: 5000, Completion: 10, CreatedAt: at(0)}, // 记录 4：差 200（4%）→ 不配
	}
	recs := []pendingRec{
		{ID: 1, CreatedAt: now, Model: "m", In: 1000, Out: 200},
		{ID: 2, CreatedAt: now, Model: "img"},
		{ID: 3, CreatedAt: now, Model: "tts"},
		{ID: 4, CreatedAt: now, Model: "m", In: 4800, Out: 10, ReqIDs: "lost"},
	}
	ms, why := matchLogsWhy(recs, logs, nil, costMatchWindow)
	got := map[int64]string{}
	for _, m := range ms {
		got[m.RecID] = fmt.Sprint(m.Kind, m.Quota)
	}
	if len(ms) != 2 || got[1] == "" || got[2] == "" {
		t.Fatalf("匹配：%+v", ms)
	}
	if why[3] != missAmbiguous || why[4] != missIDNotFound || why[1] != "" || why[2] != "" {
		t.Fatalf("原因：%v", why)
	}
}

// 端到端：OpenRouter 没带 usage.cost 时记下 generation id，之后查 /generation 补回实际花费；覆盖率接口按渠道 / 原因分类；
// 收益匹配率的分母只算支持读取的渠道；总览异常提示按原因展示。
func TestCostCoverageEndToEnd(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	e.call("PUT", api5+"/platform/settings/billing", e.tok, map[string]any{"usdRate": 7.2})
	var genHits atomic.Int32
	or := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v1/chat/completions":
			// 没有 usage.cost（如 BYOK 以外的上游没返回、或被代理去掉）
			sseChunks(w, `{"id":"gen-77","choices":[{"delta":{"content":"hi"}}]}`, `{"id":"gen-77","choices":[{"delta":{}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
		case "/api/v1/generation":
			genHits.Add(1)
			if r.Header.Get("Authorization") != "Bearer sk-or" {
				http.Error(w, `{"error":"unauthorized"}`, 401)
				return
			}
			if r.URL.Query().Get("id") != "gen-77" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"data":{"id":"gen-77","total_cost":0.005,"is_byok":false}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer or.Close()
	c, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "OR", "baseUrl": or.URL + "/api/v1", "keys": []string{"sk-or"}, "upstreamType": "openrouter"})
	if c != 201 {
		t.Fatalf("渠道：%d %s", c, b)
	}
	chOR := jsonOf[struct{ ID string }](b).ID
	redeemAmount(t, e.env, e.tok, e.tok, map[string]any{"amount": 50})
	e.model(t, "orm", chOR, map[string]any{"priceInputPerM": 1, "priceOutputPerM": 1})
	if c, b := e.send("orm", nil); c != 200 {
		t.Fatalf("对话：%d %s", c, b)
	}
	var rid string
	var up *int64
	var recID int64
	_ = e.s.DB.QueryRow(ctx, `SELECT id, upstream_request_id, upstream_cost_micro FROM usage_records ORDER BY id DESC LIMIT 1`).Scan(&recID, &rid, &up)
	if rid != "gen-77" || up != nil {
		t.Fatalf("应记下 generation id、尚无实际花费：%q %v", rid, up)
	}
	// 刚结束的记录不查（统计还没生成）
	if c, b := e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/costs/sync", e.tok, nil); c != 200 || genHits.Load() != 0 {
		t.Fatalf("15 秒内不查：%d %s %d", c, b, genHits.Load())
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE usage_records SET created_at = now() - interval '1 minute' WHERE id=$1`, recID)
	c, b = e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/costs/sync?days=2", e.tok, nil)
	res := jsonOf[costSyncResult](b)
	if c != 200 || res.Matched != 1 || res.Source != "openrouter_generation" || res.Days != 2 {
		t.Fatalf("补查：%d %s", c, b)
	}
	var miss string
	_ = e.s.DB.QueryRow(ctx, `SELECT upstream_cost_micro, upstream_match, upstream_miss FROM usage_records WHERE id=$1`, recID).Scan(&up, new(string), &miss)
	if up == nil || *up != 36000 || miss != "" { // 0.005 × 7.2 = 0.036
		t.Fatalf("补回的实际花费：%v %q", up, miss)
	}
	if c, _ := e.call("POST", api5+"/platform/channels/"+chOR+"/upstream/costs/sync?days=31", e.tok, nil); c != 400 {
		t.Fatal("days 超过 30 应 400")
	}

	// 构造各类记录：普通 OpenAI 兼容渠道（不支持）、New API 渠道未匹配（日志里找不到）、没有渠道、0 元、本机处理、OpenRouter 旧记录无 id、失败请求、30 分钟内
	plain := e.channel(t, "plain", "http://127.0.0.1:1")
	c, b = e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "NA", "baseUrl": "http://127.0.0.1:1/v1", "keys": []string{"k"}, "upstreamType": "newapi"})
	if c != 201 {
		t.Fatalf("newapi 渠道：%d %s", c, b)
	}
	chNA := jsonOf[struct{ ID string }](b).ID
	var uid, org string
	_ = e.s.DB.QueryRow(ctx, `SELECT user_id::text, org_id::text FROM usage_records WHERE id=$1`, recID).Scan(&uid, &org)
	ins := func(ch any, cost int64, miss, status, rid string, age string, n int) {
		for i := 0; i < n; i++ {
			if _, err := e.s.DB.Exec(ctx, `INSERT INTO usage_records (org_id,user_id,model_slug,input_tokens,output_tokens,cost_micro,status,channel_id,upstream_model,upstream_request_id,upstream_miss,created_at)
				VALUES ($1,$2,'cm',10,10,$3,$4,$5,'up-cm',$6,$7, now() - $8::interval)`, org, uid, cost, status, ch, rid, miss, age); err != nil {
				t.Fatal(err)
			}
		}
	}
	ins(plain, 100, "", "done", "", "2 hours", 12)
	ins(chNA, 100, missIDNotFound, "done", "r-x", "2 hours", 6)
	ins(chNA, 100, "", "done", "r-y", "5 minutes", 2)
	ins(chNA, 100, missNoRequestID, "error", "", "2 hours", 1)
	ins(nil, 100, missNoChannel, "done", "", "2 hours", 3)
	ins(nil, 100, missLocal, "done", "", "2 hours", 1)
	ins(chNA, 0, "", "done", "", "2 hours", 4)
	ins(chOR, 100, "", "done", "", "2 hours", 2)
	ins(chNA, 100, missMixed, "done", "a,b", "2 hours", 1)

	cov := jsonOf[struct {
		Summary  map[string]any
		Reasons  []map[string]any
		Channels []map[string]any
		Items    []map[string]any
	}](mustBody(e.call("GET", api5+"/platform/revenue/cost-coverage", e.tok, nil)))
	s := cov.Summary
	// 支持读取：OR 3（1 匹配 + 2 无 id）+ NA 6+2+1+1 = 13；匹配 1；不支持：plain 12 + 无渠道 3 + 本机 1 = 16；0 元 4
	if s["supported"].(float64) != 13 || s["matched"].(float64) != 1 || s["unsupported"].(float64) != 16 || s["free"].(float64) != 4 || s["pending"].(float64) != 2 {
		t.Fatalf("覆盖率汇总：%v", s)
	}
	reasons := map[string]float64{}
	for _, r := range cov.Reasons {
		reasons[r["reason"].(string)] = r["count"].(float64)
		if r["suggestion"] == "" || r["label"] == "" {
			t.Fatalf("原因应带说明与建议：%v", r)
		}
	}
	want := map[string]float64{reasonUnsupported: 12, missIDNotFound: 6, reasonPending: 2, reasonFailed: 1, missNoChannel: 3, missLocal: 1, reasonFree: 4, missORNoID: 2, missMixed: 1}
	for k, v := range want {
		if reasons[k] != v {
			t.Fatalf("原因 %s 应为 %v：%v", k, v, reasons)
		}
	}
	var naRow map[string]any
	for _, ch := range cov.Channels {
		if ch["channelId"] == chNA {
			naRow = ch
		}
	}
	if naRow == nil || naRow["costSupported"] != true || naRow["hasAdminToken"] != false || naRow["canResync"] != true {
		t.Fatalf("渠道行：%v", naRow)
	}
	found := false
	for _, it := range cov.Items {
		if it["channelId"] == chNA && it["reason"] == missIDNotFound {
			found = strings.Contains(it["suggestion"].(string), "管理令牌") && it["model"] == "cm"
		}
	}
	if !found {
		t.Fatalf("明细应含 New API 渠道 × 模型 × 原因，并提示没有管理令牌：%v", cov.Items)
	}
	// 收益匹配率：分母不含不支持的渠道
	sum := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/revenue/summary", e.tok, nil)))
	if sum["unsupportedRequests"].(float64) != 16 {
		t.Fatalf("unsupportedRequests：%v", sum)
	}
	if mr := sum["matchRate"].(float64); mr < 0.076 || mr > 0.078 { // 1 / 13
		t.Fatalf("匹配率应为 1/13：%v", sum["matchRate"])
	}
	// 总览异常提示：覆盖率低（按原因）+ 不支持的渠道
	ov := jsonOf[struct{ Alerts []map[string]any }](mustBody(e.call("GET", api5+"/platform/revenue/overview?fresh=1", e.tok, nil)))
	var low, uns map[string]any
	for _, a := range ov.Alerts {
		switch a["code"] {
		case "unmatched_high":
			low = a
		case "cost_unsupported":
			uns = a
		}
	}
	if low == nil || low["action"] != "cost-coverage" || !strings.Contains(low["detail"].(string), "日志里找不到请求 ID") {
		t.Fatalf("覆盖率提示：%v", ov.Alerts)
	}
	if uns == nil || !strings.Contains(uns["detail"].(string), "该渠道不支持读取实际花费") {
		t.Fatalf("不支持提示：%v", ov.Alerts)
	}
	// 参数非法 400
	if c, _ := e.call("GET", api5+"/platform/revenue/cost-coverage?from=bad", e.tok, nil); c != 400 {
		t.Fatal("from 非法应 400")
	}
}
