package httpapi

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// titleUp 拦截标题请求（system 消息为 titleSystemPrompt），按脚本回复，其余请求交给默认假上游。
type titleUp struct {
	mu    sync.Mutex
	reqs  []map[string]any
	reply func(n int, body map[string]any) (status int, chunks []string)
}

func (u *titleUp) handle(w http.ResponseWriter, _ *http.Request, body map[string]any) bool {
	ms, _ := body["messages"].([]any)
	if len(ms) == 0 || ms[0].(map[string]any)["content"] != titleSystemPrompt {
		return false
	}
	u.mu.Lock()
	u.reqs = append(u.reqs, body)
	n := len(u.reqs)
	u.mu.Unlock()
	status, chunks := u.reply(n, body)
	if status != 200 {
		http.Error(w, "boom", status)
		return true
	}
	w.Header().Set("Content-Type", "text/event-stream")
	for _, c := range chunks {
		fmt.Fprintf(w, "data: %s\n\n", c)
	}
	fmt.Fprint(w, "data: [DONE]\n\n")
	return true
}

func (u *titleUp) list() []map[string]any {
	u.mu.Lock()
	defer u.mu.Unlock()
	return append([]map[string]any(nil), u.reqs...)
}

func titleSetup(t *testing.T) (*env, string, string, *titleUp) {
	e, chID, tok := m5Setup(t)
	up := &titleUp{}
	e.mu.Lock()
	e.hook = up.handle
	e.mu.Unlock()
	return e, chID, tok, up
}

func setTitleDefault(t *testing.T, e *env, tok, slug string) {
	if c, b := e.call("PUT", api5+"/platform/settings/defaults", tok, map[string]any{"title": slug}); c >= 300 {
		t.Fatalf("设置标题默认模型: %d %s", c, b)
	}
}

func chatTitle(t *testing.T, e *env, chat string) string {
	var title string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT title FROM chats WHERE id=$1`, chat).Scan(&title); err != nil {
		t.Fatal(err)
	}
	return title
}

// 推理模型：第一次思考占满 max_tokens、正文为空（finish_reason=length）→ 加大预算重试一次，拿到标题。
func TestTitleReasoningModelRetries(t *testing.T) {
	e, _, tok, up := titleSetup(t)
	setTitleDefault(t, e, tok, "think") // think：reasoning 能力、没有关闭档（旧三档）
	up.reply = func(n int, _ map[string]any) (int, []string) {
		if n == 1 {
			return 200, []string{`{"choices":[{"delta":{"reasoning_content":"让我想想这段对话讲的是什么……"}}]}`, `{"choices":[{"delta":{},"finish_reason":"length"}]}`}
		}
		return 200, []string{`{"choices":[{"delta":{"reasoning_content":"嗯"}}]}`, `{"choices":[{"delta":{"content":"「发货延迟致歉」"}}]}`, `{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":30,"completion_tokens":9}}`}
	}
	chat := newChat5(e, tok)
	s := e.streamChat(tok, chat, map[string]any{"text": "帮我写一封发货延迟的致歉邮件", "model": "demo"}, nil)
	if !strings.Contains(s, `"title":"发货延迟致歉"`) {
		t.Fatalf("message.end 应带 AI 标题:\n%s", s)
	}
	if got := chatTitle(t, e, chat); got != "发货延迟致歉" {
		t.Fatalf("标题应为 AI 生成的: %q", got)
	}
	reqs := up.list()
	if len(reqs) != 2 {
		t.Fatalf("应重试一次，共 2 次请求: %d", len(reqs))
	}
	if reqs[0]["max_tokens"] != float64(2048) || reqs[1]["max_tokens"] != float64(4096) {
		t.Fatalf("推理模型的 max_tokens 应为 2048 → 4096: %v / %v", reqs[0]["max_tokens"], reqs[1]["max_tokens"])
	}
	if reqs[0]["reasoning_effort"] != "low" {
		t.Fatalf("关不掉思考时应取最低档: %v", reqs[0]["reasoning_effort"])
	}
	var n int
	_ = e.s.DB.QueryRow(t.Context(), `SELECT count(*) FROM usage_records WHERE model_slug='think'`).Scan(&n)
	if n != 1 {
		t.Fatalf("标题调用应记一条用量: %d", n)
	}
}

