package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image/jpeg"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Error 是给用户看的处理失败原因（中文，不含路径与 ffmpeg 原文）。
type Error struct {
	Code string // video.unsupported_format | video.too_long | video.no_streams | video.too_large | video.process_failed | video.timeout | video.unavailable
	Msg  string
}

func (e *Error) Error() string { return e.Code + ": " + e.Msg }

func fail(code, msg string) *Error { return &Error{Code: code, Msg: msg} }

// AsError 取出 *Error；其它错误按“处理失败”返回。
func AsError(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if errors.Is(err, errTimeout) || errors.Is(err, context.DeadlineExceeded) {
		return fail("video.timeout", "视频处理超时，请换一个更短的视频再试")
	}
	return fail("video.process_failed", "视频处理失败，文件可能已损坏或格式不受支持")
}

// allowedDemuxers：只接受常见的音视频容器（ffprobe 的 format_name 里任一项命中即可）。
// 播放列表 / 拼接 / 图片序列等可能引用其它文件或网络地址的格式一律拒绝（hls、concat、image2、tee、data…）。
var allowedDemuxers = []string{"mov", "mp4", "m4a", "matroska", "webm", "avi", "flv", "mpegts", "mpeg", "mp3", "wav", "ogg", "flac", "aac"}

// formatWhitelist 传给 -format_whitelist（ffmpeg 按逗号分隔匹配解复用器名的任一项）。
var formatWhitelist = "mov,matroska,avi,flv,mpegts,mpeg,mp3,wav,ogg,flac,aac"

// Probe 是 ffprobe 的探测结果。
type Probe struct {
	DurationMs int64  `json:"durationMs"`
	Format     string `json:"format"` // 选用的解复用器（-f 的值）
	Width      int    `json:"width,omitempty"`
	Height     int    `json:"height,omitempty"`
	VideoCodec string `json:"videoCodec,omitempty"`
	AudioCodec string `json:"audioCodec,omitempty"`
	HasVideo   bool   `json:"hasVideo"`
	HasAudio   bool   `json:"hasAudio"`
	SizeBytes  int64  `json:"sizeBytes"`
}

// Options 是一次处理的参数；零值字段取默认。
type Options struct {
	MaxDurationMs  int64   // 时长上限（0 = 不限）；超过返回 video.too_long
	MaxFrames      int     // 关键帧上限，默认 32，夹到 1–96
	LongEdge       int     // 帧长边像素，默认 768，夹到 160–1920
	SegmentSec     int     // 音轨分段秒数，默认 600（10 分钟，16kHz 单声道 32kbps 约 2.4MB，远低于听写 25MB 上限）
	SceneThreshold float64 // 场景检测阈值，默认 0.3；<0 关闭场景检测（只均匀采样）
	MaxInputBytes  int64   // 输入大小上限，默认 2GB
	SkipAudio      bool
	SkipFrames     bool
	// OnProbe 在探测之后、重活开始之前调用（调用方据此按时长做套餐 / 余额检查）；返回错误则中止
	OnProbe func(Probe) error
	// OnProgress 报告阶段与进度（0–100），可为 nil
	OnProgress func(stage string, pct int)
}

func (o Options) norm() Options {
	if o.MaxFrames <= 0 {
		o.MaxFrames = 32
	}
	o.MaxFrames = min(max(o.MaxFrames, 1), 96)
	if o.LongEdge <= 0 {
		o.LongEdge = 768
	}
	o.LongEdge = min(max(o.LongEdge, 160), 1920)
	if o.SegmentSec <= 0 {
		o.SegmentSec = 600
	}
	o.SegmentSec = min(max(o.SegmentSec, 30), 1200)
	if o.SceneThreshold == 0 {
		o.SceneThreshold = 0.3
	}
	if o.MaxInputBytes <= 0 {
		o.MaxInputBytes = 2 << 30
	}
	return o
}

// AudioSegment 是一段抽出来的音轨（m4a / AAC，16kHz 单声道）。
type AudioSegment struct {
	Index   int    `json:"index"`
	StartMs int64  `json:"startMs"`
	DurMs   int64  `json:"durMs"`
	Name    string `json:"name"`
	Data    []byte `json:"-"`
}

