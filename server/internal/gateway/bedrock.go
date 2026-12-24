package gateway

// AWS Bedrock Runtime（Converse / ConverseStream）适配。
//   - 鉴权：Bedrock API Key（Authorization: Bearer）或 AWS 访问密钥（SigV4，服务名 bedrock）；
//   - 流式响应是 application/vnd.amazon.eventstream 二进制帧；
//   - 模型 ID 可以是基础模型 ID 或推理配置文件 ID（如 us.anthropic.claude-…）。
// SigV4 与事件流帧格式文档页本次未能取到正文，按 AWS 公开规范实现，只用模拟上游测试，见 docs/PROVIDERS.md。

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// AWSCreds 是 AWS 访问密钥（渠道密钥里的 JSON）。
type AWSCreds struct {
	AccessKeyID     string `json:"accessKeyId"`
	SecretAccessKey string `json:"secretAccessKey"`
	SessionToken    string `json:"sessionToken,omitempty"`
}

// ParseAWSCreds 解析渠道密钥：JSON 为访问密钥，其它字符串视为 Bedrock API Key（返回 nil creds）。
func ParseAWSCreds(key string) (creds *AWSCreds, bearer string, err error) {
	key = strings.TrimSpace(key)
	if !strings.HasPrefix(key, "{") {
		if key == "" {
			return nil, "", errors.New("渠道密钥为空")
		}
		return nil, key, nil
	}
	var c AWSCreds
	if json.Unmarshal([]byte(key), &c) != nil || c.AccessKeyID == "" || c.SecretAccessKey == "" {
		return nil, "", errors.New("AWS 凭据 JSON 需要包含 accessKeyId 与 secretAccessKey")
	}
	return &c, "", nil
}

func hmacSHA256(key []byte, data string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(data))
	return h.Sum(nil)
}

func sha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

// awsEscape 按 SigV4 规则编码（只保留 A-Za-z0-9-_.~；keepSlash 时保留 /）。
func awsEscape(s string, keepSlash bool) string {
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-', c == '_', c == '.', c == '~':
			sb.WriteByte(c)
		case c == '/' && keepSlash:
			sb.WriteByte(c)
		default:
			fmt.Fprintf(&sb, "%%%02X", c)
		}
	}
	return sb.String()
}

// SignV4 给请求加上 AWS Signature Version 4 的 Authorization 等头。body 是完整请求体。
func SignV4(req *http.Request, body []byte, c *AWSCreds, region, service string, now time.Time) {
	amzDate := now.UTC().Format("20060102T150405Z")
	date := now.UTC().Format("20060102")
	req.Header.Set("X-Amz-Date", amzDate)
	if c.SessionToken != "" {
		req.Header.Set("X-Amz-Security-Token", c.SessionToken)
	}
	host := req.URL.Host
	// 规范 URI：对“已经编码过一次的路径”再编码一次（非 S3 服务的规则；模型 ID 里的 ':' 因此变成 %253A）
	encPath := req.URL.EscapedPath()
	if encPath == "" {
		encPath = "/"
	}
	canonURI := awsEscape(encPath, true)
	q := req.URL.Query()
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var cq []string
	for _, k := range keys {
		vs := q[k]
		sort.Strings(vs)
		for _, v := range vs {
			cq = append(cq, awsEscape(k, false)+"="+awsEscape(v, false))
		}
	}
	hdr := map[string]string{"host": host, "x-amz-date": amzDate, "content-type": req.Header.Get("Content-Type")}
	if c.SessionToken != "" {
		hdr["x-amz-security-token"] = c.SessionToken
	}
	names := make([]string, 0, len(hdr))
	for k := range hdr {
		names = append(names, k)
	}
	sort.Strings(names)
	var ch strings.Builder
	for _, k := range names {
		ch.WriteString(k + ":" + strings.TrimSpace(hdr[k]) + "\n")
	}
	signed := strings.Join(names, ";")
	canon := strings.Join([]string{req.Method, canonURI, strings.Join(cq, "&"), ch.String(), signed, sha256Hex(body)}, "\n")
	scope := date + "/" + region + "/" + service + "/aws4_request"
	sts := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + sha256Hex([]byte(canon))
	k := hmacSHA256([]byte("AWS4"+c.SecretAccessKey), date)
	k = hmacSHA256(k, region)
	k = hmacSHA256(k, service)
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, sts))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKeyID+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

