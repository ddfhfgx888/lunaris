package httpapi

import (
	"fmt"
	"strings"
	"testing"
)

func lastPurpose(t *testing.T, e *env, slug string) (string, string) {
	var p, r *string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT purpose, purpose_reason FROM usage_records WHERE model_slug=$1 ORDER BY created_at DESC, id DESC LIMIT 1`, slug).Scan(&p, &r); err != nil {
		t.Fatalf("没有用量记录: %v", err)
	}
	if p == nil || r == nil {
		return "", ""
	}
	return *p, *r
}

// 普通聊天：带大图、提供了工具都仍按 chat；记录 purpose / purpose_reason；诊断接口与分流状态。
func TestPurposeRecordAndDiagnostics(t *testing.T) {
	e := newREnv(t)
	chatUp := okUp(t, "from-chat")
	codeUp := okUp(t, "from-code")
	chA := e.channel(t, "daily", chatUp.srv.URL)
	chB := e.channel(t, "long", codeUp.srv.URL)
	mid := e.model(t, "pm", chA, map[string]any{"capabilities": []string{"vision"}})
	e.routes(t, mid,
		map[string]any{"channelId": chA, "upstreamName": "up-a", "purposes": []string{"chat", "auxiliary"}},
		map[string]any{"channelId": chB, "upstreamName": "up-b", "purposes": []string{"code"}, "priority": 100, "managed": "auto:code"})

	// 手机拍的大图（约 3MB）+ 文字：以前按 base64 长度估算成上百万 tokens 被判为 long_input
	big := append([]byte("\xff\xd8\xff\xe0"), []byte(strings.Repeat("x", 3<<20))...)
	c, b := e.upload(api5+"/files", e.tok, "photo.jpg", "image/jpeg", big)
	if c != 201 {
		t.Fatalf("上传: %d %s", c, b)
	}
	fid := jsonOf[struct{ ID string }](b).ID
	if c, out := e.send("pm", map[string]any{"text": "这张图里是什么", "fileIds": []string{fid}}); c != 200 || !strings.Contains(out, "from-chat") {
		t.Fatalf("带图聊天应走日常渠道: %d %s", c, out)
	}
	if p, r := lastPurpose(t, e.env, "pm"); p != "chat" || r != "default" {
		t.Fatalf("应记录 chat/default: %s/%s", p, r)
	}
	if codeUp.hits.Load() != 0 {
		t.Fatal("不应打到长程渠道")
	}

	// 诊断接口
	dbg := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/diagnostics/routing?model=pm&purpose=chat", e.tok, nil)))
	cs, _ := dbg["candidates"].([]any)
	if len(cs) != 2 || cs[0].(map[string]any)["channelName"] != "daily" || dbg["splitReady"] != true || dbg["rulesApplied"] != true {
		t.Fatalf("诊断候选: %v", dbg)
	}
	dist := dbg["distribution"].(map[string]any)
	if dist["chat"] != float64(1) || dist["code"] != float64(1) || dist["auxiliary"] != float64(1) || dist["all"] != float64(0) {
		t.Fatalf("用途分布: %v", dist)
	}
	recent, _ := dbg["recent"].([]any)
	if len(recent) == 0 || recent[0].(map[string]any)["purpose"] != "chat" || recent[0].(map[string]any)["channelName"] != "daily" {
		t.Fatalf("最近记录: %v", dbg["recent"])
	}
	if c, _ := e.call("GET", api5+"/platform/diagnostics/routing?model=pm&purpose=media", e.tok, nil); c != 400 {
		t.Fatalf("非法用途应 400: %d", c)
	}

	// 只有“全部用途”路由的模型：splitReady=false 并给出提示
	e.model(t, "plain", chA, nil)
	dbg = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/diagnostics/routing?model=plain", e.tok, nil)))
	if dbg["splitReady"] != false || !strings.Contains(fmt.Sprint(dbg["hints"]), "分流规则未应用") {
		t.Fatalf("未分流的模型应提示: %v", dbg)
	}

	// 分流规则状态：每个模型的用途分布
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/routing/rules", e.tok, nil)))
	ps, _ := st["purposeStatus"].(map[string]any)
	if ps == nil || ps["total"] != float64(2) || ps["splitReady"] != float64(1) || ps["rulesApplied"] != float64(1) {
		t.Fatalf("purposeStatus: %v", st["purposeStatus"])
	}
}

// 提供了沙箱工具但没调用：chat；实际调用过沙箱后，后续轮次按 code 并记为 local_tools_used。
func TestPurposeLocalToolsUsed(t *testing.T) {
	e, up, tok, _ := scriptEnv(t)
	chat := newChat5(e, tok)
	s := e.streamChat(tok, chat, map[string]any{"text": "随便聊聊", "model": "gp", "tools": []string{"sandbox"}}, nil)
	if !strings.Contains(s, "plain:随便聊聊") {
		t.Fatalf("普通回复: %s", s)
	}
	if body := up.list()[len(up.list())-1].Body; !strings.Contains(fmt.Sprint(toolNames(body)), "sandbox_exec") {
		t.Fatalf("应提供了沙箱工具: %v", toolNames(body))
	}
	if p, r := lastPurpose(t, e, "gp"); p != "chat" || r != "default" {
		t.Fatalf("只提供沙箱工具不应算 code: %s/%s", p, r)
	}
	chat = newChat5(e, tok)
	e.streamChat(tok, chat, map[string]any{"text": "go 请执行", "model": "gp", "tools": []string{"sandbox"}}, nil)
	if p, r := lastPurpose(t, e, "gp"); p != "code" || r != "local_tools_used" {
		t.Fatalf("实际调用沙箱后应记 code/local_tools_used: %s/%s", p, r)
	}
}
