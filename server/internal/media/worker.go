package media

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// Worker 是独立的媒体处理节点（cmd/media-worker）：经 WireGuard 主动向后端领任务，本地跑 ffmpeg，把音轨分段与帧交回后端。
// 后端负责转写、摘要、计费与存储；worker 不接触用户数据库、模型密钥。
//
// 协议（共享令牌认证，Authorization: Bearer <令牌>，X-Lunaris-Worker: <节点名>）：
//
//	POST {server}/api/v1/internal/media/claim                → 200 {job} | 204 没有任务
//	GET  {server}/api/v1/internal/media/jobs/{id}/source     → 原件字节
//	POST {server}/api/v1/internal/media/jobs/{id}/progress   {stage, progress, probe?} → 200 | 409 {code,message}（探测后被拒：超时长 / 余额不足 / 已取消）
//	POST {server}/api/v1/internal/media/jobs/{id}/complete   multipart：result（JSON）+ audio_<i> + frame_<n> → 202
//	POST {server}/api/v1/internal/media/jobs/{id}/fail       {code, message} → 204
type Worker struct {
	Server      string // 例如 http://10.8.0.1:8080（经 WireGuard）
	Token       string
	Name        string
	Extractor   Extractor
	Concurrency int           // 同时处理的任务数（默认 2）
	PollEvery   time.Duration // 没有任务时的轮询间隔（默认 3 秒）
	Client      *http.Client
	Logf        func(format string, args ...any)
}

// Extractor 是 Tools 的处理接口（测试可注入假实现）。
type Extractor interface {
	Extract(ctx context.Context, src io.Reader, opts Options) (*Result, error)
}

// ClaimedJob 是 /claim 返回的任务。
type ClaimedJob struct {
	ID         string       `json:"id"`
	SourceKind string       `json:"sourceKind"`
	Title      string       `json:"title"`
	Options    ClaimOptions `json:"options"`
}

// ClaimOptions 是后端下发的处理参数。
type ClaimOptions struct {
	MaxDurationMs  int64   `json:"maxDurationMs"`
	MaxFrames      int     `json:"maxFrames"`
	LongEdge       int     `json:"longEdge"`
	SceneThreshold float64 `json:"sceneThreshold"`
	TimeoutSec     int     `json:"timeoutSec"`
}

// CompleteMeta 是 /complete 的 result 字段（不含二进制数据，数据在同名文件字段里）。
type CompleteMeta struct {
	Probe    Probe          `json:"probe"`
	Audio    []AudioSegment `json:"audio"`
	Frames   []Frame        `json:"frames"`
	Warnings []string       `json:"warnings,omitempty"`
}

func (w *Worker) logf(format string, args ...any) {
	if w.Logf != nil {
		w.Logf(format, args...)
		return
	}
	log.Printf(format, args...)
}

func (w *Worker) client() *http.Client {
	if w.Client != nil {
		return w.Client
	}
	return &http.Client{Timeout: 0} // 上传 / 下载可能较久；各请求自带 context 超时
}

func (w *Worker) req(ctx context.Context, method, path string, body io.Reader, ct string) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(w.Server, "/")+"/api/v1/internal/media"+path, body)
	if err != nil {
		return nil, err
	}
	r.Header.Set("Authorization", "Bearer "+w.Token)
	r.Header.Set("X-Lunaris-Worker", w.Name)
	if ct != "" {
		r.Header.Set("Content-Type", ct)
	}
	return w.client().Do(r)
}

// PostJSON 向后端内部接口发一个 JSON 请求，返回状态码与响应体。
func (w *Worker) PostJSON(ctx context.Context, path string, v any) (int, []byte, error) {
	b, _ := json.Marshal(v)
	cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	resp, err := w.req(cctx, http.MethodPost, path, bytes.NewReader(b), "application/json")
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, out, nil
}

// Run 一直领任务处理，直到 ctx 取消（等进行中的任务收尾后返回）。
func (w *Worker) Run(ctx context.Context) error {
	if w.Server == "" || w.Token == "" || w.Extractor == nil {
		return errors.New("media worker: 缺少 server / token / extractor")
	}
	n := w.Concurrency
	if n <= 0 {
		n = 2
	}
	poll := w.PollEvery
	if poll <= 0 {
		poll = 3 * time.Second
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, n)
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return nil
		case sem <- struct{}{}:
		}
		job, err := w.Claim(ctx)
		if err != nil || job == nil {
			<-sem
			if err != nil && ctx.Err() == nil {
				w.logf("领取任务失败：%v", err)
			}
			select {
			case <-ctx.Done():
			case <-time.After(poll):
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			w.Process(ctx, job)
		}()
	}
}

