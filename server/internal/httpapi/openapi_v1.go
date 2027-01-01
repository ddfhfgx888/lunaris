package httpapi

import (
	"bufio"
	"bytes"
	"context"
	crand "crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 开放 API：OpenAI 兼容端点，用个人 API Key 或代理令牌（见 agent_tokens.go）调用，额度与网页端共用。
//
// /v1/chat/completions 不再是纯透传，而是与对话路径（chat_gen.go）共用同一套上游兼容处理（api/CHANGES.md §65）：
//   - 并行 tool_calls 归一化（§48）：流式时就地改写增量（gateway.ToolStream），非流式时用 normalizeToolCallsPrefix；
//   - Claude 路线工具结果之后的轮次改走非流式（§49），在本地合成 SSE 分片并在等待期间发心跳；
//   - 兼容代理常用参数：stream_options.include_usage、tool_choice、parallel_tool_calls、max_completion_tokens 别名、
//     reasoning_effort（按模型思考配置换算）、developer 角色；响应 usage 统一为 OpenAI 写法并带缓存 token；错误为 OpenAI 格式。

func newToken() string {
	b := make([]byte, 24)
	_, _ = crand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func hashAPIKey(k string) string {
	sum := sha256.Sum256([]byte(k))
	return hex.EncodeToString(sum[:])
}

type keyInfo struct {
	UserID, OrgID string
	Models        []string
	// Source：api（个人 API Key）| agent（代理令牌）
	Source string
	// 以下只有代理令牌才有：令牌 id、绑定的对话、本令牌累计金额上限（微单位，0 = 不另设上限）
	AgentTokenID, ChatID string
	CapMicro             int64
}
type keyCtx struct{}

func (s *Server) requireAPIKey(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if ok && strings.HasPrefix(tok, agentTokenPrefix) {
			s.requireAgentToken(next, w, r, tok)
			return
		}
		if !ok || !strings.HasPrefix(tok, "lx-") {
			oaiErr(w, http.StatusUnauthorized, "invalid_api_key", "缺少或无效的 API Key")
			return
		}
		k := keyInfo{Source: "api"}
		err := s.DB.QueryRow(r.Context(),
			`UPDATE api_keys SET last_used_at=now() FROM users u
			 WHERE key_hash=$1 AND revoked_at IS NULL AND (expires_at IS NULL OR expires_at>now()) AND u.id=api_keys.user_id AND u.status='active'
			   AND ` + activeMember("api_keys") + `
			 RETURNING api_keys.user_id, api_keys.org_id, api_keys.model_whitelist`, hashAPIKey(tok)).Scan(&k.UserID, &k.OrgID, &k.Models)
		if err != nil {
			oaiErr(w, http.StatusUnauthorized, "invalid_api_key", "API Key 无效、已过期或已撤销")
			return
		}
		if !s.teamAccessOK(r.Context(), k.UserID, k.OrgID) {
			oaiErr(w, http.StatusUnauthorized, "invalid_api_key", "API Key 所属的团队已不可用，或你已不是该团队成员")
			return
		}
		if s.teamLocked(r.Context(), k.OrgID) {
			oaiErr(w, http.StatusForbidden, codeTeamPlanRequired, msgTeamPlanRequired)
			return
		}
		ctx, done, ok := s.trackKeyUser(w, r, k.UserID)
		if !ok {
			return
		}
		defer done()
		r = r.WithContext(ctx)
		if !s.planGate(r.Context(), k.UserID, k.OrgID).feature("apiAccess") {
			oaiErr(w, http.StatusForbidden, "plan.feature_disabled", "当前套餐不包含"+featureLabel("apiAccess"))
			return
		}
		// 编码代理用个人 API Key 调用时可以自报来源（只影响用量记录里的 source 标记）
		if strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Lunaris-Source")), "agent") {
			k.Source = "agent"
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), keyCtx{}, &k)))
	})
}

// activeMember 是“密钥的主人仍是它所属空间的有效成员”的 SQL 条件：移出团队（或团队停用）后，旧密钥不能再记到团队账上。
func activeMember(t string) string {
	return `EXISTS(SELECT 1 FROM org_members m JOIN organizations o ON o.id=m.org_id WHERE m.org_id=` + t + `.org_id AND m.user_id=` + t + `.user_id AND m.status='active' AND o.status='active')`
}

// trackKeyUser 登记这次调用，使停用账号能立即中断它；登记后复查一次账号状态，避免与停用操作擦肩而过。
func (s *Server) trackKeyUser(w http.ResponseWriter, r *http.Request, userID string) (context.Context, func(), bool) {
	ctx, done := s.live.track(r.Context(), userID)
	if a, err := s.accountState(ctx, userID); err != nil || a.Status != "active" {
		done()
		oaiErr(w, http.StatusUnauthorized, "invalid_api_key", "API Key 无效、已过期或已撤销")
		return nil, nil, false
	}
	return ctx, done, true
}

