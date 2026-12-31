package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 图片 / 视频生成：任务表 generations + 进程内工作池。
// 图片同步等待上游；视频提交后每 5 秒轮询，最长 20 分钟。接口见 api/CHANGES.md 第 32 节。

const (
	maxImageJobs = 4  // 同时向上游发起的图片请求上限
	maxVideoJobs = 16 // 同时轮询的视频任务上限
)

// 可在测试里调小。
var (
	videoPollInterval = 5 * time.Second
	videoMaxWait      = 20 * time.Minute
)

var interruptedMsg = "服务重启，任务中断"

// ---------- 参数与请求 ----------

type genParams struct {
	Size           string `json:"size,omitempty"`
	AspectRatio    string `json:"aspectRatio,omitempty"`
	N              int    `json:"n,omitempty"`
	Quality        string `json:"quality,omitempty"`
	Duration       int    `json:"duration,omitempty"`
	Resolution     string `json:"resolution,omitempty"`
	Seed           *int   `json:"seed,omitempty"`
	NegativePrompt string `json:"negativePrompt,omitempty"`
}

type genIn struct {
	Kind             string    `json:"kind"`
	Model            string    `json:"model"`
	Prompt           string    `json:"prompt"`
	Params           genParams `json:"params"`
	ReferenceFileIDs []string  `json:"referenceFileIds"`
	ChatID           *string   `json:"chatId"`
	ProjectID        *string   `json:"projectId"`
}

// genErr 是创建任务时的失败：HTTP 状态码与响应体。
type genErr struct {
	Status     int
	Body       map[string]any
	RetryAfter int
}

func gerr(status int, code, msg string, kv ...any) *genErr {
	b := map[string]any{"code": code, "message": msg}
	for i := 0; i+1 < len(kv); i += 2 {
		b[kv[i].(string)] = kv[i+1]
	}
	return &genErr{Status: status, Body: b}
}

func (e *genErr) write(w http.ResponseWriter) {
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	writeJSON(w, e.Status, e.Body)
}
func (e *genErr) message() string             { m, _ := e.Body["message"].(string); return m }

func invalid(field, msg string) *genErr {
	return gerr(http.StatusBadRequest, "generation.invalid", msg, "field", field)
}

func kindFeature(kind string) string {
	if kind == mediaKindVideo {
		return "videoGen"
	}
	return "imageGen"
}

