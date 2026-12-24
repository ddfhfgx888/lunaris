package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 假 yt-dlp：按链接返回预设的元数据 JSON 或错误；Download 写一个临时文件。不联网。
type fakeYtdlp struct {
	mu       sync.Mutex
	meta     map[string]string // url 子串 → JSON
	err      error
	calls    atomic.Int32
	lastExt  []string
	download atomic.Int32
	dir      string
}

func (f *fakeYtdlp) Version(context.Context) string { return "2026.10.01-fake" }

func (f *fakeYtdlp) Meta(_ context.Context, u string, ext []string) ([]byte, error) {
	f.calls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastExt = ext
	if f.err != nil {
		return nil, f.err
	}
	for k, v := range f.meta {
		if strings.Contains(u, k) {
			return []byte(v), nil
		}
	}
	return nil, &media.LinkError{Code: "media.extract_failed", Msg: "无法解析这个链接的内容"}
}

func (f *fakeYtdlp) Download(_ context.Context, _ string, _ []string, _ int, _ bool, _ int64) (string, func(), error) {
	f.download.Add(1)
	p := filepath.Join(f.dir, fmt.Sprintf("dl-%d.mp4", f.download.Load()))
	_ = os.WriteFile(p, []byte("lowres"), 0o600)
	return p, func() { os.Remove(p) }, nil
}

func linkSetup(t *testing.T, ext *fakeVideoExt) (*env, string, *fakeYtdlp, *httptest.Server) {
	t.Helper()
	e, ch, tok := videoSetup(t, ext)
	_ = ch
	subs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/sub.vtt":
			fmt.Fprint(w, "WEBVTT\n\n00:00:01.000 --> 00:00:04.000\n大家好，今天讲视频理解\n\n00:01:00.000 --> 00:01:05.000\n这是第二段\n")
		case "/short":
			http.Redirect(w, r, "http://www.bilibili.com/video/BV1xx", http.StatusFound)
		case "/evil":
			http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
		default:
			fmt.Fprint(w, "<html><head><title>页面标题</title></head><body><p>页面上的简介文字</p></body></html>")
		}
	}))
	t.Cleanup(subs.Close)
	tn, _ := useFetchTestNet(t, subs)
	tn.mu.Lock()
	for _, h := range []string{"b23.tv", "www.bilibili.com", "www.youtube.com", "www.douyin.com"} {
		tn.hosts[h] = []string{fakePublicIP}
	}
	tn.mu.Unlock()
	subURL := "http://pub.example.test/sub.vtt" // 测试网络把所有映射的域名都拨到本地 httptest（端口任意）
	fy := &fakeYtdlp{dir: t.TempDir(), meta: map[string]string{
		"youtube.com/watch?v=abc": `{"id":"abc","title":"视频理解入门","uploader":"Lunaris 频道","duration":125,"upload_date":"20261101",
		   "thumbnail":"https://i.ytimg.com/vi/abc/hq.jpg","description":"一段简介","webpage_url":"https://www.youtube.com/watch?v=abc",
		   "subtitles":{"zh-Hans":[{"ext":"vtt","url":"` + subURL + `"}]},"chapters":[{"start_time":0,"title":"开场"}]}`,
		"BV1xx":  `{"id":"BV1xx","title":"B 站视频","uploader":"UP 主","duration":3000,"webpage_url":"https://www.bilibili.com/video/BV1xx"}`,
		"BVlong": `{"id":"BVlong","title":"超长","duration":99999,"webpage_url":"https://www.bilibili.com/video/BVlong"}`,
		"live":   `{"id":"l","title":"直播","is_live":true}`,
	}}
	e.s.vid.mu.Lock()
	e.s.vid.ytdlp = fy
	e.s.vid.detKey = "x"
	e.s.vid.det = mediaDetect{}
	e.s.vid.mu.Unlock()
	_, _ = e.s.DB.Exec(context.Background(), `INSERT INTO credit_accounts (user_id, balance_micro) SELECT id, 100000000 FROM users WHERE email='a@x.com'
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)
	_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM media_link_cache`)
	return e, tok, fy, subs
}

