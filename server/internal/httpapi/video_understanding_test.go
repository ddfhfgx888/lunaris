package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 视频理解总开关 settings.video_understanding：默认关闭；服务器“装了”ffmpeg / yt-dlp 也不会自动启用。
func TestVideoUnderstandingSwitch(t *testing.T) {
	e, ch, tok := m5Setup(t)
	ctx := context.Background()
	// 媒体组件全部就绪（假 ffmpeg + 假 yt-dlp），但不写总开关
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 60_000, Format: "mov", HasVideo: true, HasAudio: true}, frames: 3}
	e.s.vid.mu.Lock()
	e.s.vid.fake = ext
	e.s.vid.ytdlp = &fakeYtdlp{dir: t.TempDir(), meta: map[string]string{}}
	e.s.vid.det, e.s.vid.detKey = mediaDetect{}, "x"
	e.s.vid.mu.Unlock()
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper-1", "channelId": ch, "upstreamName": "whisper-1", "capabilities": []string{"transcription"}})
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance_micro) SELECT id, 100000000 FROM users WHERE email='a@x.com'
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)

	// ---- 默认关闭 ----
	if bootstrapOf(e)["videoUnderstanding"] != false {
		t.Fatal("默认 bootstrap.videoUnderstanding 应为 false（即使检测到 ffmpeg）")
	}
	if c, b := e.uploadVideo(tok, "a.mp4", []byte("x")); c != 403 || errCode(b) != "video.disabled" {
		t.Fatalf("关闭时 POST /videos 应 403 video.disabled: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/videos", tok, map[string]any{"url": "https://www.youtube.com/watch?v=abc"}); c != 403 || errCode(b) != "video.disabled" {
		t.Fatalf("关闭时链接解析应 403 video.disabled: %d %s", c, b)
	}
	if c, b := e.call("GET", api5+"/videos/00000000-0000-0000-0000-000000000000", tok, nil); c != 403 || errCode(b) != "video.disabled" {
		t.Fatalf("关闭时 GET /videos/{id} 应 403: %d %s", c, b)
	}
	c, b := e.call("GET", api5+"/videos", tok, nil)
	lv := jsonOf[map[string]any](b)
	if c != 200 || lv["available"] != false || lv["enabled"] != false || len(lv["data"].([]any)) != 0 {
		t.Fatalf("关闭时 GET /videos 应为空列表且 available=false: %d %s", c, b)
	}
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/media", tok, nil)))
	if st["enabled"] != false || st["runtimeReady"] != true || st["available"] != false || st["linkAvailable"] != false || st["linkRuntimeReady"] != true ||
		!strings.Contains(fmt.Sprint(st["unavailableReason"]), "未开启") {
		t.Fatalf("管理端应区分总开关与组件状态: %v", st)
	}
	// 聊天：视频附件不解析（不建任务），上下文提示“视频理解未开启”；含平台链接也不注册 media_link / video_inspect
	fid := jsonOf[struct{ ID string }](mustBody(e.upload(api5+"/files", tok, "clip.mp4", "video/mp4", []byte("fake-video")))).ID
	chat := newChat5(e, tok)
	if c, out := e.sendWith(tok, chat, map[string]any{"text": "看看这个视频 https://www.youtube.com/watch?v=abc", "model": "demo", "fileIds": []string{fid}}, nil); c != 200 || !strings.Contains(out, "message.end") {
		t.Fatalf("发送: %d %s", c, out)
	}
	body := e.last()
	raw, _ := json.Marshal(body)
	if !strings.Contains(string(raw), "视频理解未开启") {
		t.Fatalf("上下文应提示视频理解未开启: %.1500s", raw)
	}
	if names := toolNamesOf(body); contains(names, "media_link") || contains(names, "video_inspect") {
		t.Fatalf("关闭时不应注册 media_link / video_inspect: %v", names)
	}
	var n int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM video_jobs`).Scan(&n)
	if n != 0 {
		t.Fatalf("关闭时不应建视频任务: %d", n)
	}
	if ext.calls.Load() != 0 {
		t.Fatal("关闭时不应调用媒体处理")
	}

	// ---- 设置校验 ----
	for _, bad := range []any{map[string]any{}, map[string]any{"enabled": "yes"}, true} {
		if c, _ := e.call("PUT", api5+"/platform/settings/video_understanding", tok, bad); c != 400 {
			t.Fatalf("非法设置应 400: %v → %d", bad, c)
		}
	}
	if c, b := e.call("PUT", api5+"/platform/settings/video_understanding", tok, map[string]any{"enabled": true, "x": 1}); c != 204 {
		t.Fatalf("打开总开关: %d %s", c, b)
	}
	var stored string
	_ = e.s.DB.QueryRow(ctx, `SELECT value::text FROM settings WHERE key='video_understanding'`).Scan(&stored)
	if strings.Contains(stored, `"x"`) {
		t.Fatalf("只应保存 enabled: %s", stored)
	}

	// ---- 打开后 ----
	if bootstrapOf(e)["videoUnderstanding"] != true {
		t.Fatal("打开总开关且组件就绪后 videoUnderstanding 应为 true")
	}
	c, b = e.uploadVideo(tok, "b.mp4", []byte("fake-video-bytes"))
	if c != 202 {
		t.Fatalf("打开后上传应 202: %d %s", c, b)
	}
	v := e.waitVideo(t, tok, jsonOf[struct{ ID string }](b).ID)
	if v["status"] != "done" {
		t.Fatalf("打开后应处理完成: %v", v)
	}
	lv = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/videos", tok, nil)))
	if lv["enabled"] != true || lv["available"] != true || len(lv["data"].([]any)) != 1 {
		t.Fatalf("打开后列表: %v", lv)
	}
	// 再关掉：已有任务的帧 / 详情也不再提供，但用户仍可删除
	if c, _ := e.call("PUT", api5+"/platform/settings/video_understanding", tok, map[string]any{"enabled": false}); c != 204 {
		t.Fatal("关闭总开关失败")
	}
	if bootstrapOf(e)["videoUnderstanding"] != false {
		t.Fatal("关闭后 videoUnderstanding 应为 false")
	}
	id := v["id"].(string)
	if c, _ := e.call("GET", api5+"/videos/"+id, tok, nil); c != 403 {
		t.Fatalf("关闭后详情应 403: %d", c)
	}
	if c, _ := e.call("DELETE", api5+"/videos/"+id, tok, nil); c != 204 {
		t.Fatalf("关闭后仍可删除旧任务: %d", c)
	}
}

// 远端 worker：总开关关闭时 claim 不派发任务（即使有排队任务）。
func TestVideoUnderstandingSwitchWorker(t *testing.T) {
	e, _, tok := videoSetup(t, nil) // 总开关已打开
	ctx := context.Background()
	e.call("PUT", api5+"/platform/media/worker", tok, map[string]any{"mode": "remote"})
	_, b := e.call("POST", api5+"/platform/media/worker/token", tok, nil)
	wtok := jsonOf[struct{ Token string }](b).Token
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance_micro) SELECT id, 100000000 FROM users WHERE email='a@x.com'
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)
	if c, b := e.uploadVideo(tok, "a.mp4", []byte("fake-video")); c != 202 {
		t.Fatalf("上传: %d %s", c, b)
	}
	claim := func() int {
		req, _ := http.NewRequest("POST", e.srv.URL+api5+"/internal/media/claim", strings.NewReader("{}"))
		req.Header.Set("Authorization", "Bearer "+wtok)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE settings SET value='{"enabled":false}' WHERE key='video_understanding'`)
	if c := claim(); c != 204 {
		t.Fatalf("总开关关闭时不应派发任务: %d", c)
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE settings SET value='{"enabled":true}' WHERE key='video_understanding'`)
	if c := claim(); c != 200 {
		t.Fatalf("打开后应派发排队任务: %d", c)
	}
}
