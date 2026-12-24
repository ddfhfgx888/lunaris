package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// YtDlp 是管理员安装的 yt-dlp（Unlicense）。只用本文件里的固定参数集合调用：
//   - 绝不透传用户提供的参数；链接放在 "--" 之后，不可能被当成选项；
//   - --ignore-config（不读任何配置文件），HOME / XDG_* 指向一次性的空临时目录（不加载用户目录下的插件、配置、缓存、netrc）；
//   - 只用调用方给的白名单提取器（--use-extractors），generic 永远不在其中；
//   - 不用 --exec / --exec-before-download / --netrc-cmd / --load-info-json / --batch-file / --external-downloader / --cookies* / --plugin-dirs；
//   - 输出模板固定为临时目录下的 input.%(ext)s；有超时、--max-filesize、--match-filter 时长上限；临时目录用后即删。
type YtDlp struct {
	Path     string
	TempDir  string
	ExtraEnv []string // 仅测试用
}

func (y YtDlp) tools(home string) Tools {
	env := append([]string{}, y.ExtraEnv...)
	if home != "" {
		env = append(env, "HOME="+home, "USERPROFILE="+home, "XDG_CONFIG_HOME="+home, "XDG_CACHE_HOME="+home, "APPDATA="+home)
	}
	return Tools{TempDir: y.TempDir, ExtraEnv: env}
}

// Version 运行 `yt-dlp --version`，不可用时返回空串。
func (y YtDlp) Version(ctx context.Context) string {
	if y.Path == "" {
		return ""
	}
	out, _, err := y.tools("").run(ctx, y.Path, []string{"--ignore-config", "--version"}, "", 10*time.Second, 4096, 4096)
	if err != nil {
		return ""
	}
	return firstLine(out)
}

var extractorRe = regexp.MustCompile(`^[A-Za-z0-9:._*\\\-]+$`)

func baseArgs(extractors []string) ([]string, error) {
	if len(extractors) == 0 {
		return nil, errors.New("没有可用的提取器")
	}
	for _, e := range extractors {
		if !extractorRe.MatchString(e) || strings.EqualFold(e, "generic") || strings.Contains(strings.ToLower(e), "generic") {
			return nil, fmt.Errorf("提取器名不合法：%s", e)
		}
	}
	return []string{"--ignore-config", "--no-cache-dir", "--no-playlist", "--no-warnings", "--no-progress",
		"--socket-timeout", "15", "--retries", "2", "--extractor-retries", "1",
		"--use-extractors", strings.Join(extractors, ",")}, nil
}

// LinkError 是 yt-dlp 失败的分类（中文，不透出 yt-dlp 原文）。
type LinkError struct {
	Code string // media.login_required | media.geo_blocked | media.unsupported_site | media.extract_failed | media.too_long | media.timeout | media.live
	Msg  string
}

func (e *LinkError) Error() string { return e.Code + ": " + e.Msg }

// classify 把 yt-dlp 的 stderr 归类为用户能看懂的原因。
func classify(stderr []byte, err error) *LinkError {
	if errors.Is(err, errTimeout) {
		return &LinkError{"media.timeout", "解析链接超时，平台可能暂时无法访问"}
	}
	s := strings.ToLower(string(stderr))
	switch {
	case strings.Contains(s, "unsupported url"):
		return &LinkError{"media.unsupported_site", "暂不支持解析这个链接"}
	case strings.Contains(s, "sign in") || strings.Contains(s, "login") || strings.Contains(s, "log in") || strings.Contains(s, "cookies") ||
		strings.Contains(s, "private video") || strings.Contains(s, "members-only") || strings.Contains(s, "confirm you"):
		return &LinkError{"media.login_required", "这个内容需要登录或验证才能查看（平台反爬或私密内容）"}
	case strings.Contains(s, "country") || strings.Contains(s, "geo") || strings.Contains(s, "region"):
		return &LinkError{"media.geo_blocked", "这个内容在服务器所在地区不可用"}
	case strings.Contains(s, "live event") || strings.Contains(s, "is live") || strings.Contains(s, "premieres"):
		return &LinkError{"media.live", "暂不支持直播或尚未开播的内容"}
	case strings.Contains(s, "does not pass filter") || strings.Contains(s, "larger than max-filesize") || strings.Contains(s, "file is larger"):
		return &LinkError{"media.too_long", "视频过长或文件过大，超过处理上限"}
	}
	return &LinkError{"media.extract_failed", "无法解析这个链接的内容（平台可能限制了访问）"}
}

