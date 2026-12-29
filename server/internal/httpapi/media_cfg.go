package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// 图片 / 视频模型的媒体配置（models.media）。适配器决定怎样调用上游，其余字段限定用户可选的参数范围。

const (
	adapterOpenAIImages  = "openai_images"
	adapterChatModal     = "chat_modalities"
	adapterGeminiNative  = "gemini_native"
	adapterArkTasks      = "ark_tasks"
	adapterOpenAIVideos  = "openai_videos"
	adapterGeminiVeo     = "gemini_veo"
	adapterKlingVideos   = "kling_videos"
	adapterRunwayVideos  = "runway_videos"
	mediaKindImage       = "image"
	mediaKindVideo       = "video"
	maxGenerationPrompt  = 4000
	defaultMaxRefImages  = 4
	maxRefImagesHardCap  = 16
	maxMediaOutputsPerOp = 10
)

var (
	imageAdapters = []string{adapterOpenAIImages, adapterChatModal, adapterGeminiNative}
	videoAdapters = []string{adapterArkTasks, adapterOpenAIVideos, adapterGeminiVeo, adapterKlingVideos, adapterRunwayVideos}

	sizeRe       = regexp.MustCompile(`^(auto|\d{2,5}x\d{2,5})$`)
	ratioRe      = regexp.MustCompile(`^\d{1,2}:\d{1,2}$`)
	resolutionRe = regexp.MustCompile(`(?i)^(\d{3,4}p|[1-8]k)$`)
)

// mediaCfg 是 models.media 的形状。
type mediaCfg struct {
	Adapter           string         `json:"adapter"`
	Sizes             []string       `json:"sizes"`
	AspectRatios      []string       `json:"aspectRatios"`
	MaxImages         int            `json:"maxImages"`
	Qualities         []string       `json:"qualities"`
	Durations         []int          `json:"durations"`
	Resolutions       []string       `json:"resolutions"`
	SupportsRefImages bool           `json:"supportsRefImages"`
	MaxRefImages      int            `json:"maxRefImages"`
	SupportsAudio     bool           `json:"supportsAudio"`
	UnitPrice         float64        `json:"unitPrice"` // 币种单位 / 张（图片）或 币种单位 / 秒（视频）
	ImageTier         string         `json:"imageTier,omitempty"` // 图片额度档：basic | advanced；空 = 按模型名推断
	Extra             map[string]any `json:"extra"`
}

func (c *mediaCfg) kind() string {
	if slices.Contains(videoAdapters, c.Adapter) {
		return mediaKindVideo
	}
	return mediaKindImage
}

func (c *mediaCfg) extraString(key string) string {
	s, _ := c.Extra[key].(string)
	return s
}

