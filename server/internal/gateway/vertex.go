package gateway

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
)

// isVertexURL 识别 Google Vertex AI 原生 Publishers 端点（含 Express Mode 与项目级地址），排除 OpenAI 兼容端点。
func isVertexURL(baseURL string) bool {
	u := strings.ToLower(strings.TrimSpace(baseURL))
	return strings.Contains(u, "aiplatform.googleapis.com") &&
		strings.Contains(u, "/publishers/google") &&
		!strings.Contains(u, "/endpoints/openapi")
}

// vertexThoughtSigs 缓存 Gemini 3/4 工具调用返回的 thoughtSignature，供同一会话下一轮多轮工具调用回传。
var vertexThoughtSigs = struct {
	mu    sync.Mutex
	m     map[string]string
	order []string
}{m: map[string]string{}}

func putThoughtSig(callID, sig string) {
	if callID == "" || sig == "" {
		return
	}
	vertexThoughtSigs.mu.Lock()
	defer vertexThoughtSigs.mu.Unlock()
	if _, exists := vertexThoughtSigs.m[callID]; !exists {
		if len(vertexThoughtSigs.order) >= 2048 {
			evict := vertexThoughtSigs.order[0]
			vertexThoughtSigs.order = vertexThoughtSigs.order[1:]
			delete(vertexThoughtSigs.m, evict)
		}
		vertexThoughtSigs.order = append(vertexThoughtSigs.order, callID)
	}
	vertexThoughtSigs.m[callID] = sig
}

func getThoughtSig(callID string) string {
	if callID == "" {
		return ""
	}
	vertexThoughtSigs.mu.Lock()
	defer vertexThoughtSigs.mu.Unlock()
	return vertexThoughtSigs.m[callID]
}

// vertexSkipSig 是历史里缺少 thoughtSignature 时用的占位值（Google 文档中的“跳过签名校验”哑值）。
// 注意：这个值是按 Google 早先文档 / SDK 行为写的，本次查阅的当前文档页没有再次出现它，见 docs/PROVIDERS.md 的“未验证”一节。
const vertexSkipSig = "skip_thought_signature_validator"

// toolSigSep 分隔工具调用 ID 与 thoughtSignature。base64 字符里没有 ~，所以不会歧义。
const toolSigSep = "~"

func splitToolSig(id string) (base, sig string) {
	if i := strings.Index(id, toolSigSep); i >= 0 {
		return id[:i], id[i+1:]
	}
	return id, ""
}

func vertexEndpoint(baseURL, model string, noStream bool) string {
	b := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	b = strings.TrimSuffix(b, "/models")
	m := strings.TrimSpace(model)
	m = strings.TrimPrefix(m, "google/")
	m = strings.TrimPrefix(m, "models/")
	if noStream {
		return fmt.Sprintf("%s/models/%s:generateContent", b, m)
	}
	return fmt.Sprintf("%s/models/%s:streamGenerateContent?alt=sse", b, m)
}

type vertexContent struct {
	Role  string           `json:"role,omitempty"`
	Parts []map[string]any `json:"parts"`
}

