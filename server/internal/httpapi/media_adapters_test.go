package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

func testPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x * 3), uint8(y * 5), 120, 255})
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

// 最小的 mp4 头（DetectContentType 据 ftyp 识别为 video/mp4）。
func testMP4(n int) []byte {
	b := append([]byte{0, 0, 0, 0x18}, []byte("ftypmp42")...)
	b = append(b, make([]byte, 12)...)
	for len(b) < n {
		b = append(b, byte(len(b)%251))
	}
	return b
}

type recReq struct {
	Method, Path, Query string
	Header              http.Header
	Body                []byte
}

func (r recReq) json() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(r.Body, &m)
	return m
}

type recorder struct {
	mu   sync.Mutex
	reqs []recReq
}

func (r *recorder) add(req *http.Request) recReq {
	b, _ := io.ReadAll(req.Body)
	rr := recReq{req.Method, req.URL.Path, req.URL.RawQuery, req.Header.Clone(), b}
	r.mu.Lock()
	r.reqs = append(r.reqs, rr)
	r.mu.Unlock()
	return rr
}

func (r *recorder) all() []recReq {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]recReq(nil), r.reqs...)
}

func (r *recorder) last() recReq {
	a := r.all()
	return a[len(a)-1]
}

func client(url string, cfg mediaCfg) *mediaClient {
	_ = cfg.validate()
	return &mediaClient{base: url, key: "sk-test", allowPrivate: true, cfg: &cfg}
}

