package httpapi

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 自动起标题：只有明确配置了“标题生成”默认模型（用户、套餐或平台任一级）才会调用模型；
// 没配置时仍用首条消息截取，不额外花费。
//
// 思考型模型的坑：思考与正文共用 max_tokens，旧实现只给 40 个 token，推理模型把预算全花在思考上，正文为空 → 静默回退截取。
// 现在：显式关闭思考（模型有“关闭”档 / 思考预算型发 thinking.disabled），关不掉的取最低档并放宽 max_tokens；
// 正文为空或失败时再试一次（第二次加大预算）；失败写服务端日志（模型、渠道、原因，不含对话内容）。
var (
	titleTimeout     = 15 * time.Second // 单次尝试
	titleTotalBudget = 25 * time.Second // 含重试的总时长
	titleWait        = 3 * time.Second  // message.end 最多等这么久；没等到就先用首句，标题生成好后再更新
)

// titleFor 起标题：很快就好的直接返回；慢的先返回空串（pending=true），在后台生成完再写入对话。
func (s *Server) titleFor(ctx context.Context, uid, orgID, chatID, chatModel, userText, reply, fallback string) (title string, pending bool) {
	ctx = context.WithoutCancel(ctx)
	done := make(chan string, 1)
	late := make(chan struct{})
	go func() {
		t := s.generateTitle(ctx, uid, orgID, chatID, chatModel, userText, reply)
		done <- t
		select {
		case <-late:
			<-done
			if t != "" { // 期间用户自己改过名字就不动
				for range 2 { // 首句可能还没写进对话，没更新到就再试一次
					if tag, err := s.DB.Exec(ctx, `UPDATE chats SET title=$2 WHERE id=$1 AND title=$3`, chatID, t, fallback); err != nil || tag.RowsAffected() > 0 {
						break
					}
					time.Sleep(2 * time.Second)
				}
			}
		case <-ctx.Done():
		case <-time.After(titleTotalBudget):
		}
	}()
	select {
	case t := <-done:
		return t, false
	case <-time.After(titleWait):
		close(late)
		return "", true
	}
}

const titleSystemPrompt = "为下面这段对话起一个简短的标题：不超过 12 个字，用对话所用的语言，不要引号、句号和“标题”二字，只输出标题本身。"

func cleanTitle(t string) string {
	// 有的模型把思考写在正文的 <think>…</think> 里：只取其后的部分
	if i := strings.LastIndex(t, "</think>"); i >= 0 {
		t = t[i+len("</think>"):]
	} else if strings.HasPrefix(strings.TrimSpace(t), "<think>") {
		return "" // 思考没写完就被截断了
	}
	t = strings.TrimSpace(t)
	if i := strings.IndexAny(t, "\r\n"); i >= 0 {
		t = t[:i]
	}
	t = strings.Trim(t, " \t\"'“”‘’「」『』《》。.!！*#")
	t = strings.TrimPrefix(strings.TrimPrefix(t, "标题："), "标题:")
	r := []rune(t)
	if len(r) > 30 {
		r = r[:30]
	}
	return strings.TrimSpace(string(r))
}

// titleReasoning 为标题请求挑思考参数：有“关闭”档（toggle false / 预算 0 / effort none）就用它；
// 思考预算型没有关闭档时发 thinking.disabled；强度型关不掉时取最低档。thinking 表示关不掉、仍可能思考（需要放宽 max_tokens）。
func titleReasoning(mi *modelInfo) (p *gateway.ReasoningParam, thinking bool) {
	rc := mi.reasoning()
	if rc.Type == "none" {
		return nil, false
	}
	for _, l := range rc.Levels {
		if pp, used := rc.param(l.ID); pp != nil && !used {
			return pp, false
		}
	}
	if rc.Type == "budget" || rc.Param == "thinking_budget" {
		return &gateway.ReasoningParam{Param: "extra_body_merge", Value: map[string]any{"thinking": map[string]any{"type": "disabled"}}}, false
	}
	for _, want := range []string{"minimal", "none", "low"} {
		if rc.level(want) != nil {
			pp, _ := rc.param(want)
			return pp, true
		}
	}
	if len(rc.Levels) > 0 {
		pp, _ := rc.param(rc.Levels[0].ID)
		return pp, true
	}
	return nil, true
}

// titleRun 是一次标题生成（含重试）的结果；Reason 非空表示失败（不含对话内容，可写日志 / 返回给管理员）。
type titleRun struct {
	Model, Source            string
	ChannelID, ChannelName   string
	Upstream                 string
	Title                    string
	Reason                   string
	Attempts                 int
	ReasoningChars, RawChars int
	MaxTokens                []int
	Latency                  time.Duration
	usage                    usageCounts
	usageSeen                bool
	ref                      upRef
	price                    modelPrice
}