// normalizeParams 按模型的媒体配置校验并补全参数：张数 / 时长越界时夹取，枚举类参数不在范围内返回 400。
func normalizeParams(cfg *mediaCfg, kind string, p genParams) (genParams, *genErr) {
	p.NegativePrompt = strings.TrimSpace(p.NegativePrompt)
	if utf8.RuneCountInString(p.NegativePrompt) > 1000 {
		return p, invalid("negativePrompt", "negativePrompt 不超过 1000 个字")
	}
	list := func(vals []string) string { return strings.Join(vals, "、") }
	if kind == mediaKindImage {
		p.Duration, p.Resolution = 0, ""
		p.N = min(max(p.N, 1), cfg.MaxImages)
		if p.Size != "" {
			if (len(cfg.Sizes) > 0 && !slices.Contains(cfg.Sizes, p.Size)) || (len(cfg.Sizes) == 0 && !sizeRe.MatchString(p.Size)) {
				return p, invalid("size", "size 不在该模型支持的范围内（可选："+list(cfg.Sizes)+"）")
			}
		}
		if p.AspectRatio != "" {
			if !ratioRe.MatchString(p.AspectRatio) || (len(cfg.AspectRatios) > 0 && !slices.Contains(cfg.AspectRatios, p.AspectRatio)) {
				return p, invalid("aspectRatio", "aspectRatio 不在该模型支持的范围内（可选："+list(cfg.AspectRatios)+"）")
			}
		}
		if p.Quality != "" && !slices.Contains(cfg.Qualities, p.Quality) {
			return p, invalid("quality", "quality 不在该模型支持的范围内（可选："+list(cfg.Qualities)+"）")
		}
		switch {
		case p.Size == "" && p.AspectRatio != "" && len(cfg.Sizes) > 0:
			p.Size = sizeForRatio(cfg.Sizes, p.AspectRatio)
		case p.Size == "" && p.AspectRatio == "" && len(cfg.Sizes) > 0 && cfg.Adapter == adapterOpenAIImages:
			p.Size = cfg.Sizes[0]
		}
		if p.AspectRatio == "" && p.Size != "" {
			p.AspectRatio = ratioOfSize(p.Size)
		}
		return p, nil
	}
	// 视频
	p.N, p.Quality = 1, ""
	if p.Duration <= 0 {
		p.Duration = 5
		if len(cfg.Durations) > 0 {
			p.Duration = cfg.Durations[0]
		}
	}
	if len(cfg.Durations) > 0 { // 夹取到最接近的可选时长
		best := cfg.Durations[0]
		for _, d := range cfg.Durations {
			if abs(d-p.Duration) < abs(best-p.Duration) {
				best = d
			}
		}
		p.Duration = best
	} else {
		p.Duration = min(p.Duration, 120)
	}
	p.Resolution = strings.ToLower(p.Resolution)
	if p.Resolution != "" && len(cfg.Resolutions) > 0 && !slices.Contains(cfg.Resolutions, p.Resolution) {
		return p, invalid("resolution", "resolution 不在该模型支持的范围内（可选："+list(cfg.Resolutions)+"）")
	}
	if p.Resolution == "" && len(cfg.Resolutions) > 0 {
		p.Resolution = cfg.Resolutions[0]
	}
	if p.AspectRatio != "" && (!ratioRe.MatchString(p.AspectRatio) || (len(cfg.AspectRatios) > 0 && !slices.Contains(cfg.AspectRatios, p.AspectRatio))) {
		return p, invalid("aspectRatio", "aspectRatio 不在该模型支持的范围内（可选："+list(cfg.AspectRatios)+"）")
	}
	if p.AspectRatio == "" && len(cfg.AspectRatios) > 0 {
		p.AspectRatio = cfg.AspectRatios[0]
	}
	if p.Size != "" && len(cfg.Sizes) > 0 && !slices.Contains(cfg.Sizes, p.Size) {
		return p, invalid("size", "size 不在该模型支持的范围内（可选："+list(cfg.Sizes)+"）")
	}
	if p.Size == "" {
		p.Size = pickVideoSize(cfg, p.Resolution, p.AspectRatio)
	}
	return p, nil
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// pickVideoSize：有 sizes 时在其中挑与比例、分辨率最接近的，否则按分辨率与比例计算。
func pickVideoSize(cfg *mediaCfg, resolution, ratio string) string {
	if len(cfg.Sizes) > 0 {
		cands := cfg.Sizes
		if n, err := strconv.Atoi(strings.TrimSuffix(resolution, "p")); err == nil {
			var match []string
			for _, s := range cfg.Sizes {
				w, h, _ := strings.Cut(s, "x")
				wi, _ := strconv.Atoi(w)
				hi, _ := strconv.Atoi(h)
				if min(wi, hi) == n {
					match = append(match, s)
				}
			}
			if len(match) > 0 {
				cands = match
			}
		}
		return sizeForRatio(cands, ratio)
	}
	if w, h := videoSize(resolution, ratio); w > 0 {
		return fmt.Sprintf("%dx%d", w, h)
	}
	return ""
}

// estimateCost：图片 = 单价 × 张数；视频 = 单价 × 秒数。单价是币种单位，结果是微单位（四舍五入，有价格至少 1）。
func estimateCost(cfg *mediaCfg, kind string, p genParams) int64 {
	if cfg == nil || cfg.UnitPrice <= 0 {
		return 0
	}
	units := p.N
	if kind == mediaKindVideo {
		units = p.Duration
	}
	if units <= 0 {
		return 0
	}
	return max(1, microOf(cfg.UnitPrice*float64(units)))
}

// ---------- 用量统计 ----------

const todayStartSQL = `(date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC')`

// countGenerationsToday：今天（UTC）提交的次数，失败与取消的不计。
func (s *Server) countGenerationsToday(ctx context.Context, uid, orgID string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM generations x WHERE user_id=$1 AND status NOT IN ('failed','canceled') AND created_at >= `+todayStartSQL+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}

func (s *Server) mediaStorageBytes(ctx context.Context, uid, orgID string) (n int64) {
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(o.size),0) FROM generation_outputs o JOIN generations x ON x.id=o.generation_id WHERE x.user_id=$1`+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}

// ---------- 创建 ----------

// createGeneration 校验并创建任务，随后在后台运行；返回任务 id。
// fromTool 为 true 表示由对话工具创建：对话本身已占用一个并发名额，这里不再占用。
func (s *Server) createGeneration(ctx context.Context, uid, orgID string, in genIn, fromTool bool) (string, *genErr) {
	if in.Kind != mediaKindImage && (in.Kind != mediaKindVideo || !s.videoEnabled(ctx)) {
		return "", invalid("kind", "kind 只能是 image")
	}
	feat := kindFeature(in.Kind)
	gate := s.planGate(ctx, uid, orgID)
	if !gate.feature(feat) {
		return "", gerr(http.StatusForbidden, "plan.feature_disabled", "当前套餐不包含"+featureLabel(feat), "feature", feat)
	}
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.Prompt == "" {
		return "", invalid("prompt", "提示词不能为空")
	}
	if utf8.RuneCountInString(in.Prompt) > maxGenerationPrompt {
		return "", invalid("prompt", fmt.Sprintf("提示词不超过 %d 个字", maxGenerationPrompt))
	}
	slug := strings.TrimSpace(in.Model)
	if slug == "" {
		if slug = s.resolveDefaultModel(ctx, uid, in.Kind); slug == "" {
			return "", gerr(http.StatusBadRequest, "model.unavailable", "管理员尚未配置可用的"+map[string]string{"image": "图片", "video": "视频"}[in.Kind]+"生成模型")
		}
	}
	mi, err := s.loadModel(ctx, slug)
	if err != nil {
		return "", gerr(http.StatusBadRequest, "model.unavailable", "模型不可用或管理员尚未配置模型")
	}
	if !slices.Contains(mi.Caps, kindCapability(in.Kind)) {
		return "", invalid("model", "该模型不是"+map[string]string{"image": "图片", "video": "视频"}[in.Kind]+"生成模型")
	}
	if mi.restricted(s.planIDFor(ctx, uid, orgID), orgID) {
		return "", gerr(http.StatusForbidden, "model.not_allowed", "该模型对当前套餐或组织不可用")
	}
	if !s.modelAllowed(ctx, uid, orgID, slug) {
		msg, extra := s.notInPlan(ctx, uid, orgID, slug)
		kv := []any{}
		for k, v := range extra {
			kv = append(kv, k, v)
		}
		return "", gerr(http.StatusForbidden, "model.not_in_plan", msg, kv...)
	}
	cands, err := s.resolveRoutes(ctx, slug, uid, orgID)
	if err != nil || len(cands) == 0 {
		return "", gerr(http.StatusBadRequest, "model.unavailable", "模型不可用或管理员尚未配置模型")
	}
	cfg := mi.effectiveMedia(in.Kind, cands[0].Upstream)
	if cfg == nil {
		return "", gerr(http.StatusBadRequest, "generation.unconfigured", "该模型尚未配置媒体参数（media.adapter），请联系管理员")
	}
	params, gerrV := normalizeParams(cfg, in.Kind, in.Params)
	if gerrV != nil {
		return "", gerrV
	}
	// 参考图：必须是本人上传的图片
	refIDs := []string{}
	for _, id := range in.ReferenceFileIDs {
		if !uuidRe.MatchString(id) {
			return "", invalid("referenceFileIds", "referenceFileIds 里有无效的文件 id")
		}
		if id = strings.ToLower(id); !slices.Contains(refIDs, id) {
			refIDs = append(refIDs, id)
		}
	}
	if len(refIDs) > 0 {
		if !cfg.SupportsRefImages {
			return "", invalid("referenceFileIds", "该模型不支持参考图")
		}
		if len(refIDs) > cfg.MaxRefImages {
			return "", invalid("referenceFileIds", fmt.Sprintf("该模型最多支持 %d 张参考图", cfg.MaxRefImages))
		}
		var ok int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM files WHERE id = ANY($1::text[]::uuid[]) AND owner_id=$2 AND mime LIKE 'image/%'`, refIDs, uid).Scan(&ok)
		if ok != len(refIDs) {
			return "", invalid("referenceFileIds", "参考图必须是你自己上传的图片文件")
		}
	}
	if in.ChatID != nil {
		var ok bool
		if !uuidRe.MatchString(*in.ChatID) || s.DB.QueryRow(ctx, `SELECT true FROM chats WHERE id=$1 AND user_id=$2`, *in.ChatID, uid).Scan(&ok) != nil {
			return "", gerr(http.StatusNotFound, "chat.not_found", "对话不存在")
		}
	}
	if in.ProjectID != nil {
		var ok bool
		if !uuidRe.MatchString(*in.ProjectID) || s.DB.QueryRow(ctx, `SELECT true FROM projects WHERE id=$1 AND owner_id=$2`, *in.ProjectID, uid).Scan(&ok) != nil {
			return "", gerr(http.StatusNotFound, "project.not_found", "项目不存在")
		}
	}
	// 套餐限额：每日次数、生成结果总容量
	if gate.planRow != nil {
		if m := gate.Limits.MaxGenerationsPerDay; m > 0 && s.countGenerationsToday(ctx, uid, orgID) >= m {
			return "", gerr(http.StatusForbidden, "plan.limit_reached", fmt.Sprintf("已达到当前套餐的%s上限（%d）", planLimitLabels["maxGenerationsPerDay"], m), "limit", "maxGenerationsPerDay", "max", m)
		}
		if m := gate.Limits.MaxMediaStorageMB; m > 0 && s.mediaStorageBytes(ctx, uid, orgID) >= int64(m)<<20 {
			return "", gerr(http.StatusForbidden, "plan.limit_reached", fmt.Sprintf("已达到当前套餐的%s上限（%d）", planLimitLabels["maxMediaStorageMB"], m), "limit", "maxMediaStorageMB", "max", m)
		}
	}
	imgTier := ""
	if in.Kind == mediaKindImage {
		imgTier = effImageTier(cfg, slug, cands[0].Upstream)
		if ge := s.imageQuotaCheck(ctx, uid, orgID, gate, imgTier, max(1, params.N)); ge != nil {
			return "", ge
		}
	}
	if est := estimateCost(cfg, in.Kind, params); est > 0 {
		if ge := s.billGate(ctx, uid, orgID, est); ge != nil {
			if ge.Code == "billing.insufficient" {
				return "", gerr(http.StatusPaymentRequired, "billing.insufficient", fmt.Sprintf("余额不足（预计需要 %s%s），请使用兑换码充值", s.billingCfg(ctx).Symbol, strconv.FormatFloat(amtOf(est), 'f', -1, 64)))
			}
			kv := []any{}
			for k, v := range ge.Extra {
				kv = append(kv, k, v)
			}
			e := gerr(ge.Status, ge.Code, ge.Msg, kv...)
			e.RetryAfter = ge.RetryAfter
			return "", e
		}
	}
	held := false
	if !fromTool {
		if !s.conc.acquire(gate.spaceKey(uid), gate.concurrencyLimit()) {
			return "", gerr(http.StatusTooManyRequests, "plan.concurrency", fmt.Sprintf("当前套餐最多同时进行 %d 个生成，请等待进行中的任务结束", gate.Concurrency))
		}
		held = true
	}
	pb, _ := json.Marshal(params)
	var id string
	err = s.DB.QueryRow(ctx,
		`INSERT INTO generations (org_id,user_id,kind,model_slug,prompt,params,reference_file_ids,adapter,chat_id,project_id,image_tier,client)
		 VALUES ($1,$2,$3,$4,$5,$6,$7::text[]::uuid[],$8,$9,$10,$11,$12) RETURNING id::text`,
		orgID, uid, in.Kind, slug, in.Prompt, pb, refIDs, cfg.Adapter, in.ChatID, in.ProjectID, imgTier, nullIfEmpty(clientFrom(ctx))).Scan(&id)
	if err != nil {
		if held {
			s.conc.release(gate.spaceKey(uid))
		}
		return "", gerr(http.StatusInternalServerError, "internal", "服务器错误")
	}
	if s.nodeRole() == "api" {
		if held {
			s.conc.release(gate.spaceKey(uid))
		}
		s.publishClusterEvent(ctx, clusterEvent{Type: "gen.enqueued", ID: id})
	} else {
		_, _ = s.DB.Exec(ctx, `UPDATE generations SET worker_instance=$2, lease_until=now() + make_interval(secs => $3) WHERE id=$1`,
			id, s.instanceID, int(generationLeaseTTL.Seconds()))
		s.launchGeneration(id, held, gate.spaceKey(uid))
	}
	return id, nil
}

// ---------- 运行 ----------

func (s *Server) spawnGeneration(id string) { s.launchGeneration(id, false, "") }

// writeGenObject stores a generated image/thumbnail in remote S3/R2/OSS/COS when enabled, or local LUNARIS_MEDIA_DIR otherwise.
func (s *Server) writeGenObject(ctx context.Context, genID, name, mime string, data []byte) error {
	if s.storageManager().IsRemote() {
		return s.storageManager().PutBytes(ctx, genObjectKey(genID, name), data, mime)
	}
	return writeGenFile(genID, name, data)
}

func (s *Server) removeGenObjects(ctx context.Context, genID string) {
	_ = os.RemoveAll(genDir(genID))
	if s.storageManager().IsRemote() {
		if err := s.storageManager().DeletePrefix(ctx, genObjectPrefix(genID)); err != nil {
			_, _ = s.EnqueueAsyncJob(ctx, AsyncJobInput{
				Queue:          "maintenance",
				Kind:           "storage.delete_prefix",
				Payload:        map[string]string{"prefix": genObjectPrefix(genID)},
				IdempotencyKey: "del-gen-" + genID,
			})
		}
	}
}

// launchGeneration 在后台运行任务；held 表示结束后要归还用户的并发名额。已有上游任务 id 的视频会从中断处继续轮询。
func (s *Server) launchGeneration(id string, held bool, concKey string) {
	ctx, cancel := context.WithCancel(context.Background())
	s.genCancels.Store(id, cancel)
	s.genWG.Add(1)
	go func() {
		defer s.genWG.Done()
		defer cancel()
		defer s.genCancels.Delete(id)
		if held {
			defer s.conc.release(concKey)
		}
		s.runGeneration(ctx, id)
	}()
}

// WaitGenerations 等所有进行中的生成结束（测试与优雅退出用）。
func (s *Server) waitGenerations() { s.genWG.Wait() }

type genJob struct {
	ID, OrgID, UserID, Kind, Model, Prompt, Adapter string
	Params                                          genParams
	RefIDs                                          []string
	ChannelID                                       *string
	Upstream                                        string
	TaskID                                          *string
	ChatID                                          *string
	StartedAt                                       *time.Time
	Status                                          string
}

func (s *Server) loadJob(ctx context.Context, id string) (*genJob, error) {
	j := &genJob{}
	var pb []byte
	err := s.DB.QueryRow(ctx,
		`SELECT id::text, org_id::text, user_id::text, kind, model_slug, prompt, adapter, params, reference_file_ids::text[], channel_id::text,
		        upstream_name, upstream_task_id, chat_id::text, started_at, status FROM generations WHERE id=$1`, id).
		Scan(&j.ID, &j.OrgID, &j.UserID, &j.Kind, &j.Model, &j.Prompt, &j.Adapter, &pb, &j.RefIDs, &j.ChannelID, &j.Upstream, &j.TaskID, &j.ChatID, &j.StartedAt, &j.Status)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(pb, &j.Params)
	return j, nil
}

func activeStatusSQL() string { return `status IN ('queued','running')` }

func (s *Server) failGeneration(j *genJob, msg string) {
	_, _ = s.DB.Exec(context.Background(),
		`UPDATE generations SET status='failed', error=$2, finished_at=now() WHERE id=$1 AND `+activeStatusSQL(), j.ID, trunc(msg, 500))
}

func (s *Server) setProgress(id string, p int) {
	_, _ = s.DB.Exec(context.Background(), `UPDATE generations SET progress=$2 WHERE id=$1 AND status='running' AND progress<>$2`, id, p)
}

func (s *Server) mediaClientFor(c routeCand, key string, cfg *mediaCfg) *mediaClient {
	eff := cfg
	// OpenRouter 与通用 OpenAI 代理渠道（非 googleapis.com / 非 newapi）不提供 Gemini 原生 /v1beta/...:generateContent，
	// 自动切换为 chat_modalities（/chat/completions + modalities）
	base := strings.ToLower(c.BaseURL)
	useChatModal := strings.Contains(base, "openrouter.ai") ||
		c.UpstreamType == "openrouter" ||
		(c.UpstreamType == "openai" && !strings.Contains(base, "googleapis.com"))
	if cfg != nil && cfg.Adapter == adapterGeminiNative && useChatModal {
		cp := *cfg
		cp.Adapter = adapterChatModal
		eff = &cp
	}
	return &mediaClient{base: c.BaseURL, key: key, allowPrivate: s.AllowPrivateNet, cfg: eff}
}

func (s *Server) loadRefs(ctx context.Context, uid string, ids []string) ([]refImage, error) {
	var out []refImage
	for _, id := range ids {
		var r refImage
		if err := s.DB.QueryRow(ctx, `SELECT name, mime, data FROM files WHERE id=$1 AND owner_id=$2`, id, uid).Scan(&r.Name, &r.Mime, &r.Data); err != nil {
			return nil, errors.New("参考图已被删除")
		}
		out = append(out, r)
	}
	return out, nil
}

func (s *Server) runGeneration(ctx context.Context, id string) {
	j, err := s.loadJob(ctx, id)
	if err != nil || (j.Status != "queued" && j.Status != "running") {
		return
	}
	resuming := j.TaskID != nil && *j.TaskID != "" && j.Kind == mediaKindVideo
	// 全局并发：排队等待名额
	sem := s.imgSem
	if j.Kind == mediaKindVideo {
		sem = s.vidSem
	}
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return
	}
	if !resuming {
		tag, err := s.DB.Exec(ctx, `UPDATE generations SET status='running', started_at=now(), progress=0 WHERE id=$1 AND status='queued'`, id)
		if err != nil || tag.RowsAffected() == 0 {
			return // 已被取消或删除
		}
		j.StartedAt = ptr(time.Now())
	}
	mi, err := s.loadModel(ctx, j.Model)
	if err != nil {
		s.failGeneration(j, "模型已不可用")
		return
	}
	var routes []routeCand
	if resuming {
		c, err := s.routeByChannel(ctx, *j.ChannelID, j.Upstream)
		if err != nil {
			s.failGeneration(j, interruptedMsg)
			return
		}
		routes = []routeCand{c}
	} else if routes, err = s.resolveRoutes(ctx, j.Model, j.UserID, j.OrgID); err != nil || len(routes) == 0 {
		s.failGeneration(j, "没有可用的渠道")
		return
	}
	cfg := mi.effectiveMedia(j.Kind, routes[0].Upstream)
	if cfg == nil {
		s.failGeneration(j, "模型的媒体配置已失效")
		return
	}
	cfg.Adapter = cmpOr(j.Adapter, cfg.Adapter)
	refs, err := s.loadRefs(ctx, j.UserID, j.RefIDs)
	if err != nil {
		s.failGeneration(j, err.Error())
		return
	}
	if j.Kind == mediaKindImage {
		s.runImage(ctx, j, cfg, routes, refs)
	} else {
		s.runVideo(ctx, j, cfg, routes, refs)
	}
}

func ptr[T any](v T) *T { return &v }

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Server) routeByChannel(ctx context.Context, channelID, upstream string) (routeCand, error) {
	c := routeCand{ChannelID: channelID, Upstream: upstream}
	if err := s.DB.QueryRow(ctx, `SELECT name, base_url, keys_enc FROM channels WHERE id=$1`, channelID).Scan(&c.ChannelName, &c.BaseURL, &c.Keys); err != nil || len(c.Keys) == 0 {
		return c, errors.New("渠道不存在")
	}
	return c, nil
}

// userError 把上游错误整理成给用户看的中文说明，绝不暴露 API 端点、域名或原始上游响应。
func userError(err error) string {
	return sanitizeGenerationError(err, "", "")
}

func (s *Server) runImage(ctx context.Context, j *genJob, cfg *mediaCfg, routes []routeCand, refs []refImage) {
	var outs []mediaOut
	var ref upRef
	var lastRoute routeCand
	err := s.tryRoutes(ctx, routes, func(c routeCand, key string) error {
		lastRoute = c
		cl := s.mediaClientFor(c, key, cfg)
		rctx, cancel := context.WithTimeout(ctx, imageTimeout)
		defer cancel()
		var err error
		outs, err = cl.genImages(rctx, imageReq{Model: c.Upstream, Prompt: j.Prompt, Size: j.Params.Size, AspectRatio: j.Params.AspectRatio, Quality: j.Params.Quality,
			NegativePrompt: j.Params.NegativePrompt, N: j.Params.N, Seed: j.Params.Seed, Refs: refs})
		if err == nil {
			ref = cl.upRef(c) // 记下实际服务的渠道、上游模型名与请求 ID，之后到上游日志里找实际花费
		}
		return err
	})
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		s.logAdminUpstreamError(j.OrgID, j.UserID, "generation.upstream_error", "generation", j.ID, j.Model, lastRoute.ChannelName, lastRoute.BaseURL, err)
		s.failGeneration(j, sanitizeGenerationError(err, j.Model, lastRoute.ChannelName))
		return
	}
	var saved []savedOutput
	for i, o := range outs {
		w, h := imageSize(o.Data)
		so := savedOutput{Idx: i, Mime: o.Mime, Size: int64(len(o.Data)), Width: w, Height: h}
		so.File = outputName(i, o.Mime)
		if err := s.writeGenObject(ctx, j.ID, so.File, o.Mime, o.Data); err != nil {
			s.removeGenObjects(context.Background(), j.ID)
			s.failGeneration(j, "保存生成结果失败")
			return
		}
		if t := makeThumb(o.Data); t != nil {
			so.Thumb = thumbFileName(i)
			_ = s.writeGenObject(ctx, j.ID, so.Thumb, "image/jpeg", t)
		}
		saved = append(saved, so)
	}
	s.finishGeneration(j, cfg, saved, ref)
}

func (s *Server) runVideo(ctx context.Context, j *genJob, cfg *mediaCfg, routes []routeCand, refs []refImage) {
	var chosen routeCand
	var subRef upRef // 提交任务那次调用的渠道 / 上游模型 / 响应头请求 ID（之后到上游日志里找实际花费；轮询的请求 ID 不算）
	taskID := ""
	if j.TaskID != nil {
		taskID = *j.TaskID
	}
	var lastRoute routeCand
	if taskID == "" {
		err := s.tryRoutes(ctx, routes, func(c routeCand, key string) error {
			lastRoute = c
			cl := s.mediaClientFor(c, key, cfg)
			id, err := cl.submitVideo(ctx, videoReq{Model: c.Upstream, Prompt: j.Prompt, AspectRatio: j.Params.AspectRatio, Resolution: j.Params.Resolution,
				Size: j.Params.Size, NegativePrompt: j.Params.NegativePrompt, Duration: j.Params.Duration, Seed: j.Params.Seed, Refs: refs})
			if err != nil {
				return err
			}
			taskID, chosen = id, c
			subRef = cl.upRef(c)
			return nil
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			s.logAdminUpstreamError(j.OrgID, j.UserID, "generation.upstream_error", "generation", j.ID, j.Model, lastRoute.ChannelName, lastRoute.BaseURL, err)
			s.failGeneration(j, sanitizeGenerationError(err, j.Model, lastRoute.ChannelName))
			return
		}
		tag, _ := s.DB.Exec(context.Background(),
			`UPDATE generations SET upstream_task_id=$2, channel_id=$3, upstream_name=$4 WHERE id=$1 AND `+activeStatusSQL(), j.ID, taskID, chosen.ChannelID, chosen.Upstream)
		if tag.RowsAffected() == 0 { // 提交期间被取消 / 删除：通知上游取消
			s.cancelUpstream(cfg.Adapter, chosen, taskID)
			return
		}
	} else {
		chosen = routes[0]
		subRef = upRef{ChannelID: chosen.ChannelID, Model: chosen.Upstream} // 重启后续跑：提交时的请求 ID 已丢失，只能记渠道
	}
	key, err := s.openKey(chosen)
	if err != nil {
		s.failGeneration(j, "渠道密钥无法解密")
		return
	}
	cl := s.mediaClientFor(chosen, key, cfg)
	started := time.Now()
	if j.StartedAt != nil {
		started = *j.StartedAt
	}
	deadline := started.Add(videoMaxWait)
	tick := time.NewTicker(videoPollInterval)
	defer tick.Stop()
	fails := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.renewGenerationLease(j.ID)
		if time.Now().After(deadline) {
			s.cancelUpstream(cfg.Adapter, chosen, taskID)
			s.failGeneration(j, fmt.Sprintf("视频生成超时（超过 %d 分钟）", int(videoMaxWait.Minutes())))
			return
		}
		st, err := cl.pollVideo(ctx, taskID)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			fails++
			if !gateway.IsRetryable(err) || fails >= 5 {
				s.logAdminUpstreamError(j.OrgID, j.UserID, "generation.upstream_error", "generation", j.ID, j.Model, chosen.ChannelName, chosen.BaseURL, err)
				s.failGeneration(j, "查询生成进度失败："+sanitizeGenerationError(err, j.Model, chosen.ChannelName))
				return
			}
			continue
		}
		fails = 0
		switch st.Status {
		case "failed":
			s.logAdminUpstreamError(j.OrgID, j.UserID, "generation.upstream_error", "generation", j.ID, j.Model, chosen.ChannelName, chosen.BaseURL, errors.New(st.Err))
			if containsEndpointOrNetDetail(st.Err) || strings.HasPrefix(strings.TrimSpace(st.Err), "{") {
				s.failGeneration(j, "生成失败，请稍后重试或换一个模型")
			} else {
				s.failGeneration(j, trunc(scrubSecretsForLog(st.Err), 240))
			}
			return
		case "canceled":
			s.failGeneration(j, "上游取消了该任务")
			return
		case "succeeded":
			s.saveVideo(ctx, j, cfg, cl, taskID, st, subRef)
			return
		}
		prog := st.Progress
		if prog < 0 { // 上游不给进度：按已用时间估算，最多到 95%
			if st.Status == "queued" {
				prog = 3
			} else {
				prog = min(95, 10+int(time.Since(started).Seconds()/90*80))
			}
		}
		s.setProgress(j.ID, min(prog, 99))
	}
}

func (s *Server) saveVideo(ctx context.Context, j *genJob, cfg *mediaCfg, cl *mediaClient, taskID string, st videoState, ref upRef) {
	body, ct, err := cl.fetchVideo(ctx, taskID, st)
	if err != nil {
		if ctx.Err() == nil {
			s.logAdminUpstreamError(j.OrgID, j.UserID, "generation.upstream_error", "generation", j.ID, j.Model, "", cl.base, err)
			s.failGeneration(j, "下载视频失败："+sanitizeGenerationError(err, j.Model, ""))
		}
		return
	}
	defer body.Close()
	if err := os.MkdirAll(genDir(j.ID), 0o755); err != nil {
		s.failGeneration(j, "保存生成结果失败")
		return
	}
	tmp := filepath.Join(genDir(j.ID), "0.part")
	f, err := os.Create(tmp)
	if err != nil {
		s.failGeneration(j, "保存生成结果失败")
		return
	}
	n, err := io.Copy(f, body)
	f.Close()
	if err != nil {
		_ = os.RemoveAll(genDir(j.ID))
		if ctx.Err() == nil {
			s.failGeneration(j, "下载视频失败："+userError(err))
		}
		return
	}
	head := make([]byte, 512)
	hf, _ := os.Open(tmp)
	hn, _ := hf.Read(head)
	hf.Close()
	mime := http.DetectContentType(head[:hn])
	if !strings.HasPrefix(mime, "video/") {
		if strings.HasPrefix(ct, "video/") {
			mime = ct
		} else {
			_ = os.RemoveAll(genDir(j.ID))
			s.failGeneration(j, "上游返回的内容不是视频")
			return
		}
	}
	name := outputName(0, mime)
	if s.storageManager().IsRemote() {
		rf, err := os.Open(tmp)
		if err != nil {
			_ = os.RemoveAll(genDir(j.ID))
			s.failGeneration(j, "保存生成结果失败")
			return
		}
		putErr := s.storageManager().Put(ctx, genObjectKey(j.ID, name), rf, n, mime)
		_ = rf.Close()
		_ = os.RemoveAll(genDir(j.ID))
		if putErr != nil {
			s.failGeneration(j, "上传视频至对象存储失败")
			return
		}
	} else {
		if err := os.Rename(tmp, filepath.Join(genDir(j.ID), name)); err != nil {
			_ = os.RemoveAll(genDir(j.ID))
			s.failGeneration(j, "保存生成结果失败")
			return
		}
	}
	dur := j.Params.Duration
	if st.Duration > 0 {
		dur = st.Duration
	}
	w, h := 0, 0
	if sz := j.Params.Size; sz != "" {
		ws, hs, _ := strings.Cut(sz, "x")
		w, _ = strconv.Atoi(ws)
		h, _ = strconv.Atoi(hs)
	} else if vw, vh := videoSize(j.Params.Resolution, j.Params.AspectRatio); vw > 0 {
		w, h = vw, vh
	}
	s.finishGeneration(j, cfg, []savedOutput{{Idx: 0, File: name, Mime: mime, Size: n, Width: w, Height: h, DurationSec: dur}}, ref)
}

type savedOutput struct {
	Idx               int
	File, Mime, Thumb string
	Size              int64
	Width, Height     int
	DurationSec       int
}

// finishGeneration 在一个事务里把任务置为成功、写输出记录并扣费；任务已被取消 / 删除时丢弃文件。
// ref 是上游调用信息（图片生成会记；视频按任务计，保持预估值，传空）。
func (s *Server) finishGeneration(j *genJob, cfg *mediaCfg, outs []savedOutput, ref upRef) {
	ctx := context.Background()
	p := j.Params
	p.N = len(outs)
	if j.Kind == mediaKindVideo && len(outs) > 0 && outs[0].DurationSec > 0 {
		p.Duration = outs[0].DurationSec
	}
	costM := estimateCost(cfg, j.Kind, p)
	credits := s.billingCfg(ctx).credits(costM)
	var pay payer // 窗口内不扣余额，只记用量；超限（额外用量）才扣。要在开事务之前查（见 rowQuerier）
	if costM > 0 {
		pay = s.shouldCharge(ctx, j.UserID, j.OrgID)
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		s.removeGenObjects(ctx, j.ID)
		s.failGeneration(j, "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	discard := func() { s.removeGenObjects(ctx, j.ID) }
	// fail 先回滚（归还连接、放开这条任务记录的锁）再标记失败：failGeneration 用的是另一条连接
	fail := func() {
		_ = tx.Rollback(ctx)
		discard()
		s.failGeneration(j, "服务器错误")
	}
	tag, err := tx.Exec(ctx,
		`UPDATE generations SET status='succeeded', progress=100, error='', n_outputs=$2, credits=$3, cost_micro=$4, finished_at=now() WHERE id=$1 AND `+activeStatusSQL(),
		j.ID, len(outs), credits, costM)
	if err != nil || tag.RowsAffected() == 0 {
		discard()
		return
	}
	for _, o := range outs {
		var thumb any
		if o.Thumb != "" {
			thumb = o.Thumb
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO generation_outputs (generation_id,idx,file_name,mime,size,width,height,duration_sec,thumb_name) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)`,
			j.ID, o.Idx, o.File, o.Mime, o.Size, o.Width, o.Height, o.DurationSec, thumb); err != nil {
			fail()
			return
		}
	}
	var charged, missed int64
	if pay.On {
		if charged, err = s.chargeUsage(ctx, tx, pay, j.UserID, costM, "usage", "generation", j.ID); err != nil {
			fail()
			return
		}
		missed = costM - charged
	}
	var latency int
	if j.StartedAt != nil {
		latency = int(time.Since(*j.StartedAt).Milliseconds())
	}
	_, _ = tx.Exec(ctx,
		`INSERT INTO usage_records (org_id,user_id,chat_id,model_slug,input_tokens,output_tokens,credits,cost_micro,latency_ms,status,
		                            channel_id,upstream_model,upstream_request_id,list_cost_micro,charged_micro,generation_id,client,scene,upstream_miss,team_usage,team_charged,uncollected_micro)
		 VALUES ($1,$2,$3,$4,0,0,$5,$6,$7,'done',$8,$9,$10,$6,$11,$12,
		         COALESCE((SELECT client FROM generations WHERE id=$12::uuid), (SELECT client FROM chats WHERE id=$3::uuid), 'unknown'),'image',$13,
		         EXISTS(SELECT 1 FROM organizations WHERE id=$1 AND type='team'),$14,$15)`,
		j.OrgID, j.UserID, j.ChatID, j.Model, credits, costM, latency, nullIfEmpty(ref.ChannelID), ref.Model, ref.RequestIDs, charged, j.ID, ref.missOf(), pay.OrgID != "", missed)
	if err := tx.Commit(ctx); err != nil {
		fail()
	}
}

