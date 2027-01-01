package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	"lunaris-cli/internal/client"
	"lunaris-cli/internal/config"
	"lunaris-cli/internal/mcp"
	"lunaris-cli/internal/tools"
)

const maxToolRounds = 24

// ApprovalDecision is returned by the TUI or Desktop approval handler.
type ApprovalDecision int

const (
	DecisionDeny ApprovalDecision = iota
	DecisionAllowOnce
	DecisionAllowSession
)

// EventType enumerates streaming events emitted by the agent loop.
type EventType string

const (
	EvReasoning EventType = "thinking.delta"
	EvText      EventType = "text.delta"
	EvToolStart EventType = "tool.call"
	EvToolAsk   EventType = "tool.confirm"
	EvToolDone  EventType = "tool.result"
	EvDone      EventType = "message.end"
	EvError     EventType = "error"
)

type Event struct {
	Type    EventType
	Delta   string
	CallID  string
	Name    string
	Label   string
	Args    string
	Summary string
	Diff    string
	Output  string
	Error   string
	Risk    tools.RiskLevel
	Reason  string
}

type Approver func(ctx context.Context, ev Event) ApprovalDecision

type Engine struct {
	Client *client.Client
	MCP    *mcp.Manager

	mu            sync.Mutex
	sessionAllows map[string]bool // sessionID -> allow standard writes for session
}

func New(cli *client.Client, mcpMgr *mcp.Manager) *Engine {
	return &Engine{
		Client:        cli,
		MCP:           mcpMgr,
		sessionAllows: map[string]bool{},
	}
}

var atFileRe = regexp.MustCompile(`@([A-Za-z0-9._/\\-]+\.[A-Za-z0-9]+)`)

// expandAtFiles injects referenced workspace files (@path/to/file.go) cleanly into the prompt.
func expandAtFiles(cwd, prompt string) string {
	matches := atFileRe.FindAllStringSubmatch(prompt, 5)
	if len(matches) == 0 {
		return prompt
	}
	var extras []string
	seen := map[string]bool{}
	for _, m := range matches {
		rel := m[1]
		if seen[rel] {
			continue
		}
		seen[rel] = true
		p := filepath.Clean(filepath.Join(cwd, rel))
		absCwd, _ := filepath.Abs(cwd)
		absP, _ := filepath.Abs(p)
		if r, err := filepath.Rel(absCwd, absP); err != nil || strings.HasPrefix(r, "..") {
			continue
		}
		b, err := os.ReadFile(absP)
		if err != nil || len(b) == 0 || len(b) > 64*1024 {
			continue
		}
		extras = append(extras, fmt.Sprintf("<file path=%q>\n%s\n</file>", rel, string(b)))
	}
	if len(extras) == 0 {
		return prompt
	}
	return prompt + "\n\n" + strings.Join(extras, "\n\n")
}

func buildSystemPrompt(sess *config.Session, brand string, activeSkills []config.SkillDoc) string {
	shell := "bash"
	if runtime.GOOS == "windows" {
		shell = "PowerShell"
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "你是 %s Code CLI 中的资深软件工程代理（OpenCode 引擎），运行在用户的本地开发终端中。\n", brand)
	fmt.Fprintf(&sb, "当前工作目录：%s（操作系统：%s，命令工具：%s）。所有相对路径均以此目录为基准。\n", sess.Cwd, runtime.GOOS, shell)
	sb.WriteString("工作原则：\n")
	sb.WriteString("1. 先使用 read_file / grep_search / glob_files / list_dir 充分了解代码，再做小步精准修改。\n")
	sb.WriteString("2. 修改文件优先使用 edit_file；完成后优先调用 diagnostics 或 run_shell 运行构建/测试验证。\n")
	sb.WriteString("3. 绝不凭空编造命令输出或文件路径；回答简明清晰，完成后总结变更与验证结果。\n")
	sb.WriteString("4. 默认使用中文回答（用户使用其它语言时自动跟随）。\n")
	switch sess.Permission {
	case "plan":
		sb.WriteString("当前处于【计划模式（PLAN）】：你只能使用只读工具分析代码并输出清晰实施计划，禁止修改文件或执行命令。\n")
	case "turbo":
		sb.WriteString("当前处于【全速模式（TURBO）】：常规读写与命令自动放行，但删除文件、敏感路径与高危命令仍需用户确认。\n")
	case "auto":
		sb.WriteString("当前处于【自动模式（AUTO）】：工作区内的常规编辑自动放行，高危操作仍需用户确认。\n")
	default:
		sb.WriteString("当前处于【确认模式（ASK）】：写入文件与执行命令前会向用户展示差异并请求确认。\n")
	}
	if inst := config.LoadProjectInstructions(sess.Cwd); inst != "" {
		sb.WriteString("\n--- 项目规范与上下文 ---\n")
		sb.WriteString(inst)
		sb.WriteByte('\n')
	}
	if len(activeSkills) > 0 {
		sb.WriteString("\n--- 已加载技能 (Skills) ---\n")
		for _, sk := range activeSkills {
			fmt.Fprintf(&sb, "## Skill: %s\n%s\n\n", sk.Name, sk.Content)
		}
	}
	return sb.String()
}

