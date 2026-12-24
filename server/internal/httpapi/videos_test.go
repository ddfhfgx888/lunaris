package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 假媒体处理器：不调用 ffmpeg，按设定的探测结果生成音轨分段与帧（真实 JPEG），其余流程（时长检查、计费、转写、存储、上下文）走真实代码。
type fakeVideoExt struct {
	mu     sync.Mutex
	probe  media.Probe
	err    error
	frames int
	gate   chan struct{} // 非 nil 时 Extract 在探测后等它关闭（模拟处理中）
	calls  atomic.Int32
}

func (f *fakeVideoExt) Detect(context.Context) (string, string) {
	return "ffmpeg version 7.1-fake", "ffprobe version 7.1-fake"
}

func (f *fakeVideoExt) ProbeReader(_ context.Context, src io.Reader, _ int64) (media.Probe, error) {
	b, _ := io.ReadAll(src)
	if string(b) == "not-a-video" {
		return media.Probe{}, &media.Error{Code: "video.unsupported_format", Msg: "无法识别的视频格式"}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.probe, nil
}

func tinyJPEG() []byte {
	var b bytes.Buffer
	_ = jpeg.Encode(&b, image.NewRGBA(image.Rect(0, 0, 32, 18)), nil)
	return b.Bytes()
}

func (f *fakeVideoExt) Extract(ctx context.Context, src io.Reader, o media.Options) (*media.Result, error) {
	f.calls.Add(1)
	_, _ = io.ReadAll(src)
	f.mu.Lock()
	p, ferr, nf, gate := f.probe, f.err, f.frames, f.gate
	f.mu.Unlock()
	if o.MaxDurationMs > 0 && p.DurationMs > o.MaxDurationMs {
		return nil, &media.Error{Code: "video.too_long", Msg: "视频时长超过当前套餐的上限"}
	}
	if o.OnProbe != nil {
		if err := o.OnProbe(p); err != nil {
			return nil, err
		}
	}
	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	if ferr != nil {
		return nil, ferr
	}
	res := &media.Result{Probe: p}
	if p.HasAudio && !o.SkipAudio {
		for start := int64(0); start < p.DurationMs; start += 600_000 {
			res.Audio = append(res.Audio, media.AudioSegment{Index: len(res.Audio), StartMs: start, DurMs: min(600_000, p.DurationMs-start), Data: []byte("m4a")})
		}
	}
	if p.HasVideo && !o.SkipFrames {
		for i := 0; i < nf; i++ {
			res.Frames = append(res.Frames, media.Frame{Index: i, TMs: int64(i) * p.DurationMs / int64(max(nf, 1)), W: 32, H: 18, Data: tinyJPEG()})
		}
	}
	return res, nil
}

func videoSetup(t *testing.T, ext *fakeVideoExt) (*env, string, string) {
	t.Helper()
	e, ch, tok := m5Setup(t)
	// 视频理解总开关默认关闭；这里的用例测打开后的行为（默认关闭见 TestVideoUnderstandingSwitch）
	if _, err := e.s.DB.Exec(context.Background(), `INSERT INTO settings (key,value) VALUES ('video_understanding','{"enabled":true}')
		ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`); err != nil {
		t.Fatal(err)
	}
	if ext != nil {
		e.s.vid.mu.Lock()
		e.s.vid.fake = ext
		e.s.vid.det = mediaDetect{}
		e.s.vid.detKey = "x"
		e.s.vid.mu.Unlock()
	}
	return e, ch, tok
}

func (e *env) uploadVideo(tok, name string, data []byte) (int, []byte) {
	return e.upload(api5+"/videos", tok, name, "video/mp4", data)
}

func (e *env) waitVideo(t *testing.T, tok, id string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for {
		c, b := e.call("GET", api5+"/videos/"+id, tok, nil)
		if c != 200 {
			t.Fatalf("GET video: %d %s", c, b)
		}
		v := jsonOf[map[string]any](b)
		if st := v["status"]; st == "done" || st == "failed" || st == "canceled" {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("视频任务没有结束: %s", b)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestVideoUnavailableWithoutFFmpeg(t *testing.T) {
	e, _, tok := videoSetup(t, nil)
	// 测试机没有 ffmpeg（或路径指向不存在的命令）：视频功能关闭，明确提示而不是静默失败
	e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"ffmpegPath": "/nonexistent/ffmpeg", "ffprobePath": "/nonexistent/ffprobe"})
	if bootstrapOf(e)["videoUnderstanding"] != false {
		t.Fatal("没有 ffmpeg 时 bootstrap.videoUnderstanding 应为 false")
	}
	c, b := e.uploadVideo(tok, "a.mp4", []byte("x"))
	if c != 503 || errCode(b) != "video.unavailable" || !strings.Contains(string(b), "ffmpeg") {
		t.Fatalf("应 503 video.unavailable 并说明原因: %d %s", c, b)
	}
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/media", tok, nil)))
	if st["available"] != false || !strings.Contains(fmt.Sprint(st["unavailableReason"]), "ffmpeg") {
		t.Fatalf("管理端应提示不可用原因: %v", st)
	}
	// 聊天里的视频附件：上下文里告诉模型视频理解未开启（不会读取 20MB 原文件内容）
	fid := jsonOf[struct{ ID string }](mustBody(e.upload(api5+"/files", tok, "clip.mp4", "video/mp4", []byte("fake-video")))).ID
	chat := newChat5(e, tok)
	if c, out := e.sendWith(tok, chat, map[string]any{"text": "看看这个视频", "model": "demo", "fileIds": []string{fid}}, nil); c != 200 || !strings.Contains(out, "message.end") {
		t.Fatalf("发送: %d %s", c, out)
	}
	if body, _ := json.Marshal(e.last()); !strings.Contains(string(body), "暂未开启视频理解") {
		t.Fatalf("上下文应说明视频理解未开启: %s", body)
	}
}

func TestVideoUploadPipelineAndBilling(t *testing.T) {
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 1_300_000, Format: "mov", HasVideo: true, HasAudio: true, Width: 1280, Height: 720}, frames: 5}
	e, ch, tok := videoSetup(t, ext)
	if c, b := e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper-1", "channelId": ch, "upstreamName": "whisper-1",
		"capabilities": []string{"transcription"}, "pricePerCall": 0.01}); c != 201 {
		t.Fatalf("听写模型: %d %s", c, b)
	}
	if bootstrapOf(e)["videoUnderstanding"] != true {
		t.Fatal("检测到（假）ffmpeg 时 videoUnderstanding 应为 true")
	}
	ctx := context.Background()
	var uid string
	_ = e.s.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE email='a@x.com'`).Scan(&uid)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 100000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`, uid)

	c, b := e.uploadVideo(tok, "lecture.mp4", []byte("fake-video-bytes"))
	if c != 202 {
		t.Fatalf("上传: %d %s", c, b)
	}
	id := jsonOf[struct{ ID string }](b).ID
	v := e.waitVideo(t, tok, id)
	if v["status"] != "done" || v["duration"] != "21:40" {
		t.Fatalf("应处理完成: %v", v)
	}
	frames := v["frames"].([]any)
	if len(frames) != 5 {
		t.Fatalf("帧数: %d", len(frames))
	}
	f0 := frames[1].(map[string]any)
	req, _ := http.NewRequest("GET", e.srv.URL+f0["url"].(string), nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != 200 || resp.Header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("取帧: %v %v", err, resp)
	}
	resp.Body.Close()
	tr := v["transcript"].(map[string]any)
	segs := tr["segments"].([]any)
	// 21:40 → 3 段（每段 10 分钟），假上游只回纯文本：每段一条，时间戳按段偏移（00:00 / 10:00 / 20:00）
	if len(segs) != 3 || segs[1].(map[string]any)["ts"] != "10:00" || segs[2].(map[string]any)["start"].(float64) != 1_200_000 || tr["precise"] != false {
		t.Fatalf("转写时间戳: %v", tr)
	}
	if !strings.Contains(segs[0].(map[string]any)["text"].(string), "你好") {
		t.Fatalf("转写内容: %v", segs)
	}
	// 计费：处理费 0.02 × 21.6667 分钟 = 0.433333，转写 3 次 × 0.01；场景 video
	var n int
	var sum int64
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*), COALESCE(sum(cost_micro),0) FROM usage_records WHERE user_id=$1 AND scene='video'`, uid).Scan(&n, &sum)
	if n != 4 || sum != 433333+30000 {
		t.Fatalf("视频用量记录: %d 条 合计 %d", n, sum)
	}
	if got := v["costAmount"].(float64); got < 0.4633 || got > 0.4634 {
		t.Fatalf("任务费用: %v", got)
	}
	var proc string
	_ = e.s.DB.QueryRow(ctx, `SELECT model_slug FROM usage_records WHERE user_id=$1 AND scene='video' AND cost_micro=433333`, uid).Scan(&proc)
	if proc != "video-processing" {
		t.Fatalf("处理费的模型名: %q", proc)
	}
	// 列表、别人看不到、删除后帧也没了
	if _, b := e.call("GET", api5+"/videos", tok, nil); !strings.Contains(string(b), id) {
		t.Fatalf("列表: %s", b)
	}
	c2, b2 := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "b@x.com", "password": "password1"})
	tok2 := jsonOf[tokenPair](b2).AccessToken
	if c2 != 201 {
		t.Fatal(string(b2))
	}
	if c, _ := e.call("GET", api5+"/videos/"+id, tok2, nil); c != 404 {
		t.Fatalf("他人不应看到: %d", c)
	}
	if c, _ := e.call("GET", api5+"/videos/"+id+"/frames/0", tok2, nil); c != 404 {
		t.Fatalf("他人不应取到帧: %d", c)
	}
	if c, _ := e.call("DELETE", api5+"/videos/"+id, tok, nil); c != 204 {
		t.Fatalf("删除: %d", c)
	}
	if c, _ := e.call("GET", api5+"/videos/"+id+"/frames/0", tok, nil); c != 404 {
		t.Fatalf("删除后帧应 404: %d", c)
	}
	var left int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM video_assets a JOIN video_jobs j ON j.id=a.job_id WHERE j.id=$1`, id).Scan(&left)
	if left != 0 {
		t.Fatal("删除后产物应全部删除")
	}
}

