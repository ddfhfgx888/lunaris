package httpapi

import "testing"

// GPT Image 2.6 系列（flare / sunburst）要被识别成专属预设，而不是落到通用的“图像生成模型”；
// 高级档生图模型最低档为 pro，图片档为 advanced。
func TestGPTImage26Presets(t *testing.T) {
	for name, id := range map[string]string{
		"gpt-image-2.6-flare-c":    "gpt-image-2-6-flare",
		"gpt-image-2.6-sunburst-c": "gpt-image-2-6-sunburst",
		"gpt-image-2.5-flare-c":    "gpt-image-2-5-flare",
		"gpt-image-2":              "gpt-image-2",
	} {
		p := matchPreset(name)
		if p == nil || p.ID != id {
			t.Fatalf("%s 应匹配预设 %s，得到 %+v", name, id, p)
		}
		if p.Kind != "image_gen" {
			t.Fatalf("%s 应是 image_gen: %s", name, p.Kind)
		}
		if cfg := inferMedia("image", name, true); cfg == nil || cfg.ImageTier != "advanced" {
			t.Fatalf("%s 应推断为 advanced 图片档: %+v", name, cfg)
		}
		if got := inferMinTier(name, []string{"image_gen"}); got != "pro" {
			t.Fatalf("%s 最低档应为 pro，得到 %s", name, got)
		}
	}
}