// 有“关闭”档的模型：标题请求显式关闭思考，max_tokens 只要 200。
func TestTitleDisablesThinking(t *testing.T) {
	e, chID, tok, up := titleSetup(t)
	c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "tog", "channelId": chID, "upstreamName": "up-tog"})
	if c != 201 {
		t.Fatalf("创建模型: %d %s", c, b)
	}
	id := jsonOf[struct{ ID string }](b).ID
	if c, b := e.call("PATCH", api5+"/platform/models/"+id, tok, map[string]any{"reasoning": map[string]any{"type": "toggle", "levels": []any{
		map[string]any{"id": "off", "label": "关"}, map[string]any{"id": "on", "label": "开"}}}}); c >= 300 {
		t.Fatalf("设置思考档位: %d %s", c, b)
	}
	setTitleDefault(t, e, tok, "tog")
	up.reply = func(int, map[string]any) (int, []string) {
		return 200, []string{`{"choices":[{"delta":{"content":"<think>x</think>周末出游计划"}}]}`}
	}
	chat := newChat5(e, tok)
	e.streamChat(tok, chat, map[string]any{"text": "周末去哪玩", "model": "demo"}, nil)
	if got := chatTitle(t, e, chat); got != "周末出游计划" {
		t.Fatalf("标题应剔除 <think> 内容: %q", got)
	}
	reqs := up.list()
	if len(reqs) != 1 || reqs[0]["enable_thinking"] != false || reqs[0]["max_tokens"] != float64(200) {
		t.Fatalf("应关闭思考且 max_tokens=200: %+v", reqs)
	}
}

// 没配置标题模型：不调用模型，用首句截取；上游失败：回退截取。
func TestTitleFallbacks(t *testing.T) {
	e, _, tok, up := titleSetup(t)
	up.reply = func(int, map[string]any) (int, []string) { return 500, nil }
	chat := newChat5(e, tok)
	e.streamChat(tok, chat, map[string]any{"text": "一句很普通的问题", "model": "demo"}, nil)
	if got := chatTitle(t, e, chat); got != "一句很普通的问题" || len(up.list()) != 0 {
		t.Fatalf("未配置时应截取且不调用模型: %q %d", got, len(up.list()))
	}
	setTitleDefault(t, e, tok, "demo")
	chat = newChat5(e, tok)
	e.streamChat(tok, chat, map[string]any{"text": "另一个问题", "model": "demo"}, nil)
	if got := chatTitle(t, e, chat); got != "另一个问题" {
		t.Fatalf("上游失败应回退截取: %q", got)
	}
	if n := len(up.list()); n != 2 {
		t.Fatalf("5xx 应重试一次: %d", n)
	}
	dm := jsonOf[map[string]map[string]any](mustBody(e.call("GET", api5+"/me/default-models", tok, nil)))
	if dm["title"]["source"] != "platform" || dm["title"]["aiTitle"] != true {
		t.Fatalf("/me/default-models 的 title 应带 source 与 aiTitle: %+v", dm["title"])
	}
}

