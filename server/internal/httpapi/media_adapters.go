package httpapi

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 图片 / 视频上游适配器。请求形状按各家的公开接口实现，未用真实上游验证（测试用 httptest 假上游）。
// 所有请求走 netguard 的客户端（默认拒绝内网地址）。错误用 gateway.UpstreamError 表示非 2xx，
// 因此可以沿用 gateway.IsRetryable 判断能否换下一条路由。

const (
	imageTimeout       = 180 * time.Second
	videoSubmitTimeout = 30 * time.Second
	videoPollTimeout   = 30 * time.Second
	videoFetchTimeout  = 15 * time.Minute
	maxImageDownload   = 20 << 20
	maxVideoDownload   = 1 << 30
	maxJSONResponse    = 96 << 20
)

type refImage struct {
	Name, Mime string
	Data       []byte
}

type imageReq struct {
	Model, Prompt, Size, AspectRatio, Quality, NegativePrompt string
	N                                                         int
	Seed                                                      *int
	Refs                                                      []refImage
}

type mediaOut struct {
	Data []byte
	Mime string
}

type videoReq struct {
	Model, Prompt, AspectRatio, Resolution, Size, NegativePrompt string
	Duration                                                     int
	Seed                                                         *int
	Refs                                                         []refImage
}

// videoState 是对上游任务状态的统一描述。
type videoState struct {
	Status   string // queued | running | succeeded | failed | canceled
	Progress int    // 0-100，-1 表示上游没有给出
	URL      string // 成功后的视频地址（ark_tasks）
	Err      string
	Duration int // 上游给出的实际时长（秒），0 表示未知
}

type mediaClient struct {
	base, key    string
	allowPrivate bool
	cfg          *mediaCfg

	mu   sync.Mutex
	rids []string // 每次成功的上游调用的请求 ID 候选（同一次调用的多个候选用 | 连接），用来之后到上游日志里找实际花费
}

// noteRequestIDs 记下一次成功调用的响应头请求 ID（最多 8 次调用）。
func (c *mediaClient) noteRequestIDs(h http.Header) {
	ids := gateway.RequestIDsOf(h)
	if len(ids) == 0 {
		return
	}
	c.mu.Lock()
	if len(c.rids) < 8 {
		c.rids = append(c.rids, strings.Join(ids, "|"))
	}
	c.mu.Unlock()
}

// upRef 返回这个客户端实际服务的渠道 / 上游模型 / 请求 ID，用于记入用量记录。
func (c *mediaClient) upRef(rc routeCand) upRef {
	c.mu.Lock()
	defer c.mu.Unlock()
	return upRef{ChannelID: rc.ChannelID, Model: rc.Upstream, RequestIDs: strings.Join(c.rids, ",")}
}

func (c *mediaClient) endpoint(path string) string { return strings.TrimRight(c.base, "/") + path }

// geminiEndpoint：Gemini 原生路径自带版本段（/v1beta/...），渠道地址如果已经以 /v1 或 /v1beta 结尾（OpenAI 兼容网关常见写法）要先去掉，否则会变成 /v1/v1beta/...
func (c *mediaClient) geminiEndpoint(path string) string {
	b := strings.TrimRight(c.base, "/")
	b = strings.TrimSuffix(strings.TrimSuffix(b, "/v1beta"), "/v1")
	return b + path
}

// permanent 表示不应换路由重试的失败（例如内容被拒绝）：包装成 400 的上游错误。
func permanent(msg string) error {
	return &gateway.UpstreamError{Status: http.StatusBadRequest, Body: msg}
}

func (c *mediaClient) do(ctx context.Context, method, u string, body io.Reader, contentType string, timeout time.Duration, gemini bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, permanent("渠道的 Base URL 无效")
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	if gemini {
		req.Header.Set("x-goog-api-key", c.key)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	req.Header.Set("Accept", "application/json")
	resp, err := netguard.ClientWithHeaderTimeout(timeout, c.allowPrivate, timeout).Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return nil, permanent("渠道地址指向内网或保留地址，已被安全策略拒绝")
		}
		return nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONResponse))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &gateway.UpstreamError{Status: resp.StatusCode, Body: trunc(strings.TrimSpace(string(b)), 300)}
	}
	c.noteRequestIDs(resp.Header)
	return b, nil
}

func (c *mediaClient) postJSON(ctx context.Context, path string, v any, timeout time.Duration, gemini bool) ([]byte, error) {
	b, _ := json.Marshal(v)
	return c.do(ctx, http.MethodPost, c.endpoint(path), bytes.NewReader(b), "application/json", timeout, gemini)
}

