package httpapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/media"
)

// 视频理解（见 api/CHANGES.md 第 73 节）：上传视频 / 聊天里的视频附件 / 平台链接 → video_jobs →
// 媒体处理（ffprobe、抽音轨、抽帧；本机 local 或独立 media-worker remote）→ 后端转写（复用听写模型与回退）→ 可选摘要 → 计费 → 产物保留期。

// ---------- 设置 ----------

const (
	keyMedia        = "media"         // 处理参数、命令路径、保留期、链接平台开关
	keyMediaWorker  = "media_worker"  // 运行模式 local | remote 与 worker 令牌（只存哈希）
	keyVideoPricing = "video_pricing" // 视频处理单价
)

type videoSettings struct {
	FFmpegPath  string `json:"ffmpegPath"`  // 空 = 在 PATH 里找 ffmpeg
	FFprobePath string `json:"ffprobePath"` // 空 = 在 PATH 里找 ffprobe
	YtdlpPath   string `json:"ytdlpPath"`   // 空 = 在 PATH 里找 yt-dlp（链接解析，阶段 2）
	MaxFrames   int    `json:"maxFrames"`   // 默认 32（8–96）
	LongEdge    int    `json:"frameLongEdge"`
	// SceneThreshold：场景检测阈值（默认 0.3；-1 关闭场景检测，只均匀采样）
	SceneThreshold float64 `json:"sceneThreshold"`
	Threads        int     `json:"threads"`     // 本机模式 ffmpeg 线程数（默认 2）
	Concurrency    int     `json:"concurrency"` // 本机模式同时处理的任务数（默认 1）
	// WaitSeconds：聊天里发送带视频的消息时最多等待处理完成的秒数（缺省 60，0 = 不等，最大 300）
	WaitSeconds *int `json:"waitSeconds,omitempty"`
	// Summary：是否生成摘要（默认关；开启后按“标题生成”默认模型的 token 单价计费）
	Summary bool `json:"summary"`
	// HardMaxMinutes：平台硬上限（分钟，默认 240），套餐 maxVideoMinutes=0（不限）时也受它约束
	HardMaxMinutes int `json:"hardMaxMinutes"`
	// 保留期：原件（小时，默认 24）、帧 / 转写 / 摘要（天，默认 30）、公开链接缓存（天，默认 7）
	SourceRetentionHours int `json:"sourceRetentionHours"`
	AssetRetentionDays   int `json:"assetRetentionDays"`
	LinkCacheDays        int `json:"linkCacheDays"`
	// 链接解析（阶段 2）：平台开关与同平台并发
	Platforms       map[string]bool `json:"platforms,omitempty"`
	LinkConcurrency int             `json:"linkConcurrency"`
}

func (v videoSettings) norm() videoSettings {
	if v.MaxFrames <= 0 {
		v.MaxFrames = 32
	}
	v.MaxFrames = min(max(v.MaxFrames, 8), 96)
	if v.LongEdge <= 0 {
		v.LongEdge = 768
	}
	v.LongEdge = min(max(v.LongEdge, 256), 1920)
	if v.SceneThreshold == 0 {
		v.SceneThreshold = 0.3
	}
	if v.SceneThreshold > 0.9 {
		v.SceneThreshold = 0.9
	}
	if v.Threads <= 0 {
		v.Threads = 2
	}
	if v.Concurrency <= 0 {
		v.Concurrency = 1
	}
	v.Concurrency = min(v.Concurrency, 8)
	w := 60
	if v.WaitSeconds != nil {
		w = min(max(*v.WaitSeconds, 0), 300)
	}
	v.WaitSeconds = &w
	if v.HardMaxMinutes <= 0 {
		v.HardMaxMinutes = 240
	}
	if v.SourceRetentionHours <= 0 {
		v.SourceRetentionHours = 24
	}
	v.SourceRetentionHours = min(v.SourceRetentionHours, 24*30)
	if v.AssetRetentionDays <= 0 {
		v.AssetRetentionDays = 30
	}
	v.AssetRetentionDays = min(v.AssetRetentionDays, 180)
	if v.LinkCacheDays <= 0 {
		v.LinkCacheDays = 7
	}
	v.LinkCacheDays = min(v.LinkCacheDays, 30)
	if v.LinkConcurrency <= 0 {
		v.LinkConcurrency = 1
	}
	if v.Platforms == nil {
		v.Platforms = map[string]bool{}
	}
	return v
}

func (s *Server) videoCfg(ctx context.Context) videoSettings {
	var v videoSettings
	_ = s.loadSetting(ctx, keyMedia, &v)
	return v.norm()
}

type workerSettings struct {
	Mode      string     `json:"mode"`                // local（默认）| remote
	TokenHash string     `json:"tokenHash,omitempty"` // sha256(令牌)；令牌本身只在生成时返回一次
	TokenHint string     `json:"tokenHint,omitempty"` // 令牌末 4 位，便于核对
	TokenAt   *time.Time `json:"tokenAt,omitempty"`
}