// ---------- 事件流解码 ----------

type eventFrame struct {
	Headers map[string]string
	Payload []byte
}

// readEventFrame 读一帧：prelude(总长 4 + 头长 4 + CRC 4) + 头 + 载荷 + 消息 CRC 4，校验两个 CRC32。
func readEventFrame(r io.Reader) (*eventFrame, error) {
	prelude := make([]byte, 12)
	if _, err := io.ReadFull(r, prelude); err != nil {
		return nil, err
	}
	total := binary.BigEndian.Uint32(prelude[0:4])
	hlen := binary.BigEndian.Uint32(prelude[4:8])
	if crc32.ChecksumIEEE(prelude[:8]) != binary.BigEndian.Uint32(prelude[8:12]) {
		return nil, errors.New("事件流帧头校验失败")
	}
	if total < 16 || total > 16<<20 || hlen > total-16 {
		return nil, errors.New("事件流帧长度不合法")
	}
	rest := make([]byte, total-12)
	if _, err := io.ReadFull(r, rest); err != nil {
		return nil, err
	}
	h := crc32.NewIEEE()
	h.Write(prelude)
	h.Write(rest[:len(rest)-4])
	if h.Sum32() != binary.BigEndian.Uint32(rest[len(rest)-4:]) {
		return nil, errors.New("事件流帧校验失败")
	}
	f := &eventFrame{Headers: map[string]string{}, Payload: rest[hlen : len(rest)-4]}
	hb := rest[:hlen]
	for len(hb) > 0 {
		nl := int(hb[0])
		if len(hb) < 1+nl+1 {
			return nil, errors.New("事件流头部格式错误")
		}
		name := string(hb[1 : 1+nl])
		typ := hb[1+nl]
		hb = hb[2+nl:]
		var val string
		switch typ {
		case 0, 1: // true / false
		case 2:
			hb = hb[min(1, len(hb)):]
		case 3:
			hb = hb[min(2, len(hb)):]
		case 4:
			hb = hb[min(4, len(hb)):]
		case 5, 8:
			hb = hb[min(8, len(hb)):]
		case 6, 7: // 字节串 / 字符串：2 字节长度
			if len(hb) < 2 {
				return nil, errors.New("事件流头部格式错误")
			}
			l := int(binary.BigEndian.Uint16(hb[:2]))
			if len(hb) < 2+l {
				return nil, errors.New("事件流头部格式错误")
			}
			val = string(hb[2 : 2+l])
			hb = hb[2+l:]
		case 9:
			hb = hb[min(16, len(hb)):]
		default:
			return nil, errors.New("事件流头部类型未知")
		}
		f.Headers[name] = val
	}
	return f, nil
}

// ---------- 请求体 ----------

func bedrockImageFormat(mime string) string {
	switch strings.ToLower(mime) {
	case "image/png":
		return "png"
	case "image/gif":
		return "gif"
	case "image/webp":
		return "webp"
	}
	return "jpeg"
}

