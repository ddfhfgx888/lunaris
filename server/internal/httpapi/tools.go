package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

type citation struct {
	N       int    `json:"n"`
	Title   string `json:"title"`
	URL     string `json:"url"`
	Snippet string `json:"snippet"`
}

// toolEnv 是一次对话请求内工具共享的上下文。
type toolEnv struct {
	s           *Server
	userID      string
	orgID       string
	chatID      string
	projectID   *string
	imageModel  string     // 生图工具使用的模型（请求里的 imageModel；空表示按默认 image 模型）
	imageParams *genParams // 用户手动指定的生图偏好参数（可选；对话模型未覆盖时作为默认传导）
	videoModel  string     // 生视频工具使用的模型（请求里的 videoModel；空表示按默认 video 模型）
	videoParams *genParams // 用户手动指定的视频偏好参数（时长/分辨率/比例）
	// attachImages：本轮用户消息（重新生成时是被回复的那条）附带的图片文件 id；generate_image 默认把它们作为参考图
	attachImages []string
	citations    []citation
	workDir      string  // Code 模式（云端）的会话目录；沙箱工具的相对路径与默认工作目录都落在这里
	kind         string  // 对话类型：chat | main | thread
	localDev     *wsConn // 当前对话已验证的本机桌面端连接（用于本机 Pi 编码子线程派发）
	approval     string  // 当前用户生效的审批模式：ask | auto | turbo
	model        string  // 本轮使用的模型 slug（供派生 Pi 编码子线程复用）
	// 项目工具（request_decision）要求本轮在工具返回后结束；endText 在助手没写正文时作为回复
	endTurn bool
	endText string
	waiting bool // 本轮已把子线程置为 waiting
	// 图片 / 视频生成工具：emit 发 SSE 事件，media 记录本轮产生的生成任务（持久化到消息 content.media）
	emit  func(event string, v any)
	media []mediaMsgRef
	// sandbox_export_file：本轮交付给用户的文件（持久化到消息 content.files）与要追加到正文的产物块
	files      []exportedFile
	injectText []string
	// web_fetch：本次生成已抓取的次数（含失败）与最近一次调用的来源信息
	fetches   int
	fetchMeta *fetchMeta
	// web_search：本次生成已搜索的次数、单次生成上限（0=不限，研究模式）、套餐每日上限（0=不限）；denied 表示最近一次调用被额度挡下
	searches, searchGenMax, searchDayMax int
	searchDenied                         bool
	// 远程控制：本轮工具结果里已出现过不可信内容（读到的文件等）；阶段 2 据此对写入 / 命令强制确认（协议里已预留 policy.untrustedSeen / forceConfirm）
	untrustedSeen bool
	// 视频：所选模型能否看图、本次生成 video_inspect 的调用次数、待随工具结果发给模型的帧图片（见 video_tools.go）
	vision        bool
	videoInspects int
	pendingImages []map[string]any
	// media_link：本次生成的解析次数与最近一次的链接卡片信息
	links    int
	linkMeta *linkMetaOut
}

type serverTool struct {
	def     gateway.ToolDef
	confirm bool   // 每次调用前需要用户确认
	label   string // 确认卡片上显示的名称
	remote  string // 非空表示远程电脑上的工具：结果落库时截断（head 留开头 / tail 留末尾），见 clipRemote
	run     func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error)
}

func objSchema(props map[string]any, required ...string) map[string]any {
	// required 必须是数组：没有必填参数时 nil 会被序列化成 null，严格的上游（DeepSeek 等）会以 400 拒绝整个请求
	if required == nil {
		required = []string{}
	}
	return map[string]any{"type": "object", "properties": props, "required": required}
}

var webSearchTool = serverTool{
	def: gateway.ToolDef{
		Name:        "web_search",
		Description: "搜索互联网获取最新信息。返回带编号的结果，回答时用 [编号] 标注引用来源。",
		Parameters:  objSchema(map[string]any{"query": map[string]any{"type": "string", "description": "搜索关键词"}}, "query"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct{ Query string }
		if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Query) == "" {
			return "", fmt.Errorf("缺少 query")
		}
		env.searchDenied = false
		if env.searchGenMax > 0 && env.searches >= env.searchGenMax {
			env.searchDenied = true
			return fmt.Sprintf("本次回复已联网搜索 %d 次，达到上限，不能再搜索；请基于已有搜索结果作答。", env.searchGenMax), nil
		}
		if env.searchDayMax > 0 && env.s.countSearchesToday(ctx, env.userID, env.orgID) >= env.searchDayMax {
			env.searchDenied = true
			return searchQuotaMsg, nil
		}
		env.searches++
		_, _ = env.s.DB.Exec(ctx, `INSERT INTO search_calls (user_id, chat_id, org_id) VALUES ($1,$2,$3::uuid)`, env.userID, env.chatID, nullIfEmpty(env.orgID))
		res, err := env.s.search(ctx, a.Query)
		if err != nil {
			return "", err
		}
		var sb strings.Builder
		for _, r := range res {
			n := len(env.citations) + 1
			env.citations = append(env.citations, citation{n, r.Title, r.URL, r.Snippet})
			fmt.Fprintf(&sb, "[%d] %s\n%s\n%s\n\n", n, r.Title, r.URL, r.Snippet)
		}
		if sb.Len() == 0 {
			return "没有找到结果。", nil
		}
		return sb.String(), nil
	},
}

