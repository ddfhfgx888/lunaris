package httpapi

import (
	"fmt"
	"strings"
	"testing"
)

func lastSystemText(e *env) string {
	msgs, _ := e.last()["messages"].([]any)
	if len(msgs) == 0 {
		return ""
	}
	m, _ := msgs[0].(map[string]any)
	return fmt.Sprint(m["content"])
}

// 默认模型的解析顺序：用户偏好 → 套餐覆盖 → 平台默认 → 回退；标题生成只有配置了才会调用模型。
func TestDefaultModelsPlanOverrideAndTitle(t *testing.T) {
	e, _, tok := m5Setup(t)
	src := func(kind string) string {
		_, b := e.call("GET", api5+"/me/default-models", tok, nil)
		m := jsonOf[map[string]struct{ Model, Source string }](b)
		return m[kind].Model + "/" + m[kind].Source
	}
	send := func() {
		chat := newChat5(e, tok)
		e.streamChat(tok, chat, map[string]any{"text": "帮我规划一次三天的京都旅行", "model": "demo"}, nil)
	}

	// 没配置：标题仍用截取，不额外调用模型
	send()
	if strings.Contains(lastSystemText(e), "简短的标题") {
		t.Fatal("没有配置标题模型时不应调用模型起标题")
	}
	if !strings.HasSuffix(src("title"), "/fallback") {
		t.Fatalf("title 应是回退: %s", src("title"))
	}

	// 平台默认配置后：会调用模型起标题，来源是 platform
	if c, b := e.call("PUT", api5+"/platform/settings/defaults", tok, map[string]any{"title": "demo"}); c != 204 {
		t.Fatalf("设平台默认: %d %s", c, b)
	}
	send()
	if !strings.Contains(lastSystemText(e), "简短的标题") {
		t.Fatalf("配置了标题模型应调用它起标题，最后一次请求的 system: %q", lastSystemText(e))
	}
	if src("title") != "demo/platform" {
		t.Fatalf("title 来源应是 platform: %s", src("title"))
	}

	// 套餐覆盖优先于平台默认
	pid := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "P", "isDefault": true}))).ID
	if c, b := e.call("PUT", api5+"/platform/plans/"+pid+"/default-models", tok, map[string]any{"title": "think", "subagent": "think"}); c != 204 {
		t.Fatalf("设套餐默认: %d %s", c, b)
	}
	if src("title") != "think/plan" || src("subagent") != "think/plan" || src("chat") == "think/plan" {
		t.Fatalf("套餐覆盖不对: title=%s subagent=%s chat=%s", src("title"), src("subagent"), src("chat"))
	}
	if _, b := e.call("GET", api5+"/platform/plans/"+pid+"/default-models", tok, nil); !strings.Contains(string(b), `"think"`) {
		t.Fatalf("读取套餐默认: %s", b)
	}
	// 用户自己的偏好最优先
	if c, b := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"defaultModels": map[string]string{"title": "demo"}}); c != 204 && c != 200 {
		t.Fatalf("设用户偏好: %d %s", c, b)
	}
	if src("title") != "demo/user" {
		t.Fatalf("用户偏好应最优先: %s", src("title"))
	}
	// 非法键 / 不存在的模型 / 不存在的套餐
	if c, _ := e.call("PUT", api5+"/platform/plans/"+pid+"/default-models", tok, map[string]any{"nope": "demo"}); c != 400 {
		t.Fatalf("非法键应 400，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/plans/"+pid+"/default-models", tok, map[string]any{"title": "ghost"}); c != 400 {
		t.Fatalf("不存在的模型应 400，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/plans/00000000-0000-0000-0000-000000000000/default-models", tok, map[string]any{}); c != 404 {
		t.Fatalf("不存在的套餐应 404，得到 %d", c)
	}
	// 清除覆盖
	if c, _ := e.call("PUT", api5+"/platform/plans/"+pid+"/default-models", tok, map[string]any{}); c != 204 {
		t.Fatalf("清除覆盖: %d", c)
	}
}
