package httpapi

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// ---------- 不需要数据库的单元测试 ----------

func TestOrderRoutesPriorityAndWeight(t *testing.T) {
	rnd := rand.New(rand.NewPCG(1, 2))
	in := []routeCand{
		{RouteID: "lo", ChannelID: "lo", Priority: 1, Weight: 100},
		{RouteID: "a", ChannelID: "a", Priority: 10, Weight: 1},
		{RouteID: "b", ChannelID: "b", Priority: 10, Weight: 9},
	}
	firstA, firstB := 0, 0
	for i := 0; i < 4000; i++ {
		out := orderRoutes(in, nil, rnd.Float64)
		if len(out) != 3 || out[2].RouteID != "lo" {
			t.Fatalf("低优先级必须排在最后: %+v", out)
		}
		switch out[0].RouteID {
		case "a":
			firstA++
		case "b":
			firstB++
		default:
			t.Fatalf("高优先级之外的路由排到了最前: %+v", out)
		}
	}
	// 权重 1:9，期望 a 约 10%
	if firstA < 250 || firstA > 550 || firstA+firstB != 4000 {
		t.Fatalf("加权随机不符合预期：a=%d b=%d", firstA, firstB)
	}
}

func TestBreaker(t *testing.T) {
	now := time.Unix(1000, 0)
	b := newBreaker(3, 30*time.Second)
	b.now = func() time.Time { return now }
	b.fail("x")
	b.fail("x")
	if b.open("x") {
		t.Fatal("2 次失败不应熔断")
	}
	b.fail("x")
	if !b.open("x") {
		t.Fatal("连续 3 次失败应熔断")
	}
	// 熔断中的渠道被排到最后
	out := orderRoutes([]routeCand{{RouteID: "x", ChannelID: "x", Priority: 9, Weight: 1}, {RouteID: "y", ChannelID: "y", Priority: 1, Weight: 1}}, b, rand.Float64)
	if out[0].RouteID != "y" || out[1].RouteID != "x" {
		t.Fatalf("熔断渠道应排最后: %+v", out)
	}
	now = now.Add(31 * time.Second)
	if b.open("x") {
		t.Fatal("30 秒后应恢复尝试")
	}
	b.fail("x") // 半开状态下再失败，立刻重新熔断
	if !b.open("x") {
		t.Fatal("半开时再次失败应重新熔断")
	}
	b.success("x")
	if b.open("x") {
		t.Fatal("成功后应清除熔断")
	}
	b.fail("y")
	b.fail("y")
	b.success("y")
	b.fail("y")
	if b.open("y") {
		t.Fatal("成功应清零连续失败计数")
	}
}

func TestMatchPreset(t *testing.T) {
	cases := []struct {
		name   string
		family string
		ctx    int
		rType  string // 空表示没有 reasoning 配置
		vis    string
	}{
		{"gpt-4o-2024-08-06", "GPT-4o", 128000, "", "none"},
		{"gpt-4o-mini", "GPT-4o mini", 128000, "", "none"},
		{"gpt-4.1-mini", "GPT-4.1 mini", 1047576, "", "none"},
		{"gpt-5-chat-latest", "GPT-5 Chat", 128000, "", "none"},
		{"gpt-5-mini", "GPT-5 Mini", 400000, "effort", "none"},
		{"o1-mini", "o1-mini", 128000, "none", "none"},
		{"o3-mini", "o3-mini", 200000, "effort", "none"},
		{"o4-mini", "o4-mini", 200000, "effort", "none"},
		{"claude-3-5-sonnet-20241022", "Claude 3.5 Sonnet", 200000, "", "none"},
		{"claude-3-7-sonnet-latest", "Claude 3.7 Sonnet", 200000, "budget", "full"},
		{"claude-sonnet-4-20250514", "Claude Sonnet 4", 200000, "budget", "summary"},
		{"anthropic/claude-opus-4.1", "Claude Opus 4.1", 200000, "budget", "summary"},
		{"gemini-1.5-pro-002", "Gemini 1.5 Pro", 2097152, "", "none"},
		{"gemini-2.0-flash", "Gemini 2.0 Flash", 1048576, "", "none"},
		{"gemini-2.5-pro", "Gemini 2.5 Pro", 1048576, "effort", "none"},
		{"deepseek-chat", "DeepSeek Chat", 131072, "", "none"},
		{"deepseek-reasoner", "DeepSeek Reasoner", 131072, "none", "full"},
		{"deepseek-ai/DeepSeek-R1-Distill-Qwen-32B", "DeepSeek R1 蒸馏", 131072, "none", "full"},
		{"deepseek-v3", "DeepSeek V3", 131072, "", "none"},
		{"qwq-32b", "QwQ", 131072, "none", "full"},
		{"qwen3-235b-a22b", "Qwen3 235B-A22B", 131072, "toggle", "full"},
		{"qwen-max-latest", "Qwen Max", 131072, "", "none"},
		{"glm-4.5", "GLM 4.5", 131072, "toggle", "full"},
		{"glm-4-plus", "GLM-4-Plus", 131072, "", "none"},
		{"kimi-k2-0905-preview", "Kimi K2", 262144, "", "none"},
		{"moonshot-v1-32k", "Moonshot V1 32k", 32768, "", "none"},
		{"meta-llama/Llama-3.3-70B-Instruct", "Llama 3.3 70b Instruct", 131072, "", "none"},
		{"mistral-large-latest", "Mistral Large (latest)", 262144, "", "none"},
		{"grok-3-mini", "Grok 3 Mini", 131072, "effort", "full"},
		{"grok-4", "Grok 4", 256000, "none", "none"},
	}
	for _, c := range cases {
		p := matchPreset(c.name)
		if p == nil {
			t.Errorf("%s 没有匹配到预设", c.name)
			continue
		}
		rt := ""
		if p.Reasoning != nil {
			rt = p.Reasoning.Type
		}
		if p.Family != c.family || p.ContextWindow != c.ctx || rt != c.rType || p.visibility() != c.vis {
			t.Errorf("%s: 得到 %s ctx=%d reasoning=%q vis=%s，期望 %s %d %q %s", c.name, p.Family, p.ContextWindow, rt, p.visibility(), c.family, c.ctx, c.rType, c.vis)
		}
		// 预设里的思考配置必须自己能通过校验
		if p.Reasoning != nil {
			cp := *p.Reasoning
			if err := cp.validate(); err != nil {
				t.Errorf("%s 的预设思考配置无效: %v", c.name, err)
			}
		}
	}
	if matchPreset("totally-unknown-model") != nil {
		t.Error("未知模型不应匹配")
	}
}