// cancelUpstream 尽力取消上游的视频任务（用任务提交时的渠道）。
func (s *Server) cancelUpstream(adapter string, c routeCand, taskID string) {
	if taskID == "" || c.ChannelID == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if len(c.Keys) == 0 || c.BaseURL == "" {
			rc, err := s.routeByChannel(ctx, c.ChannelID, c.Upstream)
			if err != nil {
				return
			}
			c = rc
		}
		key, err := s.openKey(c)
		if err != nil {
			return
		}
		_ = s.mediaClientFor(c, key, &mediaCfg{Adapter: adapter}).cancelVideo(ctx, taskID)
	}()
}

// recoverGenerations 服务启动时调用：单实例重启时立即回收全部未完成任务；多副本集群中仅恢复租约已过期或所属节点已失联的残留任务，避免滚动发布误杀兄弟节点在途任务。
func (s *Server) recoverGenerations(ctx context.Context) {
	var peers int
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM server_instances WHERE id::text <> $1 AND seen_at > now() - interval '90 seconds'`, s.instanceID).Scan(&peers)
	q := `SELECT id::text, user_id::text, kind, upstream_task_id, channel_id::text FROM generations WHERE ` + activeStatusSQL()
	upd := `UPDATE generations SET status='failed', error=$2, lease_until=NULL, finished_at=now() WHERE id=$1 AND ` + activeStatusSQL()
	if peers > 0 {
		q += ` AND (lease_until IS NULL OR lease_until < now()) AND (worker_instance IS NULL OR worker_instance NOT IN (SELECT id::text FROM server_instances WHERE seen_at > now() - interval '90 seconds'))`
		upd += ` AND (lease_until IS NULL OR lease_until < now())`
	}
	rows, err := s.DB.Query(ctx, q)
	if err != nil {
		return
	}
	type item struct {
		id, uid, kind string
		task, ch      *string
	}
	var items []item
	for rows.Next() {
		var it item
		if rows.Scan(&it.id, &it.uid, &it.kind, &it.task, &it.ch) == nil {
			items = append(items, it)
		}
	}
	rows.Close()
	for _, it := range items {
		if it.kind == mediaKindVideo && it.task != nil && *it.task != "" && it.ch != nil {
			// api-only 节点不直接拉起后台视频轮询，留给 worker 节点接管
			if s.nodeRole() != "api" {
				s.launchGeneration(it.id, false, it.uid)
			}
			continue
		}
		_, _ = s.DB.Exec(ctx, upd, it.id, interruptedMsg)
	}
}

// ---------- 输出 JSON ----------

type genRow struct {
	ID, OrgID, UserID, Kind, Model, ModelName, Prompt, Status, Error string
	Params                                                           json.RawMessage
	RefIDs                                                           []string
	Progress, NOutputs                                               int
	Credits, CostMicro                                               int64
	ChatID, ProjectID, TaskID                                        *string
	CreatedAt                                                        time.Time
	StartedAt, FinishedAt                                            *time.Time
}

const genCols = `g.id::text, g.org_id::text, g.user_id::text, g.kind, g.model_slug, COALESCE((SELECT display_name FROM models WHERE slug=g.model_slug),g.model_slug),
 g.prompt, g.status, g.error, g.params, g.reference_file_ids::text[], g.progress, g.n_outputs, g.credits, g.cost_micro, g.chat_id::text, g.project_id::text, g.upstream_task_id,
 g.created_at, g.started_at, g.finished_at`

func scanGen(r rowScanner, extra ...any) (*genRow, error) {
	g := &genRow{}
	dest := append([]any{&g.ID, &g.OrgID, &g.UserID, &g.Kind, &g.Model, &g.ModelName, &g.Prompt, &g.Status, &g.Error, &g.Params, &g.RefIDs, &g.Progress, &g.NOutputs,
		&g.Credits, &g.CostMicro, &g.ChatID, &g.ProjectID, &g.TaskID, &g.CreatedAt, &g.StartedAt, &g.FinishedAt}, extra...)
	err := r.Scan(dest...)
	return g, err
}

type genOutRow struct {
	Idx                   int
	Mime                  string
	Size                  int64
	Width, Height, DurSec int
	Thumb                 *string
}

func (s *Server) loadOutputs(ctx context.Context, ids []string) map[string][]genOutRow {
	out := map[string][]genOutRow{}
	if len(ids) == 0 {
		return out
	}
	rows, err := s.DB.Query(ctx,
		`SELECT generation_id::text, idx, mime, size, width, height, duration_sec, thumb_name FROM generation_outputs WHERE generation_id = ANY($1::text[]::uuid[]) ORDER BY generation_id, idx`, ids)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var gid string
		var o genOutRow
		if rows.Scan(&gid, &o.Idx, &o.Mime, &o.Size, &o.Width, &o.Height, &o.DurSec, &o.Thumb) == nil {
			out[gid] = append(out[gid], o)
		}
	}
	return out
}

func outputURL(id string, idx int) string {
	return "/api/v1/generations/" + id + "/outputs/" + strconv.Itoa(idx)
}

func (g *genRow) json(outs []genOutRow) map[string]any {
	items := make([]map[string]any, 0, len(outs))
	for _, o := range outs {
		var thumb any
		if o.Thumb != nil && *o.Thumb != "" {
			thumb = outputURL(g.ID, o.Idx) + "/thumb"
		}
		items = append(items, map[string]any{"idx": o.Idx, "mime": o.Mime, "size": o.Size, "width": o.Width, "height": o.Height,
			"durationSec": o.DurSec, "url": outputURL(g.ID, o.Idx), "thumbUrl": thumb})
	}
	var params any = map[string]any{}
	if len(g.Params) > 0 {
		params = g.Params
	}
	return map[string]any{
		"id": g.ID, "kind": g.Kind, "model": g.Model, "modelName": g.ModelName, "prompt": g.Prompt, "status": g.Status, "progress": g.Progress,
		"error": sanitizeDisplayError(g.Error), "credits": g.Credits, "costAmount": amtOf(g.CostMicro), "createdAt": g.CreatedAt, "startedAt": g.StartedAt, "finishedAt": g.FinishedAt,
		"outputs": items, "params": params, "chatId": g.ChatID, "projectId": g.ProjectID, "referenceFileIds": nonNil(g.RefIDs),
	}
}

// ---------- 处理器 ----------

func (s *Server) mediaRoutes(r chi.Router) {
	r.Post("/generations", s.createGenerationHandler)
	r.Get("/generations", s.listGenerations)
	r.Get("/generations/{id}", s.getGeneration)
	r.Delete("/generations/{id}", s.deleteGeneration)
	r.Post("/generations/{id}/cancel", s.cancelGeneration)
	r.Post("/generations/{id}/retry", s.retryGeneration)
	r.Post("/generations/{id}/share", s.shareGeneration)
	r.Get("/generations/{id}/shares", s.listGenerationShares)
	r.Delete("/generations/{id}/share/{shareId}", s.deleteGenerationShare)
	r.Get("/generations/{id}/outputs/{idx}", s.serveOutput)
	r.Get("/generations/{id}/outputs/{idx}/thumb", s.serveOutputThumb)
	r.Post("/generations/{id}/outputs/{idx}/to-file", s.outputToFile)
}

func (s *Server) createGenerationHandler(w http.ResponseWriter, r *http.Request) {
	var in genIn
	if !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	if !s.riskGate(w, r, "chat", c.UserID, in.Prompt) {
		return
	}
	id, e := s.createGeneration(r.Context(), c.UserID, c.OrgID, in, false)
	if e != nil {
		e.write(w)
		return
	}
	s.audit(r, "generation.create", "generation", id, map[string]any{"kind": in.Kind, "model": in.Model})
	if in.ChatID != nil { // createGeneration 已确认对话属于本人
		s.appendGenerationTurn(r.Context(), *in.ChatID, c.UserID, id)
	}
	var status string
	_ = s.DB.QueryRow(r.Context(), `SELECT status FROM generations WHERE id=$1`, id).Scan(&status)
	writeJSON(w, http.StatusAccepted, map[string]any{"id": id, "status": status})
}

// loadGenFor 取任务：本人的，或被分享给本人的。owner 表示是否本人。
func (s *Server) loadGenFor(ctx context.Context, id, uid string) (g *genRow, owner bool, shareID string, ok bool) {
	if !uuidRe.MatchString(id) {
		return nil, false, "", false
	}
	var sid *string
	row, err := scanGen(s.DB.QueryRow(ctx,
		`SELECT `+genCols+`, (SELECT sh.id::text FROM generation_shares sh WHERE sh.generation_id=g.id AND sh.shared_with=$2) FROM generations g
		 WHERE g.id=$1 AND (g.user_id=$2 OR EXISTS (SELECT 1 FROM generation_shares sh WHERE sh.generation_id=g.id AND sh.shared_with=$2))`, id, uid), &sid)
	if err != nil {
		return nil, false, "", false
	}
	if sid != nil {
		shareID = *sid
	}
	return row, row.UserID == uid, shareID, true
}

func (s *Server) getGeneration(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	g, owner, shareID, ok := s.loadGenFor(r.Context(), chi.URLParam(r, "id"), uid)
	if !ok {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	j := g.json(s.loadOutputs(r.Context(), []string{g.ID})[g.ID])
	if !owner {
		s.decorateShared(r.Context(), j, g, shareID)
	}
	writeJSON(w, http.StatusOK, j)
}

// decorateShared：被分享者看到的记录不含花费，并带上分享人。
func (s *Server) decorateShared(ctx context.Context, j map[string]any, g *genRow, shareID string) {
	var email, name string
	_ = s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,'') FROM users WHERE id=$1`, g.UserID).Scan(&email, &name)
	j["shared"], j["shareId"] = true, shareID
	j["owner"] = map[string]any{"id": g.UserID, "email": email, "name": name}
	delete(j, "credits")
	delete(j, "costAmount")
	delete(j, "error")
	delete(j, "referenceFileIds")
}