// oaiErrType 按 HTTP 状态给出 OpenAI 风格的 error.type。
func oaiErrType(status int, code string) string {
	switch {
	case code == "insufficient_credits" || status == http.StatusPaymentRequired:
		return "insufficient_quota"
	case status == http.StatusUnauthorized:
		return "authentication_error"
	case status == http.StatusForbidden:
		return "permission_error"
	case status == http.StatusNotFound:
		return "invalid_request_error"
	case status == http.StatusTooManyRequests:
		return "rate_limit_error"
	case status >= 500:
		return "api_error"
	}
	return "invalid_request_error"
}

// oaiErr 写 OpenAI 格式的错误：{"error":{"message","type","param","code"}}。
func oaiErr(w http.ResponseWriter, status int, code, msg string) {
	oaiErrParam(w, status, code, msg, "")
}

func oaiErrParam(w http.ResponseWriter, status int, code, msg, param string) {
	writeJSON(w, status, map[string]any{"error": oaiErrBody(status, code, msg, param)})
}

func oaiErrBody(status int, code, msg, param string) map[string]any {
	var p any
	if param != "" {
		p = param
	}
	return map[string]any{"message": msg, "type": oaiErrType(status, code), "param": p, "code": code}
}

// v1PurposeInput 从开放 API 的请求体判定用途：带工具且同一轮里已有多轮工具调用、或输入很长时按 code，其余按 chat。
func v1PurposeInput(body map[string]any) purposeInput {
	in := purposeInput{API: true}
	if t, ok := body["tools"].([]any); ok && len(t) > 0 {
		in.HasTools = true
	}
	msgs, _ := body["messages"].([]any)
	for _, m := range msgs { // 文本按字数、图片按固定值估算（不按 base64 长度）
		mm, _ := m.(map[string]any)
		switch c := mm["content"].(type) {
		case string:
			in.EstInputTokens += estimateTextTokens(c)
		case []any:
			for _, p := range c {
				if pm, ok := p.(map[string]any); ok {
					in.EstInputTokens += partTokens(pm)
				}
			}
		}
		if tc, ok := mm["tool_calls"]; ok {
			b, _ := json.Marshal(tc)
			in.EstInputTokens += len(b) / 4
		}
		in.EstInputTokens += 4
	}
	for i := len(msgs) - 1; i >= 0; i-- { // 最后一条用户消息之后的工具轮数
		m, _ := msgs[i].(map[string]any)
		if m == nil {
			continue
		}
		role, _ := m["role"].(string)
		if role == "user" {
			if t, ok := m["content"].(string); ok {
				in.UserText = t
			}
			break
		}
		if tc, ok := m["tool_calls"].([]any); role == "assistant" && ok && len(tc) > 0 {
			in.ToolRoundsDone++
		}
	}
	return in
}

func keyOf(r *http.Request) *keyInfo { return r.Context().Value(keyCtx{}).(*keyInfo) }

// v1Account：GET /v1/account —— 为 Lunaris Code CLI 提供只读账号与百分比配额概览（不暴露任何原始金额或管理权限）。
func (s *Server) v1Account(w http.ResponseWriter, r *http.Request) {
	ctx, k := r.Context(), keyOf(r)
	var email, name string
	_ = s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,'') FROM users WHERE id=$1`, k.UserID).Scan(&email, &name)
	brand := "Lunaris"
	var brandRaw json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='brand'`).Scan(&brandRaw) == nil {
		var bm struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(brandRaw, &bm) == nil && strings.TrimSpace(bm.Name) != "" {
			brand = strings.TrimSpace(bm.Name)
		}
	}
	g := s.planGate(ctx, k.UserID, k.OrgID)
	planName := "Free"
	if g.planRow != nil && strings.TrimSpace(g.planRow.Name) != "" {
		planName = g.planRow.Name
	}
	q := s.quotaOf(ctx, k.UserID, g)
	winJSON := func(ws windowStat) map[string]any {
		usedPct, remPct := 0.0, 100.0
		if ws.LimitMicro > 0 {
			usedPct = min(100, float64(ws.UsedMicro)*100/float64(ws.LimitMicro))
			remPct = max(0, 100-usedPct)
		}
		return map[string]any{
			"window":       ws.Name,
			"unlimited":    ws.LimitMicro == 0,
			"usedPct":      usedPct,
			"remainingPct": remPct,
			"exceeded":     ws.exceeded(),
			"resetAt":      ws.ResetAt,
			"boostPercent": ws.BoostPercent,
			"boostUntil":   ws.BonusUntil,
		}
	}
	prefs := s.userPrefsMap(ctx, k.UserID)
	codeEngine, _ := prefs["codeEngine"].(string)
	if codeEngine == "" {
		codeEngine = "opencode"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"brand":               brand,
		"email":               email,
		"name":                name,
		"plan":                planName,
		"codeEngine":          codeEngine,
		"autoApprovalAllowed": s.autoApprovalAllowed(ctx),
		"quota": map[string]any{
			"limited": q.Limited,
			"w5":      winJSON(q.W5),
			"w7":      winJSON(q.W7),
		},
	})
}

