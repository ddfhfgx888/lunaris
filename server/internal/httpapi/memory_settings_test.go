package httpapi

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func upstreamTools(e *env) []string {
	var out []string
	ts, _ := e.last()["tools"].([]any)
	for _, t := range ts {
		if f, _ := t.(map[string]any)["function"].(map[string]any); f != nil {
			out = append(out, f["name"].(string))
		}
	}
	return out
}

func hasName(list []string, n string) bool {
	for _, x := range list {
		if x == n {
			return true
		}
	}
	return false
}

func TestSensitiveRules(t *testing.T) {
	bad := []string{"我有糖尿病史", "我是基督徒", "我的政治倾向偏左", "我的性取向是同性恋", "我的银行卡号是 6222021234567890123", "身份证 110101199001011234", "我的密码是 abc123", "api key sk-abcdefghijklmnop"}
	for _, s := range bad {
		if sensitiveLabel(s) == "" {
			t.Errorf("应判为敏感: %s", s)
		}
	}
	for _, s := range []string{"喜欢喝茶", "用 Go 写后端", "住在上海", "每天早上跑步 5 公里"} {
		if l := sensitiveLabel(s); l != "" {
			t.Errorf("不应判为敏感: %s (%s)", s, l)
		}
	}
}

func TestMemorySettingsAndTools(t *testing.T) {
	e, _, tok := m5Setup(t)
	other := extUser(t, e, tok, "b@x.com")
	prefs := func(tk string) map[string]any {
		return jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tk, nil))).Preferences
	}
	p := prefs(tok)
	if p["searchHistory"] != true || p["generateFromChats"] != true || p["includeSensitive"] != false {
		t.Fatalf("默认值: %+v", p)
	}
	if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"searchHistory": "yes"}); c != 400 {
		t.Fatalf("非布尔应 400: %d %s", c, b)
	}

	send := func(tk, chat, text string) {
		e.streamChat(tk, chat, map[string]any{"text": text, "model": "demo"}, nil)
	}
	// 默认：两个工具都有
	chat0 := newChat5(e, tok)
	send(tok, chat0, "我们聊聊水獭")
	if tl := upstreamTools(e); !hasName(tl, "memory_save") || !hasName(tl, "search_past_chats") {
		t.Fatalf("默认工具: %v", tl)
	}
	// 临时对话不检索历史、不保存记忆
	tmp := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{"isTemporary": true}))).ID
	send(tok, tmp, "临时聊聊")
	if tl := upstreamTools(e); hasName(tl, "memory_save") || hasName(tl, "search_past_chats") {
		t.Fatalf("临时对话工具: %v", tl)
	}

	// 关闭从对话生成记忆：memory_save 不注册；工具若被直接执行也拒绝
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"generateFromChats": false})
	chat1 := newChat5(e, tok)
	send(tok, chat1, "please remember tea")
	if tl := upstreamTools(e); hasName(tl, "memory_save") || !hasName(tl, "search_past_chats") {
		t.Fatalf("关闭生成后: %v", tl)
	}
	env := &toolEnv{s: e.s, userID: jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID}
	if res, err := memorySaveTool.run(context.Background(), env, json.RawMessage(`{"content":"喜欢喝茶"}`)); err != nil || !strings.Contains(res, "未保存") {
		t.Fatalf("关闭后执行应拒绝: %q %v", res, err)
	}
	// 关闭搜索历史
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"searchHistory": false, "generateFromChats": true})
	send(tok, newChat5(e, tok), "hi")
	if tl := upstreamTools(e); !hasName(tl, "memory_save") || hasName(tl, "search_past_chats") {
		t.Fatalf("关闭搜索后: %v", tl)
	}
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"searchHistory": true})

	// 敏感过滤
	memCount := func(tk string) int {
		return len(jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/memories", tk, nil))).Data)
	}
	res, err := memorySaveTool.run(context.Background(), env, json.RawMessage(`{"content":"用户有糖尿病史"}`))
	if err != nil || !strings.Contains(res, "敏感") || memCount(tok) != 0 {
		t.Fatalf("敏感应被拒绝: %q %v", res, err)
	}
	// 保存成功时返回新记忆的真实 ID，并验证对应内容确实落库。
	assertSaved := func(content, result string, err error, wantCount int) {
		t.Helper()
		if err != nil || memCount(tok) != wantCount {
			t.Fatalf("保存记忆失败: %q %v", result, err)
		}
		var id string
		if err := e.s.DB.QueryRow(context.Background(), "SELECT id::text FROM memories WHERE user_id=$1 AND content=$2", env.userID, content).Scan(&id); err != nil || id == "" {
			t.Fatalf("找不到保存的记忆: %q %v", content, err)
		}
		if result != "已保存。[memory_id="+id+"]" {
			t.Fatalf("保存结果的记忆 ID 不匹配: %q, want %s", result, id)
		}
	}
	res, err = memorySaveTool.run(context.Background(), env, json.RawMessage(`{"content":"用户喜欢喝茶"}`))
	assertSaved("用户喜欢喝茶", res, err, 1)
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"includeSensitive": true})
	res, err = memorySaveTool.run(context.Background(), env, json.RawMessage(`{"content":"用户有糖尿病史"}`))
	assertSaved("用户有糖尿病史", res, err, 2)

	// search_past_chats：只搜自己、非临时、排除当前对话，带 chatId
	chatA := newChat5(e, tok)
	send(tok, chatA, "水獭的栖息地在哪里")
	oc := newChat5(e, other)
	send(other, oc, "水獭的秘密")
	run := func(cur, q string) string {
		env.chatID, env.orgID = cur, jsonOf[struct{ OrgID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).OrgID
		r, err := searchPastChatsTool.run(context.Background(), env, json.RawMessage(`{"query":"`+q+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	got := run(chat1, "水獭")
	if !strings.Contains(got, chatA) || !strings.Contains(got, chat0) || strings.Contains(got, "秘密") || strings.Contains(got, tmp) {
		t.Fatalf("检索结果: %s", got)
	}
	if got = run(chatA, "水獭"); strings.Contains(got, chatA) {
		t.Fatalf("应排除当前对话: %s", got)
	}
	if got = run(chat1, "不存在的词语xyz"); !strings.Contains(got, "没有找到") {
		t.Fatalf("无结果: %s", got)
	}
	if got = run(chat1, "100%"); !strings.Contains(got, "没有找到") { // % 不是通配符
		t.Fatalf("通配符应转义: %s", got)
	}
	// 最多 5 条
	for i := 0; i < 7; i++ {
		send(tok, newChat5(e, tok), "斑马线问题")
	}
	if got = run(chat1, "斑马线"); strings.Count(got, "chatId=") != 5 {
		t.Fatalf("应最多 5 条: %s", got)
	}
}

func TestExtMemoryImportExport(t *testing.T) {
	e, _, tok := m5Setup(t)
	other := extUser(t, e, tok, "b@x.com")
	e.call("POST", api5+"/memories", other, map[string]any{"content": "别人的记忆"})
	e.call("POST", api5+"/memories", tok, map[string]any{"content": "喜欢喝茶"})

	type res struct{ Imported, Skipped int }
	imp := func(body map[string]any) (int, res) {
		c, b := e.call("POST", api5+"/memories/import", tok, body)
		return c, jsonOf[res](b)
	}
	c, r := imp(map[string]any{"text": "- 喜欢喝茶\n- 住在上海\n\n2. 用 Go 写后端\n我有糖尿病史\n住在上海\n" + strings.Repeat("长", 800)})
	if c != 200 || r.Imported != 3 || r.Skipped != 3 {
		t.Fatalf("导入文本: %d %+v", c, r)
	}
	list := jsonOf[struct{ Data []struct{ Content string } }](mustBody(e.call("GET", api5+"/memories", tok, nil))).Data
	var long int
	for _, m := range list {
		if len([]rune(m.Content)) > 501 {
			t.Fatalf("应截断到 500: %d", len([]rune(m.Content)))
		}
		if strings.HasPrefix(m.Content, "长") {
			long++
		}
	}
	if len(list) != 4 || long != 1 {
		t.Fatalf("列表: %+v", list)
	}
	if c, r = imp(map[string]any{"items": []string{"养了一只猫", "养了一只猫", "  ", "我的密码是 123"}}); c != 200 || r.Imported != 1 || r.Skipped != 2 {
		t.Fatalf("导入条目: %d %+v", c, r)
	}
	// 允许敏感后可导入
	e.call("PUT", api5+"/me/preferences", tok, map[string]any{"includeSensitive": true})
	if _, r = imp(map[string]any{"items": []string{"我有糖尿病史"}}); r.Imported != 1 {
		t.Fatalf("允许敏感: %+v", r)
	}
	if c, _ := e.call("POST", api5+"/memories/import", tok, map[string]any{}); c != 400 {
		t.Fatalf("空请求应 400: %d", c)
	}
	// 上限 200
	var items []string
	for i := 0; i < 250; i++ {
		items = append(items, "第"+strings.Repeat("a", i%7)+string(rune('A'+i%26))+strings.Repeat("b", i/26)+"条")
	}
	if c, r = imp(map[string]any{"items": items}); c != 200 || r.Imported+r.Skipped != 250 {
		t.Fatalf("批量: %d %+v", c, r)
	}
	if n := len(jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/memories", tok, nil))).Data); n != 200 {
		t.Fatalf("总数应封顶 200，得到 %d", n)
	}
	// 别人的记忆不受影响
	if n := len(jsonOf[struct{ Data []any }](mustBody(e.call("GET", api5+"/memories", other, nil))).Data); n != 1 {
		t.Fatalf("别人的记忆: %d", n)
	}

	// 导出
	code, b := e.call("GET", api5+"/memories/export", tok, nil)
	if code != 200 {
		t.Fatalf("导出: %d", code)
	}
	files := zipFiles(t, b)
	var arr []map[string]any
	if err := json.Unmarshal([]byte(files["memories.json"]), &arr); err != nil || len(arr) != 200 {
		t.Fatalf("memories.json: %v %d", err, len(arr))
	}
	if !strings.Contains(files["memories.md"], "- 喜欢喝茶") || strings.Contains(files["memories.md"], "别人的记忆") || strings.Contains(files["memories.json"], "别人的记忆") {
		t.Fatalf("memories.md: %.200s", files["memories.md"])
	}
	if c, _ := e.call("GET", api5+"/memories/export", "", nil); c != 401 {
		t.Fatal("未登录应 401")
	}
}

func TestExtDefaultModels(t *testing.T) {
	e, chID, tok := m5Setup(t)
	other := extUser(t, e, tok, "b@x.com")
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper", "channelId": chID, "upstreamName": "w", "capabilities": []string{"transcription"}})
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "voice", "channelId": chID, "upstreamName": "v", "capabilities": []string{"tts"}})
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "off", "channelId": chID, "upstreamName": "o"})
	chs := jsonOf[struct {
		Data []struct{ Models []struct{ ID, Slug string } }
	}](mustBody(e.call("GET", api5+"/platform/channels", tok, nil)))
	for _, m := range chs.Data[0].Models {
		if m.Slug == "off" {
			e.call("PATCH", api5+"/platform/models/"+m.ID, tok, map[string]any{"enabled": false})
		}
	}
	type pick struct{ Model, Source string }
	type dm map[string]pick
	get := func(tk string) dm {
		c, b := e.call("GET", api5+"/me/default-models", tk, nil)
		if c != 200 {
			t.Fatalf("default-models: %d %s", c, b)
		}
		return jsonOf[dm](b)
	}
	d := get(tok)
	if len(d) != 9 || d["chat"].Source != "fallback" || d["chat"].Model != "demo" || d["transcribe"].Model != "whisper" || d["speech"].Model != "voice" || d["speech"].Source != "fallback" {
		t.Fatalf("初始: %+v", d)
	}
	put := func(tk string, m map[string]string) (int, []byte) {
		return e.call("PUT", api5+"/me/preferences", tk, map[string]any{"defaultModels": m})
	}
	bads := []map[string]string{
		{"chat": "nope"}, {"chat": "off"}, {"chat": "whisper"}, {"title": "voice"}, {"summary": "whisper"}, {"research": "voice"},
		{"transcribe": "demo"}, {"transcribe": "voice"}, {"speech": "demo"}, {"speech": "whisper"}, {"weird": "demo"},
	}
	for _, bad := range bads {
		if c, b := put(tok, bad); c != 400 {
			t.Fatalf("%v 应 400: %d %s", bad, c, b)
		}
	}
	// 一项不合法，整个请求都不生效
	if c, _ := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"memory": false, "defaultModels": map[string]string{"chat": "nope"}}); c != 400 {
		t.Fatal("应 400")
	}
	if p := jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tok, nil))).Preferences; p["memory"] != true || p["defaultModels"] != nil {
		t.Fatalf("不应部分生效: %+v", p)
	}

	if c, b := put(tok, map[string]string{"chat": "think", "transcribe": "whisper", "speech": "voice"}); c != 204 {
		t.Fatalf("保存: %d %s", c, b)
	}
	d = get(tok)
	if d["chat"] != (pick{"think", "user"}) || d["transcribe"].Source != "user" || d["title"].Source != "fallback" {
		t.Fatalf("用户设置后: %+v", d)
	}
	p := jsonOf[struct{ Preferences map[string]any }](mustBody(e.call("GET", api5+"/me", tok, nil))).Preferences
	if dmv, _ := p["defaultModels"].(map[string]any); dmv["chat"] != "think" || dmv["speech"] != "voice" {
		t.Fatalf("GET /me: %+v", p["defaultModels"])
	}
	// 别人不受影响
	if o := get(other); o["chat"].Source != "fallback" {
		t.Fatalf("别人: %+v", o)
	}

	// 平台默认：用户没设置的项取平台值；平台值无效则回退
	set := func(v string) {
		if _, err := e.s.DB.Exec(context.Background(), `INSERT INTO settings (key,value) VALUES ('defaults',$1::jsonb) ON CONFLICT (key) DO UPDATE SET value=$1::jsonb`, v); err != nil {
			t.Fatal(err)
		}
	}
	set(`{"title":"think","chat":"demo","summary":"whisper"}`)
	d = get(tok)
	if d["chat"].Source != "user" || d["title"] != (pick{"think", "platform"}) || d["summary"].Source != "fallback" {
		t.Fatalf("平台默认: %+v", d)
	}
	// 回顾使用“摘要”默认：设为 think 后应走 think
	e.call("POST", api5+"/chats", tok, nil)
	ch := newChat5(e, tok)
	e.streamChat(tok, ch, map[string]any{"text": "写个总结", "model": "demo"}, nil)
	if c, b := put(tok, map[string]string{"summary": "think"}); c != 204 {
		t.Fatalf("%d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/me/reflect", tok, map[string]any{"period": "week"}); c != 201 || jsonOf[struct{ Model string }](b).Model != "think" {
		t.Fatalf("回顾应使用摘要默认模型: %d %s", c, b)
	}
	// 清除（空串）
	put(tok, map[string]string{"chat": "", "summary": ""})
	d = get(tok)
	if d["chat"] != (pick{"demo", "platform"}) || d["summary"].Source != "fallback" || d["transcribe"].Source != "user" {
		t.Fatalf("清除后: %+v", d)
	}
	// 模型被禁用后用户设置失效，回退
	for _, m := range chs.Data[0].Models {
		if m.Slug == "whisper" {
			e.call("PATCH", api5+"/platform/models/"+m.ID, tok, map[string]any{"enabled": false})
		}
	}
	if d = get(tok); d["transcribe"].Source == "user" || d["transcribe"].Model == "whisper" {
		t.Fatalf("禁用后应回退: %+v", d["transcribe"])
	}
}