func encodeCursor(t time.Time, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(t.UnixNano(), 10) + "|" + id))
}

func decodeCursor(c string) (time.Time, string, bool) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", false
	}
	ns, id, ok := strings.Cut(string(b), "|")
	n, err := strconv.ParseInt(ns, 10, 64)
	if !ok || err != nil || !uuidRe.MatchString(id) {
		return time.Time{}, "", false
	}
	return time.Unix(0, n), id, true
}

var genStatuses = []string{"queued", "running", "succeeded", "failed", "canceled"}

func (s *Server) listGenerations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	uid := claimsOf(r).UserID
	kind, status, scope := q.Get("kind"), q.Get("status"), q.Get("scope")
	if (kind != "" && kind != mediaKindImage && kind != mediaKindVideo) || (status != "" && !slices.Contains(genStatuses, status)) || (scope != "" && scope != "mine" && scope != "shared") {
		writeErr(w, http.StatusBadRequest, "request.invalid", "kind、status 或 scope 的取值无效")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	args := []any{uid}
	where := []string{}
	from := `generations g`
	cols := genCols + `, NULL::text`
	if scope == "shared" {
		from = `generations g JOIN generation_shares sh ON sh.generation_id=g.id AND sh.shared_with=$1`
		cols = genCols + `, sh.id::text`
	} else {
		where = append(where, `g.user_id=$1`)
	}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.Replace(cond, "?", "$"+strconv.Itoa(len(args)), 1))
	}
	if kind != "" {
		add(`g.kind=?`, kind)
	}
	if !s.videoEnabled(r.Context()) { // 视频生成总开关关闭：用户端看不到视频记录
		where = append(where, `g.kind='image'`)
	}
	if status != "" {
		add(`g.status=?`, status)
	}
	if cur := q.Get("cursor"); cur != "" {
		t, id, ok := decodeCursor(cur)
		if !ok {
			writeErr(w, http.StatusBadRequest, "request.invalid", "cursor 无效")
			return
		}
		args = append(args, t, id)
		where = append(where, fmt.Sprintf(`(g.created_at, g.id) < ($%d, $%d::uuid)`, len(args)-1, len(args)))
	}
	args = append(args, limit+1)
	sql := `SELECT ` + cols + ` FROM ` + from
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, " AND ")
	}
	sql += fmt.Sprintf(` ORDER BY g.created_at DESC, g.id DESC LIMIT $%d`, len(args))
	rows, err := s.DB.Query(r.Context(), sql, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type item struct {
		g  *genRow
		sh *string
	}
	var items []item
	for rows.Next() {
		var sh *string
		if g, err := scanGen(rows, &sh); err == nil {
			items = append(items, item{g, sh})
		}
	}
	rows.Close()
	next := any(nil)
	if len(items) > limit {
		items = items[:limit]
		last := items[len(items)-1].g
		next = encodeCursor(last.CreatedAt, last.ID)
	}
	ids := make([]string, 0, len(items))
	for _, it := range items {
		ids = append(ids, it.g.ID)
	}
	outs := s.loadOutputs(r.Context(), ids)
	data := make([]map[string]any, 0, len(items))
	for _, it := range items {
		j := it.g.json(outs[it.g.ID])
		if scope == "shared" {
			s.decorateShared(r.Context(), j, it.g, deref(it.sh))
		}
		data = append(data, j)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "nextCursor": next})
}

