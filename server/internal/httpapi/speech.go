package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

const maxSpeechChars = 4000

var voiceRe = regexp.MustCompile(`^[A-Za-z0-9_.:-]{1,64}$`)

// speechConfigured：至少有一个启用、渠道可用且具备 tts 能力的模型。
func (s *Server) speechConfigured(ctx context.Context) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM models m WHERE m.enabled AND 'tts' = ANY(m.capabilities) AND `+routeAnySQL+`)`).Scan(&ok)
	return ok
}

// speechModels 按渠道优先级返回可用于朗读的模型（结构与听写相同）。
func (s *Server) speechModels(ctx context.Context) []transcribeModel {
	rows, err := s.DB.Query(ctx,
		`SELECT m.slug, m.price_per_call::float8 FROM models m
		 WHERE m.enabled AND 'tts' = ANY(m.capabilities) AND `+routeAnySQL+`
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

// speech：POST /speech {text, voice?, model?} → audio/mpeg 流。价格按“每次请求”的金额计（取模型 price_per_call）。
func (s *Server) speech(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	if s.featureDenied(w, ctx, c.UserID, c.OrgID, "speech") {
		return
	}
	var in struct {
		Text  string `json:"text"`
		Voice string `json:"voice"`
		Model string `json:"model"`
	}
	if !decode(w, r, &in) {
		return
	}
	in.Text = strings.TrimSpace(in.Text)
	if !s.riskGate(w, r, "chat", c.UserID, in.Text) {
		return
	}
	if in.Text == "" || utf8.RuneCountInString(in.Text) > maxSpeechChars {
		writeErr(w, http.StatusBadRequest, "request.invalid", "text 不能为空，且不超过 4000 字")
		return
	}
	if in.Voice != "" && !voiceRe.MatchString(in.Voice) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "voice 只能含字母、数字和 _.:-，最长 64")
		return
	}
	if in.Voice == "" {
		var pv *string
		_ = s.DB.QueryRow(ctx, `SELECT preferences->>'voice' FROM users WHERE id=$1`, c.UserID).Scan(&pv)
		if pv != nil && voiceRe.MatchString(*pv) {
			in.Voice = *pv
		}
	}
	if in.Voice == "" {
		in.Voice = "alloy"
	}
	cands := s.speechModels(ctx)
	if len(cands) == 0 {
		writeErr(w, http.StatusServiceUnavailable, "speech.not_configured", "管理员尚未配置语音朗读模型")
		return
	}
	m, routes := s.pickAudioModel(ctx, cands, c.UserID, c.OrgID, "speech", in.Model)
	if m == nil {
		writeErr(w, http.StatusForbidden, "model.not_in_plan", "当前套餐不包含语音朗读，或指定的模型不可用")
		return
	}
	if ok, retry := s.limiter.allow(spaceKeyOf(c.UserID, c.OrgID), s.planRPM(ctx, c.UserID, c.OrgID)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
		return
	}
	var costM int64
	if m.Price > 0 {
		costM = max(1, microOf(m.Price))
		if s.gateWrite(w, ctx, c.UserID, c.OrgID, costM) {
			return
		}
	}

	started := time.Now()
	var resp *http.Response
	var ref upRef
	used, err := s.runAudioFallback(ctx, "speech", c.UserID, c.OrgID, cands, m, routes, func(mm *transcribeModel, rc routeCand, apiKey string) error {
		cp := *mm
		cp.Upstream, cp.BaseURL = rc.Upstream, rc.BaseURL
		r, e := forwardSpeech(ctx, &cp, apiKey, in.Text, in.Voice)
		if e == nil {
			resp = r
			ref = upRef{ChannelID: rc.ChannelID, Model: rc.Upstream, RequestIDs: strings.Join(gateway.RequestIDsOf(r.Header), "|")}
		}
		return e
	})
	if err != nil {
		if audioUserFault(err) {
			writeErr(w, http.StatusBadRequest, "speech.invalid_input", msgBadSpeechText)
		} else if errors.Is(err, netguard.ErrBlocked) {
			writeErr(w, http.StatusServiceUnavailable, "speech.unavailable", msgPrivateNet)
		} else {
			writeErr(w, http.StatusServiceUnavailable, "speech.unavailable", msgSpeechDown)
		}
		return
	}
	if used.Slug != m.Slug { // 回退成功：按实际使用的模型计费
		costM = 0
		if used.Price > 0 {
			costM = max(1, microOf(used.Price))
		}
	}
	defer resp.Body.Close()
	h := w.Header()
	h.Set("Content-Type", "audio/mpeg")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	status, sent := "done", false
	buf := make([]byte, 32<<10)
	fl, _ := w.(http.Flusher)
	for {
		n, rerr := resp.Body.Read(buf)
		if n > 0 {
			sent = true
			if _, werr := w.Write(buf[:n]); werr != nil {
				status = "stopped"
				break
			}
			if fl != nil {
				fl.Flush()
			}
		}
		if rerr != nil {
			switch {
			case errors.Is(rerr, io.EOF):
			case ctx.Err() != nil: // 对方中途断开
				status = "stopped"
			default:
				status = "error"
			}
			break
		}
	}
	// 上游按整段文字收费：开始返回音频后，对方听到一半断开也要扣；上游自己中途出错则不扣
	if status == "done" || (status == "stopped" && sent) {
		ref.Scene = "audio"
		s.settleUp(context.WithoutCancel(ctx), c.OrgID, c.UserID, "", used.Slug, usageCounts{In: utf8.RuneCountInString(in.Text) / 4}, costM, time.Since(started), status, ref)
	}
}

func forwardSpeech(ctx context.Context, m *transcribeModel, apiKey, text, voice string) (*http.Response, error) {
	if strings.HasPrefix(m.Upstream, "speech-2.") && strings.Contains(m.BaseURL, "api.openlux.ai") {
		return miniMaxSpeech(ctx, m, apiKey, text, voice)
	}
	body, _ := json.Marshal(map[string]any{"model": m.Upstream, "input": text, "voice": voice, "response_format": "mp3"})
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(m.BaseURL, "/")+"/audio/speech", bytes.NewReader(body))
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := gateway.Client().Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		resp.Body.Close()
		cancel()
		return nil, &gateway.UpstreamError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	resp.Body = &cancelBody{resp.Body, cancel}
	return resp, nil
}

type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelBody) Close() error { c.cancel(); return c.ReadCloser.Close() }