func bedrockBlocks(content any) []map[string]any {
	var out []map[string]any
	add := func(m map[string]any) {
		switch m["type"] {
		case "text", "input_text":
			if t, _ := m["text"].(string); t != "" {
				out = append(out, map[string]any{"text": t})
			}
		case "image_url", "input_image":
			u := ""
			switch x := m["image_url"].(type) {
			case string:
				u = x
			case map[string]any:
				u, _ = x["url"].(string)
			}
			// Converse 的图片只接受字节（base64）或 S3 地址；远程 http 图片不支持，这里略过
			if mime, data, ok := parseDataURI(u); ok {
				out = append(out, map[string]any{"image": map[string]any{"format": bedrockImageFormat(mime), "source": map[string]any{"bytes": data}}})
			}
		case "file":
			if fm, ok := m["file"].(map[string]any); ok {
				if fd, _ := fm["file_data"].(string); fd != "" {
					if mime, data, ok := parseDataURI(fd); ok && mime == "application/pdf" {
						out = append(out, map[string]any{"document": map[string]any{"format": "pdf", "name": "document", "source": map[string]any{"bytes": data}}})
					}
				}
			}
		}
	}
	switch v := content.(type) {
	case string:
		if v != "" {
			out = append(out, map[string]any{"text": v})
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

func bedrockModelPath(model string) string {
	return "/model/" + awsEscape(model, false) // 与 AWS SDK 一致：模型 ID 里的 : 发成 %3A（签名时再编码一次）
}

func buildBedrockBody(r Request) []byte {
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
				sys = append(sys, map[string]any{"text": t})
			}
		case "assistant":
			var blocks []map[string]any
			if raw := stateOf(m.State, ProviderBedrock); raw != nil { // 工具循环里把 reasoningContent（含签名）原样带回
				var rb []map[string]any
				if json.Unmarshal(raw, &rb) == nil {
					blocks = append(blocks, rb...)
				}
			}
			blocks = append(blocks, bedrockBlocks(m.Content)...)
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, map[string]any{"toolUse": map[string]any{"toolUseId": SafeToolID(tc.ID), "name": tc.Function.Name, "input": anthropicToolInput(tc.Function.Arguments)}})
			}
			push("assistant", blocks)
		case "tool":
			txt := extractPlainText(m.Content)
			if txt == "" {
				txt = "(empty)"
			}
			push("user", []map[string]any{{"toolResult": map[string]any{"toolUseId": SafeToolID(m.ToolCallID), "content": []map[string]any{{"text": txt}}}}})
		default:
			blocks := bedrockBlocks(m.Content)
			if len(blocks) == 0 {
				blocks = []map[string]any{{"text": "(empty)"}}
			}
			push("user", blocks)
		}
	}
	if len(msgs) == 0 {
		msgs = append(msgs, map[string]any{"role": "user", "content": []map[string]any{{"text": " "}}})
	}
	body := map[string]any{"messages": msgs}
	if len(sys) > 0 {
		body["system"] = sys
	}
	inf := map[string]any{}
	if r.MaxTokens > 0 {
		inf["maxTokens"] = r.MaxTokens
	}
	thinking := false
	if strings.Contains(strings.ToLower(r.Model), "anthropic") || isClaudeModel(r.Model) {
		tmp := map[string]any{}
		mt := r.MaxTokens
		if mt <= 0 {
			mt = 16000
		}
		if thinking = anthropicThinking(tmp, r, mt); thinking {
			body["additionalModelRequestFields"] = tmp // thinking / output_config 与 Anthropic 原生字段一致
			if r.MaxTokens <= 0 {
				inf["maxTokens"] = mt
			}
		}
	}
	okTemp, okTopP := r.caps().allowSampling(r, thinking)
	if okTemp {
		inf["temperature"] = *r.Temperature
	}
	if okTopP {
		inf["topP"] = *r.TopP
	}
	if len(inf) > 0 {
		body["inferenceConfig"] = inf
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			schema, _ := t.Parameters.(map[string]any)
			if schema == nil {
				schema = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			tools = append(tools, map[string]any{"toolSpec": map[string]any{"name": t.Name, "description": t.Description, "inputSchema": map[string]any{"json": schema}}})
		}
		body["toolConfig"] = map[string]any{"tools": tools}
	}
	b, _ := json.Marshal(body)
	return b
}

// ---------- 响应 ----------

func bedrockStop(s string) string {
	switch s {
	case "end_turn", "stop_sequence", "":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "max_tokens", "model_context_window_exceeded":
		return "length"
	case "guardrail_intervened", "content_filtered":
		return "content_filter"
	}
	return s
}

// bedrockExceptionStatus 把流中的异常类型换成 HTTP 状态码。
func bedrockExceptionStatus(t string) int {
	switch strings.ToLower(t) {
	case "throttlingexception", "modelnotreadyexception":
		return 429
	case "validationexception":
		return 400
	case "accessdeniedexception":
		return 403
	case "resourcenotfoundexception":
		return 404
	case "modeltimeoutexception":
		return 408
	case "modelstreamerrorexception", "modelerrorexception":
		return 424
	case "serviceunavailableexception":
		return 503
	}
	return 500
}