func extractPlainText(content any) string {
	switch v := content.(type) {
	case string:
		return v
	case []any:
		var sb strings.Builder
		for _, it := range v {
			if m, ok := it.(map[string]any); ok {
				if t, _ := m["text"].(string); t != "" {
					if sb.Len() > 0 {
						sb.WriteByte('\n')
					}
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	case []map[string]any:
		var sb strings.Builder
		for _, m := range v {
			if t, _ := m["text"].(string); t != "" {
				if sb.Len() > 0 {
					sb.WriteByte('\n')
				}
				sb.WriteString(t)
			}
		}
		return sb.String()
	default:
		return ""
	}
}

func parseDataURI(u string) (mimeType, b64 string, ok bool) {
	if !strings.HasPrefix(u, "data:") {
		return "", "", false
	}
	rest := strings.TrimPrefix(u, "data:")
	meta, data, found := strings.Cut(rest, ",")
	if !found || !strings.Contains(meta, ";base64") {
		return "", "", false
	}
	mimeType = strings.TrimSpace(strings.Split(meta, ";")[0])
	if mimeType == "" {
		mimeType = "application/octet-stream"
	}
	return mimeType, data, true
}

func inferURLMime(u string) string {
	low := strings.ToLower(strings.Split(u, "?")[0])
	switch {
	case strings.HasSuffix(low, ".png"):
		return "image/png"
	case strings.HasSuffix(low, ".webp"):
		return "image/webp"
	case strings.HasSuffix(low, ".gif"):
		return "image/gif"
	case strings.HasSuffix(low, ".pdf"):
		return "application/pdf"
	case strings.HasSuffix(low, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(low, ".mp3"):
		return "audio/mpeg"
	case strings.HasSuffix(low, ".wav"):
		return "audio/wav"
	default:
		return "image/jpeg"
	}
}

func contentToVertexParts(content any) []map[string]any {
	var parts []map[string]any
	addItem := func(m map[string]any) {
		tp, _ := m["type"].(string)
		switch tp {
		case "text":
			if t, _ := m["text"].(string); t != "" {
				parts = append(parts, map[string]any{"text": t})
			}
		case "image_url":
			var u string
			switch iv := m["image_url"].(type) {
			case string:
				u = iv
			case map[string]any:
				u, _ = iv["url"].(string)
			}
			if u == "" {
				return
			}
			if mime, data, ok := parseDataURI(u); ok {
				parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": data}})
			} else {
				parts = append(parts, map[string]any{"fileData": map[string]any{"mimeType": inferURLMime(u), "fileUri": u}})
			}
		case "input_audio":
			if ia, ok := m["input_audio"].(map[string]any); ok {
				data, _ := ia["data"].(string)
				fmtStr, _ := ia["format"].(string)
				if data != "" {
					mime := "audio/wav"
					switch strings.ToLower(fmtStr) {
					case "mp3", "mpeg":
						mime = "audio/mpeg"
					case "ogg":
						mime = "audio/ogg"
					case "webm":
						mime = "audio/webm"
					case "m4a", "mp4":
						mime = "audio/mp4"
					case "flac":
						mime = "audio/flac"
					}
					parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": data}})
				}
			}
		case "file":
			if fm, ok := m["file"].(map[string]any); ok {
				if fd, _ := fm["file_data"].(string); fd != "" {
					if mime, data, ok := parseDataURI(fd); ok {
						parts = append(parts, map[string]any{"inlineData": map[string]any{"mimeType": mime, "data": data}})
					}
				}
			}
		}
	}
	switch v := content.(type) {
	case string:
		if v != "" {
			parts = append(parts, map[string]any{"text": v})
		}
	case []map[string]any:
		for _, m := range v {
			addItem(m)
		}
	case []any:
		for _, it := range v {
			if m, ok := it.(map[string]any); ok {
				addItem(m)
			}
		}
	}
	return parts
}

// sanitizeVertexSchema 清理 Vertex AI JSON Schema 不支持的关键字（如 additionalProperties / $schema / 数组型 type）。
func sanitizeVertexSchema(raw any) any {
	switch v := raw.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for k, val := range v {
			switch k {
			case "$schema", "additionalProperties", "exclusiveMinimum", "exclusiveMaximum", "const", "$defs", "definitions", "$id", "examples", "default":
				continue
			case "properties": // 这一层的键是参数名，不是关键字：名为 default、const 的参数要保留
				if props, ok := val.(map[string]any); ok {
					clean := make(map[string]any, len(props))
					for name, p := range props {
						clean[name] = sanitizeVertexSchema(p)
					}
					out[k] = clean
				} else {
					out[k] = val
				}
			case "type":
				if arr, ok := val.([]any); ok {
					var chosen string
					nullable := false
					for _, x := range arr {
						if s, _ := x.(string); s == "null" {
							nullable = true
						} else if s != "" && chosen == "" {
							chosen = s
						}
					}
					if chosen != "" {
						out["type"] = chosen
					}
					if nullable {
						out["nullable"] = true
					}
				} else {
					out[k] = val
				}
			default:
				out[k] = sanitizeVertexSchema(val)
			}
		}
		if t, _ := out["type"].(string); t == "object" {
			if _, ok := out["properties"]; !ok {
				out["properties"] = map[string]any{}
			}
		}
		return out
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			res[i] = sanitizeVertexSchema(item)
		}
		return res
	default:
		return raw
	}
}

// vertexThinkingConfig 按模型能力表（caps.go / modelcaps.json）换算 thinkingConfig；未知模型只在明确给了预算数时才发。
func vertexThinkingConfig(r Request) map[string]any {
	p := r.caps().planThinking(r)
	switch p.Mode {
	case "budget":
		if p.Budget == 0 {
			return map[string]any{"thinkingBudget": 0}
		}
		return map[string]any{"includeThoughts": true, "thinkingBudget": p.Budget}
	case "level":
		return map[string]any{"includeThoughts": true, "thinkingLevel": p.Level}
	case "auto":
		return map[string]any{"includeThoughts": true}
	}
	return nil
}
func buildVertexBody(r Request) []byte {
	var sysParts []string
	var contents []vertexContent
	callNames := map[string]string{}

	appendContent := func(role string, parts []map[string]any) {
		if len(parts) == 0 {
			return
		}
		if n := len(contents); n > 0 && contents[n-1].Role == role {
			contents[n-1].Parts = append(contents[n-1].Parts, parts...)
			return
		}
		contents = append(contents, vertexContent{Role: role, Parts: parts})
	}

	for _, msg := range r.Messages {
		switch msg.Role {
		case "system", "developer":
			if t := strings.TrimSpace(extractPlainText(msg.Content)); t != "" {
				sysParts = append(sysParts, t)
			}
		case "user":
			parts := contentToVertexParts(msg.Content)
			if len(parts) == 0 {
				parts = []map[string]any{{"text": ""}}
			}
			appendContent("user", parts)
		case "assistant":
			parts := contentToVertexParts(msg.Content)
			for ci, tc := range msg.ToolCalls {
				if tc.ID != "" && tc.Function.Name != "" {
					callNames[tc.ID] = tc.Function.Name
				}
				// Gemini 3 的 thoughtSignature 拼在工具调用 ID 里（<id>~<签名>），跟着消息一起落库，服务重启后仍能回传
				_, idSig := splitToolSig(tc.ID)
				args := map[string]any{}
				if strings.TrimSpace(tc.Function.Arguments) != "" {
					if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || args == nil {
						args = map[string]any{}
					}
				}
				part := map[string]any{
					"functionCall": map[string]any{
						"id":   baseToolID(tc.ID),
						"name": tc.Function.Name,
						"args": args,
					},
				}
				sig := idSig
				if sig == "" {
					sig = getThoughtSig(tc.ID) // 旧版本留下的进程内缓存
				}
				if sig == "" && ci == 0 && r.caps().ThoughtSignature { // 并行调用只有第一个需要签名
					// 历史里没有签名（别的模型产生的工具调用、或旧数据）：Gemini 3+ 会校验，用官方允许的占位值跳过校验
					sig = vertexSkipSig
				}
				if sig != "" {
					part["thoughtSignature"] = sig
				}
				parts = append(parts, part)
			}
			appendContent("model", parts)
		case "tool":
			name := callNames[msg.ToolCallID]
			if name == "" {
				name = "tool"
			}
			txt := extractPlainText(msg.Content)
			respObj := map[string]any{"content": txt}
			var parsed map[string]any
			if strings.HasPrefix(strings.TrimSpace(txt), "{") && json.Unmarshal([]byte(txt), &parsed) == nil && parsed != nil {
				respObj = parsed
			}
			appendContent("user", []map[string]any{{
				"functionResponse": map[string]any{
					"id":       baseToolID(msg.ToolCallID),
					"name":     name,
					"response": respObj,
				},
			}})
		}
	}

	if n := len(contents); n > 0 && contents[n-1].Role == "model" {
		// 以 model 消息结尾的请求在新版 Gemini 返回 400：补一个用户轮
		contents = append(contents, vertexContent{Role: "user", Parts: []map[string]any{{"text": "continue"}}})
	}
	body := map[string]any{"contents": contents}
	if len(sysParts) > 0 {
		body["systemInstruction"] = map[string]any{
			"parts": []map[string]any{{"text": strings.Join(sysParts, "\n\n")}},
		}
	}
	genCfg := map[string]any{}
	tc := vertexThinkingConfig(r)
	okTemp, okTopP := r.caps().allowSampling(r, tc != nil && tc["thinkingBudget"] != 0)
	if okTemp {
		genCfg["temperature"] = *r.Temperature
	}
	if okTopP {
		genCfg["topP"] = *r.TopP
	}
	if r.MaxTokens > 0 {
		// Vertex AI Gemini API 的 maxOutputTokens 上限为 65536，避免因 OpenRouter 同步的大 max_output 触发 400
		genCfg["maxOutputTokens"] = min(r.MaxTokens, 65536)
	}
	if tc != nil {
		genCfg["thinkingConfig"] = tc
	}
	if len(genCfg) > 0 {
		body["generationConfig"] = genCfg
	}
	if len(r.Tools) > 0 {
		decls := make([]map[string]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			d := map[string]any{"name": t.Name, "description": t.Description}
			if t.Parameters != nil {
				d["parameters"] = sanitizeVertexSchema(t.Parameters)
			}
			decls = append(decls, d)
		}
		body["tools"] = []map[string]any{{"functionDeclarations": decls}}
	}
	b, _ := json.Marshal(body)
	return b
}

type vertexRespChunk struct {
	ResponseID string `json:"responseId"`
	Candidates []struct {
		Content struct {
			Parts []struct {
				Text             string `json:"text"`
				Thought          bool   `json:"thought"`
				ThoughtSignature string `json:"thoughtSignature"`
				FunctionCall     *struct {
					ID   string         `json:"id"`
					Name string         `json:"name"`
					Args map[string]any `json:"args"`
				} `json:"functionCall"`
			} `json:"parts"`
		} `json:"content"`
		FinishReason  string `json:"finishReason"`
		FinishMessage string `json:"finishMessage"`
	} `json:"candidates"`
	PromptFeedback *struct {
		BlockReason string `json:"blockReason"`
	} `json:"promptFeedback"`
	UsageMetadata *struct {
		PromptTokenCount        int `json:"promptTokenCount"`
		CandidatesTokenCount    int `json:"candidatesTokenCount"`
		ThoughtsTokenCount      int `json:"thoughtsTokenCount"`
		CachedContentTokenCount int `json:"cachedContentTokenCount"`
		ToolUsePromptTokenCount int `json:"toolUsePromptTokenCount"`
	} `json:"usageMetadata"`
}

func mapVertexFinish(reason string) string {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "", "FINISH_REASON_UNSPECIFIED":
		return ""
	case "STOP":
		return "stop"
	case "MAX_TOKENS":
		return "max_tokens"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII", "IMAGE_SAFETY":
		return "content_filter"
	default:
		return strings.ToLower(reason)
	}
}

// vertexStream 在整段流里累积工具调用与用量。usageMetadata 在多个分片里都带累计值，只取最后一次，流结束时发一次。
type vertexStream struct {
	toolCalls  []ToolCall
	needBodyID bool
	usage      *Usage
	finish     string
}

func emitVertexChunk(ctx context.Context, raw []byte, out chan<- Event, st *vertexStream) {
	var c vertexRespChunk
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	send := func(ev Event) bool {
		select {
		case out <- ev:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if st.needBodyID {
		if id := BodyID(c.ResponseID); id != "" {
			st.needBodyID = false
			if !send(Event{RequestIDs: []string{id}}) {
				return
			}
		}
	}
	var textBuf, reasonBuf strings.Builder
	if len(c.Candidates) == 0 && c.PromptFeedback != nil && c.PromptFeedback.BlockReason != "" {
		send(Event{Err: &UpstreamError{Status: 400, Body: "请求被上游安全策略拦截（" + c.PromptFeedback.BlockReason + "）"}})
		return
	}
	if len(c.Candidates) > 0 {
		cand := c.Candidates[0]
		if strings.EqualFold(cand.FinishReason, "MISSING_THOUGHT_SIGNATURE") {
			send(Event{Err: &UpstreamError{Status: 400, Body: "Gemini 要求回传上一轮工具调用的 thoughtSignature，但请求里缺失（MISSING_THOUGHT_SIGNATURE）"}})
			return
		}
		if f := mapVertexFinish(cand.FinishReason); f != "" {
			st.finish = f
		}
		for _, p := range cand.Content.Parts {
			if p.FunctionCall != nil && p.FunctionCall.Name != "" {
				argsBytes, _ := json.Marshal(p.FunctionCall.Args)
				if len(argsBytes) == 0 || string(argsBytes) == "null" {
					argsBytes = []byte("{}")
				}
				id := p.FunctionCall.ID
				if id == "" { // 带响应 ID 的哈希，避免不同轮次的 call_vtx_0 撞 ID（按 ID 找函数名时会串）
					sum := sha256.Sum256([]byte(fmt.Sprintf("%s/%d", c.ResponseID, len(st.toolCalls))))
					id = fmt.Sprintf("call_vtx_%d_%s", len(st.toolCalls), hex.EncodeToString(sum[:])[:8])
				}
				if p.ThoughtSignature != "" {
					putThoughtSig(id, p.ThoughtSignature)
					id += toolSigSep + p.ThoughtSignature
				}
				tc := ToolCall{ID: id, Type: "function"}
				tc.Function.Name = p.FunctionCall.Name
				tc.Function.Arguments = string(argsBytes)
				st.toolCalls = append(st.toolCalls, tc)
				continue
			}
			if p.Text == "" {
				continue
			}
			if p.Thought {
				reasonBuf.WriteString(p.Text)
			} else {
				textBuf.WriteString(p.Text)
			}
		}
	}
	if u := c.UsageMetadata; u != nil && (u.PromptTokenCount > 0 || u.CandidatesTokenCount > 0 || u.ThoughtsTokenCount > 0) {
		// promptTokenCount 已包含缓存命中的部分（cachedContentTokenCount 是其中一部分）；工具使用（如搜索）的提示 token 另计入输入
		st.usage = &Usage{
			Input:       u.PromptTokenCount + u.ToolUsePromptTokenCount,
			Output:      u.CandidatesTokenCount + u.ThoughtsTokenCount,
			CachedInput: u.CachedContentTokenCount,
		}
	}
	if textBuf.Len() > 0 || reasonBuf.Len() > 0 {
		send(Event{Text: textBuf.String(), Reasoning: reasonBuf.String(), ReasoningSummary: reasonBuf.Len() > 0})
	}
}

// finishGoogle 在流结束时按固定顺序发出：工具调用、用量、结束原因。
func finishGoogle(ctx context.Context, out chan<- Event, st *vertexStream) {
	if len(st.toolCalls) > 0 {
		out <- Event{ToolCalls: st.toolCalls}
		if st.finish == "" || st.finish == "stop" {
			st.finish = "tool_calls"
		}
	}
	if st.usage != nil {
		out <- Event{Usage: st.usage}
	}
	if st.finish != "" {
		out <- Event{FinishReason: st.finish}
	}
}

// streamGoogleURL 向一个 Gemini 风格的 generateContent / streamGenerateContent 端点发请求，把响应拆成事件。
// 三种入口共用：旧版 Vertex（Base URL 识别）、Gemini API、Vertex 原生（API Key / 服务账号）。
func streamGoogleURL(ctx context.Context, r Request, out chan<- Event, endpoint string, auth func(*http.Request) error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(buildVertexBody(r)))
	if err != nil {
		out <- Event{Err: err}
		return
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	if err := auth(req); err != nil {
		out <- Event{Err: err}
		return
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
	st := &vertexStream{needBodyID: true}
	if r.NoStream {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		if err != nil && ctx.Err() == nil {
			out <- Event{Err: err}
			return
		}
		emitVertexChunk(ctx, b, out, st)
		finishGoogle(ctx, out, st)
		return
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
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		emitVertexChunk(ctx, []byte(data), out, st)
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		out <- Event{Err: err}
		return
	}
	finishGoogle(ctx, out, st)
}

// streamVertex 是旧配置的入口：渠道类型为 openai，Base URL 指向 …/publishers/google（密钥是 Express Key，或 ya29. 开头的访问令牌）。
func streamVertex(ctx context.Context, r Request, out chan<- Event) {
	streamGoogleURL(ctx, r, out, vertexEndpoint(r.BaseURL, r.Model, r.NoStream), func(req *http.Request) error {
		if strings.HasPrefix(r.APIKey, "ya29.") {
			req.Header.Set("Authorization", "Bearer "+r.APIKey)
		} else {
			req.Header.Set("x-goog-api-key", r.APIKey)
		}
		return nil
	})
}

// GeminiDefaultBase 是 Gemini API 的默认地址。
const GeminiDefaultBase = "https://generativelanguage.googleapis.com/v1beta"

// streamGemini：Gemini API 原生（x-goog-api-key）。
func streamGemini(ctx context.Context, r Request, out chan<- Event) {
	base := strings.TrimSpace(r.BaseURL)
	if base == "" {
		base = GeminiDefaultBase
	}
	streamGoogleURL(ctx, r, out, vertexEndpoint(base, r.Model, r.NoStream), func(req *http.Request) error {
		req.Header.Set("x-goog-api-key", r.APIKey)
		return nil
	})
}

// baseToolID 去掉拼在工具调用 ID 后面的 thoughtSignature。
func baseToolID(id string) string { b, _ := splitToolSig(id); return b }