func buildHistoryMessages(sess *config.Session, sysPrompt string) []client.ChatMessage {
	msgs := []client.ChatMessage{{Role: "system", Content: sysPrompt}}
	for _, m := range sess.Messages {
		switch m.Role {
		case "user":
			msgs = append(msgs, client.ChatMessage{Role: "user", Content: m.Content})
		case "assistant":
			cm := client.ChatMessage{Role: "assistant", Content: m.Content}
			for _, tc := range m.ToolCalls {
				var c client.ToolCall
				c.ID = tc.ID
				c.Type = "function"
				c.Function.Name = tc.Name
				c.Function.Arguments = tc.Args
				cm.ToolCalls = append(cm.ToolCalls, c)
			}
			msgs = append(msgs, cm)
		case "tool":
			msgs = append(msgs, client.ChatMessage{
				Role:       "tool",
				ToolCallID: m.ToolID,
				Name:       m.ToolName,
				Content:    m.Content,
			})
		}
	}
	return msgs
}

// RunTurn executes a complete multi-step coding turn (streaming deltas + tool calls + approvals) and persists the session.
func (e *Engine) RunTurn(
	ctx context.Context,
	sess *config.Session,
	userText string,
	brand string,
	skills []config.SkillDoc,
	emit func(Event),
	approve Approver,
) error {
	if emit == nil {
		emit = func(Event) {}
	}
	userText = strings.TrimSpace(userText)
	if userText == "" {
		return nil
	}
	if sess.Title == "" || sess.Title == "新会话" {
		r := []rune(userText)
		if len(r) > 28 {
			sess.Title = string(r[:28]) + "…"
		} else {
			sess.Title = userText
		}
	}
	if bin, err := openCodePath(); err == nil {
		err = e.runOpenCode(ctx, bin, sess, userText, emit, approve)
		if err != nil {
			emit(Event{Type: EvError, Error: err.Error()})
			emit(Event{Type: EvDone, Error: err.Error()})
		} else {
			emit(Event{Type: EvDone})
		}
		return err
	} else if os.Getenv("LUNARIS_OPENCODE_BIN") != "" || sess.OpenCodeID != "" {
		emit(Event{Type: EvError, Error: err.Error()})
		emit(Event{Type: EvDone, Error: err.Error()})
		return err
	}
	expanded := expandAtFiles(sess.Cwd, userText)
	sess.Messages = append(sess.Messages, config.Message{
		ID:        config.NewID("msg_"),
		Role:      "user",
		Content:   expanded,
		CreatedAt: time.Now(),
	})
	_ = config.SaveSession(sess)

	sysPrompt := buildSystemPrompt(sess, brand, skills)
	toolDefs := tools.Definitions(sess.Permission, e.MCP)

	for round := 0; round < maxToolRounds; round++ {
		if ctx.Err() != nil {
			emit(Event{Type: EvDone, Error: "已中止"})
			return ctx.Err()
		}
		chatMsgs := buildHistoryMessages(sess, sysPrompt)
		text, reasoning, calls, err := e.Client.StreamChat(ctx, sess.Model, sess.Thinking, chatMsgs, toolDefs, func(d client.StreamDelta) {
			if d.Reasoning != "" {
				emit(Event{Type: EvReasoning, Delta: d.Reasoning})
			}
			if d.Text != "" {
				emit(Event{Type: EvText, Delta: d.Text})
			}
		})
		if err != nil {
			emit(Event{Type: EvError, Error: err.Error()})
			emit(Event{Type: EvDone, Error: err.Error()})
			return err
		}

		asstMsg := config.Message{
			ID:        config.NewID("msg_"),
			Role:      "assistant",
			Content:   text,
			Reasoning: reasoning,
			CreatedAt: time.Now(),
		}
		for _, tc := range calls {
			meta := tools.Inspect(sess.Cwd, tc.Function.Name, tc.Function.Arguments)
			asstMsg.ToolCalls = append(asstMsg.ToolCalls, config.ToolCallRecord{
				ID:      tc.ID,
				Name:    tc.Function.Name,
				Args:    tc.Function.Arguments,
				Summary: meta.Summary,
				Diff:    meta.Diff,
				Status:  "running",
			})
		}
		sess.Messages = append(sess.Messages, asstMsg)
		asstIdx := len(sess.Messages) - 1
		_ = config.SaveSession(sess)

		if len(calls) == 0 {
			emit(Event{Type: EvDone})
			return nil
		}

		for i, tc := range calls {
			if ctx.Err() != nil {
				emit(Event{Type: EvDone, Error: "已中止"})
				return ctx.Err()
			}
			meta := tools.Inspect(sess.Cwd, tc.Function.Name, tc.Function.Arguments)
			emit(Event{
				Type:    EvToolStart,
				CallID:  tc.ID,
				Name:    tc.Function.Name,
				Label:   meta.Label,
				Args:    tc.Function.Arguments,
				Summary: meta.Summary,
				Diff:    meta.Diff,
				Risk:    meta.Risk,
				Reason:  meta.Reason,
			})

			e.mu.Lock()
			sessAllowed := e.sessionAllows[sess.ID]
			e.mu.Unlock()

			allowed := true
			if tools.NeedsApproval(sess.Permission, meta.Risk, sessAllowed) {
				if approve == nil {
					allowed = false
				} else {
					dec := approve(ctx, Event{
						Type:    EvToolAsk,
						CallID:  tc.ID,
						Name:    tc.Function.Name,
						Label:   meta.Label,
						Args:    tc.Function.Arguments,
						Summary: meta.Summary,
						Diff:    meta.Diff,
						Risk:    meta.Risk,
						Reason:  meta.Reason,
					})
					switch dec {
					case DecisionAllowOnce:
						allowed = true
					case DecisionAllowSession:
						allowed = true
						if meta.Risk != tools.RiskHigh {
							e.mu.Lock()
							e.sessionAllows[sess.ID] = true
							e.mu.Unlock()
						}
					default:
						allowed = false
					}
				}
			}

			var outStr, errStr string
			if !allowed {
				errStr = "用户拒绝了本次工具调用"
				outStr = "Error: " + errStr
				sess.Messages[asstIdx].ToolCalls[i].Status = "denied"
				sess.Messages[asstIdx].ToolCalls[i].Error = errStr
			} else {
				res, execErr := tools.Execute(ctx, sess.Cwd, tc.Function.Name, tc.Function.Arguments, e.MCP)
				outStr = res
				if execErr != nil {
					errStr = execErr.Error()
					if outStr == "" {
						outStr = "Error: " + errStr
					} else {
						outStr = outStr + "\nError: " + errStr
					}
					sess.Messages[asstIdx].ToolCalls[i].Status = "error"
					sess.Messages[asstIdx].ToolCalls[i].Error = errStr
				} else {
					sess.Messages[asstIdx].ToolCalls[i].Status = "done"
					if meta.Touched != "" {
						addTouched(sess, meta.Touched)
					}
				}
				sess.Messages[asstIdx].ToolCalls[i].Output = outStr
			}

			emit(Event{
				Type:    EvToolDone,
				CallID:  tc.ID,
				Name:    tc.Function.Name,
				Label:   meta.Label,
				Summary: meta.Summary,
				Output:  outStr,
				Error:   errStr,
			})

			sess.Messages = append(sess.Messages, config.Message{
				ID:        config.NewID("msg_"),
				Role:      "tool",
				ToolID:    tc.ID,
				ToolName:  tc.Function.Name,
				Content:   outStr,
				CreatedAt: time.Now(),
			})
			_ = config.SaveSession(sess)
		}
	}

	emit(Event{Type: EvDone, Error: "已达到单轮最大工具调用步数"})
	return nil
}