func TestVideoLimitsAndErrors(t *testing.T) {
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 125_000, Format: "mov", HasVideo: true, HasAudio: false}, frames: 2}
	e, _, tok := videoSetup(t, ext)
	ctx := context.Background()
	var uid string
	_ = e.s.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE email='a@x.com'`).Scan(&uid)
	// 余额计费（没有套餐）且余额为 0：按时长估算后 402
	if c, b := e.uploadVideo(tok, "a.mp4", []byte("v")); c != 402 || errCode(b) != "billing.insufficient" {
		t.Fatalf("余额不足应 402: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 100000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`, uid)
	// 套餐时长上限 1 分钟：2:05 的视频 413 video.too_long
	c, b := e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "短", "isDefault": true, "limits": map[string]any{"maxVideoMinutes": 1}})
	if c != 201 {
		t.Fatalf("建套餐: %d %s", c, b)
	}
	if !strings.Contains(string(b), `"maxVideoMinutes":1`) {
		t.Fatalf("套餐应返回 maxVideoMinutes: %s", b)
	}
	if c, b := e.uploadVideo(tok, "a.mp4", []byte("v")); c != 413 || errCode(b) != "video.too_long" || !strings.Contains(string(b), "02:05") {
		t.Fatalf("超时长应 413: %d %s", c, b)
	}
	if c, _ := e.call("POST", api5+"/platform/plans", tok, map[string]any{"name": "非法", "limits": map[string]any{"maxVideoMinutes": -1}}); c != 400 {
		t.Fatalf("负数时长应 400: %d", c)
	}
	planID := jsonOf[struct{ ID string }](b).ID
	_ = planID
	_, _ = e.s.DB.Exec(ctx, `UPDATE plans SET max_video_minutes=0`) // 0 = 不限
	// 格式不对
	if c, b := e.uploadVideo(tok, "a.mp4", []byte("not-a-video")); c != 400 || errCode(b) != "video.unsupported_format" {
		t.Fatalf("坏文件应 400: %d %s", c, b)
	}
	// 非视频文件
	if c, _ := e.upload(api5+"/videos", tok, "a.txt", "text/plain", []byte("hello")); c != 400 {
		t.Fatalf("文本文件应 400: %d", c)
	}
	// 处理失败：中文原因，不透出内部错误
	ext.mu.Lock()
	ext.err = &media.Error{Code: "video.process_failed", Msg: "视频处理失败，文件可能已损坏或格式不受支持"}
	ext.mu.Unlock()
	_, b = e.uploadVideo(tok, "a.mp4", []byte("v"))
	v := e.waitVideo(t, tok, jsonOf[struct{ ID string }](b).ID)
	if v["status"] != "failed" || v["error"].(map[string]any)["code"] != "video.process_failed" {
		t.Fatalf("失败任务: %v", v)
	}
	// 没有声音：完成，只有帧，警告里说明
	ext.mu.Lock()
	ext.err = nil
	ext.mu.Unlock()
	_, b = e.uploadVideo(tok, "a.mp4", []byte("v"))
	v = e.waitVideo(t, tok, jsonOf[struct{ ID string }](b).ID)
	if v["status"] != "done" || v["transcript"] != nil || !strings.Contains(fmt.Sprint(v["warnings"]), "没有声音") {
		t.Fatalf("无声视频: %v", v)
	}
	// 每人同时最多 4 个进行中的任务
	gate := make(chan struct{})
	ext.mu.Lock()
	ext.gate = gate
	ext.mu.Unlock()
	defer close(gate)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO video_jobs (user_id, source_kind, status) SELECT $1, 'upload', 'queued' FROM generate_series(1,4)`, uid)
	if c, b := e.uploadVideo(tok, "a.mp4", []byte("v")); c != 429 || errCode(b) != "video.busy" {
		t.Fatalf("排队过多应 429: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM video_jobs WHERE status='queued' AND title=''`)
	// fileId 方式：复用同一文件的任务
	fid := jsonOf[struct{ ID string }](mustBody(e.upload(api5+"/files", tok, "c.mp4", "video/mp4", []byte("v")))).ID
	c1, b1 := e.call("POST", api5+"/videos", tok, map[string]any{"fileId": fid})
	c2, b2 := e.call("POST", api5+"/videos", tok, map[string]any{"fileId": fid})
	if c1 != 202 || c2 != 200 || jsonOf[struct{ ID string }](b1).ID != jsonOf[struct{ ID string }](b2).ID {
		t.Fatalf("同一文件应复用任务: %d %s / %d %s", c1, b1, c2, b2)
	}
	if c, _ := e.call("POST", api5+"/videos", tok, map[string]any{"fileId": "00000000-0000-0000-0000-000000000000"}); c != 404 {
		t.Fatalf("不存在的文件应 404: %d", c)
	}
	// 进行中的任务可以删除（取消）
	id := jsonOf[struct{ ID string }](b1).ID
	if c, _ := e.call("DELETE", api5+"/videos/"+id, tok, nil); c != 204 {
		t.Fatalf("删除进行中的任务: %d", c)
	}
}