// download 取一个地址的内容（不带渠道 Key），限制大小。
func (c *mediaClient) download(ctx context.Context, u string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, permanent("上游返回的图片地址无效")
	}
	resp, err := netguard.Client(imageTimeout, c.allowPrivate).Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return nil, permanent("上游返回的图片地址指向内网，已被安全策略拒绝")
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &gateway.UpstreamError{Status: resp.StatusCode, Body: "下载生成结果失败"}
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, permanent(fmt.Sprintf("生成结果超过 %dMB 的下载上限", limit>>20))
	}
	return b, nil
}

// decodeImageRef 处理 data:URL、http(s) 地址或裸 base64。
func (c *mediaClient) decodeImageRef(ctx context.Context, ref string) (mediaOut, error) {
	var data []byte
	var err error
	switch {
	case strings.HasPrefix(ref, "data:"):
		_, payload, ok := strings.Cut(ref, ",")
		if !ok {
			return mediaOut{}, permanent("上游返回的 data URL 无效")
		}
		if data, err = base64.StdEncoding.DecodeString(payload); err != nil {
			return mediaOut{}, permanent("上游返回的图片不是有效的 base64")
		}
	case strings.HasPrefix(ref, "http://") || strings.HasPrefix(ref, "https://"):
		if data, err = c.download(ctx, ref, maxImageDownload); err != nil {
			return mediaOut{}, err
		}
	default:
		if data, err = base64.StdEncoding.DecodeString(ref); err != nil {
			return mediaOut{}, permanent("上游返回的图片不是有效的 base64")
		}
	}
	mime := http.DetectContentType(data)
	if !strings.HasPrefix(mime, "image/") {
		return mediaOut{}, permanent("上游返回的内容不是图片")
	}
	return mediaOut{Data: data, Mime: mime}, nil
}

func dataURL(r refImage) string {
	return "data:" + r.Mime + ";base64," + base64.StdEncoding.EncodeToString(r.Data)
}

// ---------- 图片 ----------

// genImages 按适配器生成图片，返回 1~N 张。部分成功时返回已得到的（调用方按实际张数计费）。
func (c *mediaClient) genImages(ctx context.Context, rq imageReq) ([]mediaOut, error) {
	switch c.cfg.Adapter {
	case adapterOpenAIImages:
		return c.imagesOpenAI(ctx, rq)
	case adapterChatModal, adapterGeminiNative:
		var outs []mediaOut
		var firstErr error
		for i := 0; i < max(rq.N, 1); i++ {
			var got []mediaOut
			var err error
			if c.cfg.Adapter == adapterChatModal {
				got, err = c.imageChat(ctx, rq)
			} else {
				got, err = c.imageGemini(ctx, rq)
			}
			if err != nil {
				if len(outs) > 0 {
					break // 部分成功：保留已有的
				}
				firstErr = err
				break
			}
			outs = append(outs, got...)
		}
		if len(outs) == 0 && firstErr != nil {
			return nil, firstErr
		}
		if len(outs) > max(rq.N, 1) {
			outs = outs[:max(rq.N, 1)]
		}
		return outs, nil
	}
	return nil, permanent("该模型的适配器不是图片适配器")
}

func promptWithNegative(rq imageReq) string {
	if rq.NegativePrompt == "" {
		return rq.Prompt
	}
	return rq.Prompt + "\nAvoid: " + rq.NegativePrompt
}