func (s *Server) v1Models(w http.ResponseWriter, r *http.Request) {
	k := keyOf(r)
	rows, err := s.DB.Query(r.Context(),
		`SELECT `+modelCols+` FROM models m WHERE m.enabled AND `+modelAllowedSQL+` AND `+routeUsableSQL+` ORDER BY m.slug`,
		nullIfEmpty(s.planIDFor(r.Context(), k.UserID, k.OrgID)), nullIfEmpty(k.OrgID))
	if err != nil {
		oaiErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var ms []*modelInfo
	for rows.Next() {
		if m, err := scanModel(rows); err == nil {
			ms = append(ms, m)
		}
	}
	rows.Close()
	data := []map[string]any{}
	for _, m := range ms {
		if slices.ContainsFunc(m.Caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) }) {
			continue // 听写 / 朗读 / 绘图等非对话模型不能用 chat/completions
		}
		if (len(k.Models) == 0 || slices.Contains(k.Models, m.Slug)) && s.modelAllowed(r.Context(), k.UserID, k.OrgID, m.Slug) {
			data = append(data, v1ModelJSON(m))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": data})
}

// v1ModelJSON：OpenAI 的 id / object / owned_by，外加编码代理生成模型配置需要的可选字段（未知字段客户端忽略即可）。
func v1ModelJSON(m *modelInfo) map[string]any {
	out := map[string]any{"id": m.Slug, "object": "model", "owned_by": "lunaris", "name": m.DisplayName,
		"capabilities": m.Caps, "input_modalities": m.Modalities}
	if m.ContextWindow > 0 {
		out["context_length"] = m.ContextWindow
	}
	if m.MaxOutput > 0 {
		out["max_output_tokens"] = m.MaxOutput
	}
	if rc := m.reasoning(); rc.Type != "none" {
		out["reasoning"] = map[string]any{"levels": rc.levelIDs(), "default": rc.Default}
	}
	return out
}

// v1NormalizeBody 处理代理常用参数的兼容（就地修改）：
//   - max_completion_tokens 是 max_tokens 的别名：统一为 max_tokens（与对话路径发给上游的写法一致），并夹到模型上限；
//   - 没有 tools 时去掉 tool_choice / parallel_tool_calls（部分上游会因此报错）；
//   - developer 角色改为 system（不少 OpenAI 兼容上游不认 developer）；
//   - reasoning_effort：模型配置了思考档位且参数写法不是 reasoning_effort 时，按档位换算（如 thinking.budget_tokens）；其余原样透传；
//   - temperature / top_p 夹到模型允许范围内。
// v1DroppedParams 是会改变实际模型、供应商或附加收费的上游参数：按模型定价计费时不会算进去，所以不转发。
// 供应商偏好由管理员在渠道里设置。
var v1DroppedParams = []string{"models", "route", "provider", "plugins", "service_tier", "speed", "web_search_options", "preset"}

func v1NormalizeBody(body map[string]any, mi *modelInfo) {
	for _, k := range v1DroppedParams {
		delete(body, k)
	}
	if ts, ok := body["tools"].([]any); ok { // 只保留由调用方自己执行的工具；上游代为执行的（联网搜索等）另外收费
		body["tools"] = slices.DeleteFunc(slices.Clone(ts), func(t any) bool {
			m, _ := t.(map[string]any)
			typ, has := m["type"].(string)
			return has && typ != "function" && typ != "custom"
		})
	}
	if v, ok := body["max_completion_tokens"].(float64); ok {
		if cur, has := body["max_tokens"].(float64); !has || v < cur {
			body["max_tokens"] = v
		}
		delete(body, "max_completion_tokens")
	}
	if v, ok := body["max_tokens"].(float64); ok {
		if n := mi.clampMaxTokens(int(v)); n > 0 {
			body["max_tokens"] = n
		} else {
			delete(body, "max_tokens")
		}
	}
	if t, _ := body["tools"].([]any); len(t) == 0 {
		delete(body, "tools")
		delete(body, "tool_choice")
		delete(body, "parallel_tool_calls")
	}
	if msgs, ok := body["messages"].([]any); ok {
		for _, m := range msgs {
			if mm, _ := m.(map[string]any); mm != nil && mm["role"] == "developer" {
				mm["role"] = "system"
			}
		}
	}
	if eff, ok := body["reasoning_effort"].(string); ok {
		if rc := mi.reasoning(); rc.Type != "none" && rc.Param != "reasoning_effort" {
			if p, used := rc.param(eff); used && p != nil {
				delete(body, "reasoning_effort")
				gateway.ApplyReasoning(body, p)
			}
		}
	}
	if v, ok := body["temperature"].(float64); ok {
		body["temperature"] = *mi.clampTemp(&v)
	}
	if v, ok := body["top_p"].(float64); ok {
		body["top_p"] = *mi.clampTopP(&v)
	}
}

// v1LastIsTool：请求的最后一条消息是不是工具结果（Claude 路线据此改走非流式，见 claude_nostream.go）。
func v1LastIsTool(body map[string]any) bool {
	msgs, _ := body["messages"].([]any)
	if len(msgs) == 0 {
		return false
	}
	m, _ := msgs[len(msgs)-1].(map[string]any)
	return m != nil && m["role"] == "tool"
}

// v1Usage 把上游 usage 统一成 OpenAI 写法（就地修改，保留其它字段）：prompt_tokens 为全部输入（含缓存读写），
// prompt_tokens_details.cached_tokens 为缓存命中，cache_write_tokens 为写入缓存（有才给）。数值与计费口径一致。
func v1Usage(um map[string]any, u usageCounts) {
	um["prompt_tokens"], um["completion_tokens"], um["total_tokens"] = u.In, u.Out, u.In+u.Out
	d, _ := um["prompt_tokens_details"].(map[string]any)
	if d == nil {
		d = map[string]any{}
	}
	d["cached_tokens"] = u.Cached
	if u.CacheWrite > 0 {
		d["cache_write_tokens"] = u.CacheWrite
	}
	um["prompt_tokens_details"] = d
}

// v1Writer 是流式响应的写出口：第一次写入（含心跳）时才发响应头，心跳协程与主流程共用，加锁。
type v1Writer struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	fl      http.Flusher
	started bool
}

