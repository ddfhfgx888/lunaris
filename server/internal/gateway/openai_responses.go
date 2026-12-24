package gateway

// OpenAI Responses API 适配器（POST {base}/responses），用于直连 OpenAI / Azure 的新模型：
// 部分模型的函数工具只能走 /responses（见 modelcaps.json 的 api 字段）。第三方 OpenAI 兼容端点永远不会被“自动”切到这里。
//
// 官方文档（2026-12-22 联网查阅，未实测）：
//   https://developers.openai.com/api/docs/guides/reasoning
//   https://learn.microsoft.com/en-us/azure/foundry/openai/reference （Azure v1 路由 /openai/v1/responses）
//
// 要点：
//   - store:false，思考项要 include reasoning.encrypted_content，连同 message 的 phase 一起在下一轮原样带回（State）；
//   - 用量：input_tokens 已含缓存（input_tokens_details.cached_tokens），output_tokens 已含思考（output_tokens_details.reasoning_tokens）；
//   - 推理模型的输出上限参数是 max_output_tokens，不发 temperature / top_p（由能力表决定）。

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const stateResponses = "openai_responses"

// API 选择：auto（默认）| responses | chat。
const (
	APIAuto      = ""
	APIResponses = "responses"
	APIChat      = "chat"
)

// isDirectOpenAI：Base URL 指向 OpenAI 官方（只有这时才把内置的 OpenAI 模型能力表用于 openai 协议渠道）。
func isDirectOpenAI(base string) bool {
	u, err := url.Parse(strings.TrimSpace(base))
	return err == nil && strings.EqualFold(u.Hostname(), "api.openai.com")
}

// capsForOpenAI 取 openai / azure 协议渠道的模型能力：管理员覆盖规则总是生效；内置规则只用于直连 OpenAI 与 Azure，
// 第三方兼容端点（多数仍用 max_tokens、接受 temperature）不受内置规则影响，请求与以前完全一致。
func capsForOpenAI(r Request) Caps {
	if c, ok := ResolveCaps(r.Model, r.CapRules); ok && len(r.CapRules) > 0 && matchesOverride(r.Model, r.CapRules) {
		return c
	}
	if r.Provider == ProviderAzure || isDirectOpenAI(r.BaseURL) {
		c, _ := ResolveCaps(r.Model, nil)
		return c
	}
	return Caps{}
}

func matchesOverride(model string, rules []CapRule) bool {
	for _, ru := range rules {
		if re, err := compileRule(ru.Match); err == nil && re.MatchString(strings.ToLower(model)) {
			return true
		}
	}
	return false
}

// useResponses 决定这次请求走 /responses 还是 /chat/completions。
func useResponses(r Request) bool {
	switch strings.ToLower(strings.TrimSpace(r.Cfg.API)) {
	case APIResponses:
		return true
	case APIChat:
		return false
	}
	// 自动：只有直连 OpenAI / Azure v1 路由，且能力表标明该模型需要 / 偏好 Responses
	if r.Provider == ProviderAzure {
		if strings.TrimSpace(r.Cfg.APIVersion) != "" {
			return false
		}
	} else if !isDirectOpenAI(r.BaseURL) {
		return false
	}
	return capsForOpenAI(r).API == APIResponses
}

func responsesURL(r Request) string {
	if r.Provider == ProviderAzure {
		base := azureBase(r)
		return base + "/openai/v1/responses"
	}
	return strings.TrimRight(r.BaseURL, "/") + "/responses"
}

