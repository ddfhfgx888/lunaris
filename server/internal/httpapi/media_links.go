package httpapi

import (
	"context"
	"net/url"
	"strings"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 平台链接解析（见 api/CHANGES.md 第 73 节）：只对白名单平台用 yt-dlp，禁用 generic 提取器。

type linkPlatform struct {
	ID, Name string
	Hosts    []string // 域名（含子域名匹配）
	// Extractors：传给 yt-dlp --use-extractors 的提取器名（正则，大小写不敏感）；只用这些，generic 永远不在内
	Extractors []string
	DefaultOn  bool
	Short      bool   // 有短链域名（先在服务端安全地解析重定向，再匹配白名单）
	Kind       string // video | audio | podcast
}

var linkPlatforms = []linkPlatform{
	{ID: "youtube", Name: "YouTube", Hosts: []string{"youtube.com", "youtu.be", "youtube-nocookie.com"}, Extractors: []string{"youtube"}, DefaultOn: true, Kind: "video"},
	{ID: "bilibili", Name: "哔哩哔哩", Hosts: []string{"bilibili.com", "b23.tv"}, Extractors: []string{"bilibili.*"}, DefaultOn: true, Short: true, Kind: "video"},
	{ID: "douyin", Name: "抖音", Hosts: []string{"douyin.com", "iesdouyin.com"}, Extractors: []string{"douyin"}, Short: true, Kind: "video"},
	{ID: "tiktok", Name: "TikTok", Hosts: []string{"tiktok.com"}, Extractors: []string{"tiktok", "vm\\.tiktok"}, Short: true, Kind: "video"},
	{ID: "xiaohongshu", Name: "小红书", Hosts: []string{"xiaohongshu.com", "xhslink.com"}, Extractors: []string{"xiaohongshu"}, Short: true, Kind: "video"},
	{ID: "weibo", Name: "微博", Hosts: []string{"weibo.com", "weibo.cn"}, Extractors: []string{"weibo.*"}, Kind: "video"},
	{ID: "x", Name: "X / Twitter", Hosts: []string{"x.com", "twitter.com"}, Extractors: []string{"twitter.*"}, Kind: "video"},
	{ID: "netease_music", Name: "网易云音乐", Hosts: []string{"music.163.com"}, Extractors: []string{"netease:.*"}, Kind: "audio"},
	{ID: "qq_music", Name: "QQ 音乐", Hosts: []string{"y.qq.com"}, Extractors: []string{"qqmusic.*"}, Kind: "audio"},
	{ID: "podcast", Name: "播客（Apple Podcasts）", Hosts: []string{"podcasts.apple.com"}, Extractors: []string{"applepodcasts"}, Kind: "podcast"},
}

func linkPlatformByID(id string) (linkPlatform, bool) {
	for _, p := range linkPlatforms {
		if p.ID == id {
			return p, true
		}
	}
	return linkPlatform{}, false
}

func hostMatches(host, domain string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	return host == domain || strings.HasSuffix(host, "."+domain)
}

// matchLinkPlatform 按域名匹配白名单平台（只认 http / https、默认端口、不带用户名密码的链接）。
func matchLinkPlatform(raw string) (linkPlatform, *url.URL, bool) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Host == "" {
		return linkPlatform{}, nil, false
	}
	if p := u.Port(); p != "" && p != "80" && p != "443" {
		return linkPlatform{}, nil, false
	}
	for _, p := range linkPlatforms {
		for _, h := range p.Hosts {
			if hostMatches(u.Hostname(), h) {
				return p, u, true
			}
		}
	}
	return linkPlatform{}, nil, false
}

// platformEnabled：管理员开关；没设置时按默认（YouTube、B 站开，其余关）。
func (s *Server) platformEnabled(ctx context.Context, id string) bool {
	cfg := s.videoCfg(ctx)
	if v, ok := cfg.Platforms[id]; ok {
		return v
	}
	p, ok := linkPlatformByID(id)
	return ok && p.DefaultOn
}

func (s *Server) platformList(ctx context.Context) []map[string]any {
	out := make([]map[string]any, 0, len(linkPlatforms))
	for _, p := range linkPlatforms {
		out = append(out, map[string]any{"id": p.ID, "name": p.Name, "hosts": p.Hosts, "enabled": s.platformEnabled(ctx, p.ID), "defaultOn": p.DefaultOn, "kind": p.Kind})
	}
	return out
}

// ytdlpRunner 是 yt-dlp 的调用接口；生产用 media.YtDlp，测试注入假实现。
type ytdlpRunner interface {
	Version(ctx context.Context) string
	Meta(ctx context.Context, rawURL string, extractors []string) ([]byte, error)
	Download(ctx context.Context, rawURL string, extractors []string, maxDurSec int, audioOnly bool, maxBytes int64) (string, func(), error)
}

func (s *Server) ytdlp(ctx context.Context) ytdlpRunner {
	s.vid.mu.Lock()
	fake := s.vid.ytdlp
	s.vid.mu.Unlock()
	if fake != nil {
		return fake
	}
	return media.YtDlp{Path: s.mediaStatus(ctx, false).YtdlpPath}
}

// linkAvailable：视频理解总开关打开、且检测到 yt-dlp 才启用链接解析。
func (s *Server) linkAvailable(ctx context.Context) bool {
	return s.videoUnderstandingOn(ctx) && s.linkRuntimeReady(ctx)
}

// linkRuntimeReady：是否检测到 yt-dlp（不看总开关，管理端展示用）。
func (s *Server) linkRuntimeReady(ctx context.Context) bool {
	return s.mediaStatus(ctx, false).Ytdlp != ""
}

// ytdlpVersion 运行 `yt-dlp --version`（只用于检测）。
func ytdlpVersion(ctx context.Context, path string) string {
	return (media.YtDlp{Path: path}).Version(ctx)
}
