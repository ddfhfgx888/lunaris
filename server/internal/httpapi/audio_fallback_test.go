package httpapi

import (
	"bytes"
	"context"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
)

func init() { audioRetryBackoff = 5 * time.Millisecond }

func TestAudioFormat(t *testing.T) {
	cases := []struct {
		name, mime string
		data       []byte
		wantName   string
		wantMime   string
		ok         bool
	}{
		{"rec.m4a", "audio/mp4", nil, "rec.m4a", "audio/mp4", true},
		{"rec.m4a", "audio/x-m4a", nil, "rec.m4a", "audio/mp4", true},
		{"voice", "audio/x-m4a", nil, "voice.m4a", "audio/mp4", true},
		{"rec.webm", "audio/webm;codecs=opus", nil, "rec.webm", "audio/webm", true},
		{"blob", "audio/webm; codecs=opus", nil, "blob.webm", "audio/webm", true},
		{"rec.ogg", "audio/ogg;codecs=opus", nil, "rec.ogg", "audio/ogg", true},
		{"rec.wav", "audio/x-wav", nil, "rec.wav", "audio/wav", true},
		{"rec.mp3", "audio/mpeg", nil, "rec.mp3", "audio/mpeg", true},
		{"a.flac", "", nil, "a.flac", "audio/flac", true},
		{"a.mpga", "application/octet-stream", nil, "a.mpga", "audio/mpeg", true},
		{"clip.mp4", "video/mp4", nil, "clip.mp4", "audio/mp4", true},
		{"noext", "application/octet-stream", []byte("RIFF\x00\x00\x00\x00WAVEfmt "), "noext.wav", "audio/wav", true},
		{"noext", "", []byte("OggS\x00\x02"), "noext.ogg", "audio/ogg", true},
		{"rec.amr", "audio/amr", nil, "", "", false},
		{"rec.3gp", "video/3gpp", nil, "", "", false},
		{"rec.aac", "audio/aac", nil, "", "", false},
		{"x", "audio/3gpp", nil, "", "", false},
		{"fake.m4a", "audio/mp4", []byte("#!AMR\n\x3c"), "", "", false},                             // 改名的 amr
		{"fake.m4a", "audio/mp4", []byte("\x00\x00\x00\x18ftyp3gp4\x00\x00\x00\x00"), "", "", false}, // 3gp 容器
		{"x.txt", "text/plain", []byte("hello"), "", "", false},
		{"x", "application/octet-stream", []byte("hello"), "", "", false},
	}
	for _, c := range cases {
		name, mt, msg, err := audioFormat(c.name, c.mime, c.data)
		if (err == nil) != c.ok || (c.ok && (name != c.wantName || mt != c.wantMime)) || (!c.ok && msg == "") {
			t.Errorf("%q %q: 得到 %q %q %q %v", c.name, c.mime, name, mt, msg, err)
		}
	}
	if _, _, msg, _ := audioFormat("a.amr", "audio/amr", nil); !strings.Contains(msg, "m4a 或 wav") {
		t.Fatalf("amr 提示: %q", msg)
	}
}

func postAudioNamed(e *env, token, filename, ct string, data []byte) (int, []byte) {
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+filename+`"`)
	if ct != "" {
		h.Set("Content-Type", ct)
	}
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(data)
	mw.Close()
	return e.raw("POST", api5+"/transcribe", token, &buf, mw.FormDataContentType())
}

// audioUp 模拟两个上游：坏渠道返回可配置的状态码（响应体里带“机密”文本），好渠道正常。
type audioUp struct {
	mu     sync.Mutex
	status int
	hits   map[string]int
	files  []string // 好渠道收到的 filename|content-type
}

func (u *audioUp) handler(name string, fail bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u.mu.Lock()
		defer u.mu.Unlock()
		u.hits[name]++
		if fail {
			http.Error(w, `{"error":"SECRET-UPSTREAM-TEXT https://internal.example/v1 key=sk-leak"}`, u.status)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/audio/speech") {
			w.Header().Set("Content-Type", "audio/mpeg")
			_, _ = w.Write([]byte("MP3DATA"))
			return
		}
		_ = r.ParseMultipartForm(32 << 20)
		if _, hdr, err := r.FormFile("file"); err == nil {
			u.files = append(u.files, hdr.Filename+"|"+hdr.Header.Get("Content-Type"))
		}
		writeJSON(w, 200, map[string]string{"text": "来自" + name})
	})
}

func (u *audioUp) setStatus(s int) {
	u.mu.Lock()
	u.status = s
	u.hits = map[string]int{}
	u.mu.Unlock()
}

func (u *audioUp) hit(n string) int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.hits[n]
}

// switchable 让好渠道可以中途变成失败。
type switchable struct {
	mu sync.Mutex
	h  http.Handler
}

func (s *switchable) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	h := s.h
	s.mu.Unlock()
	h.ServeHTTP(w, r)
}

func (s *switchable) set(h http.Handler) {
	s.mu.Lock()
	s.h = h
	s.mu.Unlock()
}

