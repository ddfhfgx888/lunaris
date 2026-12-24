package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---------- 纯函数：按次 / 按图计费请求的匹配 ----------

func TestMatchLogsPerCall(t *testing.T) {
	now := time.Now()
	mk := func(id int64, rid, model string, at time.Time) upLog {
		// 图片日志里的 tokens 和我们记录的（0/0）完全不同
		return upLog{ID: id, RequestID: rid, Model: model, Quota: float64(id) * 10, Prompt: 10, Completion: 765, CreatedAt: at.Unix()}
	}
	win := 3 * time.Minute

	// 1. 请求 ID 精确匹配：tokens 完全对不上也没关系，第二个候选命中
	ms := matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "gpt-image-2", ReqIDs: "one-x|api-x"}},
		[]upLog{mk(1, "api-x", "gpt-image-2", now)}, nil, win)
	if len(ms) != 1 || ms[0].Kind != "exact" || ms[0].Quota != 10 {
		t.Fatalf("精确匹配: %+v", ms)
	}

	// 2. 没有请求 ID：同模型 + 窗口内 + 唯一候选 → approx
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "GPT-Image-2"}},
		[]upLog{mk(1, "a", "gpt-image-2", now.Add(-time.Minute)), mk(2, "b", "other", now), mk(3, "c", "gpt-image-2", now.Add(-time.Hour))}, nil, win)
	if len(ms) != 1 || ms[0].Kind != "approx" || ms[0].Quota != 10 || ms[0].ReqIDs != "a" {
		t.Fatalf("唯一候选应近似匹配: %+v", ms)
	}

	// 3. 歧义：一条记录有两条候选日志 → 不匹配
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "m"}},
		[]upLog{mk(1, "a", "m", now), mk(2, "b", "m", now)}, nil, win)
	if len(ms) != 0 {
		t.Fatalf("两条候选日志应有歧义: %+v", ms)
	}
	// 4. 歧义：两条记录抢同一条日志 → 都不匹配
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "m"}, {ID: 2, CreatedAt: now.Add(time.Second), Model: "m"}},
		[]upLog{mk(1, "a", "m", now)}, nil, win)
	if len(ms) != 0 {
		t.Fatalf("两条记录一条日志应有歧义: %+v", ms)
	}
	// 5. 已被占用的日志不是候选
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "m"}}, []upLog{mk(1, "a", "m", now), mk(2, "b", "m", now)}, map[string]bool{"b": true}, win)
	if len(ms) != 1 || ms[0].ReqIDs != "a" {
		t.Fatalf("已占用的日志应排除后唯一: %+v", ms)
	}
	// 6. 别的记录持有请求 ID 的日志，不能被无 ID 的记录近似抢走
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "m", ReqIDs: "a"}, {ID: 2, CreatedAt: now, Model: "m"}},
		[]upLog{mk(1, "a", "m", now)}, nil, win)
	if len(ms) != 1 || ms[0].RecID != 1 || ms[0].Kind != "exact" {
		t.Fatalf("有请求 ID 的记录优先，另一条不应抢: %+v", ms)
	}
	// 7. 日志还没写入：不匹配（等下一轮重试）
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "m", ReqIDs: "late"}}, nil, nil, win)
	if len(ms) != 0 {
		t.Fatalf("没有日志不应匹配: %+v", ms)
	}
	// 8. 朗读：输入 tokens > 0、输出 0，日志 tokens 对不上 → 仍按唯一候选近似
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "tts-1", In: 12}}, []upLog{{ID: 1, RequestID: "s", Model: "tts-1", Quota: 5, Prompt: 90, CreatedAt: now.Unix()}}, nil, win)
	if len(ms) != 1 || ms[0].Kind != "approx" {
		t.Fatalf("朗读: %+v", ms)
	}
	// 9. 对话类（有输出 tokens）不走按次近似：tokens 对不上就不匹配
	ms = matchLogs([]pendingRec{{ID: 1, CreatedAt: now, Model: "m", In: 5, Out: 5}}, []upLog{{ID: 1, Model: "m", Prompt: 1, Completion: 1, CreatedAt: now.Unix()}}, nil, win)
	if len(ms) != 0 {
		t.Fatalf("对话类 tokens 对不上不应匹配: %+v", ms)
	}
}

func TestForwardTranscriptionRequestIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Api-Request-Id", "tr-1")
		writeJSON(w, 200, map[string]any{"text": " hello "})
	}))
	defer srv.Close()
	text, ids, err := forwardTranscription(context.Background(), &transcribeModel{Upstream: "whisper-1", BaseURL: srv.URL}, "k", "a.webm", "audio/webm", []byte("x"), "")
	if err != nil || text != "hello" || len(ids) != 1 || ids[0] != "tr-1" {
		t.Fatalf("听写: %q %v %v", text, ids, err)
	}
}

// ---------- 端到端：图片生成 ----------