// Frame 是一张关键帧（JPEG）。
type Frame struct {
	Index int    `json:"n"`
	TMs   int64  `json:"t"`
	W     int    `json:"w"`
	H     int    `json:"h"`
	Scene bool   `json:"scene,omitempty"` // 来自场景切换（否则来自均匀采样）
	Data  []byte `json:"-"`
}

// Result 是一次处理的全部产物。
type Result struct {
	Probe    Probe          `json:"probe"`
	Audio    []AudioSegment `json:"audio"`
	Frames   []Frame        `json:"frames"`
	Warnings []string       `json:"warnings,omitempty"`
}

// Detect 检测 ffmpeg / ffprobe 是否可用，返回各自的版本行（不可用时为空）。
func (t Tools) Detect(ctx context.Context) (ffmpegVer, ffprobeVer string) {
	if t.FFmpeg != "" {
		if out, _, err := t.run(ctx, t.FFmpeg, []string{"-hide_banner", "-version"}, "", 8*time.Second, 4096, 4096); err == nil {
			ffmpegVer = firstLine(out)
			if ffmpegVer == "" {
				ffmpegVer = "ffmpeg"
			}
		}
	}
	if t.FFprobe != "" {
		if out, _, err := t.run(ctx, t.FFprobe, []string{"-hide_banner", "-version"}, "", 8*time.Second, 4096, 4096); err == nil {
			ffprobeVer = firstLine(out)
			if ffprobeVer == "" {
				ffprobeVer = "ffprobe"
			}
		}
	}
	return
}

// Extract 把 src 写进一个新的临时目录，依次探测、抽音轨、抽帧，返回内存里的产物；临时目录在返回前删除。
func (t Tools) Extract(ctx context.Context, src io.Reader, opts Options) (*Result, error) {
	opts = opts.norm()
	if t.FFmpeg == "" || t.FFprobe == "" {
		return nil, fail("video.unavailable", "服务器没有可用的视频处理组件")
	}
	dir, err := os.MkdirTemp(t.TempDir, "lunaris-media-")
	if err != nil {
		return nil, fail("video.process_failed", "视频处理失败（无法创建临时目录）")
	}
	defer os.RemoveAll(dir)
	in := filepath.Join(dir, "input")
	f, err := os.OpenFile(in, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fail("video.process_failed", "视频处理失败（无法写入临时文件）")
	}
	n, err := io.Copy(f, io.LimitReader(src, opts.MaxInputBytes+1))
	_ = f.Close()
	if err != nil {
		return nil, fail("video.process_failed", "视频处理失败（读取原件出错）")
	}
	if n > opts.MaxInputBytes {
		return nil, fail("video.too_large", fmt.Sprintf("视频文件超过 %dMB 的处理上限", opts.MaxInputBytes>>20))
	}
	if n == 0 {
		return nil, fail("video.unsupported_format", "视频文件为空")
	}
	progress := func(stage string, pct int) {
		if opts.OnProgress != nil {
			opts.OnProgress(stage, min(max(pct, 0), 100))
		}
	}
	progress("probe", 2)
	p, err := t.probe(ctx, dir)
	if err != nil {
		return nil, err
	}
	p.SizeBytes = n
	if opts.MaxDurationMs > 0 && p.DurationMs > opts.MaxDurationMs {
		return nil, fail("video.too_long", fmt.Sprintf("视频时长 %s 超过当前套餐的上限 %s", fmtDur(p.DurationMs), fmtDur(opts.MaxDurationMs)))
	}
	if opts.OnProbe != nil {
		if err := opts.OnProbe(p); err != nil {
			return nil, err
		}
	}
	res := &Result{Probe: p, Audio: []AudioSegment{}, Frames: []Frame{}}
	if p.HasAudio && !opts.SkipAudio {
		progress("audio", 10)
		segs, err := t.audioSegments(ctx, dir, p, opts, func(i, total int) { progress("audio", 10+40*i/max(total, 1)) })
		if err != nil {
			return nil, err
		}
		res.Audio = segs
	}
	if p.HasVideo && !opts.SkipFrames {
		progress("frames", 50)
		frames, warn, err := t.frames(ctx, dir, p, opts, func(i, total int) { progress("frames", 50+48*i/max(total, 1)) })
		if err != nil {
			return nil, err
		}
		res.Frames = frames
		res.Warnings = append(res.Warnings, warn...)
	}
	progress("frames", 100)
	return res, nil
}

