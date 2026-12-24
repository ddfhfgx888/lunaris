package httpapi

import (
	"strings"
	"testing"
)

// 混合模式端到端：/models 出现 auto；简单与复杂问题分到不同模型；model.routed 下发并随消息保存；关闭后 auto 不可用。
func TestHybridEndToEnd(t *testing.T) {
	e, _, tok := m5Setup(t)
	cfg := map[string]any{"enabled": true, "slots": map[string]any{"fast": []string{"demo"}, "standard": []string{"demo"}, "strong": []string{"think"}}}
	if c, b := e.call("PUT", api5+"/platform/settings/hybrid_routing", tok, map[string]any{"enabled": true}); c != 400 {
		t.Fatalf("缺 standard 槽位应 400: %d %s", c, b)
	}
	if c, b := e.call("PUT", api5+"/platform/settings/hybrid_routing", tok, cfg); c != 204 {
		t.Fatalf("设置: %d %s", c, b)
	}
	if _, b := e.call("GET", api5+"/models", tok, nil); !strings.Contains(string(b), `"hybrid":true`) {
		t.Fatalf("/models 应包含 auto: %s", b)
	}
	for _, tc := range []struct{ text, slot, model string }{
		{"你好", "fast", "demo"},
		{"请严谨地推导并证明这个算法的复杂度，一步一步分析并对比方案。", "strong", "think"},
	} {
		chat := newChat5(e, tok)
		out := e.streamChat(tok, chat, map[string]any{"text": tc.text, "model": "auto"}, nil)
		if !strings.Contains(out, "event: model.routed") || strings.Contains(out, "event: error") {
			t.Fatalf("应下发 model.routed:\n%s", out)
		}
		_, b := e.call("GET", api5+"/chats/"+chat, tok, nil)
		got := jsonOf[struct {
			Messages []struct {
				Role    string
				Model   string
				Content struct {
					Routed *struct{ Requested, Model, Slot, Reason string }
				}
			}
		}](b)
		last := got.Messages[len(got.Messages)-1]
		r := last.Content.Routed
		if r == nil || r.Requested != "auto" || r.Slot != tc.slot || r.Model != tc.model || r.Reason == "" || last.Model != tc.model {
			t.Fatalf("消息应保存分工结果 %s/%s: %s", tc.slot, tc.model, b)
		}
	}
	e.call("PUT", api5+"/platform/settings/hybrid_routing", tok, map[string]any{"enabled": false})
	if _, b := e.call("GET", api5+"/models", tok, nil); strings.Contains(string(b), `"hybrid":true`) {
		t.Fatalf("关闭后不应再返回 auto: %s", b)
	}
}