func TestAdapterOpenAIImages(t *testing.T) {
	rec := &recorder{}
	png1 := testPNG(40, 30)
	mux := http.NewServeMux()
	mux.HandleFunc("/images/generations", func(w http.ResponseWriter, r *http.Request) {
		req := rec.add(r)
		switch req.json()["prompt"] {
		case "bad":
			http.Error(w, `{"error":{"message":"policy"}}`, 400)
		case "boom":
			http.Error(w, "oops", 503)
		case "url":
			writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"url": "http://" + r.Host + "/dl.png"}}})
		case "huge":
			writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"url": "http://" + r.Host + "/huge.bin"}}})
		case "empty":
			writeJSON(w, 200, map[string]any{"data": []any{}})
		default:
			writeJSON(w, 200, map[string]any{"data": []any{
				map[string]any{"b64_json": base64.StdEncoding.EncodeToString(png1)},
				map[string]any{"b64_json": base64.StdEncoding.EncodeToString(png1)},
			}})
		}
	})
	mux.HandleFunc("/dl.png", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(png1) })
	mux.HandleFunc("/huge.bin", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(append([]byte("\x89PNG\r\n\x1a\n"), make([]byte, 21<<20)...))
	})
	mux.HandleFunc("/images/edits", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(32 << 20)
		rec.mu.Lock()
		rec.reqs = append(rec.reqs, recReq{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: []byte(strings.Join([]string{
			r.FormValue("model"), r.FormValue("prompt"), r.FormValue("n"), r.FormValue("size"), strings.Join(namesOf(r), ","),
		}, "|"))})
		rec.mu.Unlock()
		writeJSON(w, 200, map[string]any{"data": []any{map[string]any{"b64_json": base64.StdEncoding.EncodeToString(png1)}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(srv.URL+"/", mediaCfg{Adapter: adapterOpenAIImages, Extra: map[string]any{"responseFormat": "b64_json"}})
	ctx := context.Background()

	outs, err := c.genImages(ctx, imageReq{Model: "gpt-image-1", Prompt: "a cat", N: 2, Size: "1024x1024", Quality: "high", NegativePrompt: "dog"})
	if err != nil || len(outs) != 2 || outs[0].Mime != "image/png" {
		t.Fatalf("b64: %v %+v", err, outs)
	}
	rq := rec.last()
	b := rq.json()
	if rq.Path != "/images/generations" || rq.Header.Get("Authorization") != "Bearer sk-test" || b["model"] != "gpt-image-1" || b["n"] != float64(2) ||
		b["size"] != "1024x1024" || b["quality"] != "high" || b["response_format"] != "b64_json" || !strings.Contains(b["prompt"].(string), "Avoid: dog") {
		t.Fatalf("请求形状: %+v", b)
	}
	// url 返回：需要下载
	outs, err = c.genImages(ctx, imageReq{Model: "m", Prompt: "url", N: 1})
	if err != nil || len(outs) != 1 || len(outs[0].Data) != len(png1) {
		t.Fatalf("url: %v", err)
	}
	// 超过 20MB 的下载被拒绝
	if _, err = c.genImages(ctx, imageReq{Model: "m", Prompt: "huge", N: 1}); err == nil || gateway.IsRetryable(err) {
		t.Fatalf("超限下载应为不可重试的错误: %v", err)
	}
	// 失败码：400 不可重试，503 可重试，空结果不可重试
	_, err = c.genImages(ctx, imageReq{Model: "m", Prompt: "bad", N: 1})
	var ue *gateway.UpstreamError
	if !errors.As(err, &ue) || ue.Status != 400 || gateway.IsRetryable(err) {
		t.Fatalf("400: %v", err)
	}
	if _, err = c.genImages(ctx, imageReq{Model: "m", Prompt: "boom", N: 1}); !gateway.IsRetryable(err) {
		t.Fatalf("503 应可重试: %v", err)
	}
	if _, err = c.genImages(ctx, imageReq{Model: "m", Prompt: "empty", N: 1}); err == nil || gateway.IsRetryable(err) {
		t.Fatalf("空结果: %v", err)
	}
	// 带参考图 → /images/edits（multipart，image[]）
	outs, err = c.genImages(ctx, imageReq{Model: "gpt-image-1", Prompt: "edit it", N: 1, Size: "1024x1024",
		Refs: []refImage{{Name: "a", Mime: "image/png", Data: png1}, {Name: "b", Mime: "image/png", Data: png1}}})
	if err != nil || len(outs) != 1 {
		t.Fatalf("edits: %v", err)
	}
	rq = rec.last()
	if rq.Path != "/images/edits" || string(rq.Body) != "gpt-image-1|edit it|1|1024x1024|image[],image[]" {
		t.Fatalf("edits 请求: %s %s", rq.Path, rq.Body)
	}
	// 一张参考图用 image 字段（OpenAI 与 One API / New API 等兼容网关都认）
	if _, err = c.genImages(ctx, imageReq{Model: "gpt-image-1", Prompt: "edit one", N: 1, Refs: []refImage{{Name: "a", Mime: "image/png", Data: png1}}}); err != nil {
		t.Fatalf("单图 edits: %v", err)
	}
	if rq = rec.last(); string(rq.Body) != "gpt-image-1|edit one|1||image" {
		t.Fatalf("单图 edits 请求: %s", rq.Body)
	}
}

func namesOf(r *http.Request) []string {
	var out []string
	if r.MultipartForm != nil {
		for k, fs := range r.MultipartForm.File {
			for range fs {
				out = append(out, k)
			}
		}
	}
	return out
}

func TestAdapterChatModalities(t *testing.T) {
	rec := &recorder{}
	png1 := testPNG(16, 16)
	mux := http.NewServeMux()
	mux.HandleFunc("/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		req := rec.add(r)
		url := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png1)
		if strings.Contains(string(req.Body), "viaurl") {
			url = "http://" + r.Host + "/i.png"
		}
		if strings.Contains(string(req.Body), "refuse") {
			writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "sorry"}}}})
			return
		}
		writeJSON(w, 200, map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "ok",
			"images": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}}}}}})
	})
	mux.HandleFunc("/i.png", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(png1) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(srv.URL, mediaCfg{Adapter: adapterChatModal})
	outs, err := c.genImages(context.Background(), imageReq{Model: "google/gemini-2.5-flash-image-preview", Prompt: "draw", N: 2, AspectRatio: "16:9",
		Refs: []refImage{{Mime: "image/png", Data: png1}}})
	if err != nil || len(outs) != 2 { // n=2 → 两次请求
		t.Fatalf("n=2: %v %d", err, len(outs))
	}
	b := rec.reqs[0].json()
	msgs := b["messages"].([]any)
	content := msgs[0].(map[string]any)["content"].([]any)
	if b["model"] != "google/gemini-2.5-flash-image-preview" || len(content) != 2 || content[0].(map[string]any)["type"] != "text" ||
		content[1].(map[string]any)["type"] != "image_url" || !strings.HasPrefix(content[1].(map[string]any)["image_url"].(map[string]any)["url"].(string), "data:image/png;base64,") {
		t.Fatalf("消息形状: %s", rec.reqs[0].Body)
	}
	mods := b["modalities"].([]any)
	if len(mods) != 2 || mods[0] != "image" || mods[1] != "text" || b["image_config"].(map[string]any)["aspect_ratio"] != "16:9" {
		t.Fatalf("modalities: %+v", b)
	}
	if outs, err = c.genImages(context.Background(), imageReq{Model: "m", Prompt: "viaurl", N: 1}); err != nil || len(outs) != 1 {
		t.Fatalf("http url: %v", err)
	}
	if _, err = c.genImages(context.Background(), imageReq{Model: "m", Prompt: "refuse", N: 1}); err == nil {
		t.Fatal("没有图片应报错")
	}
}

