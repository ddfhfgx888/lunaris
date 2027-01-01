package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/sandbox"
)

// “高级编码”引擎（engine = pi，api/CHANGES.md §65）：Code 会话可选用开源编码代理 Pi（MIT）作为执行引擎，界面仍是 Lunaris 的 Code 会话。
//
//   - 本机（environment = local）：Windows 桌面端在 Electron 主进程里运行 Pi（见 docs/pi-desktop-integration.md），
//     模型调用经代理令牌走 /v1；每轮结束后用 POST /chats/{id}/engine-messages 把结果写回对话。后端不驱动本机 Pi。
//   - 云端（environment = cloud）：后端在用户沙箱里以会话进程（sandbox/proc.go）启动 Pi 的 RPC 模式，
//     把用户消息作为 prompt 送入，把 Pi 的事件流映射成现有 Code 会话的 SSE 事件（piMapper），
//     权限确认（lunaris-guard 扩展的 extension_ui_request）转成现有的 tool.confirm 并等用户回答。
//     Pi 的模型调用经沙箱节点上的 Lunaris 转发（只放行 /v1 与代理令牌）回到 /v1，计费、限额照常；本轮令牌在结束时撤销。
//
// Windows 线程已用真实 Pi 1.5.0 核实：CLI 参数、models.json（apiKey 用 "$环境变量"）、PI_CODING_AGENT_DIR、事件顺序
// （agent_end → agent_settled{aborted}，一轮以 agent_settled 结束）、edit 的 result.details.patch、abort 时 stopReason=aborted。
// 后端测试用按同一顺序吐事件的假 Pi；云端整链（沙箱镜像 + 转发）尚未在真实节点运行。

const (
	piBin            = "pi"                               // 沙箱镜像里的可执行文件（见 infra/sandbox/Dockerfile 的 Pi 片段）
	piGuardExtension = "/opt/lunaris/pi/lunaris-guard.ts" // 随镜像安装的权限扩展
	piTurnTimeout    = 30 * time.Minute
	piAbortWait      = 5 * time.Second
)

// piSettleWait：收到 agent_end 后等 agent_settled 的兜底时间（期间有任何新事件就重新计时）。
// agent_end 之后 Pi 可能还会自动重试、溢出恢复、压缩或处理追加消息，所以只有 agent_settled 才算一轮结束。变量以便测试缩短。
var piSettleWait = 10 * time.Second