func TestVideoChatIntegration(t *testing.T) {
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 65_000, Format: "mov", HasVideo: true, HasAudio: true}, frames: 3}
	e, ch, tok := videoSetup(t, ext)
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper-1", "channelId": ch, "upstreamName": "whisper-1", "capabilities": []string{"transcription"}})
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "vis", "channelId": ch, "upstreamName": "up-vis", "capabilities": []string{"vision"}})
	fid := jsonOf[struct{ ID string }](mustBody(e.upload(api5+"/files", tok, "clip.mp4", "video/mp4", []byte("fake-video")))).ID
	_, _ = e.s.DB.Exec(context.Background(), `INSERT INTO credit_accounts (user_id, balance_micro) SELECT id, 100000000 FROM users WHERE email='a@x.com'
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)

	// 看图模型：发送时触发解析，等待期间推送 video.progress，完成后上下文里有帧图与带时间戳的转写
	chat := newChat5(e, tok)
	c, out := e.sendWith(tok, chat, map[string]any{"text": "视频里说了什么", "model": "vis", "fileIds": []string{fid}}, nil)
	if c != 200 || !strings.Contains(out, "event: video.progress") || !strings.Contains(out, `"status":"done"`) {
		t.Fatalf("应推送 video.progress 并等到完成: %d %s", c, out)
	}
	body, _ := json.Marshal(e.last())
	s := string(body)
	if !strings.Contains(s, "image_url") || !strings.Contains(s, "[00:00–01:05]") || !strings.Contains(s, "你好") || !strings.Contains(s, "【关键帧】") {
		t.Fatalf("看图模型的上下文应含帧图与时间戳转写: %.2000s", s)
	}
	if !strings.Contains(systemOf(e.last()), "[mm:ss]") {
		t.Fatal("系统提示应说明时间戳写法")
	}
	var chatOfJob string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT COALESCE(chat_id::text,'') FROM video_jobs WHERE file_id=$1`, fid).Scan(&chatOfJob)
	if chatOfJob != chat {
		t.Fatal("任务应记录所在对话")
	}

	// 不支持看图的模型：只给转写并提示，不发图片
	chat2 := newChat5(e, tok)
	if c, out := e.sendWith(tok, chat2, map[string]any{"text": "总结一下", "model": "demo", "fileIds": []string{fid}}, nil); c != 200 || !strings.Contains(out, "message.end") {
		t.Fatalf("发送: %d %s", c, out)
	}
	body, _ = json.Marshal(e.last())
	if s := string(body); strings.Contains(s, "image_url") || !strings.Contains(s, "不支持看图") || !strings.Contains(s, "你好") {
		t.Fatalf("非看图模型: %.1500s", s)
	}
	if _, b := e.call("GET", api5+"/videos?fileId="+fid, tok, nil); !strings.Contains(string(b), `"status":"done"`) || strings.Count(string(b), `"sourceKind"`) != 1 {
		t.Fatalf("按文件查任务: %s", b)
	}
	if ext.calls.Load() != 1 {
		t.Fatalf("同一个文件只应处理一次，实际 %d 次", ext.calls.Load())
	}

	// 处理中超过等待时间：先按“处理中”回答
	gate := make(chan struct{})
	ext.mu.Lock()
	ext.gate = gate
	ext.mu.Unlock()
	defer close(gate)
	e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"waitSeconds": 1})
	fid2 := jsonOf[struct{ ID string }](mustBody(e.upload(api5+"/files", tok, "long.mp4", "video/mp4", []byte("fake-2")))).ID
	chat3 := newChat5(e, tok)
	if c, out := e.sendWith(tok, chat3, map[string]any{"text": "这个呢", "model": "vis", "fileIds": []string{fid2}}, nil); c != 200 || !strings.Contains(out, "video.progress") {
		t.Fatalf("发送: %d %s", c, out)
	}
	body, _ = json.Marshal(e.last())
	if !strings.Contains(string(body), "正在处理") {
		t.Fatalf("超时后应说明视频仍在处理: %.1500s", body)
	}
}

