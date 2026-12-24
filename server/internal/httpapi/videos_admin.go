package httpapi

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

// 管理端：媒体设置页（ffmpeg / ffprobe / yt-dlp 检测状态、worker 模式与令牌、平台开关、单价与套餐时长、保留期、队列与任务列表）。

func (s *Server) mediaAdminRoutes(r chiRouter) {
	r.Get("/media", s.adminMedia)
	r.Post("/media/detect", s.adminMediaDetect)
	r.Put("/media/settings", s.adminPutMediaSettings)
	r.Put("/media/pricing", s.adminPutVideoPricing)
	r.Put("/media/worker", s.adminPutWorker)
	r.Post("/media/worker/token", s.adminWorkerToken)
	r.Get("/media/jobs", s.adminMediaJobs)
}

func (s *Server) noteWorkerSeen(name string) {
	s.vid.mu.Lock()
	s.vid.workerSeen, s.vid.workerName = time.Now(), name
	s.vid.mu.Unlock()
}

func (s *Server) adminMediaStatus(r *http.Request, force bool) map[string]any {
	ctx := r.Context()
	d := s.mediaStatus(ctx, force)
	w := s.workerCfg(ctx)
	cfg := s.videoCfg(ctx)
	s.vid.mu.Lock()
	seen, wname := s.vid.workerSeen, s.vid.workerName
	s.vid.mu.Unlock()
	var lastSeen any
	if !seen.IsZero() {
		lastSeen = seen
	}
	q := map[string]int{}
	for _, k := range []string{"queued", "running"} {
		var n int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM video_jobs WHERE status=$1`, k).Scan(&n)
		q[k] = n
	}
	var done24, failed24 int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='done'), count(*) FILTER (WHERE status='failed') FROM video_jobs WHERE finished_at > now()-interval '24 hours'`).Scan(&done24, &failed24)
	q["done24h"], q["failed24h"] = done24, failed24
	reason := ""
	if !s.videoAvailable(ctx) {
		reason = s.videoUnavailableMsg(ctx)
	}
	tool := func(path, ver string) map[string]any {
		return map[string]any{"path": filepath.ToSlash(path), "version": ver, "ok": ver != ""}
	}
	return map[string]any{
		// enabled：总开关 settings.video_understanding（默认关）；runtimeReady / linkRuntimeReady：媒体组件是否就绪（与总开关无关）；
		// available / linkAvailable：实际是否对用户开放（= 总开关 && 组件就绪）
		"enabled": s.videoUnderstandingOn(ctx), "runtimeReady": s.videoRuntimeReady(ctx), "linkRuntimeReady": s.linkRuntimeReady(ctx),
		"available": s.videoAvailable(ctx), "unavailableReason": reason, "mode": w.Mode,
		"ffmpeg": tool(d.FFmpegPath, d.FFmpeg), "ffprobe": tool(d.FFprobePath, d.FFprobe), "ytdlp": tool(d.YtdlpPath, d.Ytdlp),
		"linkAvailable": s.linkAvailable(ctx), "detectedAt": d.At,
		"worker":   map[string]any{"mode": w.Mode, "tokenSet": w.TokenHash != "", "tokenHint": w.TokenHint, "tokenAt": w.TokenAt, "lastSeenAt": lastSeen, "lastWorker": wname},
		"settings": cfg, "pricing": map[string]any{"pricePerMinute": s.videoPrice(ctx), "currency": s.currencyOf(ctx), "default": defaultVideoPricePerMinute},
		"platforms": s.platformList(ctx), "queue": q,
	}
}

func (s *Server) adminMedia(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.adminMediaStatus(r, false))
}

func (s *Server) adminMediaDetect(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.adminMediaStatus(r, true))
}

// adminPutMediaSettings：按字段合并（没给的字段保持原值）。
func (s *Server) adminPutMediaSettings(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var raw map[string]json.RawMessage
	if !decode(w, r, &raw) {
		return
	}
	var cur videoSettings
	_ = s.loadSetting(ctx, keyMedia, &cur)
	curRaw, _ := json.Marshal(cur)
	merged := map[string]json.RawMessage{}
	_ = json.Unmarshal(curRaw, &merged)
	for k, v := range raw {
		merged[k] = v
	}
	mb, _ := json.Marshal(merged)
	var next videoSettings
	if err := json.Unmarshal(mb, &next); err != nil {
		writeErr(w, http.StatusBadRequest, "setting.invalid", "媒体设置格式不正确")
		return
	}
	for _, p := range []string{next.FFmpegPath, next.FFprobePath, next.YtdlpPath} {
		if len(p) > 500 || strings.ContainsAny(p, "\x00\r\n") || strings.HasPrefix(strings.TrimSpace(p), "-") {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "命令路径不合法")
			return
		}
	}
	// 只能指向对应的程序，不能借这里运行服务器上的其他命令
	for _, x := range [][2]string{{next.FFmpegPath, "ffmpeg"}, {next.FFprobePath, "ffprobe"}, {next.YtdlpPath, "yt-dlp"}} {
		p := strings.TrimSpace(x[0])
		base := strings.ToLower(p[strings.LastIndexAny(p, "/\\")+1:])
		if p != "" && !strings.HasPrefix(base, x[1]) {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "命令路径必须指向 "+x[1])
			return
		}
	}
	if next.MaxFrames != 0 && (next.MaxFrames < 8 || next.MaxFrames > 96) {
		writeErr(w, http.StatusBadRequest, "setting.invalid", "最多帧数应在 8 到 96 之间")
		return
	}
	if next.WaitSeconds != nil && (*next.WaitSeconds < 0 || *next.WaitSeconds > 300) {
		writeErr(w, http.StatusBadRequest, "setting.invalid", "聊天等待秒数应在 0 到 300 之间")
		return
	}
	if next.AssetRetentionDays < 0 || next.AssetRetentionDays > 180 || next.SourceRetentionHours < 0 || next.SourceRetentionHours > 720 || next.LinkCacheDays < 0 || next.LinkCacheDays > 30 {
		writeErr(w, http.StatusBadRequest, "setting.invalid", "保留期超出范围（产物 1–180 天、原件 1–720 小时、链接缓存 1–30 天）")
		return
	}
	for k := range next.Platforms {
		if _, ok := linkPlatformByID(k); !ok {
			writeErr(w, http.StatusBadRequest, "setting.invalid", "未知的平台："+k)
			return
		}
	}
	if err := s.saveSetting(ctx, keyMedia, next); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "media.settings", "setting", "media", nil)
	writeJSON(w, http.StatusOK, s.adminMediaStatus(r, true))
}

