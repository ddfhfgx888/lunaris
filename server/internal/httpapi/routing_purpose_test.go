package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// ---------- 用途判定（不需要数据库） ----------

func TestDecidePurpose(t *testing.T) {
	cfg := defaultRoutingPurpose()
	longCode := "```go\n" + strings.Repeat("func a() { return }\n", 4000) + "```"
	cases := []struct {
		name   string
		in     purposeInput
		want   string
		reason string
	}{
		{"普通对话", purposeInput{HasTools: true, UserText: "你好"}, purposeChat, "default"},
		{"标题", purposeInput{Internal: "title"}, purposeAux, "internal:title"},
		{"回顾", purposeInput{Internal: "reflect", HasTools: true, EstInputTokens: 99999}, purposeAux, "internal:reflect"},
		{"Code 会话", purposeInput{CodeSession: true}, purposeCode, "code_session"},
		{"子线程 / 后台任务", purposeInput{AgentTask: true}, purposeCode, "agent_task"},
		{"实际调用过沙箱 / 本机 / 远程工具", purposeInput{LocalToolsUsed: true, HasTools: true, ToolRoundsDone: 1}, purposeCode, "local_tools_used"},
		{"只是提供了工具（含沙箱、web_fetch、记忆、生图）不算", purposeInput{HasTools: true}, purposeChat, "default"},
		{"工具第 3 轮之前仍是 chat", purposeInput{HasTools: true, ToolRoundsDone: 2}, purposeChat, "default"},
		{"已完成 3 轮工具后升级", purposeInput{HasTools: true, ToolRoundsDone: 3}, purposeCode, "tool_rounds"},
		{"没有工具不看轮数", purposeInput{ToolRoundsDone: 9}, purposeChat, "default"},
		{"普通聊天长历史不升级", purposeInput{HasTools: true, EstInputTokens: 200000}, purposeChat, "default"},
		{"一轮工具后长输入仍不升级", purposeInput{HasTools: true, ToolRoundsDone: 1, EstInputTokens: 200000}, purposeChat, "default"},
		{"连续工具循环中长输入升级", purposeInput{HasTools: true, ToolRoundsDone: 2, EstInputTokens: 60001}, purposeCode, "long_input"},
		{"工具循环中阈值以内", purposeInput{HasTools: true, ToolRoundsDone: 2, EstInputTokens: 60000}, purposeChat, "default"},
		{"开放 API 长输入", purposeInput{API: true, EstInputTokens: 60001}, purposeCode, "long_input"},
		{"开放 API 长代码块", purposeInput{API: true, UserText: longCode, EstInputTokens: 100}, purposeCode, "large_code_input"},
		{"对话里贴长代码块不升级", purposeInput{UserText: longCode, EstInputTokens: 100}, purposeChat, "default"},
		{"短代码块不升级", purposeInput{API: true, UserText: "```go\nfunc main(){}\n```"}, purposeChat, "default"},
	}
	for _, c := range cases {
		p, r := decidePurpose(c.in, cfg)
		if p != c.want || r != c.reason {
			t.Errorf("%s: 得到 %s/%s，期望 %s/%s", c.name, p, r, c.want, c.reason)
		}
	}
	// 阈值可配置
	small := cfg
	small.CodeTokenThreshold, small.CodeToolRounds = 1000, 1
	if p, _ := decidePurpose(purposeInput{API: true, EstInputTokens: 1500}, small); p != purposeCode {
		t.Error("阈值 1000 时 1500 tokens 应按 code")
	}
	if p, _ := decidePurpose(purposeInput{HasTools: true, ToolRoundsDone: 1}, small); p != purposeCode {
		t.Error("codeToolRounds=1 时第二轮应按 code")
	}
	// 关闭后不按用途筛选
	off := cfg
	off.Enabled = false
	if p, r := decidePurpose(purposeInput{CodeSession: true}, off); p != "" || r != "disabled" {
		t.Errorf("关闭后应返回空用途：%s %s", p, r)
	}
}