// inputArgs 是所有读输入的调用共用的输入选项：只允许本地文件协议与白名单容器，固定解复用器。
func inputArgs(format string) []string {
	a := []string{"-protocol_whitelist", "file", "-format_whitelist", formatWhitelist}
	if format != "" {
		a = append(a, "-f", format)
	}
	return a
}

type ffprobeOut struct {
	Format struct {
		FormatName string `json:"format_name"`
		Duration   string `json:"duration"`
	} `json:"format"`
	Streams []struct {
		CodecType   string            `json:"codec_type"`
		CodecName   string            `json:"codec_name"`
		Width       int               `json:"width"`
		Height      int               `json:"height"`
		Duration    string            `json:"duration"`
		Tags        map[string]string `json:"tags"`
		Disposition map[string]int    `json:"disposition"`
	} `json:"streams"`
}

func (t Tools) probe(ctx context.Context, dir string) (Probe, error) {
	args := append([]string{"-v", "error", "-hide_banner"}, inputArgs("")...)
	args = append(args, "-print_format", "json", "-show_format", "-show_streams", "-i", "input")
	out, _, err := t.run(ctx, t.FFprobe, args, dir, 30*time.Second, 1<<20, 0)
	if errors.Is(err, errTimeout) {
		return Probe{}, fail("video.timeout", "读取视频信息超时")
	}
	var po ffprobeOut
	if err != nil || json.Unmarshal(out, &po) != nil {
		return Probe{}, fail("video.unsupported_format", "无法识别的视频格式，请使用 mp4、mov、webm、mkv 等常见格式")
	}
	var p Probe
	for _, name := range strings.Split(po.Format.FormatName, ",") {
		if slices.Contains(allowedDemuxers, strings.TrimSpace(name)) {
			p.Format = strings.SplitN(po.Format.FormatName, ",", 2)[0]
			break
		}
	}
	if p.Format == "" {
		return Probe{}, fail("video.unsupported_format", "不支持的视频格式，请使用 mp4、mov、webm、mkv 等常见格式")
	}
	if d, e := strconv.ParseFloat(strings.TrimSpace(po.Format.Duration), 64); e == nil && d > 0 && !math.IsInf(d, 0) {
		p.DurationMs = int64(d * 1000)
	}
	for _, s := range po.Streams {
		switch s.CodecType {
		case "video":
			if s.Disposition["attached_pic"] == 1 || p.HasVideo { // 音频文件的封面图不算视频
				continue
			}
			p.HasVideo, p.VideoCodec, p.Width, p.Height = true, s.CodecName, s.Width, s.Height
			if p.DurationMs == 0 {
				if d, e := strconv.ParseFloat(s.Duration, 64); e == nil && d > 0 {
					p.DurationMs = int64(d * 1000)
				}
			}
		case "audio":
			if !p.HasAudio {
				p.HasAudio, p.AudioCodec = true, s.CodecName
				if p.DurationMs == 0 {
					if d, e := strconv.ParseFloat(s.Duration, 64); e == nil && d > 0 {
						p.DurationMs = int64(d * 1000)
					}
				}
			}
		}
	}
	if !p.HasVideo && !p.HasAudio {
		return Probe{}, fail("video.no_streams", "文件里没有可处理的画面或声音")
	}
	if p.DurationMs <= 0 {
		return Probe{}, fail("video.unsupported_format", "无法读取视频时长，文件可能已损坏")
	}
	return p, nil
}

func secs(ms int64) string { return strconv.FormatFloat(float64(ms)/1000, 'f', 3, 64) }