func TestAdapterGeminiNative(t *testing.T) {
	rec := &recorder{}
	png1 := testPNG(16, 16)
	mux := http.NewServeMux()
	mux.HandleFunc("/v1beta/models/", func(w http.ResponseWriter, r *http.Request) {
		req := rec.add(r)
		if strings.Contains(string(req.Body), "blocked") {
			writeJSON(w, 200, map[string]any{"promptFeedback": map[string]any{"blockReason": "SAFETY"}})
			return
		}
		writeJSON(w, 200, map[string]any{"candidates": []any{map[string]any{"content": map[string]any{"parts": []any{
			map[string]any{"text": "here"},
			map[string]any{"inlineData": map[string]any{"mimeType": "image/png", "data": base64.StdEncoding.EncodeToString(png1)}},
		}}}}})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(srv.URL, mediaCfg{Adapter: adapterGeminiNative})
	seed := 7
	outs, err := c.genImages(context.Background(), imageReq{Model: "gemini-2.5-flash-image", Prompt: "a fox", N: 1, AspectRatio: "3:4", Seed: &seed,
		Refs: []refImage{{Mime: "image/jpeg", Data: []byte("jpegdata")}}})
	if err != nil || len(outs) != 1 || outs[0].Mime != "image/png" {
		t.Fatalf("gemini: %v", err)
	}
	rq := rec.last()
	b := rq.json()
	if rq.Path != "/v1beta/models/gemini-2.5-flash-image:generateContent" || rq.Header.Get("X-Goog-Api-Key") != "sk-test" {
		t.Fatalf("路径 / 头: %s %v", rq.Path, rq.Header)
	}
	parts := b["contents"].([]any)[0].(map[string]any)["parts"].([]any)
	gc := b["generationConfig"].(map[string]any)
	if parts[0].(map[string]any)["text"] != "a fox" || parts[1].(map[string]any)["inlineData"].(map[string]any)["mimeType"] != "image/jpeg" ||
		gc["responseModalities"].([]any)[0] != "IMAGE" || gc["imageConfig"].(map[string]any)["aspectRatio"] != "3:4" || gc["seed"] != float64(7) {
		t.Fatalf("请求体: %s", rq.Body)
	}
	_, err = c.genImages(context.Background(), imageReq{Model: "m", Prompt: "blocked", N: 1})
	if err == nil || !strings.Contains(err.Error(), "SAFETY") || gateway.IsRetryable(err) {
		t.Fatalf("被拒绝: %v", err)
	}
}

func TestAdapterArkTasks(t *testing.T) {
	rec := &recorder{}
	mp4 := testMP4(3000)
	var mu sync.Mutex
	polls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/contents/generations/tasks", func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		writeJSON(w, 200, map[string]any{"id": "cgt-1"})
	})
	mux.HandleFunc("/contents/generations/tasks/cgt-1", func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if r.Method == http.MethodDelete {
			w.WriteHeader(200)
			return
		}
		mu.Lock()
		polls++
		n := polls
		mu.Unlock()
		switch n {
		case 1:
			writeJSON(w, 200, map[string]any{"id": "cgt-1", "status": "queued"})
		case 2:
			writeJSON(w, 200, map[string]any{"id": "cgt-1", "status": "running"})
		case 3:
			writeJSON(w, 200, map[string]any{"id": "cgt-1", "status": "succeeded", "content": map[string]any{"video_url": "http://" + r.Host + "/v.mp4"}})
		default:
			writeJSON(w, 200, map[string]any{"id": "cgt-1", "status": "failed", "error": map[string]any{"code": "Sensitive", "message": "blocked"}})
		}
	})
	mux.HandleFunc("/v.mp4", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(mp4)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(srv.URL, mediaCfg{Adapter: adapterArkTasks})
	ctx := context.Background()
	seed := 99
	id, err := c.submitVideo(ctx, videoReq{Model: "doubao-seedance-1-0-pro-250528", Prompt: "a runner", AspectRatio: "16:9", Duration: 5, Resolution: "720p", Seed: &seed,
		Refs: []refImage{{Mime: "image/png", Data: []byte("first")}, {Mime: "image/png", Data: []byte("last")}}})
	if err != nil || id != "cgt-1" {
		t.Fatalf("submit: %v %s", err, id)
	}
	b := rec.last().json()
	content := b["content"].([]any)
	txt := content[0].(map[string]any)["text"].(string)
	if b["model"] != "doubao-seedance-1-0-pro-250528" || !strings.HasPrefix(txt, "a runner") || !strings.Contains(txt, "--ratio 16:9") || !strings.Contains(txt, "--dur 5") ||
		!strings.Contains(txt, "--resolution 720p") || !strings.Contains(txt, "--seed 99") {
		t.Fatalf("提示词参数: %q", txt)
	}
	if len(content) != 3 || content[1].(map[string]any)["role"] != "first_frame" || content[2].(map[string]any)["role"] != "last_frame" ||
		content[1].(map[string]any)["type"] != "image_url" {
		t.Fatalf("首尾帧: %+v", content)
	}
	want := []string{"queued", "running", "succeeded"}
	var last videoState
	for _, w := range want {
		st, err := c.pollVideo(ctx, id)
		if err != nil || st.Status != w {
			t.Fatalf("轮询 %s: %+v %v", w, st, err)
		}
		last = st
	}
	rc, ct, err := c.fetchVideo(ctx, id, last)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if ct != "video/mp4" || !bytes.Equal(got, mp4) {
		t.Fatalf("下载: %s %d", ct, len(got))
	}
	st, _ := c.pollVideo(ctx, id)
	if st.Status != "failed" || !strings.Contains(st.Err, "blocked") {
		t.Fatalf("失败: %+v", st)
	}
	if err := c.cancelVideo(ctx, id); err != nil || rec.last().Method != http.MethodDelete || rec.last().Path != "/contents/generations/tasks/cgt-1" {
		t.Fatalf("取消: %v %+v", err, rec.last())
	}
	// 单张参考图 → first_frame；三张 → reference_image
	_, _ = c.submitVideo(ctx, videoReq{Model: "m", Prompt: "p", Refs: []refImage{{Mime: "image/png", Data: []byte("x")}}})
	if rec.reqs[len(rec.reqs)-1].json()["content"].([]any)[1].(map[string]any)["role"] != "first_frame" {
		t.Fatal("单张参考图应为 first_frame")
	}
}

