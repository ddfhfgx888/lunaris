package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

type sendReq struct {
	Text        string     `json:"text"`
	ParentID    *string    `json:"parentId"` // 编辑分支时指定；重新生成时为被回复的用户消息
	Model       string     `json:"model"`
	Root        bool       `json:"root"`        // 编辑第一条消息时从根重新分支
	Tools       []string   `json:"tools"`       // 本次启用的工具，如 web_search
	FileIDs     []string   `json:"fileIds"`     // 本条消息附带的文件
	MCPIDs      []string   `json:"mcpIds"`      // 本次对话启用的 MCP 连接器
	Desktop     bool       `json:"desktop"`     // 使用已连接的桌面端提供的本地工具
	DeviceID    string     `json:"deviceId"`    // 本机自用：电脑自己的设备 id；远程：要操作的电脑（devices.id），之后同一对话默认沿用（chats.device_id）
	DeviceProof string     `json:"deviceProof"` // 等同请求头 X-Device-Proof（电脑端 auth.ok 下发的 localToken），证明请求来自该电脑自己的本机连接
	Artifacts   *bool      `json:"artifacts"`   // 是否提示模型使用 artifact 标签（默认开）
	Effort      string     `json:"effort"`      // 思考强度 low|medium|high，仅对具备 reasoning 能力的模型生效
	Research    bool       `json:"research"`    // 研究模式：多轮搜索与抓取，输出带引用的报告
	ImageModel  string     `json:"imageModel"`  // 用户在生图选项里明确选的生图模型（可选）；缺省用默认 image 模型
	ImageParams *genParams `json:"imageParams"` // 用户在折叠参数面板里手动指定的生图偏好（可选）；缺省完全由对话模型传导
	VideoModel  string     `json:"videoModel"`  // 用户在生视频选项里明确选的视频模型（可选）；缺省用默认 video 模型
	VideoParams *genParams `json:"videoParams"` // 用户在折叠参数面板里手动指定的视频偏好（时长/分辨率/比例）
	Search      string     `json:"search"`      // 联网搜索：auto | on | off；缺省时 tools 含 web_search 等同 on，否则用偏好 searchMode
	// 采样参数（可选）：超出模型允许范围时夹到范围内，不报错
	Temperature *float64 `json:"temperature"`
	TopP        *float64 `json:"topP"`
	MaxTokens   *int     `json:"maxTokens"`
	// 线路（见 routing_lines.go）：routeGroupId（别名 line）= 线路 id 或 "auto"；lineFallback=true 时线路不可用就回退到自动而不是 409
	RouteGroupID string `json:"routeGroupId"`
	Line         string `json:"line"`
	LineFallback bool   `json:"lineFallback"`
}

type sse struct {
	w http.ResponseWriter
	f http.Flusher
}

// keepAlive 写一行 SSE 注释作为心跳：标准 SSE 解析器会忽略它，只用来避免代理 / 负载均衡因长时间无输出断开连接。
func (e sse) keepAlive() {
	fmt.Fprint(e.w, ": ping\n\n")
	e.f.Flush()
}

func (e sse) send(event string, v any) {
	if m, ok := v.(map[string]string); ok && event == "error" && i18n.English(e.w) {
		v = map[string]string{"message": i18n.Translate(m["message"])}
	}
	b, _ := json.Marshal(v)
	fmt.Fprintf(e.w, "event: %s\ndata: %s\n\n", event, b)
	e.f.Flush()
}

type step struct {
	ID      string          `json:"id"`
	Name    string          `json:"name"`
	Args    json.RawMessage `json:"args"`
	Summary string          `json:"summary"`
	Error   string          `json:"error,omitempty"`
	// web_fetch 的来源地址与页面标题（可选，旧消息没有）
	SourceURL string `json:"sourceUrl,omitempty"`
	Title     string `json:"title,omitempty"`
	// 服务端发起的联网搜索（预搜索 / 补搜），不是模型调用的（可选，旧消息没有）
	Auto bool `json:"auto,omitempty"`
	// 以下三个字段用于下一轮对话回放完整的工具调用历史（可选，旧消息没有；旧客户端忽略即可）。
	// id 即上游的 tool_call_id。Round 是工具循环的轮次（从 1 开始，同一轮并行的调用相同）；
	// Arguments 是模型给出的原始参数字符串；Output 是发给模型的 tool 消息内容（超过 historyToolOutputMax 时头尾截断）。
	Round     int    `json:"round,omitempty"`
	Arguments string `json:"arguments,omitempty"`
	Output    string `json:"output,omitempty"`
	// 远程电脑上执行的调用（output 为截断版或空，见 api/CHANGES.md §50）
	Remote bool `json:"remote,omitempty"`
	// media_link 的链接卡片（标题、作者、封面、时长、平台、videoId；可选，旧消息没有）
	Link map[string]any `json:"link,omitempty"`
}

