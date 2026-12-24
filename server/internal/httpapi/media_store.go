package httpapi

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strconv"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // 注册 webp 解码器（imageSize / makeThumb）
)

// 生成结果的磁盘存储：{LUNARIS_MEDIA_DIR}/{generationId}/{idx}.{ext}，图片另有 {idx}_thumb.jpg 缩略图。

const thumbMaxEdge = 1024

var _ = gif.Decode // 注册 gif 解码器（image.Decode 需要）

func mediaDir() string {
	if d := os.Getenv("LUNARIS_MEDIA_DIR"); d != "" {
		return d
	}
	return filepath.Join("data", "media")
}

func genDir(id string) string { return filepath.Join(mediaDir(), id) }

func outputName(idx int, mime string) string { return strconv.Itoa(idx) + extForMime(mime) }

func thumbFileName(idx int) string { return strconv.Itoa(idx) + "_thumb.jpg" }

func writeGenFile(genID, name string, data []byte) error {
	dir := genDir(genID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, name), data, 0o644)
}

// imageSize 读取图片宽高；无法解码时返回 0, 0。
func imageSize(data []byte) (w, h int) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

// makeThumb 生成最长边不超过 1024px（保持原始宽高比、不放大）的清晰 JPEG 缩略图；解码失败时返回 nil。
func makeThumb(data []byte) []byte {
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return nil
	}
	dw, dh := sw, sh
	if longEdge := max(sw, sh); longEdge > thumbMaxEdge {
		scale := float64(thumbMaxEdge) / float64(longEdge)
		dw = max(1, int(math.Round(float64(sw)*scale)))
		dh = max(1, int(math.Round(float64(sh)*scale)))
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src) // 透明背景铺白
	if dw == sw && dh == sh {
		draw.Draw(dst, dst.Bounds(), src, b.Min, draw.Over)
	} else {
		xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Over, nil)
	}
	var buf bytes.Buffer
	if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 88}) != nil {
		return nil
	}
	return buf.Bytes()
}

var _ = png.Decode // 注册 png 解码器
