package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAutoSplit(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	or := newFakeOR(t)
	// 长程渠道（New API 风格的 OpenAI 兼容上游）：模型名不带厂商前缀，版本号用横线
	lux := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			fmt.Fprint(w, `{"data":[{"id":"claude-sonnet-5-5"},{"id":"gpt-5.4-mini"},{"id":"only-lux"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer lux.Close()
	c, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "OpenRouter", "baseUrl": or.srv.URL + "/api/v1", "keys": []string{"k1"}, "upstreamType": "openrouter"})
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	chOR := jsonOf[struct{ ID string }](b).ID
	chLux := e.channel(t, "New API", lux.URL+"/v1")
	_, _ = e.s.DB.Exec(ctx, `UPDATE channels SET priority=5 WHERE id=$1`, chLux)

	// 已有模型：手工路由都在 New API 上（全部用途）
	sonnet := e.model(t, "claude-sonnet-5.5", chLux, nil)
	e.routes(t, sonnet, map[string]any{"channelId": chLux, "upstreamName": "claude-sonnet-5-5"})
	mini := e.model(t, "gpt-5.4-mini", chLux, nil)
	e.routes(t, mini, map[string]any{"channelId": chLux, "upstreamName": "gpt-5.4-mini"})
	onlyLux := e.model(t, "only-lux", chLux, nil)
	e.routes(t, onlyLux, map[string]any{"channelId": chLux, "upstreamName": "only-lux"})
	// 手工配置的其它路由不能被动
	manualOR := e.model(t, "kimi-k3.1", chOR, nil)
	e.routes(t, manualOR, map[string]any{"channelId": chOR, "upstreamName": "moonshotai/kimi-k3.1", "purposes": []string{"chat"}, "priority": 7})

	type side struct {
		Action, UpstreamName, RouteID string
		Purposes                      []string
	}
	type resp struct {
		DryRun bool
		Items  []struct {
			Slug       string
			Chat, Code side
		}
		Summary  map[string]int
		Missing  []map[string]any
		NotFound []string
	}
	countRoutes := func() int {
		var n int
		_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes`).Scan(&n)
		return n
	}
	before := countRoutes()
	body := map[string]any{"chatChannelId": chOR, "codeChannelId": chLux, "models": []string{"claude-sonnet-5.5", "gpt-5.4-mini", "only-lux", "kimi-k3.1", "ghost"}, "dryRun": true}
	c, b = e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)
	if c != 200 {
		t.Fatalf("dryRun：%d %s", c, b)
	}
	dr := jsonOf[resp](b)
	if !dr.DryRun || countRoutes() != before {
		t.Fatal("dryRun 不应写库")
	}
	by := map[string]struct{ Chat, Code side }{}
	for _, it := range dr.Items {
		by[it.Slug] = struct{ Chat, Code side }{it.Chat, it.Code}
	}
	if s := by["claude-sonnet-5.5"]; s.Chat.Action != "create" || s.Chat.UpstreamName != "anthropic/claude-sonnet-5.5" || s.Code.Action != "kept_manual" || s.Code.UpstreamName != "claude-sonnet-5-5" {
		t.Fatalf("sonnet：%+v", s)
	}
	if s := by["gpt-5.4-mini"]; s.Chat.UpstreamName != "openai/gpt-5.4-mini" || s.Code.Action != "kept_manual" {
		t.Fatalf("mini：%+v", s)
	}
	if s := by["only-lux"]; s.Chat.Action != "missing" || s.Code.Action != "kept_manual" {
		t.Fatalf("only-lux：%+v", s)
	}
	if s := by["kimi-k3.1"]; s.Chat.Action != "kept_manual" || s.Code.Action != "missing" {
		t.Fatalf("kimi：%+v", s)
	}
	if len(dr.NotFound) != 1 || dr.NotFound[0] != "ghost" || len(dr.Missing) != 2 || dr.Summary["create"] != 2 {
		t.Fatalf("汇总：%+v", dr)
	}

	// 应用
	body["dryRun"] = false
	ap := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	if ap.Summary["create"] != 2 || countRoutes() != before+2 {
		t.Fatalf("应用：%+v routes=%d", ap.Summary, countRoutes()-before)
	}
	var purposes []string
	var managed string
	_ = e.s.DB.QueryRow(ctx, `SELECT r.purposes, r.managed FROM model_routes r WHERE r.model_id=$1 AND r.channel_id=$2`, sonnet, chOR).Scan(&purposes, &managed)
	if strings.Join(purposes, ",") != "chat,auxiliary" || managed != "auto:chat" {
		t.Fatalf("分流路由：%v %s", purposes, managed)
	}
	// 幂等
	again := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	if again.Summary["create"] != 0 || again.Summary["update"] != 0 || again.Summary["unchanged"] != 2 || countRoutes() != before+2 {
		t.Fatalf("幂等：%+v", again.Summary)
	}
	// 手工路由没被改
	var prio int
	var mp []string
	_ = e.s.DB.QueryRow(ctx, `SELECT priority, purposes FROM model_routes WHERE model_id=$1`, manualOR).Scan(&prio, &mp)
	if prio != 7 || strings.Join(mp, ",") != "chat" {
		t.Fatalf("手工路由被改动：%d %v", prio, mp)
	}
	// 分流后：日常对话走 OpenRouter（明确用途优先于“全部用途”的手工路由），长输入走 New API
	redeemAmount(t, e.env, e.tok, e.tok, map[string]any{"amount": 50})
	if c, b := e.send("claude-sonnet-5.5", nil); c != 200 || !strings.Contains(b, "or-stream") {
		t.Fatalf("分流后日常：%d %s", c, b)
	}
	// 管理端保存路由（原样回传 managed）后标记保留，再次分流仍是 unchanged
	rs := jsonOf[struct{ Data []map[string]any }](mustBody(e.call("GET", api5+"/platform/models/"+sonnet+"/routes", e.tok, nil)))
	var put []map[string]any
	for _, r := range rs.Data {
		put = append(put, map[string]any{"channelId": r["channelId"], "upstreamName": r["upstreamName"], "priority": r["priority"], "weight": r["weight"], "purposes": r["purposes"], "managed": r["managed"]})
	}
	e.routes(t, sonnet, put...)
	again = jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	if again.Summary["unchanged"] != 2 || again.Summary["create"] != 0 {
		t.Fatalf("回传后：%+v", again.Summary)
	}
	// 换日常渠道：已有的分流路由被更新而不是新增
	or2 := newFakeOR(t)
	c, b = e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "OpenRouter2", "baseUrl": or2.srv.URL + "/api/v1", "keys": []string{"k2"}, "upstreamType": "openrouter"})
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	chOR2 := jsonOf[struct{ ID string }](b).ID
	body["chatChannelId"] = chOR2
	sw := jsonOf[resp](mustBody(e.call("POST", api5+"/platform/routing/auto-split", e.tok, body)))
	// kimi 的手工路由在旧渠道上，新渠道里需要新建一条分流路由
	if sw.Summary["update"] != 2 || sw.Summary["create"] != 1 || countRoutes() != before+3 {
		t.Fatalf("换渠道：%+v", sw.Summary)
	}

	// 校验与权限
	if c, _ := e.call("POST", api5+"/platform/routing/auto-split", e.tok, map[string]any{"chatChannelId": chLux, "codeChannelId": chLux}); c != 400 {
		t.Fatalf("同一渠道应 400：%d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/routing/auto-split", e.tok, map[string]any{"chatChannelId": "x", "codeChannelId": chLux}); c != 400 {
		t.Fatalf("无效 id 应 400：%d", c)
	}
	user := extUser(t, e.env, e.tok, "u2@x.com")
	if c, _ := e.call("POST", api5+"/platform/routing/auto-split", user, body); c != 403 {
		t.Fatalf("普通用户应 403：%d", c)
	}
}