// Meta 只取元数据（含字幕 / 自动字幕的地址），不下载任何媒体：--skip-download --dump-single-json。
func (y YtDlp) Meta(ctx context.Context, rawURL string, extractors []string) ([]byte, error) {
	if y.Path == "" {
		return nil, &LinkError{"media.unavailable", "服务器没有安装 yt-dlp"}
	}
	args, err := baseArgs(extractors)
	if err != nil {
		return nil, &LinkError{"media.unsupported_site", "暂不支持解析这个链接"}
	}
	home, err := os.MkdirTemp(y.TempDir, "lunaris-ytdlp-")
	if err != nil {
		return nil, &LinkError{"media.extract_failed", "解析失败（无法创建临时目录）"}
	}
	defer os.RemoveAll(home)
	args = append(args, "--skip-download", "--dump-single-json", "--", rawURL)
	out, stderr, err := y.tools(home).run(ctx, y.Path, args, home, 120*time.Second, 8<<20, 256<<10)
	if err != nil {
		return nil, classify(stderr, err)
	}
	if len(out) == 0 || !json.Valid(out) {
		return nil, &LinkError{"media.extract_failed", "无法解析这个链接的内容"}
	}
	return out, nil
}

// Download 下载低清视频（≤480p）或只下载音轨，返回本地文件与清理函数（调用方用完必须调用 cleanup）。
func (y YtDlp) Download(ctx context.Context, rawURL string, extractors []string, maxDurSec int, audioOnly bool, maxBytes int64) (path string, cleanup func(), err error) {
	if y.Path == "" {
		return "", func() {}, &LinkError{"media.unavailable", "服务器没有安装 yt-dlp"}
	}
	args, aerr := baseArgs(extractors)
	if aerr != nil {
		return "", func() {}, &LinkError{"media.unsupported_site", "暂不支持解析这个链接"}
	}
	dir, derr := os.MkdirTemp(y.TempDir, "lunaris-ytdlp-dl-")
	if derr != nil {
		return "", func() {}, &LinkError{"media.extract_failed", "下载失败（无法创建临时目录）"}
	}
	cleanup = func() { os.RemoveAll(dir) }
	format := "worst[height>=240][height<=480]/worst[height<=480]/worst"
	if audioOnly {
		format = "worstaudio[abr>=32]/worstaudio/worst"
	}
	if maxBytes <= 0 {
		maxBytes = 300 << 20
	}
	filter := "!is_live"
	if maxDurSec > 0 {
		filter = "duration <= " + strconv.Itoa(maxDurSec) + " & !is_live"
	}
	args = append(args, "-f", format, "--max-filesize", strconv.FormatInt(maxBytes, 10), "--match-filter", filter,
		"--no-part", "--no-mtime", "--no-write-thumbnail", "-o", "input.%(ext)s", "-P", dir, "--", rawURL)
	timeout := time.Duration(max(maxDurSec, 60))*time.Second + 2*time.Minute
	timeout = min(timeout, 30*time.Minute)
	_, stderr, rerr := y.tools(dir).run(ctx, y.Path, args, dir, timeout, 64<<10, 256<<10)
	if rerr != nil {
		cleanup()
		return "", func() {}, classify(stderr, rerr)
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if !e.IsDir() && strings.HasPrefix(e.Name(), "input.") {
			p := filepath.Join(dir, e.Name())
			if st, err := os.Lstat(p); err == nil && st.Mode().IsRegular() && st.Size() > 0 && st.Size() <= maxBytes {
				return p, cleanup, nil
			}
		}
	}
	cleanup()
	if strings.Contains(strings.ToLower(string(stderr)), "does not pass filter") {
		return "", func() {}, &LinkError{"media.too_long", "视频时长超过处理上限"}
	}
	return "", func() {}, &LinkError{"media.extract_failed", "没有下载到可处理的媒体文件"}
}

