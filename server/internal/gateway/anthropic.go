package gateway

// Anthropic Messages API 原生适配（也用于 Vertex AI 上的 Claude：同一消息格式，只是地址、鉴权与 anthropic_version 不同）。
// 文档依据见 docs/PROVIDERS.md。凭据只来自 Request.APIKey，不记录。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	// AnthropicDefaultBase 是 Anthropic API 的默认地址。
	AnthropicDefaultBase = "https://api.anthropic.com/v1"
	// anthropicDefaultVersion：anthropic-version 头的默认值（可在渠道配置里改）。
	anthropicDefaultVersion = "2023-06-01"
	// vertexAnthropicVersion：Vertex AI 上 Claude 请求体里的 anthropic_version。
	vertexAnthropicVersion = "vertex-2023-10-16"
)

// anthropicThinking 按模型能力表换算 thinking / output_config；返回是否开启了思考。
//   - budget：thinking.type=enabled + budget_tokens（文档：至少 1024、小于 max_tokens）；
//   - adaptive：thinking.type=adaptive + output_config.effort（文档：Claude 4.7 及以后不再接受 enabled）；
//   - 未知模型只在明确给了预算数时才发 enabled，其余不发。
func anthropicThinking(body map[string]any, r Request, maxTokens int) bool {
	p := r.caps().planThinking(r)
	switch p.Mode {
	case "budget":
		budget := p.Budget
		if budget <= 0 {
			return false
		}
		if budget >= maxTokens {
			budget = maxTokens - 1
			if budget < 1024 {
				r.drop("thinking", "max_tokens 太小，放不下至少 1024 的思考预算")
				return false
			}
		}
		body["thinking"] = map[string]any{"type": "enabled", "budget_tokens": budget}
		return true
	case "adaptive":
		body["thinking"] = map[string]any{"type": "adaptive", "display": "summarized"}
		body["output_config"] = map[string]any{"effort": p.Level}
		return true
	}
	return false
}
func anthropicBlocks(content any) []map[string]any {
	var out []map[string]any
	add := func(m map[string]any) {
		switch m["type"] {
		case "text", "input_text":
			if t, _ := m["text"].(string); t != "" {
				out = append(out, map[string]any{"type": "text", "text": t})
			}
		case "image_url", "input_image":
			u := ""
			switch x := m["image_url"].(type) {
			case string:
				u = x
			case map[string]any:
				u, _ = x["url"].(string)
			}
			if mime, data, ok := parseDataURI(u); ok {
				out = append(out, map[string]any{"type": "image", "source": map[string]any{"type": "base64", "media_type": mime, "data": data}})
			} else if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
				out = append(out, map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": u}})
			}
		case "file":
			if fm, ok := m["file"].(map[string]any); ok {
				if fd, _ := fm["file_data"].(string); fd != "" {
					if mime, data, ok := parseDataURI(fd); ok && mime == "application/pdf" {
						out = append(out, map[string]any{"type": "document", "source": map[string]any{"type": "base64", "media_type": mime, "data": data}})
					}
				}
			}
		}
	}
	switch v := content.(type) {
	case string:
		if v != "" {
			out = append(out, map[string]any{"type": "text", "text": v})
		}
	case []map[string]any:
		for _, m := range v {
			add(m)
		}
	case []any:
		for _, it := range v {
			if m, ok := it.(map[string]any); ok {
				add(m)
			}
		}
	}
	return out
}

func anthropicToolInput(args string) any {
	var v any
	if strings.TrimSpace(args) != "" && json.Unmarshal([]byte(args), &v) == nil {
		if _, ok := v.(map[string]any); ok {
			return v
		}
	}
	return map[string]any{}
}

