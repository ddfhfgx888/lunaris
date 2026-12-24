package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 链接解析主流程：白名单 → 短链安全解析 → 缓存（只存公开元数据与官方字幕，跨用户共享）→ yt-dlp 元数据 → 字幕下载（防 SSRF 客户端）→
// 需要画面或没有字幕需要转写时，在本机模式下按需下载低清视频 / 音轨走视频流水线。失败逐级降级：元数据 + 字幕 → 页面文本 → 友好提示。

const linkPerUserHourly = 20

// linkErr 是对用户 / 模型可见的失败（中文，不含 yt-dlp 原文）。
type linkErr struct {
	Status    int
	Code, Msg string
}

func (e *linkErr) Error() string { return e.Code + ": " + e.Msg }

var shortLinkHosts = []string{"b23.tv", "xhslink.com", "v.douyin.com", "vm.tiktok.com", "vt.tiktok.com"}

// resolveShortLink 用 web_fetch 同款防 SSRF 客户端跟随短链的重定向（每一跳都重新校验），返回最终地址。
func resolveShortLink(ctx context.Context, u *url.URL) (*url.URL, error) {
	short := false
	for _, h := range shortLinkHosts {
		if hostMatches(u.Hostname(), h) {
			short = true
		}
	}
	if !short {
		return u, nil
	}
	if err := webFetchEnv.checkURL(u); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	req.Header.Set("User-Agent", fetchUserAgent)
	resp, err := webFetchEnv.client().Do(req)
	if err != nil {
		return nil, err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	resp.Body.Close()
	return resp.Request.URL, nil
}

// linkKey 是缓存与去重用的规范地址：https、小写域名、去掉片段与常见跟踪参数。
func linkKey(u *url.URL) string {
	c := *u
	c.Scheme, c.Host, c.Fragment, c.User = "https", strings.ToLower(c.Host), "", nil
	q := c.Query()
	for k := range q {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || lk == "spm_id_from" || lk == "share_source" || lk == "share_medium" || lk == "si" || lk == "feature" ||
			lk == "vd_source" || lk == "from" || lk == "share_from" || lk == "xsec_source" || lk == "is_from_webapp" || lk == "sender_device" {
			q.Del(k)
		}
	}
	c.RawQuery = q.Encode()
	return c.String()
}

// linkPublicMeta 是可以跨用户共享与展示的公开元数据（链接卡片：标题、作者、封面、时长）。
type linkPublicMeta struct {
	Platform    string  `json:"platform"`
	PlatformNm  string  `json:"platformName"`
	Title       string  `json:"title"`
	Author      string  `json:"author,omitempty"`
	Cover       string  `json:"cover,omitempty"`
	DurationSec float64 `json:"durationSec,omitempty"`
	Published   string  `json:"published,omitempty"`
	Description string  `json:"description,omitempty"`
	URL         string  `json:"url"`
	Chapters    []struct {
		Start float64 `json:"start"`
		Title string  `json:"title"`
	} `json:"chapters,omitempty"`
	Fallback string `json:"fallback,omitempty"` // page：yt-dlp 失败，只读到了页面文字
}

func httpsOnly(s string) string {
	if u, err := url.Parse(s); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.User == nil {
		return s
	}
	return ""
}

func publicMetaOf(p linkPlatform, m *media.LinkMeta, fallbackURL string) linkPublicMeta {
	pm := linkPublicMeta{Platform: p.ID, PlatformNm: p.Name, Title: trunc(strings.TrimSpace(m.Title), 300), Author: trunc(m.Author(), 100),
		Cover: httpsOnly(m.Thumbnail), DurationSec: m.Duration, Description: trunc(strings.TrimSpace(m.Description), 2000), URL: httpsOnly(m.WebpageURL)}
	if pm.URL == "" {
		pm.URL = fallbackURL
	}
	if d := m.UploadDate; len(d) == 8 {
		pm.Published = d[:4] + "-" + d[4:6] + "-" + d[6:]
	}
	for i, c := range m.Chapters {
		if i >= 50 {
			break
		}
		pm.Chapters = append(pm.Chapters, struct {
			Start float64 `json:"start"`
			Title string  `json:"title"`
		}{c.Start, trunc(c.Title, 100)})
	}
	return pm
}

// fetchSubtitle 用防 SSRF 客户端下载字幕（最多 2MB）并解析。
func fetchSubtitle(ctx context.Context, t *media.SubTrack) ([]tsSeg, error) {
	u, err := url.Parse(t.URL)
	if err != nil {
		return nil, err
	}
	if err := webFetchEnv.checkURL(u); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	req.Header.Set("User-Agent", fetchUserAgent)
	resp, err := webFetchEnv.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	var out []tsSeg
	for _, c := range media.ParseSubtitles(b, t.Ext) {
		out = append(out, tsSeg{S: c.S, E: c.E, Text: trunc(c.Text, 500)})
	}
	if len(out) == 0 {
		return nil, errors.New("字幕为空")
	}
	return out, nil
}

func transcriptChars(segs []tsSeg) (n int) {
	for _, s := range segs {
		n += len([]rune(s.Text))
	}
	return
}

// acquireLinkSlot 同一平台限并发（默认 1）：最多等 20 秒。
func (s *Server) acquireLinkSlot(ctx context.Context, platform string) bool {
	limit := s.videoCfg(ctx).LinkConcurrency
	deadline := time.Now().Add(20 * time.Second)
	for {
		s.vid.mu.Lock()
		if s.vid.linkBusy == nil {
			s.vid.linkBusy = map[string]int{}
		}
		if s.vid.linkBusy[platform] < limit {
			s.vid.linkBusy[platform]++
			s.vid.mu.Unlock()
			return true
		}
		s.vid.mu.Unlock()
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (s *Server) releaseLinkSlot(platform string) {
	s.vid.mu.Lock()
	s.vid.linkBusy[platform]--
	s.vid.mu.Unlock()
}

type linkCache struct {
	Meta       linkPublicMeta
	Transcript *videoTranscript
}

func (s *Server) loadLinkCache(ctx context.Context, key string) *linkCache {
	var mb, tb []byte
	if s.DB.QueryRow(ctx, `SELECT meta, transcript FROM media_link_cache WHERE url_key=$1 AND expires_at > now()`, key).Scan(&mb, &tb) != nil {
		return nil
	}
	c := &linkCache{}
	if json.Unmarshal(mb, &c.Meta) != nil {
		return nil
	}
	if len(tb) > 0 && string(tb) != "null" {
		c.Transcript = &videoTranscript{}
		_ = json.Unmarshal(tb, c.Transcript)
	}
	return c
}

func (s *Server) saveLinkCache(ctx context.Context, key, platform string, c *linkCache) {
	mb, _ := json.Marshal(c.Meta)
	var tb []byte
	if c.Transcript != nil {
		tb, _ = json.Marshal(c.Transcript)
	}
	days := s.videoCfg(ctx).LinkCacheDays
	_, _ = s.DB.Exec(context.WithoutCancel(ctx),
		`INSERT INTO media_link_cache (url_key, platform, meta, transcript, expires_at) VALUES ($1,$2,$3,$4, now()+make_interval(days => $5))
		 ON CONFLICT (url_key) DO UPDATE SET meta=EXCLUDED.meta, transcript=EXCLUDED.transcript, created_at=now(), expires_at=EXCLUDED.expires_at`,
		key, platform, mb, tb, days)
}

// linkWant 规范化 want：meta | transcript | frames | all（默认 transcript = 元数据 + 字幕）。
func linkWant(w string) string {
	switch w {
	case "meta", "transcript", "frames", "all":
		return w
	}
	return "transcript"
}

// resolveLink 解析一个平台链接并建任务（source_kind=link）。元数据与字幕当场完成（不收费）；
// 需要画面（frames / all）或没有字幕需要转写时，本机模式下排队下载低清视频 / 音轨，走视频流水线（按分钟计费）。
func (s *Server) resolveLink(ctx context.Context, uid, orgID, chatID, raw, want string) (*videoJob, *linkErr) {
	want = linkWant(want)
	p, u, ok := matchLinkPlatform(raw)
	if !ok {
		return nil, &linkErr{http.StatusBadRequest, "media.unsupported_site", "暂不支持解析这个链接（只支持 YouTube、哔哩哔哩、抖音、TikTok、小红书、微博、X、网易云音乐、QQ 音乐、Apple 播客）"}
	}
	if !s.videoUnderstandingOn(ctx) {
		return nil, &linkErr{http.StatusForbidden, "video.disabled", videoDisabledMsg}
	}
	if !s.linkAvailable(ctx) {
		return nil, &linkErr{http.StatusServiceUnavailable, "media.unavailable", "链接解析暂未开启（服务器没有安装 yt-dlp）"}
	}
	if fu, err := resolveShortLink(ctx, u); err != nil {
		return nil, &linkErr{http.StatusBadRequest, "media.extract_failed", "短链接无法打开：" + friendlyFetchErr(err).Error()}
	} else if fu != u {
		np, nu, ok := matchLinkPlatform(fu.String())
		if !ok {
			return nil, &linkErr{http.StatusBadRequest, "media.unsupported_site", "短链接指向的不是支持的平台"}
		}
		p, u = np, nu
	}
	if !s.platformEnabled(ctx, p.ID) {
		return nil, &linkErr{http.StatusForbidden, "media.platform_disabled", p.Name + " 链接解析暂未开启"}
	}
	var n int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM video_jobs WHERE user_id=$1 AND source_kind='link' AND created_at > now()-interval '1 hour'`, uid).Scan(&n)
	if n >= linkPerUserHourly {
		return nil, &linkErr{http.StatusTooManyRequests, "media.rate_limited", fmt.Sprintf("每小时最多解析 %d 个链接，请稍后再试", linkPerUserHourly)}
	}
	key := linkKey(u)
	cache := s.loadLinkCache(ctx, key)
	var warnings []string
	if cache == nil {
		if !s.acquireLinkSlot(ctx, p.ID) {
			return nil, &linkErr{http.StatusTooManyRequests, "media.busy", p.Name + " 的解析请求较多，请稍后再试"}
		}
		c, lerr := s.fetchLinkMeta(ctx, p, u, want != "meta")
		s.releaseLinkSlot(p.ID)
		if lerr != nil {
			// 降级：读页面文字（标题、描述）；再不行才报错
			fr, ferr := webFetchEnv.fetchPage(ctx, u.String(), 3000)
			if ferr != nil || (strings.TrimSpace(fr.Title) == "" && strings.TrimSpace(fr.Text) == "") {
				return nil, lerr
			}
			cache = &linkCache{Meta: linkPublicMeta{Platform: p.ID, PlatformNm: p.Name, Title: trunc(cmpOr(fr.Title, u.String()), 300),
				Description: trunc(fr.Text, 2000), URL: fr.URL, Fallback: "page"}}
			warnings = append(warnings, "无法解析视频本身（"+lerr.Msg+"），只读取到了页面上的文字")
		} else {
			cache = c
			s.saveLinkCache(ctx, key, p.ID, cache)
		}
	}
	durMs := int64(cache.Meta.DurationSec * 1000)
	res := &videoResult{Frames: []videoFrameRef{}, Transcript: cache.Transcript, Warnings: warnings}
	if want == "meta" {
		res.Transcript = nil
	}
	needFrames := want == "frames" || want == "all"
	needASR := want != "meta" && cache.Transcript == nil && cache.Meta.Fallback == ""
	mediaWant := ""
	if (needFrames || needASR) && cache.Meta.Fallback == "" {
		switch {
		case s.workerCfg(ctx).Mode != "local" || !s.mediaStatus(ctx, false).ok():
			if needFrames {
				res.Warnings = append(res.Warnings, "服务器暂不支持为链接视频抽取画面，只提供了元数据与字幕")
			} else {
				res.Warnings = append(res.Warnings, "这个视频没有字幕，服务器暂不支持下载音轨转写")
			}
		case p.Kind == "audio" && needFrames && !needASR:
			res.Warnings = append(res.Warnings, "音乐平台只提供元数据与歌词 / 字幕，不抽取画面")
		case p.Kind == "audio":
			res.Warnings = append(res.Warnings, "音乐平台只提供元数据（版权原因不下载音频）")
		case durMs <= 0:
			res.Warnings = append(res.Warnings, "无法确定视频时长，没有下载处理")
		case durMs > s.maxVideoMs(ctx, uid, orgID):
			if want == "frames" {
				return nil, &linkErr{http.StatusRequestEntityTooLarge, "media.too_long", tooLongMsg(durMs, s.maxVideoMs(ctx, uid, orgID))}
			}
			res.Warnings = append(res.Warnings, tooLongMsg(durMs, s.maxVideoMs(ctx, uid, orgID))+"，只提供了元数据与字幕")
		default:
			if ge := s.videoPrecheck(ctx, uid, orgID, durMs, false); ge != nil {
				res.Warnings = append(res.Warnings, "余额或套餐用量不足，没有抽取画面 / 转写："+ge.Msg)
			} else if needFrames {
				mediaWant = "frames"
				if needASR {
					mediaWant = "all"
				}
			} else {
				mediaWant = "audio"
			}
		}
	}
	meta := map[string]any{}
	mb, _ := json.Marshal(cache.Meta)
	_ = json.Unmarshal(mb, &meta)
	status, stage := "done", ""
	if mediaWant != "" {
		meta["needMedia"], meta["mediaWant"], status, stage = true, mediaWant, "queued", "link"
	}
	metaB, _ := json.Marshal(meta)
	resB, _ := json.Marshal(res)
	cfg := s.videoCfg(ctx)
	var dur any
	if durMs > 0 {
		dur = durMs
	}
	j, err := scanVideoJob(s.DB.QueryRow(ctx,
		`INSERT INTO video_jobs AS j (org_id,user_id,chat_id,source_kind,source_url,platform,title,status,stage,progress,duration_ms,meta,result,finished_at,expires_at)
		 VALUES (NULLIF($1,'')::uuid,$2,NULLIF($3,'')::uuid,'link',$4,$5,$6,$7,$8,CASE WHEN $7='done' THEN 100 ELSE 0 END,$9,$10,$11,
		         CASE WHEN $7='done' THEN now() END, now()+make_interval(days => $12)) RETURNING `+videoJobCols,
		orgID, uid, chatID, cmpOr(cache.Meta.URL, u.String()), p.ID, cache.Meta.Title, status, stage, dur, metaB, resB, cfg.AssetRetentionDays))
	if err != nil {
		return nil, &linkErr{http.StatusInternalServerError, "internal", "服务器错误"}
	}
	if mediaWant != "" {
		s.kickVideos()
	}
	return j, nil
}

// fetchLinkMeta 调 yt-dlp 取元数据，需要时再取官方字幕 / 自动字幕。
func (s *Server) fetchLinkMeta(ctx context.Context, p linkPlatform, u *url.URL, wantSubs bool) (*linkCache, *linkErr) {
	b, err := s.ytdlp(ctx).Meta(ctx, u.String(), p.Extractors)
	if err != nil {
		var le *media.LinkError
		if errors.As(err, &le) {
			st := http.StatusBadGateway
			if le.Code == "media.unsupported_site" {
				st = http.StatusBadRequest
			}
			return nil, &linkErr{st, le.Code, le.Msg}
		}
		return nil, &linkErr{http.StatusBadGateway, "media.extract_failed", "无法解析这个链接的内容"}
	}
	m, err := media.ParseLinkMeta(b)
	if err != nil {
		return nil, &linkErr{http.StatusBadGateway, "media.extract_failed", "无法解析这个链接的内容"}
	}
	if m.IsLive || m.LiveStatus == "is_live" || m.LiveStatus == "is_upcoming" {
		return nil, &linkErr{http.StatusBadRequest, "media.live", "暂不支持直播或尚未开播的内容"}
	}
	c := &linkCache{Meta: publicMetaOf(p, m, u.String())}
	if wantSubs {
		if lang, tr, auto := m.ChooseSubtitle(); tr != nil {
			if segs, err := fetchSubtitle(ctx, tr); err == nil {
				src := "subtitles"
				if auto {
					src = "auto_subtitles"
				}
				c.Transcript = &videoTranscript{Segments: segs, Chars: transcriptChars(segs), Lang: lang, Source: src, Precise: true}
			}
		}
	}
	return c, nil
}

// linkSource 为需要画面 / 转写的链接任务下载低清视频或音轨（本机模式），返回本地文件与清理函数。
func (s *Server) linkSource(ctx context.Context, j *videoJob) (*os.File, func(), error) {
	p, ok := linkPlatformByID(deref(j.Platform))
	if !ok || j.SourceURL == nil {
		return nil, func() {}, &media.Error{Code: "video.source_gone", Msg: "链接无效"}
	}
	audio := j.Meta["mediaWant"] == "audio"
	lim := s.maxVideoMs(ctx, j.UserID, j.OrgID)
	path, cleanup, err := s.ytdlp(ctx).Download(ctx, *j.SourceURL, p.Extractors, int(lim/1000), audio, 300<<20)
	if err != nil {
		var le *media.LinkError
		if errors.As(err, &le) {
			return nil, func() {}, &media.Error{Code: strings.Replace(le.Code, "media.", "video.", 1), Msg: le.Msg}
		}
		return nil, func() {}, &media.Error{Code: "video.process_failed", Msg: "下载视频失败"}
	}
	f, err := os.Open(path)
	if err != nil {
		cleanup()
		return nil, func() {}, &media.Error{Code: "video.process_failed", Msg: "下载视频失败"}
	}
	return f, func() { f.Close(); cleanup() }, nil
}
