package httpapi

import (
	"strings"
	"testing"
)

func TestWantsImage(t *testing.T) {
	yes := []string{
		"帮我画一张红色的狐狸", "画个头像给我", "画一幅山水画", "给我画一只猫", "帮我画个logo",
		"生成一张海报", "生成图片：赛博朋克城市", "生成一个公司logo", "做一张图，主题是春天", "出一张壁纸", "请制作一张生日贺卡图片",
		"我想要一张猫咪头像", "做个图", "来，画一张星空",
		"generate an image of a fox", "Draw me a cat in the rain", "please create a picture of a sunset", "make an image of a red car",
		"an illustration of a lighthouse at dawn", "Can you draw a dragon?", "design a logo for my cafe",
	}
	no := []string{
		"", "你好", "今天天气怎么样",
		"怎么画一张图的 python 代码", "如何生成图片？给我 API 示例", "写一段用 matplotlib 画图的代码", "帮我写一个生成图片的脚本",
		"这张图里有什么", "描述一下这张图片", "把这张图片翻译成文字", "帮我写一段画猫的提示词", "write a prompt for midjourney",
		"how do I generate an image with python", "write a python script to create an image",
		"画一个流程图说明登录过程", "生成一个柱状图的数据", "做个图表分析销量", "介绍一下世界地图",
		"```\ndraw me a cat\n```",
	}
	for _, s := range yes {
		if !wantsImage(s) {
			t.Errorf("应命中: %q", s)
		}
	}
	for _, s := range no {
		if wantsImage(s) {
			t.Errorf("不应命中: %q", s)
		}
	}
}