// historyToolOutputMax 是持久化并回放到后续轮次的单次工具输出字符上限。
const historyToolOutputMax = 20000

// clipHeadTail 超过 max 个字符时保留开头 2/3 与结尾 1/3，中间标注省略。
func clipHeadTail(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	head, tail := max*2/3, max/3
	return string(r[:head]) + "\n…（输出过长，中间省略 " + strconv.Itoa(len(r)-head-tail) + " 个字符）…\n" + string(r[len(r)-tail:])
}

const maxToolIterations = 6
const maxResearchIterations = 14

// researchGuide 是研究模式追加的系统提示。
const researchGuide = `你现在处于研究模式。请按以下步骤工作：先把问题拆解为若干子问题；对每个子问题多次调用 web_search，并用 web_fetch 打开关键来源读取原文；对相互矛盾的信息交叉核对，并说明分歧；信息足够后再停止调用工具。最终输出一份结构化报告（概述、分节论述、结论与不确定之处），正文中用 [编号] 标注引用来源，编号对应搜索与抓取结果里的编号，不要编造来源。`
const maxHistoryChars = 300_000

const artifactGuide = `当用户需要可预览或可复用的独立内容（网页、SVG、较长文档、完整代码文件）时，用 <artifact identifier="短英文标识" type="html|svg|markdown|code" title="标题">内容</artifact> 包裹；修改已有内容时沿用同一 identifier 并给出完整的新内容。HTML 必须自包含（内联 CSS 和 JS）。简短的代码片段和普通回答不要使用 artifact。`

// systemPrompt 只在有内容时才产生；不含任何预设人设。identity 是服务端按当前所用模型生成的身份段（可空），
// 永远放在最前面；个性化内容（记忆）只在 memoryOn 时追加。
func (s *Server) systemPrompt(ctx context.Context, uid string, projectID, assistantID *string, memoryOn bool, tools []string, artifacts bool, identity, persona string, extra []string) string {
	var parts []string
	if identity != "" {
		parts = append(parts, identity)
	}
	// 用户个性化偏好紧随身份段，排在助手 / 项目 / 记忆等其它系统提示之前
	if persona != "" {
		parts = append(parts, persona)
	}
	if assistantID != nil {
		var ins string
		if s.DB.QueryRow(ctx, `SELECT instructions FROM assistants WHERE id=$1`, *assistantID).Scan(&ins) == nil && strings.TrimSpace(ins) != "" {
			parts = append(parts, ins)
		}
	}
	if projectID != nil {
		var ins string
		_ = s.DB.QueryRow(ctx, `SELECT instructions FROM projects WHERE id=$1`, *projectID).Scan(&ins)
		if strings.TrimSpace(ins) != "" {
			parts = append(parts, "项目指令：\n"+ins)
		}
		rows, err := s.DB.Query(ctx, `SELECT name, text_content FROM files WHERE project_id=$1 AND text_content IS NOT NULL ORDER BY created_at`, *projectID)
		if err == nil {
			budget := 30000
			var sb strings.Builder
			for rows.Next() {
				var name, text string
				if rows.Scan(&name, &text) != nil || budget <= 0 {
					continue
				}
				if len([]rune(text)) > budget {
					text = string([]rune(text)[:budget]) + "…（已截断）"
				}
				budget -= len([]rune(text))
				fmt.Fprintf(&sb, "\n### 文件：%s\n%s\n", name, text)
			}
			rows.Close()
			if sb.Len() > 0 {
				parts = append(parts, "项目资料（供参考）："+sb.String())
			}
		}
	}
	if memoryOn {
		rows, err := s.DB.Query(ctx, `SELECT content FROM memories WHERE user_id=$1 AND (project_id IS NULL OR project_id=$2) ORDER BY COALESCE(edited_at,created_at) DESC LIMIT 50`, uid, projectID)
		if err == nil {
			var ms []string
			for rows.Next() {
				var c string
				if rows.Scan(&c) == nil {
					ms = append(ms, "- "+c)
				}
			}
			rows.Close()
			if len(ms) > 0 {
				parts = append(parts, "以下是用户已保存的记忆，仅在相关时使用，不要主动提及：\n"+strings.Join(ms, "\n"))
			}
		}
	}
	if slices.Contains(tools, "web_search") {
		parts = append(parts, "需要最新信息或不确定的事实时调用 web_search。引用搜索结果时，在相关句子末尾用 [编号] 标注。当前日期："+time.Now().Format("2006-01-02")+"。")
	}
	parts = append(parts, extra...)
	if artifacts {
		parts = append(parts, artifactGuide)
	}
	return strings.Join(parts, "\n\n")
}