type bedrockUsage struct {
	In  int `json:"inputTokens"`
	Out int `json:"outputTokens"`
	CR  int `json:"cacheReadInputTokens"`
	CW  int `json:"cacheWriteInputTokens"`
}

type bedrockAcc struct {
	toolID, toolName string
	args             strings.Builder
	rText, rSig      string
	rRedacted        string
	kind             string // tool | reasoning | text
}

type bedrockState struct {
	blocks map[int]*bedrockAcc
	order  []int
	usage  *bedrockUsage
	stop   string
	replay *thinkingReplay
	// started：已经输出过内容（请求 ID 不算）
	started bool
}

func (s *bedrockState) get(i int) *bedrockAcc {
	b := s.blocks[i]
	if b == nil {
		b = &bedrockAcc{kind: "text"}
		s.blocks[i] = b
		s.order = append(s.order, i)
	}
	return b
}

func (s *bedrockState) finish(out chan<- Event) {
	var calls []ToolCall
	var reasoning []map[string]any
	for _, i := range s.order {
		b := s.blocks[i]
		switch b.kind {
		case "tool":
			tc := ToolCall{ID: b.toolID, Type: "function"}
			tc.Function.Name = b.toolName
			tc.Function.Arguments = strings.TrimSpace(b.args.String())
			if tc.Function.Arguments == "" {
				tc.Function.Arguments = "{}"
			}
			calls = append(calls, tc)
		case "reasoning":
			if b.rRedacted != "" {
				reasoning = append(reasoning, map[string]any{"reasoningContent": map[string]any{"redactedContent": b.rRedacted}})
			} else {
				reasoning = append(reasoning, map[string]any{"reasoningContent": map[string]any{"reasoningText": map[string]any{"text": b.rText, "signature": b.rSig}}})
			}
		}
	}
	if len(calls) > 0 {
		if st := s.replay.state(reasoning); st != nil {
			out <- Event{State: st}
		}
		out <- Event{ToolCalls: calls}
	}
	if u := s.usage; u != nil {
		out <- Event{Usage: &Usage{Input: u.In + u.CR + u.CW, Output: u.Out, CachedInput: u.CR, CacheWrite: u.CW}}
	}
	if s.stop != "" {
		out <- Event{FinishReason: bedrockStop(s.stop)}
	}
}

// bedrockEndpointHost：默认 bedrock-runtime.{region}.amazonaws.com；BaseURL 非空时用它（VPC 端点 / 测试）。
func bedrockEndpointHost(r Request) (string, error) {
	if b := strings.TrimRight(strings.TrimSpace(r.BaseURL), "/"); b != "" {
		return b, nil
	}
	if strings.TrimSpace(r.Cfg.Region) == "" {
		return "", errors.New("Bedrock 渠道需要填写 AWS 区域")
	}
	return "https://bedrock-runtime." + strings.TrimSpace(r.Cfg.Region) + ".amazonaws.com", nil
}

// streamBedrock：Converse（非流式）/ ConverseStream。
func streamBedrock(ctx context.Context, r Request, out chan<- Event) {
	creds, bearer, err := ParseAWSCreds(r.APIKey)
	if err != nil {
		out <- Event{Err: &UpstreamError{Status: 401, Body: err.Error()}}
		return
	}
	host, err := bedrockEndpointHost(r)
	if err != nil {
		out <- Event{Err: &UpstreamError{Status: 400, Body: err.Error()}}
		return
	}
	if creds != nil && strings.TrimSpace(r.Cfg.Region) == "" {
		out <- Event{Err: &UpstreamError{Status: 400, Body: "Bedrock 渠道需要填写 AWS 区域（用于签名）"}}
		return
	}
	path := bedrockModelPath(r.Model) + "/converse-stream"
	if r.NoStream {
		path = bedrockModelPath(r.Model) + "/converse"
	}
	withThinkingReplay(r, ProviderBedrock, out, func(r Request, replay *thinkingReplay) error {
		return bedrockAttempt(ctx, r, replay, out, host, path, creds, bearer)
	})
}