var memorySaveTool = serverTool{
	def: gateway.ToolDef{
		Name:        "memory_save",
		Description: "保存一条关于用户的长期记忆（稳定的偏好或事实）。仅在用户明确要求记住，或透露了长期有用的信息时调用；不要保存密码等敏感信息。",
		Parameters:  objSchema(map[string]any{"content": map[string]any{"type": "string", "description": "一句简短的陈述"}, "previous": map[string]any{"type": "string", "description": "仅用户明确纠正旧记忆时填写当前范围内旧记忆的精确原文；更新而不新增。"}}, "content"),
	},
	run: func(ctx context.Context, env *toolEnv, args json.RawMessage) (string, error) {
		var a struct{ Content, Previous string }
		if json.Unmarshal(args, &a) != nil || strings.TrimSpace(a.Content) == "" {
			return "", fmt.Errorf("缺少 content")
		}
		content := trunc(strings.TrimSpace(a.Content), 500)
		if deny := env.s.guardMemorySave(ctx, env.userID, content); deny != "" {
			return deny, nil
		}
		if prev := strings.TrimSpace(a.Previous); prev != "" {
			var updatedID string
			err := env.s.DB.QueryRow(ctx, `UPDATE memories SET content=$4,edited_at=now() WHERE user_id=$1 AND project_id IS NOT DISTINCT FROM $2::uuid AND content=$3 AND (SELECT count(*) FROM memories WHERE user_id=$1 AND project_id IS NOT DISTINCT FROM $2::uuid AND content=$3)=1 RETURNING id::text`, env.userID, env.projectID, prev, content).Scan(&updatedID)
			if err != nil {
				if err == pgx.ErrNoRows {
					return "没有唯一匹配的旧记忆，未修改。请让用户在记忆设置中确认。", nil
				}
				return "", err
			}
			return "已更新记忆。[memory_id=" + updatedID + "]", nil
		}
		var n int
		_ = env.s.DB.QueryRow(ctx, `SELECT count(*) FROM memories WHERE user_id=$1`, env.userID).Scan(&n)
		if n >= 200 {
			return "", fmt.Errorf("记忆已达上限（200 条），请让用户在设置中清理")
		}
		var savedID string
		err := env.s.DB.QueryRow(ctx, `INSERT INTO memories (user_id, project_id, content) VALUES ($1,$2,$3) RETURNING id::text`, env.userID, env.projectID, content).Scan(&savedID)
		if err != nil {
			return "", err
		}
		return "已保存。[memory_id=" + savedID + "]", nil
	},
}

// toolOutputMax 是单次工具结果发给模型（以及 SSE tool.result.output）的字符上限；超出时保留开头与结尾，中间标注省略。
const toolOutputMax = 30000

// toolContentFor 把工具结果整理成发给模型的 tool 消息内容：永远不为空，过长时头尾各留一部分（命令输出的错误常在末尾）。
func toolContentFor(result string) string {
	if strings.TrimSpace(result) == "" {
		return "（工具执行完成，没有输出内容）"
	}
	r := []rune(result)
	if len(r) <= toolOutputMax {
		return result
	}
	head, tail := toolOutputMax*2/3, toolOutputMax/3
	return string(r[:head]) + "\n…（输出过长，中间省略 " + strconv.Itoa(len(r)-head-tail) + " 个字符）…\n" + string(r[len(r)-tail:])
}

// normalizeToolCalls 保证同一轮的每个工具调用都有唯一非空的 id：tool 消息靠 tool_call_id 对应调用，
// 上游（尤其是转发网关）缺 id 或给并行调用重复的 id 时，结果会对不上而被模型当作空。
func normalizeToolCalls(calls []gateway.ToolCall, iter int) []gateway.ToolCall {
	return normalizeToolCallsPrefix(calls, fmt.Sprintf("call_%d", iter))
}

// normalizeToolCallsPrefix 同 normalizeToolCalls，补出的 id 为 prefix_序号（开放 API 用随机前缀，避免跨轮次重复）。
// 空参数补为 "{}"；不是合法 JSON 的参数原样保留（不替换成空参数去执行，交给调用方报错）。
func normalizeToolCallsPrefix(calls []gateway.ToolCall, prefix string) []gateway.ToolCall {
	seen := map[string]bool{}
	out := make([]gateway.ToolCall, len(calls))
	for i, c := range calls {
		if strings.TrimSpace(c.Function.Arguments) == "" {
			c.Function.Arguments = "{}"
		}
		if c.ID == "" || seen[c.ID] {
			id := fmt.Sprintf("%s_%d", prefix, i)
			for seen[id] {
				id += "_x"
			}
			c.ID = id
		}
		seen[c.ID] = true
		c.Type = "function"
		out[i] = c
	}
	return out
}
