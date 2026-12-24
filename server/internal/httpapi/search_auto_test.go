package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

func TestNeedsFreshInfo(t *testing.T) {
	hit := []string{
		"今天北京天气怎么样", "帮我查一下特斯拉股价", "联网看看这个问题", "上网搜一下 Go 1.25 的新特性", "最新的 iPhone 是哪款",
		"现在美元兑人民币汇率多少", "昨晚比分", "GPT-6 发布了吗", "今日头条有什么", "热搜榜前十", "查查这家公司", "近期有什么大新闻",
		"latest React version", "what's the news today", "please search the web for cats", "look up the CEO of Acme", "price of bitcoin",
		"what is the current Node LTS", "who won right now", "实时路况", "搜索一下附近的咖啡店",
		"```go\nfmt.Println(1)\n```\n帮我查一下这个报错的最新解决办法",
	}
	for _, s := range hit {
		if !needsFreshInfo(s) {
			t.Errorf("应命中: %q", s)
		}
	}
	miss := []string{
		"", "   ", "你好", "hello there", "写一个快速排序", "帮我把这段话润色一下：今天天气很好", "翻译成英文：今天的新闻很多",
		"translate this: the latest news", "rewrite the following paragraph about today", "解方程 x^2-5x+6=0", "证明根号2是无理数",
		"```python\n# latest news today\nprint('search the web')\n```", "写一个二分搜索的函数", "1+1等于几", "讲个笑话",
		"重构下面的代码 现在最新", "`today()` 是什么意思",
	}
	for _, s := range miss {
		if needsFreshInfo(s) {
			t.Errorf("不应命中: %q", s)
		}
	}
	// 很长的无围栏代码 / 长文：只看开头 200 字
	long := strings.Repeat("x := 1\n", 400) + "最新 今天"
	if needsFreshInfo(long) {
		t.Error("超长文本只检查开头，不应命中结尾的关键词")
	}
	if !needsFreshInfo("联网查一下 " + strings.Repeat("x := 1\n", 400)) {
		t.Error("超长文本开头的关键词应命中")
	}
}

func TestSearchQueryFromAndClaims(t *testing.T) {
	for in, want := range map[string]string{
		"请联网查一下今天北京天气":  "今天北京天气",
		"帮我搜索：Go 1.25 新特性": "Go 1.25 新特性",
		"今天有什么新闻":       "今天有什么新闻",
		"查一下":           "查一下",
	} {
		if got := searchQueryFrom(in); got != want {
			t.Errorf("searchQueryFrom(%q)=%q 期望 %q", in, got, want)
		}
	}
	if n := len([]rune(searchQueryFrom(strings.Repeat("天", 500)))); n > 200 {
		t.Errorf("应截断到 200 字: %d", n)
	}
	for _, s := range []string{"我查了一下，结果如下", "我刚搜了一下", "根据搜索结果，", "据网络资料", "经查询，", "我搜索了相关资料", "I searched the web and found", "联网查询显示"} {
		if !claimsWebSearch(s) {
			t.Errorf("应判为声称联网: %q", s)
		}
	}
	for _, s := range []string{"你好", "我认为这样可以", "我们可以搜索算法", "查询语句如下 SELECT 1", "这是一个搜索框组件"} {
		if claimsWebSearch(s) {
			t.Errorf("不应判为声称联网: %q", s)
		}
	}
}