func (v *v1Writer) beginLocked() {
	if v.started {
		return
	}
	v.started = true
	h := v.w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	v.w.WriteHeader(http.StatusOK)
}

func (v *v1Writer) write(s string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.beginLocked()
	_, _ = io.WriteString(v.w, s)
	if v.fl != nil {
		v.fl.Flush()
	}
}

func (v *v1Writer) data(obj any) {
	b, _ := json.Marshal(obj)
	v.write("data: " + string(b) + "\n\n")
}

func (v *v1Writer) isStarted() bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.started
}

// fail：还没开始输出时写 HTTP 错误；已经开始（心跳或分片）时在流里写 OpenAI 风格的 error 分片并结束。
func (v *v1Writer) fail(status int, code, msg string, retryAfter int) {
	if !v.isStarted() {
		if retryAfter > 0 {
			v.w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		}
		oaiErr(v.w, status, code, msg)
		return
	}
	v.data(map[string]any{"error": oaiErrBody(status, code, msg, "")})
	v.write("data: [DONE]\n\n")
}

// keepAlive 在等待上游期间每隔 sseKeepAliveEvery 写一行 SSE 注释（标准解析器忽略），返回停止函数。
func (v *v1Writer) keepAlive(ctx context.Context) func() {
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		t := time.NewTicker(sseKeepAliveEvery)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-t.C:
				v.write(": ping\n\n")
			}
		}
	}()
	return func() { close(done); wg.Wait() }
}

// upstreamErrMsg 从上游的错误响应里取可读的说明（OpenAI 风格 error.message 或 message），取不到时给通用说明。
// 认证 / 额度类错误和夹带密钥的原文说的是渠道自己的账号，只给通用说明。
func upstreamErrMsg(raw []byte, status int) string {
	var e struct {
		Error   json.RawMessage `json:"error"`
		Message string          `json:"message"`
	}
	msg := ""
	if json.Unmarshal(raw, &e) == nil {
		var inner struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(e.Error, &inner) == nil && inner.Message != "" {
			msg = inner.Message
		} else if s := ""; json.Unmarshal(e.Error, &s) == nil && s != "" {
			msg = s
		} else {
			msg = e.Message
		}
	}
	if account := status == http.StatusUnauthorized || status == http.StatusPaymentRequired || status == http.StatusForbidden; account || strings.TrimSpace(msg) == "" || errSecretRe.MatchString(msg) {
		return fmt.Sprintf("上游拒绝了请求（HTTP %d）", status)
	}
	return trunc(strings.TrimSpace(msg), 500)
}

// v1CleanError 把 200 响应 / 流分片里上游的 error 对象换成可以给 API 用户看的写法（只留说明与 code）。
func v1CleanError(c map[string]any) {
	raw, _ := json.Marshal(c)
	status := http.StatusBadGateway
	var code any = "upstream_error"
	if e, _ := c["error"].(map[string]any); e != nil {
		switch x := e["code"].(type) {
		case float64:
			status, code = int(x), x
		case string:
			if x != "" && len(x) <= 64 && !errSecretRe.MatchString(x) {
				code = x
			}
		}
	}
	log.Printf("[上游] /v1 响应内错误：%s", trunc(scrubSecretsForLog(string(raw)), 300))
	c["error"] = map[string]any{"message": upstreamErrMsg(raw, status), "type": "upstream_error", "code": code, "param": nil}
}