// 没配置标题模型但打开了 TitleFollowChatModel：用对话模型起标题，记用量但不扣费；只发图片 / 附件时用回复内容起标题。
func TestTitleFollowsChatModel(t *testing.T) {
	e, _, tok, up := titleSetup(t)
	e.s.TitleFollowChatModel = true
	up.reply = func(int, map[string]any) (int, []string) {
		return 200, []string{`{"choices":[{"delta":{"content":"周末出游计划"}}],"usage":{"prompt_tokens":30,"completion_tokens":9}}`}
	}
	chat := newChat5(e, tok)
	e.streamChat(tok, chat, map[string]any{"text": "周末去哪里玩比较好", "model": "demo"}, nil)
	if got := chatTitle(t, e, chat); got != "周末出游计划" {
		t.Fatalf("应由对话模型起标题: %q", got)
	}
	if n := len(up.list()); n != 1 {
		t.Fatalf("应只请求一次标题: %d", n)
	}
	var cost int64
	if err := e.s.DB.QueryRow(t.Context(), `SELECT COALESCE(sum(cost_micro),0) FROM usage_records WHERE chat_id=$1 AND scene='title_summary'`, chat).Scan(&cost); err != nil {
		t.Fatal(err)
	}
	if cost != 0 {
		t.Fatalf("自动起标题不应扣费: %d", cost)
	}
}

func TestTitleDiagnostics(t *testing.T) {
	e, _, tok, up := titleSetup(t)
	// 未配置：configured=false，仍用回退模型试跑
	up.reply = func(int, map[string]any) (int, []string) {
		return 200, []string{`{"choices":[{"delta":{"content":"发货致歉"}}]}`}
	}
	c, b := e.call("POST", api5+"/platform/diagnostics/title", tok, nil)
	r := jsonOf[map[string]any](b)
	if c != 200 || r["configured"] != false || r["ok"] != true || r["title"] != "发货致歉" || r["channelName"] != "t" || r["note"] == nil {
		t.Fatalf("未配置时的诊断: %d %s", c, b)
	}
	// 指定模型 + 上游 400：返回具体原因，不重试
	up.reply = func(int, map[string]any) (int, []string) { return 400, nil }
	n0 := len(up.list())
	c, b = e.call("POST", api5+"/platform/diagnostics/title", tok, map[string]any{"model": "think"})
	r = jsonOf[map[string]any](b)
	if c != 200 || r["ok"] != false || !strings.Contains(fmt.Sprint(r["reason"]), "400") || r["model"] != "think" || r["source"] != "request" {
		t.Fatalf("失败的诊断应给出原因: %d %s", c, b)
	}
	if len(up.list())-n0 != 1 {
		t.Fatalf("4xx 不应重试: %d", len(up.list())-n0)
	}
	// 不存在的模型
	c, b = e.call("POST", api5+"/platform/diagnostics/title", tok, map[string]any{"model": "nope"})
	if r = jsonOf[map[string]any](b); c != 200 || r["ok"] != false || r["reason"] == "" {
		t.Fatalf("不可用模型的诊断: %d %s", c, b)
	}
}

func TestCleanTitleAndReasoningPick(t *testing.T) {
	for in, want := range map[string]string{"标题：周末计划。": "周末计划", "<think>abc": "", "<think>a</think>\n**旅行**": "旅行", "  “Go 入门”\n解释": "Go 入门"} {
		if got := cleanTitle(in); got != want {
			t.Errorf("cleanTitle(%q)=%q 期望 %q", in, got, want)
		}
	}
	budget := &modelInfo{ReasoningRaw: []byte(`{"type":"budget","param":"thinking_budget","levels":[{"id":"deep","value":8192}]}`)}
	if p, thinking := titleReasoning(budget); thinking || p == nil || p.Param != "extra_body_merge" {
		t.Fatalf("预算型应发 thinking.disabled: %+v %v", p, thinking)
	}
	plain := &modelInfo{}
	if p, thinking := titleReasoning(plain); p != nil || thinking {
		t.Fatal("非思考模型不带思考参数")
	}
	ds := &modelInfo{ReasoningRaw: []byte(`{"type":"effort","param":"reasoning_effort","levels":[{"id":"none","value":"none"},{"id":"high"}]}`)}
	if p, thinking := titleReasoning(ds); thinking || p == nil || p.Value != "none" {
		t.Fatalf("effort none 档应作为关闭: %+v", p)
	}
}