func TestVideoTranscriptionTimestamps(t *testing.T) {
	var verbose atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseMultipartForm(1 << 20)
		if r.FormValue("response_format") == "verbose_json" {
			verbose.Add(1)
			if r.FormValue("model") == "plain-only" {
				http.Error(w, "unsupported response_format", 400)
				return
			}
			writeJSON(w, 200, map[string]any{"text": "a b", "language": "chinese", "segments": []any{
				map[string]any{"start": 0.0, "end": 1.5, "text": " 第一句 "}, map[string]any{"start": 1.5, "end": 3.25, "text": "第二句"}}})
			return
		}
		writeJSON(w, 200, map[string]any{"text": " 整段文字 "})
	}))
	defer up.Close()
	r, _, err := forwardTranscriptionTS(context.Background(), &transcribeModel{Upstream: "w", BaseURL: up.URL}, "k", "a.m4a", "audio/mp4", []byte("x"))
	if err != nil || !r.precise || len(r.segs) != 2 || r.segs[1].S != 1500 || r.segs[1].E != 3250 || r.segs[0].Text != "第一句" || r.lang != "chinese" {
		t.Fatalf("句级时间戳: %v %+v", err, r)
	}
	r, _, err = forwardTranscriptionTS(context.Background(), &transcribeModel{Upstream: "plain-only", BaseURL: up.URL}, "k", "a.m4a", "audio/mp4", []byte("x"))
	if err != nil || r.precise || len(r.segs) != 1 || r.segs[0].Text != "整段文字" {
		t.Fatalf("上游不支持 verbose_json 时应退回普通请求: %v %+v", err, r)
	}
}

