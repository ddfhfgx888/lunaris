// Package gateway 实现 OpenAI 兼容上游的流式调用（含工具调用）。
package gateway

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

type ToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// Message.Content 是 string，或多模态时的 []map[string]any。
type Message struct {
	Role       string     `json:"role"`
	Content    any        `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	// State 是上游给出的、必须在工具循环的下一轮原样带回的不透明状态（Anthropic / Bedrock 的 thinking 块与签名、OpenRouter 的 reasoning_details）。
	// 只在同一次生成的工具循环内存在，不落库；见 provider.go 的 ProviderState。
	State json.RawMessage `json:"-"`
}

type ToolDef struct {
	Name        string
	Description string
	Parameters  any // JSON Schema
}

type Request struct {
	BaseURL  string
	APIKey   string
	Model    string // 上游模型名
	Messages []Message
	Tools    []ToolDef
	// ReasoningEffort 非空时作为 reasoning_effort 发给上游（low|medium|high），仅用于具备思考能力的模型。
	ReasoningEffort string
	// Reasoning 是按模型思考配置换算出的参数，优先于 ReasoningEffort。
	Reasoning *ReasoningParam
	// Temperature / TopP / MaxTokens 为空（0）表示不传。
	Temperature *float64
	TopP        *float64
	MaxTokens   int
	// NoStream 为 true 时向上游发非流式请求，再拆成事件（上游不支持流式的模型）。
	NoStream bool
	// Headers 是附加的请求头（如 OpenRouter 的 HTTP-Referer / X-Title）；不能覆盖 Authorization 与 Content-Type。
	Headers map[string]string
	// ExtraBody 合并进请求体顶层（如 OpenRouter 的 usage、provider）；不会覆盖 model、messages、stream、tools 等已有字段。
	ExtraBody map[string]any
	// Provider 选择上游协议："" / openai（OpenAI 兼容，默认）| gemini | anthropic | vertex | azure | bedrock。见 provider.go。
	Provider string
	// Cfg 是该协议的附加配置（区域、项目、部署名映射等）。APIKey 对 vertex / bedrock 可以是 JSON 凭据（服务账号 / AWS 密钥）。
	Cfg ProviderCfg
	// KeepReasoningDetails 为 true 时，把历史里 OpenRouter 的 reasoning_details 原样回传（只有 OpenRouter 渠道设置）。
	KeepReasoningDetails bool
	// CapRules：管理员在渠道配置里加的模型能力覆盖规则（优先于内置能力表，见 caps.go）。
	CapRules []CapRule
	// Dropped 非空指针时，适配器把“因模型不接受而省略的参数”追加到它（管理员测试渠道时展示）。
	Dropped *[]string
}

// ReasoningParam 描述如何把一个思考档位写进请求体。
type ReasoningParam struct {
	// Param：reasoning_effort | thinking_budget | enable_thinking | thinking_type | extra_body_merge
	Param string
	// Value：reasoning_effort 为字符串；thinking_budget 为整数；enable_thinking / thinking_type 为布尔；extra_body_merge 为对象。
	Value any
}

// UpstreamError 是上游返回非 200 时的错误，带状态码以便判断能否换渠道重试。
type UpstreamError struct {
	Status int
	Body   string
}

func (e *UpstreamError) Error() string { return fmt.Sprintf("上游返回 %d: %s", e.Status, e.Body) }

// IsRetryable：网络错误、超时、5xx、429 可以换下一个渠道；其它 4xx 与取消不重试。
func IsRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var ue *UpstreamError
	if errors.As(err, &ue) {
		return ue.Status == http.StatusTooManyRequests || ue.Status >= 500
	}
	return true
}

// CanTryNext 决定要不要换下一条渠道：除了 IsRetryable（429 / 5xx / 网络错误）外，
// 当主渠道密钥失效、无权限、欠费（401 / 402 / 403 / 408），或中转/聚合网关（如 Sub2API、NewAPI）
// 返回额度不足、限速、上游不可用、无可用渠道/账号、模型暂不可用等报错（含部分 400 / 404 / 422 及数字错误码）时，
// 也应立即切到备用渠道；真正属于用户输入问题（如上下文超长、内容合规）则不切换。
func CanTryNext(err error) bool {
	var ue *UpstreamError
	if errors.As(err, &ue) {
		switch ue.Status {
		case http.StatusUnauthorized, http.StatusPaymentRequired, http.StatusForbidden, http.StatusRequestTimeout:
			return true
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			if isUpstreamRelayFailure(ue.Body) {
				return true
			}
		}
	}
	return IsRetryable(err)
}

func isUpstreamRelayFailure(body string) bool {
	b := strings.ToLower(strings.TrimSpace(body))
	if b == "" {
		return false
	}
	for _, userErr := range []string{
		"context_length_exceeded", "maximum context length", "content_policy",
		"safety", "invalid_image", "unsupported_image",
	} {
		if strings.Contains(b, userErr) {
			return false
		}
	}
	for _, kw := range []string{
		"sub2api", "insufficient", "quota", "balance", "credit", "billing",
		"rate_limit", "rate limit", "too many", "exhausted", "overloaded",
		"service unavailable", "temporarily unavailable", "no available",
		"channel", "upstream", "bad gateway", "gateway timeout",
		"model_not_found", "model not found", "does not exist", "not supported",
		"额度", "余额", "欠费", "限速", "限流", "频率", "渠道", "上游", "不可用", "无可用", "繁忙", "超限",
	} {
		if strings.Contains(b, kw) {
			return true
		}
	}
	return false
}

// StreamIdleTimeout：流式回复连续这么久没有任何数据（心跳也算数据）就按超时处理，不让用户一直等。
var StreamIdleTimeout = 5 * time.Minute

type idleBody struct {
	r     io.ReadCloser
	t     *time.Timer
	fired atomic.Bool
}

func newIdleBody(r io.ReadCloser) *idleBody {
	b := &idleBody{r: r}
	b.t = time.AfterFunc(StreamIdleTimeout, func() { b.fired.Store(true); _ = r.Close() })
	return b
}

func (b *idleBody) Read(p []byte) (int, error) {
	n, err := b.r.Read(p)
	if b.fired.Load() {
		return n, fmt.Errorf("上游超过 %s 没有返回任何内容：%w", StreamIdleTimeout, context.DeadlineExceeded)
	}
	b.t.Reset(StreamIdleTimeout)
	return n, err
}

func (b *idleBody) stop() { b.t.Stop() }

// Usage 是一次请求的 token 用量。Input 是全部输入 tokens（含缓存读写），CachedInput / CacheWrite 是其中命中缓存的部分与写入缓存的部分。
type Usage struct {
	Input, Output, CachedInput, CacheWrite int
	// Cost 是上游在 usage 里直接给出的本次花费（OpenRouter 的 usage.cost，美元）；没有则为 nil。
	Cost *float64
}

// usageJSON 兼容几种上游的 usage 写法：
//   - OpenAI：prompt_tokens_details.cached_tokens
//   - DeepSeek：prompt_cache_hit_tokens / prompt_cache_miss_tokens
//   - Anthropic 风格：cache_read_input_tokens / cache_creation_input_tokens
type usageJSON struct {
	Prompt        int `json:"prompt_tokens"`
	Completion    int `json:"completion_tokens"`
	PromptDetails *struct {
		Cached      int `json:"cached_tokens"`
		CacheCreate int `json:"cache_creation_input_tokens"`
		CacheWrite  int `json:"cache_write_tokens"`
	} `json:"prompt_tokens_details"`
	DSHit       int `json:"prompt_cache_hit_tokens"`
	DSMiss      int `json:"prompt_cache_miss_tokens"`
	CacheRead   int `json:"cache_read_input_tokens"`
	CacheCreate int `json:"cache_creation_input_tokens"`
	// OpenRouter：usage.cost（美元）与 prompt_tokens_details.cache_write_tokens
	Cost *float64 `json:"cost"`
	// OpenRouter BYOK（自带供应商 Key）：usage.cost 只是 OpenRouter 的手续费，供应商那边的推理费在 cost_details.upstream_inference_cost
	IsBYOK      bool `json:"is_byok"`
	CostDetails *struct {
		UpstreamInferenceCost *float64 `json:"upstream_inference_cost"`
	} `json:"cost_details"`
}

// totalCost：本次调用的真实花费（美元）。BYOK 时 = OpenRouter 手续费 + 供应商推理费；没有 cost 返回 nil。
func (u *usageJSON) totalCost() *float64 {
	if u.Cost == nil {
		return nil
	}
	v := *u.Cost
	if u.IsBYOK && u.CostDetails != nil && u.CostDetails.UpstreamInferenceCost != nil {
		v += *u.CostDetails.UpstreamInferenceCost
	}
	return &v
}

func (u *usageJSON) usage() *Usage {
	if u == nil {
		return nil
	}
	out := &Usage{Input: u.Prompt, Output: u.Completion, Cost: u.totalCost()}
	if u.PromptDetails != nil {
		out.CachedInput, out.CacheWrite = u.PromptDetails.Cached, max(u.PromptDetails.CacheCreate, u.PromptDetails.CacheWrite)
	}
	out.CachedInput = max(out.CachedInput, u.DSHit, u.CacheRead)
	out.CacheWrite = max(out.CacheWrite, u.CacheCreate)
	if out.Input == 0 && u.DSHit+u.DSMiss > 0 {
		out.Input = u.DSHit + u.DSMiss
	}
	// Anthropic 风格的 input_tokens 不含缓存部分：缓存读写之和超过 prompt_tokens 时，补回到输入总数里
	if sum := out.CachedInput + out.CacheWrite; sum > out.Input {
		out.Input += sum
	}
	return out
}

// ParseUsage 解析一段 usage JSON（供 /v1 透传时计量用）；无法解析返回 nil。
func ParseUsage(raw []byte) *Usage {
	var u usageJSON
	if len(raw) == 0 || json.Unmarshal(raw, &u) != nil {
		return nil
	}
	return u.usage()
}

// Event 是网关向上层产出的标准事件。
type Event struct {
	Text      string // 增量正文
	Reasoning string // 增量思考
	// ReasoningSummary 为 true 表示 Reasoning 是上游给的思考摘要（reasoning_summary / reasoning.summary）。
	ReasoningSummary bool
	Usage            *Usage
	ToolCalls        []ToolCall // 流结束时一次性给出完整的工具调用
	Err              error
	// RequestIDs 只在“元信息事件”里有值（其余字段都为空）：上游响应头里的请求 ID 候选，用来之后在上游日志里找这次调用的实际花费。
	RequestIDs []string
	// ChannelID / UpstreamModel 由路由层补在元信息事件上。
	ChannelID, UpstreamModel string
	// FinishReason 是上游给出的结束原因（stop | length | tool_calls | max_tokens …），只在带它的那个分片上有值。
	// length / max_tokens 表示输出被 max_tokens 截断（见 Truncated）。
	FinishReason string
	// State 是本轮助手消息需要在下一轮带回的不透明状态（见 Message.State），在工具调用事件之前或同时给出。
	State json.RawMessage
}

// Truncated 报告结束原因是不是“输出达到长度上限被截断”。
func Truncated(finish string) bool {
	switch strings.ToLower(finish) {
	case "length", "max_tokens", "max_output_tokens", "model_length":
		return true
	}
	return false
}

// IsMeta 报告这是不是只带元信息的事件（不算作“已经开始输出”）。
func (e Event) IsMeta() bool {
	return len(e.RequestIDs) > 0 && e.Text == "" && e.Reasoning == "" && e.Usage == nil && len(e.ToolCalls) == 0 && e.Err == nil && e.FinishReason == ""
}

// requestIDHeaders 是 One API / New API 及其前置网关可能带请求 ID 的响应头（按可信度排序）。
var requestIDHeaders = []string{"X-Oneapi-Request-Id", "X-New-Api-Request-Id", "X-Api-Request-Id"}

// RequestIDsOf 取响应头里所有可能的请求 ID（去重、限长）。
func RequestIDsOf(h http.Header) []string {
	var out []string
	for _, k := range requestIDHeaders {
		v := strings.TrimSpace(h.Get(k))
		if v == "" || len(v) > 80 || strings.ContainsAny(v, ",| ") || slices.Contains(out, v) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// BodyID 校验响应体里的 id（OpenRouter 的 generation id 形如 gen-…；其它上游多为 chatcmpl-…），不合格返回空串。
// 响应头没有请求 ID 时，它作为这一轮调用的请求 ID 候选：OpenRouter 可凭它查 /generation 补读实际花费。
func BodyID(id string) string {
	id = strings.TrimSpace(id)
	if id == "" || len(id) > 80 || strings.ContainsAny(id, ",| \t\r\n") {
		return ""
	}
	return id
}

// allowPrivate：是否允许模型请求连接内网地址（LUNARIS_ALLOW_PRIVATE_NET）。默认拒绝。
var allowPrivate atomic.Bool

// AllowPrivateNet 在启动时按配置设置；拒绝时请求返回 netguard.ErrBlocked。
func AllowPrivateNet(v bool) { allowPrivate.Store(v) }

// 流式请求等待响应头的上限：多数上游立刻回响应头，但部分网关要等第一个分片（推理模型长时间思考时可能超过 1 分钟）。
// 流式过程中没有空闲超时（Timeout 0），客户端侧的心跳由 httpapi 负责。
var client = &http.Client{Timeout: 0, CheckRedirect: netguard.CheckRedirect, Transport: &http.Transport{
	DialContext:           netguard.Dialer(allowPrivate.Load).DialContext,
	ResponseHeaderTimeout: 180 * time.Second,
	IdleConnTimeout:       90 * time.Second,
	ForceAttemptHTTP2:     true,
}}

// NoStreamHeaderTimeout 是非流式请求等待响应头的上限：非流式要等整段回答生成完才有响应头，不能沿用流式的 60 秒。
// 请求本身的总时长仍由调用方的 ctx 约束。
// 长回答（数万 token）非流式生成可能超过 10 分钟，这里放宽到 15 分钟。
var NoStreamHeaderTimeout = 15 * time.Minute

var clientNoStream = &http.Client{Timeout: 0, CheckRedirect: netguard.CheckRedirect, Transport: &http.Transport{
	DialContext:           netguard.Dialer(allowPrivate.Load).DialContext,
	ResponseHeaderTimeout: NoStreamHeaderTimeout,
	IdleConnTimeout:       90 * time.Second,
	ForceAttemptHTTP2:     true,
}}

// Client 供需要原样转发请求的调用方使用（开放 API）。
func Client() *http.Client { return client }

// ClientNoStream 同 Client，但等待响应头的上限按非流式请求放宽（见 NoStreamHeaderTimeout）。
func ClientNoStream() *http.Client { return clientNoStream }

func buildBody(r Request) []byte {
	m := map[string]any{
		"model":    r.Model,
		"messages": openaiMessages(r),
		"stream":   !r.NoStream,
	}
	if !r.NoStream {
		m["stream_options"] = map[string]any{"include_usage": true}
	}
	if r.Reasoning != nil {
		applyReasoning(m, r.Reasoning)
	} else if r.ReasoningEffort != "" {
		m["reasoning_effort"] = r.ReasoningEffort
	}
	oc := Caps{}
	if r.Provider != ProviderAzure { // Azure 在 azureAdjustBody 里按同一张表处理
		oc = capsForOpenAI(r) // 第三方兼容端点：零值，请求与以前完全一致
	}
	if r.Temperature != nil {
		if oc.Temperature != nil && !*oc.Temperature {
			r.drop("temperature", "该模型不接受")
		} else {
			m["temperature"] = *r.Temperature
		}
	}
	if r.TopP != nil {
		if oc.TopP != nil && !*oc.TopP {
			r.drop("top_p", "该模型不接受")
		} else {
			m["top_p"] = *r.TopP
		}
	}
	if r.MaxTokens > 0 {
		if oc.MaxTokensParam != "" {
			m[oc.MaxTokensParam] = r.MaxTokens
		} else {
			m["max_tokens"] = r.MaxTokens
		}
	}
	if _, has := m["reasoning_effort"]; !has && len(r.Tools) > 0 && oc.ToolsEffort != "" {
		m["reasoning_effort"] = oc.ToolsEffort
	}
	if len(r.Tools) > 0 {
		tools := make([]map[string]any, 0, len(r.Tools))
		for _, t := range r.Tools {
			tools = append(tools, map[string]any{"type": "function", "function": map[string]any{
				"name": t.Name, "description": t.Description, "parameters": t.Parameters}})
		}
		m["tools"] = tools
	}
	for k, v := range r.ExtraBody {
		if _, taken := m[k]; !taken {
			m[k] = v
		}
	}
	if r.Provider == ProviderAzure {
		azureAdjustBody(m, r)
	}
	b, _ := json.Marshal(m)
	return b
}

// ApplyReasoning 把思考档位写进一个原始请求体（开放 API 透传时按模型配置换算 reasoning_effort）。
func ApplyReasoning(m map[string]any, p *ReasoningParam) { applyReasoning(m, p) }

func applyReasoning(m map[string]any, p *ReasoningParam) {
	switch p.Param {
	case "reasoning_effort":
		m["reasoning_effort"] = p.Value
	case "thinking_budget": // Anthropic 风格
		m["thinking"] = map[string]any{"type": "enabled", "budget_tokens": p.Value}
	case "enable_thinking":
		m["enable_thinking"] = p.Value
	case "thinking_type": // DeepSeek / GLM 风格：thinking:{type:enabled|disabled}
		t := "disabled"
		if b, _ := p.Value.(bool); b {
			t = "enabled"
		}
		m["thinking"] = map[string]any{"type": t}
	case "extra_body_merge":
		if obj, ok := p.Value.(map[string]any); ok {
			for k, v := range obj {
				m[k] = v
			}
		}
	}
}

// Stream 调用上游流式接口（OpenAI 兼容 /chat/completions 或 Google Vertex AI 原生 :streamGenerateContent），把增量写入 out，结束时关闭 out。
func Stream(ctx context.Context, r Request, out chan<- Event) {
	defer close(out)
	switch r.Provider {
	case ProviderGemini:
		streamGemini(ctx, r, out)
		return
	case ProviderVertex:
		streamVertexProvider(ctx, r, out)
		return
	case ProviderAnthropic:
		streamAnthropic(ctx, r, out)
		return
	case ProviderBedrock:
		streamBedrock(ctx, r, out)
		return
	}
	if r.Provider != ProviderAzure && isVertexURL(r.BaseURL) { // 兼容旧配置：Vertex 渠道以 openai 类型保存、Base URL 指向 publishers/google
		streamVertex(ctx, r, out)
		return
	}
	if (r.Provider == ProviderOpenAI || r.Provider == "" || r.Provider == ProviderAzure) && useResponses(r) {
		streamResponses(ctx, r, out)
		return
	}
	url := strings.TrimRight(r.BaseURL, "/") + "/chat/completions"
	if r.Provider == ProviderAzure {
		url = azureURL(r)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(buildBody(r)))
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
	ids := RequestIDsOf(resp.Header)
	if len(ids) > 0 {
		select {
		case out <- Event{RequestIDs: ids}:
		case <-ctx.Done():
			return
		}
	}
	// 响应头没有请求 ID（如 OpenRouter）：用响应体里的 id 作这一轮的请求 ID 候选（每轮只发一次元信息事件）
	needBodyID := len(ids) == 0
	if r.NoStream {
		readWhole(ctx, resp.Body, out, needBodyID)
		return
	}
	acc := &toolAcc{}
	var rd rdAccumulator
	// 有的上游在每个分片里都带累计用量，调用方是逐个相加的：这里只保留最后一次，流结束（含出错、被取消）时发一次
	var usage *Usage
	sendUsage := func() {
		if usage == nil {
			return
		}
		u := usage
		usage = nil
		out <- Event{Usage: u}
	}
	defer sendUsage()
	flush := func() {
		sendUsage()
		if final := acc.result(); len(final) > 0 {
			if st := rd.state(); st != nil && r.KeepReasoningDetails { // OpenRouter：工具调用轮次必须把 reasoning_details 原样带回
				out <- Event{State: st}
			}
			out <- Event{ToolCalls: final}
		}
	}

	idle := newIdleBody(resp.Body)
	defer idle.stop()
	sc := bufio.NewScanner(idle)
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		ev, tcs, ok := parseChunk(data)
		if r.KeepReasoningDetails {
			rd.add(chunkReasoningDetails(data))
		}
		if mid := midStreamError(data); mid != nil { // OpenRouter 等：HTTP 200 之后在流里给出 error 对象
			sendUsage()
			out <- Event{Err: mid}
			return
		}
		if needBodyID {
			if id := BodyID(chunkID(data)); id != "" {
				needBodyID = false
				select {
				case out <- Event{RequestIDs: []string{id}}:
				case <-ctx.Done():
					return
				}
			}
		}
		for _, tc := range tcs {
			acc.add(tc)
		}
		if !ok {
			continue
		}
		if ev.Usage != nil {
			usage = laterUsage(usage, ev.Usage)
			ev.Usage = nil
			if ev.Text == "" && ev.Reasoning == "" && ev.FinishReason == "" {
				continue
			}
		}
		select {
		case out <- ev:
		case <-ctx.Done():
			return
		}
	}
	if err := sc.Err(); err != nil && ctx.Err() == nil {
		sendUsage()
		out <- Event{Err: err}
		return
	}
	flush()
}

// laterUsage 合并同一次调用里先后收到的两份累计用量：以后一份为准；后一份是空的（个别网关在末尾补一个全 0 的 usage）则保留前一份。
func laterUsage(prev, next *Usage) *Usage {
	if prev == nil {
		return next
	}
	if next.Input+next.Output == 0 {
		return prev
	}
	if next.Cost == nil {
		next.Cost = prev.Cost
	}
	return next
}

// toolAcc 把流式的 tool_calls 增量累积成完整的调用列表，兼容并行调用的几种写法：
//   - 标准写法：每个调用有自己的 index，只有第一个分片带 id / name，后续分片只有 arguments；
//   - 部分转发网关把所有并行调用都写成 index 0（或省略 index），靠 id 区分：id 变了就是新调用；
//   - 没有 id 的网关：同一 index 上 name 再次出现，且之前的参数已是完整 JSON，也视为新调用；
//   - 每个分片都重复带 id / name（同一个）：视为同一调用的延续。
type toolAcc struct {
	calls []*ToolCall
	cur   map[int]*ToolCall // 上游 index → 当前正在累积的调用
}

// add 累积一个增量，返回它所属调用的序号（按出现顺序，从 0 起）与是否是新调用的第一个分片。
func (a *toolAcc) add(tc toolDelta) (pos int, isNew bool) {
	if a.cur == nil {
		a.cur = map[int]*ToolCall{}
	}
	c := a.cur[tc.Index]
	switch {
	case c == nil:
	case tc.ID != "" && c.ID != "" && tc.ID != c.ID:
		c = nil
	case tc.ID == "" && tc.Function.Name != "" && c.Function.Name != "" && json.Valid([]byte(c.Function.Arguments)):
		c = nil
	}
	if c == nil {
		c = &ToolCall{}
		a.cur[tc.Index] = c
		a.calls = append(a.calls, c)
		isNew = true
	}
	pos = slices.Index(a.calls, c)
	if tc.ID != "" {
		c.ID = tc.ID
	}
	if tc.Function.Name != "" && c.Function.Name == "" {
		c.Function.Name = tc.Function.Name
	}
	c.Function.Arguments += tc.Function.Arguments
	return pos, isNew
}

// ToolStream 在原样转发上游流式响应（开放 API /v1）时，把 tool_calls 增量就地归一化，规则与 toolAcc（对话路径）相同：
// 并行调用全部写成 index 0 / 省略 index、缺 id、重复 id 的上游，转发给客户端后都变成标准写法——
// 每个调用一个从 0 递增的 index，第一个分片带唯一非空 id、type 与 name，后续分片只有 arguments。
// 这样按 index 累积的客户端（OpenAI SDK、编码代理）拿到的调用与对话路径工具循环看到的一致。
type ToolStream struct {
	acc      toolAcc
	ids      []string
	nameSent []bool
	seen     map[string]bool
	prefix   string
}

// NewToolStream 的 prefix 用于生成缺失 / 重复的 id（如 "call_ab12"，结果为 call_ab12_0、call_ab12_1 …）。
func NewToolStream(prefix string) *ToolStream {
	return &ToolStream{prefix: prefix, seen: map[string]bool{}}
}

// Rewrite 归一化一个 choices[0].delta.tool_calls 数组（JSON 解析后的原始值），返回改写后的数组。
func (t *ToolStream) Rewrite(raw []any) []any {
	out := make([]any, 0, len(raw))
	for _, item := range raw {
		b, _ := json.Marshal(item)
		var d toolDelta
		if json.Unmarshal(b, &d) != nil || (d.ID == "" && d.Function.Name == "" && d.Function.Arguments == "") {
			continue // 什么都没有的空分片：不转发，也不当作新调用
		}
		pos, isNew := t.acc.add(d)
		m := map[string]any{"index": pos}
		fn := map[string]any{"arguments": d.Function.Arguments}
		if isNew {
			id := d.ID
			if id == "" || t.seen[id] {
				id = fmt.Sprintf("%s_%d", t.prefix, pos)
				for t.seen[id] {
					id += "x"
				}
			}
			t.seen[id] = true
			t.ids = append(t.ids, id)
			t.nameSent = append(t.nameSent, false)
			m["id"], m["type"] = id, "function"
		}
		if d.Function.Name != "" && !t.nameSent[pos] {
			fn["name"] = d.Function.Name
			t.nameSent[pos] = true
		}
		m["function"] = fn
		out = append(out, m)
	}
	return out
}

// Len 是目前为止出现过的调用数。
func (t *ToolStream) Len() int { return len(t.acc.calls) }

// EmptyArgs 返回参数仍为空的调用序号：结束前补一个 "{}" 分片，避免客户端拿空字符串去解析。
func (t *ToolStream) EmptyArgs() []int {
	var out []int
	for i, c := range t.acc.calls {
		if strings.TrimSpace(c.Function.Arguments) == "" {
			out = append(out, i)
		}
	}
	return out
}

// MarkFilled 把参数仍为空的调用记为 "{}"（调用方已经为它们补发了 "{}" 分片）。
func (t *ToolStream) MarkFilled() {
	for _, c := range t.acc.calls {
		if strings.TrimSpace(c.Function.Arguments) == "" {
			c.Function.Arguments = "{}"
		}
	}
}

// Calls 返回累积完成的调用（id 为转发给客户端的 id）。
func (t *ToolStream) Calls() []ToolCall {
	out := make([]ToolCall, 0, len(t.acc.calls))
	for i, c := range t.acc.calls {
		cc := *c
		cc.ID, cc.Type = t.ids[i], "function"
		if strings.TrimSpace(cc.Function.Arguments) == "" {
			cc.Function.Arguments = "{}"
		}
		out = append(out, cc)
	}
	return out
}

// result 按出现顺序给出完整的调用（什么都没有的空壳丢弃）。
func (a *toolAcc) result() []ToolCall {
	final := make([]ToolCall, 0, len(a.calls))
	for _, c := range a.calls {
		if c.Function.Name == "" && c.Function.Arguments == "" && c.ID == "" {
			continue
		}
		c.Type = "function"
		if strings.TrimSpace(c.Function.Arguments) == "" {
			c.Function.Arguments = "{}"
		}
		final = append(final, *c)
	}
	return final
}

type toolDelta struct {
	Index    int    `json:"index"`
	ID       string `json:"id"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

// reasoningText 从 delta.reasoning 里取文本：字符串，或 {summary: "..."} / {content: "..."}。
func reasoningText(raw json.RawMessage) (text string, summary bool) {
	if len(raw) == 0 || string(raw) == "null" {
		return "", false
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, false
	}
	var o struct {
		Summary json.RawMessage `json:"summary"`
		Content string          `json:"content"`
		Text    string          `json:"text"`
	}
	if json.Unmarshal(raw, &o) != nil {
		return "", false
	}
	if t := summaryText(o.Summary); t != "" {
		return t, true
	}
	if o.Content != "" {
		return o.Content, false
	}
	return o.Text, false
}

// summaryText：summary 可能是字符串，也可能是 [{type:"summary_text", text:"..."}]。
func summaryText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var arr []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &arr) == nil {
		var sb strings.Builder
		for _, a := range arr {
			sb.WriteString(a.Text)
		}
		return sb.String()
	}
	return ""
}