func (s *Server) workerCfg(ctx context.Context) workerSettings {
	var w workerSettings
	_ = s.loadSetting(ctx, keyMediaWorker, &w)
	if w.Mode != "remote" {
		w.Mode = "local"
	}
	return w
}

type videoPricing struct {
	PricePerMinute float64 `json:"pricePerMinute"` // 币种单位 / 视频分钟（官方额度口径），转写另计
}

const defaultVideoPricePerMinute = 0.02

func (s *Server) videoPrice(ctx context.Context) float64 {
	p := videoPricing{PricePerMinute: defaultVideoPricePerMinute}
	_ = s.loadSetting(ctx, keyVideoPricing, &p)
	if p.PricePerMinute < 0 || math.IsNaN(p.PricePerMinute) {
		return 0
	}
	return p.PricePerMinute
}

// processingCost：处理费（微单位）= 单价 × 视频分钟（按毫秒折算），有价格时最少 1 微单位。
func processingCost(pricePerMin float64, durMs int64) int64 {
	if pricePerMin <= 0 || durMs <= 0 {
		return 0
	}
	return max(1, int64(math.Round(pricePerMin*microPerUnit*float64(durMs)/60000)))
}

// ---------- 运行时：检测、执行器、本机并发 ----------

// videoExtractor 是媒体处理器的接口；生产用 media.Tools，测试注入假实现。
type videoExtractor interface {
	Detect(ctx context.Context) (ffmpegVer, ffprobeVer string)
	ProbeReader(ctx context.Context, src io.Reader, maxBytes int64) (media.Probe, error)
	Extract(ctx context.Context, src io.Reader, opts media.Options) (*media.Result, error)
}

type mediaDetect struct {
	FFmpeg, FFprobe string // 版本行；空 = 不可用
	FFmpegPath      string
	FFprobePath     string
	Ytdlp           string // yt-dlp 版本（阶段 2）
	YtdlpPath       string
	At              time.Time
}

func (d mediaDetect) ok() bool { return d.FFmpeg != "" && d.FFprobe != "" }

type videoRuntime struct {
	mu      sync.Mutex
	fake    videoExtractor // 测试注入（非 nil 时视为本机可用）
	det     mediaDetect
	detKey  string
	active  int               // 本机正在处理的任务数
	cancels map[string]func() // 进行中任务的取消函数（删除任务时用）
	// 远端 worker 最近一次来访（只在内存里，管理端展示用）
	workerSeen time.Time
	workerName string
	// 链接解析：测试注入的假 yt-dlp；各平台进行中的解析数（同平台限并发）
	ytdlp    ytdlpRunner
	linkBusy map[string]int
}

var mediaDetectTTL = time.Minute

func resolveCmd(p, def string) string {
	if strings.TrimSpace(p) == "" {
		p = def
	}
	if lp, err := exec.LookPath(p); err == nil {
		return lp
	}
	return ""
}

// mediaStatus 检测 ffmpeg / ffprobe / yt-dlp（结果缓存 1 分钟；改了路径立即重新检测）。
func (s *Server) mediaStatus(ctx context.Context, force bool) mediaDetect {
	cfg := s.videoCfg(ctx)
	key := cfg.FFmpegPath + "|" + cfg.FFprobePath + "|" + cfg.YtdlpPath
	s.vid.mu.Lock()
	fake, yt := s.vid.fake, s.vid.ytdlp
	if !force && s.vid.detKey == key && time.Since(s.vid.det.At) < mediaDetectTTL {
		d := s.vid.det
		s.vid.mu.Unlock()
		return d
	}
	s.vid.mu.Unlock()
	d := mediaDetect{At: time.Now()}
	if fake != nil {
		d.FFmpeg, d.FFprobe = fake.Detect(ctx)
		d.FFmpegPath, d.FFprobePath = "(test)", "(test)"
	} else {
		d.FFmpegPath, d.FFprobePath = resolveCmd(cfg.FFmpegPath, "ffmpeg"), resolveCmd(cfg.FFprobePath, "ffprobe")
		if d.FFmpegPath != "" && d.FFprobePath != "" {
			d.FFmpeg, d.FFprobe = (media.Tools{FFmpeg: d.FFmpegPath, FFprobe: d.FFprobePath}).Detect(ctx)
		}
	}
	if yt != nil {
		d.YtdlpPath, d.Ytdlp = "(test)", yt.Version(ctx)
	} else if p := resolveCmd(cfg.YtdlpPath, "yt-dlp"); p != "" {
		d.YtdlpPath = p
		d.Ytdlp = ytdlpVersion(ctx, p)
	}
	s.vid.mu.Lock()
	s.vid.det, s.vid.detKey = d, key
	s.vid.mu.Unlock()
	return d
}

func (s *Server) videoExtractor(ctx context.Context) videoExtractor {
	s.vid.mu.Lock()
	fake := s.vid.fake
	s.vid.mu.Unlock()
	if fake != nil {
		return fake
	}
	d := s.mediaStatus(ctx, false)
	cfg := s.videoCfg(ctx)
	return media.Tools{FFmpeg: d.FFmpegPath, FFprobe: d.FFprobePath, Threads: cfg.Threads, Nice: true}
}

