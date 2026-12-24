package httpapi

import (
	"strings"
	"testing"
)

// GET /models 要按套餐的“可用模型”清单过滤，否则用户能选到发不出去的模型。
func TestListModelsFollowsPlanAllowedModels(t *testing.T) {
	e, _, tok := m5Setup(t)
	has := func() bool {
		c, b := e.call("GET", api5+"/models", tok, nil)
		if c != 200 {
			t.Fatalf("GET /models: %d %s", c, b)
		}
		return strings.Contains(string(b), `"id":"demo"`)
	}
	if !has() {
		t.Fatal("没有套餐限制时应能看到 demo")
	}
	// 默认套餐只允许别的模型：demo 不应再出现，发送给它要得到清晰的错误
	c, b := e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "只许别的", "isDefault": true, "allowedModels": []string{"other"}})
	if c != 201 {
		t.Fatalf("建套餐: %d %s", c, b)
	}
	if has() {
		t.Fatal("默认套餐不含 demo，列表里不该出现")
	}
	chat := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/chats", tok, map[string]any{}))).ID
	c, b = e.call("POST", api5+"/chats/"+chat+"/messages", tok, map[string]any{"text": "hi", "model": "demo", "root": true})
	if c != 403 || !strings.Contains(string(b), "model.not_in_plan") {
		t.Fatalf("发送被限制的模型应返回 403 model.not_in_plan: %d %s", c, b)
	}
}