// validate 校验并规范化：去重、补默认值、nil 切片换成空切片。
func (c *mediaCfg) validate() error {
	if !slices.Contains(imageAdapters, c.Adapter) && !slices.Contains(videoAdapters, c.Adapter) {
		return errors.New("media.adapter 只能是 openai_images、chat_modalities、gemini_native、ark_tasks、openai_videos、gemini_veo、kling_videos 或 runway_videos")
	}
	uniq := func(in []string, name string, re *regexp.Regexp, max int) ([]string, error) {
		out := []string{}
		for _, v := range in {
			v = strings.TrimSpace(v)
			if re != nil && !re.MatchString(v) {
				return nil, fmt.Errorf("media.%s 里的 %q 格式不正确", name, v)
			}
			if v == "" || len([]rune(v)) > 32 {
				return nil, fmt.Errorf("media.%s 里有空值或过长的值", name)
			}
			if !slices.Contains(out, v) {
				out = append(out, v)
			}
		}
		if len(out) > max {
			return nil, fmt.Errorf("media.%s 最多 %d 项", name, max)
		}
		return out, nil
	}
	var err error
	if c.Sizes, err = uniq(c.Sizes, "sizes", sizeRe, 30); err != nil {
		return err
	}
	if c.AspectRatios, err = uniq(c.AspectRatios, "aspectRatios", ratioRe, 20); err != nil {
		return err
	}
	if c.Qualities, err = uniq(c.Qualities, "qualities", nil, 10); err != nil {
		return err
	}
	if c.Resolutions, err = uniq(c.Resolutions, "resolutions", resolutionRe, 10); err != nil {
		return err
	}
	for i, r := range c.Resolutions {
		c.Resolutions[i] = strings.ToLower(r)
	}
	durs := []int{}
	for _, d := range c.Durations {
		if d < 1 || d > 600 {
			return errors.New("media.durations 的每一项需在 1 到 600 秒之间")
		}
		if !slices.Contains(durs, d) {
			durs = append(durs, d)
		}
	}
	if len(durs) > 20 {
		return errors.New("media.durations 最多 20 项")
	}
	c.Durations = durs
	if c.MaxImages == 0 {
		c.MaxImages = 1
	}
	if c.MaxImages < 1 || c.MaxImages > maxMediaOutputsPerOp {
		return fmt.Errorf("media.maxImages 需在 1 到 %d 之间", maxMediaOutputsPerOp)
	}
	if c.MaxRefImages < 0 || c.MaxRefImages > maxRefImagesHardCap {
		return fmt.Errorf("media.maxRefImages 需在 0 到 %d 之间", maxRefImagesHardCap)
	}
	if c.SupportsRefImages && c.MaxRefImages == 0 {
		c.MaxRefImages = defaultMaxRefImages
	}
	if !c.SupportsRefImages {
		c.MaxRefImages = 0
	}
	if c.ImageTier != "" && c.ImageTier != "basic" && c.ImageTier != "advanced" {
		return errors.New("media.imageTier 只能是 basic 或 advanced")
	}
	if math.IsNaN(c.UnitPrice) || c.UnitPrice < 0 || c.UnitPrice > 1e9 {
		return errors.New("media.unitPrice 需在 0 到 1000000000 之间")
	}
	if c.Extra == nil {
		c.Extra = map[string]any{}
	}
	if b, _ := json.Marshal(c.Extra); len(b) > 4096 {
		return errors.New("media.extra 不超过 4KB")
	}
	return nil
}

// publicJSON 是给 GET /models?kind= 的形状：不含适配器与 extra 这类内部字段。
func (c *mediaCfg) publicJSON() map[string]any {
	return map[string]any{
		"sizes": nonNil(c.Sizes), "aspectRatios": nonNil(c.AspectRatios), "maxImages": c.MaxImages, "qualities": nonNil(c.Qualities),
		"durations": nonNilInts(c.Durations), "resolutions": nonNil(c.Resolutions), "supportsRefImages": c.SupportsRefImages,
		"maxRefImages": c.MaxRefImages, "supportsAudio": c.SupportsAudio, "unitPrice": c.UnitPrice, "kind": c.kind(),
	}
}

func nonNilInts(s []int) []int {
	if s == nil {
		return []int{}
	}
	return s
}

func parseMediaCfg(raw []byte) *mediaCfg {
	if len(raw) == 0 {
		return nil
	}
	var c mediaCfg
	if json.Unmarshal(raw, &c) != nil || c.Adapter == "" {
		return nil
	}
	if c.MaxImages < 1 {
		c.MaxImages = 1
	}
	return &c
}

// effectiveMedia：模型自己配置了 media 就用它，否则按上游名 / 对外名从内置规则推断（推断不出来返回 nil）。
func (m *modelInfo) effectiveMedia(kind string, upstream ...string) *mediaCfg {
	if c := parseMediaCfg(m.MediaRaw); c != nil && c.kind() == kind {
		return c
	}
	for _, n := range append([]string{m.Slug}, upstream...) {
		if n == "" {
			continue
		}
		if c := inferMedia(kind, n, true); c != nil {
			return c
		}
	}
	// 管理员明确标记了生图/生视频能力、但名字认不出的模型：用该类型的通用默认值，而不是从列表里悄悄消失
	if slices.Contains(m.Caps, kind+"_gen") {
		return inferMedia(kind, m.Slug, false)
	}
	return nil
}