// bedrockAttempt 发一次请求。返回非 nil 表示还没有输出内容就失败，错误未发出；开始输出之后的错误直接发到 out。
func bedrockAttempt(ctx context.Context, r Request, replay *thinkingReplay, out chan<- Event, host, path string, creds *AWSCreds, bearer string) error {
	body := buildBedrockBody(r)
	u, err := url.Parse(host)
	if err != nil {
		return err
	}
	u.RawPath = strings.TrimRight(u.EscapedPath(), "/") + path
	u.Path, _ = url.PathUnescape(u.RawPath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range r.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Content-Type", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	} else {
		SignV4(req, body, creds, strings.TrimSpace(r.Cfg.Region), "bedrock", time.Now())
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
		msg := strings.TrimSpace(string(b))
		var m struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(b, &m) == nil && m.Message != "" {
			typ := strings.TrimSpace(strings.SplitN(resp.Header.Get("X-Amzn-Errortype"), ":", 2)[0])
			norm, _ := json.Marshal(map[string]any{"error": map[string]any{"type": typ, "message": m.Message}})
			msg = string(norm)
		}
		return &UpstreamError{Status: resp.StatusCode, Body: msg}
	}
	if id := BodyID(resp.Header.Get("X-Amzn-Requestid")); id != "" {
		select {
		case out <- Event{RequestIDs: []string{id}}:
		case <-ctx.Done():
			return nil
		}
	}
	st := &bedrockState{blocks: map[int]*bedrockAcc{}, replay: replay}
	if r.NoStream {
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if err != nil && ctx.Err() == nil {
			return err
		}
		bedrockWhole(raw, st, out)
		return nil
	}
	for {
		f, err := readEventFrame(resp.Body)
		if err != nil {
			if err != io.EOF && ctx.Err() == nil {
				out <- Event{Err: err}
				return nil
			}
			break
		}
		if f.Headers[":message-type"] == "exception" || f.Headers[":exception-type"] != "" {
			var m struct {
				Message string `json:"message"`
			}
			_ = json.Unmarshal(f.Payload, &m)
			typ := f.Headers[":exception-type"]
			norm, _ := json.Marshal(map[string]any{"error": map[string]any{"type": typ, "message": m.Message}})
			ue := &UpstreamError{Status: bedrockExceptionStatus(typ), Body: string(norm)}
			if !st.started {
				return ue
			}
			out <- Event{Err: ue}
			return nil
		}
		if !st.handle(f.Headers[":event-type"], f.Payload, ctx, out) {
			return nil
		}
	}
	st.finish(out)
	return nil
}

func (s *bedrockState) handle(typ string, payload []byte, ctx context.Context, out chan<- Event) bool {
	send := func(e Event) bool {
		s.started = true
		select {
		case out <- e:
			return true
		case <-ctx.Done():
			return false
		}
	}
	switch typ {
	case "contentBlockStart":
		var e struct {
			Index int `json:"contentBlockIndex"`
			Start struct {
				ToolUse *struct {
					ID   string `json:"toolUseId"`
					Name string `json:"name"`
				} `json:"toolUse"`
			} `json:"start"`
		}
		if json.Unmarshal(payload, &e) == nil && e.Start.ToolUse != nil {
			b := s.get(e.Index)
			b.kind, b.toolID, b.toolName = "tool", e.Start.ToolUse.ID, e.Start.ToolUse.Name
		}
	case "contentBlockDelta":
		var e struct {
			Index int `json:"contentBlockIndex"`
			Delta struct {
				Text    string `json:"text"`
				ToolUse *struct {
					Input string `json:"input"`
				} `json:"toolUse"`
				Reasoning *struct {
					Text      string `json:"text"`
					Signature string `json:"signature"`
					Redacted  string `json:"redactedContent"`
				} `json:"reasoningContent"`
			} `json:"delta"`
		}
		if json.Unmarshal(payload, &e) != nil {
			return true
		}
		b := s.get(e.Index)
		switch {
		case e.Delta.ToolUse != nil:
			b.kind = "tool"
			b.args.WriteString(e.Delta.ToolUse.Input)
		case e.Delta.Reasoning != nil:
			b.kind = "reasoning"
			b.rText += e.Delta.Reasoning.Text
			b.rSig += e.Delta.Reasoning.Signature
			b.rRedacted += e.Delta.Reasoning.Redacted
			if e.Delta.Reasoning.Text != "" {
				return send(Event{Reasoning: e.Delta.Reasoning.Text, ReasoningSummary: true})
			}
		case e.Delta.Text != "":
			return send(Event{Text: e.Delta.Text})
		}
	case "messageStop":
		var e struct {
			StopReason string `json:"stopReason"`
		}
		if json.Unmarshal(payload, &e) == nil {
			s.stop = e.StopReason
		}
	case "metadata":
		var e struct {
			Usage *bedrockUsage `json:"usage"`
		}
		if json.Unmarshal(payload, &e) == nil && e.Usage != nil {
			s.usage = e.Usage
		}
	}
	return true
}