func buildResponsesBody(r Request) []byte {
	var instr []string
	var input []any
	for _, m := range r.Messages {
		switch m.Role {
		case "system", "developer":
			if t := strings.TrimSpace(extractPlainText(m.Content)); t != "" {
				instr = append(instr, t)
			}
		case "user":
			input = append(input, map[string]any{"role": "user", "content": responsesContent(m.Content)})
		case "assistant":
			if st := stateOf(m.State, stateResponses); st != nil {
				var items []json.RawMessage
				if json.Unmarshal(st, &items) == nil && len(items) > 0 {
					for _, it := range items {
						input = append(input, it)
					}
					continue
				}
			}
			if t := extractPlainText(m.Content); strings.TrimSpace(t) != "" {
				input = append(input, map[string]any{"role": "assistant", "content": []map[string]any{{"type": "output_text", "text": t}}})
			}
			for _, tc := range m.ToolCalls {
				args := tc.Function.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				input = append(input, map[string]any{"type": "function_call", "call_id": SafeToolID(tc.ID), "name": tc.Function.Name, "arguments": args})
			}
		case "tool":
			input = append(input, map[string]any{"type": "function_call_output", "call_id": SafeToolID(m.ToolCallID), "output": extractPlainText(m.Content)})
		}
	}
	body := map[string]any{"model": r.Model, "input": input, "stream": !r.NoStream, "store": false}
	if len(instr) > 0 {
		body["instructions"] = strings.Join(instr, "\n\n")
	}
	c := capsForOpenAI(r)
	effort, _, _ := parseReasoning(r)
	reasoning := map[string]any{}
	if effort != "" {
		reasoning["effort"] = effort
	}
	if c.API == APIResponses || effort != "" {
		reasoning["summary"] = "auto"
		body["include"] = []string{"reasoning.encrypted_content"}
	}
	if len(reasoning) > 0 {
		body["reasoning"] = reasoning
	}
	if r.Temperature != nil && !(c.Temperature != nil && !*c.Temperature) {
		body["temperature"] = *r.Temperature
	} else if r.Temperature != nil {
		r.drop("temperature", "该模型不接受")
	}
	if r.TopP != nil && !(c.TopP != nil && !*c.TopP) {
		body["top_p"] = *r.TopP
	} else if r.TopP != nil {
		r.drop("top_p", "该模型不接受")
	}
	if r.MaxTokens > 0 {
		body["max_output_tokens"] = r.MaxTokens
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"type": "function", "name": t.Name, "description": t.Description, "parameters": t.Parameters})
		}
		body["tools"] = tools
	}
	for k, v := range r.ExtraBody {
		if _, taken := body[k]; !taken {
			body[k] = v
		}
	}
	if r.Provider == ProviderAzure {
		body["model"] = azureDeployment(r)
	}
	b, _ := json.Marshal(body)
	return b
}

func responsesContent(content any) []map[string]any {
	switch v := content.(type) {
	case string:
		return []map[string]any{{"type": "input_text", "text": v}}
	case []map[string]any:
		var out []map[string]any
		for _, p := range v {
			switch p["type"] {
			case "text":
				out = append(out, map[string]any{"type": "input_text", "text": p["text"]})
			case "image_url":
				if iu, ok := p["image_url"].(map[string]any); ok {
					out = append(out, map[string]any{"type": "input_image", "image_url": iu["url"]})
				} else if s, ok := p["image_url"].(string); ok {
					out = append(out, map[string]any{"type": "input_image", "image_url": s})
				}
			}
		}
		if len(out) == 0 {
			out = []map[string]any{{"type": "input_text", "text": ""}}
		}
		return out
	}
	return []map[string]any{{"type": "input_text", "text": extractPlainText(content)}}
}

func responsesStatus(code string) int {
	switch code {
	case "rate_limit_exceeded", "insufficient_quota":
		return http.StatusTooManyRequests
	case "server_error":
		return http.StatusInternalServerError
	case "invalid_api_key":
		return http.StatusUnauthorized
	}
	return http.StatusBadRequest
}