// ---------- 元数据与字幕 ----------

// SubTrack 是元数据里的一条字幕地址。
type SubTrack struct {
	Ext  string `json:"ext"`
	URL  string `json:"url"`
	Name string `json:"name"`
}

// LinkMeta 是 yt-dlp 元数据里我们用到的公开字段。
type LinkMeta struct {
	ID           string                `json:"id"`
	Title        string                `json:"title"`
	Uploader     string                `json:"uploader"`
	Channel      string                `json:"channel"`
	Creator      string                `json:"creator"`
	Artist       string                `json:"artist"`
	Duration     float64               `json:"duration"`
	UploadDate   string                `json:"upload_date"`
	Thumbnail    string                `json:"thumbnail"`
	Description  string                `json:"description"`
	WebpageURL   string                `json:"webpage_url"`
	Extractor    string                `json:"extractor_key"`
	IsLive       bool                  `json:"is_live"`
	LiveStatus   string                `json:"live_status"`
	Subtitles    map[string][]SubTrack `json:"subtitles"`
	AutoCaptions map[string][]SubTrack `json:"automatic_captions"`
	Chapters     []struct {
		Start float64 `json:"start_time"`
		Title string  `json:"title"`
	} `json:"chapters"`
}

// ParseLinkMeta 解析 --dump-single-json 的输出。
func ParseLinkMeta(b []byte) (*LinkMeta, error) {
	var m LinkMeta
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// Author 取作者名（uploader → channel → creator → artist）。
func (m *LinkMeta) Author() string {
	for _, v := range []string{m.Uploader, m.Channel, m.Creator, m.Artist} {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

var subLangPref = []string{"zh-hans", "zh-cn", "zh", "zh-hant", "zh-tw", "zh-hk", "ai-zh", "en", "en-us", "en-gb", "ja", "ko"}
var subExtPref = []string{"json3", "vtt", "srt", "json"}

func pickTrack(tracks []SubTrack) *SubTrack {
	for _, ext := range subExtPref {
		for i := range tracks {
			if strings.EqualFold(tracks[i].Ext, ext) && tracks[i].URL != "" {
				return &tracks[i]
			}
		}
	}
	return nil
}

func pickFromMap(m map[string][]SubTrack, auto bool) (string, *SubTrack) {
	if len(m) == 0 {
		return "", nil
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		lk := strings.ToLower(k)
		if lk == "danmaku" || lk == "live_chat" || strings.HasPrefix(lk, "danmaku") {
			continue
		}
		keys = append(keys, k)
	}
	slices.Sort(keys)
	try := func(k string) (string, *SubTrack) {
		if t := pickTrack(m[k]); t != nil {
			return k, t
		}
		return "", nil
	}
	if auto { // 自动字幕：原始语言（-orig）最可信，其次按语言偏好（翻译字幕）
		for _, k := range keys {
			if strings.HasSuffix(strings.ToLower(k), "-orig") {
				if l, t := try(k); t != nil {
					return l, t
				}
			}
		}
	}
	for _, want := range subLangPref {
		for _, k := range keys {
			if strings.ToLower(k) == want {
				if l, t := try(k); t != nil {
					return l, t
				}
			}
		}
	}
	if auto {
		return "", nil // 自动字幕里没有偏好语言：不随便拿一个机翻语种
	}
	for _, k := range keys {
		if l, t := try(k); t != nil {
			return l, t
		}
	}
	return "", nil
}

// ChooseSubtitle 选字幕：先官方字幕，再自动字幕。返回语言、字幕地址与是否为自动字幕。
func (m *LinkMeta) ChooseSubtitle() (lang string, track *SubTrack, auto bool) {
	if l, t := pickFromMap(m.Subtitles, false); t != nil {
		return l, t, false
	}
	if l, t := pickFromMap(m.AutoCaptions, true); t != nil {
		return l, t, true
	}
	return "", nil, false
}

// Cue 是一条字幕（毫秒）。
type Cue struct {
	S, E int64
	Text string
}

var (
	vttTimeRe = regexp.MustCompile(`(?:(\d+):)?(\d{1,2}):(\d{2})[.,](\d{1,3})\s*-->\s*(?:(\d+):)?(\d{1,2}):(\d{2})[.,](\d{1,3})`)
	tagRe     = regexp.MustCompile(`<[^>]*>`)
)

func hmsMs(h, m, s, ms string) int64 {
	hh, _ := strconv.Atoi(h)
	mm, _ := strconv.Atoi(m)
	ss, _ := strconv.Atoi(s)
	for len(ms) < 3 {
		ms += "0"
	}
	mi, _ := strconv.Atoi(ms)
	return int64(((hh*60+mm)*60+ss)*1000 + mi)
}

// ParseSubtitles 解析 vtt / srt / json3（YouTube）/ json（哔哩哔哩 {body:[{from,to,content}]}）字幕；
// 去掉样式标签，合并滚动字幕里相邻的重复行。
func ParseSubtitles(data []byte, ext string) []Cue {
	var cues []Cue
	switch strings.ToLower(ext) {
	case "json3":
		var j struct {
			Events []struct {
				T    int64 `json:"tStartMs"`
				D    int64 `json:"dDurationMs"`
				Segs []struct {
					U string `json:"utf8"`
				} `json:"segs"`
			} `json:"events"`
		}
		if json.Unmarshal(data, &j) == nil {
			for _, e := range j.Events {
				var sb strings.Builder
				for _, s := range e.Segs {
					sb.WriteString(s.U)
				}
				if t := strings.TrimSpace(strings.ReplaceAll(sb.String(), "\n", " ")); t != "" {
					cues = append(cues, Cue{S: e.T, E: e.T + e.D, Text: t})
				}
			}
		}
	case "json":
		var j struct {
			Body []struct {
				From    float64 `json:"from"`
				To      float64 `json:"to"`
				Content string  `json:"content"`
			} `json:"body"`
		}
		if json.Unmarshal(data, &j) == nil {
			for _, b := range j.Body {
				if t := strings.TrimSpace(b.Content); t != "" {
					cues = append(cues, Cue{S: int64(b.From * 1000), E: int64(b.To * 1000), Text: t})
				}
			}
		}
	default: // vtt / srt
		lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
		for i := 0; i < len(lines); i++ {
			m := vttTimeRe.FindStringSubmatch(lines[i])
			if m == nil {
				continue
			}
			c := Cue{S: hmsMs(m[1], m[2], m[3], m[4]), E: hmsMs(m[5], m[6], m[7], m[8])}
			var txt []string
			for i+1 < len(lines) && strings.TrimSpace(lines[i+1]) != "" {
				i++
				if t := strings.TrimSpace(tagRe.ReplaceAllString(lines[i], "")); t != "" {
					txt = append(txt, t)
				}
			}
			c.Text = strings.Join(txt, " ")
			if c.Text != "" {
				cues = append(cues, c)
			}
		}
	}
	// 合并：与上一条文字相同（滚动字幕）只延长结束时间
	var out []Cue
	for _, c := range cues {
		c.Text = strings.ReplaceAll(c.Text, "&amp;", "&")
		if n := len(out); n > 0 && out[n-1].Text == c.Text {
			out[n-1].E = max(out[n-1].E, c.E)
			continue
		}
		out = append(out, c)
		if len(out) >= 20000 {
			break
		}
	}
	return out
}
