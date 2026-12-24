package httpapi

import (
	"context"
	"strings"
	"testing"
)

func TestSearchModes(t *testing.T) {
	e, _, tok := m5Setup(t)
	ask := func(body map[string]any) string {
		body["model"] = "demo"
		return e.streamChat(tok, newChat5(e, tok), body, nil)
	}
	has := func() bool { return contains(toolNames(e.last()), "web_search") }
	put := func(body map[string]any) (int, []byte) { return e.call("PUT", api5+"/me/preferences", tok, body) }

	// 未配置搜索服务：三态都不注册，也不报错
	for _, m := range []string{"auto", "on", "off"} {
		ask(map[string]any{"text": "please search cats", "search": m})
		if has() {
			t.Fatalf("未配置搜索服务时 search=%s 不应注册 web_search", m)
		}
	}
	e.addSearch(t, tok)

	// off：不注册
	ask(map[string]any{"text": "please search cats", "search": "off"})
	if has() || strings.Contains(systemOf(e.last()), "web_search") {
		t.Fatalf("off 不应注册 web_search 或带搜索提示: %v", toolNames(e.last()))
	}
	// on：注册，并要求先搜索
	s := ask(map[string]any{"text": "please search cats", "search": "on"})
	if !has() || !strings.Contains(systemOf(e.last()), searchOnGuide) || strings.Contains(systemOf(e.last()), searchAutoGuide) {
		t.Fatalf("on 应注册并带先搜索提示: %v\n%s", toolNames(e.last()), systemOf(e.last()))
	}
	for _, want := range []string{"event: tool.call", `"name":"web_search"`, "event: tool.result", "找到 1 条结果", "event: citation", "example.com/cats"} {
		if !strings.Contains(s, want) {
			t.Fatalf("on 的流缺少 %q:\n%s", want, s)
		}
	}
	// auto：注册，带自行判断的指引；模型不想搜索时没有 tool.call
	s = ask(map[string]any{"text": "hello there", "search": "auto"})
	if !has() || !strings.Contains(systemOf(e.last()), searchAutoGuide) || strings.Contains(systemOf(e.last()), searchOnGuide) {
		t.Fatalf("auto 应注册并带判断指引: %v\n%s", toolNames(e.last()), systemOf(e.last()))
	}
	if strings.Contains(s, "tool.call") {
		t.Fatalf("auto 下模型未调用时不应出现 tool.call:\n%s", s)
	}
	s = ask(map[string]any{"text": "please search cats", "search": "auto"})
	if !strings.Contains(s, "event: tool.call") || !strings.Contains(s, "event: citation") {
		t.Fatalf("auto 下模型调用搜索应有 tool.call 与 citation:\n%s", s)
	}
	// 非法值
	if c, b := e.call("POST", api5+"/chats/"+newChat5(e, tok)+"/messages", tok, map[string]any{"text": "hi", "model": "demo", "search": "maybe"}); c != 400 || jsonOf[apiError](b).Code != "request.invalid" {
		t.Fatalf("非法 search 应 400: %d %s", c, b)
	}

	// 旧参数：tools:["web_search"] 等同 on，且优先于偏好
	put(map[string]any{"searchMode": "off"})
	ask(map[string]any{"text": "hi", "tools": []string{"web_search"}})
	if !has() || !strings.Contains(systemOf(e.last()), searchOnGuide) {
		t.Fatalf("旧参数应等同 on: %v", toolNames(e.last()))
	}
	// 都没有时用偏好
	ask(map[string]any{"text": "hi"})
	if has() {
		t.Fatal("偏好 off 且没有请求参数时不应注册")
	}
	put(map[string]any{"searchMode": "on"})
	ask(map[string]any{"text": "hi"})
	if !has() || !strings.Contains(systemOf(e.last()), searchOnGuide) {
		t.Fatal("偏好 on 应注册并带先搜索提示")
	}
	// 请求里的 search 覆盖偏好，不改偏好
	ask(map[string]any{"text": "hi", "search": "off"})
	if has() {
		t.Fatal("search=off 应覆盖偏好 on")
	}
	if got := mePrefsOf(t, e, tok)["searchMode"]; got != "on" {
		t.Fatalf("请求覆盖不应改偏好: %v", got)
	}
	// 清除偏好 → 默认 auto
	if c, _ := put(map[string]any{"searchMode": ""}); c != 204 {
		t.Fatalf("清除偏好: %d", c)
	}
	ask(map[string]any{"text": "hi"})
	if !has() || !strings.Contains(systemOf(e.last()), searchAutoGuide) {
		t.Fatal("默认应为 auto")
	}
	// 任何对话都带当前日期；search=off 时不带“无法联网”提示
	ask(map[string]any{"text": "hi", "search": "off"})
	if !strings.Contains(systemOf(e.last()), "当前日期：") || strings.Contains(systemOf(e.last()), searchUnavailableGuide) {
		t.Fatal("应注入当前日期，且 off 时不带无法联网提示")
	}
	// 研究模式不受影响：不带三态提示
	ask(map[string]any{"text": "research cats", "research": true, "search": "off"})
	if !has() || strings.Contains(systemOf(e.last()), searchAutoGuide) || strings.Contains(systemOf(e.last()), searchOnGuide) {
		t.Fatalf("研究模式应照旧注册且不带三态提示: %v", toolNames(e.last()))
	}
}

func mePrefsOf(t *testing.T, e *env, tok string) map[string]any {
	t.Helper()
	me := jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tok, nil)))
	return me.Preferences
}