func TestVideoAdminAndSweep(t *testing.T) {
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 30_000, Format: "mov", HasVideo: true}, frames: 2}
	e, _, tok := videoSetup(t, ext)
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/media", tok, nil)))
	if st["available"] != true || st["mode"] != "local" || st["pricing"].(map[string]any)["pricePerMinute"] != 0.02 {
		t.Fatalf("管理端状态: %v", st)
	}
	if c, _ := e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"maxFrames": 2}); c != 400 {
		t.Fatalf("帧数越界应 400: %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"platforms": map[string]bool{"nope": true}}); c != 400 {
		t.Fatalf("未知平台应 400: %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"ffmpegPath": "-rf"}); c != 400 {
		t.Fatalf("以 - 开头的路径应 400: %d", c)
	}
	if c, b := e.call("PUT", api5+"/platform/media/settings", tok, map[string]any{"maxFrames": 48, "assetRetentionDays": 7}); c != 200 || !strings.Contains(string(b), `"maxFrames":48`) {
		t.Fatalf("保存设置: %d %s", c, b)
	}
	if c, _ := e.call("PUT", api5+"/platform/media/pricing", tok, map[string]any{"pricePerMinute": -1}); c != 400 {
		t.Fatalf("负单价应 400: %d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/media/pricing", tok, map[string]any{"pricePerMinute": 0.05}); c != 200 {
		t.Fatalf("改单价: %d", c)
	}
	c, b := e.call("POST", api5+"/platform/media/worker/token", tok, nil)
	tk := jsonOf[struct{ Token string }](b).Token
	if c != 200 || !strings.HasPrefix(tk, "lmw_") {
		t.Fatalf("生成令牌: %d %s", c, b)
	}
	if _, b := e.call("GET", api5+"/platform/settings", tok, nil); strings.Contains(string(b), "tokenHash") || strings.Contains(string(b), tk) {
		t.Fatal("令牌哈希不应出现在通用设置里")
	}
	c2, b2 := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u@x.com", "password": "password1"})
	if c2 != 201 {
		t.Fatal(string(b2))
	}
	if c, _ := e.call("GET", api5+"/platform/media", jsonOf[tokenPair](b2).AccessToken, nil); c != 403 {
		t.Fatalf("普通用户应 403: %d", c)
	}
	// 保留期清理：原件到期删原件，任务到期整体删除
	ctx := context.Background()
	var uid string
	_ = e.s.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE email='a@x.com'`).Scan(&uid)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO credit_accounts (user_id, balance_micro) VALUES ($1, 100000000) ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`, uid)
	_, b = e.uploadVideo(tok, "a.mp4", []byte("v"))
	id := jsonOf[struct{ ID string }](b).ID
	if v := e.waitVideo(t, tok, id); v["status"] != "done" {
		t.Fatalf("%v", v)
	}
	if _, b := e.call("GET", api5+"/platform/media/jobs", tok, nil); !strings.Contains(string(b), id) || !strings.Contains(string(b), "a@x.com") {
		t.Fatalf("任务列表: %s", b)
	}
	count := func(kind string) (n int) {
		_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM video_assets WHERE job_id=$1 AND kind=$2`, id, kind).Scan(&n)
		return
	}
	if count("source") != 1 || count("frame") != 2 {
		t.Fatalf("产物: source %d frame %d", count("source"), count("frame"))
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE video_jobs SET source_expires_at=now()-interval '1 minute' WHERE id=$1`, id)
	e.s.sweepVideosNow(ctx)
	if count("source") != 0 || count("frame") != 2 {
		t.Fatal("原件到期后应只删原件")
	}
	_, _ = e.s.DB.Exec(ctx, `UPDATE video_jobs SET expires_at=now()-interval '1 minute' WHERE id=$1`, id)
	e.s.sweepVideosNow(ctx)
	if c, _ := e.call("GET", api5+"/videos/"+id, tok, nil); c != 404 {
		t.Fatal("任务到期后应整体删除")
	}
	// 对话删除后，任务随之清理
	chat := newChat5(e, tok)
	_, _ = e.s.DB.Exec(ctx, `INSERT INTO video_jobs (user_id, chat_id, source_kind, status) VALUES ($1, $2, 'upload', 'done')`, uid, chat)
	e.call("DELETE", api5+"/chats/"+chat, tok, nil)
	e.s.sweepVideosNow(ctx)
	var n int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM video_jobs WHERE chat_id=$1`, chat).Scan(&n)
	if n != 0 {
		t.Fatal("对话删除后任务应被清理")
	}
}

func TestVideoInspectTool(t *testing.T) {
	ext := &fakeVideoExt{probe: media.Probe{DurationMs: 120_000, Format: "mov", HasVideo: true, HasAudio: true}, frames: 8}
	e, ch, tok := videoSetup(t, ext)
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "whisper-1", "channelId": ch, "upstreamName": "whisper-1", "capabilities": []string{"transcription"}})
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "vis", "channelId": ch, "upstreamName": "up-vis", "capabilities": []string{"vision"}})
	_, _ = e.s.DB.Exec(context.Background(), `INSERT INTO credit_accounts (user_id, balance_micro) SELECT id, 100000000 FROM users WHERE email='a@x.com'
		ON CONFLICT (user_id) DO UPDATE SET balance_micro=100000000`)
	fid := jsonOf[struct{ ID string }](mustBody(e.upload(api5+"/files", tok, "clip.mp4", "video/mp4", []byte("fake-video")))).ID
	chat := newChat5(e, tok)
	if c, out := e.sendWith(tok, chat, map[string]any{"text": "看视频", "model": "vis", "fileIds": []string{fid}}, nil); c != 200 || !strings.Contains(out, "message.end") {
		t.Fatalf("发送: %d %s", c, out)
	}
	var vid string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT id::text FROM video_jobs WHERE file_id=$1`, fid).Scan(&vid)

	var mu sync.Mutex
	var afterTool map[string]any
	args := fmt.Sprintf(`{"video_id":%q,"start":"00:30","end":"60","max_frames":3}`, vid)
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		hasTool := false
		for _, mm := range body["messages"].([]any) {
			if mm.(map[string]any)["role"] == "tool" {
				hasTool = true
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(s string) { fmt.Fprintf(w, "data: %s\n\n", s) }
		if !hasTool && contains(toolNamesOf(body), "video_inspect") {
			send(fmt.Sprintf(`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_v","function":{"name":"video_inspect","arguments":%q}}]}}]}`, args))
		} else {
			mu.Lock()
			afterTool = body
			mu.Unlock()
			send(`{"choices":[{"delta":{"content":"[00:45] 有一个画面"}}]}`)
		}
		send(`{"choices":[],"usage":{"prompt_tokens":3,"completion_tokens":1}}`)
		fmt.Fprint(w, "data: [DONE]\n\n")
		return true
	}
	// 同一对话的下一条消息（没有附件）：对话里有视频，提供 video_inspect
	c, out := e.sendWith(tok, chat, map[string]any{"text": "30 秒到 1 分钟发生了什么", "model": "vis"}, nil)
	if c != 200 || !strings.Contains(out, `"name":"video_inspect"`) {
		t.Fatalf("应调用 video_inspect: %d %s", c, out)
	}
	mu.Lock()
	body := afterTool
	mu.Unlock()
	msgs := body["messages"].([]any)
	var toolOut string
	var imgMsg map[string]any
	for i, mm := range msgs {
		m := mm.(map[string]any)
		if m["role"] == "tool" {
			toolOut = fmt.Sprint(m["content"])
			if i+1 < len(msgs) {
				imgMsg = msgs[i+1].(map[string]any)
			}
		}
	}
	if !strings.Contains(toolOut, "不可信") || !strings.Contains(toolOut, "00:30–01:00") || !strings.Contains(toolOut, "你好") || !strings.Contains(toolOut, "画面：") {
		t.Fatalf("工具结果: %s", toolOut)
	}
	if imgMsg == nil || imgMsg["role"] != "user" {
		t.Fatalf("工具结果后应紧跟一条带图片的 user 消息: %v", imgMsg)
	}
	ib, _ := json.Marshal(imgMsg)
	if n := strings.Count(string(ib), `"type":"image_url"`); n == 0 || n > 3 {
		t.Fatalf("帧图片数量（1–3）: %d", n)
	}
	// 落库的步骤里没有图片（只有文字结果）
	var raw string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT content::text FROM messages WHERE chat_id=$1 AND role='assistant' ORDER BY created_at DESC LIMIT 1`, chat).Scan(&raw)
	if strings.Contains(raw, "base64") || !strings.Contains(raw, "video_inspect") {
		t.Fatalf("落库内容: %.500s", raw)
	}
	// 时间解析
	for in, want := range map[string]int64{`"01:05"`: 65000, `"1:02:03"`: 3723000, `90`: 90000, `"12.5"`: 12500} {
		if got, err := parseTS(json.RawMessage(in)); err != nil || got != want {
			t.Fatalf("parseTS(%s) = %d %v", in, got, err)
		}
	}
	if _, err := parseTS(json.RawMessage(`"abc"`)); err == nil {
		t.Fatal("非法时间应报错")
	}
}