func parseChunk(data string) (Event, []toolDelta, bool) {
	var c struct {
		Choices []struct {
			Delta struct {
				Content          string          `json:"content"`
				ReasoningContent string          `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
				ReasoningSummary json.RawMessage `json:"reasoning_summary"`
				ToolCalls        []toolDelta     `json:"tool_calls"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *usageJSON `json:"usage"`
	}
	if json.Unmarshal([]byte(data), &c) != nil {
		return Event{}, nil, false
	}
	var ev Event
	var tcs []toolDelta
	if len(c.Choices) > 0 {
		d := c.Choices[0].Delta
		ev.Text = d.Content
		ev.Reasoning = d.ReasoningContent
		if ev.Reasoning == "" {
			ev.Reasoning, ev.ReasoningSummary = reasoningText(d.Reasoning)
		}
		if ev.Reasoning == "" {
			if t := summaryText(d.ReasoningSummary); t != "" {
				ev.Reasoning, ev.ReasoningSummary = t, true
			}
		}
		tcs = d.ToolCalls
		ev.FinishReason = c.Choices[0].FinishReason
	}
	if c.Usage != nil {
		ev.Usage = c.Usage.usage()
	}
	return ev, tcs, ev.Text != "" || ev.Reasoning != "" || ev.Usage != nil || ev.FinishReason != ""
}

// chunkID 取一个分片 / 响应体顶层的 id 字段（解析失败返回空串）。
func chunkID(data string) string {
	var c struct {
		ID string `json:"id"`
	}
	if json.Unmarshal([]byte(data), &c) != nil {
		return ""
	}
	return c.ID
}

// readWhole 读取非流式响应，拆成与流式相同的事件。needID 为 true 时（响应头没有请求 ID）先发一个带响应体 id 的元信息事件。
func readWhole(ctx context.Context, body io.Reader, out chan<- Event, needID bool) {
	raw, err := io.ReadAll(io.LimitReader(body, 32<<20))
	if err != nil {
		out <- Event{Err: err}
		return
	}
	evs, err := ParseResponse(raw)
	if err != nil {
		out <- Event{Err: err}
		return
	}
	if needID {
		if id := BodyID(chunkID(string(raw))); id != "" {
			evs = append([]Event{{RequestIDs: []string{id}}}, evs...)
		}
	}
	for _, e := range evs {
		select {
		case out <- e:
		case <-ctx.Done():
			return
		}
	}
}

// ParseResponse 把一段非流式 chat/completions 响应拆成与流式相同顺序的事件：思考、正文、用量、工具调用。
// 工具调用的 type 补为 function、空参数补为 "{}"（id 不在这里处理，见调用方的归一化）。
func ParseResponse(raw []byte) ([]Event, error) {
	var c struct {
		Choices []struct {
			Message struct {
				Content          any             `json:"content"`
				ReasoningContent string          `json:"reasoning_content"`
				Reasoning        json.RawMessage `json:"reasoning"`
				ReasoningSummary json.RawMessage `json:"reasoning_summary"`
				ToolCalls        []ToolCall      `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *usageJSON `json:"usage"`
	}
	if json.Unmarshal(raw, &c) != nil || len(c.Choices) == 0 {
		return nil, errors.New("上游返回的内容无法解析")
	}
	m := c.Choices[0].Message
	var evs []Event
	reasoning, summary := m.ReasoningContent, false
	if reasoning == "" {
		reasoning, summary = reasoningText(m.Reasoning)
	}
	if reasoning == "" {
		if t := summaryText(m.ReasoningSummary); t != "" {
			reasoning, summary = t, true
		}
	}
	if reasoning != "" {
		evs = append(evs, Event{Reasoning: reasoning, ReasoningSummary: summary})
	}
	if s := contentText(m.Content); s != "" {
		evs = append(evs, Event{Text: s})
	}
	if c.Usage != nil {
		evs = append(evs, Event{Usage: c.Usage.usage()})
	}
	if len(m.ToolCalls) > 0 {
		for i := range m.ToolCalls {
			m.ToolCalls[i].Type = "function"
			if strings.TrimSpace(m.ToolCalls[i].Function.Arguments) == "" {
				m.ToolCalls[i].Function.Arguments = "{}"
			}
		}
		evs = append(evs, Event{ToolCalls: m.ToolCalls})
	}
	if f := c.Choices[0].FinishReason; f != "" {
		evs = append(evs, Event{FinishReason: f})
	}
	return evs, nil
}

// contentText 取非流式响应里的正文：字符串，或 [{type:"text", text:"..."}] 分段。
func contentText(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var sb strings.Builder
		for _, p := range c {
			if m, ok := p.(map[string]any); ok {
				if t, ok := m["text"].(string); ok {
					sb.WriteString(t)
				}
			}
		}
		return sb.String()
	}
	return ""
}
