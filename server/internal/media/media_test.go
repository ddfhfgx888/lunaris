package media

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 假 ffmpeg / ffprobe：测试二进制带上 LUNARIS_FAKE_MEDIA=1 被当作外部命令调用时，按参数模拟输出。
// LUNARIS_FAKE_PROBE：ffprobe 要输出的 JSON；LUNARIS_FAKE_LOG：把每次调用的参数追加写进这个文件；
// LUNARIS_FAKE_FAIL=frames|audio|probe|sleep：模拟失败 / 卡住。
func TestMain(m *testing.M) {
	if os.Getenv("LUNARIS_FAKE_MEDIA") == "1" {
		os.Exit(fakeMain(os.Args[1:]))
	}
	if os.Getenv("LUNARIS_FAKE_MEDIA") == "ytdlp" {
		os.Exit(fakeYtdlp(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func fakeMain(args []string) int {
	if lp := os.Getenv("LUNARIS_FAKE_LOG"); lp != "" {
		f, _ := os.OpenFile(lp, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	has := func(a string) bool {
		for _, x := range args {
			if x == a {
				return true
			}
		}
		return false
	}
	failMode := os.Getenv("LUNARIS_FAKE_FAIL")
	if failMode == "sleep" && !has("-version") {
		time.Sleep(10 * time.Second)
	}
	switch {
	case has("-version"):
		fmt.Println("ffmpeg version 7.1-fake Copyright (c) the FFmpeg developers")
		return 0
	case has("-show_format"):
		if failMode == "probe" {
			return 1
		}
		fmt.Print(os.Getenv("LUNARIS_FAKE_PROBE"))
		return 0
	case has("null"):
		fmt.Fprintln(os.Stderr, "[Parsed_showinfo_2 @ 0x1] n:   0 pts:   2 pts_time:1.5 duration:1")
		fmt.Fprintln(os.Stderr, "[Parsed_showinfo_2 @ 0x1] n:   1 pts:  14 pts_time:7.25 duration:1")
		return 0
	}
	out := args[len(args)-1]
	if strings.ContainsAny(out, `/\`) {
		fmt.Fprintln(os.Stderr, "fake: output must be relative")
		return 2
	}
	switch {
	case strings.HasSuffix(out, ".m4a"):
		if failMode == "audio" {
			return 1
		}
		_ = os.WriteFile(out, []byte("fake-m4a-"+out), 0o600)
	case strings.HasSuffix(out, ".jpg"):
		if failMode == "frames" {
			return 1
		}
		img := image.NewRGBA(image.Rect(0, 0, 64, 36))
		img.Set(1, 1, color.White)
		var b bytes.Buffer
		_ = jpeg.Encode(&b, img, nil)
		_ = os.WriteFile(out, b.Bytes(), 0o600)
	default:
		return 3
	}
	return 0
}

const probeMP4 = `{"format":{"format_name":"mov,mp4,m4a,3gp,3g2,mj2","duration":"72.500"},
 "streams":[{"codec_type":"video","codec_name":"h264","width":1280,"height":720},{"codec_type":"audio","codec_name":"aac"}]}`

func fakeTools(t *testing.T, probe, failMode string) (Tools, string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "calls.log")
	tmp := t.TempDir()
	return Tools{FFmpeg: exe, FFprobe: exe, TempDir: tmp, ExtraEnv: []string{
		"LUNARIS_FAKE_MEDIA=1", "LUNARIS_FAKE_PROBE=" + probe, "LUNARIS_FAKE_LOG=" + log, "LUNARIS_FAKE_FAIL=" + failMode,
	}}, log
}

func calls(t *testing.T, log string) []string {
	b, _ := os.ReadFile(log)
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func TestExtractWithFakeFFmpeg(t *testing.T) {
	tools, log := fakeTools(t, probeMP4, "")
	var stages []string
	res, err := tools.Extract(context.Background(), strings.NewReader("fake video bytes"), Options{
		MaxFrames: 6, SegmentSec: 30, OnProgress: func(s string, p int) { stages = append(stages, s) },
		OnProbe: func(p Probe) error {
			if p.DurationMs != 72500 || p.Format != "mov" || !p.HasVideo || !p.HasAudio || p.Width != 1280 {
				t.Errorf("探测结果不对: %+v", p)
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	// 72.5 秒、每段 30 秒 → 3 段，偏移 0 / 30 / 60 秒
	if len(res.Audio) != 3 || res.Audio[1].StartMs != 30000 || res.Audio[2].DurMs != 12500 || !bytes.HasPrefix(res.Audio[0].Data, []byte("fake-m4a")) {
		t.Fatalf("音轨分段不对: %+v", res.Audio)
	}
	if len(res.Frames) == 0 || len(res.Frames) > 6 || res.Frames[0].W != 64 || res.Frames[0].H != 36 {
		t.Fatalf("帧不对: %d %+v", len(res.Frames), res.Frames)
	}
	sceneSeen := false
	for _, f := range res.Frames {
		if f.Scene {
			sceneSeen = true
		}
	}
	if !sceneSeen {
		t.Fatal("场景切换点应被采用")
	}
	// 每一次读输入的调用都必须带协议白名单、容器白名单；ffmpeg 调用固定解复用器
	for _, c := range calls(t, log) {
		if strings.Contains(c, "-version") {
			continue
		}
		if !strings.Contains(c, "-protocol_whitelist file") || !strings.Contains(c, "-format_whitelist") || !strings.Contains(c, "-i input") {
			t.Fatalf("调用缺少安全参数: %s", c)
		}
		if !strings.Contains(c, "-show_format") && !strings.Contains(c, "-f mov") {
			t.Fatalf("ffmpeg 调用应固定解复用器: %s", c)
		}
		for _, bad := range []string{"http", "concat", "-exec"} {
			if strings.Contains(c, bad) {
				t.Fatalf("出现不该有的参数 %q: %s", bad, c)
			}
		}
	}
	// 临时目录用后即删
	if ents, _ := os.ReadDir(tools.TempDir); len(ents) != 0 {
		t.Fatalf("临时目录未清理: %v", ents)
	}
	if len(stages) == 0 {
		t.Fatal("应报告进度")
	}
}

func TestExtractLimitsAndErrors(t *testing.T) {
	ctx := context.Background()
	tools, _ := fakeTools(t, probeMP4, "")
	if _, err := tools.Extract(ctx, strings.NewReader("x"), Options{MaxDurationMs: 60_000}); AsError(err).Code != "video.too_long" {
		t.Fatalf("超时长应 video.too_long: %v", err)
	}
	stop := errors.New("余额不足")
	if _, err := tools.Extract(ctx, strings.NewReader("x"), Options{OnProbe: func(Probe) error { return stop }}); !errors.Is(err, stop) {
		t.Fatalf("OnProbe 的错误应原样返回: %v", err)
	}
	if _, err := tools.Extract(ctx, strings.NewReader("0123456789"), Options{MaxInputBytes: 4}); AsError(err).Code != "video.too_large" {
		t.Fatalf("超大应 video.too_large: %v", err)
	}
	if _, err := tools.Extract(ctx, strings.NewReader(""), Options{}); AsError(err).Code != "video.unsupported_format" {
		t.Fatalf("空文件: %v", err)
	}
	hls, _ := fakeTools(t, `{"format":{"format_name":"hls","duration":"10"},"streams":[{"codec_type":"video"}]}`, "")
	if _, err := hls.Extract(ctx, strings.NewReader("#EXTM3U"), Options{}); AsError(err).Code != "video.unsupported_format" {
		t.Fatalf("hls 应被拒: %v", err)
	}
	img2, _ := fakeTools(t, `{"format":{"format_name":"image2","duration":"1"},"streams":[{"codec_type":"video"}]}`, "")
	if _, err := img2.Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.unsupported_format" {
		t.Fatalf("image2 应被拒: %v", err)
	}
	broken, _ := fakeTools(t, "", "probe")
	if _, err := broken.Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.unsupported_format" {
		t.Fatalf("探测失败: %v", err)
	}
	noDur, _ := fakeTools(t, `{"format":{"format_name":"matroska,webm"},"streams":[{"codec_type":"video"}]}`, "")
	if _, err := noDur.Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.unsupported_format" {
		t.Fatalf("无时长: %v", err)
	}
	none, _ := fakeTools(t, `{"format":{"format_name":"matroska,webm","duration":"3"},"streams":[{"codec_type":"subtitle"}]}`, "")
	if _, err := none.Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.no_streams" {
		t.Fatalf("没有音视频流: %v", err)
	}
	ff, _ := fakeTools(t, probeMP4, "frames")
	if _, err := ff.Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.process_failed" {
		t.Fatalf("抽帧全部失败: %v", err)
	}
	af, _ := fakeTools(t, probeMP4, "audio")
	if _, err := af.Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.process_failed" {
		t.Fatalf("抽音轨失败: %v", err)
	}
	// 音频文件（封面图不算画面）：只抽音轨不抽帧
	audioOnly, _ := fakeTools(t, `{"format":{"format_name":"mp3","duration":"4"},"streams":[{"codec_type":"audio","codec_name":"mp3"},{"codec_type":"video","disposition":{"attached_pic":1}}]}`, "")
	res, err := audioOnly.Extract(ctx, strings.NewReader("x"), Options{})
	if err != nil || len(res.Frames) != 0 || len(res.Audio) != 1 || res.Probe.HasVideo {
		t.Fatalf("纯音频: %v %+v", err, res)
	}
	// 超时：子进程被杀，返回 video.timeout
	slow, _ := fakeTools(t, probeMP4, "sleep")
	tctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if _, err := slow.Extract(tctx, strings.NewReader("x"), Options{}); err == nil {
		t.Fatal("应超时失败")
	}
	// 没有配置命令
	if _, err := (Tools{}).Extract(ctx, strings.NewReader("x"), Options{}); AsError(err).Code != "video.unavailable" {
		t.Fatalf("未配置: %v", err)
	}
}

func TestDetect(t *testing.T) {
	tools, _ := fakeTools(t, "", "")
	a, b := tools.Detect(context.Background())
	if !strings.Contains(a, "ffmpeg version") || b == "" {
		t.Fatalf("检测: %q %q", a, b)
	}
	a, b = (Tools{FFmpeg: filepath.Join(t.TempDir(), "nope"), FFprobe: ""}).Detect(context.Background())
	if a != "" || b != "" {
		t.Fatal("不存在的命令应检测为不可用")
	}
}

func TestPlanFrames(t *testing.T) {
	p := PlanFrames(60_000, nil, 4)
	if len(p) != 4 || p[0].T != 7500 || p[3].T != 52500 {
		t.Fatalf("均匀采样: %+v", p)
	}
	p = PlanFrames(60_000, []int64{7600, 30_000, 30_100, 70_000}, 4)
	scene := 0
	for _, x := range p {
		if x.Scene {
			scene++
		}
		if x.T >= 60_000 {
			t.Fatal("超出时长的场景点应丢弃")
		}
	}
	if len(p) != 4 || scene == 0 {
		t.Fatalf("合并: %+v", p)
	}
	if PlanFrames(0, nil, 4) != nil {
		t.Fatal("零时长")
	}
	many := make([]int64, 300)
	for i := range many {
		many[i] = int64(i) * 2000
	}
	if got := PlanFrames(600_000, many, 32); len(got) != 32 {
		t.Fatalf("上限: %d", len(got))
	}
	if FormatTS(65_000) != "01:05" || FormatTS(3_725_000) != "1:02:05" {
		t.Fatal("时间戳格式")
	}
}

// 真实 ffmpeg 的全链路：本机装了 ffmpeg / ffprobe 才跑，现生成几秒的小视频，测完删除。
func TestRealFFmpeg(t *testing.T) {
	ff, err1 := exec.LookPath("ffmpeg")
	fp, err2 := exec.LookPath("ffprobe")
	if err1 != nil || err2 != nil {
		t.Skip("本机没有 ffmpeg / ffprobe，跳过真实全链路测试")
	}
	dir := t.TempDir()
	src := filepath.Join(dir, "t.mp4")
	gen := exec.Command(ff, "-hide_banner", "-loglevel", "error", "-f", "lavfi", "-i", "testsrc=size=320x240:rate=10:duration=4",
		"-f", "lavfi", "-i", "sine=frequency=440:duration=4", "-shortest", "-c:v", "mpeg4", "-c:a", "aac", src)
	if out, err := gen.CombinedOutput(); err != nil {
		t.Skipf("生成测试视频失败（ffmpeg 构建可能缺少编码器）：%v %s", err, out)
	}
	f, _ := os.Open(src)
	defer f.Close()
	res, err := Tools{FFmpeg: ff, FFprobe: fp, TempDir: dir}.Extract(context.Background(), f, Options{MaxFrames: 4})
	if err != nil {
		t.Fatal(err)
	}
	if res.Probe.DurationMs < 3500 || len(res.Audio) != 1 || len(res.Frames) == 0 || res.Frames[0].W != 320 {
		t.Fatalf("真实处理结果: %+v", res.Probe)
	}
}
