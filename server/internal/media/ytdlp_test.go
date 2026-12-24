package media

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 假 yt-dlp：LUNARIS_FAKE_META 是 -J 的输出；LUNARIS_FAKE_YTERR 非空时把它写到 stderr 并失败；参数追加写进 LUNARIS_FAKE_LOG。
func fakeYtdlp(args []string) int {
	if lp := os.Getenv("LUNARIS_FAKE_LOG"); lp != "" {
		f, _ := os.OpenFile(lp, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, strings.Join(args, " ")+" | HOME="+os.Getenv("HOME"))
		f.Close()
	}
	for _, a := range args {
		if a == "--version" {
			fmt.Println("2026.10.01")
			return 0
		}
	}
	if e := os.Getenv("LUNARIS_FAKE_YTERR"); e != "" {
		fmt.Fprintln(os.Stderr, e)
		return 1
	}
	for i, a := range args {
		if a == "--dump-single-json" {
			fmt.Print(os.Getenv("LUNARIS_FAKE_META"))
			return 0
		}
		if a == "-P" && i+1 < len(args) {
			_ = os.WriteFile(filepath.Join(args[i+1], "input.mp4"), []byte("lowres"), 0o600)
			return 0
		}
	}
	return 3
}

func fakeYt(t *testing.T, meta, yterr string) (YtDlp, string) {
	exe, _ := os.Executable()
	log := filepath.Join(t.TempDir(), "yt.log")
	return YtDlp{Path: exe, TempDir: t.TempDir(), ExtraEnv: []string{"LUNARIS_FAKE_MEDIA=ytdlp", "LUNARIS_FAKE_META=" + meta, "LUNARIS_FAKE_YTERR=" + yterr, "LUNARIS_FAKE_LOG=" + log}}, log
}

func TestYtDlpMetaAndDownload(t *testing.T) {
	ctx := context.Background()
	y, log := fakeYt(t, `{"id":"abc","title":"演讲","uploader":"某频道","duration":125.5,"webpage_url":"https://www.youtube.com/watch?v=abc",
	  "subtitles":{"danmaku":[{"ext":"xml","url":"https://x/d"}],"en":[{"ext":"vtt","url":"https://x/en.vtt"},{"ext":"json3","url":"https://x/en.json3"}]},
	  "automatic_captions":{"zh-Hans":[{"ext":"vtt","url":"https://x/auto.vtt"}]}}`, "")
	if v := y.Version(ctx); v != "2026.10.01" {
		t.Fatalf("版本: %q", v)
	}
	b, err := y.Meta(ctx, "https://www.youtube.com/watch?v=abc", []string{"youtube"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := ParseLinkMeta(b)
	if err != nil || m.Title != "演讲" || m.Author() != "某频道" || m.Duration != 125.5 {
		t.Fatalf("元数据: %v %+v", err, m)
	}
	lang, tr, auto := m.ChooseSubtitle()
	if lang != "en" || tr.Ext != "json3" || auto {
		t.Fatalf("应优先官方字幕的 json3: %s %+v %v", lang, tr, auto)
	}
	p, cleanup, err := y.Download(ctx, "https://www.youtube.com/watch?v=abc", []string{"youtube"}, 600, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); string(b) != "lowres" {
		t.Fatal("下载结果")
	}
	cleanup()
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("清理后临时文件应删除")
	}
	// 固定参数：--ignore-config、白名单提取器、URL 在 -- 之后、HOME 指向临时目录；没有危险选项
	raw, _ := os.ReadFile(log)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if strings.Contains(line, "--version") {
			continue
		}
		if !strings.Contains(line, "--ignore-config") || !strings.Contains(line, "--use-extractors youtube") || !strings.Contains(line, " -- https://") {
			t.Fatalf("参数: %s", line)
		}
		if strings.Contains(line, "HOME= ") || strings.HasSuffix(line, "HOME=") {
			t.Fatalf("HOME 应指向临时目录: %s", line)
		}
		for _, bad := range []string{"--exec", "--cookies", "--netrc", "--batch-file", "--load-info-json", "--external-downloader", "generic", "--plugin-dirs"} {
			if strings.Contains(line, bad) {
				t.Fatalf("不应出现 %s: %s", bad, line)
			}
		}
	}
	if !strings.Contains(string(raw), "duration <= 600") || !strings.Contains(string(raw), "--max-filesize") || !strings.Contains(string(raw), "-o input.%(ext)s") {
		t.Fatalf("下载应带时长过滤、大小上限与固定输出名: %s", raw)
	}
	if _, err := y.Meta(ctx, "https://x", []string{"generic"}); err == nil {
		t.Fatal("generic 提取器应被拒绝")
	}
	if _, err := y.Meta(ctx, "https://x", []string{"youtube;rm"}); err == nil {
		t.Fatal("非法提取器名应被拒绝")
	}
	// 错误分类
	for msg, code := range map[string]string{
		"ERROR: [youtube] abc: Sign in to confirm you're not a bot":             "media.login_required",
		"ERROR: Fresh cookies (not necessarily logged in) are needed":           "media.login_required",
		"ERROR: The uploader has not made this video available in your country": "media.geo_blocked",
		"ERROR: Unsupported URL: https://x":                                     "media.unsupported_site",
		"ERROR: something odd happened":                                         "media.extract_failed",
	} {
		bad, _ := fakeYt(t, "", msg)
		_, err := bad.Meta(ctx, "https://x", []string{"youtube"})
		le, ok := err.(*LinkError)
		if !ok || le.Code != code || strings.Contains(le.Msg, "ERROR") {
			t.Fatalf("%q → %v", msg, err)
		}
	}
	if _, err := (YtDlp{}).Meta(ctx, "https://x", []string{"youtube"}); err.(*LinkError).Code != "media.unavailable" {
		t.Fatal("未安装")
	}
}