func TestMediaLinkAPI(t *testing.T) {
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 125_000, Format: "mov", HasVideo: true, HasAudio: true}, frames: 3}
	e, tok, fy, _ := linkSetup(t, ext)
	if st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/media", tok, nil))); st["linkAvailable"] != true {
		t.Fatalf("检测到 yt-dlp 时链接解析可用: %v", st["ytdlp"])
	}
	// 元数据 + 官方字幕：当场完成，不下载媒体、不计费
	c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=abc&utm_source=x"})
	if c != 200 {
		t.Fatalf("解析: %d %s", c, b)
	}
	v := jsonOf[map[string]any](b)
	meta := v["meta"].(map[string]any)
	if v["status"] != "done" || v["title"] != "视频理解入门" || meta["author"] != "Lunaris 频道" || meta["cover"] != "https://i.ytimg.com/vi/abc/hq.jpg" || v["duration"] != "02:05" {
		t.Fatalf("元数据: %s", b)
	}
	tr := v["transcript"].(map[string]any)
	if tr["source"] != "subtitles" || len(tr["segments"].([]any)) != 2 || tr["segments"].([]any)[1].(map[string]any)["ts"] != "01:00" {
		t.Fatalf("官方字幕: %v", tr)
	}
	if fy.download.Load() != 0 {
		t.Fatal("只要元数据和字幕时不应下载媒体")
	}
	if fmt.Sprint(fy.lastExt) != "[youtube]" {
		t.Fatalf("只用白名单提取器: %v", fy.lastExt)
	}
	// 缓存：同一链接（去掉跟踪参数后）第二次不再调用 yt-dlp
	before := fy.calls.Load()
	if c, _ := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=abc"}); c != 200 || fy.calls.Load() != before {
		t.Fatalf("应命中缓存: %d calls %d→%d", c, before, fy.calls.Load())
	}
	var cached string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT meta::text FROM media_link_cache LIMIT 1`).Scan(&cached)
	if strings.Contains(cached, "needMedia") || !strings.Contains(cached, "视频理解入门") {
		t.Fatalf("缓存只存公开元数据: %s", cached)
	}
	// 需要画面：本机模式排队下载低清视频，走视频流水线并计费
	c, b = e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=abc", "want": "frames"})
	if c != 202 {
		t.Fatalf("抽帧应排队: %d %s", c, b)
	}
	v = e.waitVideo(t, tok, jsonOf[struct{ ID string }](b).ID)
	if v["status"] != "done" || len(v["frames"].([]any)) != 3 || v["transcript"].(map[string]any)["source"] != "subtitles" || fy.download.Load() != 1 {
		t.Fatalf("抽帧结果（应沿用官方字幕）: %v", v)
	}
	if v["costAmount"].(float64) <= 0 {
		t.Fatal("抽帧应按分钟计费")
	}
	// 白名单外 / 平台关闭 / generic
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://example.com/video.mp4"}); c != 400 || errCode(b) != "media.unsupported_site" {
		t.Fatalf("白名单外应 400: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.douyin.com/video/1"}); c != 403 || errCode(b) != "media.platform_disabled" {
		t.Fatalf("抖音默认关闭应 403: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/videos", tok, map[string]any{"url": "http://www.youtube.com:8080/watch?v=abc"}); c != 400 {
		t.Fatalf("非默认端口应拒绝: %d", c)
	}
	if c, _ := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://user:pw@www.youtube.com/watch?v=abc"}); c != 400 {
		t.Fatalf("带账号应拒绝: %d", c)
	}
	e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"platforms": map[string]bool{"douyin": true}})
	// 时长超过套餐上限且要求画面：413 media.too_long；只要字幕时只给警告
	e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "短", "isDefault": true, "limits": map[string]any{"maxVideoMinutes": 5}})
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.bilibili.com/video/BV1xx", "want": "frames"}); c != 413 || errCode(b) != "media.too_long" {
		t.Fatalf("超时长抽帧应 413: %d %s", c, b)
	}
	c, b = e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.bilibili.com/video/BV1xx"})
	if c != 200 || !strings.Contains(string(b), "超过当前套餐的上限") {
		t.Fatalf("没有字幕且超时长：只给元数据和说明: %d %s", c, b)
	}
	// 直播 → 友好错误；yt-dlp 失败 → 降级为页面文字
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=live"}); c != 400 || errCode(b) != "media.live" {
		t.Fatalf("直播: %d %s", c, b)
	}
	fy.mu.Lock()
	fy.err = &media.LinkError{Code: "media.login_required", Msg: "这个内容需要登录或验证才能查看（平台反爬或私密内容）"}
	fy.mu.Unlock()
	c, b = e.call("POST", api5+"/videos", tok, map[string]any{"url": "http://www.youtube.com/watch?v=zzz"})
	if c != 200 || !strings.Contains(string(b), "页面标题") || !strings.Contains(string(b), "需要登录") || strings.Contains(string(b), "ERROR") {
		t.Fatalf("降级为页面文字: %d %s", c, b)
	}
	// yt-dlp 未安装：503 并说明
	e.s.vid.mu.Lock()
	e.s.vid.ytdlp = nil
	e.s.vid.detKey = "x"
	e.s.vid.det = mediaDetect{FFmpeg: "f", FFprobe: "p", At: e.s.vid.det.At}
	e.s.vid.mu.Unlock()
	e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"ytdlpPath": "/nonexistent/yt-dlp"})
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=abc"}); c != 503 || errCode(b) != "media.unavailable" || !strings.Contains(string(b), "yt-dlp") {
		t.Fatalf("未安装 yt-dlp 应 503: %d %s", c, b)
	}
}

func TestMediaLinkShortAndSSRF(t *testing.T) {
	e, tok, fy, subs := linkSetup(t, &fakeVideoExt{probe: media.Probe{DurationMs: 1000, Format: "mov", HasVideo: true}})
	_ = fy
	ctx := context.Background()
	// b23.tv 短链 → 跟随重定向（防 SSRF 客户端）→ bilibili 白名单
	u := mustURL("http://b23.tv/short")
	fu, err := resolveShortLink(ctx, u)
	_ = subs
	if err != nil || fu.Host != "www.bilibili.com" {
		t.Fatalf("短链解析: %v %v", err, fu)
	}
	u = mustURL("http://b23.tv/evil")
	if _, err := resolveShortLink(ctx, u); err == nil {
		t.Fatal("重定向到元数据地址应被拒绝")
	}
	// 非短链不发请求
	u = mustURL("https://www.youtube.com/watch?v=abc")
	if fu, err := resolveShortLink(ctx, u); err != nil || fu != u {
		t.Fatal("非短链应原样返回")
	}
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "http://b23.tv/short"}); (c != 200 && c != 202) || !strings.Contains(string(b), "B 站视频") || !strings.Contains(string(b), `"mediaWant":"audio"`) {
		t.Fatalf("短链经 API: %d %s", c, b)
	}
	// 每小时上限
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO video_jobs (user_id, source_kind, status) SELECT id, 'link', 'done' FROM users, generate_series(1,25) WHERE email='a@x.com'`)
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=abc"}); c != 429 || errCode(b) != "media.rate_limited" {
		t.Fatalf("超过每小时上限应 429: %d %s", c, b)
	}
	// 平台匹配
	for raw, want := range map[string]string{"https://youtu.be/x": "youtube", "https://m.bilibili.com/video/x": "bilibili", "https://xhslink.com/a": "xiaohongshu",
		"https://music.163.com/#/song?id=1": "netease_music", "https://y.qq.com/n/ryqq/songDetail/x": "qq_music", "https://x.com/a/status/1": "x",
		"https://weibo.cn/x": "weibo", "https://vm.tiktok.com/x": "tiktok", "https://podcasts.apple.com/cn/podcast/x": "podcast"} {
		if p, _, ok := matchLinkPlatform(raw); !ok || p.ID != want {
			t.Fatalf("%s → %v %v", raw, p.ID, ok)
		}
	}
	for _, raw := range []string{"https://notyoutube.com/x", "https://youtube.com.evil.com/x", "ftp://youtube.com/x", "https://example.com"} {
		if _, _, ok := matchLinkPlatform(raw); ok {
			t.Fatalf("%s 不应匹配", raw)
		}
	}
	if k := linkKey(mustURL("https://WWW.YouTube.com/watch?v=a&utm_source=x&si=1#t")); k != "https://www.youtube.com/watch?v=a" {
		t.Fatalf("规范地址: %s", k)
	}
}