func (s *Server) adminPutVideoPricing(w http.ResponseWriter, r *http.Request) {
	var in struct {
		PricePerMinute *float64 `json:"pricePerMinute"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.PricePerMinute == nil || math.IsNaN(*in.PricePerMinute) || *in.PricePerMinute < 0 || *in.PricePerMinute > 1000 {
		writeErr(w, http.StatusBadRequest, "setting.invalid", "单价应在 0 到 1000 之间（币种单位 / 视频分钟）")
		return
	}
	if err := s.saveSetting(r.Context(), keyVideoPricing, videoPricing{PricePerMinute: *in.PricePerMinute}); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "media.pricing", "setting", "video_pricing", map[string]any{"pricePerMinute": *in.PricePerMinute})
	writeJSON(w, http.StatusOK, map[string]any{"pricePerMinute": *in.PricePerMinute, "currency": s.currencyOf(r.Context())})
}

func (s *Server) adminPutWorker(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Mode != "local" && in.Mode != "remote" {
		writeErr(w, http.StatusBadRequest, "setting.invalid", "mode 只能是 local 或 remote")
		return
	}
	cur := s.workerCfg(r.Context())
	cur.Mode = in.Mode
	if err := s.saveSetting(r.Context(), keyMediaWorker, cur); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "media.worker_mode", "setting", "media_worker", map[string]any{"mode": in.Mode})
	if in.Mode == "local" {
		s.kickVideos()
	}
	writeJSON(w, http.StatusOK, s.adminMediaStatus(r, false))
}

// adminWorkerToken 生成新的 worker 令牌（旧令牌立即失效）；令牌明文只在这次响应里返回，服务端只存哈希。
func (s *Server) adminWorkerToken(w http.ResponseWriter, r *http.Request) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tok := "lmw_" + base64.RawURLEncoding.EncodeToString(b)
	cur := s.workerCfg(r.Context())
	now := time.Now()
	cur.TokenHash, cur.TokenHint, cur.TokenAt = hashToken(tok), tok[len(tok)-4:], &now
	if err := s.saveSetting(r.Context(), keyMediaWorker, cur); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "media.worker_token", "setting", "media_worker", nil)
	writeJSON(w, http.StatusOK, map[string]any{"token": tok, "tokenHint": cur.TokenHint, "tokenAt": now,
		"note": "令牌只显示这一次，请立即配置到 media-worker（LUNARIS_MEDIA_TOKEN）；重新生成后旧令牌立即失效"})
}

func (s *Server) adminMediaJobs(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	st := r.URL.Query().Get("status")
	if st != "" && st != "queued" && st != "running" && st != "done" && st != "failed" && st != "canceled" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "status 无效")
		return
	}
	rows, err := s.DB.Query(ctx, `SELECT `+videoJobCols+`, u.email FROM video_jobs j JOIN users u ON u.id=j.user_id
		WHERE ($1='' OR j.status=$1) ORDER BY j.created_at DESC LIMIT 100`, st)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var email string
		j := &videoJob{}
		var meta, res []byte
		if rows.Scan(&j.ID, &j.UserID, &j.OrgID, &j.ChatID, &j.FileID, &j.SourceKind, &j.SourceURL, &j.Platform, &j.Title,
			&j.Status, &j.Stage, &j.Progress, &j.DurationMs, &meta, &res, &j.WantSummary, &j.ErrorCode, &j.ErrorMsg, &j.CostMicro, &j.Attempts, &j.WorkerID,
			&j.SourceExpiresAt, &j.ExpiresAt, &j.StartedAt, &j.FinishedAt, &j.CreatedAt, &j.UpdatedAt, &email) != nil {
			continue
		}
		it := map[string]any{"id": j.ID, "userId": j.UserID, "email": email, "status": j.Status, "stage": j.Stage, "progress": j.Progress,
			"sourceKind": j.SourceKind, "title": j.Title, "url": j.SourceURL, "platform": j.Platform, "durationMs": j.DurationMs,
			"costAmount": amtOf(j.CostMicro), "attempts": j.Attempts, "workerId": j.WorkerID, "createdAt": j.CreatedAt, "finishedAt": j.FinishedAt, "error": nil}
		if j.ErrorCode != nil {
			it["error"] = map[string]any{"code": *j.ErrorCode, "message": deref(j.ErrorMsg)}
		}
		out = append(out, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "currency": s.currencyOf(ctx)})
}