// ---------- 内置规则：按模型名给出合理的默认媒体配置 ----------

type mediaRule struct {
	re  *regexp.Regexp
	cfg mediaCfg
}

func mr(pattern string, c mediaCfg) mediaRule {
	return mediaRule{regexp.MustCompile(`(?i)` + pattern), c}
}

var (
	imageRules = []mediaRule{
		mr(`^dall-e-3`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1792x1024", "1024x1792"}, AspectRatios: []string{"1:1", "16:9", "9:16"},
			MaxImages: 1, Qualities: []string{"standard", "hd"}, Extra: map[string]any{"responseFormat": "b64_json"}}),
		mr(`^dall-e-2`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"256x256", "512x512", "1024x1024"}, AspectRatios: []string{"1:1"}, MaxImages: 10,
			SupportsRefImages: true, MaxRefImages: 1, Extra: map[string]any{"responseFormat": "b64_json"}}),
		mr(`^(gpt-image|chatgpt-image)`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1536x1024", "1024x1536"}, AspectRatios: []string{"1:1", "3:2", "2:3"},
			MaxImages: 4, Qualities: []string{"low", "medium", "high"}, SupportsRefImages: true, MaxRefImages: 4}),
		mr(`^(gemini-.*image|nano-banana|gemini-nano-banana)`, mediaCfg{Adapter: adapterGeminiNative,
			AspectRatios: []string{"1:1", "2:3", "3:2", "3:4", "4:3", "4:5", "5:4", "9:16", "16:9", "21:9"},
			MaxImages:    1, SupportsRefImages: true, MaxRefImages: 6}),
		mr(`^imagen`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1408x768", "768x1408", "1280x896", "896x1280"}, AspectRatios: []string{"1:1", "16:9", "9:16", "4:3", "3:4"},
			MaxImages: 4, Extra: map[string]any{"responseFormat": "b64_json"}}),
		mr(`(seedream|seededit)`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "2048x2048", "2304x1728", "1728x2304", "2560x1440", "1440x2560"},
			AspectRatios: []string{"1:1", "4:3", "3:4", "16:9", "9:16"}, MaxImages: 4, SupportsRefImages: true, MaxRefImages: 4, Extra: map[string]any{"responseFormat": "url"}}),
		mr(`^(qwen-image|z-image|wanx|wan\d)`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1328x1328", "1664x928", "928x1664", "1472x1140", "1140x1472"},
			AspectRatios: []string{"1:1", "16:9", "9:16", "4:3", "3:4"}, MaxImages: 1, SupportsRefImages: true, MaxRefImages: 3, Extra: map[string]any{"responseFormat": "url"}}),
		mr(`kontext`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1344x768", "768x1344", "1152x896", "896x1152"},
			AspectRatios: []string{"1:1", "16:9", "9:16", "4:3", "3:4"}, MaxImages: 1, SupportsRefImages: true, MaxRefImages: 1, Extra: map[string]any{"responseFormat": "url"}}),
		mr(`^flux`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1344x768", "768x1344", "1152x896", "896x1152"},
			AspectRatios: []string{"1:1", "16:9", "9:16", "4:3", "3:4"}, MaxImages: 4, Extra: map[string]any{"responseFormat": "url"}}),
		mr(`^(sdxl|stable-diffusion|stable-image|sd3|sd-)`, mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1152x896", "896x1152", "1216x832", "832x1216"},
			AspectRatios: []string{"1:1", "4:3", "3:4", "3:2", "2:3"}, MaxImages: 4, Extra: map[string]any{"responseFormat": "url"}}),
		mr(`^(kolors|cogview|hidream|hunyuan|hy-image|ideogram|recraft|janus|playground|midjourney|mj-|image-01|grok.*image)`, mediaCfg{Adapter: adapterOpenAIImages,
			Sizes: []string{"1024x1024", "1792x1024", "1024x1792"}, AspectRatios: []string{"1:1", "16:9", "9:16"}, MaxImages: 4}),
	}
	defaultImageCfg = mediaCfg{Adapter: adapterOpenAIImages, Sizes: []string{"1024x1024", "1792x1024", "1024x1792"}, AspectRatios: []string{"1:1", "16:9", "9:16"}, MaxImages: 1}

	videoRules = []mediaRule{
		mr(`seedance.*(t2v)`, mediaCfg{Adapter: adapterArkTasks, Durations: []int{5, 10}, Resolutions: []string{"480p", "720p", "1080p"},
			AspectRatios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, MaxImages: 1}),
		mr(`seedance-(v)?(1[.-]5|2)`, mediaCfg{Adapter: adapterArkTasks, Durations: []int{5, 10}, Resolutions: []string{"480p", "720p", "1080p"},
			AspectRatios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, MaxImages: 1, SupportsRefImages: true, MaxRefImages: 2, SupportsAudio: true}),
		mr(`seedance`, mediaCfg{Adapter: adapterArkTasks, Durations: []int{5, 10}, Resolutions: []string{"480p", "720p", "1080p"},
			AspectRatios: []string{"16:9", "9:16", "1:1", "4:3", "3:4", "21:9"}, MaxImages: 1, SupportsRefImages: true, MaxRefImages: 2}),
		mr(`^sora`, mediaCfg{Adapter: adapterOpenAIVideos, Sizes: []string{"1280x720", "720x1280", "1792x1024", "1024x1792"}, Durations: []int{4, 8, 12},
			Resolutions: []string{"720p", "1080p"}, AspectRatios: []string{"16:9", "9:16"}, MaxImages: 1, SupportsRefImages: true, MaxRefImages: 1, SupportsAudio: true}),
		mr(`^veo`, mediaCfg{Adapter: adapterOpenAIVideos, Durations: []int{4, 6, 8}, Resolutions: []string{"720p", "1080p"}, AspectRatios: []string{"16:9", "9:16"},
			MaxImages: 1, SupportsRefImages: true, MaxRefImages: 1, SupportsAudio: true}),
		mr(`kling`, mediaCfg{Adapter: adapterOpenAIVideos, Durations: []int{5, 10}, Resolutions: []string{"720p", "1080p"}, AspectRatios: []string{"16:9", "9:16", "1:1"},
			MaxImages: 1, SupportsRefImages: true, MaxRefImages: 2}),
		mr(`(wan[-_]?v?\d|wanx)`, mediaCfg{Adapter: adapterOpenAIVideos, Durations: []int{5}, Resolutions: []string{"480p", "720p", "1080p"}, AspectRatios: []string{"16:9", "9:16", "1:1"},
			MaxImages: 1, SupportsRefImages: true, MaxRefImages: 1}),
		mr(`hailuo|minimax-h`, mediaCfg{Adapter: adapterOpenAIVideos, Durations: []int{6, 10}, Resolutions: []string{"768p", "1080p"}, AspectRatios: []string{"16:9", "9:16"},
			MaxImages: 1, SupportsRefImages: true, MaxRefImages: 1}),
		mr(`^(vidu|runway|gen-?[34]|luma|ray-?\d|pika|pixverse|hunyuan-?video|cogvideo|mochi|ltx)`, mediaCfg{Adapter: adapterOpenAIVideos, Durations: []int{5, 10},
			Resolutions: []string{"720p", "1080p"}, AspectRatios: []string{"16:9", "9:16", "1:1"}, MaxImages: 1, SupportsRefImages: true, MaxRefImages: 1}),
	}
	defaultVideoCfg = mediaCfg{Adapter: adapterOpenAIVideos, Durations: []int{5, 10}, Resolutions: []string{"720p"}, AspectRatios: []string{"16:9", "9:16"}, MaxImages: 1}
)