func (s *Server) cancelGeneration(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	var task, ch *string
	var adapter, upstream string
	err := s.DB.QueryRow(r.Context(),
		`UPDATE generations SET status='canceled', finished_at=now(), error='' WHERE id=$1 AND user_id=$2 AND `+activeStatusSQL()+`
		 RETURNING upstream_task_id, channel_id::text, adapter, upstream_name`, id, uid).Scan(&task, &ch, &adapter, &upstream)
	if errors.Is(err, pgx.ErrNoRows) {
		var status string
		if s.DB.QueryRow(r.Context(), `SELECT status FROM generations WHERE id=$1 AND user_id=$2`, id, uid).Scan(&status) != nil {
			writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
			return
		}
		if status == "canceled" { // 幂等
			writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": status})
			return
		}
		writeErr(w, http.StatusConflict, "generation.not_cancelable", "任务已结束，无法取消")
		return
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if cf, ok := s.genCancels.Load(id); ok {
		cf.(context.CancelFunc)()
	}
	s.publishClusterEvent(r.Context(), clusterEvent{Type: "gen.cancel", ID: id})
	if task != nil && ch != nil {
		s.cancelUpstream(adapter, routeCand{ChannelID: *ch, Upstream: upstream}, *task)
	}
	s.audit(r, "generation.cancel", "generation", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "canceled"})
}