// Claim 领取一个任务；没有任务返回 nil, nil。
func (w *Worker) Claim(ctx context.Context) (*ClaimedJob, error) {
	code, body, err := w.PostJSON(ctx, "/claim", map[string]string{"worker": w.Name})
	if err != nil {
		return nil, err
	}
	switch code {
	case http.StatusNoContent:
		return nil, nil
	case http.StatusOK:
		var out struct {
			Job ClaimedJob `json:"job"`
		}
		if err := json.Unmarshal(body, &out); err != nil || out.Job.ID == "" {
			return nil, errors.New("领取结果无法解析")
		}
		return &out.Job, nil
	}
	return nil, fmt.Errorf("HTTP %d：%s", code, strings.TrimSpace(string(body)))
}

// Process 处理一个已领取的任务：下载原件 → 处理（探测后上报并接受后端的拒绝）→ 上传产物；失败时上报原因。
func (w *Worker) Process(parent context.Context, job *ClaimedJob) {
	timeout := time.Duration(job.Options.TimeoutSec) * time.Second
	if timeout <= 0 {
		timeout = time.Hour
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	// 心跳：每分钟续租一次
	hbDone := make(chan struct{})
	defer close(hbDone)
	var stageMu sync.Mutex
	stage, pct := "media", 1
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-hbDone:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				stageMu.Lock()
				st, p := stage, pct
				stageMu.Unlock()
				if code, _, _ := w.PostJSON(ctx, "/jobs/"+job.ID+"/progress", map[string]any{"stage": st, "progress": p}); code == http.StatusConflict {
					cancel() // 任务已被取消
				}
			}
		}
	}()
	src, err := w.download(ctx, job.ID)
	if err != nil {
		w.fail(parent, job.ID, "video.source_gone", "无法取得视频原件")
		return
	}
	defer os.Remove(src.Name())
	defer src.Close()
	var rejected *Error
	opts := Options{MaxDurationMs: job.Options.MaxDurationMs, MaxFrames: job.Options.MaxFrames, LongEdge: job.Options.LongEdge, SceneThreshold: job.Options.SceneThreshold,
		OnProbe: func(p Probe) error {
			code, body, err := w.PostJSON(ctx, "/jobs/"+job.ID+"/progress", map[string]any{"stage": "media", "progress": 5, "probe": p})
			if err != nil {
				return fail("video.process_failed", "无法连接后端")
			}
			if code == http.StatusConflict {
				var e struct{ Code, Message string }
				_ = json.Unmarshal(body, &e)
				rejected = &Error{Code: e.Code, Msg: e.Message}
				return rejected
			}
			return nil
		},
		OnProgress: func(st string, p int) {
			stageMu.Lock()
			stage, pct = "media", p*6/10
			stageMu.Unlock()
		},
	}
	res, err := w.Extractor.Extract(ctx, src, opts)
	if err != nil {
		if rejected != nil { // 后端已经把任务标记为失败 / 取消
			return
		}
		e := AsError(err)
		w.fail(parent, job.ID, e.Code, e.Msg)
		return
	}
	if err := w.complete(ctx, job.ID, res); err != nil {
		w.logf("任务 %s 上传产物失败：%v", job.ID, err)
		w.fail(parent, job.ID, "video.process_failed", "上传处理结果失败，请重试")
	}
}

func (w *Worker) download(ctx context.Context, id string) (*os.File, error) {
	resp, err := w.req(ctx, http.MethodGet, "/jobs/"+id+"/source", nil, "")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.CreateTemp("", "lunaris-worker-src-")
	if err != nil {
		return nil, err
	}
	if _, err := io.Copy(f, io.LimitReader(resp.Body, 2<<30)); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		f.Close()
		os.Remove(f.Name())
		return nil, err
	}
	return f, nil
}

func (w *Worker) complete(ctx context.Context, id string, res *Result) error {
	pr, pw := io.Pipe()
	mw := multipart.NewWriter(pw)
	go func() {
		err := func() error {
			meta := CompleteMeta{Probe: res.Probe, Audio: res.Audio, Frames: res.Frames, Warnings: res.Warnings}
			mb, _ := json.Marshal(meta)
			if err := mw.WriteField("result", string(mb)); err != nil {
				return err
			}
			for _, a := range res.Audio {
				fw, err := mw.CreateFormFile(fmt.Sprintf("audio_%d", a.Index), a.Name)
				if err != nil {
					return err
				}
				if _, err := fw.Write(a.Data); err != nil {
					return err
				}
			}
			for _, f := range res.Frames {
				fw, err := mw.CreateFormFile(fmt.Sprintf("frame_%d", f.Index), fmt.Sprintf("frame_%d.jpg", f.Index))
				if err != nil {
					return err
				}
				if _, err := fw.Write(f.Data); err != nil {
					return err
				}
			}
			return mw.Close()
		}()
		pw.CloseWithError(err)
	}()
	cctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	resp, err := w.req(cctx, http.MethodPost, "/jobs/"+id+"/complete", pr, mw.FormDataContentType())
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("HTTP %d：%s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (w *Worker) fail(ctx context.Context, id, code, msg string) {
	_, _, _ = w.PostJSON(context.WithoutCancel(ctx), "/jobs/"+id+"/fail", map[string]string{"code": code, "message": msg})
}