func v1UserPromptText(messages []any) string {
	var b strings.Builder
	for _, raw := range messages {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if role, _ := m["role"].(string); role != "user" {
			continue
		}
		switch c := m["content"].(type) {
		case string:
			if c != "" {
				b.WriteString(c)
				b.WriteByte('\n')
			}
		case []any:
			for _, part := range c {
				pm, ok := part.(map[string]any)
				if !ok {
					continue
				}
				if tp, _ := pm["type"].(string); tp == "text" {
					if tx, _ := pm["text"].(string); tx != "" {
						b.WriteString(tx)
						b.WriteByte('\n')
					}
				}
			}
		}
	}
	return b.String()
}

func (s *Server) v1Chat(w http.ResponseWriter, r *http.Request) {
	k := keyOf(r)
	ctx := r.Context()
	r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
	var body map[string]any
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		oaiErr(w, http.StatusBadRequest, "invalid_request", "请求体不是有效的 JSON")
		return
	}
	msgs, _ := body["messages"].([]any)
	if !s.riskGate(w, r, "chat", k.UserID, v1UserPromptText(msgs)) {
		return
	}
	if len(msgs) == 0 {
		oaiErrParam(w, http.StatusBadRequest, "invalid_request", "messages 不能为空", "messages")
		return
	}
	slug, _ := body["model"].(string)
	mi, err := s.loadModel(ctx, slug)
	if err != nil {
		oaiErrParam(w, http.StatusNotFound, "model_not_found", "模型不存在或不可用", "model")
		return
	}
	cands, err := s.resolveRoutes(ctx, slug, k.UserID, k.OrgID)
	if err != nil || len(cands) == 0 {
		oaiErrParam(w, http.StatusNotFound, "model_not_found", "模型不存在或不可用", "model")
		return
	}
	// /v1/chat/completions 是 OpenAI 协议的原样透传：只能走 OpenAI 兼容渠道（含 OpenRouter）。Gemini / Anthropic / Vertex / Azure / Bedrock 原生渠道只服务站内对话
	if cands = openaiWireCands(cands); len(cands) == 0 {
		oaiErrParam(w, http.StatusNotImplemented, "provider_unsupported", "该模型只配置了原生协议渠道（Gemini / Anthropic / Vertex / Azure / Bedrock），暂不支持通过 /v1 开放接口调用", "model")
		return
	}
	price := mi.Price
	if (len(k.Models) > 0 && !slices.Contains(k.Models, slug)) || !s.modelAllowed(ctx, k.UserID, k.OrgID, slug) || mi.restricted(s.planIDFor(ctx, k.UserID, k.OrgID), k.OrgID) {
		oaiErrParam(w, http.StatusForbidden, "model_not_allowed", "该 Key 或当前套餐不可使用此模型", "model")
		return
	}
	if ok, retry := s.limiter.allow(spaceKeyOf(k.UserID, k.OrgID), s.planRPM(ctx, k.UserID, k.OrgID)); !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		oaiErr(w, http.StatusTooManyRequests, "rate_limited", "请求过于频繁")
		return
	}
	if !price.free() {
		if ge := s.billGate(ctx, k.UserID, k.OrgID, 0); ge != nil {
			ge.oai(w)
			return
		}
		if k.AgentTokenID != "" && k.CapMicro > 0 { // 代理令牌自己的累计金额上限
			if spent := s.agentTokenSpent(ctx, k.AgentTokenID); spent >= k.CapMicro {
				oaiErr(w, http.StatusTooManyRequests, "agent_token.cap_reached", fmt.Sprintf("该代理令牌的额度上限（%.2f %s）已用完，请重新签发", amtOf(k.CapMicro), s.currencyOf(ctx)))
				return
			}
		}
	}
	g := s.planGate(ctx, k.UserID, k.OrgID)
	concKey := g.spaceKey(k.UserID)
	if lim := g.concurrencyLimit(); !s.conc.acquire(concKey, lim) {
		oaiErr(w, http.StatusTooManyRequests, "plan.concurrency", fmt.Sprintf("当前套餐最多同时进行 %d 个生成", lim))
		return
	}
	defer s.conc.release(concKey)

	clientStream, _ := body["stream"].(bool)
	includeUsage := false
	if so, ok := body["stream_options"].(map[string]any); ok {
		includeUsage, _ = so["include_usage"].(bool)
	}
	v1NormalizeBody(body, mi)
	nsAfterTools := s.claudeNoStreamAfterTools(ctx)
	lastTool := v1LastIsTool(body)
	idPrefix := "call_" + newToken()[:8]

	vw := &v1Writer{w: w}
	vw.fl, _ = w.(http.Flusher)
	stopKA := func() {}
	if clientStream {
		stopKA = vw.keepAlive(ctx)
	}

	started := time.Now()
	// 还没向客户端写任何内容之前，网络错误 / 5xx / 429 自动换下一条路由
	var resp *http.Response
	var usedCand routeCand
	upStream := false
	pin := v1PurposeInput(body)
	cands, lineID := s.auxRoutes(ctx, cands, slug, k.UserID, k.OrgID, pin)
	purpose, purposeReason := s.purposeOf(ctx, pin)
	err = s.tryRoutes(ctx, cands, func(c routeCand, apiKey string) error {
		// 上游是否流式：客户端要流式、模型支持流式、且不是“Claude 路线 + 工具结果之后的轮次”（§49）
		st := clientStream && mi.Streaming && !(nsAfterTools && lastTool && isClaudeUpstream(c.Upstream))
		b2 := maps.Clone(body)
		b2["model"] = c.Upstream
		b2["stream"] = st
		if st {
			so, _ := body["stream_options"].(map[string]any)
			so = maps.Clone(so)
			if so == nil {
				so = map[string]any{}
			}
			so["include_usage"] = true // 计费需要 usage；客户端没要时转发前去掉
			b2["stream_options"] = so
		} else {
			delete(b2, "stream_options")
		}
		if c.UpstreamType == upOpenRouter { // provider 偏好；不加 usage.include（花费不透传给 API 用户）
			if pb := providerBody(mergeProvider(c.Extra.Provider, c.RouteProvider)); pb != nil {
				b2["provider"] = pb
			}
		}
		payload, _ := json.Marshal(b2)
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.BaseURL, "/")+"/chat/completions", bytes.NewReader(payload))
		if c.UpstreamType == upOpenRouter {
			for k, v := range openRouterHeaders(c.Extra) {
				req.Header.Set(k, v)
			}
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		hc := gateway.Client()
		if !st {
			hc = gateway.ClientNoStream()
		}
		rsp, e := hc.Do(req)
		if e != nil {
			return e
		}
		if rsp.StatusCode == http.StatusTooManyRequests || rsp.StatusCode >= 500 {
			bb, _ := io.ReadAll(io.LimitReader(rsp.Body, 2048))
			rsp.Body.Close()
			return &gateway.UpstreamError{Status: rsp.StatusCode, Body: strings.TrimSpace(string(bb))}
		}
		resp, usedCand, upStream = rsp, c, st
		return nil
	})
	if err != nil {
		stopKA()
		if ctx.Err() != nil {
			return
		}
		var ue *gateway.UpstreamError
		if errors.As(err, &ue) && ue.Status == http.StatusTooManyRequests {
			vw.fail(http.StatusTooManyRequests, "upstream_rate_limited", "上游繁忙，请稍后重试", 5)
			return
		}
		if errors.Is(err, netguard.ErrBlocked) {
			vw.fail(http.StatusBadGateway, "upstream_error", msgPrivateNet, 0)
			return
		}
		vw.fail(http.StatusBadGateway, "upstream_error", "上游请求失败", 0)
		return
	}
	defer resp.Body.Close()

	var used usageCounts
	var upCost *float64 // OpenRouter 的 usage.cost：记为上游实际花费，但不透传给 API 用户
	isOR := usedCand.UpstreamType == upOpenRouter
	takeUsage := func(um map[string]any) {
		ub, _ := json.Marshal(um)
		if u := gateway.ParseUsage(ub); u != nil {
			used = usageCounts{In: u.Input, Out: u.Output, Cached: u.CachedInput, CacheWrite: u.CacheWrite}
			if isOR {
				upCost = u.Cost
			}
			v1Usage(um, used)
		}
		if isOR {
			delete(um, "cost")
			delete(um, "cost_details")
			delete(um, "is_byok")
		}
	}
	status := "done"
	var got strings.Builder // 上游给出的正文、思考与工具参数，没有用量时据此估算
	bodyID := "" // 响应体 id：响应头没有请求 ID 时作为请求 ID 候选（OpenRouter 凭它查 /generation 补读实际花费）
	settle := func() {
		if ctx.Err() != nil && status == "done" {
			status = "stopped"
		}
		if used.In+used.Out == 0 { // 没收到用量（对方提前断开，或上游不给）：已经转发了内容就按字数估算
			if got.Len() == 0 {
				return
			}
			used = usageCounts{In: v1EstimateInput(body), Out: estimateTextTokens(got.String())}
		}
		rids := gateway.RequestIDsOf(resp.Header)
		if len(rids) == 0 && bodyID != "" {
			rids = []string{bodyID}
		}
		s.settleUp(context.WithoutCancel(ctx), k.OrgID, k.UserID, k.ChatID, slug, used, costMicro(used, price), time.Since(started), status,
			upRef{ChannelID: usedCand.ChannelID, Model: usedCand.Upstream, RequestIDs: strings.Join(rids, "|"), CostUSD: upCost,
				RouteGroupID: lineID, Source: k.Source, AgentTokenID: k.AgentTokenID, Purpose: purpose, PurposeReason: purposeReason})
	}
	if resp.StatusCode != http.StatusOK {
		stopKA()
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		vw.fail(resp.StatusCode, "upstream_error", upstreamErrMsg(raw, resp.StatusCode), 0)
		return
	}
	if !upStream {
		raw, rerr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		stopKA()
		if rerr != nil {
			status = "error"
			vw.fail(http.StatusBadGateway, "upstream_error", "读取上游响应失败", 0)
			return
		}
		s.v1Whole(vw, raw, slug, idPrefix, clientStream, includeUsage, takeUsage, &got)
		var top struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(raw, &top) == nil {
			bodyID = gateway.BodyID(top.ID)
		}
		settle()
		return
	}
	stopKA()
	ok, bid := s.v1Relay(ctx, vw, resp.Body, slug, idPrefix, includeUsage, takeUsage, &got)
	if !ok {
		status = "error"
	}
	bodyID = bid
	settle()
}