// videoAvailable：视频理解是否可用。local：本机检测到 ffmpeg + ffprobe；remote：已生成 worker 令牌。
// 另外必须打开平台总开关 settings.video_understanding（默认关，见 media_switch.go）。
func (s *Server) videoAvailable(ctx context.Context) bool {
	return s.videoUnderstandingOn(ctx) && s.videoRuntimeReady(ctx)
}

// videoRuntimeReady：媒体组件是否就绪（不看总开关，管理端展示用）。
func (s *Server) videoRuntimeReady(ctx context.Context) bool {
	w := s.workerCfg(ctx)
	if w.Mode == "remote" {
		return w.TokenHash != ""
	}
	return s.mediaStatus(ctx, false).ok()
}

const videoDisabledMsg = "视频理解未开启（管理员可在管理端「媒体」页打开总开关）"

// videoUnavailableMsg 是功能关闭时给用户 / 管理员看的原因。
func (s *Server) videoUnavailableMsg(ctx context.Context) string {
	if !s.videoUnderstandingOn(ctx) {
		return videoDisabledMsg
	}
	if s.workerCfg(ctx).Mode == "remote" {
		return "视频理解暂未开启（管理员尚未配置媒体处理节点）"
	}
	return "视频理解暂未开启（服务器没有安装 ffmpeg）"
}

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// ---------- 任务 ----------

