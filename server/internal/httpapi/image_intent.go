package httpapi

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
)

// 对话中自动生图：generate_image 工具默认对普通聊天 / 项目线程注册（不需要用户手动开启生图），
// 系统提示里给出“何时调用”的指引；用户本轮明确要图时（wantsImage 规则命中）再追加一句更强的提示。
// 不由服务端绕过模型直接生成：提示词需要模型根据对话整理。用户偏好 autoImageGen 关闭后，恢复为只有请求 tools 含 generate_image 才注册。

const imageIntentGuide = "你可以调用 generate_image 为用户生成图片（使用用户已选好的生图模型）。当用户明确想要生成、画、做一张图片、海报、头像、插画、logo、壁纸等时，直接调用 generate_image，参数 prompt 要根据对话意图写清主体、风格、构图、光线等细节。如果用户只是讨论图片、让你看图或读图、写绘图提示词文案、或写绘图代码，不要调用。工具返回额度用完、套餐档位不够等提示时，如实告诉用户原因，不要重试。"

const imageStrongGuide = "用户本轮明确要求生成图片，请直接调用 generate_image。"

var (
	// 不是图片的“图”：图表、地图、流程图等；先抹掉再匹配
	nonImageFigRe = regexp.MustCompile(`图(表|书|谱|层|形|标|例|集|论|解|库|床|示)|(流程|思维导|架构|结构|时序|拓扑|柱状|折线|饼|甘特|统计|数据|关系|类|地|网络|ER|er|UML|uml)图`)

	imageNounRe = regexp.MustCompile(`(?i)图片|插画|海报|头像|logo|壁纸|照片|图像|image|picture|photo|illustration`)

	wantsImageRes = []*regexp.Regexp{
		regexp.MustCompile(`(想要|需要|想来|来|要)(一|1|几|两|三)?(张|幅|个)[^，。,.!！?？\n]{0,8}?(图片|插画|海报|头像|logo|Logo|LOGO|壁纸|照片|图像)`),
		regexp.MustCompile(`画(一|1|几|两|三)?(张|个|幅|副|只|条)|画幅|(帮我|给我|替我|为我|帮忙|麻烦)画`),
		regexp.MustCompile(`(生成|制作|绘制|创作|设计|做|出|产出|画)(一|1|几|两|三|多)?(张|幅|个|副|份)?[^，。,.!！?？\n]{0,8}?(图片|插画|海报|头像|logo|Logo|LOGO|壁纸|封面图|表情包|图像|照片)`),
		regexp.MustCompile(`(生成|制作|做|出)(一|1|几|两|三)?(张|幅|个)图|做个图|出个图`),
		regexp.MustCompile(`(?i)\b(generate|create|make|draw|paint|produce|render|design|sketch)\s+(me\s+)?(an?\s+|the\s+|some\s+|\d+\s+)?([a-z-]+\s+){0,3}(image|images|picture|pictures|photo|photos|illustration|poster|logo|avatar|wallpaper|artwork|drawing|icon)s?\b`),
		regexp.MustCompile(`(?i)\bdraw me\b|\b(can|could|would|will) you (please )?(draw|paint)\b|\ban? (illustration|image|picture|drawing) of\b`),
	}

	// 说明性 / 技术性问题：问怎么画、怎么生成图片的代码，或要的是提示词文案
	imageHowToRe = regexp.MustCompile(`怎么|如何|怎样|怎麼|代码|脚本|程序|函数|编程|教程|原理|算法|提示词|(?i:python|javascript|typescript|matplotlib|canvas|\bsvg\b|\bcss\b|\bapi\b|\bjs\b|\bprompts?\b|\bcode\b|\bscript\b|\bfunction\b|\bprogram\b|tutorial|how (do|to|can|should|would)\b)`)
)

