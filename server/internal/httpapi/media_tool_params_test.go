package httpapi

import "testing"

func TestSanitizeImageParams(t *testing.T) {
	cfg := &mediaCfg{Sizes: []string{"1024x1024", "1536x1024"}, AspectRatios: []string{"1:1", "16:9"}, Qualities: []string{"low", "high"}, MaxImages: 4}
	got := sanitizeImageParams(cfg, genParams{N: 9, Size: "999x999", AspectRatio: "21:9", Quality: "ultra"})
	if got.N != 4 || got.Size != "" || got.AspectRatio != "" || got.Quality != "" {
		t.Fatalf("不合法的参数应被丢弃、张数夹取：%+v", got)
	}
	ok := sanitizeImageParams(cfg, genParams{N: 2, Size: "1536x1024", AspectRatio: "16:9", Quality: "high"})
	if ok.N != 2 || ok.Size != "1536x1024" || ok.AspectRatio != "16:9" || ok.Quality != "high" {
		t.Fatalf("合法参数应保留：%+v", ok)
	}
	none := sanitizeImageParams(&mediaCfg{MaxImages: 1}, genParams{Quality: "high", N: 3})
	if none.Quality != "" || none.N != 1 {
		t.Fatalf("模型没有质量选项时丢掉 quality：%+v", none)
	}
}