// v1CollectDelta 把一个流式分片里的正文、思考与工具参数记到 got（只用来在没有用量时估算）。
func v1CollectDelta(got *strings.Builder, delta map[string]any) {
	for _, k := range []string{"content", "reasoning_content", "reasoning"} {
		if t, _ := delta[k].(string); t != "" {
			got.WriteString(t)
			if k != "content" {
				break // reasoning_content 与 reasoning 是同一段内容的两种写法
			}
		}
	}
	tcs, _ := delta["tool_calls"].([]any)
	for _, tc := range tcs {
		m, _ := tc.(map[string]any)
		f, _ := m["function"].(map[string]any)
		name, _ := f["name"].(string)
		args, _ := f["arguments"].(string)
		got.WriteString(name + args)
	}
}

const v1ImageTokens = 300 // 估算时一张图片 / 一个附件折算的 token

// v1EstimateInput 估算 /v1 请求体的输入 token：消息文字与工具定义；图片、文件等不按 base64 长度算。
func v1EstimateInput(body map[string]any) int {
	n := 0
	msgs, _ := body["messages"].([]any)
	for _, x := range msgs {
		m, _ := x.(map[string]any)
		switch c := m["content"].(type) {
		case string:
			n += estimateTextTokens(c)
		case []any:
			for _, p := range c {
				pm, _ := p.(map[string]any)
				if t, ok := pm["text"].(string); ok {
					n += estimateTextTokens(t)
				} else {
					n += v1ImageTokens
				}
			}
		}
		if tc := m["tool_calls"]; tc != nil {
			b, _ := json.Marshal(tc)
			n += estimateTextTokens(string(b))
		}
	}
	if t := body["tools"]; t != nil {
		b, _ := json.Marshal(t)
		n += estimateTextTokens(string(b))
	}
	return max(1, n)
}