func TestTranscribeRetryFallbackAndErrors(t *testing.T) {
	e, _, tok := m5Setup(t)
	up := &audioUp{status: 503, hits: map[string]int{}}
	bad := httptest.NewServer(up.handler("bad", true))
	goodSw := &switchable{h: up.handler("good", false)}
	good := httptest.NewServer(goodSw)
	defer bad.Close()
	defer good.Close()
	mkCh := func(name, url string) string {
		return jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": name, "baseUrl": url, "keys": []string{"sk-" + name}}))).ID
	}
	badCh, goodCh := mkCh("badch", bad.URL), mkCh("goodch", good.URL)
	mkModel := func(slug, ch string, price float64) {
		c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": slug, "channelId": ch, "upstreamName": slug + "-up", "capabilities": []string{"transcription"}, "pricePerCall": price})
		if c != 201 {
			t.Fatalf("建模型 %s: %d %s", slug, c, b)
		}
	}
	mkModel("aaa-primary", badCh, 0)
	mkModel("whisper-1", goodCh, 0)
	// 让 aaa-primary 成为首选（默认按创建时间）；whisper-1 作为备用

	// 503 → 同路由重试一次（共 2 次）→ 回退到 whisper-1 成功
	c, b := postAudioNamed(e, tok, "rec.m4a", "audio/x-m4a", []byte("data"))
	if c != 200 || jsonOf[struct{ Text string }](b).Text != "来自good" {
		t.Fatalf("回退: %d %s", c, b)
	}
	if up.hit("bad") != 2 || up.hit("good") != 1 {
		t.Fatalf("应先重试一次再回退: %v", up.hits)
	}
	if len(up.files) != 1 || up.files[0] != "rec.m4a|audio/mp4" {
		t.Fatalf("转发给上游的文件名 / MIME: %v", up.files)
	}
	var n, n2 int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM usage_records WHERE model_slug='whisper-1'`).Scan(&n)
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM usage_records WHERE model_slug='aaa-primary'`).Scan(&n2)
	if n != 1 || n2 != 0 {
		t.Fatalf("用量应记在实际使用的 whisper-1: %d %d", n, n2)
	}

	// 各 MIME 的接受 / 拒绝
	for _, tc := range []struct {
		name, ct string
		code     int
	}{
		{"rec.webm", "audio/webm;codecs=opus", 200},
		{"rec.ogg", "audio/ogg", 200},
		{"rec.wav", "audio/wav", 200},
		{"rec.mp3", "audio/mpeg", 200},
		{"rec.amr", "audio/amr", 400},
		{"rec.3gp", "video/3gpp", 400},
		{"rec.aac", "audio/aac", 400},
		{"rec.txt", "text/plain", 400},
	} {
		c, b := postAudioNamed(e, tok, tc.name, tc.ct, []byte("x"))
		if c != tc.code {
			t.Fatalf("%s %s: 期望 %d，得到 %d %s", tc.name, tc.ct, tc.code, c, b)
		}
		if tc.code == 400 && jsonOf[apiError](b).Code != "transcribe.unsupported_format" {
			t.Fatalf("%s: %s", tc.name, b)
		}
	}
	if _, b := postAudioNamed(e, tok, "rec.amr", "audio/amr", []byte("x")); !strings.Contains(string(b), "m4a 或 wav") {
		t.Fatalf("amr 提示: %s", b)
	}

	// 全部失败：503 友好中文，响应体不含上游原文 / URL / 密钥
	goodSw.set(up.handler("good2", true))
	c, b = postAudioNamed(e, tok, "rec.m4a", "audio/mp4", []byte("data"))
	body := string(b)
	if c != 503 || jsonOf[apiError](b).Code != "transcribe.unavailable" || !strings.Contains(body, "语音识别暂时不可用，请稍后重试") {
		t.Fatalf("全部失败: %d %s", c, b)
	}
	for _, leak := range []string{"SECRET", "internal.example", "sk-", "http"} {
		if strings.Contains(body, leak) {
			t.Fatalf("响应体泄露 %q: %s", leak, body)
		}
	}
	// 上游 4xx（音频无法解析）：友好提示，不重试、不回退
	up.setStatus(400)
	c, b = postAudioNamed(e, tok, "rec.m4a", "audio/mp4", []byte("data"))
	if c != 400 || jsonOf[apiError](b).Code != "transcribe.bad_audio" || !strings.Contains(string(b), "音频格式不支持或已损坏") || strings.Contains(string(b), "SECRET") {
		t.Fatalf("上游 400: %d %s", c, b)
	}
	if up.hit("bad") != 1 || up.hit("good2") != 0 {
		t.Fatalf("400 不应重试或回退: %v", up.hits)
	}
}

func TestSpeechRetryAndFallback(t *testing.T) {
	e, _, tok := m5Setup(t)
	up := &audioUp{status: 502, hits: map[string]int{}}
	bad := httptest.NewServer(up.handler("bad", true))
	goodSw := &switchable{h: up.handler("good", false)}
	good := httptest.NewServer(goodSw)
	defer bad.Close()
	defer good.Close()
	mkCh := func(name, url string) string {
		return jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": name, "baseUrl": url, "keys": []string{"sk-" + name}}))).ID
	}
	badCh, goodCh := mkCh("badch", bad.URL), mkCh("goodch", good.URL)
	for _, m := range [][2]string{{"tts-primary", badCh}, {"tts-backup", goodCh}} {
		if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": m[0], "channelId": m[1], "upstreamName": m[0], "capabilities": []string{"tts"}}); c != 201 {
			t.Fatalf("%d %s", c, b)
		}
	}
	c, b := e.call("POST", api5+"/speech", tok, map[string]string{"text": "你好", "model": "tts-primary"})
	if c != 200 || string(b) != "MP3DATA" || up.hit("bad") != 2 || up.hit("good") != 1 {
		t.Fatalf("朗读回退: %d %s %v", c, b, up.hits)
	}
	goodSw.set(up.handler("good2", true))
	c, b = e.call("POST", api5+"/speech", tok, map[string]string{"text": "你好", "model": "tts-primary"})
	if c != 503 || jsonOf[apiError](b).Code != "speech.unavailable" || !strings.Contains(string(b), "语音朗读暂时不可用，请稍后重试") ||
		strings.Contains(string(b), "SECRET") || strings.Contains(string(b), "http") {
		t.Fatalf("朗读全部失败: %d %s", c, b)
	}
}
