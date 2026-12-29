package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 对话里的图片 / 视频生成工具：generate_image（同步等待）与 generate_video（异步，立即返回）。

// 可在测试里调小。
var (
	toolImageWait   = 150 * time.Second
	toolPollEvery   = 300 * time.Millisecond
	mediaToolsGuide = "你可以用 generate_image 生成图片、用 generate_video 生成视频（视频在后台生成，立即返回）。用户明确要画图或做视频时才调用；提示词要具体完整（主体、风格、构图、光线）。图片生成成功后会直接展示给用户，不要在回复里重复链接，用一两句话说明即可。"
)

// mediaMsgRef 是持久化在消息 content.media 里的引用，前端据此内联渲染并向 /generations/{id} 取详情。
type mediaMsgRef struct {
	GenerationID string `json:"generationId"`
	Kind         string `json:"kind"`
}

// noteMedia 记录本轮对话产生的媒体，并发出 SSE media 事件（status 为 running / succeeded / failed / canceled）。
func (env *toolEnv) noteMedia(id, kind, status string) {
	known := false
	for _, m := range env.media {
		if m.GenerationID == id {
			known = true
		}
	}
	if !known {
		env.media = append(env.media, mediaMsgRef{id, kind})
	}
	if env.emit != nil {
		env.emit("media", map[string]string{"generationId": id, "kind": kind, "status": status})
	}
}