// wantsImage 判断一条用户消息是否明确要求生成图片（纯规则，可测试）。说明性问题（怎么画、生成图片的代码、提示词文案）不命中。
func wantsImage(text string) bool {
	t := strings.TrimSpace(inlineCodeRe.ReplaceAllString(codeFenceRe.ReplaceAllString(text, " "), " "))
	if t == "" {
		return false
	}
	if r := []rune(t); len(r) > 1500 { // 多半是粘贴的长文：只看开头
		t = string(r[:300])
	}
	if imageHowToRe.MatchString(t) {
		return false
	}
	if nonImageFigRe.MatchString(t) && !imageNounRe.MatchString(t) { // 要的是流程图 / 图表之类，不是图片
		return false
	}
	t = nonImageFigRe.ReplaceAllString(t, " ")
	for _, re := range wantsImageRes {
		if re.MatchString(t) {
			return true
		}
	}
	return false
}

// mediaOpts 是 registerMediaTools 的参数。
type mediaOpts struct {
	Skip        bool       // 临时对话、Code 会话、研究模式、后台任务：不注册任何媒体工具
	AutoImage   bool       // 偏好 autoImageGen（默认 true）
	ManualImage bool       // 请求的 tools 里含 generate_image（用户手动开启了生图）
	ImageModel  string     // 请求里的 imageModel（用户在生图选项里明确选过的模型）
	ImageParams *genParams // 用户在折叠参数里手动指定的生图偏好（可选，对话模型可覆盖传导）
	ManualVideo bool       // 请求的 tools 里含 generate_video（用户手动开启了生视频）
	VideoModel  string     // 请求里的 videoModel（用户在生视频选项里明确选过的模型）
	VideoParams *genParams // 用户在折叠参数里手动指定的视频偏好（可选）
	UserText    string     // 本轮用户消息，用于 wantsImage
}

// userAutoImage 读取偏好 autoImageGen，缺省为 true。
func (s *Server) userAutoImage(ctx context.Context, uid string) bool {
	var v *string
	_ = s.DB.QueryRow(ctx, `SELECT preferences->>'autoImageGen' FROM users WHERE id=$1`, uid).Scan(&v)
	return v == nil || *v != "false"
}

// pickImageModel：生图模型选择顺序——请求里明确选的 imageModel（只要它是启用的生图模型，是否被档位 / 套餐锁定留给生成时报友好提示）
// → 用户默认 image 模型 → 套餐默认 → 平台默认 → 第一个可用（见 resolveDefaultModel）。返回空表示没有可用的生图模型。
func (s *Server) pickImageModel(ctx context.Context, uid, requested string) string {
	if requested = strings.TrimSpace(requested); requested != "" {
		if mi, err := s.loadModel(ctx, requested); err == nil && slices.Contains(mi.Caps, kindCapability(mediaKindImage)) {
			var up string
			_ = s.DB.QueryRow(ctx, `SELECT upstream_name FROM models WHERE slug=$1`, requested).Scan(&up)
			if mi.effectiveMedia(mediaKindImage, up) != nil {
				return requested
			}
		}
	}
	return s.resolveDefaultModel(ctx, uid, mediaKindImage)
}

// hintErr 是附带模型指引的错误：Error() 只有给用户看的原因，hint 只发给模型。
type hintErr struct{ msg, hint string }

func (e hintErr) Error() string { return e.msg }

// modelErrText 是发给模型的报错：用户看到的原因，加上（如果有）给模型的指引。
func modelErrText(err error) string {
	var h hintErr
	if errors.As(err, &h) {
		return safeErrText(err) + h.hint
	}
	return safeErrText(err)
}

// friendlyImageErr 转换创建任务时的失败：额度 / 档位 / 套餐类附带指引，让模型如实转告用户。
func friendlyImageErr(e *genErr) error {
	msg := e.message()
	code, _ := e.Body["code"].(string)
	switch code {
	case "plan.image_quota", "model.not_in_plan", "model.not_allowed", "plan.feature_disabled", "plan.limit_reached", "billing.insufficient", "billing.limit":
		return hintErr{msg, "（无法生成图片）请如实告诉用户原因，不要重试，也不要声称已生成。"}
	}
	return errors.New(msg)
}