func bedrockWhole(raw []byte, st *bedrockState, out chan<- Event) {
	var m struct {
		Output struct {
			Message struct {
				Content []struct {
					Text    string `json:"text"`
					ToolUse *struct {
						ID    string          `json:"toolUseId"`
						Name  string          `json:"name"`
						Input json.RawMessage `json:"input"`
					} `json:"toolUse"`
					Reasoning *struct {
						Text *struct {
							Text      string `json:"text"`
							Signature string `json:"signature"`
						} `json:"reasoningText"`
						Redacted string `json:"redactedContent"`
					} `json:"reasoningContent"`
				} `json:"content"`
			} `json:"message"`
		} `json:"output"`
		StopReason string        `json:"stopReason"`
		Usage      *bedrockUsage `json:"usage"`
	}
	if json.Unmarshal(raw, &m) != nil {
		out <- Event{Err: errors.New("上游返回的内容无法解析")}
		return
	}
	for i, c := range m.Output.Message.Content {
		b := st.get(i)
		switch {
		case c.ToolUse != nil:
			b.kind, b.toolID, b.toolName = "tool", c.ToolUse.ID, c.ToolUse.Name
			b.args.Write(c.ToolUse.Input)
		case c.Reasoning != nil:
			b.kind = "reasoning"
			if c.Reasoning.Text != nil {
				b.rText, b.rSig = c.Reasoning.Text.Text, c.Reasoning.Text.Signature
				if b.rText != "" {
					out <- Event{Reasoning: b.rText, ReasoningSummary: true}
				}
			}
			b.rRedacted = c.Reasoning.Redacted
		case c.Text != "":
			out <- Event{Text: c.Text}
		}
	}
	st.usage, st.stop = m.Usage, m.StopReason
	st.finish(out)
}

// 供测试构造事件流帧。
func encodeEventFrame(headers map[string]string, payload []byte) []byte {
	var hb bytes.Buffer
	names := make([]string, 0, len(headers))
	for k := range headers {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, k := range names {
		hb.WriteByte(byte(len(k)))
		hb.WriteString(k)
		hb.WriteByte(7)
		var l [2]byte
		binary.BigEndian.PutUint16(l[:], uint16(len(headers[k])))
		hb.Write(l[:])
		hb.WriteString(headers[k])
	}
	total := 12 + hb.Len() + len(payload) + 4
	buf := make([]byte, 0, total)
	var pre [8]byte
	binary.BigEndian.PutUint32(pre[0:4], uint32(total))
	binary.BigEndian.PutUint32(pre[4:8], uint32(hb.Len()))
	buf = append(buf, pre[:]...)
	var c [4]byte
	binary.BigEndian.PutUint32(c[:], crc32.ChecksumIEEE(pre[:]))
	buf = append(buf, c[:]...)
	buf = append(buf, hb.Bytes()...)
	buf = append(buf, payload...)
	binary.BigEndian.PutUint32(c[:], crc32.ChecksumIEEE(buf))
	buf = append(buf, c[:]...)
	return buf
}

var _ = base64.StdEncoding
