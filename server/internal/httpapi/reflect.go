package httpapi

import (
	"context"
	"encoding/json"
	"fmt"

	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 回顾（Reflect）：读取一段时间内我的对话标题与最近消息摘要，让模型写一篇 Markdown 回顾并保存。

type reflectModel struct {
	Slug  string
	Cands []routeCand
	Price modelPrice
}

// pickReflectModelBy：指定了 model 就用它，否则取第一个当前套餐允许、非听写 / 朗读专用的模型。
func (s *Server) pickReflectModelBy(ctx context.Context, uid, want string) *reflectModel {
	var orgID string
	if c, _ := ctx.Value(ctxKey{}).(*auth.Claims); c != nil {
		orgID = c.OrgID
	}
	rows, err := s.DB.Query(ctx,
		`SELECT m.slug, m.price_input_per_m::float8, m.price_output_per_m::float8, m.price_cache_read_per_m::float8, m.price_cache_write_per_m::float8 FROM models m
		 WHERE m.enabled AND `+routeAnySQL+` AND NOT (m.capabilities && `+nonChatCapsSQL+`)
		 ORDER BY m.created_at, m.slug`)
	if err != nil {
		return nil
	}
	var all []*reflectModel
	for rows.Next() {
		m := &reflectModel{}
		if rows.Scan(&m.Slug, &m.Price.In, &m.Price.Out, &m.Price.CacheRead, &m.Price.CacheWrite) == nil {
			all = append(all, m)
		}
	}
	rows.Close()
	for _, m := range all {
		if want != "" && want != m.Slug || !s.modelAllowed(ctx, uid, orgID, m.Slug) {
			continue
		}
		if mi, err := s.loadModel(ctx, m.Slug); err != nil || mi.restricted(s.planIDFor(ctx, uid, orgID), orgID) {
			continue
		}
		if cands, err := s.resolveRoutes(ctx, m.Slug, uid, orgID); err == nil && len(cands) > 0 {
			m.Cands = cands
			return m
		}
	}
	return nil
}

func snippet(v json.RawMessage, n int) string {
	var c struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(v, &c)
	return truncate(c.Text, n)
}

func (s *Server) reflect(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Period string `json:"period"`
		Model  string `json:"model"`
	}
	if !decode(w, r, &in) {
		return
	}
	days, label := 0, ""
	switch in.Period {
	case "week":
		days, label = 7, "本周"
	case "month":
		days, label = 30, "本月"
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "period 只能是 week 或 month")
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	m := s.pickReflectModel(ctx, c.UserID, in.Model)
	if m == nil {
		writeErr(w, http.StatusServiceUnavailable, "reflect.no_model", "没有可用的模型，请联系管理员配置，或检查当前套餐是否包含该模型")
		return
	}
	end := time.Now()
	start := end.AddDate(0, 0, -days)

	rows, err := s.DB.Query(ctx,
		`SELECT id, title FROM chats WHERE user_id=$1 AND org_id=$2 AND mode='chat' AND NOT is_temporary AND updated_at>=$3 ORDER BY updated_at DESC LIMIT 40`,
		c.UserID, c.OrgID, start)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type chatBrief struct{ id, title string }
	var chats []chatBrief
	for rows.Next() {
		var b chatBrief
		if rows.Scan(&b.id, &b.title) == nil {
			chats = append(chats, b)
		}
	}
	rows.Close()
	if len(chats) == 0 {
		writeErr(w, http.StatusBadRequest, "reflect.empty", "这段时间里没有对话，没有可回顾的内容")
		return
	}
	var sb strings.Builder
	for i, ch := range chats {
		title := ch.title
		if title == "" {
			title = "（未命名）"
		}
		fmt.Fprintf(&sb, "%d. 《%s》\n", i+1, title)
		mr, err := s.DB.Query(ctx,
			`SELECT role, content FROM messages WHERE chat_id=$1 AND role IN ('user','assistant') AND status IN ('done','stopped') AND created_at>=$2 ORDER BY created_at DESC LIMIT 4`, ch.id, start)
		if err != nil {
			continue
		}
		var lines []string
		for mr.Next() {
			var role string
			var content json.RawMessage
			if mr.Scan(&role, &content) == nil {
				who := "我"
				if role == "assistant" {
					who = "AI"
				}
				if t := snippet(content, 160); t != "" {
					lines = append([]string{"   " + who + "：" + t}, lines...)
				}
			}
		}
		mr.Close()
		sb.WriteString(strings.Join(lines, "\n") + "\n")
		if sb.Len() > 24000 {
			break
		}
	}

	if ok, retry := s.limiter.allow(spaceKeyOf(c.UserID, c.OrgID), s.planRPM(ctx, c.UserID, c.OrgID)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
		return
	}
	if !m.Price.free() && s.gateWrite(w, ctx, c.UserID, c.OrgID, 0) {
		return
	}
	period := fmt.Sprintf("%s ~ %s", start.Format("2006-01-02"), end.Format("2006-01-02"))
	msgs := []gateway.Message{
		{Role: "system", Content: "你是一位细心的个人助理，帮用户回顾他与 AI 的对话。只根据给出的材料写，不要编造；用 Markdown 输出，包含：做了什么（按主题归纳）、值得记住的结论、可能的后续事项。语气平实，300 到 800 字。"},
		{Role: "user", Content: fmt.Sprintf("请为我写一篇%s回顾（%s）。以下是这段时间的对话（标题与最近的消息摘要）：\n\n%s", label, period, sb.String())},
	}
	gctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	events := make(chan gateway.Event, 16)
	started := time.Now()
	routes, lineID := s.auxRoutes(ctx, m.Cands, m.Slug, c.UserID, c.OrgID, purposeInput{Internal: "reflect"})
	go s.streamRouted(gctx, routes, func(c routeCand, apiKey string) gateway.Request {
		return gateway.Request{BaseURL: c.BaseURL, APIKey: apiKey, Model: c.Upstream, Messages: msgs}
	}, events)
	var text strings.Builder
	inTok, outTok, usageSeen := 0, 0, false
	cachedTok, cacheWriteTok := 0, 0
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
		text.WriteString(e.Text)
	}
	content := strings.TrimSpace(text.String())
	if genErr != nil || content == "" {
		msg := "模型没有返回内容"
		if genErr != nil {
			msg = friendlyUpstreamError(genErr, "回顾", "")
		}
		writeErr(w, http.StatusBadGateway, "reflect.failed", "生成回顾失败："+msg)
		return
	}
	bg := context.WithoutCancel(ctx)
	if !usageSeen {
		outTok = len([]rune(content)) / 4
		inTok = len([]rune(sb.String())) / 4
	}
	u := usageCounts{In: inTok, Out: outTok, Cached: cachedTok, CacheWrite: cacheWriteTok}
	ref := withLine(upc.ref(), lineID)
	ref.Purpose, ref.PurposeReason = s.purposeOf(ctx, purposeInput{Internal: "reflect"})
	ref.Scene = "title_summary"
	s.settleUp(bg, c.OrgID, c.UserID, "", m.Slug, u, costMicro(u, m.Price), time.Since(started), "done", ref)
	title := fmt.Sprintf("%s回顾 %s", label, period)
	var id string
	var created time.Time
	if err := s.DB.QueryRow(bg,
		`INSERT INTO reflections (user_id,org_id,period,range_start,range_end,title,content,model_slug) VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING id, created_at`,
		c.UserID, c.OrgID, in.Period, start, end, title, content, m.Slug).Scan(&id, &created); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "period": in.Period, "rangeStart": start, "rangeEnd": end, "title": title, "content": content, "model": m.Slug, "createdAt": created})
}

func (s *Server) listReflections(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	c := claimsOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT id, period, range_start, range_end, title, content, model_slug, created_at FROM reflections WHERE user_id=$1 AND org_id=$2 ORDER BY created_at DESC LIMIT $3`, c.UserID, c.OrgID, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, period, title, content, model string
		var rs, re, at time.Time
		if rows.Scan(&id, &period, &rs, &re, &title, &content, &model, &at) == nil {
			out = append(out, map[string]any{"id": id, "period": period, "rangeStart": rs, "rangeEnd": re, "title": title, "content": content, "model": model, "createdAt": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) deleteReflection(w http.ResponseWriter, r *http.Request) {
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM reflections WHERE id::text=$1 AND user_id=$2`, chi.URLParam(r, "id"), claimsOf(r).UserID)
	w.WriteHeader(http.StatusNoContent)
}