// audioSegments 按 SegmentSec 切段抽音轨：16kHz 单声道 AAC 32kbps，每段单独调用一次 ffmpeg（-ss 在 -i 前快速定位）。
func (t Tools) audioSegments(ctx context.Context, dir string, p Probe, o Options, step func(i, total int)) ([]AudioSegment, error) {
	segMs := int64(o.SegmentSec) * 1000
	total := int((p.DurationMs + segMs - 1) / segMs)
	var out []AudioSegment
	for i := 0; i < total; i++ {
		start := int64(i) * segMs
		dur := min(segMs, p.DurationMs-start)
		if dur < 300 { // 末尾不足 0.3 秒的尾巴丢掉
			break
		}
		name := fmt.Sprintf("seg_%03d.m4a", i)
		args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-threads", t.threads()}
		args = append(args, "-ss", secs(start), "-t", secs(dur))
		args = append(args, inputArgs(p.Format)...)
		args = append(args, "-i", "input", "-map", "0:a:0", "-vn", "-sn", "-dn", "-ac", "1", "-ar", "16000", "-c:a", "aac", "-b:a", "32k",
			"-fs", strconv.Itoa(24<<20), name)
		_, _, err := t.run(ctx, t.FFmpeg, args, dir, 3*time.Minute, 0, 0)
		if err != nil {
			if errors.Is(err, errTimeout) {
				return nil, fail("video.timeout", "抽取音轨超时")
			}
			return nil, fail("video.process_failed", "抽取音轨失败，文件可能已损坏")
		}
		b, rerr := readCapped(filepath.Join(dir, name), 25<<20)
		if rerr != nil || len(b) == 0 {
			return nil, fail("video.process_failed", "抽取音轨失败")
		}
		_ = os.Remove(filepath.Join(dir, name))
		out = append(out, AudioSegment{Index: i, StartMs: start, DurMs: dur, Name: name, Data: b})
		step(i+1, total)
	}
	return out, nil
}

var ptsRe = regexp.MustCompile(`pts_time:\s*([0-9]+(?:\.[0-9]+)?)`)

// sceneTimes 用 select='gt(scene,x)' + showinfo 找场景切换的时间点（先降到每秒 2 帧再算，省 CPU）。
func (t Tools) sceneTimes(ctx context.Context, dir string, p Probe, o Options) []int64 {
	if o.SceneThreshold < 0 {
		return nil
	}
	vf := fmt.Sprintf("fps=2,select='gt(scene\\,%s)',showinfo", strconv.FormatFloat(o.SceneThreshold, 'f', 2, 64))
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "info", "-threads", t.threads()}
	args = append(args, inputArgs(p.Format)...)
	args = append(args, "-i", "input", "-map", "0:v:0", "-an", "-sn", "-dn", "-vf", vf, "-f", "null", "-")
	timeout := time.Duration(p.DurationMs/2)*time.Millisecond + time.Minute
	timeout = min(timeout, 30*time.Minute)
	_, stderr, err := t.run(ctx, t.FFmpeg, args, dir, timeout, 0, 2<<20)
	if err != nil && len(stderr) == 0 {
		return nil
	}
	var ts []int64
	for _, m := range ptsRe.FindAllSubmatch(stderr, -1) {
		if f, e := strconv.ParseFloat(string(m[1]), 64); e == nil {
			ts = append(ts, int64(f*1000))
		}
		if len(ts) > 2000 {
			break
		}
	}
	return ts
}

// FramePick 是一个计划抽帧的时间点。
type FramePick struct {
	T     int64
	Scene bool
}

// PlanFrames 合并场景切换点与均匀采样点：排序、按最小间隔去重，超过上限时等距挑选。导出给测试。
func PlanFrames(durMs int64, scenes []int64, maxFrames int) []FramePick {
	if durMs <= 0 || maxFrames <= 0 {
		return nil
	}
	var all []FramePick
	for i := 0; i < maxFrames; i++ {
		all = append(all, FramePick{T: int64((float64(i) + 0.5) * float64(durMs) / float64(maxFrames))})
	}
	for _, s := range scenes {
		if s >= 0 && s < durMs {
			all = append(all, FramePick{T: s, Scene: true})
		}
	}
	slices.SortStableFunc(all, func(a, b FramePick) int {
		switch {
		case a.T < b.T:
			return -1
		case a.T > b.T:
			return 1
		case a.Scene && !b.Scene:
			return -1
		case b.Scene && !a.Scene:
			return 1
		}
		return 0
	})
	gap := max(int64(1000), durMs/int64(maxFrames*2))
	var dedup []FramePick
	for _, p := range all {
		if n := len(dedup); n > 0 && p.T-dedup[n-1].T < gap {
			if p.Scene && !dedup[n-1].Scene { // 场景切换点优先于均匀点
				dedup[n-1] = p
			}
			continue
		}
		dedup = append(dedup, p)
	}
	if len(dedup) <= maxFrames {
		return dedup
	}
	out := make([]FramePick, 0, maxFrames)
	for i := 0; i < maxFrames; i++ {
		out = append(out, dedup[i*len(dedup)/maxFrames])
	}
	return out
}