// inferMedia 按（规整后的）模型名推断默认媒体配置；kind 为 image 或 video，也接受预设的 image_gen / video_gen。
// strict 为 true 时，认不出的名字返回 nil（用于已有模型的兜底）；否则返回该类型的通用默认值（用于预设）。
func inferMedia(kind, name string, strict bool) *mediaCfg {
	kind = strings.TrimSuffix(kind, "_gen")
	n := normalizeModelName(name)
	rules, def := imageRules, defaultImageCfg
	if kind == mediaKindVideo {
		rules, def = videoRules, defaultVideoCfg
	} else if kind != mediaKindImage {
		return nil
	}
	pick := func(src mediaCfg) *mediaCfg {
		c := src
		c.Sizes, c.AspectRatios = slices.Clone(src.Sizes), slices.Clone(src.AspectRatios)
		c.Qualities, c.Durations = slices.Clone(src.Qualities), slices.Clone(src.Durations)
		c.Resolutions = slices.Clone(src.Resolutions)
		c.Extra = map[string]any{}
		for k, v := range src.Extra {
			c.Extra[k] = v
		}
		if kind == mediaKindImage && c.ImageTier == "" {
			c.ImageTier = inferImageTier(n)
		}
		_ = c.validate()
		return &c
	}
	for _, r := range rules {
		if r.re.MatchString(n) {
			return pick(r.cfg)
		}
	}
	if strict {
		return nil
	}
	return pick(def)
}

