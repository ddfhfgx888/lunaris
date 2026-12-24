package gateway

// 多厂商协议支持：同一个 Request / Event 抽象，按 Request.Provider 选择上游协议。
//
//	""、openai   OpenAI 兼容（默认；含 New API / One API / OpenRouter / 旧的 Vertex 兼容配置）
//	gemini       Google Gemini API 原生（generativelanguage.googleapis.com，x-goog-api-key）
//	vertex       Google Vertex AI 原生（Gemini 走 generateContent，Claude 走 streamRawPredict；API Key 或服务账号 JSON）
//	anthropic    Anthropic Messages API 原生
//	azure        Azure OpenAI / Foundry（OpenAI 协议，端点、部署名、api-version、api-key 头不同）
//	bedrock      AWS Bedrock Runtime Converse / ConverseStream（SigV4 或 Bedrock API Key）
//
// 凭据一律来自 Request.APIKey（渠道密钥，加密存储），这里不记录、不输出。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

const (
	ProviderOpenAI    = "openai"
	ProviderGemini    = "gemini"
	ProviderVertex    = "vertex"
	ProviderAnthropic = "anthropic"
	ProviderAzure     = "azure"
	ProviderBedrock   = "bedrock"
)

// ProviderCfg 是各协议的附加配置；只填该协议用得到的字段。
type ProviderCfg struct {
	Region           string            // bedrock：AWS 区域；vertex：见 Location
	Project          string            // vertex：GCP 项目 ID（服务账号 JSON 里有 project_id 时可省略）
	Location         string            // vertex：区域，global 或 us-central1 等
	APIVersion       string            // azure：空 = 用 v1 路由（无需 api-version）；非空 = 旧式 /openai/deployments/... 加 api-version
	AnthropicVersion string            // anthropic：anthropic-version 头，空则用默认
	AnthropicBeta    string            // anthropic：anthropic-beta 头（逗号分隔），可空
	Deployments      map[string]string // azure：本平台上游模型名 → 部署名；没有映射时模型名即部署名
	API              string            // openai / azure：调用哪个接口——空 = 自动（只有直连 OpenAI / Azure 且模型要求时才用 Responses）| responses | chat
	// BedrockBearer：bedrock 凭据是 Bedrock API Key（Authorization: Bearer），而不是 AWS 访问密钥。由 APIKey 的形状自动判断，无需配置。
}

// ProviderState 是 Message.State / Event.State 的信封：P 标明产生它的协议，只有同协议的适配器才会回放 V。
type ProviderState struct {
	P string          `json:"p"`
	V json.RawMessage `json:"v"`
	// B 是 Claude thinking 块的绑定指纹（见 thinking_binding.go），其它协议为空。
	B *thinkingBinding `json:"b,omitempty"`
}

func wrapState(p string, v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	out, _ := json.Marshal(ProviderState{P: p, V: b})
	return out
}

// stateOf 取出某协议的状态（协议不符、解析失败都返回 nil）。
func stateOf(raw json.RawMessage, p string) json.RawMessage {
	if len(raw) == 0 {
		return nil
	}
	var s ProviderState
	if json.Unmarshal(raw, &s) != nil || s.P != p {
		return nil
	}
	return s.V
}

var toolIDOK = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)

// SafeToolID 把工具调用 ID 规整成各家都接受的形式（Anthropic / Bedrock 只接受 [a-zA-Z0-9_-]{1,64}；OpenAI 限 40 字符）。
// tool_use 与 tool_result 两侧用同一个函数，所以映射一致。Gemini 3 的签名会拼在 ID 里（见 vertex.go），它们会被这里压成短 ID。
func SafeToolID(id string) string {
	if toolIDOK.MatchString(id) && len(id) <= 40 {
		return id
	}
	sum := sha256.Sum256([]byte(id))
	return "call_" + hex.EncodeToString(sum[:])[:24]
}

// openaiMessages 生成发给 OpenAI 兼容上游的 messages：
// 过长 / 带特殊字符的工具调用 ID（Gemini 的签名 ID）压成短 ID；OpenRouter 渠道回放 reasoning_details。
func openaiMessages(r Request) []any {
	out := make([]any, 0, len(r.Messages))
	for _, m := range r.Messages {
		needID := false
		for _, tc := range m.ToolCalls {
			if SafeToolID(tc.ID) != tc.ID {
				needID = true
			}
		}
		if m.ToolCallID != "" && SafeToolID(m.ToolCallID) != m.ToolCallID {
			needID = true
		}
		rd := json.RawMessage(nil)
		if r.KeepReasoningDetails && m.Role == "assistant" {
			rd = stateOf(m.State, "openrouter")
		}
		if !needID && rd == nil {
			out = append(out, m)
			continue
		}
		mm := m
		if needID {
			mm.ToolCalls = append([]ToolCall(nil), m.ToolCalls...)
			for i := range mm.ToolCalls {
				mm.ToolCalls[i].ID = SafeToolID(mm.ToolCalls[i].ID)
			}
			if mm.ToolCallID != "" {
				mm.ToolCallID = SafeToolID(mm.ToolCallID)
			}
		}
		if rd == nil {
			out = append(out, mm)
			continue
		}
		b, _ := json.Marshal(mm)
		var obj map[string]any
		_ = json.Unmarshal(b, &obj)
		var details any
		if json.Unmarshal(rd, &details) == nil {
			obj["reasoning_details"] = details
		}
		out = append(out, obj)
	}
	return out
}

// rdAccumulator 把流式 delta.reasoning_details 累积成完整数组：同一 (type, index) 的文本分片拼接，签名取最新值。
type rdAccumulator struct {
	items []map[string]any
	key   map[string]int
}

