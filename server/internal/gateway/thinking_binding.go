package gateway

// thinking 块绑定（厂商称 preserved thinking / prefix check）：较新的 Claude 会把每个 thinking 块与产生它时的
// system、tools、之前的消息、以及前一个 thinking 块绑定；其中任何一项变了，再带回这个块就可能得到
// 400 “The block is bound to a different conversation”。
//
// 两层处理，直连 Anthropic、Vertex 上的 Claude、Bedrock Converse 共用：
//  1. 预防：保存 thinking 块时一并保存指纹（thinkingBinding）；回放前重算，对不上的不再带回。
//     进行中的工具轮例外：厂商要求该轮的 thinking 块全部带回，所以即使对不上也原样发送。
//  2. 重试：仍收到上述 400、且还没有输出任何内容时，去掉历史里全部 thinking 块重试一次。
//
// 依据是 2026-12-22 查阅的厂商文档，没有对真实接口验证过；见 docs/PROVIDERS.md。

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"
)

// thinkingBinding 是一组 thinking 块产生时所处的上下文，只存哈希，不存内容。
type thinkingBinding struct {
	Model  string `json:"m"`
	System string `json:"s"`
	Tools  string `json:"t"`
	Prefix string `json:"p"` // 这条助手消息之前的全部非 system 消息（不含 thinking 块）
	// After 是那次请求实际带上的最后一组 thinking 块的 ID；空 = 一组都没带。
	// 厂商要求带回的块首尾相接，所以当时没带的块，之后也不能再放回来。
	After string `json:"a"`
}

func (b thinkingBinding) sameContext(o thinkingBinding) bool {
	return b.Model == o.Model && b.System == o.System && b.Tools == o.Tools && b.Prefix == o.Prefix
}

// thinkingReplay 是一次上游请求的 thinking 回放情况。
type thinkingReplay struct {
	provider string
	binding  thinkingBinding // 本次请求将产生的 thinking 块的指纹
	sent     int             // 实际带回了几条消息的 thinking 块
	dropped  int             // 去掉了几条消息的 thinking 块
}

// state 生成要交给上层保存的状态；没有需要保存的内容时返回 nil。
// 去掉过历史块时，即使这一轮没有 thinking 也要留一个空状态，下一轮才知道那些块不能再放回来。
func (t *thinkingReplay) state(blocks []map[string]any) json.RawMessage {
	if len(blocks) == 0 {
		if t.dropped == 0 {
			return nil
		}
		blocks = []map[string]any{}
	}
	v, err := json.Marshal(blocks)
	if err != nil {
		return nil
	}
	out, _ := json.Marshal(ProviderState{P: t.provider, V: v, B: &t.binding})
	return out
}

func shortHash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

func hashTools(tools []ToolDef) string {
	type tool struct {
		N, D string
		P    any
	}
	list := make([]tool, 0, len(tools))
	for _, t := range tools {
		p := t.Parameters
		// 请求体构造时会给缺 type 的 schema 补 object（就地修改），这里先按补过的算，前后才一致
		if m, _ := p.(map[string]any); m == nil {
			p = map[string]any{"type": "object", "properties": map[string]any{}}
		} else if _, ok := m["type"]; !ok {
			c := make(map[string]any, len(m)+1)
			for k, v := range m {
				c[k] = v
			}
			c["type"] = "object"
			p = c
		}
		list = append(list, tool{t.Name, t.Description, p})
	}
	b, _ := json.Marshal(list)
	return shortHash(b)
}

// messageFingerprint 是一条消息参与绑定的内容：不含 State；工具参数按解析后的 JSON 算，键顺序与空白不影响结果。
func messageFingerprint(m Message) []byte {
	type call struct {
		ID, Name string
		Input    any
	}
	calls := make([]call, 0, len(m.ToolCalls))
	for _, tc := range m.ToolCalls {
		calls = append(calls, call{SafeToolID(tc.ID), tc.Function.Name, anthropicToolInput(tc.Function.Arguments)})
	}
	id := ""
	if m.ToolCallID != "" {
		id = SafeToolID(m.ToolCallID)
	}
	b, _ := json.Marshal(struct {
		Role    string
		Content any
		Calls   []call
		ID      string
	}{m.Role, m.Content, calls, id})
	return b
}

func isSystemRole(role string) bool { return role == "system" || role == "developer" }

// openRoundStart 返回进行中的工具轮从第几条消息开始；没有进行中的工具轮时返回 len(ms)。
// 紧跟在 tool 结果后面的 user 消息（例如附上的画面）与工具结果属于同一轮。
func openRoundStart(ms []Message) int {
	last := len(ms) - 1
	for last >= 0 && ms[last].Role != "assistant" {
		last--
	}
	if last < 0 || len(ms[last].ToolCalls) == 0 || last+1 >= len(ms) || ms[last+1].Role != "tool" {
		return len(ms)
	}
	for i := last - 1; i >= 0; i-- {
		switch {
		case ms[i].Role == "assistant" || ms[i].Role == "tool" || isSystemRole(ms[i].Role):
		case i > 0 && ms[i-1].Role == "tool":
		default:
			return i + 1
		}
	}
	return 0
}