func TestAdapterOpenAIVideos(t *testing.T) {
	rec := &recorder{}
	mp4 := testMP4(2000)
	var mu sync.Mutex
	polls := 0
	mux := http.NewServeMux()
	mux.HandleFunc("/videos", func(w http.ResponseWriter, r *http.Request) {
		ct := r.Header.Get("Content-Type")
		if strings.HasPrefix(ct, "multipart/") {
			_ = r.ParseMultipartForm(8 << 20)
			rec.mu.Lock()
			rec.reqs = append(rec.reqs, recReq{Method: r.Method, Path: r.URL.Path, Header: r.Header.Clone(), Body: []byte(strings.Join([]string{
				r.FormValue("model"), r.FormValue("prompt"), r.FormValue("seconds"), r.FormValue("size"), strings.Join(namesOf(r), ","),
			}, "|"))})
			rec.mu.Unlock()
		} else {
			rec.add(r)
		}
		writeJSON(w, 200, map[string]any{"id": "video_1", "status": "queued", "progress": 0})
	})
	mux.HandleFunc("/videos/video_1", func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		if r.Method == http.MethodDelete {
			w.WriteHeader(200)
			return
		}
		mu.Lock()
		polls++
		n := polls
		mu.Unlock()
		switch n {
		case 1:
			writeJSON(w, 200, map[string]any{"id": "video_1", "status": "in_progress", "progress": 40})
		case 2:
			writeJSON(w, 200, map[string]any{"id": "video_1", "status": "completed", "progress": 100, "seconds": "8"})
		default:
			writeJSON(w, 200, map[string]any{"id": "video_1", "status": "failed", "error": map[string]any{"message": "moderation"}})
		}
	})
	mux.HandleFunc("/videos/video_1/content", func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		w.Header().Set("Content-Type", "video/mp4")
		_, _ = w.Write(mp4)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := client(srv.URL, mediaCfg{Adapter: adapterOpenAIVideos})
	ctx := context.Background()
	id, err := c.submitVideo(ctx, videoReq{Model: "sora-2", Prompt: "waves", Duration: 8, Size: "1280x720"})
	if err != nil || id != "video_1" {
		t.Fatalf("submit: %v", err)
	}
	b := rec.last().json()
	if b["model"] != "sora-2" || b["prompt"] != "waves" || b["seconds"] != "8" || b["size"] != "1280x720" {
		t.Fatalf("JSON 请求体: %+v", b)
	}
	if _, err = c.submitVideo(ctx, videoReq{Model: "sora-2", Prompt: "ref", Duration: 4, Size: "720x1280", Refs: []refImage{{Mime: "image/png", Data: []byte("img")}}}); err != nil {
		t.Fatal(err)
	}
	if got := string(rec.last().Body); got != "sora-2|ref|4|720x1280|input_reference" {
		t.Fatalf("multipart: %s", got)
	}
	st, _ := c.pollVideo(ctx, id)
	if st.Status != "running" || st.Progress != 40 {
		t.Fatalf("进度: %+v", st)
	}
	st, _ = c.pollVideo(ctx, id)
	if st.Status != "succeeded" || st.Duration != 8 {
		t.Fatalf("完成: %+v", st)
	}
	rc, _, err := c.fetchVideo(ctx, id, st)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, mp4) || rec.last().Path != "/videos/video_1/content" || rec.last().Header.Get("Authorization") != "Bearer sk-test" {
		t.Fatal("内容下载")
	}
	st, _ = c.pollVideo(ctx, id)
	if st.Status != "failed" || !strings.Contains(st.Err, "moderation") {
		t.Fatalf("失败: %+v", st)
	}
	if err := c.cancelVideo(ctx, id); err != nil || rec.last().Method != http.MethodDelete || rec.last().Path != "/videos/video_1" {
		t.Fatalf("取消: %v", err)
	}
}