func (a *rdAccumulator) add(raw json.RawMessage) {
	var arr []map[string]any
	if len(raw) == 0 || json.Unmarshal(raw, &arr) != nil {
		return
	}
	if a.key == nil {
		a.key = map[string]int{}
	}
	for _, it := range arr {
		k := ""
		if t, _ := it["type"].(string); t != "" {
			k = t
			if idx, ok := it["index"]; ok {
				b, _ := json.Marshal(idx)
				k += "#" + string(b)
			} else if id, _ := it["id"].(string); id != "" {
				k += "@" + id
			}
		}
		if i, ok := a.key[k]; ok && k != "" {
			cur := a.items[i]
			for f, v := range it {
				if s, isStr := v.(string); isStr && (f == "text" || f == "summary" || f == "data") {
					if prev, _ := cur[f].(string); prev != "" && f != "data" {
						cur[f] = prev + s
						continue
					}
				}
				cur[f] = v
			}
			continue
		}
		if k != "" {
			a.key[k] = len(a.items)
		}
		a.items = append(a.items, it)
	}
}

func (a *rdAccumulator) state() json.RawMessage {
	if len(a.items) == 0 {
		return nil
	}
	return wrapState("openrouter", a.items)
}

// chunkReasoningDetails 取流式分片 choices[0].delta.reasoning_details（没有则 nil）。
func chunkReasoningDetails(data string) json.RawMessage {
	var c struct {
		Choices []struct {
			Delta struct {
				RD json.RawMessage `json:"reasoning_details"`
			} `json:"delta"`
		} `json:"choices"`
	}
	if json.Unmarshal([]byte(data), &c) != nil || len(c.Choices) == 0 {
		return nil
	}
	return c.Choices[0].Delta.RD
}

// midStreamError 识别 HTTP 200 之后流里才出现的错误（OpenRouter：顶层 error 对象，finish_reason 为 error）。
// 其它上游的分片没有顶层 error，返回 nil。
func midStreamError(data string) error {
	if !strings.Contains(data, `"error"`) {
		return nil
	}
	var c struct {
		Error *struct {
			Code    any    `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(data), &c) != nil || c.Error == nil {
		return nil
	}
	status := 502
	switch v := c.Error.Code.(type) {
	case float64:
		status = int(v)
	case string:
		if n, err := strconv.Atoi(v); err == nil {
			status = n
		}
	}
	if status < 400 || status > 599 {
		status = 502
	}
	body, _ := json.Marshal(map[string]any{"error": map[string]any{"code": status, "message": c.Error.Message}})
	return &UpstreamError{Status: status, Body: string(body)}
}

// ---------- Azure OpenAI ----------

// azureDeployment 返回上游模型名对应的部署名（没有映射时模型名即部署名）。
func azureDeployment(r Request) string {
	if d := strings.TrimSpace(r.Cfg.Deployments[r.Model]); d != "" {
		return d
	}
	return r.Model
}

// azureURL：无 api-version 配置时用 v1 路由 {endpoint}/openai/v1/chat/completions（model 字段 = 部署名）；
// 配置了 api-version 时用旧式 {endpoint}/openai/deployments/{部署名}/chat/completions?api-version=。
func azureBase(r Request) string {
	base := strings.TrimRight(strings.TrimSpace(r.BaseURL), "/")
	base = strings.TrimSuffix(base, "/openai/v1")
	return strings.TrimSuffix(base, "/openai")
}

func azureURL(r Request) string {
	base := azureBase(r)
	if v := strings.TrimSpace(r.Cfg.APIVersion); v != "" {
		return base + "/openai/deployments/" + url.PathEscape(azureDeployment(r)) + "/chat/completions?api-version=" + url.QueryEscape(v)
	}
	return base + "/openai/v1/chat/completions"
}

func azureAuth(req *http.Request, r Request) {
	// Azure 用 api-key 头（也接受 Authorization: Bearer <Entra 令牌>，但本版本只支持密钥，见 docs/PROVIDERS.md）。
	// 新版文档示例用 Authorization: Bearer，经典写法是 api-key 头：两个都带，同一把密钥
	req.Header.Set("api-key", r.APIKey)
	req.Header.Set("Authorization", "Bearer "+r.APIKey)
}

// azureAdjustBody：v1 路由里 model 必须是部署名；旧式路由的部署名在 URL 里。
// 推理模型不接受 max_tokens / temperature / top_p 等，由能力表决定（caps.go），不再按模型名硬编码。
func azureAdjustBody(m map[string]any, r Request) {
	dep := azureDeployment(r)
	if strings.TrimSpace(r.Cfg.APIVersion) == "" {
		m["model"] = dep
	} else {
		delete(m, "model")
	}
	c, ok := ResolveCaps(r.Model, r.CapRules)
	if !ok {
		c, _ = ResolveCaps(dep, r.CapRules) // 部署名常带模型名，按部署名再找一次
	}
	if p := c.MaxTokensParam; p != "" && p != "max_tokens" {
		if v, ok := m["max_tokens"]; ok {
			m[p] = v
			delete(m, "max_tokens")
		}
	}
	if c.Temperature != nil && !*c.Temperature {
		if _, ok := m["temperature"]; ok {
			delete(m, "temperature")
			r.drop("temperature", "该模型不接受")
		}
	}
	if c.TopP != nil && !*c.TopP {
		if _, ok := m["top_p"]; ok {
			delete(m, "top_p")
			r.drop("top_p", "该模型不接受")
		}
	}
}
