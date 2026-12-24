package httpapi

import "testing"

// 标记了 image_gen 能力、但名字认不出的生图模型，也要出现在 /models?kind=image 里（用通用默认配置），不能悄悄消失。
func TestImageModelUnknownNameStillListed(t *testing.T) {
	e := tSetup(t)
	e.plan(t, map[string]any{"name": "Free", "isDefault": true, "tier": 0, "slug": "p-free"})
	user, _ := e.user(t, "img@x.com")
	body := map[string]any{"slug": "mystery-mini", "channelId": e.ch, "upstreamName": "mystery-mini", "capabilities": []string{"image_gen"}}
	if c, b := e.call("POST", api5+"/platform/models", e.admin, body); c != 201 {
		t.Fatalf("建模型: %d %s", c, b)
	}
	r := jsonOf[struct{ Data []struct{ ID string } }](mustBody(e.call("GET", api5+"/models?kind=image", user, nil)))
	found := false
	for _, m := range r.Data {
		found = found || m.ID == "mystery-mini"
	}
	if !found {
		t.Fatalf("名字认不出的生图模型应出现在列表里: %+v", r.Data)
	}
}
