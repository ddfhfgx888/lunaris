package httpapi

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 远端媒体处理节点（cmd/media-worker）的内部接口：/api/v1/internal/media/*，共享令牌认证（只存哈希）。
// worker 经 WireGuard 直连后端；经 Cloudflare 进来的请求（带 CF-Ray / CF-Connecting-IP）一律当作不存在，避免内部接口暴露在公网入口。

const workerUploadMax = 400 << 20 // /complete 请求体上限（音轨分段 + 帧）

func (s *Server) mediaWorkerRoutes(r chiRouter) {
	r.Post("/internal/media/claim", s.workerAuth(s.workerClaim))
	r.Get("/internal/media/jobs/{id}/source", s.workerAuth(s.workerSource))
	r.Post("/internal/media/jobs/{id}/progress", s.workerAuth(s.workerProgress))
	r.Post("/internal/media/jobs/{id}/complete", s.workerAuth(s.workerComplete))
	r.Post("/internal/media/jobs/{id}/fail", s.workerAuth(s.workerFail))
}

func workerName(r *http.Request) string {
	n := strings.TrimSpace(r.Header.Get("X-Lunaris-Worker"))
	if n == "" || len(n) > 64 || strings.ContainsAny(n, "\r\n\x00") {
		return "worker"
	}
	return "remote:" + n
}

func (s *Server) workerAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("CF-Ray") != "" || r.Header.Get("CF-Connecting-IP") != "" {
			http.NotFound(w, r)
			return
		}
		cfg := s.workerCfg(r.Context())
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || cfg.TokenHash == "" || subtle.ConstantTimeCompare([]byte(hashToken(strings.TrimSpace(tok))), []byte(cfg.TokenHash)) != 1 {
			writeErr(w, http.StatusUnauthorized, "worker.unauthorized", "worker 令牌无效")
			return
		}
		if cfg.Mode != "remote" {
			writeErr(w, http.StatusConflict, "worker.not_remote", "后端处于本机处理模式（media_worker.mode=local），请在管理端切换为远端节点")
			return
		}
		s.noteWorkerSeen(workerName(r))
		next(w, r)
	}
}

func (s *Server) workerClaim(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.videoUnderstandingOn(ctx) { // 总开关关闭：不派发任务
		w.WriteHeader(http.StatusNoContent)
		return
	}
	j, err := s.claimVideoJob(ctx, workerName(r))
	if err != nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	o := s.mediaOptsFor(ctx, j)
	writeJSON(w, http.StatusOK, map[string]any{"job": media.ClaimedJob{ID: j.ID, SourceKind: j.SourceKind, Title: j.Title, Options: media.ClaimOptions{
		MaxDurationMs: o.MaxDurationMs, MaxFrames: o.MaxFrames, LongEdge: o.LongEdge, SceneThreshold: o.SceneThreshold,
		TimeoutSec: int(videoTimeout(o.MaxDurationMs).Seconds()),
	}}})
}

// workerJob 取本 worker 正在处理的任务（不是它领的、已结束或已取消时返回 nil 并写 409 / 404）。
func (s *Server) workerJob(w http.ResponseWriter, r *http.Request) *videoJob {
	j, err := s.loadVideoJob(r.Context(), chi.URLParam(r, "id"), "")
	if err != nil {
		writeErr(w, http.StatusNotFound, "video.not_found", "任务不存在")
		return nil
	}
	if j.Status != "running" || deref(j.WorkerID) != workerName(r) {
		writeErr(w, http.StatusConflict, "video.canceled", "任务已取消或已被其它节点接管")
		return nil
	}
	return j
}

func (s *Server) workerSource(w http.ResponseWriter, r *http.Request) {
	j := s.workerJob(w, r)
	if j == nil {
		return
	}
	data, err := s.videoSource(r.Context(), j)
	if err != nil {
		e := media.AsError(err)
		s.failVideo(r.Context(), j.ID, e.Code, e.Msg)
		writeErr(w, http.StatusGone, e.Code, e.Msg)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(data)
}

func (s *Server) workerProgress(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Stage    string       `json:"stage"`
		Progress int          `json:"progress"`
		Probe    *media.Probe `json:"probe"`
	}
	if !decode(w, r, &in) {
		return
	}
	j := s.workerJob(w, r)
	if j == nil {
		return
	}
	if in.Probe != nil {
		if err := s.onVideoProbe(r.Context(), j, *in.Probe); err != nil {
			s.failVideoErr(r.Context(), j.ID, err)
			var code, msg string
			if ge, ok := err.(*gateErr); ok {
				code, msg = ge.Code, ge.Msg
			} else {
				e := media.AsError(err)
				code, msg = e.Code, e.Msg
			}
			writeErr(w, http.StatusConflict, code, msg)
			return
		}
	}
	s.setVideoProgress(r.Context(), j.ID, "media", min(max(in.Progress, 1), 60))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) workerComplete(w http.ResponseWriter, r *http.Request) {
	j := s.workerJob(w, r)
	if j == nil {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, workerUploadMax)
	mr, err := r.MultipartReader()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "需要 multipart 请求")
		return
	}
	var meta media.CompleteMeta
	audio := map[string][]byte{}
	frames := map[string][]byte{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			writeErr(w, http.StatusBadRequest, "request.invalid", "请求体读取失败或过大")
			return
		}
		name := part.FormName()
		switch {
		case name == "result":
			b, _ := io.ReadAll(io.LimitReader(part, 2<<20))
			if json.Unmarshal(b, &meta) != nil {
				writeErr(w, http.StatusBadRequest, "request.invalid", "result 无法解析")
				return
			}
		case strings.HasPrefix(name, "audio_") && len(audio) < 64:
			b, _ := io.ReadAll(io.LimitReader(part, 25<<20+1))
			if len(b) > 25<<20 {
				writeErr(w, http.StatusRequestEntityTooLarge, "request.invalid", "音轨分段过大")
				return
			}
			audio[strings.TrimPrefix(name, "audio_")] = b
		case strings.HasPrefix(name, "frame_") && len(frames) < 96:
			b, _ := io.ReadAll(io.LimitReader(part, 4<<20+1))
			if len(b) > 4<<20 {
				writeErr(w, http.StatusRequestEntityTooLarge, "request.invalid", "帧图片过大")
				return
			}
			frames[strings.TrimPrefix(name, "frame_")] = b
		}
		part.Close()
	}
	res := &media.Result{Probe: meta.Probe, Warnings: meta.Warnings}
	for _, a := range meta.Audio {
		if b := audio[fmt.Sprint(a.Index)]; len(b) > 0 {
			a.Data = b
			res.Audio = append(res.Audio, a)
		}
	}
	for _, f := range meta.Frames {
		if b := frames[fmt.Sprint(f.Index)]; len(b) > 0 && len(b) >= 3 && b[0] == 0xFF && b[1] == 0xD8 { // 只收 JPEG
			f.Data = b
			res.Frames = append(res.Frames, f)
		}
	}
	if meta.Probe.DurationMs <= 0 {
		writeErr(w, http.StatusBadRequest, "request.invalid", "缺少探测结果")
		return
	}
	if lim := s.maxVideoMs(r.Context(), j.UserID, j.OrgID); meta.Probe.DurationMs > lim {
		s.failVideo(r.Context(), j.ID, "video.too_long", tooLongMsg(meta.Probe.DurationMs, lim))
		writeErr(w, http.StatusConflict, "video.too_long", tooLongMsg(meta.Probe.DurationMs, lim))
		return
	}
	s.setVideoProgress(r.Context(), j.ID, "transcribe", 61)
	s.genWG.Add(1)
	go func() { // 转写 / 摘要可能较久：后台完成，worker 不用等
		defer s.genWG.Done()
		s.finishVideo(context.WithoutCancel(r.Context()), j, res)
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) workerFail(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	if !decode(w, r, &in) {
		return
	}
	j := s.workerJob(w, r)
	if j == nil {
		return
	}
	code := in.Code
	if !strings.HasPrefix(code, "video.") || len(code) > 40 {
		code = "video.process_failed"
	}
	msg := strings.TrimSpace(in.Message)
	if msg == "" || len([]rune(msg)) > 200 {
		msg = "视频处理失败，文件可能已损坏或格式不受支持"
	}
	s.failVideo(r.Context(), j.ID, code, msg)
	w.WriteHeader(http.StatusNoContent)
}