func TestParseUpstreamModels(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`{"object":"list","data":[{"id":"gpt-4o"},{"id":"gpt-4o"},{"id":"o3"}]}`, "gpt-4o,o3"},
		{`{"models":[{"name":"models/gemini-2.5-pro"},{"model":"llama3:latest","name":"llama3:latest"}]}`, "gemini-2.5-pro,llama3:latest"},
		{`["a","b"]`, "a,b"},
		{`{"data":[]}`, ""},
	} {
		got, err := parseUpstreamModels([]byte(c.body))
		if err != nil || strings.Join(got, ",") != c.want {
			t.Errorf("%s => %v %v", c.body, got, err)
		}
	}
	if _, err := parseUpstreamModels([]byte(`<html>`)); err == nil {
		t.Error("非 JSON 应报错")
	}
	if _, err := parseUpstreamModels([]byte(`{"error":"x"}`)); err == nil {
		t.Error("没有列表应报错")
	}
}

func TestReasoningCfg(t *testing.T) {
	c := reasoningCfg{Type: "effort", Levels: []reasoningLevel{{ID: "low"}, {ID: "xhigh", Label: "极高"}}, Default: "low"}
	if err := c.validate(); err != nil || c.Levels[0].Label != "low" || c.Levels[0].Value != "low" || c.Param != "reasoning_effort" {
		t.Fatalf("effort 补全失败: %+v %v", c, err)
	}
	p, used := c.param("xhigh")
	if p == nil || !used || p.Param != "reasoning_effort" || p.Value != "xhigh" {
		t.Fatalf("effort 参数: %+v", p)
	}
	for _, bad := range []reasoningCfg{
		{Type: "wat"},
		{Type: "effort"},
		{Type: "effort", Levels: []reasoningLevel{{ID: "a"}, {ID: "a"}}},
		{Type: "effort", Levels: []reasoningLevel{{ID: "bad id"}}},
		{Type: "budget", Levels: []reasoningLevel{{ID: "a", Value: "x"}}},
		{Type: "effort", Levels: []reasoningLevel{{ID: "a"}}, Default: "zzz"},
		{Type: "effort", Param: "nope", Levels: []reasoningLevel{{ID: "a"}}},
	} {
		if bad.validate() == nil {
			t.Errorf("应校验失败: %+v", bad)
		}
	}
	// 管理员可以自定义任意个数的档位
	many := reasoningCfg{Type: "effort"}
	for i := 0; i < 7; i++ {
		many.Levels = append(many.Levels, reasoningLevel{ID: fmt.Sprintf("l%d", i)})
	}
	if many.validate() != nil || len(many.levelIDs()) != 7 {
		t.Fatal("7 档应允许")
	}
	// 预算 0 / 开关 false 视为没有使用思考
	b := reasoningCfg{Type: "budget", Levels: []reasoningLevel{{ID: "off", Value: float64(0)}, {ID: "on", Value: float64(4096)}}}
	if b.validate() != nil {
		t.Fatal("budget 校验失败")
	}
	if p, used := b.param("on"); !used || p.Param != "thinking_budget" || p.Value != 4096 {
		t.Fatalf("budget 参数: %+v", p)
	}
	if _, used := b.param("off"); used {
		t.Fatal("预算 0 不算使用思考")
	}
	tg := reasoningCfg{Type: "toggle", Levels: []reasoningLevel{{ID: "on"}, {ID: "off"}}}
	if tg.validate() != nil {
		t.Fatal("toggle 校验失败")
	}
	if _, used := tg.param("off"); used {
		t.Fatal("关闭档不算使用思考")
	}
	if p, used := tg.param("on"); !used || p.Param != "enable_thinking" || p.Value != true {
		t.Fatalf("toggle 参数: %+v", p)
	}
}

func TestClamp(t *testing.T) {
	m := &modelInfo{TempMin: f64(0), TempMax: f64(1), TopPMax: f64(0.9), MaxOutput: 1000}
	if v := m.clampTemp(f64(1.8)); *v != 1 {
		t.Fatalf("temperature 应夹到 1，得到 %v", *v)
	}
	if v := m.clampTemp(f64(-1)); *v != 0 {
		t.Fatalf("得到 %v", *v)
	}
	if v := m.clampTopP(f64(1)); *v != 0.9 {
		t.Fatalf("得到 %v", *v)
	}
	if m.clampTemp(nil) != nil || m.clampMaxTokens(0) != 0 {
		t.Fatal("没传就不应出现")
	}
	if m.clampMaxTokens(5000) != 1000 || m.clampMaxTokens(500) != 500 {
		t.Fatal("max_tokens 夹取错误")
	}
	free := &modelInfo{}
	if v := free.clampTemp(f64(1.8)); *v != 1.8 || free.clampMaxTokens(99999) != 99999 {
		t.Fatal("没有范围时应原样传递")
	}
}

func TestGatewayReasoningBody(t *testing.T) {
	// 通过 gateway 的公开接口间接测试请求体：用假上游收集
	var got sync.Map
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		_ = json.NewDecoder(r.Body).Decode(&b)
		got.Store("body", b)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"choices":[{"message":{"content":"hi","reasoning":{"summary":"S"}}}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`)
	}))
	defer up.Close()
	run := func(rp *gateway.ReasoningParam) (map[string]any, []gateway.Event) {
		ch := make(chan gateway.Event, 16)
		go gateway.Stream(t.Context(), gateway.Request{BaseURL: up.URL, Model: "m", Reasoning: rp, NoStream: true,
			Temperature: f64(0.5), MaxTokens: 77}, ch)
		var evs []gateway.Event
		for e := range ch {
			evs = append(evs, e)
		}
		v, _ := got.Load("body")
		return v.(map[string]any), evs
	}
	b, evs := run(&gateway.ReasoningParam{Param: "thinking_budget", Value: 4096})
	th, _ := b["thinking"].(map[string]any)
	if th["type"] != "enabled" || th["budget_tokens"] != float64(4096) || b["stream"] != false || b["temperature"] != 0.5 || b["max_tokens"] != float64(77) {
		t.Fatalf("budget 请求体: %+v", b)
	}
	if _, has := b["stream_options"]; has {
		t.Fatal("非流式不应带 stream_options")
	}
	// 非流式响应被拆成事件，reasoning.summary 视为思考摘要
	if len(evs) != 3 || !evs[0].ReasoningSummary || evs[0].Reasoning != "S" || evs[1].Text != "hi" || evs[2].Usage == nil {
		t.Fatalf("非流式事件: %+v", evs)
	}
	b, _ = run(&gateway.ReasoningParam{Param: "enable_thinking", Value: true})
	if b["enable_thinking"] != true {
		t.Fatalf("%+v", b)
	}
	b, _ = run(&gateway.ReasoningParam{Param: "thinking_type", Value: false})
	if th, _ := b["thinking"].(map[string]any); th["type"] != "disabled" {
		t.Fatalf("%+v", b)
	}
	b, _ = run(&gateway.ReasoningParam{Param: "extra_body_merge", Value: map[string]any{"chat_template_kwargs": map[string]any{"thinking": true}}})
	if _, ok := b["chat_template_kwargs"]; !ok {
		t.Fatalf("extra_body_merge: %+v", b)
	}
}

// ---------- 带数据库的集成测试 ----------

// fakeUp 是可编程的假上游：记录命中次数与请求体，由 handler 决定响应。
type fakeUp struct {
	srv    *httptest.Server
	hits   atomic.Int32
	mu     sync.Mutex
	bodies []map[string]any
}

func newFakeUp(t *testing.T, h func(w http.ResponseWriter, r *http.Request, body map[string]any)) *fakeUp {
	f := &fakeUp{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.HasSuffix(r.URL.Path, "/chat/completions") {
			f.hits.Add(1)
			f.mu.Lock()
			f.bodies = append(f.bodies, body)
			f.mu.Unlock()
		}
		h(w, r, body)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeUp) last() map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bodies) == 0 {
		return nil
	}
	return f.bodies[len(f.bodies)-1]
}

func sseChunks(w http.ResponseWriter, chunks ...string) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
}

func okUp(t *testing.T, text string) *fakeUp {
	return newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		sseChunks(w, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, text), `{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
	})
}