// Compact summarizes earlier conversation turns to free up context window.
func (e *Engine) Compact(ctx context.Context, sess *config.Session) (string, error) {
	if len(sess.Messages) < 6 {
		return "当前会话消息较少，无需压缩。", nil
	}
	var transcript strings.Builder
	for _, m := range sess.Messages {
		if m.Role == "user" || m.Role == "assistant" {
			c := m.Content
			if len(c) > 800 {
				c = c[:800] + "…"
			}
			fmt.Fprintf(&transcript, "[%s]: %s\n", m.Role, c)
		}
	}
	msgs := []client.ChatMessage{
		{Role: "system", Content: "请将以下编码对话精简总结为一份结构化上下文摘要（已完成改动、关键文件路径、当前目标、待办事项），控制在 400 字以内。"},
		{Role: "user", Content: transcript.String()},
	}
	summary, _, _, err := e.Client.StreamChat(ctx, sess.Model, "none", msgs, nil, nil)
	if err != nil {
		return "", err
	}
	keepTail := 2
	if len(sess.Messages) < keepTail {
		keepTail = len(sess.Messages)
	}
	tail := append([]config.Message{}, sess.Messages[len(sess.Messages)-keepTail:]...)
	sess.OpenCodeID = ""
	sess.Messages = append([]config.Message{{
		ID:        config.NewID("msg_"),
		Role:      "assistant",
		Content:   "【历史上下文压缩摘要】\n" + strings.TrimSpace(summary),
		CreatedAt: time.Now(),
	}}, tail...)
	_ = config.SaveSession(sess)
	return "已完成上下文压缩，释放历史 Token 占用。", nil
}

func addTouched(sess *config.Session, p string) {
	for _, x := range sess.TouchedFiles {
		if x == p {
			return
		}
	}
	sess.TouchedFiles = append(sess.TouchedFiles, p)
}