func (s *Server) retryGeneration(w http.ResponseWriter, r *http.Request) {
	id, c := chi.URLParam(r, "id"), claimsOf(r)
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	j, err := s.loadJob(r.Context(), id)
	if err != nil || j.UserID != c.UserID {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	if j.Status == "queued" || j.Status == "running" {
		writeErr(w, http.StatusConflict, "generation.not_finished", "任务还在进行中，请先取消再重试")
		return
	}
	// 参考图可能已被删除：只带上仍然存在的
	var refs []string
	if len(j.RefIDs) > 0 {
		rows, err := s.DB.Query(r.Context(), `SELECT id::text FROM files WHERE id = ANY($1::text[]::uuid[]) AND owner_id=$2`, j.RefIDs, c.UserID)
		if err == nil {
			for rows.Next() {
				var fid string
				if rows.Scan(&fid) == nil {
					refs = append(refs, fid)
				}
			}
			rows.Close()
		}
	}
	nid, e := s.createGeneration(r.Context(), c.UserID, c.OrgID, genIn{Kind: j.Kind, Model: j.Model, Prompt: j.Prompt, Params: j.Params, ReferenceFileIDs: refs,
		ChatID: j.ChatID, ProjectID: s.projectOfGen(r.Context(), id)}, false)
	if e != nil {
		e.write(w)
		return
	}
	s.audit(r, "generation.create", "generation", nid, map[string]any{"kind": j.Kind, "model": j.Model, "retryOf": id})
	writeJSON(w, http.StatusAccepted, map[string]any{"id": nid, "status": "queued"})
}

func (s *Server) projectOfGen(ctx context.Context, id string) *string {
	var p *string
	_ = s.DB.QueryRow(ctx, `SELECT project_id::text FROM generations WHERE id=$1`, id).Scan(&p)
	return p
}

func (s *Server) deleteGeneration(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	if !s.removeGeneration(r.Context(), id, uid) {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	s.audit(r, "generation.delete", "generation", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// removeGeneration 删除记录与磁盘文件；进行中的任务先取消。uid 为空表示管理员删除。返回是否删除了记录。
func (s *Server) removeGeneration(ctx context.Context, id, uid string) bool {
	var task, ch *string
	var adapter, upstream, status string
	err := s.DB.QueryRow(ctx,
		`DELETE FROM generations WHERE id=$1 AND ($2='' OR user_id::text=$2) RETURNING upstream_task_id, channel_id::text, adapter, upstream_name, status`, id, uid).
		Scan(&task, &ch, &adapter, &upstream, &status)
	if err != nil {
		return false
	}
	if cf, ok := s.genCancels.Load(id); ok {
		cf.(context.CancelFunc)()
	}
	s.publishClusterEvent(ctx, clusterEvent{Type: "gen.cancel", ID: id})
	if (status == "queued" || status == "running") && task != nil && ch != nil {
		s.cancelUpstream(adapter, routeCand{ChannelID: *ch, Upstream: upstream}, *task)
	}
	s.removeGenObjects(ctx, id)
	return true
}

// ---------- 输出文件 ----------

func (s *Server) outputFileInfo(r *http.Request, thumb bool) (genID, fileName, mime string, ok bool) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	idx, err := strconv.Atoi(chi.URLParam(r, "idx"))
	if err != nil || !uuidRe.MatchString(id) {
		return "", "", "", false
	}
	var name, m string
	var tn *string
	if s.DB.QueryRow(r.Context(),
		`SELECT o.file_name, o.mime, o.thumb_name FROM generation_outputs o JOIN generations g ON g.id=o.generation_id
		 WHERE g.id=$1 AND o.idx=$2 AND (g.user_id=$3 OR EXISTS (SELECT 1 FROM generation_shares sh WHERE sh.generation_id=g.id AND sh.shared_with=$3))`,
		id, idx, uid).Scan(&name, &m, &tn) != nil {
		return "", "", "", false
	}
	if thumb {
		if tn == nil || *tn == "" {
			return "", "", "", false
		}
		return id, *tn, "image/jpeg", true
	}
	return id, name, m, true
}

func (s *Server) serveOutputKind(w http.ResponseWriter, r *http.Request, thumb bool) {
	genID, fileName, mime, ok := s.outputFileInfo(r, thumb)
	if !ok {
		writeErr(w, http.StatusNotFound, "generation.not_found", "文件不存在")
		return
	}
	if s.storageManager().IsRemote() {
		if s.serveStoredObject(w, r, genObjectKey(genID, fileName), mime, "inline", "private, max-age=3600", false) {
			return
		}
	}
	path := filepath.Join(genDir(genID), fileName)
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusNotFound, "generation.not_found", "文件不存在")
		return
	}
	defer f.Close()
	st, _ := f.Stat()
	h := w.Header()
	h.Set("Content-Type", mime)
	h.Set("Content-Disposition", "inline")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=3600")
	http.ServeContent(w, r, "", st.ModTime(), f)
}

func (s *Server) serveOutput(w http.ResponseWriter, r *http.Request) { s.serveOutputKind(w, r, false) }
func (s *Server) serveOutputThumb(w http.ResponseWriter, r *http.Request) {
	s.serveOutputKind(w, r, true)
}

// outputToFile：把某个输出复制成用户自己的文件（方便当参考图）。
func (s *Server) outputToFile(w http.ResponseWriter, r *http.Request) {
	genID, fileName, mime, ok := s.outputFileInfo(r, false)
	if !ok {
		writeErr(w, http.StatusNotFound, "generation.not_found", "文件不存在")
		return
	}
	c := claimsOf(r)
	var data []byte
	var size int64
	if s.storageManager().IsRemote() {
		if meta, err := s.storageManager().Head(r.Context(), genObjectKey(genID, fileName)); err == nil {
			size = meta.Size
			if size > maxFileSize {
				writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "文件超过 20MB，无法复制成文件")
				return
			}
			if rc, _, err := s.storageManager().Get(r.Context(), genObjectKey(genID, fileName)); err == nil {
				data, err = io.ReadAll(io.LimitReader(rc, maxFileSize+1))
				_ = rc.Close()
				if err != nil {
					data = nil
				}
			}
		}
	}
	if data == nil {
		path := filepath.Join(genDir(genID), fileName)
		st, err := os.Stat(path)
		if err != nil {
			writeErr(w, http.StatusNotFound, "generation.not_found", "文件不存在")
			return
		}
		size = st.Size()
		if size > maxFileSize {
			writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "文件超过 20MB，无法复制成文件")
			return
		}
		data, err = os.ReadFile(path)
		if err != nil {
			writeErr(w, http.StatusNotFound, "generation.not_found", "文件不存在")
			return
		}
	}
	if int64(len(data)) > maxFileSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "文件超过 20MB，无法复制成文件")
		return
	}
	if g := s.planGate(r.Context(), c.UserID, c.OrgID); g.planRow != nil {
		if m := g.Limits.MaxStorageMB; m > 0 && s.storageBytes(r.Context(), c.UserID, c.OrgID)+int64(len(data)) > int64(m)<<20 {
			writeLimitReached(w, "maxStorageMB", m)
			return
		}
	}
	gid, idx := chi.URLParam(r, "id"), chi.URLParam(r, "idx")
	name := "generation-" + gid[:8] + "-" + idx + extForMime(mime)
	var fid string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO files (org_id,owner_id,name,mime,size,data) VALUES ($1,$2,$3,$4,$5,$6) RETURNING id::text`,
		c.OrgID, c.UserID, name, mime, len(data), data).Scan(&fid); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": fid, "name": name, "mime": mime})
}

// ---------- 分享 ----------

func (s *Server) shareGeneration(w http.ResponseWriter, r *http.Request) {
	id, c := chi.URLParam(r, "id"), claimsOf(r)
	var in struct {
		Email string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	if email == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请填写对方的邮箱")
		return
	}
	var gid, orgID, status string
	if !uuidRe.MatchString(id) || s.DB.QueryRow(r.Context(), `SELECT id::text, org_id::text, status FROM generations WHERE id=$1 AND user_id=$2`, id, c.UserID).Scan(&gid, &orgID, &status) != nil {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	var target string
	if s.DB.QueryRow(r.Context(),
		`SELECT u.id::text FROM users u JOIN org_members om ON om.user_id=u.id WHERE lower(u.email)=$1 AND om.org_id=$2 AND om.status='active' AND u.status='active'`,
		email, orgID).Scan(&target) != nil {
		writeErr(w, http.StatusNotFound, "generation.user_not_found", "只能分享给同一组织的成员，没有找到这个邮箱")
		return
	}
	if target == c.UserID {
		writeErr(w, http.StatusBadRequest, "generation.share_self", "不能分享给自己")
		return
	}
	var sid string
	if err := s.DB.QueryRow(r.Context(),
		`INSERT INTO generation_shares (generation_id,owner_id,shared_with) VALUES ($1,$2,$3)
		 ON CONFLICT (generation_id, shared_with) DO UPDATE SET owner_id=EXCLUDED.owner_id RETURNING id::text`, gid, c.UserID, target).Scan(&sid); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "generation.share", "generation", gid, map[string]any{"with": email})
	writeJSON(w, http.StatusOK, map[string]any{"id": sid, "email": email, "generationId": gid})
}

func (s *Server) listGenerationShares(w http.ResponseWriter, r *http.Request) {
	id, uid := chi.URLParam(r, "id"), claimsOf(r).UserID
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	var ok bool
	if s.DB.QueryRow(r.Context(), `SELECT true FROM generations WHERE id=$1 AND user_id=$2`, id, uid).Scan(&ok) != nil {
		writeErr(w, http.StatusNotFound, "generation.not_found", "记录不存在")
		return
	}
	rows, err := s.DB.Query(r.Context(),
		`SELECT sh.id::text, u.email, COALESCE(u.display_name,''), sh.created_at FROM generation_shares sh JOIN users u ON u.id=sh.shared_with WHERE sh.generation_id=$1 ORDER BY sh.created_at`, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var sid, email, name string
		var at time.Time
		if rows.Scan(&sid, &email, &name, &at) == nil {
			out = append(out, map[string]any{"id": sid, "email": email, "name": name, "createdAt": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// deleteGenerationShare：记录所有者撤销分享，或被分享者移除自己。
func (s *Server) deleteGenerationShare(w http.ResponseWriter, r *http.Request) {
	id, sid, uid := chi.URLParam(r, "id"), chi.URLParam(r, "shareId"), claimsOf(r).UserID
	if !uuidRe.MatchString(id) || !uuidRe.MatchString(sid) {
		writeErr(w, http.StatusNotFound, "generation.not_found", "分享不存在")
		return
	}
	tag, _ := s.DB.Exec(r.Context(), `DELETE FROM generation_shares WHERE id=$1 AND generation_id=$2 AND (owner_id=$3 OR shared_with=$3)`, sid, id, uid)
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "generation.not_found", "分享不存在")
		return
	}
	s.audit(r, "generation.unshare", "generation", id, nil)
	w.WriteHeader(http.StatusNoContent)
}

// ---------- GET /models?kind=image|video ----------

func (s *Server) listMediaModels(w http.ResponseWriter, r *http.Request, kind string) {
	if kind != mediaKindImage && kind != mediaKindVideo {
		writeErr(w, http.StatusBadRequest, "request.invalid", "kind 只能是 chat、image 或 video")
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	gate := s.planGate(ctx, c.UserID, c.OrgID)
	out := []map[string]any{}
	if !gate.feature(kindFeature(kind)) { // 套餐不含该功能：没有可用模型
		s.addPickerMeta(ctx, out)
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
		return
	}
	rows, err := s.DB.Query(ctx,
		`SELECT `+modelCols+`, m.upstream_name FROM models m WHERE m.enabled AND $3 = ANY(m.capabilities) AND `+modelAllowedSQL+` AND `+routeUsableSQL+` ORDER BY m.display_name`,
		nullIfEmpty(s.planIDFor(ctx, c.UserID, c.OrgID)), nullIfEmpty(c.OrgID), kindCapability(kind))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	models := scanUpModels(rows)
	includeLocked := r.URL.Query().Get("includeLocked") == "1" // 带上档位不够的模型（locked:true），客户端显示“升级后可用”
	needPlans := map[string]any{}
	for _, um := range models {
		m, upstream := um.modelInfo, um.Upstream
		if !gate.modelListed(m.Slug) {
			continue
		}
		locked := !gate.tierOK(m.MinTier)
		if locked && !includeLocked {
			continue
		}
		cfg := m.effectiveMedia(kind, upstream)
		if cfg == nil {
			continue
		}
		mj := cfg.publicJSON()
		if kind == mediaKindImage {
			mj["imageTier"] = effImageTier(cfg, m.Slug, upstream)
		}
		item := map[string]any{"id": m.Slug, "displayName": m.DisplayName, "minTier": m.MinTier, "media": mj, "locked": locked}
		if locked {
			item["needTier"] = m.MinTier
			if _, ok := needPlans[m.MinTier]; !ok {
				needPlans[m.MinTier] = s.needPlanIn(ctx, gate, m.MinTier)
			}
			item["needPlan"] = needPlans[m.MinTier]
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// withExtra 让 scanModel 在 modelCols 之后多扫几列。
type withExtra struct {
	rowScanner
	extra []any
}

func (w withExtra) Scan(dest ...any) error { return w.rowScanner.Scan(append(dest, w.extra...)...) }

// appendGenerationTurn 把一次独立生成（POST /generations 带 chatId）写进对话：一条 user 消息（提示词）和一条
// assistant 消息（content.media 指向该任务），重新打开对话后这一轮还在。内联卡片自己轮询 /generations/{id}，
// 所以成功、失败、取消都不需要再改这条消息。同一个任务只追加一次；尽力而为，失败不影响生成本身。
func (s *Server) appendGenerationTurn(ctx context.Context, chatID, uid, genID string) {
	ctx = context.WithoutCancel(ctx)
	var prompt, model string
	if s.DB.QueryRow(ctx, `SELECT prompt, model_slug FROM generations WHERE id=$1 AND user_id=$2`, genID, uid).Scan(&prompt, &model) != nil {
		return
	}
	var kind string
	_ = s.DB.QueryRow(ctx, `SELECT kind FROM generations WHERE id=$1`, genID).Scan(&kind)
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback(ctx)
	var title string
	var leaf *string
	// 锁住对话行，串行化同一对话的追加，也让“已追加”检查可靠
	if tx.QueryRow(ctx, `SELECT title, (SELECT m.id::text FROM messages m WHERE m.id=c.current_leaf_id AND m.chat_id=c.id) FROM chats c WHERE id=$1 AND user_id=$2 FOR UPDATE`, chatID, uid).Scan(&title, &leaf) != nil {
		return
	}
	ref, _ := json.Marshal([]mediaMsgRef{{GenerationID: genID, Kind: kind}})
	var exists bool
	_ = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE chat_id=$1 AND content->'media' @> $2::jsonb)`,
		chatID, `[{"generationId":"`+genID+`"}]`).Scan(&exists)
	if exists {
		return
	}
	ub, _ := json.Marshal(map[string]any{"text": prompt})
	var userID, asstID string
	if tx.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,created_at) VALUES ($1,$2::uuid,'user',$3,clock_timestamp()) RETURNING id::text`,
		chatID, leaf, ub).Scan(&userID) != nil {
		return
	}
	ab, _ := json.Marshal(map[string]any{"text": "", "media": json.RawMessage(ref)})
	if tx.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,model_slug,status,created_at) VALUES ($1,$2,'assistant',$3,$4,'done',clock_timestamp()) RETURNING id::text`,
		chatID, userID, ab, model).Scan(&asstID) != nil {
		return
	}
	if title == "" {
		title = truncate(prompt, 30)
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET current_leaf_id=$2, title=$3, updated_at=now() WHERE id=$1`, chatID, asstID, title); err != nil {
		return
	}
	_ = tx.Commit(ctx)
}