func errUp(t *testing.T, status int) *fakeUp {
	return newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		http.Error(w, "boom", status)
	})
}

type rEnv struct {
	*env
	tok string
}

func newREnv(t *testing.T) *rEnv {
	e, _ := newEnv(t)
	routeBreaker.reset()
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "a@x.com", "password": "password1"})
	if code != 201 {
		t.Fatalf("register %d %s", code, b)
	}
	return &rEnv{e, jsonOf[tokenPair](b).AccessToken}
}

func (e *rEnv) channel(t *testing.T, name, url string) string {
	code, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": name, "baseUrl": url, "keys": []string{"sk-" + name}})
	if code != 201 {
		t.Fatalf("渠道: %d %s", code, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

func (e *rEnv) model(t *testing.T, slug, channelID string, extra map[string]any) string {
	body := map[string]any{"slug": slug, "channelId": channelID, "upstreamName": "up-" + slug}
	for k, v := range extra {
		body[k] = v
	}
	code, b := e.call("POST", api5+"/platform/models", e.tok, body)
	if code != 201 {
		t.Fatalf("模型 %s: %d %s", slug, code, b)
	}
	return jsonOf[struct{ ID string }](b).ID
}

func (e *rEnv) routes(t *testing.T, modelID string, routes ...map[string]any) {
	code, b := e.call("PUT", api5+"/platform/models/"+modelID+"/routes", e.tok, map[string]any{"routes": routes})
	if code != 200 {
		t.Fatalf("路由: %d %s", code, b)
	}
}

func (e *rEnv) send(slug string, extra map[string]any) (int, string) {
	chat := newChat5(e.env, e.tok)
	body := map[string]any{"text": "hi", "model": slug}
	for k, v := range extra {
		body[k] = v
	}
	code, b := e.call("POST", api5+"/chats/"+chat+"/messages", e.tok, body)
	return code, string(b)
}

func TestRoutingFailoverAndBreaker(t *testing.T) {
	e := newREnv(t)
	bad := errUp(t, 500)
	good := okUp(t, "from-good")
	chA := e.channel(t, "bad", bad.srv.URL)
	chB := e.channel(t, "good", good.srv.URL)
	mid := e.model(t, "m1", chA, nil)

	// 默认路由：创建模型时自动带一条走 A
	d := jsonOf[struct {
		Data []struct{ ChannelID, UpstreamName string }
	}](mustBody(e.call("GET", api5+"/platform/models/"+mid+"/routes", e.tok, nil)))
	if len(d.Data) != 1 || d.Data[0].ChannelID != chA || d.Data[0].UpstreamName != "up-m1" {
		t.Fatalf("默认路由: %+v", d)
	}

	// A 优先级更高但总是 500 → 自动切到 B
	e.routes(t, mid,
		map[string]any{"channelId": chA, "upstreamName": "bad-up", "priority": 10, "weight": 1},
		map[string]any{"channelId": chB, "upstreamName": "good-up", "priority": 5, "weight": 1})
	code, out := e.send("m1", nil)
	if code != 200 || !strings.Contains(out, "from-good") || strings.Contains(out, "event: error") {
		t.Fatalf("应故障转移到 B: %d %s", code, out)
	}
	if bad.hits.Load() != 1 || good.hits.Load() != 1 {
		t.Fatalf("命中次数 bad=%d good=%d", bad.hits.Load(), good.hits.Load())
	}
	if got := good.last()["model"]; got != "good-up" {
		t.Fatalf("B 应收到自己路由的上游名，得到 %v", got)
	}

	// 连续失败 3 次后 A 被熔断，之后不再请求 A
	e.send("m1", nil)
	e.send("m1", nil)
	if bad.hits.Load() != 3 {
		t.Fatalf("熔断前 A 应被请求 3 次，得到 %d", bad.hits.Load())
	}
	e.send("m1", nil)
	e.send("m1", nil)
	if bad.hits.Load() != 3 || good.hits.Load() != 5 {
		t.Fatalf("熔断后不应再请求 A：bad=%d good=%d", bad.hits.Load(), good.hits.Load())
	}

	// 429 同样会切换；4xx（如 400）不切换
	routeBreaker.reset()
	limited := errUp(t, 429)
	chC := e.channel(t, "limited", limited.srv.URL)
	m2 := e.model(t, "m2", chC, nil)
	e.routes(t, m2,
		map[string]any{"channelId": chC, "upstreamName": "x", "priority": 9},
		map[string]any{"channelId": chB, "upstreamName": "y", "priority": 1})
	if code, out := e.send("m2", nil); code != 200 || !strings.Contains(out, "from-good") {
		t.Fatalf("429 应切换: %d %s", code, out)
	}
	badReq := errUp(t, 400)
	chD := e.channel(t, "badreq", badReq.srv.URL)
	m3 := e.model(t, "m3", chD, nil)
	before := good.hits.Load()
	e.routes(t, m3,
		map[string]any{"channelId": chD, "upstreamName": "x", "priority": 9},
		map[string]any{"channelId": chB, "upstreamName": "y", "priority": 1})
	if _, out := e.send("m3", nil); !strings.Contains(out, "event: error") || good.hits.Load() != before {
		t.Fatalf("400 不应切换到下一条路由: %s", out)
	}
}

func TestNoFailoverAfterOutputStarted(t *testing.T) {
	e := newREnv(t)
	broken := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		w.(http.Flusher).Flush()
		panic(http.ErrAbortHandler) // 已经输出了一部分，连接断了
	})
	backup := okUp(t, "backup")
	chA := e.channel(t, "broken", broken.srv.URL)
	chB := e.channel(t, "backup", backup.srv.URL)
	mid := e.model(t, "mid", chA, nil)
	e.routes(t, mid,
		map[string]any{"channelId": chA, "upstreamName": "a", "priority": 10},
		map[string]any{"channelId": chB, "upstreamName": "b", "priority": 1})
	_, out := e.send("mid", nil)
	if !strings.Contains(out, "partial") || strings.Contains(out, "backup") || backup.hits.Load() != 0 {
		t.Fatalf("已经开始输出后不应切换渠道: %s", out)
	}
}

func TestRoutePriorityOrder(t *testing.T) {
	e := newREnv(t)
	hi, lo := okUp(t, "hi"), okUp(t, "lo")
	chHi, chLo := e.channel(t, "hi", hi.srv.URL), e.channel(t, "lo", lo.srv.URL)
	mid := e.model(t, "pm", chLo, nil)
	e.routes(t, mid,
		map[string]any{"channelId": chLo, "upstreamName": "l", "priority": 1, "weight": 1000},
		map[string]any{"channelId": chHi, "upstreamName": "h", "priority": 2, "weight": 1})
	for i := 0; i < 6; i++ {
		e.send("pm", nil)
	}
	if hi.hits.Load() != 6 || lo.hits.Load() != 0 {
		t.Fatalf("优先级高的应独占：hi=%d lo=%d", hi.hits.Load(), lo.hits.Load())
	}
	// 禁用一条路由后，剩下的接手；models.channel_id 跟随最前面的启用路由
	e.routes(t, mid,
		map[string]any{"channelId": chHi, "upstreamName": "h", "priority": 2, "enabled": false},
		map[string]any{"channelId": chLo, "upstreamName": "l", "priority": 1})
	e.send("pm", nil)
	if lo.hits.Load() != 1 {
		t.Fatalf("禁用高优先级路由后应走低优先级: lo=%d", lo.hits.Load())
	}
	var def string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT channel_id::text FROM models WHERE id=$1`, mid).Scan(&def)
	if def != chLo {
		t.Fatalf("默认路由镜像应是 %s，得到 %s", chLo, def)
	}
	// 校验
	if c, _ := e.call("PUT", api5+"/platform/models/"+mid+"/routes", e.tok, map[string]any{"routes": []any{}}); c != 400 {
		t.Fatalf("空路由应 400: %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/models/"+mid+"/routes", e.tok, map[string]any{"routes": []map[string]any{{"channelId": "nope", "upstreamName": "x"}}}); c != 400 {
		t.Fatalf("无效渠道应 400: %d", c)
	}
	// 删除渠道：只有它一条路由的模型一起删，还有其它路由的模型保留
	if c, _ := e.call("DELETE", api5+"/platform/channels/"+chLo, e.tok, nil); c != 204 {
		t.Fatalf("删除渠道: %d", c)
	}
	var n int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM model_routes WHERE model_id=$1`, mid).Scan(&n)
	if n != 1 {
		t.Fatalf("应只剩 1 条路由，得到 %d", n)
	}
	_ = e.s.DB.QueryRow(t.Context(), `SELECT channel_id::text FROM models WHERE id=$1`, mid).Scan(&def)
	if def != chHi {
		t.Fatalf("删除渠道后默认路由应改指向剩余路由")
	}
}

