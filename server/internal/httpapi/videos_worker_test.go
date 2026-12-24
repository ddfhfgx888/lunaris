package httpapi

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 远端模式：用 internal/media 的 Worker（注入假处理器）走完整协议：领任务 → 取原件 → 探测上报 → 上传产物 → 后端转写、计费、完成。
func TestMediaWorkerRemoteProtocol(t *testing.T) {
	e, ch, tok := videoSetup(t, nil)
	e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"ffmpegPath": "/nonexistent/ffmpeg", "ffprobePath": "/nonexistent/ffprobe"})
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper-1", "channelId": ch, "upstreamName": "whisper-1", "capabilities": []string{"transcription"}})
	ctx := context.Background()
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance_micro) SELECT id, 100000000 FROM users WHERE email='a@x.com'
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)

	// 远端模式但还没有令牌：功能关闭
	if c, _ := e.call("PUT", api5+"/platform/media/worker", tok, map[string]any{"mode": "remote"}); c != 200 {
		t.Fatalf("切换远端: %d", c)
	}
	if bootstrapOf(e)["videoUnderstanding"] != false {
		t.Fatal("远端模式未配置令牌时应不可用")
	}
	if c, _ := e.call("PUT", api5+"/platform/media/worker", tok, map[string]any{"mode": "cloud"}); c != 400 {
		t.Fatalf("非法模式应 400: %d", c)
	}
	_, b := e.call("POST", api5+"/platform/media/worker/token", tok, nil)
	wtok := jsonOf[struct{ Token string }](b).Token
	if bootstrapOf(e)["videoUnderstanding"] != true {
		t.Fatal("远端模式配置令牌后应可用")
	}

	// 鉴权：错误令牌 401；经 Cloudflare 进来的请求 404
	claim := func(token string, hdr map[string]string) int {
		req, _ := http.NewRequest("POST", e.srv.URL+api5+"/internal/media/claim", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+token)
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	if c := claim("lmw_wrong", nil); c != 401 {
		t.Fatalf("错误令牌应 401: %d", c)
	}
	if c := claim(wtok, map[string]string{"CF-Ray": "abc"}); c != 404 {
		t.Fatalf("经 CDN 的请求应 404: %d", c)
	}
	if c := claim(wtok, nil); c != 204 {
		t.Fatalf("没有任务应 204: %d", c)
	}

	// 远端模式上传：不在后端探测，直接排队
	c, b := e.uploadVideo(tok, "talk.mp4", []byte("remote-video"))
	if c != 202 {
		t.Fatalf("上传: %d %s", c, b)
	}
	id := jsonOf[struct{ ID string }](b).ID
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 90_000, Format: "mov", HasVideo: true, HasAudio: true}, frames: 4}
	w := &media.Worker{Server: e.srv.URL, Token: wtok, Name: "vm1", Extractor: ext}
	job, err := w.Claim(ctx)
	if err != nil || job == nil || job.ID != id || job.Options.MaxFrames != 32 {
		t.Fatalf("领取: %v %+v", err, job)
	}
	w.Process(ctx, job)
	v := e.waitVideo(t, tok, id)
	if v["status"] != "done" || len(v["frames"].([]any)) != 4 || v["transcript"] == nil {
		t.Fatalf("远端处理结果: %v", v)
	}
	var wid string
	_ = e.s.DB.QueryRow(ctx, `SELECT worker_id FROM video_jobs WHERE id=$1`, id).Scan(&wid)
	if wid != "remote:vm1" {
		t.Fatalf("worker_id: %q", wid)
	}
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/media", tok, nil)))
	if wk := st["worker"].(map[string]any); wk["lastWorker"] != "remote:vm1" || wk["lastSeenAt"] == nil || wk["tokenSet"] != true {
		t.Fatalf("管理端应显示 worker 最近来访: %v", wk)
	}

	// 探测后超时长：后端拒绝（409），任务失败为 video.too_long
	_, _ = e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "短", "isDefault": true, "limits": map[string]any{"maxVideoMinutes": 1}})
	_, b = e.uploadVideo(tok, "long.mp4", []byte("remote-video-2"))
	id2 := jsonOf[struct{ ID string }](b).ID
	job, _ = w.Claim(ctx)
	if job == nil || job.Options.MaxDurationMs != 60_000 {
		t.Fatalf("领取应带套餐时长上限: %+v", job)
	}
	job.Options.MaxDurationMs = 0 // 让 worker 自己的检查放过，由后端在探测上报时按真实时长拒绝
	ext.mu.Lock()
	ext.probe.DurationMs = 125_000
	ext.mu.Unlock()
	w.Process(ctx, job)
	v = e.waitVideo(t, tok, id2)
	if v["status"] != "failed" || v["error"].(map[string]any)["code"] != "video.too_long" {
		t.Fatalf("超时长应失败: %v", v)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE plans SET max_video_minutes=0`)

	// 别的节点不能动这个任务；任务删除后 worker 上报得到 409
	_, b = e.uploadVideo(tok, "c.mp4", []byte("remote-video-3"))
	id3 := jsonOf[struct{ ID string }](b).ID
	job, _ = w.Claim(ctx)
	other := &media.Worker{Server: e.srv.URL, Token: wtok, Name: "vm2", Extractor: ext}
	if code, _, _ := otherPost(other, ctx, "/jobs/"+id3+"/fail"); code != 409 {
		t.Fatalf("别的节点上报应 409: %d", code)
	}
	e.call("DELETE", api5+"/videos/"+id3, tok, nil)
	if code, _, _ := otherPost(w, ctx, "/jobs/"+job.ID+"/progress"); code != 404 {
		t.Fatalf("任务删除后上报应 404: %d", code)
	}

	// 领取后中断（租约过期）可被重新领取；回到本机模式后 worker 接口 409
	_, b = e.uploadVideo(tok, "d.mp4", []byte("remote-video-4"))
	id4 := jsonOf[struct{ ID string }](b).ID
	if j, _ := w.Claim(ctx); j == nil || j.ID != id4 {
		t.Fatal("应领到任务")
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE video_jobs SET lease_until=now()-interval '1 minute' WHERE id=$1`, id4)
	if j, _ := other.Claim(ctx); j == nil || j.ID != id4 {
		t.Fatal("租约过期后应可被其它节点接管")
	}
	// 在转写阶段中断（服务重启）的也能重新领取，不会一直停在处理中
	_, _ = e.s.DB.Exec(ctx, `UPDATE video_jobs SET stage='transcribe', attempts=1, lease_until=now()-interval '6 minutes' WHERE id=$1`, id4)
	if j, _ := w.Claim(ctx); j == nil || j.ID != id4 {
		t.Fatal("转写阶段中断的任务应可重新领取")
	}
	e.call("PUT", api5+"/platform/media/worker", tok, map[string]any{"mode": "local"})
	if c := claim(wtok, nil); c != 409 {
		t.Fatalf("本机模式下 worker 接口应 409: %d", c)
	}
}

func otherPost(w *media.Worker, ctx context.Context, path string) (int, []byte, error) {
	return w.PostJSON(ctx, path, map[string]any{"code": "video.process_failed", "message": "x", "stage": "media", "progress": 10})
}