type openAIImagesResp struct {
	Data []struct {
		B64 string `json:"b64_json"`
		URL string `json:"url"`
	} `json:"data"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func (c *mediaClient) parseOpenAIImages(ctx context.Context, body []byte) ([]mediaOut, error) {
	var r openAIImagesResp
	if json.Unmarshal(body, &r) != nil {
		return nil, permanent("上游返回的不是有效的 JSON")
	}
	var outs []mediaOut
	for _, d := range r.Data {
		ref := d.B64
		if ref == "" {
			ref = d.URL
		}
		if ref == "" {
			continue
		}
		o, err := c.decodeImageRef(ctx, ref)
		if err != nil {
			if len(outs) > 0 {
				break
			}
			return nil, err
		}
		outs = append(outs, o)
	}
	if len(outs) == 0 {
		msg := "上游没有返回图片"
		if r.Error != nil && r.Error.Message != "" {
			msg += "：" + trunc(r.Error.Message, 200)
		}
		return nil, permanent(msg)
	}
	return outs, nil
}

func (c *mediaClient) imagesOpenAI(ctx context.Context, rq imageReq) ([]mediaOut, error) {
	n := max(rq.N, 1)
	prompt := promptWithNegative(rq)
	if len(rq.Refs) == 0 {
		body := map[string]any{"model": rq.Model, "prompt": prompt, "n": n}
		if rq.Size != "" {
			body["size"] = rq.Size
		}
		if rq.Quality != "" {
			body["quality"] = rq.Quality
		}
		if f := c.cfg.extraString("responseFormat"); f != "" {
			body["response_format"] = f
		}
		if rq.Seed != nil {
			body["seed"] = *rq.Seed
		}
		b, err := c.postJSON(ctx, "/images/generations", body, imageTimeout, false)
		if err != nil {
			return nil, err
		}
		return c.parseOpenAIImages(ctx, b)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	_ = mw.WriteField("model", rq.Model)
	_ = mw.WriteField("prompt", prompt)
	_ = mw.WriteField("n", strconv.Itoa(n))
	if rq.Size != "" {
		_ = mw.WriteField("size", rq.Size)
	}
	if rq.Quality != "" {
		_ = mw.WriteField("quality", rq.Quality)
	}
	if f := c.cfg.extraString("responseFormat"); f != "" {
		_ = mw.WriteField("response_format", f)
	}
	// 一张参考图用 image（OpenAI 与 One API / New API 等兼容网关都认），多张用 image[]（OpenAI gpt-image 的多图写法）
	field := "image"
	if len(rq.Refs) > 1 {
		field = "image[]"
	}
	for i, r := range rq.Refs {
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="%s"; filename="ref%d%s"`, field, i+1, extForMime(r.Mime)))
		h.Set("Content-Type", r.Mime)
		pw, _ := mw.CreatePart(h)
		_, _ = pw.Write(r.Data)
	}
	_ = mw.Close()
	b, err := c.do(ctx, http.MethodPost, c.endpoint("/images/edits"), &buf, mw.FormDataContentType(), imageTimeout, false)
	if err != nil {
		return nil, err
	}
	return c.parseOpenAIImages(ctx, b)
}

func extForMime(m string) string {
	switch m {
	case "image/png":
		return ".png"
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	case "video/mp4":
		return ".mp4"
	case "video/webm":
		return ".webm"
	}
	return ".bin"
}