// ---------- 参数解析 ----------

var standardRatios = []string{"1:1", "16:9", "9:16", "4:3", "3:4", "3:2", "2:3", "21:9", "5:4", "4:5"}

func ratioValue(r string) float64 {
	a, b, ok := strings.Cut(r, ":")
	x, _ := strconv.ParseFloat(a, 64)
	y, _ := strconv.ParseFloat(b, 64)
	if !ok || x <= 0 || y <= 0 {
		return 0
	}
	return x / y
}

// ratioOfSize 把 "1792x1024" 换成最接近的常见比例。
func ratioOfSize(size string) string {
	w, h, ok := strings.Cut(size, "x")
	x, _ := strconv.ParseFloat(w, 64)
	y, _ := strconv.ParseFloat(h, 64)
	if !ok || x <= 0 || y <= 0 {
		return ""
	}
	best, bd := "", math.MaxFloat64
	for _, r := range standardRatios {
		if d := math.Abs(math.Log(x / y / ratioValue(r))); d < bd {
			best, bd = r, d
		}
	}
	return best
}

// sizeForRatio 在 sizes 里挑最接近 ratio 的一个；没有候选时返回空。
func sizeForRatio(sizes []string, ratio string) string {
	rv := ratioValue(ratio)
	best, bd := "", math.MaxFloat64
	for _, s := range sizes {
		w, h, ok := strings.Cut(s, "x")
		x, _ := strconv.ParseFloat(w, 64)
		y, _ := strconv.ParseFloat(h, 64)
		if !ok || x <= 0 || y <= 0 || rv <= 0 {
			continue
		}
		if d := math.Abs(math.Log(x / y / rv)); d < bd {
			best, bd = s, d
		}
	}
	return best
}

// videoSize 由分辨率与比例算出宽高（偶数），例如 720p + 16:9 → 1280x720。
func videoSize(resolution, ratio string) (w, h int) {
	res := strings.ToLower(resolution)
	short := 720
	switch {
	case strings.HasSuffix(res, "p"):
		short, _ = strconv.Atoi(strings.TrimSuffix(res, "p"))
	case strings.HasSuffix(res, "k"):
		k, _ := strconv.Atoi(strings.TrimSuffix(res, "k"))
		short = k * 1080 / 1
	}
	rv := ratioValue(ratio)
	if short <= 0 || rv <= 0 {
		return 0, 0
	}
	if rv >= 1 {
		h, w = short, int(math.Round(float64(short)*rv/2))*2
	} else {
		w, h = short, int(math.Round(float64(short)/rv/2))*2
	}
	return w, h
}
