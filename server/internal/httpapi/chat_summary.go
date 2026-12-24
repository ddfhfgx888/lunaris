package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 对话概要总结：提炼单条对话的核心概览、关键要点、已达成的结论/决定、后续行动项与主题标签，并按当前分支缓存。

type chatSummaryData struct {
	Overview    string   `json:"overview"`
	KeyPoints   []string `json:"keyPoints"`
	Decisions   []string `json:"decisions"`
	ActionItems []string `json:"actionItems"`
	Topics      []string `json:"topics"`
}

func cleanStringList(in []string, maxItems int) []string {
	out := make([]string, 0, min(len(in), maxItems))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		out = append(out, s)
		if len(out) >= maxItems {
			break
		}
	}
	return out
}

func parseChatSummaryOutput(raw string) chatSummaryData {
	var d chatSummaryData
	if json.Unmarshal([]byte(extractJSONObject(raw)), &d) == nil && (strings.TrimSpace(d.Overview) != "" || len(d.KeyPoints) > 0) {
		d.Overview = strings.TrimSpace(d.Overview)
		d.KeyPoints = cleanStringList(d.KeyPoints, 8)
		d.Decisions = cleanStringList(d.Decisions, 6)
		d.ActionItems = cleanStringList(d.ActionItems, 8)
		d.Topics = cleanStringList(d.Topics, 6)
		return d
	}
	// 模型未按 JSON 输出时兜底：直接作为概要正文
	return chatSummaryData{
		Overview:    strings.TrimSpace(raw),
		KeyPoints:   []string{},
		Decisions:   []string{},
		ActionItems: []string{},
		Topics:      []string{},
	}
}

// getChatSummary：返回该对话已缓存的概要；若对话已有新消息则标记 stale=true 提示可一键更新。
func (s *Server) getChatSummary(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	chatID := chi.URLParam(r, "id")
	_, leafID, pathMsgs, ok := s.loadChatActivePath(r.Context(), chatID, c.UserID)
	if !ok {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	var savedLeaf *string
	var msgCount int
	var raw json.RawMessage
	var modelSlug string
	var updatedAt time.Time
	err := s.DB.QueryRow(r.Context(),
		`SELECT leaf_id::text, message_count, summary, model_slug, updated_at
		 FROM chat_summaries WHERE chat_id=$1::uuid AND user_id=$2::uuid`,
		chatID, c.UserID).Scan(&savedLeaf, &msgCount, &raw, &modelSlug, &updatedAt)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"exists": false, "chatId": chatID, "currentMessageCount": len(pathMsgs)})
		return
	}
	var d chatSummaryData
	_ = json.Unmarshal(raw, &d)
	stale := len(pathMsgs) != msgCount || (leafID != "" && deref(savedLeaf) != leafID)
	writeJSON(w, http.StatusOK, map[string]any{
		"exists":              true,
		"chatId":              chatID,
		"overview":            d.Overview,
		"keyPoints":           nonNil(d.KeyPoints),
		"decisions":           nonNil(d.Decisions),
		"actionItems":         nonNil(d.ActionItems),
		"topics":              nonNil(d.Topics),
		"messageCount":        msgCount,
		"currentMessageCount": len(pathMsgs),
		"model":               modelSlug,
		"updatedAt":           updatedAt,
		"stale":               stale,
	})
}

// formatConversationForSummary 把对话整理成适合摘要模型阅读的紧凑文本（超长时保留开头目标与尾部最新进展）。
func formatConversationForSummary(title string, msgs []chatPathMsg, maxRunes int) string {
	var lines []string
	if strings.TrimSpace(title) != "" {
		lines = append(lines, "对话标题："+strings.TrimSpace(title))
	}
	for i, m := range msgs {
		who := "用户"
		if m.Role == "assistant" {
			who = "助手"
		}
		body := m.Text
		if utf8.RuneCountInString(body) > 2200 {
			body = truncate(body, 2200) + "…"
		}
		lines = append(lines, fmt.Sprintf("[%d] %s：%s", i+1, who, body))
	}
	full := strings.Join(lines, "\n\n")
	if utf8.RuneCountInString(full) <= maxRunes {
		return full
	}
	rs := []rune(full)
	head := maxRunes / 3
	tail := maxRunes - head - 40
	return string(rs[:head]) + "\n\n……（中间部分较长已省略）……\n\n" + string(rs[len(rs)-tail:])
}