func buildAnthropicBody(r Request, vertex bool) []byte {
	maxTokens := r.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 16000
	}
	var sys []map[string]any
	var msgs []map[string]any
	push := func(role string, blocks []map[string]any) {
		if len(blocks) == 0 {
			return
		}
		if n := len(msgs); n > 0 && msgs[n-1]["role"] == role {
			msgs[n-1]["content"] = append(msgs[n-1]["content"].([]map[string]any), blocks...)
			return
		}
		msgs = append(msgs, map[string]any{"role": role, "content": blocks})
	}
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if t := strings.TrimSpace(extractPlainText(m.Content)); t != "" {
				sys = append(sys, map[string]any{"type": "text", "text": t})
			}
		case "assistant":
			var blocks []map[string]any
			if raw := stateOf(m.State, ProviderAnthropic); raw != nil { // 工具循环里必须原样带回 thinking 块（含签名）
				var tb []map[string]any
				if json.Unmarshal(raw, &tb) == nil {
					blocks = append(blocks, tb...)
				}
			}
			blocks = append(blocks, anthropicBlocks(m.Content)...)
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, map[string]any{"type": "tool_use", "id": SafeToolID(tc.ID), "name": tc.Function.Name, "input": anthropicToolInput(tc.Function.Arguments)})
			}
			push("assistant", blocks)
		case "tool":
			txt := extractPlainText(m.Content)
			if txt == "" {
				txt = "(empty)"
			}
			push("user", []map[string]any{{"type": "tool_result", "tool_use_id": SafeToolID(m.ToolCallID), "content": txt}})
		default:
			blocks := anthropicBlocks(m.Content)
			if len(blocks) == 0 {
				blocks = []map[string]any{{"type": "text", "text": "(empty)"}}
			}
			push("user", blocks)
		}
	}
	if len(msgs) == 0 {
		msgs = append(msgs, map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": " "}}})
	}
	body := map[string]any{"messages": msgs, "max_tokens": maxTokens, "stream": !r.NoStream}
	if !vertex {
		body["model"] = r.Model
	} else {
		body["anthropic_version"] = vertexAnthropicVersion
	}
	if len(sys) > 0 {
		body["system"] = sys
	}
	thinking := anthropicThinking(body, r, maxTokens)
	okTemp, okTopP := r.caps().allowSampling(r, thinking)
	if okTemp {
		body["temperature"] = *r.Temperature
	}
	if okTopP {
		if okTemp { // Anthropic 不允许同时给 temperature 与 top_p：以 temperature 为准
			r.drop("top_p", "已设置 temperature，Anthropic 不接受两者同时出现")
		} else {
			body["top_p"] = *r.TopP
		}
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			schema, _ := t.Parameters.(map[string]any)
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			if _, ok := schema["type"]; !ok {
				schema["type"] = "object"
			}
			tools = append(tools, map[string]any{"name": t.Name, "description": t.Description, "input_schema": schema})
		}
		body["tools"] = tools
	}
	b, _ := json.Marshal(body)
	return b
}

// anthropicErrStatus 把 Anthropic 错误类型换成 HTTP 状态码（流中途的 error 事件没有状态码）。
func anthropicErrStatus(typ string) int {
	switch typ {
	case "invalid_request_error":
		return 400
	case "authentication_error":
		return 401
	case "billing_error":
		return 402
	case "permission_error":
		return 403
	case "not_found_error":
		return 404
	case "request_too_large":
		return 413
	case "rate_limit_error":
		return 429
	case "timeout_error":
		return 504
	case "overloaded_error":
		return 529
	}
	return 500
}

func anthropicStop(s string) string {
	switch s {
	case "end_turn", "stop_sequence", "pause_turn", "":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "max_tokens", "model_context_window_exceeded":
		return "length"
	case "refusal":
		return "content_filter"
	}
	return s
}

type anthropicBlockAcc struct {
	typ       string
	text      string // thinking 文本 / 普通文本
	signature string
	data      string // redacted_thinking
	id, name  string
	args      strings.Builder
}

type anthropicStreamState struct {
	blocks            map[int]*anthropicBlockAcc
	order             []int
	in, out, cr, cw   int
	haveUsage         bool
	stop              string
	needBodyID        bool
	idSeen            string
	respHeaderIDEvent bool
	replay            *thinkingReplay
	started           bool // 已经输出过内容（请求 ID 不算）
}

func (s *anthropicStreamState) usageFrom(u *anthropicUsageJSON) {
	if u == nil {
		return
	}
	s.haveUsage = true
	s.in, s.out, s.cr, s.cw = max(s.in, u.In), max(s.out, u.Out), max(s.cr, u.CR), max(s.cw, u.CW) // message_delta 的 usage 是累计值
}

type anthropicUsageJSON = struct {
	In  int `json:"input_tokens"`
	Out int `json:"output_tokens"`
	CR  int `json:"cache_read_input_tokens"`
	CW  int `json:"cache_creation_input_tokens"`
}