// piCloud：平台设置 code_engine_pi = {"cloud": true} 时开放云端高级编码（缺省关闭：需要先按文档构建带 Pi 的沙箱镜像并配置转发）。
func (s *Server) piCloudEnabled(ctx context.Context) bool {
	var v json.RawMessage
	if s.DB == nil || s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='code_engine_pi'`).Scan(&v) != nil {
		return false
	}
	var m struct {
		Cloud bool `json:"cloud"`
	}
	_ = json.Unmarshal(v, &m)
	return m.Cloud
}

// piEngineCheck：能否使用高级编码引擎。返回 0 表示可以。
func (s *Server) piEngineCheck(ctx context.Context, uid, orgID string, cs *codeSession) (int, string, string) {
	if g := s.planGate(ctx, uid, orgID); !agentAllowed(g) {
		f := agentFeatureOff(g)
		return http.StatusForbidden, "plan.feature_disabled", "当前套餐不包含" + featureLabel(f)
	}
	if cs.Environment == "cloud" && !s.piCloudEnabled(ctx) {
		return http.StatusBadRequest, "code.engine_unavailable", "云端暂未开放高级编码，请使用内置引擎或在桌面端本机运行"
	}
	return 0, "", ""
}

var piBusy sync.Map // chatID → 进行中的云端 Pi 轮次（同一会话同时只能有一轮）

// piToolLabels 是 Pi 工具名到界面显示名的映射（客户端可用 tool.call 里的 label 显示）。
var piToolLabels = map[string]string{"bash": "执行命令", "read": "读取文件", "edit": "编辑文件", "write": "写入文件",
	"grep": "搜索内容", "find": "查找文件", "ls": "列出目录", "powershell": "执行命令"}

func piLabel(name string) string {
	if l, ok := piToolLabels[name]; ok {
		return l
	}
	return name
}

// ---------- 事件映射 ----------

// piMapper 把 Pi RPC 的事件（stdout 的 JSONL）映射成 Code 会话的 SSE 事件，并累积要落库的内容。
type piMapper struct {
	emit      func(event string, v any)
	text      strings.Builder
	reasoning strings.Builder
	steps     []step
	stepIdx   map[string]int
	newMsg    bool
	usage     usageCounts
	errMsg    string
	done      bool
	ended     bool // 收到过 agent_end 但还没有 agent_settled（兜底计时用）
	aborted   bool // agent_settled{aborted:true}
}

func newPiMapper(emit func(string, any)) *piMapper {
	return &piMapper{emit: emit, stepIdx: map[string]int{}}
}

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

// piResultText 取工具结果里的文本：字符串，或 {content:[{type:"text",text}]}。
func piResultText(v any) string {
	switch r := v.(type) {
	case string:
		return r
	case map[string]any:
		if parts, ok := r["content"].([]any); ok {
			var sb strings.Builder
			for _, p := range parts {
				if pm, _ := p.(map[string]any); pm != nil {
					sb.WriteString(str(pm, "text"))
				}
			}
			return sb.String()
		}
		if t := str(r, "text"); t != "" {
			return t
		}
		b, _ := json.Marshal(r)
		return string(b)
	case nil:
		return ""
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// handle 处理一条 Pi 事件。返回 true 表示这一轮结束（agent_settled，或 prompt 被拒绝）。agent_end 只记下 ended，由调用方兜底计时。
func (m *piMapper) handle(ev map[string]any) bool {
	switch str(ev, "type") {
	case "message_start":
		if msg, _ := ev["message"].(map[string]any); msg != nil && str(msg, "role") == "assistant" {
			m.newMsg = true
		}
	case "message_update":
		ame, _ := ev["assistantMessageEvent"].(map[string]any)
		if ame == nil {
			break
		}
		delta := str(ame, "delta")
		switch str(ame, "type") {
		case "text_delta":
			if delta == "" {
				break
			}
			if m.newMsg && m.text.Len() > 0 { // 工具调用之后的新一条助手消息：与内置引擎一样用空行隔开
				m.text.WriteString("\n\n")
				m.emit("delta.text", map[string]string{"text": "\n\n"})
			}
			m.newMsg = false
			m.text.WriteString(delta)
			m.emit("delta.text", map[string]string{"text": delta})
		case "thinking_delta":
			if delta != "" {
				m.reasoning.WriteString(delta)
				m.emit("delta.reasoning", map[string]string{"text": delta})
			}
		}
	case "message_end":
		msg, _ := ev["message"].(map[string]any)
		if msg == nil || str(msg, "role") != "assistant" {
			break
		}
		if u, _ := msg["usage"].(map[string]any); u != nil {
			n := func(k string) int { f, _ := u[k].(float64); return int(f) }
			m.usage.In += n("input") + n("cacheRead") + n("cacheWrite")
			m.usage.Out += n("output")
			m.usage.Cached += n("cacheRead")
			m.usage.CacheWrite += n("cacheWrite")
		}
		// stopReason=aborted（用户停止，errorMessage 为 "Request was aborted"）不是错误，不展示
		if str(msg, "stopReason") == "error" && str(msg, "errorMessage") != "" {
			m.errMsg = str(msg, "errorMessage")
		}
	case "tool_execution_start":
		id, name := str(ev, "toolCallId"), str(ev, "toolName")
		args, _ := json.Marshal(ev["args"])
		if string(args) == "null" {
			args = []byte("{}")
		}
		m.stepIdx[id] = len(m.steps)
		m.steps = append(m.steps, step{ID: id, Name: name, Args: args})
		m.emit("tool.call", map[string]any{"id": id, "name": name, "label": piLabel(name), "args": json.RawMessage(args)})
	case "tool_execution_update":
		if t := piResultText(ev["partialResult"]); t != "" {
			m.emit("tool.progress", map[string]any{"id": str(ev, "toolCallId"), "text": clipHeadTail(t, 4000)})
		}
	case "tool_execution_end":
		id := str(ev, "toolCallId")
		out := piResultText(ev["result"])
		isErr, _ := ev["isError"].(bool)
		st := step{ID: id, Name: str(ev, "toolName")}
		if i, ok := m.stepIdx[id]; ok {
			st = m.steps[i]
		}
		st.Summary = trunc(firstLine(out), 80)
		if isErr {
			st.Error = trunc(firstLine(out), 200)
			if st.Error == "" {
				st.Error = "工具执行失败"
			}
		}
		st.Output = clipHeadTail(toolContentFor(out), historyToolOutputMax)
		res := map[string]any{"id": id, "summary": st.Summary, "error": st.Error, "output": toolContentFor(out)}
		if rm, _ := ev["result"].(map[string]any); rm != nil { // edit 的标准 unified diff 在 result.details.patch（details.diff 是简化的行号格式，不用）
			if d, _ := rm["details"].(map[string]any); d != nil {
				if diff := str(d, "patch"); diff != "" {
					res["diff"] = clipHeadTail(diff, toolOutputMax)
				}
			}
		}
		if ms, ok := ev["durationMs"].(float64); ok {
			res["durationMs"] = int(ms)
		}
		if i, ok := m.stepIdx[id]; ok {
			m.steps[i] = st
		} else {
			m.steps = append(m.steps, st)
		}
		m.emit("tool.result", res)
	case "compaction_start":
		m.emit("status", map[string]any{"kind": "compacting"})
	case "compaction_end":
		m.emit("status", map[string]any{"kind": "compacting", "done": true})
	case "auto_retry_start":
		m.emit("status", map[string]any{"kind": "retrying", "attempt": ev["attempt"]})
	case "auto_retry_end":
		m.emit("status", map[string]any{"kind": "retrying", "done": true})
	case "extension_error":
		m.errMsg = trunc(firstNonEmpty(str(ev, "error"), str(ev, "message"), "编码代理扩展出错"), 300)
	case "response":
		if ok, _ := ev["success"].(bool); !ok {
			m.errMsg = trunc(firstNonEmpty(str(ev, "error"), "编码代理拒绝了请求"), 300)
			if str(ev, "command") == "prompt" {
				m.done = true
				return true
			}
		}
	case "agent_start":
		m.ended = false
	case "agent_end":
		m.ended = true
	case "agent_settled":
		m.aborted, _ = ev["aborted"].(bool)
		m.done = true
		return true
	}
	return false
}

// ---------- 云端轮次 ----------

// piModelsJSON 生成 Pi 的 models.json 模板：一个 lunaris 提供商，baseUrl 指向沙箱节点上的 Lunaris 转发（启动时替换占位符），
// apiKey 写 "$LUNARIS_AGENT_TOKEN" 引用环境变量里的本轮代理令牌（令牌不落盘；写成裸名字会被当字面量发出去）。
func piModelsJSON(mi *modelInfo) []byte {
	model := map[string]any{"id": mi.Slug, "name": firstNonEmpty(mi.DisplayName, mi.Slug), "reasoning": mi.reasoning().Type != "none",
		"input": []string{"text"}}
	if mi.ContextWindow > 0 {
		model["contextWindow"] = mi.ContextWindow
	}
	if mi.MaxOutput > 0 {
		model["maxTokens"] = mi.MaxOutput
	}
	b, _ := json.MarshalIndent(map[string]any{"providers": map[string]any{"lunaris": map[string]any{
		"baseUrl": "__LUNARIS_GATEWAY__/v1", "api": "openai-completions", "apiKey": "$LUNARIS_AGENT_TOKEN",
		"models": []any{model}}}}, "", "  ")
	return b
}

// piLaunchScript 是会话进程的启动脚本：生成 models.json（替换转发地址）后 exec Pi；"$@" 是 Pi 的参数。
const piLaunchScript = `set -e
mkdir -p "$LUNARIS_PI_DIR/agent" "$LUNARIS_PI_DIR/sessions"
sed "s#__LUNARIS_GATEWAY__#${LUNARIS_GATEWAY_URL}#g" "$LUNARIS_PI_DIR/models.json.tpl" > "$LUNARIS_PI_DIR/agent/models.json"
export PI_CODING_AGENT_DIR="$LUNARIS_PI_DIR/agent"
exec "$LUNARIS_PI_BIN" "$@"`

// piArgs 是 Pi 的命令行参数（已用 Pi 1.5.0 验证）。--no-approve / --no-mcp / -ns（不加载技能）/ -np / --no-themes / -ne：
// 不加载用户仓库里 .pi 的配置、扩展、技能、提示模板与主题，防止它们在 Pi 进程里执行代码；只挂我们的 lunaris-guard。
// plan 档只开只读工具（Pi 默认工具为 read/bash/edit/write）。
func piArgs(dir, model, permission, appendPrompt string) []string {
	a := []string{"--mode", "rpc", "--session-dir", dir + "/sessions", "--continue", "--offline", "-nc",
		"--no-approve", "--no-mcp", "-ns", "-np", "--no-themes",
		"-ne", "-e", piGuardExtension, "--provider", "lunaris", "--model", model, "--append-system-prompt", appendPrompt}
	if permission == "plan" {
		a = append(a, "--tools", "read,grep,find,ls")
	}
	return a
}

func (s *Server) generatePi(ctx context.Context, p genReq, cs *codeSession, leaf *string, title, kind string, begin func() emitter) (*genResult, *genFail) {
	c := p.Claims
	uid, orgID, chatID := c.UserID, c.OrgID, p.ChatID
	in := p.In
	text := strings.TrimSpace(in.Text)
	if st, code, msg := s.piEngineCheck(ctx, uid, orgID, cs); st != 0 {
		return nil, failf(st, code, msg)
	}
	if cs.Environment != "cloud" {
		return nil, failf(http.StatusConflict, "code.engine_local", "本机的高级编码会话由桌面端运行，请在桌面端客户端中打开该会话")
	}
	if text == "" {
		return nil, failf(http.StatusBadRequest, "message.empty", "高级编码会话需要输入消息（不支持重新生成）")
	}
	if !s.sandboxAvailable(ctx, uid, orgID) {
		return nil, failf(http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用")
	}
	if in.Model == "" {
		in.Model = s.resolveDefaultModel(ctx, uid, "chat")
	}
	mi, err := s.loadModel(ctx, in.Model)
	if err != nil {
		return nil, failf(http.StatusBadRequest, "model.unavailable", "模型不可用或管理员尚未配置模型")
	}
	if mi.restricted(s.planIDFor(ctx, uid, orgID), orgID) || !s.modelAllowed(ctx, uid, orgID, in.Model) {
		return nil, failf(http.StatusForbidden, "model.not_allowed", "该模型对当前套餐或组织不可用")
	}
	if _, busy := piBusy.LoadOrStore(chatID, true); busy {
		return nil, failf(http.StatusConflict, "code.busy", "该会话正在运行，请等待当前回复结束或先停止")
	}
	defer piBusy.Delete(chatID)
	bg := context.WithoutCancel(ctx)

	// 本轮代理令牌：绑定会话，结束时撤销
	tok, err := s.insertAgentToken(ctx, agentIssue{UserID: uid, OrgID: orgID, Kind: "session", Name: "云端高级编码", ChatID: chatID, ClientName: "Lunaris Cloud",
		IP: p.ClientIP, TTL: agentSessionTTL, RefreshTTL: agentSessionTTL, CapMicro: s.agentDefaultCap(ctx, uid, s.planGate(ctx, uid, orgID))})
	if err != nil {
		return nil, failf(http.StatusInternalServerError, "internal", "服务器错误")
	}
	defer func() {
		_, _ = s.DB.Exec(bg, `UPDATE agent_tokens SET revoked_at=now() WHERE id=$1 AND revoked_at IS NULL`, tok.ID)
	}()

	// 沙箱里启动 Pi（会话进程）
	sbID, cl, err := s.ensureSandbox(ctx, uid, orgID)
	if err != nil {
		return nil, failf(http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用："+trunc(safeErrText(err), 100))
	}
	piDir := "/workspace/.lunaris/pi/" + chatID
	if err := cl.WriteFile(ctx, sbID, piDir+"/models.json.tpl", piModelsJSON(mi)); err != nil {
		return nil, failf(http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用："+trunc(safeErrText(err), 100))
	}
	prompt := codeGuide(cs) + "\n" + s.identitySection(ctx, in.Model, mi.DisplayName, false)
	pid, err := cl.StartProc(ctx, sbID, sandbox.ProcSpec{
		Cmd: append([]string{"sh", "-c", piLaunchScript, "sh"}, piArgs(piDir, in.Model, cs.Permission, prompt)...),
		Env: map[string]string{"LUNARIS_PI_DIR": piDir, "LUNARIS_PI_BIN": piBin, "LUNARIS_AGENT_TOKEN": tok.Token, "LUNARIS_PERMISSION": cs.Permission,
			"LUNARIS_CHAT_ID": chatID},
		Dir: cs.Dir, MaxSec: int(piTurnTimeout.Seconds()) + 60, Gateway: true})
	if err != nil {
		return nil, failf(http.StatusServiceUnavailable, "code.engine_start_failed", "无法在沙箱中启动高级编码引擎："+trunc(safeErrText(err), 150))
	}
	defer func() { _ = cl.CloseProc(bg, sbID, pid) }()

	// 用户消息与助手消息
	parent := in.ParentID
	if in.Root {
		parent = nil
	}
	ub, _ := json.Marshal(map[string]any{"text": text})
	userMsgID, asstID, err := s.addTurn(ctx, chatID, uid, parent, !in.Root && parent == nil, ub, []byte(`{"text":""}`), in.Model)
	if errors.Is(err, errBadParent) {
		return nil, failf(http.StatusBadRequest, "message.invalid_parent", "父消息无效")
	}
	if err != nil {
		return nil, failf(http.StatusInternalServerError, "internal", "服务器错误")
	}
	s.tg.beginGen(chatID)
	defer s.tg.endGen(chatID)

	ev := begin()
	ev.send("message.start", map[string]any{"userMessageId": userMsgID, "assistantMessageId": asstID, "engine": "pi"})
	m := newPiMapper(ev.send)
	env := &toolEnv{s: s, userID: uid, orgID: orgID, chatID: chatID, kind: "chat"}

	events := make(chan sandbox.ProcEvent, 256)
	streamCtx, cancelStream := context.WithCancel(bg)
	defer cancelStream()
	go s.keepSandboxAwake(streamCtx, sbID)
	go func() {
		defer close(events)
		_ = cl.ProcStream(streamCtx, sbID, pid, func(e sandbox.ProcEvent) {
			select {
			case events <- e:
			case <-streamCtx.Done():
			}
		})
	}()
	send := func(v any) error {
		b, _ := json.Marshal(v)
		return cl.WriteStdin(bg, sbID, pid, append(b, '\n'))
	}
	status := "done"
	var stderrTail string
	if err := send(map[string]any{"type": "prompt", "message": text}); err != nil {
		status, m.errMsg = "error", "无法把消息发送给编码代理："+trunc(safeErrText(err), 100)
	}
	started := time.Now()
	turnTimeout := time.After(piTurnTimeout)
	var abortWait, settleWait <-chan time.Time
	reqDone := ctx.Done()
	ka := time.NewTicker(sseKeepAliveEvery)
	defer ka.Stop()
	abort := func() {
		if abortWait == nil {
			_ = send(map[string]any{"type": "abort"})
			abortWait = time.After(piAbortWait)
		}
	}
loop:
	for status != "error" || abortWait != nil {
		select {
		case <-reqDone: // 用户点了停止或断开
			reqDone = nil
			status = "stopped"
			abort()
		case <-turnTimeout:
			status, m.errMsg = "error", "高级编码本轮超过 30 分钟，已中止"
			abort()
		case <-abortWait:
			break loop
		case <-settleWait: // agent_end 之后迟迟没有 agent_settled：兜底收尾
			break loop
		case <-ka.C:
			if k, ok := ev.(interface{ keepAlive() }); ok && reqDone != nil {
				k.keepAlive()
			}
		case e, ok := <-events:
			if !ok {
				if !m.done && status == "done" {
					status, m.errMsg = "error", firstNonEmpty(m.errMsg, "编码代理连接中断")
				}
				break loop
			}
			switch e.T {
			case "err":
				stderrTail = tail(stderrTail+"\n"+e.Line, 500)
			case "exit":
				if !m.done && status == "done" {
					status, m.errMsg = "error", firstNonEmpty(m.errMsg, "编码代理意外退出："+strings.TrimSpace(stderrTail))
				}
				break loop
			case "out":
				var obj map[string]any
				if json.Unmarshal([]byte(e.Line), &obj) != nil {
					continue
				}
				if str(obj, "type") == "extension_ui_request" {
					s.piUIRequest(ctx, env, ev, obj, send)
					continue
				}
				if m.handle(obj) {
					if abortWait == nil && m.errMsg != "" && status == "done" {
						status = "error"
					}
					break loop
				}
				settleWait = nil
				if m.ended { // agent_end 后任何新事件都重新计时
					settleWait = time.After(piSettleWait)
				}
			}
		}
	}
	if status == "done" && m.errMsg != "" {
		status = "error"
	}
	if status == "done" && m.aborted {
		status = "stopped"
	}

	// 收尾：内容落库、用量展示（计费已由 /v1 按令牌记账，这里只汇总本轮令牌的金额）
	final := strings.TrimSpace(m.text.String())
	body := map[string]any{"text": final, "reasoning": m.reasoning.String(), "error": m.errMsg, "steps": m.steps, "engine": "pi"}
	content, _ := json.Marshal(body)
	_, _ = s.DB.Exec(bg, `UPDATE messages SET content=$2, status=$3, input_tokens=$4, output_tokens=$5 WHERE id=$1`, asstID, content, status, m.usage.In, m.usage.Out)
	newTitle := title
	if newTitle == "" {
		newTitle = truncate(text, 40)
	}
	s.finishTurn(bg, chatID, newTitle)
	if kind == "thread" {
		s.finishThread(bg, chatID, status, m.errMsg, final, false)
	}
	s.auditUser(&http.Request{RemoteAddr: p.ClientIP}, uid, "code_engine.turn", "chat", chatID, map[string]any{"engine": "pi", "status": status,
		"steps": len(m.steps), "durationMs": time.Since(started).Milliseconds()})
	if status == "error" {
		ev.send("error", map[string]string{"message": m.errMsg})
	}
	spent := s.agentTokenSpent(bg, tok.ID)
	cfg := s.billingCfg(bg)
	ev.send("usage", map[string]any{"inputTokens": m.usage.In, "outputTokens": m.usage.Out, "cachedInputTokens": m.usage.Cached, "cacheWriteTokens": m.usage.CacheWrite,
		"credits": cfg.credits(spent), "balance": s.balance(bg, uid), "costAmount": amtOf(spent), "balanceAmount": amtOf(s.balanceMicro(bg, uid)), "currency": cfg.Currency})
	ev.send("message.end", map[string]string{"status": status, "title": newTitle})
	return &genResult{Status: status, Err: m.errMsg}, nil
}

// piUIRequest 处理 Pi 扩展转发给宿主的界面请求：confirm（lunaris-guard 的权限确认）走现有 tool.confirm 流程；
// 其它对话框（select / input / editor）云端没有对应界面，一律按取消回复。
func (s *Server) piUIRequest(ctx context.Context, env *toolEnv, ev emitter, req map[string]any, send func(any) error) {
	id := str(req, "id")
	if str(req, "method") != "confirm" {
		_ = send(map[string]any{"type": "extension_ui_response", "id": id, "cancelled": true})
		return
	}
	// lunaris-guard 约定：title = 工具名，message = 参数 JSON（见 infra/sandbox/pi/lunaris-guard.ts）
	name := firstNonEmpty(str(req, "title"), "tool")
	args := json.RawMessage(`{}`)
	if msg := str(req, "message"); json.Valid([]byte(msg)) {
		args = json.RawMessage(msg)
	} else if msg != "" {
		args, _ = json.Marshal(map[string]string{"detail": msg})
	}
	ok := s.awaitApproval(ctx, env, ev, id, name, "高级编码 · "+piLabel(name), args)
	_ = send(map[string]any{"type": "extension_ui_response", "id": id, "confirmed": ok})
}

// ---------- 本机引擎结果写回 ----------

// engineMessages：POST /chats/{id}/engine-messages。桌面端在本机运行 Pi，每轮结束后把用户消息与助手回复（正文、思考、步骤摘要）写回对话，
// 手机端 / 网页可以查看历史（不能续跑）。模型用量已由 /v1 按代理令牌记账，这里不计费。
func (s *Server) engineMessages(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ParentID  *string `json:"parentId"`
		UserText  string  `json:"userText"`
		Text      string  `json:"text"`
		Reasoning string  `json:"reasoning"`
		Model     string  `json:"model"`
		Status    string  `json:"status"`
		Error     string  `json:"error"`
		Steps     []struct {
			ID      string          `json:"id"`
			Name    string          `json:"name"`
			Args    json.RawMessage `json:"args"`
			Summary string          `json:"summary"`
			Error   string          `json:"error"`
			Output  string          `json:"output"`
		} `json:"steps"`
		InputTokens  int `json:"inputTokens"`
		OutputTokens int `json:"outputTokens"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "请求格式不正确")
		return
	}
	ctx, c, chatID := r.Context(), claimsOf(r), chi.URLParam(r, "id")
	var codeRaw []byte
	var leaf *string
	var title, kind string
	if s.DB.QueryRow(ctx, `SELECT code, current_leaf_id, title, kind FROM chats WHERE id=$1 AND user_id=$2 AND mode='code'`, chatID, c.UserID).Scan(&codeRaw, &leaf, &title, &kind) != nil {
		writeErr(w, http.StatusNotFound, "chat.not_found", "对话不存在")
		return
	}
	if cs := loadCode(codeRaw); cs == nil || (cs.Engine != "pi" && cs.Engine != "opencode") || cs.Environment != "local" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "只有本机的高级编码会话可以写回引擎消息")
		return
	}
	in.UserText = strings.TrimSpace(in.UserText)
	if in.UserText == "" || len(in.Steps) > 500 {
		writeErr(w, http.StatusBadRequest, "request.invalid", "userText 不能为空，steps 最多 500 条")
		return
	}
	switch in.Status {
	case "":
		in.Status = "done"
	case "done", "error", "stopped":
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "status 只能是 done、error 或 stopped")
		return
	}
	steps := make([]step, 0, len(in.Steps))
	for _, st := range in.Steps {
		args := st.Args
		if !json.Valid(args) {
			args = json.RawMessage(`{}`)
		}
		steps = append(steps, step{ID: trunc(st.ID, 100), Name: trunc(st.Name, 100), Args: args, Summary: trunc(st.Summary, 200), Error: trunc(st.Error, 300),
			Output: clipHeadTail(st.Output, historyToolOutputMax)})
	}
	parent := in.ParentID
	if parent == nil {
		parent = leaf
	}
	if parent != nil && !s.messageInChat(ctx, chatID, *parent) {
		writeErr(w, http.StatusBadRequest, "message.invalid_parent", "父消息无效")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	ub, _ := json.Marshal(map[string]any{"text": in.UserText})
	var userID, asstID string
	if err := tx.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content) VALUES ($1,$2,'user',$3) RETURNING id`, chatID, parent, ub).Scan(&userID); err != nil {
		writeErr(w, http.StatusBadRequest, "message.invalid_parent", "父消息无效")
		return
	}
	eng := "pi"
	if cs := loadCode(codeRaw); cs != nil && cs.Engine != "" {
		eng = cs.Engine
	}
	ab, _ := json.Marshal(map[string]any{"text": strings.TrimSpace(in.Text), "reasoning": in.Reasoning, "error": trunc(in.Error, 500), "steps": steps, "engine": eng})
	if err := tx.QueryRow(ctx, `INSERT INTO messages (chat_id,parent_id,role,content,model_slug,status,input_tokens,output_tokens) VALUES ($1,$2,'assistant',$3,NULLIF($4,''),$5,$6,$7) RETURNING id`,
		chatID, userID, ab, trunc(in.Model, 100), in.Status, max(in.InputTokens, 0), max(in.OutputTokens, 0)).Scan(&asstID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if title == "" {
		title = truncate(in.UserText, 40)
	}
	if _, err := tx.Exec(ctx, `UPDATE chats SET current_leaf_id=$2, title=$3, updated_at=now() WHERE id=$1`, chatID, asstID, title); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if kind == "thread" {
		note := trunc(strings.TrimSpace(in.Text), threadSummaryChars)
		if in.Status == "error" {
			note = "出错：" + trunc(in.Error, 200)
		} else if in.Status == "stopped" && note == "" {
			note = "已中止"
		}
		if _, err := tx.Exec(ctx, `UPDATE chats SET thread_status='idle', thread_note=$2 WHERE id=$1`, chatID, note); err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
	}
	if tx.Commit(ctx) != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"userMessageId": userID, "assistantMessageId": asstID, "title": title})
}
