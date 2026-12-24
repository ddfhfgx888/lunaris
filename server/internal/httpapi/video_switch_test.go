package httpapi

import (
	"strings"
	"testing"
)

// 视频生成总开关关闭（默认）时，对用户端完全不可见；打开后恢复。
func TestVideoGenerationSwitch(t *testing.T) {
	e, ch, tok := m5Setup(t)
	if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{
		"slug": "vid", "channelId": ch, "upstreamName": "up-vid", "capabilities": []string{"video_gen"},
		"media": map[string]any{"adapter": "openai_videos", "durations": []int{5}},
	}); c != 201 {
		t.Fatalf("建视频模型: %d %s", c, b)
	}
	setSwitch := func(on bool) {
		t.Helper()
		if c, b := e.call("PUT", api5+"/platform/settings/video_generation", tok, map[string]any{"enabled": on}); c != 204 {
			t.Fatalf("设置总开关: %d %s", c, b)
		}
	}
	has := func(path, sub string) bool {
		_, b := e.call("GET", api5+path, tok, nil)
		return strings.Contains(string(b), sub)
	}

	setSwitch(true)
	if !has("/models?kind=video", `"vid"`) || !has("/me/plan", `"videoGen"`) || !has("/me/default-models", `"video"`) {
		t.Fatal("打开总开关后应能看到视频模型、videoGen 功能项和 video 默认模型")
	}

	setSwitch(false)
	if has("/models?kind=video", `"vid"`) {
		t.Fatal("关闭后视频模型不应出现在 /models?kind=video")
	}
	if has("/me/plan", `"videoGen"`) {
		t.Fatal("关闭后 /me/plan 的 features 不应有 videoGen")
	}
	if has("/me/default-models", `"video"`) {
		t.Fatal("关闭后 /me/default-models 不应有 video")
	}
	if c, _ := e.call("POST", api5+"/generations", tok, map[string]any{"kind": "video", "model": "vid", "prompt": "a ball"}); c != 400 {
		t.Fatalf("关闭后提交视频生成应 400，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/me/preferences", tok, map[string]any{"defaultModels": map[string]string{"video": "vid"}}); c != 400 {
		t.Fatalf("关闭后设置默认视频模型应 400，得到 %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/video_generation", tok, map[string]any{"nope": 1}); c != 400 {
		t.Fatalf("非法开关值应 400，得到 %d", c)
	}
	if _, b := e.call("GET", api5+"/bootstrap", "", nil); strings.Contains(string(b), `"video"`) {
		t.Fatalf("关闭后 bootstrap 不应出现视频默认模型: %s", b)
	}
}