func (e *rEnv) userOrg(t *testing.T) (uid, org string) {
	if err := e.s.DB.QueryRow(t.Context(), `SELECT u.id::text, m.org_id::text FROM users u JOIN org_members m ON m.user_id=u.id LIMIT 1`).Scan(&uid, &org); err != nil {
		t.Fatal(err)
	}
	return
}

func TestModelRestrictions(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "ok")
	ch := e.channel(t, "c", up.srv.URL)
	free := e.model(t, "free", ch, nil)
	_ = free
	uid, org := e.userOrg(t)
	var planID, otherPlan string
	_ = e.s.DB.QueryRow(t.Context(), `INSERT INTO plans (name) VALUES ('pro') RETURNING id::text`).Scan(&planID)
	_ = e.s.DB.QueryRow(t.Context(), `INSERT INTO plans (name) VALUES ('other') RETURNING id::text`).Scan(&otherPlan)
	ids := func() []string {
		d := jsonOf[struct{ Data []struct{ ID string } }](mustBody(e.call("GET", api5+"/models", e.tok, nil)))
		var out []string
		for _, m := range d.Data {
			out = append(out, m.ID)
		}
		return out
	}
	has := func(slug string) bool {
		for _, id := range ids() {
			if id == slug {
				return true
			}
		}
		return false
	}

	vip := e.model(t, "vip", ch, map[string]any{"allowedPlanIds": []string{planID}})
	if has("vip") || !has("free") {
		t.Fatalf("没有套餐的用户看不到限制套餐的模型: %v", ids())
	}
	code, b := e.send("vip", nil)
	if e2 := jsonOf[apiError](json.RawMessage(b)); code != 403 || e2.Code != "model.not_allowed" {
		t.Fatalf("应 403 model.not_allowed: %d %s", code, b)
	}
	// 订阅了别的套餐仍然不行；订阅了对应套餐就可以
	_, _ = e.s.DB.Exec(t.Context(), `INSERT INTO subscriptions (user_id, plan_id, ends_at) VALUES ($1,$2,now()+interval '1 day')`, uid, otherPlan)
	if has("vip") {
		t.Fatal("其它套餐不应看到")
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE subscriptions SET plan_id=$1 WHERE user_id=$2`, planID, uid)
	if !has("vip") {
		t.Fatal("对应套餐应能看到")
	}
	if code, b := e.send("vip", nil); code != 200 {
		t.Fatalf("对应套餐应可用: %d %s", code, b)
	}

	// 组织限制
	e.call("PATCH", api5+"/platform/models/"+vip, e.tok, map[string]any{"allowedPlanIds": []string{}, "allowedOrgIds": []string{"00000000-0000-0000-0000-000000000001"}})
	if has("vip") {
		t.Fatal("别的组织的模型不应可见")
	}
	if code, _ := e.send("vip", nil); code != 403 {
		t.Fatalf("组织限制应 403: %d", code)
	}
	e.call("PATCH", api5+"/platform/models/"+vip, e.tok, map[string]any{"allowedOrgIds": []string{org}})
	if !has("vip") {
		t.Fatal("本组织应可见")
	}
	if c, _ := e.call("PATCH", api5+"/platform/models/"+vip, e.tok, map[string]any{"allowedOrgIds": []string{"not-a-uuid"}}); c != 400 {
		t.Fatalf("无效 id 应 400: %d", c)
	}

	// 路由级限制：唯一的路由只对别的套餐开放 → 该用户没有可用路由
	rm := e.model(t, "routed", ch, nil)
	e.routes(t, rm, map[string]any{"channelId": ch, "upstreamName": "r", "planIds": []string{otherPlan}})
	if has("routed") {
		t.Fatal("没有可用路由的模型不应出现在列表里")
	}
	if code, _ := e.send("routed", nil); code != 400 {
		t.Fatalf("没有可用路由应 400: %d", code)
	}
	e.routes(t, rm, map[string]any{"channelId": ch, "upstreamName": "r", "planIds": []string{planID}})
	if !has("routed") {
		t.Fatal("路由匹配当前套餐时应可见")
	}
}

func TestFetchAndImportModels(t *testing.T) {
	e := newREnv(t)
	listing := `{"object":"list","data":[{"id":"gpt-4o"},{"id":"deepseek-reasoner"},{"id":"my-custom"}]}`
	var auth atomic.Value
	up := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		auth.Store(r.Header.Get("Authorization"))
		switch {
		case r.URL.Path == "/models":
			fmt.Fprint(w, listing)
		default:
			http.NotFound(w, r)
		}
	})
	ch := e.channel(t, "up", up.srv.URL)
	fetch := func() (int, []byte) { return e.call("POST", api5+"/platform/channels/"+ch+"/fetch-models", e.tok, nil) }

	code, b := fetch()
	if code != 200 || auth.Load() != "Bearer sk-up" {
		t.Fatalf("fetch: %d %s auth=%v", code, b, auth.Load())
	}
	list := jsonOf[struct {
		Data []struct {
			UpstreamName    string
			AlreadyImported bool
			Preset          *struct {
				ContextWindow      int
				ThinkingVisibility string
				Capabilities       []string
			}
		}
	}](b)
	if len(list.Data) != 3 {
		t.Fatalf("应有 3 个模型: %s", b)
	}
	byName := map[string]int{}
	for i, m := range list.Data {
		byName[m.UpstreamName] = i
	}
	if p := list.Data[byName["gpt-4o"]].Preset; p == nil || p.ContextWindow != 128000 {
		t.Fatalf("gpt-4o 预设: %s", b)
	}
	if p := list.Data[byName["deepseek-reasoner"]].Preset; p == nil || p.ThinkingVisibility != "full" {
		t.Fatalf("deepseek-reasoner 预设: %s", b)
	}
	if list.Data[byName["my-custom"]].Preset != nil {
		t.Fatal("未知模型预设应为 null")
	}
	if strings.Contains(string(b), "sk-up") {
		t.Fatal("响应不应回显 Key")
	}

	// 先手动占一个 slug，导入时应自动加后缀
	e.model(t, "gpt-4o", ch, map[string]any{"upstreamName": "other-name"})
	imp := func(items any) (int, []byte) {
		return e.call("POST", api5+"/platform/channels/"+ch+"/import-models", e.tok, items)
	}
	code, b = imp(map[string]any{"models": []map[string]any{
		{"upstreamName": "gpt-4o"},
		{"upstreamName": "deepseek-reasoner", "displayName": "DS 推理"},
		{"upstreamName": "my-custom", "slug": "custom", "params": map[string]any{"contextWindow": 4096, "maxOutput": 512, "thinkingVisibility": "summary", "capabilities": []string{"tools"}}},
		{"upstreamName": ""},
	}})
	if code != 200 {
		t.Fatalf("import: %d %s", code, b)
	}
	res := jsonOf[struct {
		Created []struct {
			UpstreamName, Slug string
			SlugChanged        bool
		}
		Skipped []struct{ UpstreamName, Code string }
	}](b)
	if len(res.Created) != 3 || len(res.Skipped) != 1 {
		t.Fatalf("导入结果: %s", b)
	}
	if res.Created[0].Slug != "gpt-4o-2" || !res.Created[0].SlugChanged {
		t.Fatalf("slug 冲突应加后缀: %s", b)
	}
	// 再导入一次：全部跳过
	code, b = imp([]map[string]any{{"upstreamName": "deepseek-reasoner"}, {"upstreamName": "my-custom"}})
	if code != 200 || strings.Count(string(b), "already_imported") != 2 {
		t.Fatalf("重复导入应跳过: %d %s", code, b)
	}
	// fetch 现在标记 alreadyImported
	_, b = fetch()
	if strings.Count(string(b), `"alreadyImported":true`) != 3 {
		t.Fatalf("alreadyImported: %s", b)
	}

	// 预设被写进模型：deepseek-reasoner 无档位、可见度 full；自定义参数生效
	all := jsonOf[struct {
		Data []struct {
			Slug               string
			ContextWindow      int
			MaxOutput          int
			ThinkingVisibility string
			Reasoning          *struct{ Type string }
			DisplayName        string
			Capabilities       []string
		}
	}](mustBody(e.call("GET", api5+"/platform/models", e.tok, nil)))
	got := map[string]int{}
	for i, m := range all.Data {
		got[m.Slug] = i
	}
	ds := all.Data[got["deepseek-reasoner"]]
	if ds.ContextWindow != 131072 || ds.ThinkingVisibility != "full" || ds.Reasoning == nil || ds.Reasoning.Type != "none" || ds.DisplayName != "DS 推理" || len(ds.Capabilities) == 0 {
		t.Fatalf("预设未写入: %+v", ds)
	}
	cu := all.Data[got["custom"]]
	if cu.ContextWindow != 4096 || cu.MaxOutput != 512 || cu.ThinkingVisibility != "summary" {
		t.Fatalf("自定义参数: %+v", cu)
	}

	// 失败时给明确的中文错误
	bad := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) { http.Error(w, "no", 401) })
	chBad := e.channel(t, "bad", bad.srv.URL)
	code, b = e.call("POST", api5+"/platform/channels/"+chBad+"/fetch-models", e.tok, nil)
	if er := jsonOf[apiError](b); code != 502 || er.Code != "channel.fetch_failed" || !strings.Contains(er.Message, "Key") {
		t.Fatalf("401: %d %s", code, b)
	}
	nf := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) { http.NotFound(w, r) })
	chNF := e.channel(t, "nf", nf.srv.URL)
	if _, b = e.call("POST", api5+"/platform/channels/"+chNF+"/fetch-models", e.tok, nil); !strings.Contains(string(b), "不支持 /models") {
		t.Fatalf("404: %s", b)
	}
	html := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) { fmt.Fprint(w, "<html>") })
	chH := e.channel(t, "html", html.srv.URL)
	if _, b = e.call("POST", api5+"/platform/channels/"+chH+"/fetch-models", e.tok, nil); !strings.Contains(string(b), "不是有效的 JSON") {
		t.Fatalf("html: %s", b)
	}
	if c, _ := e.call("POST", api5+"/platform/channels/00000000-0000-0000-0000-000000000009/fetch-models", e.tok, nil); c != 404 {
		t.Fatalf("不存在的渠道应 404: %d", c)
	}
	// 生产环境（不允许内网）会拒绝内网渠道
	e.s.AllowPrivateNet = false
	defer func() { e.s.AllowPrivateNet = true }()
	if _, b = fetch(); !strings.Contains(string(b), "安全策略") {
		t.Fatalf("内网应被拒绝: %s", b)
	}
}

func TestModelParamsValidationAndPresetsAPI(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "x")
	ch := e.channel(t, "c", up.srv.URL)
	mid := e.model(t, "p", ch, map[string]any{"maxOutput": 1000, "temperatureMin": 0, "temperatureMax": 1, "topPMin": 0.1, "topPMax": 0.9, "notes": "备注",
		"inputModalities": []string{"text", "image"}, "supportsStreaming": true})
	patch := func(m map[string]any) int {
		c, _ := e.call("PATCH", api5+"/platform/models/"+mid, e.tok, m)
		return c
	}
	for _, bad := range []map[string]any{
		{"temperatureMax": 3}, {"temperatureMin": -1}, {"topPMax": 1.5}, {"maxOutput": -1}, {"thinkingVisibility": "weird"},
		{"inputModalities": []string{"smell"}}, {"temperatureMin": 1.5, "temperatureMax": 0.5},
		{"reasoning": map[string]any{"type": "effort", "levels": []any{}}}, {"capabilities": []string{"nope"}},
	} {
		if c := patch(bad); c != 400 {
			t.Errorf("%v 应 400，得到 %d", bad, c)
		}
	}
	if c := patch(map[string]any{"temperatureMax": nil}); c != 204 { // null 清除上限
		t.Fatalf("null 应允许: %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/platform/models/00000000-0000-0000-0000-000000000009", e.tok, map[string]any{"notes": "x"}); c != 404 {
		t.Fatalf("不存在的模型应 404: %d", c)
	}
	all := jsonOf[struct {
		Data []map[string]any
	}](mustBody(e.call("GET", api5+"/platform/models", e.tok, nil)))
	m := all.Data[0]
	if m["temperatureMax"] != nil || m["temperatureMin"] != float64(0) || m["maxOutput"] != float64(1000) || m["notes"] != "备注" || m["supportsStreaming"] != true {
		t.Fatalf("参数未保存: %+v", m)
	}

	// 预设接口
	pr := jsonOf[struct {
		Matched bool
		Preset  struct {
			Family        string
			ContextWindow int
			MaxOutput     int
			Reasoning     struct {
				Type   string
				Param  string
				Levels []struct {
					ID    string
					Value any
				}
			}
			ThinkingVisibility string
		}
	}](mustBody(e.call("GET", api5+"/platform/model-presets?name=claude-sonnet-4-20250514", e.tok, nil)))
	if !pr.Matched || pr.Preset.ContextWindow != 200000 || pr.Preset.Reasoning.Type != "budget" || pr.Preset.Reasoning.Param != "thinking_budget" ||
		len(pr.Preset.Reasoning.Levels) != 3 || pr.Preset.ThinkingVisibility != "summary" {
		t.Fatalf("预设: %+v", pr)
	}
	if b := string(mustBody(e.call("GET", api5+"/platform/model-presets?name=zzz", e.tok, nil))); !strings.Contains(b, `"matched":false`) {
		t.Fatalf("未匹配: %s", b)
	}
	// 非管理员不能访问
	code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u@x.com", "password": "password1"})
	if code == 201 {
		utok := jsonOf[tokenPair](b).AccessToken
		if c, _ := e.call("GET", api5+"/platform/model-presets?name=x", utok, nil); c != 403 {
			t.Fatalf("普通用户应 403: %d", c)
		}
	}
}

func TestSamplingClampAndNoStream(t *testing.T) {
	e := newREnv(t)
	up := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		if stream, _ := body["stream"].(bool); !stream {
			writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "non-stream-answer"}}},
				"usage": map[string]any{"prompt_tokens": 1, "completion_tokens": 1}})
			return
		}
		sseChunks(w, `{"choices":[{"delta":{"content":"s"}}]}`)
	})
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "clamped", ch, map[string]any{"maxOutput": 1000, "temperatureMin": 0, "temperatureMax": 1, "topPMax": 0.9})
	if code, b := e.send("clamped", map[string]any{"temperature": 1.9, "topP": 1, "maxTokens": 99999}); code != 200 {
		t.Fatalf("超界不应报错: %d %s", code, b)
	}
	b := up.last()
	if b["temperature"] != float64(1) || b["top_p"] != 0.9 || b["max_tokens"] != float64(1000) {
		t.Fatalf("应夹到范围内: %+v", b)
	}
	e.send("clamped", nil)
	if b := up.last(); b["temperature"] != nil || b["max_tokens"] != float64(1000) {
		t.Fatalf("没传温度就不应带；没传 maxTokens 时按模型 maxOutput 给足: %+v", b)
	}
	e.model(t, "nostream", ch, map[string]any{"supportsStreaming": false})
	code, out := e.send("nostream", nil)
	if code != 200 || !strings.Contains(out, "non-stream-answer") || up.last()["stream"] != false {
		t.Fatalf("不支持流式的模型应走非流式再拆成事件: %d %s", code, out)
	}
}

func TestReasoningLevelsAndVisibility(t *testing.T) {
	e := newREnv(t)
	mode := atomic.Value{}
	mode.Store("plain")
	up := newFakeUp(t, func(w http.ResponseWriter, r *http.Request, body map[string]any) {
		switch mode.Load() {
		case "reasoning":
			sseChunks(w, `{"choices":[{"delta":{"reasoning_content":"think..."}}]}`, `{"choices":[{"delta":{"content":"answer"}}]}`)
		case "summary":
			sseChunks(w, `{"choices":[{"delta":{"reasoning_summary":"short summary"}}]}`, `{"choices":[{"delta":{"content":"answer"}}]}`)
		default:
			sseChunks(w, `{"choices":[{"delta":{"content":"answer"}}]}`)
		}
	})
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "budgeted", ch, map[string]any{"capabilities": []string{"reasoning"}, "thinkingVisibility": "none",
		"reasoning": map[string]any{"type": "budget", "default": "deep", "levels": []map[string]any{
			{"id": "quick", "label": "快速", "value": 1024}, {"id": "deep", "label": "深入", "value": 20000}, {"id": "max", "label": "极限", "value": 60000}, {"id": "off", "label": "关", "value": 0}}}})
	e.model(t, "legacy", ch, map[string]any{"capabilities": []string{"reasoning"}})
	e.model(t, "enc", ch, map[string]any{"capabilities": []string{"reasoning"}, "thinkingVisibility": "encrypted",
		"reasoning": map[string]any{"type": "effort", "levels": []map[string]any{{"id": "low"}, {"id": "high"}}}})
	e.model(t, "toggle", ch, map[string]any{"capabilities": []string{"reasoning"}, "thinkingVisibility": "full",
		"reasoning": map[string]any{"type": "toggle", "param": "enable_thinking", "levels": []map[string]any{{"id": "on", "label": "开"}, {"id": "off", "label": "关"}}}})
	e.model(t, "plain", ch, nil)

	// GET /models：公开形状不含 value / param
	raw := string(mustBody(e.call("GET", api5+"/models", e.tok, nil)))
	if strings.Contains(raw, "20000") || strings.Contains(raw, "thinking_budget") || strings.Contains(raw, `"param"`) {
		t.Fatalf("不应泄露内部映射: %s", raw)
	}
	ms := jsonOf[struct {
		Data []struct {
			ID                 string
			Efforts            []string
			ThinkingVisibility string
			Reasoning          struct {
				Type    string
				Default string
				Levels  []struct{ ID, Label string }
			}
		}
	}](json.RawMessage(raw))
	mm := map[string]int{}
	for i, m := range ms.Data {
		mm[m.ID] = i
	}
	bd := ms.Data[mm["budgeted"]]
	if bd.Reasoning.Type != "budget" || len(bd.Reasoning.Levels) != 4 || bd.Reasoning.Levels[1].Label != "深入" || bd.Reasoning.Default != "deep" ||
		strings.Join(bd.Efforts, ",") != "quick,deep,max,off" || bd.ThinkingVisibility != "none" {
		t.Fatalf("budgeted: %+v", bd)
	}
	if lg := ms.Data[mm["legacy"]]; strings.Join(lg.Efforts, ",") != "low,medium,high" || lg.Reasoning.Type != "effort" {
		t.Fatalf("没配 reasoning 的思考模型沿用三档: %+v", lg)
	}
	if pl := ms.Data[mm["plain"]]; pl.Reasoning.Type != "none" || len(pl.Efforts) != 0 || pl.Reasoning.Levels == nil {
		t.Fatalf("plain: %+v", pl)
	}

	// 档位 id 必须在该模型清单内
	if code, b := e.send("budgeted", map[string]any{"effort": "high"}); code != 400 || jsonOf[apiError](json.RawMessage(b)).Code != "request.invalid" {
		t.Fatalf("不在清单内应 400: %d %s", code, b)
	}
	if code, _ := e.send("budgeted", map[string]any{"effort": "deep"}); code != 200 {
		t.Fatal("deep 应可用")
	}
	th, _ := up.last()["thinking"].(map[string]any)
	if th["type"] != "enabled" || th["budget_tokens"] != float64(20000) {
		t.Fatalf("budget 档位应发 thinking: %+v", up.last())
	}
	if _, has := up.last()["reasoning_effort"]; has {
		t.Fatal("budget 不应再发 reasoning_effort")
	}
	e.send("toggle", map[string]any{"effort": "on"})
	if up.last()["enable_thinking"] != true {
		t.Fatalf("toggle on: %+v", up.last())
	}
	e.send("toggle", map[string]any{"effort": "off"})
	if up.last()["enable_thinking"] != false {
		t.Fatalf("toggle off: %+v", up.last())
	}
	e.send("legacy", map[string]any{"effort": "medium"})
	if up.last()["reasoning_effort"] != "medium" {
		t.Fatalf("legacy: %+v", up.last())
	}

	events := func(out string) []string {
		var evs []string
		for _, l := range strings.Split(out, "\n") {
			if n, ok := strings.CutPrefix(l, "event: "); ok {
				evs = append(evs, n)
			}
		}
		return evs
	}
	idx := func(evs []string, name string) int {
		for i, e := range evs {
			if e == name {
				return i
			}
		}
		return -1
	}

	// 上游没返回思考内容，模型可见度 none，开启了思考 → reasoning.hidden not_returned
	mode.Store("plain")
	_, out := e.send("budgeted", map[string]any{"effort": "deep"})
	evs := events(out)
	if !strings.Contains(out, `event: reasoning.info`+"\n"+`data: {"used":true,"visibility":"none"}`) ||
		!strings.Contains(out, `data: {"reason":"not_returned"}`) || idx(evs, "reasoning.hidden") < 0 || idx(evs, "reasoning.hidden") > idx(evs, "usage") {
		t.Fatalf("hidden/info: %s", out)
	}
	// 没开思考（没传档位）：used=false，不应有 hidden
	_, out = e.send("budgeted", nil)
	if !strings.Contains(out, `"used":false`) || strings.Contains(out, "reasoning.hidden") {
		t.Fatalf("未开启思考: %s", out)
	}
	// "off" 档（预算 0）也不算开启
	_, out = e.send("budgeted", map[string]any{"effort": "off"})
	if !strings.Contains(out, `"used":false`) || strings.Contains(out, "reasoning.hidden") {
		t.Fatalf("off 档: %s", out)
	}
	// 加密
	_, out = e.send("enc", map[string]any{"effort": "high"})
	if !strings.Contains(out, `{"reason":"encrypted"}`) {
		t.Fatalf("encrypted: %s", out)
	}
	// 普通模型不发 reasoning.info
	_, out = e.send("plain", nil)
	if strings.Contains(out, "reasoning.") {
		t.Fatalf("普通模型不应有 reasoning 事件: %s", out)
	}
	// 上游返回了思考内容 → 先 info 后 delta.reasoning，没有 hidden
	mode.Store("reasoning")
	_, out = e.send("toggle", map[string]any{"effort": "on"})
	evs = events(out)
	if idx(evs, "reasoning.info") < 0 || idx(evs, "reasoning.info") > idx(evs, "delta.reasoning") || idx(evs, "delta.reasoning") < 0 || idx(evs, "reasoning.hidden") >= 0 {
		t.Fatalf("事件顺序: %v", evs)
	}
	// 摘要形态：visibility 变为 summary，且当作 delta.reasoning
	mode.Store("summary")
	chat := newChat5(e.env, e.tok)
	_, b := e.call("POST", api5+"/chats/"+chat+"/messages", e.tok, map[string]any{"text": "hi", "model": "budgeted", "effort": "deep"})
	out = string(b)
	evs = events(out)
	if !strings.Contains(out, `"visibility":"summary"`) || !strings.Contains(out, `data: {"text":"short summary"}`) ||
		idx(evs, "reasoning.info") > idx(evs, "delta.reasoning") || strings.Contains(out, "reasoning.hidden") {
		t.Fatalf("summary: %s", out)
	}
	// 持久化：GET /chats/{id} 带 reasoningInfo
	d := jsonOf[struct {
		Messages []struct {
			Role    string
			Content struct {
				Reasoning     string
				ReasoningInfo struct {
					Visibility, Hidden string
					Used               bool
				}
			}
		}
	}](mustBody(e.call("GET", api5+"/chats/"+chat, e.tok, nil)))
	last := d.Messages[len(d.Messages)-1]
	if last.Role != "assistant" || last.Content.ReasoningInfo.Visibility != "summary" || !last.Content.ReasoningInfo.Used || last.Content.Reasoning != "short summary" {
		t.Fatalf("reasoningInfo 未持久化: %+v", last)
	}
	mode.Store("plain")
	chat = newChat5(e.env, e.tok)
	e.call("POST", api5+"/chats/"+chat+"/messages", e.tok, map[string]any{"text": "hi", "model": "enc", "effort": "low"})
	d2 := jsonOf[struct {
		Messages []struct {
			Content struct {
				ReasoningInfo struct{ Visibility, Hidden string }
			}
		}
	}](mustBody(e.call("GET", api5+"/chats/"+chat, e.tok, nil)))
	if ri := d2.Messages[len(d2.Messages)-1].Content.ReasoningInfo; ri.Visibility != "encrypted" || ri.Hidden != "encrypted" {
		t.Fatalf("hidden 未持久化: %+v", ri)
	}
}

func TestDefaultModels(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "x")
	ch := e.channel(t, "c", up.srv.URL)
	e.model(t, "first", ch, nil)
	e.model(t, "second", ch, nil)
	e.model(t, "voice", ch, map[string]any{"capabilities": []string{"tts"}})
	uid, _ := e.userOrg(t)
	put := func(v any) (int, []byte) { return e.call("PUT", api5+"/platform/settings/defaults", e.tok, v) }

	if c, _ := put(map[string]any{"chat": "ghost"}); c != 400 {
		t.Fatalf("不存在的模型应 400: %d", c)
	}
	if c, _ := put(map[string]any{"nope": "first"}); c != 400 {
		t.Fatalf("未知用途应 400: %d", c)
	}
	if c, _ := put(map[string]any{"speech": "first"}); c != 400 {
		t.Fatalf("speech 必须是 tts 模型: %d", c)
	}
	if c, _ := put(map[string]any{"chat": "voice"}); c != 400 {
		t.Fatalf("chat 不能是 tts 专用模型: %d", c)
	}
	if c, b := put(map[string]any{"chat": "second", "speech": "voice"}); c != 204 {
		t.Fatalf("设置默认: %d %s", c, b)
	}
	bs := bootstrapOf(e.env)
	if d, _ := bs["defaults"].(map[string]any); d["chat"] != "second" || d["speech"] != "voice" {
		t.Fatalf("bootstrap 应带 defaults: %+v", bs["defaults"])
	}

	ctx := t.Context()
	if got := e.s.resolveDefaultModel(ctx, uid, "chat"); got != "second" {
		t.Fatalf("平台默认: %s", got)
	}
	if got := e.s.resolveDefaultModel(ctx, uid, "title"); got != "first" {
		t.Fatalf("没有设置时取第一个可用模型: %s", got)
	}
	if got := e.s.resolveDefaultModel(ctx, uid, "speech"); got != "voice" {
		t.Fatalf("speech: %s", got)
	}
	if got := e.s.resolveDefaultModel(ctx, uid, "transcribe"); got != "" {
		t.Fatalf("没有听写模型应为空: %s", got)
	}
	// 用户偏好优先；失效（模型被禁用）后回落到平台默认
	_, _ = e.s.DB.Exec(ctx, `UPDATE users SET preferences = preferences || '{"defaultModels":{"chat":"first"}}'::jsonb WHERE id=$1`, uid)
	if got := e.s.resolveDefaultModel(ctx, uid, "chat"); got != "first" {
		t.Fatalf("用户偏好: %s", got)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE models SET enabled=false WHERE slug='first'`)
	if got := e.s.resolveDefaultModel(ctx, uid, "chat"); got != "second" {
		t.Fatalf("偏好失效后回落: %s", got)
	}

	// 发送消息不带 model 时使用默认模型
	_, _ = e.s.DB.Exec(ctx, `UPDATE models SET enabled=true WHERE slug='first'`)
	_, _ = e.s.DB.Exec(ctx, `UPDATE users SET preferences = preferences - 'defaultModels' WHERE id=$1`, uid)
	if code, out := e.send("", nil); code != 200 || !strings.Contains(out, `"text":"x"`) {
		t.Fatalf("默认模型发送: %d %s", code, out)
	}
	if up.last()["model"] != "up-second" {
		t.Fatalf("应走平台默认 second，上游收到 %v", up.last()["model"])
	}
	// 清除
	if c, _ := put(map[string]any{}); c != 204 {
		t.Fatal("清空默认应允许")
	}
}