func TestAdapterBlocksPrivateNet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer srv.Close()
	c := &mediaClient{base: srv.URL, key: "k", allowPrivate: false, cfg: &mediaCfg{Adapter: adapterOpenAIImages}}
	_, err := c.genImages(context.Background(), imageReq{Model: "m", Prompt: "p", N: 1})
	if err == nil || gateway.IsRetryable(err) || !strings.Contains(err.Error(), "内网") {
		t.Fatalf("应拒绝内网地址: %v", err)
	}
}

func TestMediaCfgValidateAndHelpers(t *testing.T) {
	for _, bad := range []mediaCfg{
		{Adapter: "x"}, {Adapter: adapterOpenAIImages, Sizes: []string{"big"}}, {Adapter: adapterOpenAIImages, AspectRatios: []string{"wide"}},
		{Adapter: adapterOpenAIImages, MaxImages: 11}, {Adapter: adapterArkTasks, Durations: []int{0}}, {Adapter: adapterArkTasks, Resolutions: []string{"hd"}},
		{Adapter: adapterOpenAIImages, UnitPrice: -1}, {Adapter: adapterOpenAIImages, MaxRefImages: 99},
	} {
		if bad.validate() == nil {
			t.Fatalf("应校验失败: %+v", bad)
		}
	}
	c := mediaCfg{Adapter: adapterOpenAIImages, SupportsRefImages: true}
	if err := c.validate(); err != nil || c.MaxImages != 1 || c.MaxRefImages != defaultMaxRefImages || c.Sizes == nil || c.Extra == nil {
		t.Fatalf("默认值: %+v %v", c, err)
	}
	if got := sizeForRatio([]string{"1024x1024", "1792x1024", "1024x1792"}, "16:9"); got != "1792x1024" {
		t.Fatalf("sizeForRatio: %s", got)
	}
	if ratioOfSize("1024x1792") != "9:16" {
		t.Fatalf("ratioOfSize: %s", ratioOfSize("1024x1792"))
	}
	if w, h := videoSize("720p", "16:9"); w != 1280 || h != 720 {
		t.Fatalf("videoSize: %d %d", w, h)
	}
	if w, h := videoSize("1080p", "9:16"); w != 1080 || h != 1920 {
		t.Fatalf("videoSize 竖: %d %d", w, h)
	}
	// 缩略图：按最长边 1024px 等比缩放，不裁剪、不放大
	for _, tc := range []struct {
		sw, sh, ew, eh int
	}{
		{1600, 800, 1024, 512},
		{1376, 768, 1024, 572},
		{1024, 1536, 683, 1024},
		{1024, 1024, 1024, 1024},
		{320, 240, 320, 240},
	} {
		th := makeThumb(testPNG(tc.sw, tc.sh))
		cfg, _, err := image.DecodeConfig(bytes.NewReader(th))
		if err != nil || cfg.Width != tc.ew || cfg.Height != tc.eh {
			t.Fatalf("缩略图 %dx%d: got %dx%d err=%v, want %dx%d", tc.sw, tc.sh, cfg.Width, cfg.Height, err, tc.ew, tc.eh)
		}
	}
	if makeThumb([]byte("not an image")) != nil {
		t.Fatal("坏图应返回 nil")
	}
	if w, h := imageSize(testPNG(40, 30)); w != 40 || h != 30 {
		t.Fatalf("imageSize: %d %d", w, h)
	}
}