func (t Tools) frames(ctx context.Context, dir string, p Probe, o Options, step func(i, total int)) ([]Frame, []string, error) {
	var warn []string
	scenes := t.sceneTimes(ctx, dir, p, o)
	plan := PlanFrames(p.DurationMs, scenes, o.MaxFrames)
	le := strconv.Itoa(o.LongEdge)
	scale := "scale='if(gt(iw,ih),min(" + le + ",iw),-2)':'if(gt(iw,ih),-2,min(" + le + ",ih))'"
	var out []Frame
	fails := 0
	for i, pk := range plan {
		name := fmt.Sprintf("frame_%03d.jpg", i)
		args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-threads", t.threads(), "-ss", secs(pk.T)}
		args = append(args, inputArgs(p.Format)...)
		args = append(args, "-i", "input", "-map", "0:v:0", "-an", "-sn", "-dn", "-frames:v", "1", "-vf", scale, "-q:v", "5",
			"-fs", strconv.Itoa(4<<20), name)
		_, _, err := t.run(ctx, t.FFmpeg, args, dir, 45*time.Second, 0, 0)
		if ctx.Err() != nil {
			return nil, nil, fail("video.timeout", "抽取画面超时")
		}
		b, rerr := readCapped(filepath.Join(dir, name), 4<<20)
		_ = os.Remove(filepath.Join(dir, name))
		if err != nil || rerr != nil || len(b) == 0 {
			fails++
			continue
		}
		f := Frame{Index: len(out), TMs: pk.T, Scene: pk.Scene, Data: b}
		if cfg, e := jpeg.DecodeConfig(bytes.NewReader(b)); e == nil {
			f.W, f.H = cfg.Width, cfg.Height
		} else {
			fails++
			continue
		}
		out = append(out, f)
		step(i+1, len(plan))
	}
	if len(out) == 0 && len(plan) > 0 {
		return nil, nil, fail("video.process_failed", "无法从视频中抽取画面，文件可能已损坏")
	}
	if fails > 0 {
		warn = append(warn, fmt.Sprintf("有 %d 个时间点的画面抽取失败，已跳过", fails))
	}
	return out, warn, nil
}

func readCapped(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errors.New("output too large")
	}
	return b, nil
}

// fmtDur 把毫秒格式化成 m:ss 或 h:mm:ss。
func fmtDur(ms int64) string { return FormatTS(ms) }

// FormatTS 把毫秒格式化为 mm:ss（超过 1 小时为 h:mm:ss），用于时间戳展示。
func FormatTS(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	s := ms / 1000
	h, m, sec := s/3600, (s%3600)/60, s%60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, sec)
	}
	return fmt.Sprintf("%02d:%02d", m, sec)
}

// ProbeReader 只做探测：把 src 写进临时目录跑一次 ffprobe（容器白名单同 Extract），返回后删除临时目录。
func (t Tools) ProbeReader(ctx context.Context, src io.Reader, maxBytes int64) (Probe, error) {
	if t.FFprobe == "" {
		return Probe{}, fail("video.unavailable", "服务器没有可用的视频处理组件")
	}
	if maxBytes <= 0 {
		maxBytes = 2 << 30
	}
	dir, err := os.MkdirTemp(t.TempDir, "lunaris-probe-")
	if err != nil {
		return Probe{}, fail("video.process_failed", "视频处理失败（无法创建临时目录）")
	}
	defer os.RemoveAll(dir)
	f, err := os.OpenFile(filepath.Join(dir, "input"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return Probe{}, fail("video.process_failed", "视频处理失败（无法写入临时文件）")
	}
	n, err := io.Copy(f, io.LimitReader(src, maxBytes+1))
	_ = f.Close()
	if err != nil || n == 0 {
		return Probe{}, fail("video.unsupported_format", "视频文件为空或无法读取")
	}
	if n > maxBytes {
		return Probe{}, fail("video.too_large", fmt.Sprintf("视频文件超过 %dMB 的处理上限", maxBytes>>20))
	}
	p, err := t.probe(ctx, dir)
	p.SizeBytes = n
	return p, err
}