// prepareThinking 决定历史里哪些 thinking 块可以带回，返回去掉了其余块的请求（不改动传入的 Messages）。
// stripAll 为 true 时全部去掉（收到绑定 400 之后的重试）。
func prepareThinking(r Request, provider string, stripAll bool) (Request, *thinkingReplay) {
	run := &thinkingReplay{provider: provider, binding: thinkingBinding{Model: r.Model, Tools: hashTools(r.Tools)}}
	type item struct {
		msg    int
		id     string // 空 = 没有块，只有 After 有意义
		b      *thinkingBinding
		prefix string
		drop   bool
	}
	var items []*item
	sys, prefix := sha256.New(), sha256.New()
	sum := func() string { return hex.EncodeToString(prefix.Sum(nil)[:12]) }
	for i, m := range r.Messages {
		if isSystemRole(m.Role) {
			if t := strings.TrimSpace(extractPlainText(m.Content)); t != "" {
				b, _ := json.Marshal(t)
				sys.Write(append(b, '\n'))
			}
			continue
		}
		if len(m.State) > 0 {
			var s ProviderState
			if json.Unmarshal(m.State, &s) == nil && s.P == provider {
				it := &item{msg: i, b: s.B, prefix: sum()}
				var blocks []json.RawMessage
				if json.Unmarshal(s.V, &blocks) == nil && len(blocks) > 0 {
					it.id = shortHash(s.V)
				}
				items = append(items, it)
			}
		}
		prefix.Write(append(messageFingerprint(m), '\n'))
	}
	run.binding.System = hex.EncodeToString(sys.Sum(nil)[:12])
	run.binding.Prefix = sum()

	// 之后的块产生时没有带上的，不能再放回来（对进行中的工具轮同样适用：放回来必然不连续）
	after, known := "", false
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.id != "" && known && it.id != after {
			it.drop = true
			continue
		}
		if it.b != nil {
			after, known = it.b.After, true
		}
	}
	// 上下文变了的去掉，进行中的工具轮除外
	open := openRoundStart(r.Messages)
	first, last := -1, -1
	for i, it := range items {
		if it.id == "" || it.drop || it.msg >= open || it.b == nil {
			continue
		}
		cur := run.binding
		cur.Prefix = it.prefix
		if !it.b.sameContext(cur) {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	// 只能去掉最早的或最新的一段，不能留下中间的空缺：后面还有可用的块就去掉前面全部，否则只保留第一个失效块之前的
	if last >= 0 {
		later := false
		for _, it := range items[last+1:] {
			later = later || (it.id != "" && !it.drop)
		}
		for i, it := range items {
			if (later && i <= last) || (!later && i >= first) {
				it.drop = true
			}
		}
	}

	var msgs []Message
	for _, it := range items {
		if it.id == "" {
			continue
		}
		if !it.drop && !stripAll {
			run.sent++
			run.binding.After = it.id
			continue
		}
		if msgs == nil {
			msgs = append([]Message(nil), r.Messages...)
		}
		msgs[it.msg].State = nil
		run.dropped++
	}
	if msgs != nil {
		r.Messages = msgs
	}
	return r, run
}

// thinkingBindingErrors 是“thinking 块与当前对话不匹配”这类 400 的特征文字（小写）。厂商没有给专门的错误码，
// 文档明确说只应匹配这一句，其余措辞可能变化。发现别的写法时在这里加一行即可。
var thinkingBindingErrors = []string{
	"bound to a different conversation",
}

func isThinkingBindingError(err error) bool {
	var ue *UpstreamError
	if !errors.As(err, &ue) || ue.Status != http.StatusBadRequest {
		return false
	}
	body := strings.ToLower(ue.Body)
	for _, s := range thinkingBindingErrors {
		if strings.Contains(body, s) {
			return true
		}
	}
	return false
}

// withThinkingReplay 执行一次上游调用，遇到绑定 400 时去掉全部 thinking 块重试一次。
// attempt 返回非 nil 表示：失败了、还没有输出任何内容、错误也还没有发给调用方。
func withThinkingReplay(r Request, provider string, out chan<- Event, attempt func(Request, *thinkingReplay) error) {
	req, run := prepareThinking(r, provider, false)
	err := attempt(req, run)
	if err != nil && run.sent > 0 && isThinkingBindingError(err) {
		log.Printf("网关：上游因 thinking 块绑定返回 400，去掉历史 thinking 块重试一次（协议 %s，模型 %s）", provider, r.Model)
		req, run = prepareThinking(r, provider, true)
		err = attempt(req, run)
	}
	if err != nil {
		out <- Event{Err: err}
	}
}