// runTitle 用指定模型给一段对话起标题（不扣费、不写库），供 generateTitle 与诊断接口共用。
func (s *Server) runTitle(ctx context.Context, uid, orgID, slug, userText, reply string) (res titleRun) {
	res = titleRun{Model: slug}
	started := time.Now()
	defer func() { res.Latency = time.Since(started) }()
	m := s.pickReflectModelBy(ctx, uid, slug)
	if m == nil {
		res.Reason = "模型没有对该用户可用的路由（未启用 / 套餐或组织限制 / 渠道停用）"
		return res
	}
	res.price = m.Price
	mi, err := s.loadModel(ctx, slug)
	if err != nil {
		res.Reason = "模型不存在或未启用"
		return res
	}
	q, a := []rune(strings.TrimSpace(userText)), []rune(strings.TrimSpace(reply))
	if len(q) > 400 {
		q = q[:400]
	}
	if len(a) > 300 {
		a = a[:300]
	}
	msgs := []gateway.Message{
		{Role: "system", Content: titleSystemPrompt},
		{Role: "user", Content: fmt.Sprintf("用户：%s\n助手：%s", string(q), string(a))},
	}
	rp, thinking := titleReasoning(mi)
	maxTok := 200
	if thinking {
		maxTok = 2048
	}
	routes, lineID := s.auxRoutes(ctx, m.Cands, m.Slug, uid, orgID, purposeInput{Internal: "title"})
	res.ref.RouteGroupID = lineID
	deadline, cancelAll := context.WithTimeout(ctx, titleTotalBudget)
	defer cancelAll()
	var upc upCollector
	for attempt := 1; attempt <= 2; attempt++ {
		if deadline.Err() != nil {
			break
		}
		res.Attempts = attempt
		res.MaxTokens = append(res.MaxTokens, maxTok)
		text, reasoningN, finish, err := s.titleAttempt(deadline, routes, msgs, rp, maxTok, &upc, &res)
		res.ReasoningChars += reasoningN
		res.RawChars = len([]rune(text))
		if err == nil {
			if t := cleanTitle(text); t != "" {
				res.Title, res.Reason = t, ""
				break
			}
		}
		switch {
		case err != nil && errors.Is(err, context.DeadlineExceeded):
			res.Reason = fmt.Sprintf("超时（单次 %s）", titleTimeout)
		case err != nil:
			res.Reason = "上游错误：" + trunc(err.Error(), 200)
		case reasoningN > 0 || finish == "length":
			res.Reason = fmt.Sprintf("正文为空：思考占满了 max_tokens=%d（finish_reason=%s，思考 %d 字）", maxTok, cmpOr(finish, "—"), reasoningN)
			maxTok = 4096 // 第二次加大预算
		default:
			res.Reason = "模型没有返回标题文字（finish_reason=" + cmpOr(finish, "—") + "）"
		}
		var ue *gateway.UpstreamError
		if err != nil && errors.As(err, &ue) && !gateway.IsRetryable(err) {
			break // 4xx（参数 / 鉴权问题）：重试也不会成功
		}
	}
	if deadline.Err() != nil && res.Title == "" && res.Reason == "" {
		res.Reason = fmt.Sprintf("超时（总计 %s）", titleTotalBudget)
	}
	r := upc.ref()
	r.RouteGroupID = lineID
	res.ref = r
	res.ChannelID, res.Upstream = r.ChannelID, r.Model
	for _, c := range m.Cands {
		if c.ChannelID == r.ChannelID {
			res.ChannelName = c.ChannelName
			break
		}
	}
	if res.ChannelID == "" && len(routes) > 0 { // 全部失败时没有事件带渠道：报告首选的那条
		res.ChannelID, res.ChannelName, res.Upstream = routes[0].ChannelID, routes[0].ChannelName, routes[0].Upstream
	}
	return res
}

// titleAttempt 发一次标题请求，返回正文、思考字数与 finish_reason。
func (s *Server) titleAttempt(ctx context.Context, routes []routeCand, msgs []gateway.Message, rp *gateway.ReasoningParam, maxTok int, upc *upCollector, res *titleRun) (string, int, string, error) {
	gctx, cancel := context.WithTimeout(ctx, titleTimeout)
	defer cancel()
	events := make(chan gateway.Event, 16)
	go s.streamRouted(gctx, routes, func(c routeCand, apiKey string) gateway.Request {
		return gateway.Request{BaseURL: c.BaseURL, APIKey: apiKey, Model: c.Upstream, Messages: msgs, MaxTokens: maxTok, Reasoning: rp}
	}, events)
	var sb strings.Builder
	reasoningN, finish := 0, ""
	var err error
	for e := range events { // 读到通道关闭为止，避免路由协程阻塞
		upc.add(e)
		if e.Err != nil && err == nil {
			err = e.Err
		}
		if e.Usage != nil {
			res.usageSeen = true
			res.usage.In += e.Usage.Input
			res.usage.Out += e.Usage.Output
			res.usage.Cached += e.Usage.CachedInput
			res.usage.CacheWrite += e.Usage.CacheWrite
		}
		if e.FinishReason != "" {
			finish = e.FinishReason
		}
		reasoningN += len([]rune(e.Reasoning))
		sb.WriteString(e.Text)
	}
	if errors.Is(gctx.Err(), context.DeadlineExceeded) && strings.TrimSpace(sb.String()) == "" {
		err = context.DeadlineExceeded
	}
	return sb.String(), reasoningN, finish, err
}