type videoJob struct {
	ID, UserID, OrgID string
	ChatID, FileID    *string
	SourceKind        string
	SourceURL         *string
	Platform          *string
	Title             string
	Status, Stage     string
	Progress          int
	DurationMs        *int64
	Meta              map[string]any
	Result            *videoResult
	WantSummary       bool
	ErrorCode         *string
	ErrorMsg          *string
	CostMicro         int64
	Attempts          int
	WorkerID          *string
	SourceExpiresAt   *time.Time
	ExpiresAt         *time.Time
	StartedAt         *time.Time
	FinishedAt        *time.Time
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// tsSeg 是一条带时间戳的转写（毫秒）。
type tsSeg struct {
	S    int64  `json:"s"`
	E    int64  `json:"e"`
	Text string `json:"text"`
}

type videoTranscript struct {
	Segments []tsSeg `json:"segments"`
	Chars    int     `json:"chars"`
	Lang     string  `json:"lang,omitempty"`
	// Source：asr（听写模型转写）| subtitles（平台官方字幕）| auto_subtitles（平台自动字幕）
	Source string `json:"source,omitempty"`
	// Precise：时间戳是否为句级（上游给了 segments）；false 表示只按分段偏移给出的粗时间戳
	Precise bool `json:"precise"`
}

type videoFrameRef struct {
	N     int   `json:"n"`
	T     int64 `json:"t"`
	W     int   `json:"w"`
	H     int   `json:"h"`
	Scene bool  `json:"scene,omitempty"`
}

type videoResult struct {
	Transcript *videoTranscript `json:"transcript,omitempty"`
	Frames     []videoFrameRef  `json:"frames"`
	Summary    string           `json:"summary,omitempty"`
	Warnings   []string         `json:"warnings,omitempty"`
	Cost       map[string]int64 `json:"cost,omitempty"` // processing / transcribe / summary（微单位）
}

const videoJobCols = `j.id::text, j.user_id::text, COALESCE(j.org_id::text,''), j.chat_id::text, j.file_id::text, j.source_kind, j.source_url, j.platform, j.title,
  j.status, j.stage, j.progress, j.duration_ms, j.meta, j.result, j.want_summary, j.error_code, j.error_msg, j.cost_micro, j.attempts, j.worker_id,
  j.source_expires_at, j.expires_at, j.started_at, j.finished_at, j.created_at, j.updated_at`

func scanVideoJob(row rowScanner) (*videoJob, error) {
	j := &videoJob{}
	var meta, res []byte
	if err := row.Scan(&j.ID, &j.UserID, &j.OrgID, &j.ChatID, &j.FileID, &j.SourceKind, &j.SourceURL, &j.Platform, &j.Title,
		&j.Status, &j.Stage, &j.Progress, &j.DurationMs, &meta, &res, &j.WantSummary, &j.ErrorCode, &j.ErrorMsg, &j.CostMicro, &j.Attempts, &j.WorkerID,
		&j.SourceExpiresAt, &j.ExpiresAt, &j.StartedAt, &j.FinishedAt, &j.CreatedAt, &j.UpdatedAt); err != nil {
		return nil, err
	}
	j.Meta = map[string]any{}
	_ = json.Unmarshal(meta, &j.Meta)
	if len(res) > 0 && string(res) != "null" {
		j.Result = &videoResult{}
		_ = json.Unmarshal(res, j.Result)
	}
	return j, nil
}

func (s *Server) loadVideoJob(ctx context.Context, id, uid string) (*videoJob, error) {
	if !uuidRe.MatchString(id) {
		return nil, errors.New("not found")
	}
	q := `SELECT ` + videoJobCols + ` FROM video_jobs j WHERE j.id=$1`
	args := []any{id}
	if uid != "" {
		q += ` AND j.user_id=$2`
		args = append(args, uid)
	}
	return scanVideoJob(s.DB.QueryRow(ctx, q, args...))
}

func (j *videoJob) terminal() bool {
	return j.Status == "done" || j.Status == "failed" || j.Status == "canceled"
}

// maxVideoMs 返回该用户可处理的单个视频时长上限（毫秒）：套餐 maxVideoMinutes（0 = 不限）与平台硬上限取小。
func (s *Server) maxVideoMs(ctx context.Context, uid, orgID string) int64 {
	hard := int64(s.videoCfg(ctx).HardMaxMinutes) * 60_000
	if m := s.planGate(ctx, uid, orgID).limits().MaxVideoMinutes; m > 0 && int64(m)*60_000 < hard {
		return int64(m) * 60_000
	}
	return hard
}

func tooLongMsg(durMs, limitMs int64) string {
	return fmt.Sprintf("视频时长 %s 超过当前套餐的上限 %s，请截短后再试或升级套餐", media.FormatTS(durMs), media.FormatTS(limitMs))
}

// videoEstimate 按时长估算费用（微单位）：处理费、转写费（每 10 分钟一段 × 听写模型按次价）、摘要费（按开启情况）。
func (s *Server) videoEstimate(ctx context.Context, uid, orgID string, durMs int64, summary bool) (proc, asr, sum int64) {
	proc = processingCost(s.videoPrice(ctx), durMs)
	if durMs > 0 {
		if cands := s.transcribeModels(ctx); len(cands) > 0 {
			if m, _ := s.pickAudioModel(ctx, cands, uid, orgID, "transcribe", ""); m != nil && m.Price > 0 {
				segs := (durMs + 600_000 - 1) / 600_000
				asr = segs * max(1, microOf(m.Price))
			}
		}
	}
	if summary {
		if slug, src := s.resolveDefaultModelSource(ctx, uid, "title"); slug != "" && src != "fallback" {
			if m := s.pickReflectModelBy(ctx, uid, slug); m != nil {
				minutes := max(1, int(durMs/60_000))
				sum = costMicro(usageCounts{In: min(minutes*250, 12000) + 400, Out: 700}, m.Price)
			}
		}
	}
	return
}

// videoPrecheck 在知道时长后检查：时长上限（413 video.too_long）与余额 / 窗口（402 / 429）。返回 nil 表示放行。
func (s *Server) videoPrecheck(ctx context.Context, uid, orgID string, durMs int64, summary bool) *gateErr {
	if lim := s.maxVideoMs(ctx, uid, orgID); durMs > lim {
		return &gateErr{Status: 413, Code: "video.too_long", Msg: tooLongMsg(durMs, lim), Extra: map[string]any{"durationMs": durMs, "limitMs": lim}}
	}
	p, a, sm := s.videoEstimate(ctx, uid, orgID, durMs, summary)
	if est := p + a + sm; est > 0 {
		if ge := s.billGate(ctx, uid, orgID, est); ge != nil {
			return ge
		}
	}
	return nil
}

// setVideoProgress 写阶段与进度并续租（进度只增不减）。
func (s *Server) setVideoProgress(ctx context.Context, id, stage string, pct int) {
	_, _ = s.DB.Exec(context.WithoutCancel(ctx),
		`UPDATE video_jobs SET stage=$2, progress=GREATEST(progress,$3), lease_until=now()+interval '10 minutes', updated_at=now()
		 WHERE id=$1 AND status='running'`, id, stage, min(max(pct, 0), 99))
}

// failVideo 把任务标记为失败（中文原因，可直接展示）。
func (s *Server) failVideo(ctx context.Context, id, code, msg string) {
	cfg := s.videoCfg(ctx)
	_, _ = s.DB.Exec(context.WithoutCancel(ctx),
		`UPDATE video_jobs SET status='failed', error_code=$2, error_msg=$3, finished_at=now(), updated_at=now(), lease_until=NULL,
		   expires_at=now()+make_interval(days => $4), source_expires_at=LEAST(COALESCE(source_expires_at, now()), now()+interval '1 hour')
		 WHERE id=$1 AND status IN ('queued','running')`, id, code, trunc(msg, 300), cfg.AssetRetentionDays)
}

func (s *Server) failVideoErr(ctx context.Context, id string, err error) {
	var ge *gateErr
	if errors.As(err, &ge) {
		s.failVideo(ctx, id, ge.Code, ge.Msg)
		return
	}
	e := media.AsError(err)
	s.failVideo(ctx, id, e.Code, e.Msg)
}

// gateErr 也实现 error，便于在 OnProbe 里中止处理。
func (e *gateErr) Error() string { return e.Code + ": " + e.Msg }

// claimVideoJob 领取一个待处理（或租约过期）的媒体处理任务。workerID：local 或远端 worker 名。
// 链接任务（需要 yt-dlp 下载）只由本机模式处理。
func (s *Server) claimVideoJob(ctx context.Context, workerID string) (*videoJob, error) {
	allowLinks := workerID == "local"
	return scanVideoJob(s.DB.QueryRow(ctx,
		`UPDATE video_jobs j SET status='running', stage='media', progress=GREATEST(j.progress,1), worker_id=$1,
		   lease_until=now()+interval '10 minutes', attempts=j.attempts+1, started_at=COALESCE(j.started_at,now()), updated_at=now()
		 WHERE j.id=(SELECT id FROM video_jobs
		             WHERE source_kind IN ('upload','file','link') AND (status='queued' OR (status='running' AND lease_until < now() - CASE WHEN stage='media' THEN interval '0' ELSE interval '5 minutes' END))
		               AND attempts<3 AND (source_kind<>'link' OR ($2 AND (meta->>'needMedia')='true'))
		             ORDER BY created_at FOR UPDATE SKIP LOCKED LIMIT 1)
		 RETURNING `+videoJobCols, workerID, allowLinks))
}

// videoSource 取任务的原件字节（上传的原件或已上传的文件）。
func (s *Server) videoSource(ctx context.Context, j *videoJob) ([]byte, error) {
	var data []byte
	var err error
	switch j.SourceKind {
	case "upload":
		err = s.DB.QueryRow(ctx, `SELECT data FROM video_assets WHERE job_id=$1 AND kind='source' AND idx=0`, j.ID).Scan(&data)
	case "file":
		if j.FileID == nil {
			return nil, errors.New("no file")
		}
		err = s.DB.QueryRow(ctx, `SELECT data FROM files WHERE id=$1 AND owner_id=$2`, *j.FileID, j.UserID).Scan(&data)
	default:
		err = s.DB.QueryRow(ctx, `SELECT data FROM video_assets WHERE job_id=$1 AND kind='source' AND idx=0`, j.ID).Scan(&data)
	}
	if err != nil {
		return nil, &media.Error{Code: "video.source_gone", Msg: "视频原件已过保留期或已被删除，请重新上传"}
	}
	return data, nil
}

// kickVideos 在本机模式下启动处理（不阻塞调用方）；没有空闲名额时由后台循环稍后领取。
func (s *Server) kickVideos() {
	if s.DB == nil {
		return
	}
	go s.drainVideoQueue(context.Background())
}

func (s *Server) drainVideoQueue(ctx context.Context) {
	if s.workerCfg(ctx).Mode != "local" || !s.videoAvailable(ctx) {
		return
	}
	limit := s.videoCfg(ctx).Concurrency
	for {
		s.vid.mu.Lock()
		if s.vid.active >= limit {
			s.vid.mu.Unlock()
			return
		}
		s.vid.active++
		s.vid.mu.Unlock()
		j, err := s.claimVideoJob(ctx, "local")
		if err != nil {
			s.vid.mu.Lock()
			s.vid.active--
			s.vid.mu.Unlock()
			return
		}
		s.genWG.Add(1)
		go func() {
			defer func() {
				s.vid.mu.Lock()
				s.vid.active--
				s.vid.mu.Unlock()
				s.genWG.Done()
				s.kickVideos() // 处理完一个，看看还有没有排队的
			}()
			s.runLocalVideo(ctx, j)
		}()
	}
}

// videoTimeout：单个任务的处理时限 = 时长 + 10 分钟，至少 10 分钟，封顶 3 小时。
func videoTimeout(durMs int64) time.Duration {
	d := time.Duration(durMs)*time.Millisecond + 10*time.Minute
	return min(max(d, 10*time.Minute), 3*time.Hour)
}

func (s *Server) registerCancel(id string, cancel func()) {
	s.vid.mu.Lock()
	if s.vid.cancels == nil {
		s.vid.cancels = map[string]func(){}
	}
	s.vid.cancels[id] = cancel
	s.vid.mu.Unlock()
}

func (s *Server) unregisterCancel(id string) {
	s.vid.mu.Lock()
	delete(s.vid.cancels, id)
	s.vid.mu.Unlock()
}

func (s *Server) cancelRunning(id string) {
	s.vid.mu.Lock()
	c := s.vid.cancels[id]
	s.vid.mu.Unlock()
	if c != nil {
		c()
	}
}

// mediaOptsFor 生成一次处理的参数（本机与远端 worker 共用）。
func (s *Server) mediaOptsFor(ctx context.Context, j *videoJob) media.Options {
	cfg := s.videoCfg(ctx)
	return media.Options{MaxDurationMs: s.maxVideoMs(ctx, j.UserID, j.OrgID), MaxFrames: cfg.MaxFrames, LongEdge: cfg.LongEdge, SceneThreshold: cfg.SceneThreshold,
		MaxInputBytes: 2 << 30}
}

// onVideoProbe 记录探测结果，并按时长做套餐上限与余额检查（不通过则中止处理）。
func (s *Server) onVideoProbe(ctx context.Context, j *videoJob, p media.Probe) error {
	meta := map[string]any{"format": p.Format, "width": p.Width, "height": p.Height, "videoCodec": p.VideoCodec, "audioCodec": p.AudioCodec,
		"hasVideo": p.HasVideo, "hasAudio": p.HasAudio, "sizeBytes": p.SizeBytes}
	mb, _ := json.Marshal(meta)
	_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE video_jobs SET duration_ms=$2, meta=meta||$3::jsonb, updated_at=now() WHERE id=$1`, j.ID, p.DurationMs, mb)
	d := p.DurationMs
	j.DurationMs = &d
	if ge := s.videoPrecheck(ctx, j.UserID, j.OrgID, p.DurationMs, j.WantSummary); ge != nil {
		return ge
	}
	return nil
}

func (s *Server) runLocalVideo(parent context.Context, j *videoJob) {
	ctx, cancel := context.WithTimeout(parent, videoTimeout(s.maxVideoMs(parent, j.UserID, j.OrgID)))
	defer cancel()
	s.registerCancel(j.ID, cancel)
	defer s.unregisterCancel(j.ID)
	var src io.Reader
	if j.SourceKind == "link" { // 平台链接：按需下载低清视频 / 音轨（临时文件，用后即删）
		f, cleanup, err := s.linkSource(ctx, j)
		if err != nil {
			s.failVideoErr(parent, j.ID, err)
			return
		}
		defer cleanup()
		src = f
	} else {
		data, err := s.videoSource(ctx, j)
		if err != nil {
			s.failVideoErr(parent, j.ID, err)
			return
		}
		src = bytes.NewReader(data)
	}
	opts := s.mediaOptsFor(ctx, j)
	switch j.Meta["mediaWant"] {
	case "frames": // 已有官方字幕：只抽画面
		opts.SkipAudio = true
	case "audio": // 只需要转写
		opts.SkipFrames = true
	}
	opts.OnProbe = func(p media.Probe) error { return s.onVideoProbe(ctx, j, p) }
	last := -10
	opts.OnProgress = func(stage string, pct int) {
		if p := pct * 6 / 10; p-last >= 5 {
			last = p
			s.setVideoProgress(ctx, j.ID, "media", p)
		}
	}
	res, err := s.videoExtractor(ctx).Extract(ctx, src, opts)
	if err != nil {
		if s.jobCanceled(parent, j.ID) {
			return
		}
		s.failVideoErr(parent, j.ID, err)
		return
	}
	s.finishVideo(ctx, j, res)
}

func (s *Server) jobCanceled(ctx context.Context, id string) bool {
	var st string
	if s.DB.QueryRow(context.WithoutCancel(ctx), `SELECT status FROM video_jobs WHERE id=$1`, id).Scan(&st) != nil {
		return true // 已被删除
	}
	return st == "canceled"
}

// finishVideo 处理媒体产物：存帧 → 转写（复用听写模型、重试与回退）→ 可选摘要 → 计费 → 标记完成。
// 本机模式与远端 worker 的 /complete 共用。
func (s *Server) finishVideo(ctx context.Context, j *videoJob, res *media.Result) {
	bg := context.WithoutCancel(ctx)
	if s.jobCanceled(bg, j.ID) {
		return
	}
	cfg := s.videoCfg(bg)
	started := time.Now()
	durMs := res.Probe.DurationMs
	if durMs <= 0 && j.DurationMs != nil {
		durMs = *j.DurationMs
	}
	out := &videoResult{Frames: []videoFrameRef{}, Warnings: res.Warnings, Cost: map[string]int64{}}
	// 1) 帧
	_, _ = s.DB.Exec(bg, `DELETE FROM video_assets WHERE job_id=$1 AND kind='frame'`, j.ID)
	for i, f := range res.Frames {
		if len(f.Data) == 0 || len(f.Data) > 4<<20 || i >= 96 {
			continue
		}
		n := len(out.Frames)
		if _, err := s.DB.Exec(bg, `INSERT INTO video_assets (job_id,kind,idx,mime,t_ms,width,height,size,data) VALUES ($1,'frame',$2,'image/jpeg',$3,$4,$5,$6,$7)`,
			j.ID, n, f.TMs, f.W, f.H, len(f.Data), f.Data); err == nil {
			out.Frames = append(out.Frames, videoFrameRef{N: n, T: f.TMs, W: f.W, H: f.H, Scene: f.Scene})
		}
	}
	// 2) 转写
	if len(res.Audio) > 0 && (j.Result == nil || j.Result.Transcript == nil) {
		s.setVideoProgress(bg, j.ID, "transcribe", 62)
		tr, warn, costs := s.transcribeVideo(ctx, j, res.Audio)
		out.Transcript = tr
		out.Warnings = append(out.Warnings, warn...)
		for _, c := range costs {
			out.Cost["transcribe"] += c
		}
	} else if j.Result != nil && j.Result.Transcript != nil { // 链接：沿用官方字幕
		out.Transcript = j.Result.Transcript
	} else if res.Probe.HasVideo {
		out.Warnings = append(out.Warnings, "视频没有声音，只抽取了画面")
	}
	if j.Result != nil && len(j.Result.Warnings) > 0 {
		out.Warnings = append(append([]string{}, j.Result.Warnings...), out.Warnings...)
	}
	if s.jobCanceled(bg, j.ID) {
		return
	}
	// 3) 摘要（可选，默认关）
	if j.WantSummary && cfg.Summary && out.Transcript != nil && out.Transcript.Chars > 0 {
		s.setVideoProgress(bg, j.ID, "summary", 92)
		if sum, c, err := s.videoSummary(ctx, j, out.Transcript); err == nil && sum != "" {
			out.Summary = sum
			out.Cost["summary"] = c
		} else if err != nil {
			out.Warnings = append(out.Warnings, "摘要生成失败，已跳过")
		}
	}
	// 4) 处理费
	if pc := processingCost(s.videoPrice(bg), durMs); pc > 0 || durMs > 0 {
		s.settleUp(bg, j.OrgID, j.UserID, deref(j.ChatID), "video-processing", usageCounts{}, pc, time.Since(started), "done", upRef{Scene: "video", Miss: missLocal})
		out.Cost["processing"] = pc
	}
	total := int64(0)
	for _, c := range out.Cost {
		total += c
	}
	rb, _ := json.Marshal(out)
	tag, err := s.DB.Exec(bg,
		`UPDATE video_jobs SET status='done', stage='', progress=100, result=$2, cost_micro=cost_micro+$3, duration_ms=COALESCE(NULLIF($4::bigint,0), duration_ms),
		   finished_at=now(), updated_at=now(), lease_until=NULL, error_code=NULL, error_msg=NULL,
		   source_expires_at=now()+make_interval(hours => $5), expires_at=now()+make_interval(days => $6)
		 WHERE id=$1 AND status='running'`, j.ID, rb, total, durMs, cfg.SourceRetentionHours, cfg.AssetRetentionDays)
	if err != nil || tag.RowsAffected() == 0 {
		log.Printf("视频任务 %s 完成写回失败（可能已被取消）: %v", j.ID, err)
	}
}

// transcribeVideo 逐段转写（每段一次听写调用，计费记在实际使用的模型上，场景 video），时间戳按段偏移拼接。
func (s *Server) transcribeVideo(ctx context.Context, j *videoJob, segs []media.AudioSegment) (*videoTranscript, []string, []int64) {
	bg := context.WithoutCancel(ctx)
	if !s.planGate(bg, j.UserID, j.OrgID).feature("transcribe") {
		return nil, []string{"当前套餐不包含语音听写，没有生成字幕"}, nil
	}
	cands := s.transcribeModels(bg)
	if len(cands) == 0 {
		return nil, []string{"管理员尚未配置听写模型，没有生成字幕"}, nil
	}
	tr := &videoTranscript{Segments: []tsSeg{}, Source: "asr", Precise: true}
	var warn []string
	var costs []int64
	failed := 0
	for i, seg := range segs {
		if ctx.Err() != nil {
			warn = append(warn, "处理超时，后面的语音没有转写")
			break
		}
		m, routes := s.pickAudioModel(bg, cands, j.UserID, j.OrgID, "transcribe", "")
		if m == nil {
			warn = append(warn, "当前套餐不包含语音听写，没有生成字幕")
			break
		}
		started := time.Now()
		var got []tsSeg
		var precise bool
		var ref upRef
		var lang string
		used, err := s.runAudioFallback(ctx, "transcribe", j.UserID, j.OrgID, cands, m, routes, func(mm *transcribeModel, rc routeCand, apiKey string) error {
			cp := *mm
			cp.Upstream, cp.BaseURL = rc.Upstream, rc.BaseURL
			r, ids, e := forwardTranscriptionTS(ctx, &cp, apiKey, "audio.m4a", "audio/mp4", seg.Data)
			if e == nil {
				got, precise, lang = r.segs, r.precise, r.lang
				ref = upRef{ChannelID: rc.ChannelID, Model: rc.Upstream, RequestIDs: strings.Join(ids, "|")}
			}
			return e
		})
		if err != nil {
			failed++
			continue
		}
		cost := int64(0)
		if used.Price > 0 {
			cost = max(1, microOf(used.Price))
		}
		ref.Scene = "video"
		s.settleUp(bg, j.OrgID, j.UserID, deref(j.ChatID), used.Slug, usageCounts{}, cost, time.Since(started), "done", ref)
		costs = append(costs, cost)
		if !precise {
			tr.Precise = false
		}
		if lang != "" && tr.Lang == "" {
			tr.Lang = lang
		}
		for _, g := range got {
			g.S += seg.StartMs
			g.E += seg.StartMs
			if !precise { // 只有整段文字：这条覆盖整段
				g.E = seg.StartMs + seg.DurMs
			}
			if g.E <= g.S || g.E > seg.StartMs+seg.DurMs+2000 {
				g.E = min(seg.StartMs+seg.DurMs, max(g.S+1000, g.E))
			}
			tr.Segments = append(tr.Segments, g)
			tr.Chars += len([]rune(g.Text))
		}
		s.setVideoProgress(bg, j.ID, "transcribe", 62+28*(i+1)/len(segs))
		if tr.Chars > 400_000 {
			warn = append(warn, "转写内容过长，后面的部分已省略")
			break
		}
	}
	if failed > 0 {
		warn = append(warn, fmt.Sprintf("有 %d 段语音转写失败（听写服务暂时不可用），这部分没有字幕", failed))
	}
	if failed == len(segs) {
		return nil, warn, costs
	}
	return tr, warn, costs
}

type tsResult struct {
	segs    []tsSeg
	precise bool
	lang    string
}

// forwardTranscriptionTS 请求 verbose_json（句级时间戳）；上游不支持（4xx）时退回普通请求，按整段给时间戳。
func forwardTranscriptionTS(ctx context.Context, m *transcribeModel, apiKey, name, mime string, audio []byte) (tsResult, []string, error) {
	body, ids, err := postTranscription(ctx, m, apiKey, name, mime, audio, true)
	if err != nil && audioUserFault(err) {
		body, ids, err = postTranscription(ctx, m, apiKey, name, mime, audio, false)
	}
	if err != nil {
		return tsResult{}, nil, err
	}
	var out struct {
		Text     *string `json:"text"`
		Language string  `json:"language"`
		Segments []struct {
			Start float64 `json:"start"`
			End   float64 `json:"end"`
			Text  string  `json:"text"`
		} `json:"segments"`
	}
	if json.Unmarshal(body, &out) != nil || out.Text == nil {
		return tsResult{}, nil, errors.New("上游返回的内容无法解析")
	}
	r := tsResult{lang: out.Language}
	for _, sg := range out.Segments {
		if t := strings.TrimSpace(sg.Text); t != "" {
			r.segs = append(r.segs, tsSeg{S: int64(sg.Start * 1000), E: int64(sg.End * 1000), Text: t})
		}
	}
	if len(r.segs) > 0 {
		r.precise = true
		return r, ids, nil
	}
	if t := strings.TrimSpace(*out.Text); t != "" {
		r.segs = []tsSeg{{S: 0, E: 0, Text: t}} // 没有句级时间戳：整段一条，结束时间由调用方按段长补上
	}
	return r, ids, nil
}

func postTranscription(ctx context.Context, m *transcribeModel, apiKey, name, mime string, audio []byte, verbose bool) ([]byte, []string, error) {
	extra := map[string]string{}
	if verbose {
		extra["response_format"] = "verbose_json"
		extra["timestamp_granularities[]"] = "segment"
	}
	return transcriptionRequest(ctx, m, apiKey, name, mime, audio, "", extra)
}

// ---------- 保留期清理 ----------

var (
	videoSweepEvery = 10 * time.Minute
	videoSweepMu    sync.Mutex
	videoSweepLast  time.Time
)

// sweepVideos：删除过了保留期的原件（默认处理完 24 小时）与任务（默认 30 天，连同帧 / 转写 / 摘要）、
// 对话已删除的任务、过期的公开链接缓存；租约过期且已重试 3 次的任务标记失败。
func (s *Server) sweepVideos(ctx context.Context) {
	videoSweepMu.Lock()
	if time.Since(videoSweepLast) < videoSweepEvery {
		videoSweepMu.Unlock()
		return
	}
	videoSweepLast = time.Now()
	videoSweepMu.Unlock()
	s.sweepVideosNow(ctx)
}

func (s *Server) sweepVideosNow(ctx context.Context) {
	_, _ = s.DB.Exec(ctx, `DELETE FROM video_assets a USING video_jobs j WHERE a.job_id=j.id AND a.kind='source' AND j.source_expires_at < now()`)
	_, _ = s.DB.Exec(ctx, `DELETE FROM video_jobs WHERE expires_at < now()`)
	_, _ = s.DB.Exec(ctx, `DELETE FROM video_jobs j WHERE j.chat_id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM chats c WHERE c.id=j.chat_id)`)
	_, _ = s.DB.Exec(ctx, `DELETE FROM media_link_cache WHERE expires_at < now()`)
	rows, err := s.DB.Query(ctx, `SELECT id::text FROM video_jobs WHERE status='running' AND lease_until < now() - interval '5 minutes'
		AND (attempts >= 3 OR (source_kind='link' AND COALESCE(meta->>'needMedia','')<>'true' AND lease_until < now() - interval '15 minutes'))`)
	if err == nil {
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		rows.Close()
		for _, id := range ids {
			s.failVideo(ctx, id, "video.process_failed", "视频处理多次中断，请稍后重新上传")
		}
	}
	// 排队太久（24 小时没人处理，例如远端节点长期离线）：标记失败，避免用户一直等
	_, _ = s.DB.Exec(ctx, `UPDATE video_jobs SET status='failed', error_code='video.unavailable', error_msg='视频处理节点长时间不可用，请稍后重新上传',
		finished_at=now(), updated_at=now(), expires_at=now()+interval '7 days' WHERE status='queued' AND created_at < now() - interval '24 hours'`)
}
