package httpapi

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"net/http"
	"strings"
	"testing"
)

// avatarTestPNG 生成 w×h 的测试图；alpha 为 true 时左上角透明。
func avatarTestPNG(w, h int, alpha bool) []byte {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			a := uint8(255)
			if alpha && x < w/2 && y < h/2 {
				a = 0
			}
			img.SetNRGBA(x, y, color.NRGBA{uint8(x * 255 / w), uint8(y * 255 / h), 120, a})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestProcessAvatar(t *testing.T) {
	// 长方形大图：居中裁成正方形并缩到 512
	out, mime, err := processAvatar(avatarTestPNG(1200, 800, false))
	if err != nil || mime != "image/jpeg" {
		t.Fatalf("不透明图应转 JPEG: %v %s", err, mime)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width != 512 || cfg.Height != 512 {
		t.Fatalf("应输出 512×512: %+v %v", cfg, err)
	}
	// 小图不放大；透明图保持 PNG
	out, mime, err = processAvatar(avatarTestPNG(100, 60, true))
	if err != nil || mime != "image/png" {
		t.Fatalf("透明图应为 PNG: %v %s", err, mime)
	}
	pc, _ := png.DecodeConfig(bytes.NewReader(out))
	if pc.Width != 60 || pc.Height != 60 {
		t.Fatalf("小图不应放大: %+v", pc)
	}
	// JPEG 里的 EXIF（APP1）重编码后不再保留
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, image.NewRGBA(image.Rect(0, 0, 20, 20)), nil)
	exif := append([]byte{0xFF, 0xD8, 0xFF, 0xE1, 0x00, 0x10}, []byte("Exif\x00\x00GPSDATA!")...)
	withExif := append(exif, jb.Bytes()[2:]...)
	out, _, err = processAvatar(withExif)
	if err != nil || bytes.Contains(out, []byte("GPSDATA")) || bytes.Contains(out, []byte("Exif")) {
		t.Fatalf("应去掉 EXIF: %v", err)
	}
	// 非图片 / SVG / 截断的图片
	for _, bad := range [][]byte{[]byte("hello"), []byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), avatarTestPNG(10, 10, false)[:30]} {
		if _, _, err := processAvatar(bad); err == nil {
			t.Fatalf("应拒绝: %q", bad[:min(len(bad), 20)])
		}
	}
}