func TestEstimateTokens(t *testing.T) {
	if n := estimateTextTokens(strings.Repeat("a", 400)); n != 100 {
		t.Fatalf("ASCII 400 字符应约 100 tokens，得到 %d", n)
	}
	if n := estimateTextTokens(strings.Repeat("中", 50)); n != 50 {
		t.Fatalf("中文 50 字应约 50 tokens，得到 %d", n)
	}
	msgs := []gateway.Message{{Role: "user", Content: strings.Repeat("b", 4000)}, {Role: "assistant", Content: "", ToolCalls: []gateway.ToolCall{{}}}}
	if n := estimateTokens(msgs); n < 1000 || n > 1100 {
		t.Fatalf("消息估算不合理：%d", n)
	}
	// 图片按固定值计，不按 base64 长度（一张 3MB 的照片以前会被算成约 100 万 tokens）
	photo := "data:image/jpeg;base64," + strings.Repeat("A", 4<<20)
	img := []gateway.Message{{Role: "user", Content: []map[string]any{{"type": "text", "text": "看看这张图"}, {"type": "image_url", "image_url": map[string]any{"url": photo}}}}}
	if n := estimateTokens(img); n != 5+imagePartTokens+4 {
		t.Fatalf("图片消息估算：%d", n)
	}
	in := v1PurposeInput(map[string]any{"messages": []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": photo}}}}}})
	if in.EstInputTokens > 2000 || !in.API {
		t.Fatalf("开放 API 的图片估算：%+v", in.EstInputTokens)
	}
}

func TestValidateRoutingPurpose(t *testing.T) {
	b, msg := validateRoutingPurpose([]byte(`{"codeToolRounds":5}`))
	if msg != "" || string(b) != `{"enabled":true,"codeTokenThreshold":60000,"codeToolRounds":5,"crossPurposeFallback":true}` {
		t.Fatalf("缺省补全：%s %s", b, msg)
	}
	for _, bad := range []string{`{"codeTokenThreshold":10}`, `{"codeToolRounds":0}`, `{"codeToolRounds":99}`, `{"x":1}`, `[]`, `{"enabled":"yes"}`} {
		if _, msg := validateRoutingPurpose([]byte(bad)); msg == "" {
			t.Errorf("应拒绝 %s", bad)
		}
	}
}

// ---------- 按用途选路由 ----------

func ids(cs []routeCand) string {
	var out []string
	for _, c := range cs {
		s := c.RouteID
		if c.CrossPurpose {
			s += "*"
		}
		out = append(out, s)
	}
	return strings.Join(out, ",")
}

func TestSelectForPurpose(t *testing.T) {
	in := []routeCand{
		{RouteID: "all", ChannelID: "c0"},                                           // 全部用途
		{RouteID: "chat", ChannelID: "c1", Purposes: []string{"chat", "auxiliary"}}, // 日常
		{RouteID: "code", ChannelID: "c2", Purposes: []string{"code"}},              // 长程
	}
	got, pk := selectForPurpose(in, purposeChat, true, nil)
	if ids(got) != "chat,all,code*" || pk.Primary != 2 || pk.Cross != 1 || pk.Fallback != "" {
		t.Fatalf("chat：%s %+v", ids(got), pk)
	}
	got, _ = selectForPurpose(in, purposeCode, false, nil)
	if ids(got) != "code,all" {
		t.Fatalf("code 不带跨用途：%s", ids(got))
	}
	got, _ = selectForPurpose(in, purposeAux, true, nil)
	if ids(got) != "chat,all,code*" {
		t.Fatalf("auxiliary：%s", ids(got))
	}
	// 空用途 = 不筛选
	if got, _ = selectForPurpose(in, "", true, nil); ids(got) != "all,chat,code" {
		t.Fatalf("空用途：%s", ids(got))
	}
	// 没有任何路由服务该用途：回退到全部路由（不标记跨用途）
	onlyCode := []routeCand{{RouteID: "code", ChannelID: "c2", Purposes: []string{"code"}}}
	got, pk = selectForPurpose(onlyCode, purposeChat, true, nil)
	if ids(got) != "code" || pk.Fallback != "all_routes" {
		t.Fatalf("回退：%s %+v", ids(got), pk)
	}
	// 路由分组优先于用途：分组外的明确用途排在分组内的“全部用途”之后
	grp := []routeCand{
		{RouteID: "in-all", ChannelID: "g1", InGroup: true},
		{RouteID: "out-chat", ChannelID: "o1", Purposes: []string{"chat"}},
		{RouteID: "in-code", ChannelID: "g2", InGroup: true, Purposes: []string{"code"}},
	}
	if got, _ = selectForPurpose(grp, purposeChat, true, nil); ids(got) != "in-all,out-chat,in-code*" {
		t.Fatalf("分组：%s", ids(got))
	}
	// 熔断中的明确用途排在健康的“全部用途”之后
	b := newBreaker(1, time.Minute)
	b.fail("c1")
	if got, _ = selectForPurpose(in, purposeChat, true, b); ids(got) != "all,chat,code*" {
		t.Fatalf("熔断：%s", ids(got))
	}
}

func TestAttemptPlan(t *testing.T) {
	var in []routeCand
	for i := 0; i < 5; i++ {
		in = append(in, routeCand{RouteID: fmt.Sprintf("p%d", i)})
	}
	for i := 0; i < 4; i++ {
		in = append(in, routeCand{RouteID: fmt.Sprintf("x%d", i), CrossPurpose: true})
	}
	if got := ids(attemptPlan(in)); got != "p0,p1,p2,x0*,x1*" {
		t.Fatalf("尝试计划：%s", got)
	}
	if got := ids(attemptPlan(in[:2])); got != "p0,p1" {
		t.Fatalf("没有跨用途时不变：%s", got)
	}
}

// ---------- 端到端：按用途选路由、回退、跨用途故障转移、与套餐限定共存 ----------

func TestRoutePurposeEndToEnd(t *testing.T) {
	e := newREnv(t)
	chatUp := okUp(t, "from-chat")
	codeUp := okUp(t, "from-code")
	chA := e.channel(t, "daily", chatUp.srv.URL)
	chB := e.channel(t, "long", codeUp.srv.URL)
	mid := e.model(t, "pm", chA, nil)
	e.routes(t, mid,
		map[string]any{"channelId": chA, "upstreamName": "up-a", "purposes": []string{"chat", "auxiliary"}},
		map[string]any{"channelId": chB, "upstreamName": "up-b", "purposes": []string{"code"}, "priority": 100})
	// 路由接口回显 purposes
	rs := jsonOf[struct {
		Data []struct {
			ChannelID string
			Purposes  []string
			Auto      bool
		}
	}](mustBody(e.call("GET", api5+"/platform/models/"+mid+"/routes", e.tok, nil)))
	if len(rs.Data) != 2 || len(rs.Data[0].Purposes) == 0 {
		t.Fatalf("路由回显：%+v", rs)
	}
	// 非法用途
	if c, _ := e.call("PUT", api5+"/platform/models/"+mid+"/routes", e.tok, map[string]any{"routes": []any{map[string]any{"channelId": chA, "upstreamName": "x", "purposes": []string{"media"}}}}); c != 400 {
		t.Fatalf("非法用途应 400：%d", c)
	}

	// 1) 日常对话走日常渠道（尽管长程路由优先级更高）
	if c, b := e.send("pm", nil); c != 200 || !strings.Contains(b, "from-chat") {
		t.Fatalf("日常：%d %s", c, b)
	}
	if chatUp.hits.Load() != 1 || codeUp.hits.Load() != 0 {
		t.Fatalf("日常应只打到日常渠道：%d %d", chatUp.hits.Load(), codeUp.hits.Load())
	}

	// 2) 普通聊天的长输入（没有工具循环）仍走日常渠道：长历史 / 记忆 / 项目资料不再把聊天升级到长程渠道
	if c, b := e.call("PUT", api5+"/platform/settings/routing_purpose", e.tok, map[string]any{"codeTokenThreshold": 1000}); c != 204 {
		t.Fatalf("设置：%d %s", c, b)
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/routing_purpose", e.tok, map[string]any{"codeTokenThreshold": 5}); c != 400 {
		t.Fatalf("非法阈值应 400：%d", c)
	}
	if c, b := e.send("pm", map[string]any{"text": strings.Repeat("长", 1500)}); c != 200 || !strings.Contains(b, "from-chat") {
		t.Fatalf("长输入：%d %s", c, b)
	}
	if codeUp.hits.Load() != 0 {
		t.Fatalf("普通聊天的长输入应留在日常渠道：%d", codeUp.hits.Load())
	}

	// 3) 工具循环随轮次升级：第一轮（日常渠道）返回工具调用，第二轮起（codeToolRounds=1）走长程渠道
	var toolRound atomic.Int32
	tooly := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		toolRound.Add(1)
		sseChunks(w, `{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"no_such_tool","arguments":"{}"}}]}}]}`,
			`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
	})
	chT := e.channel(t, "tooly", tooly.srv.URL)
	mid2 := e.model(t, "pm2", chT, nil)
	e.routes(t, mid2,
		map[string]any{"channelId": chT, "upstreamName": "up-t", "purposes": []string{"chat"}},
		map[string]any{"channelId": chB, "upstreamName": "up-b2", "purposes": []string{"code"}})
	_, _ = e.call("PUT", api5+"/platform/settings/routing_purpose", e.tok, map[string]any{"codeToolRounds": 1})
	before := codeUp.hits.Load()
	if c, b := e.send("pm2", nil); c != 200 || !strings.Contains(b, "from-code") {
		t.Fatalf("工具升级：%d %s", c, b)
	}
	if toolRound.Load() != 1 || codeUp.hits.Load() != before+1 {
		t.Fatalf("第一轮应在日常渠道、第二轮在长程渠道：%d %d", toolRound.Load(), codeUp.hits.Load()-before)
	}
	// 第二轮的请求里带着第一轮的 tool_call 与 tool 结果（OpenAI 兼容格式不变）
	msgs, _ := codeUp.last()["messages"].([]any)
	if len(msgs) < 3 || !strings.Contains(fmt.Sprint(msgs[len(msgs)-2]), "call_1") || !strings.Contains(fmt.Sprint(msgs[len(msgs)-1]), "tool") {
		t.Fatalf("回放格式：%v", msgs)
	}

	// 4) 没有日常路由：回退到全部路由，请求不失败
	mid3 := e.model(t, "pm3", chB, nil)
	e.routes(t, mid3, map[string]any{"channelId": chB, "upstreamName": "up-only-code", "purposes": []string{"code"}})
	if c, b := e.send("pm3", map[string]any{"text": "hi"}); c != 200 || !strings.Contains(b, "from-code") {
		t.Fatalf("回退：%d %s", c, b)
	}
	// 调试接口能看出回退
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", e.tok, nil))).ID
	dbg := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/route-groups/resolve?userId="+uid+"&model=pm3&purpose=chat", e.tok, nil)))
	if dbg["purposeFallback"] != "all_routes" {
		t.Fatalf("调试接口：%v", dbg)
	}
	dbg = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/route-groups/resolve?userId="+uid+"&model=pm&purpose=chat", e.tok, nil)))
	cs, _ := dbg["candidates"].([]any)
	if dbg["purposeFallback"] != "" || len(cs) != 2 || cs[1].(map[string]any)["crossPurpose"] != true {
		t.Fatalf("调试接口候选：%v", dbg)
	}

	// 5) 日常路由全部失败 → 跨用途回退到长程路由（默认开）；关掉后直接失败
	bad := errUp(t, 500)
	chBad := e.channel(t, "bad", bad.srv.URL)
	mid4 := e.model(t, "pm4", chBad, nil)
	e.routes(t, mid4,
		map[string]any{"channelId": chBad, "upstreamName": "up-bad", "purposes": []string{"chat"}},
		map[string]any{"channelId": chB, "upstreamName": "up-b4", "purposes": []string{"code"}})
	_, _ = e.call("PUT", api5+"/platform/settings/routing_purpose", e.tok, map[string]any{"codeTokenThreshold": 1000, "codeToolRounds": 3})
	if c, b := e.send("pm4", nil); c != 200 || !strings.Contains(b, "from-code") {
		t.Fatalf("跨用途回退：%d %s", c, b)
	}
	routeBreaker.reset()
	_, _ = e.call("PUT", api5+"/platform/settings/routing_purpose", e.tok, map[string]any{"crossPurposeFallback": false})
	if c, b := e.send("pm4", nil); c != 200 || !strings.Contains(b, `"status":"error"`) || strings.Contains(b, "from-code") {
		t.Fatalf("关闭跨用途回退后应失败：%d %s", c, b)
	}

	// 6) 与套餐限定共存：日常路由只给某个套餐（用户不在其中）→ 被套餐过滤 → 没有日常路由 → 回退到长程路由
	routeBreaker.reset()
	mid5 := e.model(t, "pm5", chA, nil)
	e.routes(t, mid5,
		map[string]any{"channelId": chA, "upstreamName": "up-a5", "purposes": []string{"chat"}, "planIds": []string{"8a1b7c2d-0000-4000-8000-000000000001"}},
		map[string]any{"channelId": chB, "upstreamName": "up-b5", "purposes": []string{"code"}})
	beforeA := chatUp.hits.Load()
	if c, b := e.send("pm5", nil); c != 200 || !strings.Contains(b, "from-code") || chatUp.hits.Load() != beforeA {
		t.Fatalf("套餐限定：%d %s", c, b)
	}

	// 7) 用途关闭：不按用途筛选，按优先级（长程路由优先级 100）
	_, _ = e.call("PUT", api5+"/platform/settings/routing_purpose", e.tok, map[string]any{"enabled": false})
	if c, b := e.send("pm", nil); c != 200 || !strings.Contains(b, "from-code") {
		t.Fatalf("关闭用途：%d %s", c, b)
	}
}