// generateChatSummary：调用用户“摘要”默认模型生成/刷新当前对话的结构化概要，并落库缓存。
func (s *Server) generateChatSummary(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model string `json:"model"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	chatID := chi.URLParam(r, "id")
	title, leafID, pathMsgs, ok := s.loadChatActivePath(ctx, chatID, c.UserID)
	if !ok {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	if len(pathMsgs) == 0 {
		writeErr(w, http.StatusBadRequest, "summary.empty", "对话里还没有可总结的消息")
		return
	}
	m := s.pickReflectModel(ctx, c.UserID, strings.TrimSpace(in.Model))
	if m == nil {
		writeErr(w, http.StatusServiceUnavailable, "summary.no_model", "没有可用的摘要模型，请检查模型或套餐配置")
		return
	}
	if okLim, retry := s.limiter.allow(spaceKeyOf(c.UserID, c.OrgID), s.planRPM(ctx, c.UserID, c.OrgID)); !okLim {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
		return
	}
	if !m.Price.free() && s.gateWrite(w, ctx, c.UserID, c.OrgID, 0) {
		return
	}

	transcript := formatConversationForSummary(title, pathMsgs, 26000)
	sysPrompt := `你是一位克制、精准的对话概要助手。请阅读下面这段用户与 AI 的对话，提炼出一份高密度的结构化概要。
要求：
1. 只基于对话事实总结，不编造、不废话，语言与对话主语言保持一致（中文为主）。
2. 仅输出一个合法 JSON 对象，不要附加任何解释或 Markdown 围栏，结构严格为：
{
  "overview": "1~2 句核心概览（40~110字），交代背景、核心问题与最终结果",
  "keyPoints": ["关键发现、信息或方案要点（3~6 条，每条简明扼要）"],
  "decisions": ["对话中明确达成的结论或决策（0~4 条，没有则返回空数组）"],
  "actionItems": ["明确提到的下一步待办或建议行动（0~5 条，没有则返回空数组）"],
  "topics": ["2~4 个简短主题标签，每个不超过 8 字"]
}`
	msgs := []gateway.Message{
		{Role: "system", Content: sysPrompt},
		{Role: "user", Content: transcript},
	}
	gctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	events := make(chan gateway.Event, 16)
	started := time.Now()
	routes, lineID := s.auxRoutes(ctx, m.Cands, m.Slug, c.UserID, c.OrgID, purposeInput{Internal: "chat_summary"})
	go s.streamRouted(gctx, routes, func(rc routeCand, apiKey string) gateway.Request {
		return gateway.Request{BaseURL: rc.BaseURL, APIKey: apiKey, Model: rc.Upstream, Messages: msgs}
	}, events)

	var sb strings.Builder
	inTok, outTok, cachedTok, cacheWriteTok := 0, 0, 0, 0
	usageSeen := false
	var genErr error
	var upc upCollector
	for e := range events {
		upc.add(e)
		if e.Err != nil {
			genErr = e.Err
		}
		if e.Usage != nil {
			usageSeen = true
			inTok += e.Usage.Input
			outTok += e.Usage.Output
			cachedTok += e.Usage.CachedInput
			cacheWriteTok += e.Usage.CacheWrite
		}
		sb.WriteString(e.Text)
	}
	raw := strings.TrimSpace(sb.String())
	if genErr != nil || raw == "" {
		msg := "模型没有返回内容"
		if genErr != nil {
			msg = friendlyUpstreamError(genErr, "对话概要", "")
		}
		writeErr(w, http.StatusBadGateway, "summary.failed", "生成对话概要失败："+msg)
		return
	}
	parsed := parseChatSummaryOutput(raw)
	bg := context.WithoutCancel(ctx)
	if !usageSeen {
		inTok = len([]rune(transcript)) / 4
		outTok = len([]rune(raw)) / 4
	}
	u := usageCounts{In: inTok, Out: outTok, Cached: cachedTok, CacheWrite: cacheWriteTok}
	ref := withLine(upc.ref(), lineID)
	ref.Purpose, ref.PurposeReason = s.purposeOf(ctx, purposeInput{Internal: "chat_summary"})
	ref.Scene = "title_summary"
	s.settleUp(bg, c.OrgID, c.UserID, chatID, m.Slug, u, costMicro(u, m.Price), time.Since(started), "done", ref)

	sumJSON, _ := json.Marshal(parsed)
	var updatedAt time.Time
	err := s.DB.QueryRow(bg,
		`INSERT INTO chat_summaries (chat_id, user_id, leaf_id, message_count, summary, model_slug, updated_at)
		 VALUES ($1::uuid, $2::uuid, NULLIF($3,'')::uuid, $4, $5, $6, now())
		 ON CONFLICT (chat_id) DO UPDATE SET
		   leaf_id = EXCLUDED.leaf_id,
		   message_count = EXCLUDED.message_count,
		   summary = EXCLUDED.summary,
		   model_slug = EXCLUDED.model_slug,
		   updated_at = now()
		 RETURNING updated_at`,
		chatID, c.UserID, leafID, len(pathMsgs), sumJSON, m.Slug).Scan(&updatedAt)
	if err != nil {
		updatedAt = time.Now()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"exists":              true,
		"chatId":              chatID,
		"overview":            parsed.Overview,
		"keyPoints":           nonNil(parsed.KeyPoints),
		"decisions":           nonNil(parsed.Decisions),
		"actionItems":         nonNil(parsed.ActionItems),
		"topics":              nonNil(parsed.Topics),
		"messageCount":        len(pathMsgs),
		"currentMessageCount": len(pathMsgs),
		"model":               m.Slug,
		"updatedAt":           updatedAt,
		"stale":               false,
	})
}