func TestSearchModePreference(t *testing.T) {
	e, _, tok := m5Setup(t)
	if got := mePrefsOf(t, e, tok)["searchMode"]; got != "auto" {
		t.Fatalf("默认应为 auto: %v", got)
	}
	for _, bad := range []string{"always", "ON", "true", " auto"} {
		if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"searchMode": bad}); c != 400 || jsonOf[apiError](b).Code != "request.invalid" {
			t.Fatalf("%q 应 400: %d %s", bad, c, b)
		}
	}
	for _, ok := range []string{"on", "off", "auto"} {
		if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"searchMode": ok}); c != 204 {
			t.Fatalf("%s: %d %s", ok, c, b)
		}
		if got := mePrefsOf(t, e, tok)["searchMode"]; got != ok {
			t.Fatalf("保存后读取 %v != %s", got, ok)
		}
	}
	// 库里的非法值不会破坏 /me，回落 auto
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE users SET preferences = preferences || '{"searchMode":"zzz"}'::jsonb`); err != nil {
		t.Fatal(err)
	}
	if got := mePrefsOf(t, e, tok)["searchMode"]; got != "auto" {
		t.Fatalf("库里的非法值应回落 auto: %v", got)
	}
}

func TestSearchPlanGateAndLimits(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.addSearch(t, tok)
	ask := func(body map[string]any) string {
		body["model"] = "demo"
		return e.streamChat(tok, newChat5(e, tok), body, nil)
	}
	has := func() bool { return contains(toolNames(e.last()), "web_search") }

	// 套餐关闭联网搜索：auto / on 一律静默不注册
	pid := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "测试档", "isDefault": true, "features": map[string]any{"webSearch": false}}))).ID
	for _, m := range []string{"auto", "on"} {
		if s := ask(map[string]any{"text": "please search cats", "search": m}); has() || strings.Contains(s, "event: error") {
			t.Fatalf("套餐关闭时 %s 应静默降级: %v\n%s", m, toolNames(e.last()), s)
		}
	}
	patch := func(body map[string]any) {
		if c, b := e.call("PATCH", api5+"/platform/plans/"+pid, tok, body); c != 200 {
			t.Fatalf("patch %d %s", c, b)
		}
	}
	patch(map[string]any{"features": map[string]any{"webSearch": true}})
	ask(map[string]any{"text": "hi", "search": "auto"})
	if !has() {
		t.Fatal("套餐开启后应注册")
	}
	// 非法限额
	if c, b := e.call("PATCH", api5+"/platform/plans/"+pid, tok, map[string]any{"limits": map[string]any{"maxSearchesPerDay": -1}}); c != 400 || jsonOf[apiError](b).Code != "plan.invalid" {
		t.Fatalf("负数限额应 400: %d %s", c, b)
	}

	// 每日限额 2：第 3 次起工具返回中文提示，请求本身成功
	patch(map[string]any{"limits": map[string]any{"maxSearchesPerDay": 2}})
	plan := func() (int, int) {
		r := jsonOf[struct {
			Usage  struct{ SearchesToday int }
			Limits map[string]int
		}](mustBody(e.call("GET", api5+"/me/plan", tok, nil)))
		return r.Usage.SearchesToday, r.Limits["maxSearchesPerDay"]
	}
	for i := 0; i < 2; i++ {
		if s := ask(map[string]any{"text": "please search cats", "search": "on"}); !strings.Contains(s, "找到 1 条结果") {
			t.Fatalf("第 %d 次应成功:\n%s", i+1, s)
		}
	}
	if used, l := plan(); used != 2 || l != 2 {
		t.Fatalf("/me/plan 应返回今日 2 次、上限 2: %d %d", used, l)
	}
	s := ask(map[string]any{"text": "please search cats", "search": "on"})
	if !strings.Contains(s, "今天的联网搜索次数已用完") || strings.Contains(s, "event: error") || !strings.Contains(s, "根据结果") {
		t.Fatalf("超限应在工具结果里提示且请求不失败:\n%s", s)
	}
	if strings.Contains(s, "event: citation") {
		t.Fatalf("超限时不应产生引用:\n%s", s)
	}
	if used, _ := plan(); used != 2 {
		t.Fatalf("被挡下的调用不应计数: %d", used)
	}
	// 0 = 不限
	patch(map[string]any{"limits": map[string]any{"maxSearchesPerDay": 0}})
	if s := ask(map[string]any{"text": "please search cats", "search": "on"}); !strings.Contains(s, "找到 1 条结果") {
		t.Fatalf("不限时应成功:\n%s", s)
	}
}

func TestSearchPerGenerationCap(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.addSearch(t, tok)
	// 单元：达到单次上限后工具直接返回提示，不计数、不请求搜索服务
	env := &toolEnv{s: e.s, userID: "00000000-0000-0000-0000-000000000000", searchGenMax: searchMaxPerGen, searches: searchMaxPerGen}
	out, err := webSearchTool.run(context.Background(), env, []byte(`{"query":"x"}`))
	if err != nil || !strings.Contains(out, "达到上限") || !env.searchDenied || len(env.citations) != 0 {
		t.Fatalf("超过单次上限: %q %v", out, err)
	}
	// 端到端：模型一直搜索，最多 5 次（工具轮数 6，最后一轮不给工具）；全部落在计数里
	e.streamChat(tok, newChat5(e, tok), map[string]any{"text": "loop", "model": "demo", "search": "on"}, nil)
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM search_calls`).Scan(&n)
	if n != searchMaxPerGen {
		t.Fatalf("单次生成应恰好搜索 %d 次，得到 %d", searchMaxPerGen, n)
	}
}