// chatModel 是本轮回复实际使用的模型：没有配置“标题生成”默认模型且 TitleFollowChatModel 打开时用它起标题（不向用户扣费）。
func (s *Server) generateTitle(ctx context.Context, uid, orgID, chatID, chatModel, userText, reply string) string {
	slug, src := s.resolveDefaultModelSource(ctx, uid, "title")
	implicit := slug == "" || src == "fallback"
	if implicit {
		if !s.TitleFollowChatModel || chatModel == "" {
			return ""
		}
		slug = chatModel
	}
	res := s.runTitle(ctx, uid, orgID, slug, userText, reply)
	if res.Title == "" {
		log.Printf("标题生成失败（回退为首句截取）：模型 %s 渠道 %s 上游 %s 尝试 %d 次 耗时 %s 原因：%s",
			slug, cmpOr(res.ChannelName, "—"), cmpOr(res.Upstream, "—"), res.Attempts, res.Latency.Round(time.Millisecond), res.Reason)
	}
	if res.usageSeen || res.Title != "" {
		u := res.usage
		if !res.usageSeen {
			u = usageCounts{In: (len([]rune(userText)) + len([]rune(reply))) / 3, Out: len([]rune(res.Title))}
		}
		ref := res.ref
		ref.Purpose, ref.PurposeReason = s.purposeOf(ctx, purposeInput{Internal: "title"})
		ref.Scene = "title_summary"
		cost := costMicro(u, res.price)
		if implicit { // 用户没有要求这次调用：只记用量，不扣费
			cost = 0
		}
		s.settleUp(context.WithoutCancel(ctx), orgID, uid, chatID, slug, u, cost, res.Latency, "done", ref)
	}
	return res.Title
}

// POST /platform/diagnostics/title {model?}：用一段样例对话试跑标题生成（管理员调试用，不扣费、不写用量）。
// 不传 model 时按当前管理员账号解析“标题生成”默认模型；没有配置时 configured=false（线上会回退为首句截取），仍用回退模型试跑以便排查。
func (s *Server) diagnoseTitle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Model    string `json:"model"`
		UserText string `json:"userText"`
		Reply    string `json:"reply"`
	}
	if r.ContentLength != 0 && !decode(w, r, &in) {
		return
	}
	c := claimsOf(r)
	ctx := r.Context()
	slug, src := strings.TrimSpace(in.Model), "request"
	if slug == "" {
		slug, src = s.resolveDefaultModelSource(ctx, c.UserID, "title")
	}
	out := map[string]any{"model": slug, "source": src, "configured": src != "fallback"}
	if slug == "" {
		out["ok"], out["reason"] = false, "没有可用的模型"
		writeJSON(w, http.StatusOK, out)
		return
	}
	userText := cmpOr(strings.TrimSpace(in.UserText), "帮我写一封邮件，向客户解释发货延迟两天的原因，并表示歉意。")
	reply := cmpOr(strings.TrimSpace(in.Reply), "好的，下面是一封措辞得体的致歉邮件：尊敬的客户，您好！由于近期物流高峰，您的订单将延迟两天送达……")
	res := s.runTitle(ctx, c.UserID, c.OrgID, slug, userText, reply)
	out["ok"] = res.Title != ""
	out["title"], out["reason"] = res.Title, res.Reason
	out["channelId"], out["channelName"], out["upstream"] = res.ChannelID, res.ChannelName, res.Upstream
	out["latencyMs"], out["attempts"], out["maxTokens"] = res.Latency.Milliseconds(), res.Attempts, res.MaxTokens
	out["reasoningChars"], out["rawChars"] = res.ReasoningChars, res.RawChars
	out["usage"] = map[string]int{"inputTokens": res.usage.In, "outputTokens": res.usage.Out}
	if src == "fallback" {
		out["note"] = "当前没有配置“标题生成”默认模型（用户 / 套餐 / 平台都没选），线上不会调用模型，标题为首句截取；这里用回退模型试跑仅供排查"
		if s.TitleFollowChatModel {
			out["note"] = "当前没有配置“标题生成”默认模型（用户 / 套餐 / 平台都没选），线上会用每次对话所选的模型起标题（不向用户扣费）；这里用回退模型试跑仅供排查"
		}
	}
	writeJSON(w, http.StatusOK, out)
}