// v1Whole 处理非流式的上游响应：归一化工具调用（§48）与 usage，客户端要流式时合成 SSE 分片（§49）。
func (s *Server) v1Whole(vw *v1Writer, raw []byte, slug, idPrefix string, clientStream, includeUsage bool, takeUsage func(map[string]any), got *strings.Builder) {
	var generic map[string]any
	if json.Unmarshal(raw, &generic) != nil {
		if clientStream {
			vw.fail(http.StatusBadGateway, "upstream_error", "上游返回的内容无法解析", 0)
			return
		}
		vw.w.Header().Set("Content-Type", "application/json")
		vw.w.WriteHeader(http.StatusOK)
		_, _ = vw.w.Write(raw)
		return
	}
	um, _ := generic["usage"].(map[string]any)
	if um != nil {
		takeUsage(um)
	}
	generic["model"] = slug
	if generic["error"] != nil {
		v1CleanError(generic)
	}
	evs, perr := gateway.ParseResponse(raw)
	var text, reasoning string
	var calls []gateway.ToolCall
	for _, e := range evs {
		text += e.Text
		reasoning += e.Reasoning
		if len(e.ToolCalls) > 0 {
			calls = e.ToolCalls
		}
	}
	got.WriteString(text + reasoning)
	for _, c := range calls {
		got.WriteString(c.Function.Name + c.Function.Arguments)
	}
	calls = normalizeToolCallsPrefix(calls, idPrefix)
	finish := "stop"
	if ch, _ := generic["choices"].([]any); len(ch) > 0 {
		if c0, _ := ch[0].(map[string]any); c0 != nil {
			if fr, _ := c0["finish_reason"].(string); fr != "" {
				finish = fr
			}
			if len(calls) > 0 && finish == "stop" {
				finish = "tool_calls"
			}
			c0["finish_reason"] = finish
			if msg, _ := c0["message"].(map[string]any); msg != nil && len(calls) > 0 {
				msg["tool_calls"] = calls
			}
		}
	}
	if !clientStream {
		writeJSON(vw.w, http.StatusOK, generic)
		return
	}
	if perr != nil {
		vw.fail(http.StatusBadGateway, "upstream_error", "上游返回的内容无法解析", 0)
		return
	}
	id, _ := generic["id"].(string)
	if id == "" {
		id = "chatcmpl-" + newToken()[:16]
	}
	created, ok := generic["created"].(float64)
	if !ok {
		created = float64(time.Now().Unix())
	}
	chunk := func(delta map[string]any, fin any) map[string]any {
		return map[string]any{"id": id, "object": "chat.completion.chunk", "created": int64(created), "model": slug,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": fin}}}
	}
	vw.data(chunk(map[string]any{"role": "assistant", "content": ""}, nil))
	if reasoning != "" {
		vw.data(chunk(map[string]any{"reasoning_content": reasoning}, nil))
	}
	if text != "" {
		vw.data(chunk(map[string]any{"content": text}, nil))
	}
	if len(calls) > 0 {
		tcs := make([]any, 0, len(calls))
		for i, c := range calls {
			tcs = append(tcs, map[string]any{"index": i, "id": c.ID, "type": "function",
				"function": map[string]any{"name": c.Function.Name, "arguments": c.Function.Arguments}})
		}
		vw.data(chunk(map[string]any{"tool_calls": tcs}, nil))
	}
	vw.data(chunk(map[string]any{}, finish))
	if includeUsage && um != nil {
		vw.data(map[string]any{"id": id, "object": "chat.completion.chunk", "created": int64(created), "model": slug, "choices": []any{}, "usage": um})
	}
	vw.write("data: [DONE]\n\n")
}

// v1Relay 转发上游的流式响应：tool_calls 增量就地归一化（§48）、结束前给空参数补 "{}"、
// finish_reason 在有工具调用时改为 tool_calls、usage 统一写法并按客户端的 include_usage 决定是否转发。返回 false 表示上游流出错。
// 第二个返回值是上游响应体里的 id（OpenRouter 的 generation id），响应头没有请求 ID 时用来补查实际花费。
func (s *Server) v1Relay(ctx context.Context, vw *v1Writer, body io.Reader, slug, idPrefix string, includeUsage bool, takeUsage func(map[string]any), got *strings.Builder) (bool, string) {
	ts := gateway.NewToolStream(idPrefix)
	fillArgs := func() []any {
		var out []any
		for _, i := range ts.EmptyArgs() {
			out = append(out, map[string]any{"index": i, "function": map[string]any{"arguments": "{}"}})
		}
		ts.MarkFilled()
		return out
	}
	finished, ok := false, true
	var lastID string
	sc := bufio.NewScanner(body)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		data, isData := strings.CutPrefix(sc.Text(), "data:")
		if !isData {
			continue // 空行、注释、event: 行：由我们自己重新分帧
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break
		}
		var c map[string]any
		if json.Unmarshal([]byte(data), &c) != nil {
			vw.write("data: " + data + "\n\n")
			continue
		}
		if _, isErr := c["error"]; isErr {
			ok = false
			v1CleanError(c)
			vw.data(c)
			continue
		}
		if id, _ := c["id"].(string); id != "" {
			lastID = id
		}
		um, hasUsage := c["usage"].(map[string]any)
		if hasUsage {
			takeUsage(um)
		}
		choices, _ := c["choices"].([]any)
		if len(choices) > 0 {
			if ch0, _ := choices[0].(map[string]any); ch0 != nil {
				delta, _ := ch0["delta"].(map[string]any)
				if delta != nil {
					v1CollectDelta(got, delta)
					if tcs, has := delta["tool_calls"].([]any); has {
						if nt := ts.Rewrite(tcs); len(nt) > 0 {
							delta["tool_calls"] = nt
						} else {
							delete(delta, "tool_calls")
						}
					}
				}
				if fr, _ := ch0["finish_reason"].(string); fr != "" {
					finished = true
					if fill := fillArgs(); len(fill) > 0 {
						if delta == nil {
							delta = map[string]any{}
							ch0["delta"] = delta
						}
						old, _ := delta["tool_calls"].([]any)
						delta["tool_calls"] = append(old, fill...)
					}
					if ts.Len() > 0 && fr == "stop" {
						ch0["finish_reason"] = "tool_calls"
					}
				}
			}
		}
		if _, has := c["model"]; has {
			c["model"] = slug
		}
		if hasUsage && !includeUsage {
			if len(choices) == 0 {
				continue // 只有 usage 的分片：客户端没要 usage 就不转发
			}
			delete(c, "usage")
		}
		vw.data(c)
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		vw.data(map[string]any{"error": oaiErrBody(http.StatusBadGateway, "upstream_error", "上游连接中断", "")})
		ok = false
	}
	if !finished && ts.Len() > 0 { // 上游没给 finish_reason：补齐空参数并以 tool_calls 结束
		delta := map[string]any{}
		if fill := fillArgs(); len(fill) > 0 {
			delta["tool_calls"] = fill
		}
		vw.data(map[string]any{"id": lastID, "object": "chat.completion.chunk", "model": slug,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": "tool_calls"}}})
	}
	vw.write("data: [DONE]\n\n")
	return ok, gateway.BodyID(lastID)
}