func TestAvatarUploadAndPublicRead(t *testing.T) {
	e, _, tok := m5Setup(t)
	// 非图片
	if c, b := e.upload(api5+"/me/avatar", tok, "a.txt", "text/plain", []byte("not image")); c != 400 || jsonOf[apiError](b).Code != "profile.invalid_avatar" {
		t.Fatalf("非图片应 400: %d %s", c, b)
	}
	// 没登录
	if c, _ := e.upload(api5+"/me/avatar", "", "a.png", "image/png", avatarTestPNG(64, 64, false)); c != 401 {
		t.Fatalf("未登录应 401，得到 %d", c)
	}
	c, b := e.upload(api5+"/me/avatar", tok, "a.png", "image/png", avatarTestPNG(800, 600, false))
	if c != 200 {
		t.Fatalf("上传头像: %d %s", c, b)
	}
	u1 := jsonOf[struct{ AvatarURL string }](b).AvatarURL
	if !strings.HasPrefix(u1, "/api/v1/avatars/") || len(u1) != len("/api/v1/avatars/")+32 {
		t.Fatalf("头像地址格式不对: %s", u1)
	}
	if m := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", tok, nil))); m["avatarUrl"] != u1 {
		t.Fatalf("GET /me 头像地址不一致: %v", m["avatarUrl"])
	}
	// 公开读取：不带 Authorization 也能取到，且带缓存头
	resp, err := http.Get(e.srv.URL + u1)
	if err != nil {
		t.Fatal(err)
	}
	body := new(bytes.Buffer)
	_, _ = body.ReadFrom(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" || resp.Header.Get("ETag") == "" ||
		!strings.Contains(resp.Header.Get("Cache-Control"), "max-age") || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("公开读取: %d %v", resp.StatusCode, resp.Header)
	}
	if cfg, err := jpeg.DecodeConfig(body); err != nil || cfg.Width != 512 {
		t.Fatalf("应为 512 的 JPEG: %+v %v", cfg, err)
	}
	// 条件请求 304
	req, _ := http.NewRequest("GET", e.srv.URL+u1, nil)
	req.Header.Set("If-None-Match", resp.Header.Get("ETag"))
	if r2, err := http.DefaultClient.Do(req); err != nil || r2.StatusCode != 304 {
		t.Fatalf("If-None-Match 应 304: %v %v", r2, err)
	} else {
		r2.Body.Close()
	}
	// 更换头像：地址变化，旧地址 404
	_, b = e.upload(api5+"/me/avatar", tok, "b.png", "image/png", avatarTestPNG(300, 300, true))
	u2 := jsonOf[struct{ AvatarURL string }](b).AvatarURL
	if u2 == u1 || u2 == "" {
		t.Fatalf("更换后地址应变化: %s %s", u1, u2)
	}
	if r, _ := http.Get(e.srv.URL + u1); r.StatusCode != 404 {
		t.Fatalf("旧地址应 404，得到 %d", r.StatusCode)
	}
	if r, _ := http.Get(e.srv.URL + u2); r.StatusCode != 200 || r.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("新头像: %d %s", r.StatusCode, r.Header.Get("Content-Type"))
	}
	// 不合法 / 不存在的 ID
	for _, p := range []string{"/api/v1/avatars/abc", "/api/v1/avatars/" + strings.Repeat("0", 32), "/api/v1/avatars/..%2Fme"} {
		if r, _ := http.Get(e.srv.URL + p); r.StatusCode != 404 {
			t.Fatalf("%s 应 404，得到 %d", p, r.StatusCode)
		}
	}
	// 管理端用户列表带头像地址
	if code, b := e.call("GET", api5+"/platform/users", tok, nil); code != 200 || !strings.Contains(string(b), u2) {
		t.Fatalf("用户列表应带 avatarUrl: %d %s", code, b)
	}
	// 清除
	if c, _ := e.call("DELETE", api5+"/me/avatar", tok, nil); c != 204 {
		t.Fatalf("清除头像: %d", c)
	}
	if m := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", tok, nil))); m["avatarUrl"] != nil {
		t.Fatalf("清除后 avatarUrl 应为 null: %v", m["avatarUrl"])
	}
	if r, _ := http.Get(e.srv.URL + u2); r.StatusCode != 404 {
		t.Fatalf("清除后旧地址应 404，得到 %d", r.StatusCode)
	}
}

// 旧数据：只有 users.avatar_file_id 时，GET /me 自动转换成新地址
func TestAvatarLegacyFileConvert(t *testing.T) {
	e, _, tok := m5Setup(t)
	c, b := e.upload(api5+"/files", tok, "a.png", "image/png", avatarTestPNG(50, 50, false))
	if c != 201 {
		t.Fatalf("上传: %d %s", c, b)
	}
	fid := jsonOf[struct{ ID string }](b).ID
	uid := jsonOf[struct{ ID string }](mustBody(e.call("GET", api5+"/me", tok, nil))).ID
	if _, err := e.s.DB.Exec(t.Context(), `UPDATE users SET avatar_file_id=$2 WHERE id=$1`, uid, fid); err != nil {
		t.Fatal(err)
	}
	u, _ := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", tok, nil)))["avatarUrl"].(string)
	if !strings.HasPrefix(u, "/api/v1/avatars/") {
		t.Fatalf("应转换为新地址: %q", u)
	}
	if r, _ := http.Get(e.srv.URL + u); r.StatusCode != 200 {
		t.Fatalf("转换后应可公开读取: %d", r.StatusCode)
	}
	if u2, _ := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", tok, nil)))["avatarUrl"].(string); u2 != u {
		t.Fatalf("再次读取不应重新转换: %s %s", u, u2)
	}
}