func searchCallCount(t *testing.T, e *env) (n int) {
	t.Helper()
	if err := e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM search_calls`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return
}

func TestPreSearch(t *testing.T) {
	e, _, tok := m5Setup(t)
	ask := func(body map[string]any) string {
		body["model"] = "demo"
		return e.streamChat(tok, newChat5(e, tok), body, nil)
	}
	preInSystem := func() bool { return strings.Contains(systemOf(e.last()), "服务端联网搜索结果") }

	// 搜索服务未配置：命中也不预搜索、不报错
	if s := ask(map[string]any{"text": "今天北京天气", "search": "auto"}); strings.Contains(s, "tool.call") || strings.Contains(s, "event: error") || preInSystem() {
		t.Fatalf("未配置搜索服务时应静默跳过:\n%s", s)
	}
	e.addSearch(t, tok)

	// auto + 命中：第一次模型调用前已含搜索结果，事件序列含 tool.call → tool.result → citation（auto:true）
	chat1 := newChat5(e, tok)
	s := e.streamChat(tok, chat1, map[string]any{"text": "请联网查一下今天北京天气", "search": "auto", "model": "demo"}, nil)
	if !preInSystem() || !strings.Contains(systemOf(e.last()), "https://example.com/cats") || !strings.Contains(systemOf(e.last()), "搜索词：今天北京天气") {
		t.Fatalf("auto 命中时系统提示应含搜索结果:\n%s", systemOf(e.last()))
	}
	i1, i2, i3 := strings.Index(s, "event: tool.call"), strings.Index(s, "event: tool.result"), strings.Index(s, "event: citation")
	i4 := strings.Index(s, "event: delta.text")
	if i1 < 0 || i2 < i1 || i3 < i2 || i4 < i3 || !strings.Contains(s, `"auto":true`) || !strings.Contains(s, `"query":"今天北京天气"`) || !strings.Contains(s, "找到 1 条结果") {
		t.Fatalf("事件序列不对:\n%s", s)
	}
	// 不再需要模型自己搜索：模型这一轮没有调用工具，请求只有这一次
	if strings.Count(s, "event: tool.call") != 1 {
		t.Fatalf("应只有预搜索这一次调用:\n%s", s)
	}
	// 持久化：步骤标记 auto，引用保存
	type savedMsg struct {
		Content struct {
			Citations []struct{ URL string }
			Steps     []struct {
				Name string
				Auto bool
			}
		}
	}
	var asst *savedMsg
	got := jsonOf[struct{ Messages []savedMsg }](mustBody(e.call("GET", api5+"/chats/"+chat1, tok, nil)))
	if len(got.Messages) == 2 {
		asst = &got.Messages[1]
	}
	if asst == nil || !asst.Content.Steps[0].Auto || asst.Content.Steps[0].Name != "web_search" || len(asst.Content.Citations) != 1 {
		t.Fatalf("预搜索应记入步骤并保存引用: %+v", asst)
	}
	if n := searchCallCount(t, e); n != 1 {
		t.Fatalf("预搜索应计入 search_calls: %d", n)
	}

	// auto + 未命中：不预搜索
	before := searchCallCount(t, e)
	if s := ask(map[string]any{"text": "写一个快速排序", "search": "auto"}); strings.Contains(s, "tool.call") || preInSystem() || searchCallCount(t, e) != before {
		t.Fatalf("auto 未命中不应预搜索:\n%s", s)
	}
	// on：始终预搜索
	if s := ask(map[string]any{"text": "写一个快速排序", "search": "on"}); !strings.Contains(s, `"auto":true`) || !preInSystem() {
		t.Fatalf("on 应始终预搜索:\n%s", s)
	}
	// off：不搜
	before = searchCallCount(t, e)
	if s := ask(map[string]any{"text": "今天北京天气 联网查一下", "search": "off"}); strings.Contains(s, "tool.call") || preInSystem() || searchCallCount(t, e) != before {
		t.Fatalf("off 不应搜索:\n%s", s)
	}
	// 研究模式不重复预搜索：搜索由研究流程自己做
	if ask(map[string]any{"text": "research 今天的新闻", "research": true}); preInSystem() {
		t.Fatal("研究模式不应预搜索")
	}
	// 旧参数 tools:["web_search"] 等同 on
	if ask(map[string]any{"text": "hi", "tools": []string{"web_search"}}); !preInSystem() {
		t.Fatal("tools:[web_search] 等同 on，应预搜索")
	}

	// 每次生成上限：预搜索计入 5 次，模型一直调用 web_search 时整次生成最多 5 次
	e.s.DB.Exec(context.Background(), `DELETE FROM search_calls`)
	ask(map[string]any{"text": "loop", "search": "on"})
	if n := searchCallCount(t, e); n != searchMaxPerGen {
		t.Fatalf("预搜索 + 模型调用合计应恰为每次生成上限 %d: %d", searchMaxPerGen, n)
	}
}

func TestPreSearchRegenerateUsesRepliedMessage(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.addSearch(t, tok)
	chat := newChat5(e, tok)
	userID := func(s string) string {
		m := regexp.MustCompile(`"userMessageId":"([0-9a-f-]{36})"`).FindStringSubmatch(s)
		if m == nil {
			t.Fatalf("没有 userMessageId:\n%s", s)
		}
		return m[1]
	}
	// 命中关键词的消息在 off 下发出（没搜），再按它重新生成并改为 auto：应按被回复的那条判断而预搜索
	u1 := userID(e.streamChat(tok, chat, map[string]any{"text": "今天的新闻有哪些", "model": "demo", "search": "off"}, nil))
	s := e.streamChat(tok, chat, map[string]any{"model": "demo", "search": "auto", "parentId": u1}, nil)
	if !strings.Contains(s, `"auto":true`) || !strings.Contains(systemOf(e.last()), "搜索词：今天的新闻有哪些") {
		t.Fatalf("重新生成应按被回复的用户消息预搜索:\n%s", s)
	}
	// 未命中的消息重新生成不预搜索
	u2 := userID(e.streamChat(tok, chat, map[string]any{"text": "讲个笑话", "model": "demo", "search": "off"}, nil))
	s = e.streamChat(tok, chat, map[string]any{"model": "demo", "search": "auto", "parentId": u2}, nil)
	if strings.Contains(s, "tool.call") {
		t.Fatalf("未命中的消息重新生成不应预搜索:\n%s", s)
	}
}

func TestPreSearchLimitsAndFailure(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.addSearch(t, tok)
	ask := func(body map[string]any) string {
		body["model"] = "demo"
		return e.streamChat(tok, newChat5(e, tok), body, nil)
	}
	pid := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "测试档", "isDefault": true, "limits": map[string]any{"maxSearchesPerDay": 1}}))).ID
	if pid == "" {
		t.Fatal("建套餐失败")
	}
	// 每日限额 1：第一次预搜索成功并计数；第二次超限，跳过预搜索但请求成功、不计数
	if s := ask(map[string]any{"text": "今天的新闻", "search": "on"}); !strings.Contains(s, `"auto":true`) {
		t.Fatalf("第一次应预搜索:\n%s", s)
	}
	s := ask(map[string]any{"text": "今天的新闻", "search": "on"})
	if strings.Contains(s, `"auto":true`) || strings.Contains(s, "event: error") || !strings.Contains(s, "event: message.end") {
		t.Fatalf("超限应跳过预搜索且请求成功:\n%s", s)
	}
	if strings.Contains(systemOf(e.last()), "服务端联网搜索结果") || !strings.Contains(systemOf(e.last()), searchOnGuide) {
		t.Fatalf("超限时应保留原有提示且无搜索结果:\n%s", systemOf(e.last()))
	}
	if n := searchCallCount(t, e); n != 1 {
		t.Fatalf("超限的预搜索不应计数: %d", n)
	}
	e.call("PATCH", api5+"/platform/plans/"+pid, tok, map[string]any{"limits": map[string]any{"maxSearchesPerDay": 0}})

	// 搜索服务出错：请求不失败，模型被告知联网搜索失败
	e.s.DB.Exec(context.Background(), `DELETE FROM search_providers`)
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Error(w, "boom", 500) }))
	t.Cleanup(bad.Close)
	if c, b := e.call("POST", api5+"/platform/search-providers", tok, map[string]any{"type": "tavily", "baseUrl": bad.URL, "keys": []string{"k"}}); c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	s = ask(map[string]any{"text": "今天的新闻", "search": "auto"})
	if strings.Contains(s, `"auto":true`) || strings.Contains(s, "event: error") || !strings.Contains(s, "event: message.end") {
		t.Fatalf("搜索失败不应影响请求:\n%s", s)
	}
	if !strings.Contains(systemOf(e.last()), "联网搜索失败") {
		t.Fatalf("应告知模型联网搜索失败:\n%s", systemOf(e.last()))
	}

	// 声称查过却没查，补搜也失败：末尾追加“未能联网核实”
	s = ask(map[string]any{"text": "claimit", "search": "auto"})
	if !strings.Contains(s, unverifiedNote) || strings.Contains(s, "补充：") || strings.Contains(s, "event: error") {
		t.Fatalf("补搜失败应追加未能联网核实:\n%s", s)
	}
}

func TestClaimedSearchSupplement(t *testing.T) {
	e, _, tok := m5Setup(t)
	e.addSearch(t, tok)
	ask := func(body map[string]any) string {
		body["model"] = "demo"
		return e.streamChat(tok, newChat5(e, tok), body, nil)
	}
	// auto 未命中预搜索，模型却说“我查了一下”：回答末尾追加服务端补搜的来源，并给出 tool.call / citation
	s := ask(map[string]any{"text": "claimit", "search": "auto"})
	for _, want := range []string{"我查了一下", "补充：我刚刚为你联网核实了", "[1] Cats", "event: tool.call", `"auto":true`, "event: citation", "example.com/cats"} {
		if !strings.Contains(s, want) {
			t.Fatalf("补搜缺少 %q:\n%s", want, s)
		}
	}
	if strings.Index(s, "补充：") < strings.Index(s, "我查了一下") || !strings.HasSuffix(strings.TrimSpace(s), "}") {
		t.Fatalf("补充应在原回答之后，流以 message.end 等事件收尾:\n%s", s)
	}
	// 已有 web_search 调用（预搜索）时不补搜
	s = ask(map[string]any{"text": "claimit", "search": "on"})
	if strings.Contains(s, "补充：") || strings.Count(s, "event: tool.call") != 1 {
		t.Fatalf("已预搜索不应再补搜:\n%s", s)
	}
	// off / 研究模式不补搜
	if s = ask(map[string]any{"text": "claimit", "search": "off"}); strings.Contains(s, "补充：") || strings.Contains(s, "tool.call") || strings.Contains(s, unverifiedNote) {
		t.Fatalf("off 不应补搜:\n%s", s)
	}
	// 补搜计入次数
	if n := searchCallCount(t, e); n != 2 {
		t.Fatalf("补搜与预搜索都应计数，期望 2: %d", n)
	}
}