func TestImageCostSync(t *testing.T) {
	m := newMEnv(t)
	ctx := context.Background()
	db := m.s.DB
	fake := &fakeLogAPI{selfOK: true}
	m.up.logs = fake
	if c, b := m.call("PUT", api5+"/platform/settings/billing", m.tok, map[string]any{"usdRate": 7, "costBasis": "upstream"}); c != 204 {
		t.Fatalf("billing: %d %s", c, b)
	}
	c, b := m.call("POST", api5+"/platform/channels", m.tok, map[string]any{"name": "cost-img", "baseUrl": m.up.srv.URL + "/good", "keys": []string{"sk-up"},
		"upstreamType": "newapi", "upstreamToken": "admin-tok", "upstreamUserId": "42", "syncSettings": map[string]any{"markup": 1.5}})
	if c != 201 {
		t.Fatalf("建渠道: %d %s", c, b)
	}
	chID := jsonOf[struct{ ID string }](b).ID
	m.model(t, "img2", chID, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia, "displayName": "Image Two"})

	type rec struct {
		ID                    int64
		Cost, List, Charged   int64
		TU                    int64
		Up                    *int64
		Match, ReqIDs, UpName string
		Channel               *string
	}
	recs := func() []rec {
		rows, err := db.Query(ctx, `SELECT id, cost_micro, COALESCE(list_cost_micro,-1), charged_micro, true_up_micro, upstream_cost_micro, upstream_match, upstream_request_id, upstream_model, channel_id::text
			FROM usage_records WHERE user_id=$1 AND model_slug='img2' ORDER BY id`, m.uid)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []rec
		for rows.Next() {
			var r rec
			if err := rows.Scan(&r.ID, &r.Cost, &r.List, &r.Charged, &r.TU, &r.Up, &r.Match, &r.ReqIDs, &r.UpName, &r.Channel); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		return out
	}
	gen := func(prompt string) {
		t.Helper()
		id := m.mustCreate(t, m.tok, map[string]any{"kind": "image", "model": "img2", "prompt": prompt, "params": map[string]any{}})
		m.wait(t, m.tok, id, "succeeded")
	}
	age := func() {
		_, _ = db.Exec(ctx, `UPDATE usage_records SET created_at = created_at - interval '1 minute' WHERE channel_id IS NOT NULL AND upstream_cost_micro IS NULL AND created_at > now() - interval '30 seconds'`)
	}
	sync := func() costSyncResult {
		t.Helper()
		c, b := m.call("POST", api5+"/platform/channels/"+chID+"/upstream/costs/sync", m.tok, nil)
		if c != 200 {
			t.Fatalf("同步: %d %s", c, b)
		}
		return jsonOf[costSyncResult](b)
	}
	ago := func() int64 { return time.Now().Add(-time.Minute).Unix() }
	// 图片按次计价的日志：model_price 0.04 × 500000 × 倍率 0.5 = 10000 额度 = 0.02 美元 → 7 汇率 = 140000 微单位；tokens 与我们记的（0/0）无关
	imgLog := func(id int, rid string) map[string]any {
		return logItem(id, 2, "up-img2", 10000, 10, 765, ago(), map[string]any{"request_id": rid, "model_price": 0.04, "group_ratio": 0.5, "user_group_ratio": -1})
	}

	// ===== 1. 记录渠道、上游模型名、请求 ID 候选（响应头）=====
	bal0 := m.s.balanceMicro(ctx, m.uid)
	gen("a cat")
	rs := recs()
	if len(rs) != 1 {
		t.Fatalf("应有 1 条用量: %+v", rs)
	}
	r := rs[0]
	if r.Channel == nil || *r.Channel != chID || r.UpName != "up-img2" || r.ReqIDs != "one-img-1|api-img-1" || r.List != r.Cost || r.Cost <= 0 || r.Charged != r.Cost {
		t.Fatalf("图片用量应记渠道 / 上游模型 / 请求 ID / 已扣金额: %+v", r)
	}
	est := r.Cost
	age()

	// ===== 2. 日志延迟：第一次同步拉不到 -> 不匹配、给出提示；日志入库后下一次同步（重试）精确匹配 =====
	res := sync()
	if res.Pending != 1 || res.Matched != 0 || res.Logs != 0 || res.Note == "" {
		t.Fatalf("日志还没写入: %+v", res)
	}
	if rs = recs(); rs[0].Up != nil || rs[0].Cost != est {
		t.Fatalf("没匹配上保持预估值: %+v", rs[0])
	}
	fake.addLog(imgLog(1, "api-img-1")) // 只有第二个候选命中
	fake.addLog(logItem(2, 2, "other-model", 10000, 10, 765, ago(), map[string]any{"request_id": "unrelated", "model_price": 0.04, "group_ratio": 0.5}))
	res = sync()
	if res.Matched != 1 || res.Exact != 1 || res.Approx != 0 || res.TrueUps != 1 || res.Source != "log_self" {
		t.Fatalf("重试后应精确匹配: %+v", res)
	}
	rs = recs()
	wantCost := int64(210000) // 140000 × markup 1.5
	r = rs[0]
	if r.Up == nil || *r.Up != 140000 || r.Match != "exact" || r.Cost != wantCost || r.TU != wantCost-est || r.List != est || r.Charged != wantCost || r.ReqIDs != "api-img-1" {
		t.Fatalf("图片补正: %+v (预估 %d)", r, est)
	}
	if bal := m.s.balanceMicro(ctx, m.uid); bal != bal0-wantCost {
		t.Fatalf("余额应按实际花费 × markup 扣: 前 %d 后 %d 期望 %d", bal0, bal, bal0-wantCost)
	}
	var genCost int64
	if err := db.QueryRow(ctx, `SELECT g.cost_micro FROM generations g JOIN usage_records u ON u.generation_id=g.id WHERE u.id=$1`, r.ID).Scan(&genCost); err != nil || genCost != wantCost {
		t.Fatalf("生成记录的费用应随补正更新: %d err=%v 期望 %d", genCost, err, wantCost)
	}
	var nTU int
	var tuSum int64
	_ = db.QueryRow(ctx, `SELECT count(*), COALESCE(sum(delta_micro),0) FROM credit_ledger WHERE user_id=$1 AND reason='usage_trueup'`, m.uid).Scan(&nTU, &tuSum)
	if nTU != 1 || tuSum != -(wantCost-est) {
		t.Fatalf("补正流水: %d 条 合计 %d", nTU, tuSum)
	}
	var nAudit int
	_ = db.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='channel.upstream_cost_sync'`).Scan(&nAudit)
	if nAudit != 1 {
		t.Fatalf("审计: %d", nAudit)
	}
	// 幂等
	if again := sync(); again.Pending != 0 || again.Matched != 0 || again.Note == "" {
		t.Fatalf("重复同步: %+v", again)
	}
	if bal := m.s.balanceMicro(ctx, m.uid); bal != bal0-wantCost {
		t.Fatalf("重复同步不应再改余额: %d", bal)
	}

	// ===== 3. 没有请求 ID 的图片：两张 × 两条日志歧义不匹配；只剩唯一候选时才 approx =====
	gen("norid one")
	gen("norid two")
	age()
	fake.addLog(imgLog(3, "x-3"))
	fake.addLog(imgLog(4, "x-4"))
	res = sync()
	if res.Pending != 2 || res.Matched != 0 {
		t.Fatalf("2 条记录 × 2 条日志应歧义不匹配: %+v", res)
	}
	// 把其中一条记录标成已匹配，剩下 1 记录 × 2 日志依旧歧义
	_, _ = db.Exec(ctx, `UPDATE usage_records SET upstream_cost_micro=1, upstream_match='exact' WHERE id=(SELECT max(id) FROM usage_records WHERE model_slug='img2')`)
	if res = sync(); res.Matched != 0 {
		t.Fatalf("1 记录 × 2 日志仍歧义: %+v", res)
	}
	// x-3 的时间挪到窗口外，剩下唯一候选 -> approx
	fake.mu.Lock()
	for _, it := range fake.logs {
		if o, _ := it["other"].(string); strings.Contains(o, "x-3") {
			it["created_at"] = float64(time.Now().Add(-time.Hour).Unix())
		}
	}
	fake.mu.Unlock()
	res = sync()
	if res.Matched != 1 || res.Approx != 1 || res.Exact != 0 {
		t.Fatalf("唯一候选应近似匹配: %+v", res)
	}
	var mt string
	var up int64
	_ = db.QueryRow(ctx, `SELECT upstream_match, upstream_cost_micro FROM usage_records WHERE model_slug='img2' AND upstream_request_id='x-4'`).Scan(&mt, &up)
	if mt != "approx" || up != 140000 {
		t.Fatalf("近似匹配记录: %s %d", mt, up)
	}

	// ===== 4. list 口径：只回填实际花费，不改金额与余额 =====
	if c, b := m.call("PUT", api5+"/platform/settings/billing", m.tok, map[string]any{"usdRate": 7, "costBasis": "list"}); c != 204 {
		t.Fatalf("切 list: %d %s", c, b)
	}
	balL := m.s.balanceMicro(ctx, m.uid)
	gen("a dog")
	var lastID int64
	var seq string
	_ = db.QueryRow(ctx, `SELECT id, upstream_request_id FROM usage_records WHERE model_slug='img2' ORDER BY id DESC LIMIT 1`).Scan(&lastID, &seq)
	age()
	fake.addLog(imgLog(5, strings.Split(seq, "|")[0]))
	res = sync()
	if res.Matched != 1 || res.Exact != 1 || res.TrueUps != 0 {
		t.Fatalf("list 口径: %+v", res)
	}
	var cost, tu int64
	var upl *int64
	_ = db.QueryRow(ctx, `SELECT cost_micro, true_up_micro, upstream_cost_micro FROM usage_records WHERE id=$1`, lastID).Scan(&cost, &tu, &upl)
	if upl == nil || *upl != 140000 || cost != est || tu != 0 {
		t.Fatalf("list 口径只回填: cost=%d tu=%d up=%v", cost, tu, upl)
	}
	if bal := m.s.balanceMicro(ctx, m.uid); bal != balL-est {
		t.Fatalf("list 口径不改余额: %d", bal)
	}
}