// mediaToolReady：套餐允许，且用户有可用的默认模型（并且该模型有可用的媒体配置）。
func (s *Server) mediaToolReady(ctx context.Context, gate effPlan, uid, kind, preferred string) bool {
	if !gate.feature(kindFeature(kind)) {
		return false
	}
	var has bool // 先用一次廉价查询排除“根本没配置过这类模型”的常见情况，避免每条消息都走默认模型解析
	if s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM models WHERE enabled AND $1 = ANY(capabilities))`, kindCapability(kind)).Scan(&has) != nil || !has {
		return false
	}
	slug := s.resolveDefaultModel(ctx, uid, kind)
	if kind == mediaKindImage {
		slug = s.pickImageModel(ctx, uid, preferred)
	}
	if slug == "" {
		return false
	}
	mi, err := s.loadModel(ctx, slug)
	if err != nil {
		return false
	}
	var up string
	_ = s.DB.QueryRow(ctx, `SELECT upstream_name FROM models WHERE slug=$1`, slug).Scan(&up)
	return mi.effectiveMedia(kind, up) != nil
}

// registerMediaTools 注册图片 / 视频工具；opts.Skip（临时对话、Code 会话、研究模式、后台任务）时不注册。返回追加到系统提示的说明。
// 图片工具默认注册（偏好 autoImageGen 默认开）；偏好关闭时只有请求 tools 含 generate_image 才注册。
func (s *Server) registerMediaTools(ctx context.Context, registry map[string]serverTool, env *toolEnv, gate effPlan, opts mediaOpts) []string {
	if opts.Skip {
		return nil
	}
	var out []string
	if (opts.AutoImage || opts.ManualImage) && s.mediaToolReady(ctx, gate, env.userID, mediaKindImage, opts.ImageModel) {
		env.imageModel = s.pickImageModel(ctx, env.userID, opts.ImageModel)
		env.imageParams = opts.ImageParams
		registry["generate_image"] = s.imageToolFor(ctx, env.imageModel)
		out = append(out, mediaToolsGuide, imageIntentGuide)
		if opts.ManualImage {
			guide := "用户本轮已主动开启「生图」模式：请务必调用 generate_image 工具生成图片。结合对话上下文、用户通过附件上传的图片（会自动作为参考图）与描述优化提示词，并由你自主选择或传导合适的比例、尺寸、质量与张数。"
			if p := opts.ImageParams; p != nil {
				var hints []string
				if p.AspectRatio != "" {
					hints = append(hints, "比例="+p.AspectRatio)
				}
				if p.Size != "" {
					hints = append(hints, "尺寸="+p.Size)
				}
				if p.Quality != "" {
					hints = append(hints, "质量="+p.Quality)
				}
				if p.N > 1 {
					hints = append(hints, fmt.Sprintf("张数=%d", p.N))
				}
				if len(hints) > 0 {
					guide += "用户同时在参数里指定了偏好（" + strings.Join(hints, "，") + "），除非用户文字明确要求更改，请优先遵循。"
				}
			}
			out = append(out, guide)
		} else if wantsImage(opts.UserText) {
			out = append(out, imageStrongGuide)
		}
	}
	if s.mediaToolReady(ctx, gate, env.userID, mediaKindVideo, opts.VideoModel) {
		env.videoModel = strings.TrimSpace(opts.VideoModel)
		env.videoParams = opts.VideoParams
		registry["generate_video"] = generateVideoTool
		if opts.ManualVideo {
			guide := "用户已开启视频生成模式，请直接根据用户的文字（及附带图片）调用 generate_video 工具生成视频，不要反问。"
			if p := opts.VideoParams; p != nil {
				var hints []string
				if p.AspectRatio != "" {
					hints = append(hints, "比例="+p.AspectRatio)
				}
				if p.Resolution != "" {
					hints = append(hints, "分辨率="+p.Resolution)
				}
				if p.Duration > 0 {
					hints = append(hints, fmt.Sprintf("时长=%d秒", p.Duration))
				}
				if len(hints) > 0 {
					guide += "用户指定了偏好（" + strings.Join(hints, "，") + "），请优先遵循。"
				}
			}
			out = append(out, guide)
		} else if len(out) == 0 {
			out = append(out, mediaToolsGuide)
		}
	}
	return out
}

// imageCfgOf 取某个生图模型的媒体配置（模型不存在或没有配置返回 nil）。
func (s *Server) imageCfgOf(ctx context.Context, slug string) *mediaCfg {
	if slug == "" {
		return nil
	}
	mi, err := s.loadModel(ctx, slug)
	if err != nil {
		return nil
	}
	var up string
	_ = s.DB.QueryRow(ctx, `SELECT upstream_name FROM models WHERE slug=$1`, slug).Scan(&up)
	return mi.effectiveMedia(mediaKindImage, up)
}

// imageToolFor 复制 generate_image，并把所选模型支持的比例 / 尺寸 / 质量 / 张数写进参数说明，让模型能按用户的话挑选参数。
func (s *Server) imageToolFor(ctx context.Context, slug string) serverTool {
	t := generateImageTool
	cfg := s.imageCfgOf(ctx, slug)
	if cfg == nil {
		return t
	}
	props := map[string]any{}
	for k, v := range generateImageTool.def.Parameters.(map[string]any)["properties"].(map[string]any) {
		props[k] = v
	}
	opt := func(key, base string, vals []string) {
		if len(vals) > 0 {
			props[key] = map[string]any{"type": "string", "description": base + "；只能取：" + strings.Join(vals, "、") + "。用户没有明确要求时不要填"}
		}
	}
	opt("aspectRatio", "宽高比（用户说竖版 / 横版 / 方形 / 16:9 等时填）", cfg.AspectRatios)
	opt("size", "尺寸", cfg.Sizes)
	opt("quality", "质量", cfg.Qualities)
	if len(cfg.Qualities) == 0 {
		delete(props, "quality")
	}
	if cfg.MaxImages > 1 {
		props["n"] = map[string]any{"type": "integer", "description": fmt.Sprintf("张数，1 到 %d，默认 1；用户说“来四张”等时填", cfg.MaxImages)}
	} else {
		delete(props, "n")
	}
	if !cfg.SupportsRefImages {
		delete(props, "referenceFileIds")
	}
	t.def.Parameters = objSchema(props, "prompt")
	return t
}

// sanitizeImageParams：模型传来的参数按模型配置过滤，不在可选范围内的丢掉（用模型默认），张数夹取，避免一个多余参数让整次生成失败。
func sanitizeImageParams(cfg *mediaCfg, p genParams) genParams {
	if cfg == nil {
		return p
	}
	if len(cfg.Sizes) > 0 && !slices.Contains(cfg.Sizes, p.Size) {
		p.Size = ""
	}
	if p.AspectRatio != "" && (!ratioRe.MatchString(p.AspectRatio) || (len(cfg.AspectRatios) > 0 && !slices.Contains(cfg.AspectRatios, p.AspectRatio))) {
		p.AspectRatio = ""
	}
	if !slices.Contains(cfg.Qualities, p.Quality) {
		p.Quality = ""
	}
	if cfg.MaxImages > 0 {
		p.N = min(p.N, cfg.MaxImages)
	}
	return p
}

func refIDsOf(v []string) []string {
	out := []string{}
	for _, x := range v {
		if x = strings.TrimSpace(x); x != "" {
			out = append(out, x)
		}
	}
	return out
}

var generateImageTool = serverTool{
	def: gateway.ToolDef{
		Name:        "generate_image",
		Description: "根据文字描述生成图片（使用用户的默认图片模型）。用户本条消息附带的图片会自动作为参考图（改图、换风格、以图生图）；只有用户明确说不要参考上传的图时才把 use_attachments 设为 false。生成成功后图片会直接展示给用户。",
		Parameters: objSchema(map[string]any{
			"prompt":             map[string]any{"type": "string", "description": "图片描述，越具体越好；有参考图时写清要保留什么、改什么"},
			"n":                  map[string]any{"type": "integer", "description": "张数，默认 1"},
			"size":               map[string]any{"type": "string", "description": "尺寸，如 1024x1024（可选）"},
			"aspectRatio":        map[string]any{"type": "string", "description": "宽高比，如 16:9（可选）"},
			"quality":            map[string]any{"type": "string", "description": "质量（可选）"},
			"use_attachments":    map[string]any{"type": "boolean", "description": "是否把用户本条消息附带的图片作为参考图，默认 true"},
			"reference_file_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "额外的参考图文件 id（可选，用户之前上传的图片）"},
			"referenceFileIds":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "同 reference_file_ids（旧写法）"},
		}, "prompt"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct {
			Prompt           string   `json:"prompt"`
			N                int      `json:"n"`
			Size             string   `json:"size"`
			AspectRatio      string   `json:"aspectRatio"`
			Quality          string   `json:"quality"`
			ReferenceFileIDs []string `json:"referenceFileIds"`
			RefIDs           []string `json:"reference_file_ids"`
			UseAttachments   *bool    `json:"use_attachments"`
		}
		if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Prompt) == "" {
			return "", errors.New("缺少 prompt")
		}
		s := env.s
		gp := genParams{N: a.N, Size: a.Size, AspectRatio: a.AspectRatio, Quality: a.Quality}
		if env.imageParams != nil {
			if gp.N <= 0 && env.imageParams.N > 0 {
				gp.N = env.imageParams.N
			}
			if gp.AspectRatio == "" && gp.Size == "" && env.imageParams.AspectRatio != "" {
				gp.AspectRatio = env.imageParams.AspectRatio
			}
			if gp.Size == "" && gp.AspectRatio == "" && env.imageParams.Size != "" {
				gp.Size = env.imageParams.Size
			}
			if gp.Quality == "" && env.imageParams.Quality != "" {
				gp.Quality = env.imageParams.Quality
			}
		}
		gp = sanitizeImageParams(s.imageCfgOf(ctx, env.imageModel), gp)
		refs, note := s.imageToolRefs(ctx, env, append(refIDsOf(a.RefIDs), refIDsOf(a.ReferenceFileIDs)...), a.UseAttachments == nil || *a.UseAttachments)
		id, e := s.createGeneration(ctx, env.userID, env.orgID, genIn{Kind: mediaKindImage, Prompt: a.Prompt,
			Params: gp, ReferenceFileIDs: refs,
			ChatID: &env.chatID, ProjectID: env.projectID, Model: env.imageModel}, true)
		if e != nil {
			return "", friendlyImageErr(e)
		}
		s.auditRaw(ctx, env.userID, env.orgID, "generation.create", id, map[string]any{"kind": mediaKindImage, "via": "tool"})
		env.noteMedia(id, mediaKindImage, "running")
		g, err := s.waitGeneration(ctx, id, toolImageWait)
		if err != nil { // 用户停止了回复：同时取消生成
			s.cancelByID(id, env.userID)
			return "", errors.New("已取消")
		}
		switch g.Status {
		case "succeeded":
			env.noteMedia(id, mediaKindImage, "succeeded")
			outs := []map[string]any{}
			for _, o := range s.loadOutputs(ctx, []string{id})[id] {
				outs = append(outs, map[string]any{"idx": o.Idx, "url": outputURL(id, o.Idx)})
			}
			return toolJSON(withRefNote(map[string]any{"generationId": id, "status": "succeeded", "outputs": outs, "referenceImages": len(refs), "note": "图片已展示给用户，不要在回复里重复链接"}, note)), nil
		case "failed", "canceled":
			env.noteMedia(id, mediaKindImage, g.Status)
			if note != "" {
				return "", fmt.Errorf("图片生成失败：%s（%s）", firstNonEmpty(g.Error, "已取消"), note)
			}
			return "", fmt.Errorf("图片生成失败：%s", firstNonEmpty(g.Error, "已取消"))
		}
		return toolJSON(withRefNote(map[string]any{"generationId": id, "status": "running", "referenceImages": len(refs), "note": "生成耗时较长，仍在后台进行；完成后用户可在图库查看，也会出现在本对话中"}, note)), nil
	},
}

func withRefNote(m map[string]any, note string) map[string]any {
	if note != "" {
		m["refNote"] = note
	}
	return m
}

// imageToolRefs 决定生图工具实际使用的参考图：显式给出的 id + （默认）本轮用户消息附带的图片，去重；
// 按所用模型的能力取舍：不支持参考图时全部丢弃、改为纯文字生成，超过上限时只取前几张，并返回给模型看的说明（需要如实转告用户）。
func (s *Server) imageToolRefs(ctx context.Context, env *toolEnv, explicit []string, useAttach bool) ([]string, string) {
	var ids []string
	add := func(v string) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && !slices.Contains(ids, v) {
			ids = append(ids, v)
		}
	}
	for _, v := range explicit {
		add(v)
	}
	if useAttach {
		for _, v := range env.attachImages {
			add(v)
		}
	}
	if len(ids) == 0 {
		return []string{}, ""
	}
	slug := env.imageModel
	if slug == "" {
		slug = s.resolveDefaultModel(ctx, env.userID, mediaKindImage)
	}
	cfg := s.imageCfgOf(ctx, slug)
	if cfg == nil {
		return ids, ""
	}
	if !cfg.SupportsRefImages {
		note := fmt.Sprintf("当前图片模型 %s 不支持参考图，已改为只按文字描述生成（没有使用用户上传的 %d 张图）。", slug, len(ids))
		if alt := s.refCapableImageModels(ctx, env.userID, slug); len(alt) > 0 {
			note += "需要按参考图生成可以换用：" + strings.Join(alt, "、") + "。"
		}
		return []string{}, note + "请如实告诉用户。"
	}
	if lim := cfg.MaxRefImages; lim > 0 && len(ids) > lim {
		return ids[:lim], fmt.Sprintf("图片模型 %s 最多支持 %d 张参考图，只使用了前 %d 张。", slug, lim, lim)
	}
	return ids, ""
}

// refCapableImageModels 列出用户可用、支持参考图的其它生图模型（显示名，最多 3 个）。
func (s *Server) refCapableImageModels(ctx context.Context, uid, except string) []string {
	rows, err := s.DB.Query(ctx, `SELECT m.slug, m.display_name FROM models m WHERE m.enabled AND $1 = ANY(m.capabilities) AND m.slug<>$2 ORDER BY m.created_at, m.slug`, kindCapability(mediaKindImage), except)
	if err != nil {
		return nil
	}
	type mm struct{ slug, name string }
	var all []mm
	for rows.Next() {
		var x mm
		if rows.Scan(&x.slug, &x.name) == nil {
			all = append(all, x)
		}
	}
	rows.Close()
	var out []string
	for _, x := range all {
		if len(out) >= 3 {
			break
		}
		if c := s.imageCfgOf(ctx, x.slug); c != nil && c.SupportsRefImages && s.modelUsable(ctx, x.slug, mediaKindImage, uid, ctxOrgID(ctx)) {
			out = append(out, cmpOr(x.name, x.slug))
		}
	}
	return out
}

// messageImageIDs 取一条用户消息附带的、属于本人的图片文件 id（按附件顺序）。
func (s *Server) messageImageIDs(ctx context.Context, msgID, uid string) []string {
	if msgID == "" {
		return nil
	}
	rows, err := s.DB.Query(ctx,
		`SELECT f.id::text FROM messages m, jsonb_array_elements(COALESCE(m.content->'files','[]'::jsonb)) WITH ORDINALITY a(v, i)
		 JOIN files f ON f.id::text = a.v->>'id' WHERE m.id=$1 AND f.owner_id=$2 AND f.mime LIKE 'image/%' ORDER BY a.i`, msgID, uid)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out = append(out, id)
		}
	}
	return out
}

var generateVideoTool = serverTool{
	def: gateway.ToolDef{
		Name:        "generate_video",
		Description: "根据文字描述生成视频（使用用户的默认视频模型）。视频在后台生成，立即返回任务 id，完成后出现在图库和本对话中。可以附上用户已上传的图片文件 id 作为首帧参考。",
		Parameters: objSchema(map[string]any{
			"prompt":           map[string]any{"type": "string", "description": "视频内容描述（画面、运镜、风格）"},
			"duration":         map[string]any{"type": "integer", "description": "时长（秒，可选）"},
			"aspectRatio":      map[string]any{"type": "string", "description": "宽高比，如 16:9（可选）"},
			"resolution":       map[string]any{"type": "string", "description": "分辨率，如 720p（可选）"},
			"referenceFileIds": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "参考图的文件 id（可选）"},
		}, "prompt"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct {
			Prompt           string   `json:"prompt"`
			Duration         int      `json:"duration"`
			AspectRatio      string   `json:"aspectRatio"`
			Resolution       string   `json:"resolution"`
			ReferenceFileIDs []string `json:"referenceFileIds"`
		}
		if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Prompt) == "" {
			return "", errors.New("缺少 prompt")
		}
		s := env.s
		dur := a.Duration
		ratio := a.AspectRatio
		res := a.Resolution
		if p := env.videoParams; p != nil {
			if dur == 0 && p.Duration > 0 {
				dur = p.Duration
			}
			if ratio == "" && p.AspectRatio != "" {
				ratio = p.AspectRatio
			}
			if res == "" && p.Resolution != "" {
				res = p.Resolution
			}
		}
		refs := refIDsOf(a.ReferenceFileIDs)
		if len(refs) == 0 && len(env.attachImages) > 0 {
			refs = env.attachImages
		}
		id, e := s.createGeneration(ctx, env.userID, env.orgID, genIn{Kind: mediaKindVideo, Model: env.videoModel, Prompt: a.Prompt,
			Params: genParams{Duration: dur, AspectRatio: ratio, Resolution: res}, ReferenceFileIDs: refs,
			ChatID: &env.chatID, ProjectID: env.projectID}, true)
		if e != nil {
			return "", errors.New(e.message())
		}
		s.auditRaw(ctx, env.userID, env.orgID, "generation.create", id, map[string]any{"kind": mediaKindVideo, "via": "tool"})
		env.noteMedia(id, mediaKindVideo, "running")
		return toolJSON(map[string]any{"generationId": id, "status": "running", "note": "视频在后台生成，完成后会出现在图库和本对话中；不要等待，也不要编造结果"}), nil
	},
}

func firstNonEmpty(vs ...string) string {
	for _, v := range vs {
		if v != "" {
			return v
		}
	}
	return ""
}

// waitGeneration 轮询任务直到结束、超时（返回当前状态）或 ctx 取消（返回错误）。
func (s *Server) waitGeneration(ctx context.Context, id string, max time.Duration) (*genRow, error) {
	deadline := time.Now().Add(max)
	for {
		g, err := scanGen(s.DB.QueryRow(context.WithoutCancel(ctx), `SELECT `+genCols+` FROM generations g WHERE g.id=$1`, id))
		if err != nil {
			return nil, err
		}
		if g.Status != "queued" && g.Status != "running" || time.Now().After(deadline) {
			return g, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(toolPollEvery):
		}
	}
}

// cancelByID 取消本人的任务（不写审计）。
func (s *Server) cancelByID(id, uid string) {
	var task, ch *string
	var adapter, upstream string
	err := s.DB.QueryRow(context.Background(),
		`UPDATE generations SET status='canceled', finished_at=now(), error='' WHERE id=$1 AND user_id=$2 AND `+activeStatusSQL()+`
		 RETURNING upstream_task_id, channel_id::text, adapter, upstream_name`, id, uid).Scan(&task, &ch, &adapter, &upstream)
	if err != nil {
		return
	}
	if cf, ok := s.genCancels.Load(id); ok {
		cf.(context.CancelFunc)()
	}
	if task != nil && ch != nil {
		s.cancelUpstream(adapter, routeCand{ChannelID: *ch, Upstream: upstream}, *task)
	}
}

// auditRaw 写审计日志（没有 HTTP 请求时使用，例如对话工具）。
func (s *Server) auditRaw(ctx context.Context, actor, orgID, action, targetID string, detail any) {
	d, _ := json.Marshal(detail)
	_, _ = s.DB.Exec(context.WithoutCancel(ctx),
		`INSERT INTO audit_logs (actor_id,action,target_type,target_id,detail,ip,org_id) VALUES ($1,$2,'generation',$3,$4,'',$5)`,
		actor, action, nullIfEmpty(targetID), d, nullIfEmpty(orgID))
}
