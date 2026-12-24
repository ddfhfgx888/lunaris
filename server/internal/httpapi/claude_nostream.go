package httpapi

import (
	"context"
	"encoding/json"
	"regexp"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// Claude 路线（claude / haiku / sonnet / opus，以及 fable；经 New API 一类上游转 Bedrock）：
// 其流式转换在工具结果之后的回复里会夹带“tool result appears empty”之类的内心独白，同一请求体非流式则不会。
// 因此工具循环里“上一条消息是 tool 结果”的轮次改用非流式调用，网关再把完整响应拆成与流式相同的事件，
// 上层与客户端的 SSE 协议不变。第一轮（用户消息后的第一次调用）仍然流式。
// 平台设置 claude_nostream_after_tools 为 {"enabled": false} 时恢复全部流式，缺省开启。

var claudeUpstreamRe = regexp.MustCompile(`(?i)claude|haiku|sonnet|opus|fable`)

func isClaudeUpstream(upstream string) bool { return claudeUpstreamRe.MatchString(upstream) }

// afterToolResult：这一轮请求的最后一条消息是不是工具结果。
func afterToolResult(msgs []gateway.Message) bool {
	return len(msgs) > 0 && msgs[len(msgs)-1].Role == "tool"
}

// sseKeepAliveEvery 是等待上游输出期间发送 SSE 心跳（注释行）的间隔；变量以便测试缩短。
var sseKeepAliveEvery = 15 * time.Second

func (s *Server) claudeNoStreamAfterTools(ctx context.Context) bool {
	var v json.RawMessage
	if s.DB == nil || s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='claude_nostream_after_tools'`).Scan(&v) != nil {
		return true
	}
	var m struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(v, &m) != nil || m.Enabled == nil {
		return true
	}
	return *m.Enabled
}