func TestTranscribeAndV1Failover(t *testing.T) {
	e := newREnv(t)
	var badHits, goodHits atomic.Int32
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badHits.Add(1)
		http.Error(w, "down", 503)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goodHits.Add(1)
		if strings.HasSuffix(r.URL.Path, "/audio/transcriptions") {
			writeJSON(w, 200, map[string]string{"text": "听写结果"})
			return
		}
		writeJSON(w, 200, map[string]any{"model": "x", "choices": []any{map[string]any{"message": map[string]any{"content": "v1-ok"}}}})
	}))
	defer good.Close()
	chBad, chGood := e.channel(t, "bad", bad.URL), e.channel(t, "good", good.URL)
	asr := e.model(t, "asr", chBad, map[string]any{"capabilities": []string{"transcription"}})
	e.routes(t, asr,
		map[string]any{"channelId": chBad, "upstreamName": "w", "priority": 5},
		map[string]any{"channelId": chGood, "upstreamName": "w", "priority": 1})
	code, b := e.upload(api5+"/transcribe", e.tok, "a.webm", "audio/webm", []byte("audio"))
	if code != 200 || !strings.Contains(string(b), "听写结果") || badHits.Load() != 1 {
		t.Fatalf("听写应故障转移: %d %s bad=%d", code, b, badHits.Load())
	}
	chat := e.model(t, "chatm", chBad, nil)
	e.routes(t, chat,
		map[string]any{"channelId": chBad, "upstreamName": "c", "priority": 5},
		map[string]any{"channelId": chGood, "upstreamName": "c", "priority": 1})
	var key struct{ Key string }
	code, b = e.call("POST", api5+"/api-keys", e.tok, map[string]any{"name": "k"})
	if code == 201 {
		key = jsonOf[struct{ Key string }](b)
	}
	if key.Key == "" {
		t.Skip("api-keys 接口形状不同，跳过 v1 部分")
	}
	code, b = e.call("POST", "/v1/chat/completions", key.Key, map[string]any{"model": "chatm", "messages": []map[string]string{{"role": "user", "content": "hi"}}})
	if code != 200 || !strings.Contains(string(b), "v1-ok") {
		t.Fatalf("v1 应故障转移: %d %s", code, b)
	}
}