func (s *anthropicStreamState) finish(ctx context.Context, out chan<- Event) {
	// 状态（thinking 块）与工具调用
	var think []map[string]any
	var calls []ToolCall
	for _, i := range s.order {
		b := s.blocks[i]
		switch b.typ {
		case "thinking":
			think = append(think, map[string]any{"type": "thinking", "thinking": b.text, "signature": b.signature})
		case "redacted_thinking":
			think = append(think, map[string]any{"type": "redacted_thinking", "data": b.data})
		case "tool_use":
			tc := ToolCall{ID: b.id, Type: "function"}
			tc.Function.Name = b.name
			tc.Function.Arguments = strings.TrimSpace(b.args.String())
			if tc.Function.Arguments == "" {
				tc.Function.Arguments = "{}"
			}
			calls = append(calls, tc)
		}
	}
	if len(calls) > 0 {
		if st := s.replay.state(think); st != nil {
			out <- Event{State: st}
		}
		out <- Event{ToolCalls: calls}
	}
	if s.haveUsage {
		out <- Event{Usage: &Usage{Input: s.in + s.cr + s.cw, Output: s.out, CachedInput: s.cr, CacheWrite: s.cw}}
	}
	if s.stop != "" {
		out <- Event{FinishReason: anthropicStop(s.stop)}
	}
}