func TestAutoImageGen(t *testing.T) {
	m := newMEnv(t)
	cu := newChatUp(t)
	chCh := m.channel(t, "chat-up", cu.srv.URL)
	m.model(t, "chat1", chCh, nil)
	m.model(t, "img2", m.good, map[string]any{"capabilities": []string{"image_gen"}, "media": imgMedia, "displayName": "Image Two"})

	send := func(chat, text string, extra map[string]any) string {
		body := map[string]any{"text": text, "model": "chat1"}
		for k, v := range extra {
			body[k] = v
		}
		c, b := m.call("POST", api5+"/chats/"+chat+"/messages", m.tok, body)
		if c != 200 {
			t.Fatalf("发送: %d %s", c, b)
		}
		return string(b)
	}
	hasImg := func() bool { return contains(toolNamesOf(cu.last()), "generate_image") }

	// 默认注册（不需要手动开启），带指引；普通闲聊没有强提示
	send(newChat5(m.env, m.tok), "你好", nil)
	sp := systemOf(cu.last())
	if !hasImg() || !strings.Contains(sp, imageIntentGuide) || strings.Contains(sp, imageStrongGuide) {
		t.Fatalf("默认应注册并带指引、无强提示: %v\n%s", toolNamesOf(cu.last()), sp)
	}
	// 明确要图：追加强提示；说明性问题不追加
	send(newChat5(m.env, m.tok), "帮我画一张红色的狐狸", nil)
	if !strings.Contains(systemOf(cu.last()), imageStrongGuide) {
		t.Fatalf("应有强提示:\n%s", systemOf(cu.last()))
	}
	send(newChat5(m.env, m.tok), "怎么画一张图的 python 代码", nil)
	if sp := systemOf(cu.last()); strings.Contains(sp, imageStrongGuide) || !hasImg() {
		t.Fatalf("说明性问题不应有强提示:\n%s", sp)
	}

	// 项目线程之外的项目对话同样默认注册（项目里的普通对话）
	// 研究模式、Code 会话、临时对话、后台不注册
	m.addSearch(t, m.tok)
	send(newChat5(m.env, m.tok), "research cats", map[string]any{"research": true})
	if hasImg() {
		t.Fatalf("研究模式不应注册: %v", toolNamesOf(cu.last()))
	}
	cs := m.codeChat(t, m.tok, map[string]any{"environment": "local", "permission": "plan"})
	send(cs.ID, "帮我画一张猫", nil)
	if hasImg() || strings.Contains(systemOf(cu.last()), imageStrongGuide) {
		t.Fatalf("Code 会话不应注册: %v", toolNamesOf(cu.last()))
	}

	// 偏好关闭：恢复为只有手动开启（tools 含 generate_image）才注册；/me 返回 autoImageGen
	me := func() map[string]any {
		return jsonOf[struct{ Preferences map[string]any }](mustBody(m.call("GET", api5+"/me", m.tok, nil))).Preferences
	}
	if me()["autoImageGen"] != true {
		t.Fatalf("autoImageGen 默认应为 true: %v", me())
	}
	if c, b := m.call("PUT", api5+"/me/preferences", m.tok, map[string]any{"autoImageGen": false}); c != 200 && c != 204 {
		t.Fatalf("关闭: %d %s", c, b)
	}
	if me()["autoImageGen"] != false {
		t.Fatalf("autoImageGen 应为 false: %v", me())
	}
	send(newChat5(m.env, m.tok), "帮我画一张猫", nil)
	if hasImg() || strings.Contains(systemOf(cu.last()), imageIntentGuide) || !contains(toolNamesOf(cu.last()), "generate_video") {
		t.Fatalf("偏好关闭后不应自动注册图片工具（视频不受影响）: %v", toolNamesOf(cu.last()))
	}
	send(newChat5(m.env, m.tok), "你好", map[string]any{"tools": []string{"generate_image"}})
	if !hasImg() {
		t.Fatalf("手动开启后应注册: %v", toolNamesOf(cu.last()))
	}
	m.call("PUT", api5+"/me/preferences", m.tok, map[string]any{"autoImageGen": true})

	// 模型选择顺序：imageModel > 用户默认 image 模型 > 平台默认
	modelOfLast := func(chat string) string {
		var model string
		_ = m.s.DB.QueryRow(t.Context(), `SELECT model_slug FROM generations WHERE chat_id=$1 ORDER BY created_at DESC LIMIT 1`, chat).Scan(&model)
		return model
	}
	draw := func(extra map[string]any) string {
		chat := newChat5(m.env, m.tok)
		send(chat, "drawit 帮我画一只狐狸", extra)
		return modelOfLast(chat)
	}
	m.call("PUT", api5+"/platform/settings/defaults", m.tok, map[string]any{"image": "img1"})
	if got := draw(nil); got != "img1" {
		t.Fatalf("平台默认应是 img1: %q", got)
	}
	m.call("PUT", api5+"/me/preferences", m.tok, map[string]any{"defaultModels": map[string]any{"image": "img2"}})
	if got := draw(nil); got != "img2" {
		t.Fatalf("用户默认应优先于平台默认: %q", got)
	}
	if got := draw(map[string]any{"imageModel": "img1"}); got != "img1" {
		t.Fatalf("请求里的 imageModel 应优先: %q", got)
	}
	if got := draw(map[string]any{"imageModel": "no-such-model"}); got != "img2" {
		t.Fatalf("无效的 imageModel 应回退到默认: %q", got)
	}

	// 额度 / 档位：工具返回友好中文提示，模型据此回复
	pid := m.mkPlan(t, map[string]any{"name": "NoImg", "isDefault": true, "limit5hAmount": 100,
		"imageQuota": map[string]any{"basicPerDay": -1, "basicPer7d": -1, "advancedPerDay": -1, "advancedPer7d": -1}})
	_ = pid
	chat := newChat5(m.env, m.tok)
	out := send(chat, "drawit 帮我画一只狐狸", nil)
	tr := cu.toolResult()
	if !strings.Contains(tr, "如实告诉用户") || strings.Contains(out, "event: error") {
		t.Fatalf("额度不足应返回友好提示且对话正常结束: %s\n%s", tr, out)
	}
}