type respUsage struct {
	In  int `json:"input_tokens"`
	Out int `json:"output_tokens"`
	InD *struct {
		Cached int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (u *respUsage) usage() *Usage {
	if u == nil {
		return nil
	}
	o := &Usage{Input: u.In, Output: u.Out}
	if u.InD != nil {
		o.CachedInput = u.InD.Cached
	}
	return o
}

// streamResponses 调用 /responses 并把事件转成标准 Event。
func streamResponses(ctx context.Context, r Request, out chan<- Event) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, responsesURL(r), bytes.NewReader(buildResponsesBody(r)))
	if err != nil {
		out <- Event{Err: err}
		return
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	if r.Provider == ProviderAzure {
		azureAuth(req, r)
	} else {
		req.Header.Set("Authorization", "Bearer "+r.APIKey)
	}
	hc := client
	if r.NoStream {
		hc = clientNoStream
	}
	resp, err := hc.Do(req)
	if err != nil {
		out <- Event{Err: err}
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		out <- Event{Err: &UpstreamError{Status: resp.StatusCode, Body: strings.TrimSpace(string(b))}}
		return
	}
	if ids := RequestIDsOf(resp.Header); len(ids) > 0 {
		select {
		case out <- Event{RequestIDs: ids}:
		case <-ctx.Done():
			return
		}
	}
	send := func(e Event) bool {
		select {
		case out <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	var items []json.RawMessage
	var calls []ToolCall
	addItem := func(raw json.RawMessage) {
		var it struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
			Name   string `json:"name"`
			Args   string `json:"arguments"`
		}
		if json.Unmarshal(raw, &it) != nil {
			return
		}
		switch it.Type {
		case "reasoning", "message", "function_call":
			items = append(items, raw)
		}
		if it.Type == "function_call" {
			var tc ToolCall
			tc.ID, tc.Type = it.CallID, "function"
			tc.Function.Name, tc.Function.Arguments = it.Name, it.Args
			if strings.TrimSpace(tc.Function.Arguments) == "" {
				tc.Function.Arguments = "{}"
			}
			calls = append(calls, tc)
		}
	}
	finish := func(status, reason string, usage *respUsage) {
		if u := usage.usage(); u != nil {
			send(Event{Usage: u})
		}
		fr := "stop"
		switch {
		case len(calls) > 0:
			fr = "tool_calls"
		case status == "incomplete" && reason == "max_output_tokens":
			fr = "length"
		case status == "incomplete" && reason == "content_filter":
			fr = "content_filter"
		}
		if len(items) > 0 && len(calls) > 0 {
			send(Event{State: wrapState(stateResponses, items)})
		}
		if len(calls) > 0 {
			send(Event{ToolCalls: calls})
		}
		send(Event{FinishReason: fr})
	}

	if r.NoStream {
		var whole struct {
			Status            string                          `json:"status"`
			Output            []json.RawMessage               `json:"output"`
			Usage             *respUsage                      `json:"usage"`
			Error             *struct{ Code, Message string } `json:"error"`
			IncompleteDetails *struct{ Reason string }        `json:"incomplete_details"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&whole); err != nil {
			out <- Event{Err: err}
			return
		}
		if whole.Error != nil {
			out <- Event{Err: &UpstreamError{Status: responsesStatus(whole.Error.Code), Body: whole.Error.Message}}
			return
		}
		for _, raw := range whole.Output {
			addItem(raw)
			var it struct {
				Type    string                        `json:"type"`
				Content []struct{ Type, Text string } `json:"content"`
				Summary []struct{ Text string }       `json:"summary"`
			}
			if json.Unmarshal(raw, &it) != nil {
				continue
			}
			for _, s := range it.Summary {
				if s.Text != "" {
					send(Event{Reasoning: s.Text, ReasoningSummary: true})
				}
			}
			for _, c := range it.Content {
				if c.Type == "output_text" && c.Text != "" {
					send(Event{Text: c.Text})
				}
			}
		}
		reason := ""
		if whole.IncompleteDetails != nil {
			reason = whole.IncompleteDetails.Reason
		}
		finish(whole.Status, reason, whole.Usage)
		return
	}

	idle := newIdleBody(resp.Body)
	defer idle.stop()
	sc := bufio.NewScanner(idle)
	sc.Buffer(make([]byte, 0, 64*1024), 4<<20)
	done := false
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var ev struct {
			Type     string          `json:"type"`
			Delta    string          `json:"delta"`
			Item     json.RawMessage `json:"item"`
			Code     string          `json:"code"`
			Message  string          `json:"message"`
			Response struct {
				Status            string                          `json:"status"`
				Usage             *respUsage                      `json:"usage"`
				Error             *struct{ Code, Message string } `json:"error"`
				IncompleteDetails *struct{ Reason string }        `json:"incomplete_details"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(data), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "response.output_text.delta":
			if ev.Delta != "" && !send(Event{Text: ev.Delta}) {
				return
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta":
			if ev.Delta != "" && !send(Event{Reasoning: ev.Delta, ReasoningSummary: ev.Type == "response.reasoning_summary_text.delta"}) {
				return
			}
		case "response.output_item.done":
			addItem(ev.Item)
		case "response.completed", "response.incomplete":
			reason := ""
			if ev.Response.IncompleteDetails != nil {
				reason = ev.Response.IncompleteDetails.Reason
			}
			finish(ev.Response.Status, reason, ev.Response.Usage)
			done = true
		case "response.failed":
			code, msg := "", "response failed"
			if ev.Response.Error != nil {
				code, msg = ev.Response.Error.Code, ev.Response.Error.Message
			}
			out <- Event{Err: &UpstreamError{Status: responsesStatus(code), Body: msg}}
			return
		case "error":
			out <- Event{Err: &UpstreamError{Status: responsesStatus(ev.Code), Body: ev.Message}}
			return
		}
		if done {
			break
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		out <- Event{Err: err}
		return
	}
	if !done && ctx.Err() == nil {
		out <- Event{Err: &UpstreamError{Status: http.StatusBadGateway, Body: "上游在返回完成事件前断开了连接"}}
	}
}