type msgContent struct {
	Text string `json:"text"`
	// 完整回放用（新消息才有）：每个工具轮次里模型输出的文本、工具步骤，以及最后一轮（不再调用工具）的回答
	Steps     []step   `json:"steps"`
	Rounds    []string `json:"rounds"`
	FinalText *string  `json:"finalText"`
	Files     []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Mime string `json:"mime"`
	} `json:"files"`
}

// messageInChat 报告消息是否属于该对话。客户端给出的父消息 / 当前叶子都要先检查，否则可以借它把别的对话内容带进上下文。
func (s *Server) messageInChat(ctx context.Context, chatID, msgID string) bool {
	var ok bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM messages WHERE id::text=$1 AND chat_id=$2)`, strings.ToLower(msgID), chatID).Scan(&ok)
	return ok
}

// history 取从根到指定消息的路径，转为上游 messages（含附件）。只在同一个对话内往上走。
func (s *Server) history(ctx context.Context, leafID string) ([]gateway.Message, error) {
	return s.historyOpt(ctx, leafID, fileCtxOpts{Vision: true})
}

// historyOpt 同 history；o 控制附件（视频）如何进入上下文：深度 0 的消息（本轮）视为最新消息。
func (s *Server) historyOpt(ctx context.Context, leafID string, o fileCtxOpts) ([]gateway.Message, error) {
	rows, err := s.DB.Query(ctx, `
		WITH RECURSIVE path AS (
		  SELECT id, chat_id, parent_id, role, content, status, 0 AS depth FROM messages WHERE id=$1
		  UNION ALL
		  SELECT m.id, m.chat_id, m.parent_id, m.role, m.content, m.status, p.depth+1 FROM messages m JOIN path p ON m.id=p.parent_id AND m.chat_id=p.chat_id
		) SELECT role, content, depth FROM path WHERE status IN ('done','stopped') OR depth=0 ORDER BY depth DESC`, leafID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type row struct {
		role  string
		c     msgContent
		depth int
	}
	var all []row
	for rows.Next() {
		var r row
		var raw []byte
		if err := rows.Scan(&r.role, &raw, &r.depth); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(raw, &r.c)
		all = append(all, r)
	}
	rows.Close()
	var out []gateway.Message
	for _, r := range all {
		role, c := r.role, r.c
		if role == "user" && len(c.Files) > 0 {
			fo := o
			fo.Latest = r.depth == 0
			out = append(out, gateway.Message{Role: role, Content: s.withFilesOpt(ctx, c, fo)})
			continue
		}
		if role == "assistant" {
			if msgs := replayAssistant(c); msgs != nil {
				out = append(out, msgs...)
				continue
			}
		}
		if strings.TrimSpace(c.Text) != "" {
			out = append(out, gateway.Message{Role: role, Content: c.Text})
		}
	}
	return out, nil
}

// replayAssistant 把保存了完整工具步骤的 assistant 消息还原成上游格式的序列：
// assistant(文本 + tool_calls) → 每个调用一条 tool 消息 → 下一轮 assistant …… → 最终回答。
// 没有可回放的步骤（旧消息、只有服务端预搜索）时返回 nil，由调用方退回只回放文本。思考内容不回放。
func replayAssistant(c msgContent) []gateway.Message {
	byRound := map[int][]step{}
	var order []int
	for _, st := range c.Steps {
		if st.Auto || st.ID == "" || st.Name == "" || st.Output == "" {
			continue
		}
		r := max(st.Round, 1) // 旧数据没有轮次：全部算作一轮
		if _, ok := byRound[r]; !ok {
			order = append(order, r)
		}
		byRound[r] = append(byRound[r], st)
	}
	if len(order) == 0 {
		return nil
	}
	slices.Sort(order)
	var out []gateway.Message
	for _, r := range order {
		text := ""
		if r-1 < len(c.Rounds) {
			text = c.Rounds[r-1]
		}
		m := gateway.Message{Role: "assistant", Content: text}
		for _, st := range byRound[r] {
			tc := gateway.ToolCall{ID: st.ID, Type: "function"}
			tc.Function.Name = st.Name
			tc.Function.Arguments = st.Arguments
			if !json.Valid([]byte(tc.Function.Arguments)) {
				tc.Function.Arguments = "{}"
			}
			m.ToolCalls = append(m.ToolCalls, tc)
		}
		out = append(out, m)
		for _, st := range byRound[r] {
			out = append(out, gateway.Message{Role: "tool", ToolCallID: st.ID, Content: st.Output})
		}
	}
	final := c.Text
	if c.FinalText != nil {
		final = *c.FinalText
	}
	if strings.TrimSpace(final) != "" {
		out = append(out, gateway.Message{Role: "assistant", Content: final})
	}
	return out
}

// withFiles：图片作为多模态片段，文本文件内联到消息。
func (s *Server) withFiles(ctx context.Context, c msgContent) any {
	return s.withFilesOpt(ctx, c, fileCtxOpts{Vision: true, Latest: true})
}

// withFilesOpt 同 withFiles；视频附件按 o 放入关键帧与带时间戳的转写（见 video_ctx.go）。
func (s *Server) withFilesOpt(ctx context.Context, c msgContent, o fileCtxOpts) any {
	text := c.Text
	var images []map[string]any
	for _, f := range c.Files {
		if isVideoMime(f.Mime) {
			t, parts := s.videoFileContext(ctx, f.ID, f.Name, f.Mime, o)
			text += t
			images = append(images, parts...)
			continue
		}
		var mime string
		var data []byte
		var tc *string
		if s.DB.QueryRow(ctx, `SELECT mime, data, text_content FROM files WHERE id=$1`, f.ID).Scan(&mime, &data, &tc) != nil {
			continue
		}
		switch {
		case strings.HasPrefix(mime, "image/"):
			images = append(images, map[string]any{"type": "image_url", "image_url": map[string]any{
				"url": "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)}})
		case tc != nil:
			text += fmt.Sprintf("\n\n[附件：%s]\n%s", f.Name, trunc(*tc, 60000))
		default:
			text += fmt.Sprintf("\n\n[附件：%s（%s，暂不支持读取内容）]", f.Name, mime)
		}
	}
	if len(images) == 0 {
		return text
	}
	parts := []map[string]any{{"type": "text", "text": text}}
	return append(parts, images...)
}

func contentChars(m gateway.Message) int {
	n := 0
	switch v := m.Content.(type) {
	case string:
		n = len([]rune(v))
	default:
		b, _ := json.Marshal(v)
		n = len(b) / 4
	}
	for _, tc := range m.ToolCalls {
		n += len(tc.Function.Name) + len(tc.Function.Arguments)
	}
	return n
}

// firstLine 取第一个非空行，用作工具步骤的简短摘要。
func firstLine(s string) string {
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			return l
		}
	}
	return ""
}

// userText 返回历史里最后一条用户消息的文本（用于判断是否含链接）。
func userText(h []gateway.Message) string {
	for i := len(h) - 1; i >= 0; i-- {
		if h[i].Role == "user" {
			if s, ok := h[i].Content.(string); ok {
				return s
			}
			b, _ := json.Marshal(h[i].Content)
			return string(b)
		}
	}
	return ""
}

// trimHistory 在上下文超过 maxHistoryChars 时从最早的非系统消息开始丢；
// 丢掉带 tool_calls 的 assistant 后，紧随其后的 tool 消息也一起丢（孤立的 tool 消息会被上游拒绝）。
func trimHistory(history []gateway.Message) []gateway.Message {
	for {
		total := 0
		for _, m := range history {
			total += contentChars(m)
		}
		first := 0
		if len(history) > 0 && history[0].Role == "system" {
			first = 1
		}
		if total <= maxHistoryChars || len(history)-first <= 1 {
			return history
		}
		history = slices.Delete(history, first, first+1)
		for first < len(history) && history[first].Role == "tool" {
			history = slices.Delete(history, first, first+1)
		}
	}
}