func TestParseSubtitles(t *testing.T) {
	vtt := "WEBVTT\n\n00:00:01.000 --> 00:00:03.500\n<c>你好</c>\n\n00:00:03.500 --> 00:00:05.000\n你好\n\n01:02.000 --> 01:04.250\n第二句\n"
	c := ParseSubtitles([]byte(vtt), "vtt")
	if len(c) != 2 || c[0].Text != "你好" || c[0].E != 5000 || c[1].S != 62000 || c[1].E != 64250 {
		t.Fatalf("vtt: %+v", c)
	}
	srt := "1\n00:00:01,000 --> 00:00:02,000\nhello\nworld\n\n2\n00:00:02,500 --> 00:00:03,000\nbye\n"
	if c := ParseSubtitles([]byte(srt), "srt"); len(c) != 2 || c[0].Text != "hello world" {
		t.Fatalf("srt: %+v", c)
	}
	j3 := `{"events":[{"tStartMs":0,"dDurationMs":1500,"segs":[{"utf8":"a "},{"utf8":"b"}]},{"tStartMs":1500,"dDurationMs":100,"segs":[{"utf8":"\n"}]}]}`
	if c := ParseSubtitles([]byte(j3), "json3"); len(c) != 1 || c[0].Text != "a b" || c[0].E != 1500 {
		t.Fatalf("json3: %+v", c)
	}
	bj := `{"body":[{"from":1.5,"to":3,"content":"弹幕外的字幕"}]}`
	if c := ParseSubtitles([]byte(bj), "json"); len(c) != 1 || c[0].S != 1500 {
		t.Fatalf("bilibili json: %+v", c)
	}
	m := &LinkMeta{AutoCaptions: map[string][]SubTrack{"fr": {{Ext: "vtt", URL: "u"}}, "en-orig": {{Ext: "vtt", URL: "o"}}}}
	if l, tr, auto := m.ChooseSubtitle(); l != "en-orig" || tr.URL != "o" || !auto {
		t.Fatalf("自动字幕优先原始语言: %s %v", l, auto)
	}
	m = &LinkMeta{AutoCaptions: map[string][]SubTrack{"fr": {{Ext: "vtt", URL: "u"}}}}
	if _, tr, _ := m.ChooseSubtitle(); tr != nil {
		t.Fatal("自动字幕里没有偏好语言时不选机翻语种")
	}
}
