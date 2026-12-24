package httpapi

import (
	"context"
	"encoding/json"
)

// 视频生成总开关：settings.video_generation = {"enabled": true|false}，默认关闭（代码保留，对用户端完全隐藏）。
// 关闭时：POST /generations 不接受 kind=video、GET /models?kind=video 为空、generate_video 工具不注册、
// 生成列表不含视频、/me/plan 和 default-models 不返回视频项、拉取模型列表不展示视频模型。
func (s *Server) videoEnabled(ctx context.Context) bool {
	var v json.RawMessage
	if s.DB == nil || s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='video_generation'`).Scan(&v) != nil {
		return false
	}
	var m struct {
		Enabled bool `json:"enabled"`
	}
	return json.Unmarshal(v, &m) == nil && m.Enabled
}

// 视频理解总开关：settings.video_understanding = {"enabled": true|false}，默认关闭（没有这条设置 = 关闭）。
// 只有总开关打开、且媒体组件可用（本机 ffmpeg + ffprobe，或远端 worker 令牌）时视频理解才可用；
// 服务器装了 ffmpeg / yt-dlp 不会自动启用。关闭时：bootstrap.videoUnderstanding=false、POST /videos 等返回 403 video.disabled、
// 聊天不解析视频附件（上下文里提示“视频理解未开启”）、media_link 与 video_inspect 工具不注册、本机与远端 worker 都不领取任务。
const keyVideoUnderstanding = "video_understanding"

func (s *Server) videoUnderstandingOn(ctx context.Context) bool {
	if s.DB == nil {
		return false
	}
	var m struct {
		Enabled bool `json:"enabled"`
	}
	return s.loadSetting(ctx, keyVideoUnderstanding, &m) && m.Enabled
}

// visibleDefaults：bootstrap 里的平台默认模型，视频生成关闭时去掉 video 项。
func (s *Server) visibleDefaults(ctx context.Context) map[string]string {
	d := s.platformDefaults(ctx)
	if !s.videoEnabled(ctx) {
		delete(d, "video")
	}
	return d
}