// handleEvent 处理一个 SSE 数据帧；ok 为 false 时应终止。err 非 nil 表示出错时还没有输出内容，由调用方决定重试或上报；否则错误已发出。
func (s *anthropicStreamState) handleEvent(ctx context.Context, data string, out chan<- Event) (ok bool, err error) {
	var ev struct {
		Type    string `json:"type"`
		Index   int    `json:"index"`
		Message struct {
			ID    string              `json:"id"`
			Usage *anthropicUsageJSON `json:"usage"`
		} `json:"message"`
		ContentBlock struct {
			Type      string `json:"type"`
			ID        string `json:"id"`
			Name      string `json:"name"`
			Text      string `json:"text"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
			Data      string `json:"data"`
		} `json:"content_block"`
		Delta struct {
			Type        string `json:"type"`
			Text        string `json:"text"`
			Thinking    string `json:"thinking"`
			Signature   string `json:"signature"`
			PartialJSON string `json:"partial_json"`
			StopReason  string `json:"stop_reason"`
		} `json:"delta"`
		Usage *anthropicUsageJSON `json:"usage"`
		Error *struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(data), &ev) != nil {
		return true, nil
	}
	send := func(e Event) (bool, error) {
		s.started = s.started || !e.IsMeta()
		select {
		case out <- e:
			return true, nil
		case <-ctx.Done():
			return false, nil
		}
	}
	switch ev.Type {
	case "message_start":
		s.usageFrom(ev.Message.Usage)
		if s.needBodyID {
			if id := BodyID(ev.Message.ID); id != "" {
				s.needBodyID = false
				return send(Event{RequestIDs: []string{id}})
			}
		}
	case "content_block_start":
		b := &anthropicBlockAcc{typ: ev.ContentBlock.Type, id: ev.ContentBlock.ID, name: ev.ContentBlock.Name,
			text: ev.ContentBlock.Thinking, signature: ev.ContentBlock.Signature, data: ev.ContentBlock.Data}
		s.blocks[ev.Index] = b
		s.order = append(s.order, ev.Index)
		if ev.ContentBlock.Type == "text" && ev.ContentBlock.Text != "" {
			return send(Event{Text: ev.ContentBlock.Text})
		}
	case "content_block_delta":
		b := s.blocks[ev.Index]
		if b == nil {
			b = &anthropicBlockAcc{typ: "text"}
			s.blocks[ev.Index] = b
			s.order = append(s.order, ev.Index)
		}
		switch ev.Delta.Type {
		case "text_delta":
			return send(Event{Text: ev.Delta.Text})
		case "thinking_delta":
			b.text += ev.Delta.Thinking
			return send(Event{Reasoning: ev.Delta.Thinking, ReasoningSummary: true})
		case "signature_delta":
			b.signature += ev.Delta.Signature
		case "input_json_delta":
			b.args.WriteString(ev.Delta.PartialJSON)
		}
	case "message_delta":
		s.usageFrom(ev.Usage)
		if ev.Delta.StopReason != "" {
			s.stop = ev.Delta.StopReason
		}
	case "error":
		typ, msg := "api_error", "上游流式响应出错"
		if ev.Error != nil {
			typ, msg = ev.Error.Type, ev.Error.Message
		}
		body, _ := json.Marshal(map[string]any{"error": map[string]any{"type": typ, "message": msg}})
		ue := &UpstreamError{Status: anthropicErrStatus(typ), Body: string(body)}
		if !s.started {
			return false, ue
		}
		return send(Event{Err: ue})
	}
	return true, nil
}

func anthropicURL(r Request) string {
	base := strings.TrimRight(strings.TrimSpace(r.BaseURL), "/")
	if base == "" {
		base = AnthropicDefaultBase
	}
	if !strings.Contains(strings.TrimPrefix(strings.TrimPrefix(base, "https://"), "http://"), "/") { // 只填了主机名：补 /v1
		base += "/v1"
	}
	return base + "/messages"
}

// streamAnthropic：Anthropic Messages API。
func streamAnthropic(ctx context.Context, r Request, out chan<- Event) {
	ver := strings.TrimSpace(r.Cfg.AnthropicVersion)
	if ver == "" {
		ver = anthropicDefaultVersion
	}
	runAnthropic(ctx, r, out, anthropicURL(r), false, func(req *http.Request) error {
		req.Header.Set("x-api-key", r.APIKey)
		req.Header.Set("anthropic-version", ver)
		if b := strings.TrimSpace(r.Cfg.AnthropicBeta); b != "" {
			req.Header.Set("anthropic-beta", b)
		}
		return nil
	})
}

func runAnthropic(ctx context.Context, r Request, out chan<- Event, endpoint string, vertex bool, auth func(*http.Request) error) {
	withThinkingReplay(r, ProviderAnthropic, out, func(r Request, replay *thinkingReplay) error {
		return anthropicAttempt(ctx, r, replay, out, endpoint, vertex, auth)
	})
}

// anthropicAttempt 发一次请求。返回非 nil 表示还没有输出内容就失败，错误未发出；开始输出之后的错误直接发到 out。
func anthropicAttempt(ctx context.Context, r Request, replay *thinkingReplay, out chan<- Event, endpoint string, vertex bool, auth func(*http.Request) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buildAnthropicBody(r, vertex)))
	if err != nil {
		return err
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	if err := auth(req); err != nil {
		return err
	}
	hc := client
	if r.NoStream {
		hc = clientNoStream
	}
	resp, err := hc.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &UpstreamError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}
	}
	st := &anthropicStreamState{blocks: map[int]*anthropicBlockAcc{}, needBodyID: true, replay: replay}
	if r.NoStream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if err != nil && ctx.Err() == nil {
			return err
		}
		anthropicWhole(ctx, raw, st, out)
		return nil
	}
	idle := newIdleBody(resp.Body)
	defer idle.stop()
	sc := bufio.NewScanner(idle)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		if ok, err := st.handleEvent(ctx, strings.TrimSpace(strings.TrimPrefix(line, "data:")), out); !ok {
			return err
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		out <- Event{Err: err}
		return nil
	}
	st.finish(ctx, out)
	return nil
}

// anthropicWhole 把非流式的 Message 响应拆成与流式相同的事件。
func anthropicWhole(ctx context.Context, raw []byte, st *anthropicStreamState, out chan<- Event) {
	var m struct {
		ID         string `json:"id"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type      string          `json:"type"`
			Text      string          `json:"text"`
			Thinking  string          `json:"thinking"`
			Signature string          `json:"signature"`
			Data      string          `json:"data"`
			ID        string          `json:"id"`
			Name      string          `json:"name"`
			Input     json.RawMessage `json:"input"`
		} `json:"content"`
		Usage *anthropicUsageJSON `json:"usage"`
	}
	if json.Unmarshal(raw, &m) != nil {
		out <- Event{Err: fmt.Errorf("上游返回的内容无法解析")}
		return
	}
	if id := BodyID(m.ID); id != "" {
		out <- Event{RequestIDs: []string{id}}
	}
	for i, c := range m.Content {
		st.blocks[i] = &anthropicBlockAcc{typ: c.Type, text: c.Thinking, signature: c.Signature, data: c.Data, id: c.ID, name: c.Name}
		st.order = append(st.order, i)
		switch c.Type {
		case "text":
			if c.Text != "" {
				out <- Event{Text: c.Text}
			}
		case "thinking":
			if c.Thinking != "" {
				out <- Event{Reasoning: c.Thinking, ReasoningSummary: true}
			}
		case "tool_use":
			st.blocks[i].args.Write(c.Input)
		}
	}
	st.usageFrom(m.Usage)
	st.stop = m.StopReason
	st.finish(ctx, out)
}