// imageChat：nano banana 等经 OpenRouter 一类网关，用 chat/completions + modalities 出图。
func (c *mediaClient) imageChat(ctx context.Context, rq imageReq) ([]mediaOut, error) {
	parts := []map[string]any{{"type": "text", "text": promptWithNegative(rq)}}
	for _, r := range rq.Refs {
		parts = append(parts, map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(r)}})
	}
	body := map[string]any{
		"model":      rq.Model,
		"messages":   []map[string]any{{"role": "user", "content": parts}},
		"modalities": []string{"image", "text"},
	}
	if rq.AspectRatio != "" {
		body["image_config"] = map[string]any{"aspect_ratio": rq.AspectRatio}
	}
	b, err := c.postJSON(ctx, "/chat/completions", body, imageTimeout, false)
	if err != nil {
		return nil, err
	}
	var r struct {
		Choices []struct {
			Message struct {
				Images []struct {
					ImageURL struct {
						URL string `json:"url"`
					} `json:"image_url"`
					URL string `json:"url"`
				} `json:"images"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if json.Unmarshal(b, &r) != nil {
		return nil, permanent("上游返回的不是有效的 JSON")
	}
	var refs []string
	if len(r.Choices) > 0 {
		msg := r.Choices[0].Message
		for _, im := range msg.Images {
			u := im.ImageURL.URL
			if u == "" {
				u = im.URL
			}
			if u != "" {
				refs = append(refs, u)
			}
		}
		if len(refs) == 0 && len(msg.Content) > 0 {
			var parts []struct {
				Type     string `json:"type"`
				ImageURL *struct {
					URL string `json:"url"`
				} `json:"image_url"`
				URL string `json:"url"`
			}
			if json.Unmarshal(msg.Content, &parts) == nil {
				for _, p := range parts {
					u := p.URL
					if p.ImageURL != nil && p.ImageURL.URL != "" {
						u = p.ImageURL.URL
					}
					if u != "" && (p.Type == "image_url" || p.Type == "image" || strings.HasPrefix(u, "data:image/")) {
						refs = append(refs, u)
					}
				}
			} else {
				var text string
				if json.Unmarshal(msg.Content, &text) == nil && text != "" {
					refs = append(refs, extractChatImageRefs(text)...)
				}
			}
		}
	}
	var outs []mediaOut
	for _, ref := range refs {
		o, err := c.decodeImageRef(ctx, ref)
		if err != nil {
			if len(outs) > 0 {
				break
			}
			return nil, err
		}
		outs = append(outs, o)
	}
	if len(outs) == 0 {
		return nil, permanent("上游没有返回图片（模型可能拒绝了该提示词）")
	}
	return outs, nil
}

// extractChatImageRefs 从 Markdown / 文本回复里提取 data:image/...;base64,... 或 ![...](https://...) 图片引用。
func extractChatImageRefs(text string) []string {
	var out []string
	// 1. 直接匹配内联 data:image/...;base64,...（兼容 ![image](data:image/jpeg;base64,...) 与裸 data URL）
	for rest := text; ; {
		idx := strings.Index(rest, "data:image/")
		if idx < 0 {
			break
		}
		rest = rest[idx:]
		end := strings.IndexAny(rest, ")\"'\n\r\t ")
		if end < 0 {
			end = len(rest)
		}
		cand := rest[:end]
		if strings.Contains(cand, ";base64,") && len(cand) > 32 {
			out = append(out, cand)
		}
		rest = rest[end:]
	}
	if len(out) > 0 {
		return out
	}
	// 2. 兜底匹配 Markdown 图片外链 ![...](https://...)
	for rest := text; ; {
		idx := strings.Index(rest, "![")
		if idx < 0 {
			break
		}
		rest = rest[idx+2:]
		sep := strings.Index(rest, "](")
		if sep < 0 {
			break
		}
		rest = rest[sep+2:]
		end := strings.IndexByte(rest, ')')
		if end < 0 {
			break
		}
		u := strings.TrimSpace(rest[:end])
		if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
			out = append(out, u)
		}
		rest = rest[end+1:]
	}
	return out
}

// imageGemini：Gemini 原生 generateContent。
func (c *mediaClient) imageGemini(ctx context.Context, rq imageReq) ([]mediaOut, error) {
	parts := []map[string]any{{"text": promptWithNegative(rq)}}
	for _, r := range rq.Refs {
		parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": r.Mime, "data": base64.StdEncoding.EncodeToString(r.Data)}})
	}
	gc := map[string]any{"responseModalities": []string{"IMAGE"}}
	if rq.AspectRatio != "" {
		gc["imageConfig"] = map[string]any{"aspectRatio": rq.AspectRatio}
	}
	if rq.Seed != nil {
		gc["seed"] = *rq.Seed
	}
	body := map[string]any{"contents": []map[string]any{{"role": "user", "parts": parts}}, "generationConfig": gc}
	jb, _ := json.Marshal(body)
	b, err := c.do(ctx, http.MethodPost, c.geminiEndpoint("/v1beta/models/"+url.PathEscape(rq.Model)+":generateContent"), bytes.NewReader(jb), "application/json", imageTimeout, true)
	if err != nil {
		return nil, err
	}
	var r struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					InlineData *struct {
						Data string `json:"data"`
					} `json:"inlineData"`
					InlineData2 *struct {
						Data string `json:"data"`
					} `json:"inline_data"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
		PromptFeedback struct {
			BlockReason string `json:"blockReason"`
		} `json:"promptFeedback"`
	}
	if json.Unmarshal(b, &r) != nil {
		return nil, permanent("上游返回的不是有效的 JSON")
	}
	var outs []mediaOut
	for _, cand := range r.Candidates {
		for _, p := range cand.Content.Parts {
			d := p.InlineData
			if d == nil {
				d = p.InlineData2
			}
			if d == nil || d.Data == "" {
				continue
			}
			o, err := c.decodeImageRef(ctx, d.Data)
			if err != nil {
				return nil, err
			}
			outs = append(outs, o)
		}
	}
	if len(outs) == 0 {
		if r.PromptFeedback.BlockReason != "" {
			return nil, permanent("提示词被上游拒绝：" + r.PromptFeedback.BlockReason)
		}
		return nil, permanent("上游没有返回图片")
	}
	return outs, nil
}

// ---------- 视频 ----------

// submitVideo 提交视频任务，返回上游任务 id。
func (c *mediaClient) submitVideo(ctx context.Context, rq videoReq) (string, error) {
	switch c.cfg.Adapter {
	case adapterArkTasks:
		return c.submitArk(ctx, rq)
	case adapterOpenAIVideos:
		return c.submitOpenAIVideo(ctx, rq)
	case adapterGeminiVeo:
		return c.submitGeminiVeo(ctx, rq)
	case adapterKlingVideos:
		return c.submitKlingVideo(ctx, rq)
	case adapterRunwayVideos:
		return c.submitRunwayVideo(ctx, rq)
	}
	return "", permanent("该模型的适配器不是视频适配器")
}

func (c *mediaClient) submitGeminiVeo(ctx context.Context, rq videoReq) (string, error) {
	inst := map[string]any{"prompt": rq.Prompt}
	if len(rq.Refs) > 0 {
		inst["image"] = map[string]any{
			"bytesBase64Encoded": base64.StdEncoding.EncodeToString(rq.Refs[0].Data),
			"mimeType":           rq.Refs[0].Mime,
		}
	}
	params := map[string]any{}
	if rq.AspectRatio != "" {
		params["aspectRatio"] = rq.AspectRatio
	}
	if rq.Duration > 0 {
		params["durationSeconds"] = rq.Duration
	}
	if rq.NegativePrompt != "" {
		params["negativePrompt"] = rq.NegativePrompt
	}
	if rq.Resolution != "" {
		params["resolution"] = rq.Resolution
	}
	body := map[string]any{"instances": []any{inst}}
	if len(params) > 0 {
		body["parameters"] = params
	}
	raw, _ := json.Marshal(body)
	u := c.geminiEndpoint("/v1beta/models/" + url.PathEscape(rq.Model) + ":predictLongRunning")
	b, err := c.do(ctx, http.MethodPost, u, bytes.NewReader(raw), "application/json", videoSubmitTimeout, true)
	if err != nil {
		return "", err
	}
	var r struct {
		Name string `json:"name"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(b, &r) != nil || (r.Name == "" && r.ID == "") {
		return "", permanent("上游没有返回 Veo 任务标识")
	}
	if r.Name != "" {
		return r.Name, nil
	}
	return r.ID, nil
}

func (c *mediaClient) submitKlingVideo(ctx context.Context, rq videoReq) (string, error) {
	body := map[string]any{
		"model_name": rq.Model,
		"prompt":     rq.Prompt,
	}
	if rq.NegativePrompt != "" {
		body["negative_prompt"] = rq.NegativePrompt
	}
	if rq.AspectRatio != "" {
		body["aspect_ratio"] = rq.AspectRatio
	}
	if rq.Duration > 0 {
		body["duration"] = strconv.Itoa(rq.Duration)
	}
	if rq.Resolution == "1080p" {
		body["mode"] = "pro"
	} else {
		body["mode"] = "std"
	}
	path := "/videos/text2video"
	modeTag := "text2video"
	if len(rq.Refs) > 0 {
		path = "/videos/image2video"
		modeTag = "image2video"
		body["image"] = base64.StdEncoding.EncodeToString(rq.Refs[0].Data)
		if len(rq.Refs) > 1 {
			body["image_tail"] = base64.StdEncoding.EncodeToString(rq.Refs[1].Data)
		}
	}
	b, err := c.postJSON(ctx, path, body, videoSubmitTimeout, false)
	if err != nil {
		return "", err
	}
	var r struct {
		ID   string `json:"id"`
		Data struct {
			TaskID string `json:"task_id"`
		} `json:"data"`
	}
	if json.Unmarshal(b, &r) != nil {
		return "", permanent("上游返回的不是有效的 JSON")
	}
	tid := r.Data.TaskID
	if tid == "" {
		tid = r.ID
	}
	if tid == "" {
		return "", permanent("上游没有返回任务 id")
	}
	return modeTag + ":" + tid, nil
}

func (c *mediaClient) submitRunwayVideo(ctx context.Context, rq videoReq) (string, error) {
	body := map[string]any{
		"model":      rq.Model,
		"promptText": rq.Prompt,
	}
	if rq.Duration > 0 {
		body["duration"] = rq.Duration
	}
	if rq.AspectRatio != "" {
		switch rq.AspectRatio {
		case "9:16":
			body["ratio"] = "768:1280"
		case "1:1":
			body["ratio"] = "960:960"
		default:
			body["ratio"] = "1280:768"
		}
	}
	if rq.Seed != nil {
		body["seed"] = *rq.Seed
	}
	path := "/text_to_video"
	if len(rq.Refs) > 0 {
		path = "/image_to_video"
		body["promptImage"] = dataURL(rq.Refs[0])
	}
	b, err := c.postJSON(ctx, path, body, videoSubmitTimeout, false)
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &r) != nil || r.ID == "" {
		return "", permanent("上游没有返回任务 id")
	}
	return r.ID, nil
}

func (c *mediaClient) submitArk(ctx context.Context, rq videoReq) (string, error) {
	text := rq.Prompt
	if rq.NegativePrompt != "" {
		text += "\nAvoid: " + rq.NegativePrompt
	}
	if rq.AspectRatio != "" {
		text += " --ratio " + rq.AspectRatio
	}
	if rq.Duration > 0 {
		text += " --dur " + strconv.Itoa(rq.Duration)
	}
	if rq.Resolution != "" {
		text += " --resolution " + rq.Resolution
	}
	if rq.Seed != nil {
		text += " --seed " + strconv.Itoa(*rq.Seed)
	}
	content := []map[string]any{{"type": "text", "text": text}}
	for i, r := range rq.Refs {
		item := map[string]any{"type": "image_url", "image_url": map[string]any{"url": dataURL(r)}}
		switch {
		case len(rq.Refs) == 1:
			item["role"] = "first_frame"
		case len(rq.Refs) == 2 && i == 0:
			item["role"] = "first_frame"
		case len(rq.Refs) == 2:
			item["role"] = "last_frame"
		default:
			item["role"] = "reference_image"
		}
		content = append(content, item)
	}
	b, err := c.postJSON(ctx, "/contents/generations/tasks", map[string]any{"model": rq.Model, "content": content}, videoSubmitTimeout, false)
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &r) != nil || r.ID == "" {
		return "", permanent("上游没有返回任务 id")
	}
	return r.ID, nil
}

func (c *mediaClient) submitOpenAIVideo(ctx context.Context, rq videoReq) (string, error) {
	fields := map[string]string{"model": rq.Model, "prompt": rq.Prompt}
	if rq.NegativePrompt != "" {
		fields["prompt"] += "\nAvoid: " + rq.NegativePrompt
	}
	if rq.Duration > 0 {
		fields["seconds"] = strconv.Itoa(rq.Duration)
	}
	if rq.Size != "" {
		fields["size"] = rq.Size
	}
	var b []byte
	var err error
	if len(rq.Refs) == 0 {
		body := map[string]any{}
		for k, v := range fields {
			body[k] = v
		}
		b, err = c.postJSON(ctx, "/videos", body, videoSubmitTimeout, false)
	} else {
		var buf bytes.Buffer
		mw := multipart.NewWriter(&buf)
		for k, v := range fields {
			_ = mw.WriteField(k, v)
		}
		r := rq.Refs[0]
		h := textproto.MIMEHeader{}
		h.Set("Content-Disposition", `form-data; name="input_reference"; filename="ref`+extForMime(r.Mime)+`"`)
		h.Set("Content-Type", r.Mime)
		pw, _ := mw.CreatePart(h)
		_, _ = pw.Write(r.Data)
		_ = mw.Close()
		b, err = c.do(ctx, http.MethodPost, c.endpoint("/videos"), &buf, mw.FormDataContentType(), videoSubmitTimeout, false)
	}
	if err != nil {
		return "", err
	}
	var r struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(b, &r) != nil || r.ID == "" {
		return "", permanent("上游没有返回任务 id")
	}
	return r.ID, nil
}

// pollVideo 查询任务状态。
func (c *mediaClient) pollVideo(ctx context.Context, id string) (videoState, error) {
	switch c.cfg.Adapter {
	case adapterArkTasks:
		b, err := c.do(ctx, http.MethodGet, c.endpoint("/contents/generations/tasks/"+url.PathEscape(id)), nil, "", videoPollTimeout, false)
		if err != nil {
			return videoState{}, err
		}
		var r struct {
			Status  string `json:"status"`
			Content struct {
				VideoURL string `json:"video_url"`
			} `json:"content"`
			Error *struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
			Duration int `json:"duration"`
		}
		if json.Unmarshal(b, &r) != nil {
			return videoState{}, permanent("上游返回的不是有效的 JSON")
		}
		st := videoState{Progress: -1, URL: r.Content.VideoURL, Duration: r.Duration}
		switch strings.ToLower(r.Status) {
		case "queued", "pending":
			st.Status = "queued"
		case "running", "processing", "in_progress":
			st.Status = "running"
		case "succeeded", "success", "completed":
			st.Status = "succeeded"
		case "cancelled", "canceled":
			st.Status = "canceled"
		case "failed", "expired", "error":
			st.Status = "failed"
		default:
			st.Status = "running"
		}
		if st.Status == "failed" {
			st.Err = "视频生成失败"
			if r.Error != nil && (r.Error.Message != "" || r.Error.Code != "") {
				st.Err += "：" + trunc(strings.TrimSpace(r.Error.Code+" "+r.Error.Message), 200)
			}
		}
		return st, nil
	case adapterOpenAIVideos:
		b, err := c.do(ctx, http.MethodGet, c.endpoint("/videos/"+url.PathEscape(id)), nil, "", videoPollTimeout, false)
		if err != nil {
			return videoState{}, err
		}
		var r struct {
			Status   string `json:"status"`
			Progress *int   `json:"progress"`
			Seconds  any    `json:"seconds"`
			Error    *struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		if json.Unmarshal(b, &r) != nil {
			return videoState{}, permanent("上游返回的不是有效的 JSON")
		}
		st := videoState{Progress: -1}
		if r.Progress != nil {
			st.Progress = min(max(*r.Progress, 0), 100)
		}
		switch s := r.Seconds.(type) {
		case float64:
			st.Duration = int(s)
		case string:
			st.Duration, _ = strconv.Atoi(s)
		}
		switch strings.ToLower(r.Status) {
		case "queued", "pending":
			st.Status = "queued"
		case "in_progress", "running", "processing":
			st.Status = "running"
		case "completed", "succeeded":
			st.Status = "succeeded"
		case "cancelled", "canceled":
			st.Status = "canceled"
		case "failed", "error":
			st.Status = "failed"
		default:
			st.Status = "running"
		}
		if st.Status == "failed" {
			st.Err = "视频生成失败"
			if r.Error != nil && r.Error.Message != "" {
				st.Err += "：" + trunc(r.Error.Message, 200)
			}
		}
		return st, nil
	case adapterGeminiVeo:
		opPath := "/v1beta/" + strings.TrimLeft(id, "/")
		b, err := c.do(ctx, http.MethodGet, c.geminiEndpoint(opPath), nil, "", videoPollTimeout, true)
		if err != nil {
			return videoState{}, err
		}
		var r struct {
			Done  bool `json:"done"`
			Error *struct {
				Message string `json:"message"`
			} `json:"error"`
			Response struct {
				GenerateVideoResponse struct {
					GeneratedSamples []struct {
						Video struct {
							URI string `json:"uri"`
						} `json:"video"`
					} `json:"generatedSamples"`
				} `json:"generateVideoResponse"`
			} `json:"response"`
		}
		if json.Unmarshal(b, &r) != nil {
			return videoState{}, permanent("上游返回的不是有效的 JSON")
		}
		if !r.Done {
			return videoState{Status: "running", Progress: -1}, nil
		}
		if r.Error != nil {
			return videoState{Status: "failed", Err: "视频生成失败：" + trunc(r.Error.Message, 200)}, nil
		}
		samples := r.Response.GenerateVideoResponse.GeneratedSamples
		if len(samples) == 0 || samples[0].Video.URI == "" {
			return videoState{Status: "failed", Err: "上游没有返回视频地址"}, nil
		}
		return videoState{Status: "succeeded", Progress: 100, URL: samples[0].Video.URI}, nil

	case adapterKlingVideos:
		mode, rawID, ok := strings.Cut(id, ":")
		if !ok {
			mode, rawID = "text2video", id
		}
		b, err := c.do(ctx, http.MethodGet, c.endpoint("/videos/"+mode+"/"+url.PathEscape(rawID)), nil, "", videoPollTimeout, false)
		if err != nil {
			return videoState{}, err
		}
		var r struct {
			Data struct {
				TaskStatus    string `json:"task_status"`
				TaskStatusMsg string `json:"task_status_msg"`
				TaskResult    struct {
					Videos []struct {
						URL      string `json:"url"`
						Duration string `json:"duration"`
					} `json:"videos"`
				} `json:"task_result"`
			} `json:"data"`
		}
		if json.Unmarshal(b, &r) != nil {
			return videoState{}, permanent("上游返回的不是有效的 JSON")
		}
		st := videoState{Progress: -1}
		switch strings.ToLower(r.Data.TaskStatus) {
		case "submitted", "queued":
			st.Status = "queued"
		case "processing", "running":
			st.Status = "running"
		case "succeed", "succeeded", "completed":
			st.Status = "succeeded"
			if len(r.Data.TaskResult.Videos) > 0 {
				st.URL = r.Data.TaskResult.Videos[0].URL
				if d, err := strconv.ParseFloat(r.Data.TaskResult.Videos[0].Duration, 64); err == nil && d > 0 {
					st.Duration = int(d + 0.5)
				}
			}
		case "failed", "error":
			st.Status = "failed"
			st.Err = "视频生成失败"
			if r.Data.TaskStatusMsg != "" {
				st.Err += "：" + trunc(r.Data.TaskStatusMsg, 200)
			}
		default:
			st.Status = "running"
		}
		return st, nil

	case adapterRunwayVideos:
		b, err := c.do(ctx, http.MethodGet, c.endpoint("/tasks/"+url.PathEscape(id)), nil, "", videoPollTimeout, false)
		if err != nil {
			return videoState{}, err
		}
		var r struct {
			Status   string   `json:"status"`
			Progress float64  `json:"progress"`
			Output   []string `json:"output"`
			Failure  string   `json:"failure"`
		}
		if json.Unmarshal(b, &r) != nil {
			return videoState{}, permanent("上游返回的不是有效的 JSON")
		}
		st := videoState{Progress: -1}
		if r.Progress > 0 && r.Progress <= 1 {
			st.Progress = int(r.Progress * 100)
		} else if r.Progress > 1 {
			st.Progress = min(int(r.Progress), 100)
		}
		switch strings.ToUpper(r.Status) {
		case "PENDING", "THROTTLED":
			st.Status = "queued"
		case "RUNNING":
			st.Status = "running"
		case "SUCCEEDED":
			st.Status = "succeeded"
			if len(r.Output) > 0 {
				st.URL = r.Output[0]
			}
		case "CANCELLED", "CANCELED":
			st.Status = "canceled"
		case "FAILED":
			st.Status = "failed"
			st.Err = "视频生成失败"
			if r.Failure != "" {
				st.Err += "：" + trunc(r.Failure, 200)
			}
		default:
			st.Status = "running"
		}
		return st, nil
	}
	return videoState{}, permanent("该模型的适配器不是视频适配器")
}

// fetchVideo 下载成功任务的视频内容，调用方负责关闭。返回 Content-Type。
func (c *mediaClient) fetchVideo(ctx context.Context, id string, st videoState) (io.ReadCloser, string, error) {
	var u string
	auth := false
	geminiKey := false
	switch c.cfg.Adapter {
	case adapterArkTasks, adapterKlingVideos, adapterRunwayVideos:
		if st.URL == "" {
			return nil, "", permanent("上游没有返回视频地址")
		}
		u = st.URL
	case adapterGeminiVeo:
		if st.URL == "" {
			return nil, "", permanent("上游没有返回视频地址")
		}
		u, geminiKey = st.URL, true
	default:
		u, auth = c.endpoint("/videos/"+url.PathEscape(id)+"/content"), true
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, "", permanent("视频地址无效")
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	if geminiKey {
		req.Header.Set("x-goog-api-key", c.key)
	}
	resp, err := netguard.Client(videoFetchTimeout, c.allowPrivate).Do(req)
	if err != nil {
		if errors.Is(err, netguard.ErrBlocked) {
			return nil, "", permanent("视频地址指向内网，已被安全策略拒绝")
		}
		return nil, "", err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, "", &gateway.UpstreamError{Status: resp.StatusCode, Body: "下载视频失败"}
	}
	ct := strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	return struct {
		io.Reader
		io.Closer
	}{io.LimitReader(resp.Body, maxVideoDownload), resp.Body}, ct, nil
}

// cancelVideo 尽力取消上游任务。
func (c *mediaClient) cancelVideo(ctx context.Context, id string) error {
	var path string
	switch c.cfg.Adapter {
	case adapterArkTasks:
		path = "/contents/generations/tasks/" + url.PathEscape(id)
	case adapterOpenAIVideos:
		path = "/videos/" + url.PathEscape(id)
	case adapterRunwayVideos:
		path = "/tasks/" + url.PathEscape(id)
	default:
		return nil
	}
	_, err := c.do(ctx, http.MethodDelete, c.endpoint(path), nil, "", videoPollTimeout, false)
	return err
}
