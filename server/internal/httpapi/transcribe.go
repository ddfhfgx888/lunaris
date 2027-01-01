package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

const maxAudioSize = 25 << 20

var langRe = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

// transcribeConfigured：至少有一个启用、渠道可用且具备 transcription 能力的模型。
func (s *Server) transcribeConfigured(ctx context.Context) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM models m WHERE m.enabled AND 'transcription' = ANY(m.capabilities) AND `+routeAnySQL+`)`).Scan(&ok)
	return ok
}

// transcribeModel 的 Upstream / BaseURL 在调用某条路由时才填入。
type transcribeModel struct {
	Slug, Upstream, BaseURL string
	Keys                    [][]byte
	Price                   float64 // 币种单位 / 次
}

// transcribeModels 按渠道优先级返回可用于听写的模型。
func (s *Server) transcribeModels(ctx context.Context) []transcribeModel {
	rows, err := s.DB.Query(ctx,
		`SELECT m.slug, m.price_per_call::float8 FROM models m
		 WHERE m.enabled AND 'transcription' = ANY(m.capabilities) AND `+routeAnySQL+`
		 ORDER BY m.created_at, m.slug`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []transcribeModel
	for rows.Next() {
		var m transcribeModel
		if rows.Scan(&m.Slug, &m.Price) == nil {
			out = append(out, m)
		}
	}
	return out
}

// transcribe 把音频转发给具备 transcription 能力的模型，返回 {"text": "..."}。
func (s *Server) transcribe(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	if s.featureDenied(w, ctx, c.UserID, c.OrgID, "transcribe") {
		return
	}
	if !s.riskGate(w, r, "chat", c.UserID, "") {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxAudioSize+1<<20)
	f, hdr, err := r.FormFile("file")
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) || strings.Contains(err.Error(), "request body too large") {
			writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "音频不能超过 25MB")
			return
		}
		writeErr(w, http.StatusBadRequest, "file.invalid", "请用 multipart 上传 file 字段（音频，不超过 25MB）")
		return
	}
	defer f.Close()
	audio, err := io.ReadAll(io.LimitReader(f, maxAudioSize+1))
	if err != nil || len(audio) > maxAudioSize {
		writeErr(w, http.StatusRequestEntityTooLarge, "file.too_large", "音频不能超过 25MB")
		return
	}
	if len(audio) == 0 {
		writeErr(w, http.StatusBadRequest, "file.invalid", "音频为空")
		return
	}
	lang := strings.TrimSpace(r.FormValue("language"))
	if lang != "" && !langRe.MatchString(lang) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "language 应为 ISO 语言代码，如 zh 或 en")
		return
	}
	upName, upMime, fmtMsg, ferr := audioFormat(hdr.Filename, hdr.Header.Get("Content-Type"), audio)
	if ferr != nil {
		writeErr(w, http.StatusBadRequest, "transcribe.unsupported_format", fmtMsg)
		return
	}

	// 第一个套餐允许使用的听写模型
	cands := s.transcribeModels(ctx)
	if len(cands) == 0 {
		writeErr(w, http.StatusNotFound, "transcribe.unavailable", "管理员尚未配置语音听写模型")
		return
	}
	m, routes := s.pickAudioModel(ctx, cands, c.UserID, c.OrgID, "transcribe", "")
	if m == nil {
		writeErr(w, http.StatusForbidden, "model.not_in_plan", "当前套餐不包含语音听写")
		return
	}
	if ok, retry := s.limiter.allow(spaceKeyOf(c.UserID, c.OrgID), s.planRPM(ctx, c.UserID, c.OrgID)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
		return
	}
	var costM int64
	if m.Price > 0 {
		costM = max(1, microOf(m.Price)) // 价格按“每次请求”计
		if s.gateWrite(w, ctx, c.UserID, c.OrgID, costM) {
			return
		}
	}

	started := time.Now()
	var text string
	var ref upRef
	used, err := s.runAudioFallback(ctx, "transcribe", c.UserID, c.OrgID, cands, m, routes, func(mm *transcribeModel, rc routeCand, apiKey string) error {
		cp := *mm
		cp.Upstream, cp.BaseURL = rc.Upstream, rc.BaseURL
		t, ids, e := forwardTranscription(ctx, &cp, apiKey, upName, upMime, audio, lang)
		if e == nil {
			text = t
			ref = upRef{ChannelID: rc.ChannelID, Model: rc.Upstream, RequestIDs: strings.Join(ids, "|")}
		}
		return e
	})
	if err != nil {
		if audioUserFault(err) {
			writeErr(w, http.StatusBadRequest, "transcribe.bad_audio", msgBadAudio)
		} else if errors.Is(err, netguard.ErrBlocked) {
			writeErr(w, http.StatusServiceUnavailable, "transcribe.unavailable", msgPrivateNet)
		} else {
			writeErr(w, http.StatusServiceUnavailable, "transcribe.unavailable", msgTranscribeDown)
		}
		return
	}
	if used.Slug != m.Slug { // 回退成功：按实际使用的模型计费
		costM = 0
		if used.Price > 0 {
			costM = max(1, microOf(used.Price))
		}
	}
	ref.Scene = "audio"
	s.settleUp(context.WithoutCancel(ctx), c.OrgID, c.UserID, "", used.Slug, usageCounts{}, costM, time.Since(started), "done", ref)
	writeJSON(w, http.StatusOK, map[string]string{"text": text})
}

func forwardTranscription(ctx context.Context, m *transcribeModel, apiKey, name, mime string, audio []byte, lang string) (string, []string, error) {
	body, ids, err := transcriptionRequest(ctx, m, apiKey, name, mime, audio, lang, nil)
	if err != nil {
		return "", nil, err
	}
	var out struct {
		Text *string `json:"text"`
	}
	if json.Unmarshal(body, &out) != nil || out.Text == nil {
		return "", nil, errors.New("上游返回的内容无法解析")
	}
	return strings.TrimSpace(*out.Text), ids, nil
}

// transcriptionRequest 发一次 /audio/transcriptions（multipart），返回 200 的响应体与上游请求 ID；非 200 返回 *gateway.UpstreamError。
// extra 是额外的表单字段（视频转写用 response_format=verbose_json 取句级时间戳）。
func transcriptionRequest(ctx context.Context, m *transcribeModel, apiKey, name, mime string, audio []byte, lang string, extra map[string]string) ([]byte, []string, error) {
	if vertexAudioEndpoint(m) {
		return vertexDictation(ctx, m, apiKey, mime, audio, lang, extra["response_format"] == "verbose_json")
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="file"; filename="`+strings.NewReplacer(`"`, "", "\r", "", "\n", "").Replace(name)+`"`)
	if mime == "" {
		mime = "application/octet-stream"
	}
	h.Set("Content-Type", mime)
	pw, _ := mw.CreatePart(h)
	_, _ = pw.Write(audio)
	_ = mw.WriteField("model", m.Upstream)
	if lang != "" {
		_ = mw.WriteField("language", lang)
	}
	for k, v := range extra {
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()

	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.BaseURL, "/")+"/audio/transcriptions", &buf)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := gateway.Client().Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, nil, &gateway.UpstreamError{Status: resp.StatusCode, Body: strings.TrimSpace(string(body))}
	}
	return body, gateway.RequestIDsOf(resp.Header), nil
}