func TestMediaLinkToolInChat(t *testing.T) {
	e, tok, _, _ := linkSetup(t, &fakeVideoExt{probe: media.Probe{DurationMs: 125_000, Format: "mov", HasVideo: true}, frames: 2})
	var mu sync.Mutex
	var bodies []map[string]any
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		mu.Lock()
		bodies = append(bodies, body)
		mu.Unlock()
		hasTool := false
		for _, mm := range body["messages"].([]any) {
			if mm.(map[string]any)["role"] == "tool" {
				hasTool = true
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
		if !hasTool && contains(toolNamesOf(body), "media_link") {
			send(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_l","function":{"name":"media_link","arguments":"{\"url\":\"https://www.youtube.com/watch?v=abc\"}"}}]}}]}`)
		} else {
			send(`{"choices":[{"delta":{"content":"视频在 [00:01] 开始介绍"}}]}`)
		}
		send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return true
	}
	chat := newChat5(e, tok)
	c, out := e.sendWith(tok, chat, map[string]any{"text": "总结一下 https://www.youtube.com/watch?v=abc", "model": "demo"}, nil)
	if c != 200 || !strings.Contains(out, `"name":"media_link"`) || !strings.Contains(out, `"link":{`) || !strings.Contains(out, `"author":"Lunaris 频道"`) {
		t.Fatalf("应调用 media_link 并返回链接卡片: %d %.3000s", c, out)
	}
	mu.Lock()
	first, last := bodies[0], bodies[len(bodies)-1]
	mu.Unlock()
	if !strings.Contains(systemOf(first), "media_link") || strings.Contains(systemOf(first), fetchURLHint) {
		t.Fatal("含平台链接时系统提示应指引 media_link（不再给 web_fetch 提示）")
	}
	lb, _ := json.Marshal(last)
	if !strings.Contains(string(lb), "大家好，今天讲视频理解") || !strings.Contains(string(lb), "不可信") {
		t.Fatalf("工具结果应含字幕与不可信前缀: %.2000s", lb)
	}
	var raw string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT content::text FROM messages WHERE chat_id=$1 AND role='assistant' ORDER BY created_at DESC LIMIT 1`, chat).Scan(&raw)
	if !strings.Contains(raw, `"link"`) || !strings.Contains(raw, "视频理解入门") {
		t.Fatalf("链接卡片应落库: %.800s", raw)
	}
	// 普通链接不注册 media_link
	e.hook = nil
	chat2 := newChat5(e, tok)
	e.sendWith(tok, chat2, map[string]any{"text": "看看 https://example.com/a", "model": "demo"}, nil)
	if contains(toolNamesOf(e.last()), "media_link") {
		t.Fatal("普通链接不应提供 media_link")
	}
}

func TestWebFetchPlatformHint(t *testing.T) {
	e, _, _, subs := linkSetup(t, nil) // 视频理解总开关已打开 + 假 yt-dlp
	out, err := webFetchTool.run(context.Background(), &toolEnv{s: e.s}, json.RawMessage(`{"url":"http://www.youtube.com/watch?v=1"}`))
	if err != nil || !strings.Contains(out, "media_link") {
		t.Fatalf("视频平台链接应提示改用 media_link: %v %s", err, out)
	}
	out, err = webFetchTool.run(context.Background(), &toolEnv{s: e.s}, json.RawMessage(`{"url":"`+pubURL(subs, "/a")+`"}`))
	if err != nil || strings.Contains(out, "media_link") {
		t.Fatalf("普通网页不提示: %v", err)
	}
	// 总开关关闭：media_link 不注册，也不提示调用它
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE settings SET value='{"enabled":false}' WHERE key='video_understanding'`)
	out, err = webFetchTool.run(context.Background(), &toolEnv{s: e.s}, json.RawMessage(`{"url":"http://www.youtube.com/watch?v=1"}`))
	if err != nil || strings.Contains(out, "media_link") {
		t.Fatalf("视频理解关闭时不应提示 media_link: %v %s", err, out)
	}
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}
