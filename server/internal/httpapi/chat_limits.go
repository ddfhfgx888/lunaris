package httpapi

import (
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 输出长度与长连接：
//   - 请求没带 maxTokens 时，不再“不传”（部分上游 / 网关此时默认 4096 或 8192，长回答、长思考会被截断，Claude 经 Bedrock 尤其如此），
//     而是按模型的 maxOutput 传；模型没配置 maxOutput 时，只对已知“缺省值很小”的厂商（Claude）给较大默认值，其余仍不传（用上游自己的上限）。
//   - 思考预算型档位（thinking.budget_tokens）与正文共享 max_tokens：保证 max_tokens 比预算多出至少 8192。
//   - 有上下文窗口时，max_tokens 不超过“窗口 − 估算输入”。
//   - 字段统一用 max_tokens（与开放 API 透传的归一化一致；OpenAI 兼容网关会自行换成 max_completion_tokens）。

const (
	claudeDefaultMaxOut = 32000
	claudeLegacyMaxOut  = 8192 // claude-3 / 3.5 系列的输出上限
	budgetHeadroom      = 8192
	minDefaultMaxOut    = 1024
	contextSafetyMargin = 512
	// 未指定 maxTokens 时的输出上限封顶：有的模型 maxOutput 是几十万甚至上百万（如 gemini-4），按它传给上游会被 OpenRouter 这类按
	// “max_tokens × 单价”预扣额度的网关直接拒绝（402）。思考预算型档位可以放宽到 maxDefaultOutWithBudget。
	maxDefaultOut           = 32768
	maxDefaultOutWithBudget = 65536
	maxExplicitOut          = 131072 // 用户显式指定的上限也封顶，避免被按 max_tokens 预扣额度的网关拒绝
)

var (
	claudeLegacyRe = regexp.MustCompile(`(?i)claude-3(?:[-.]5)?-(?:opus|sonnet|haiku)|claude-(?:instant|2)`)
)

// vendorDefaultMaxOut：模型没配置 maxOutput 时按上游名给的默认值；0 = 不传。
func vendorDefaultMaxOut(upstream string) int {
	if !isClaudeUpstream(upstream) {
		return 0
	}
	if claudeLegacyRe.MatchString(upstream) {
		return claudeLegacyMaxOut
	}
	return claudeDefaultMaxOut
}

// defaultMaxTokens 计算请求没带 maxTokens 时的输出上限；0 表示不传。
func defaultMaxTokens(mi *modelInfo, upstream string, rp *gateway.ReasoningParam, estInput int) int {
	out := mi.MaxOutput
	if out <= 0 {
		out = vendorDefaultMaxOut(upstream)
	}
	limit := maxDefaultOut
	if rp != nil && rp.Param == "thinking_budget" {
		if b, ok := asInt(rp.Value); ok && b > 0 {
			if out < b+budgetHeadroom {
				out = b + budgetHeadroom
			}
			limit = min(max(limit, b+budgetHeadroom), maxDefaultOutWithBudget)
		}
	}
	if out <= 0 {
		return 0
	}
	if out > limit {
		out = limit
	}
	if mi.ContextWindow > 0 {
		if avail := mi.ContextWindow - estInput - contextSafetyMargin; avail < out {
			out = max(avail, minDefaultMaxOut)
		}
	}
	return out
}

// applyMaxTokens 把输出上限写进请求：显式值夹到模型上限；否则用默认值。
func applyMaxTokens(req *gateway.Request, mi *modelInfo, explicit *int, rp *gateway.ReasoningParam, estInput int) {
	if explicit != nil {
		req.MaxTokens = min(mi.clampMaxTokens(*explicit), maxExplicitOut)
	} else {
		req.MaxTokens = defaultMaxTokens(mi, req.Model, rp, estInput)
	}
}

// ---------- 心跳 ----------

// keepAliveSink 包装 SSE 出口：任何时候（包括工具执行、生图等待、非流式调用期间）连续 sseKeepAliveEvery 没有输出就发一行注释心跳，
// 避免 Cloudflare（100 秒）/ 反向代理因空闲断开。所有写入加锁，可被多个协程使用。
type keepAliveSink struct {
	mu    sync.Mutex
	inner emitter
	ka    interface{ keepAlive() }
	last  time.Time
	stop  chan struct{}
	once  sync.Once
}

func startKeepAlive(e emitter) (emitter, func()) {
	ka, ok := e.(interface{ keepAlive() })
	if !ok {
		return e, func() {}
	}
	k := &keepAliveSink{inner: e, ka: ka, last: time.Now(), stop: make(chan struct{})}
	every := sseKeepAliveEvery
	go func() {
		t := time.NewTicker(max(every/3, time.Millisecond))
		defer t.Stop()
		for {
			select {
			case <-k.stop:
				return
			case <-t.C:
				k.mu.Lock()
				if time.Since(k.last) >= every {
					k.ka.keepAlive()
					k.last = time.Now()
				}
				k.mu.Unlock()
			}
		}
	}()
	return k, func() { k.once.Do(func() { close(k.stop) }) }
}

func (k *keepAliveSink) send(event string, v any) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.inner.send(event, v)
	k.last = time.Now()
}

func (k *keepAliveSink) keepAlive() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.ka.keepAlive()
	k.last = time.Now()
}

// truncatedNote 是回答因长度被截断时给模型续写用的提示（客户端“继续生成”发送的文字）。
const continuePrompt = "请接着上面的内容继续"

func isTruncatedFinish(f string) bool { return gateway.Truncated(strings.TrimSpace(f)) }
