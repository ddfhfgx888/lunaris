package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// emitter 是生成过程的事件出口：HTTP 请求时写 SSE，后台任务时直接丢弃。
type emitter interface {
	send(event string, v any)
}

// discardSink 丢弃所有事件（定时任务在后台运行时使用）。
type discardSink struct{}

func (discardSink) send(string, any) {}

// genReq 描述一次“生成回复”：由谁、在哪个对话、发了什么。HTTP 与后台任务共用。
type genReq struct {
	Claims     *auth.Claims
	ChatID     string
	In         sendReq
	Background bool // 后台运行：不提供需要用户确认的工具、本机工具与沙箱工具
	AllowCode  bool // 允许后台子线程以 Code / Pi 模式执行（用于项目派生的云端编码子线程）
	// 来源（只有 HTTP 请求有）：X-Device-Proof 证明请求来自某台电脑自己的本机连接；其余用于远程审计与确认卡
	DeviceProof, ClientPlatform, ClientName, ClientIP string
}

// genFail 是在开始生成之前的失败（对应 HTTP 状态码与错误码）。
type genFail struct {
	Status     int
	Code, Msg  string
	RetryAfter int
	Extra      map[string]any // 附加到错误体里的字段（如 resetAt、locked、needTier）
}

func (f *genFail) Error() string { return f.Msg }

// genResult 是生成结束后的结果。
type genResult struct {
	Status string // done | error | stopped
	Err    string
}

func (s *Server) sendMessage(w http.ResponseWriter, r *http.Request) {
	var in sendReq
	if !decode(w, r, &in) {
		return
	}
	if !s.riskGate(w, r, "chat", claimsOf(r).UserID, in.Text) {
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "internal", "不支持流式输出")
		return
	}
	p := genReq{Claims: claimsOf(r), ChatID: chi.URLParam(r, "id"), In: in, DeviceProof: strings.TrimSpace(r.Header.Get("X-Device-Proof")),
		ClientPlatform: trunc(r.Header.Get("X-Lunaris-Platform"), 20), ClientName: trunc(strings.TrimSpace(r.Header.Get("X-Lunaris-Client-Name")), 60), ClientIP: clientIP(r)}
	if p.DeviceProof == "" {
		p.DeviceProof = strings.TrimSpace(in.DeviceProof)
	}
	_, fail := s.generate(r.Context(), p, func() emitter {
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("X-Accel-Buffering", "no")
		w.WriteHeader(http.StatusOK)
		return sse{w, fl}
	})
	if fail != nil {
		s.recordRejection(r.Context(), p.Claims.UserID, in.Model, "", clientFrom(r.Context()), fail.Code)
		if fail.RetryAfter > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(fail.RetryAfter))
		}
		body := map[string]any{"code": fail.Code, "message": i18n.For(w, fail.Msg)}
		for k, v := range fail.Extra {
			body[k] = v
		}
		writeJSON(w, fail.Status, body)
	}
}

func failf(status int, code, msg string) *genFail {
	return &genFail{Status: status, Code: code, Msg: msg}
}

// autoApprovalAllowed：平台设置 security.allowAutoApproval，缺省为 true。
func (s *Server) autoApprovalAllowed(ctx context.Context) bool {
	var v json.RawMessage
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='security'`).Scan(&v) != nil {
		return true
	}
	var m struct {
		AllowAutoApproval *bool `json:"allowAutoApproval"`
	}
	if json.Unmarshal(v, &m) != nil || m.AllowAutoApproval == nil {
		return true
	}
	return *m.AllowAutoApproval
}

// userPrefs 读取用户偏好：记忆开关与工具确认模式（已结合平台安全设置，返回生效值）。
func (s *Server) userPrefs(ctx context.Context, uid string) (memory bool, toolApproval string) {
	var mem, ta *string
	_ = s.DB.QueryRow(ctx, `SELECT preferences->>'memory', preferences->>'toolApproval' FROM users WHERE id=$1`, uid).Scan(&mem, &ta)
	memory = mem == nil || *mem != "false"
	toolApproval = "ask"
	if ta != nil && (*ta == "auto" || *ta == "turbo") && s.autoApprovalAllowed(ctx) {
		toolApproval = *ta
	}
	return
}

// generate 是一次回复的完整流程：校验、取模型与渠道、写入用户消息、工具循环、计费与落库。
// begin 在所有校验通过、真正开始输出前调用，返回事件出口；校验失败时返回 *genFail 且不会调用 begin。
func (s *Server) generate(ctx context.Context, p genReq, begin func() emitter) (*genResult, *genFail) {
	in := p.In
	c := p.Claims
	ctx, done := s.live.track(ctx, c.UserID) // 后台子线程、定时任务不经过 requireAuth，也要能随账号停用中断
	defer done()
	ctx, untrack := s.tg.track(ctx, p.ChatID) // 停止子线程、删除对话时中止，不再继续计费
	defer untrack()
	ctx = context.WithValue(ctx, ctxKey{}, c)
	chatID, uid, orgID := p.ChatID, c.UserID, c.OrgID
	in.Text = strings.TrimSpace(in.Text)
	// 本人的对话，或本团队里团队可见的对话（见 team.go）。套餐、记账与路由都按对话所在的空间，不按当前切换到的空间
	access, allowed := s.chatAccess(ctx, chatID, c)
	if !allowed {
		return nil, failf(http.StatusNotFound, "chat.not_found", "对话不存在")
	}
	if orgID = access.OrgID; orgID != c.OrgID {
		cp := *c
		cp.OrgID = orgID
		ctx = context.WithValue(ctx, ctxKey{}, &cp)
	}
	gate := s.planGate(ctx, uid, orgID) // 套餐的功能开关；关闭的工具静默不提供
	if gate.teamLocked() {
		return nil, failf(http.StatusForbidden, codeTeamPlanRequired, msgTeamPlanRequired)
	}

	if len(in.Effort) > 32 {
		return nil, failf(http.StatusBadRequest, "request.invalid", "effort 无效")
	}
	if in.Search != "" && !validSearchMode(in.Search) {
		return nil, failf(http.StatusBadRequest, "request.invalid", "search 只能是 auto、on 或 off")
	}
	if in.Research && !gate.feature("research") {
		return nil, failf(http.StatusForbidden, "plan.feature_disabled", "当前套餐不包含"+featureLabel("research"))
	}
	if in.Research && !s.searchConfigured(ctx) {
		return nil, failf(http.StatusBadRequest, "research.unavailable", "管理员尚未配置搜索服务，无法使用研究模式")
	}

	var leaf, projectID, assistantID *string
	var title, mode, kind string
	var temporary bool
	var codeRaw []byte
	var boundDevice *string
	var personaOv []byte
	if s.DB.QueryRow(ctx, `SELECT current_leaf_id, title, project_id, assistant_id, is_temporary, mode, code, kind, device_id::text, persona_override FROM chats WHERE id=$1`, chatID).
		Scan(&leaf, &title, &projectID, &assistantID, &temporary, &mode, &codeRaw, &kind, &boundDevice, &personaOv) != nil {
		return nil, failf(http.StatusNotFound, "chat.not_found", "对话不存在")
	}
	if access.Team {
		// 项目 / 助手被收回后，历史对话不再带入它们的内容
		if projectID != nil {
			if _, ok := s.projectAccess(ctx, *projectID, c); !ok {
				projectID = nil
			}
		}
		if assistantID != nil && !s.assistantUsable(ctx, *assistantID, uid, orgID) {
			assistantID = nil
		}
	}
	// 团队可见的对话别人也能看到：不带任何发言人的私人内容（记忆、历史对话、人格、本机与远程电脑）
	if access.Shared {
		boundDevice, personaOv = nil, nil
		in.DeviceProof, p.DeviceProof = "", ""
	}
	// Code 会话：运行环境决定工具来源，先确认环境可用再继续（避免留下没有回复的用户消息）
	var cs *codeSession
	var codeDev *wsConn
	if mode == "code" && (!p.Background || p.AllowCode) {
		if cs = loadCode(codeRaw); cs == nil {
			return nil, failf(http.StatusInternalServerError, "internal", "会话配置损坏")
		}
		if !gate.feature("code") {
			return nil, failf(http.StatusForbidden, "plan.feature_disabled", "当前套餐不包含"+featureLabel("code"))
		}
		if cs.Engine == "pi" || cs.Engine == "opencode" { // 高级编码：云端由后端在沙箱里驱动 Pi；本机由桌面端运行 OpenCode/Pi，结果经 engine-messages 写回
			return s.generatePi(ctx, p, cs, leaf, title, kind, begin)
		}
		switch {
		case cs.Environment == "cloud":
			if !s.sandboxAvailable(ctx, uid, orgID) {
				return nil, failf(http.StatusServiceUnavailable, "code.sandbox_unavailable", "云端沙箱当前不可用")
			}
		case cs.Permission != "plan": // 计划模式不执行任何工具，不需要设备
			var f *genFail
			if codeDev, f = s.resolveCodeDevice(p, uid); f != nil {
				return nil, f
			}
		}
	}
	// 普通对话 / 项目对话 / 定时任务：本机自用或远程操控电脑（见 remote.go）；
	// 若对话自身未指定设备，但归属项目绑定了远程主机，自动继承项目主机（涵盖总对话、普通对话与项目子线程）
	inheritedProjectDevice := false
	if boundDevice == nil && projectID != nil && !access.Shared {
		var pdev *string
		if s.DB.QueryRow(ctx, `SELECT device_id::text FROM projects WHERE id=$1 AND owner_id=$2`, *projectID, uid).Scan(&pdev) == nil && pdev != nil && *pdev != "" {
			boundDevice = pdev
			if p.Background && kind == "thread" && strings.TrimSpace(p.In.DeviceID) == "" {
				p.In.DeviceID = *pdev
				inheritedProjectDevice = true
			}
		}
	}
	var dev *deviceUse
	if cs == nil && !access.Shared {
		var f *genFail
		if dev, f = s.resolveChatDevice(ctx, p, gate, uid, chatID, boundDevice); f != nil {
			// 项目子线程继承项目设备时，若电脑临时离线/关闭远程则降级继续执行（不让整个子线程卡死）；定时任务显式绑定则按失败报错
			if !inheritedProjectDevice {
				return nil, f
			}
		}
		if dev != nil && dev.release != nil {
			defer dev.release()
		}
	}

	// 模型与路由
	if in.Model == "" { // 没指定模型：用户默认 → 平台默认 → 第一个可用模型
		kind := "chat"
		if in.Research {
			kind = "research"
		}
		in.Model = s.resolveDefaultModel(ctx, uid, kind)
	}
	// 混合模式：按本条消息的任务类型分工到具体模型（见 hybrid_routing.go），之后的计费、限额、记录都按实际模型走
	var hybrid *hybridPick
	if in.Model == hybridSlug {
		var hf *genFail
		if hybrid, hf = s.resolveHybridModel(ctx, &in, uid, orgID, cs != nil); hf != nil {
			return nil, hf
		}
		in.Model = hybrid.Model.Slug
		in.Effort = "auto" // 客户端传的思考档位属于“混合模式”，不一定在实际模型的档位清单里；交给自动判断
	}
	planID := s.planIDFor(ctx, uid, orgID)
	mi, err := s.loadModel(ctx, in.Model)
	if err != nil {
		return nil, failf(http.StatusBadRequest, "model.unavailable", "模型不可用或管理员尚未配置模型")
	}
	preAdj := s.matchModelAdjustment(ctx, uid, planID, in.Model, in.Effort, true)
	tempAllowed := preAdj != nil && preAdj.AccessMode == "allow"
	if mi.restricted(planID, orgID) && !tempAllowed {
		return nil, failf(http.StatusForbidden, "model.not_allowed", "该模型对当前套餐或组织不可用")
	}
	caps, price := mi.Caps, mi.Price
	if !s.modelAllowed(ctx, uid, orgID, in.Model) && !tempAllowed {
		msg, extra := s.notInPlan(ctx, uid, orgID, in.Model)
		f := failf(http.StatusForbidden, "model.not_in_plan", msg)
		f.Extra = extra
		return nil, f
	}
	// 线路（见 routing_lines.go）：显式 > 用户偏好 > 管理员默认 > 自动；后台任务与子线程不看显式与用户偏好
	explicitLine := strings.TrimSpace(in.RouteGroupID)
	if explicitLine == "" {
		explicitLine = strings.TrimSpace(in.Line)
	}
	line, lf := s.chooseLine(ctx, lineReq{Slug: in.Model, UserID: uid, OrgID: orgID, Admin: isPlatformAdmin(c),
		Explicit: explicitLine, Fallback: in.LineFallback, UsePref: !p.Background && kind != "thread"})
	if lf != nil {
		return nil, lf
	}
	cands := line.Cands
	if line.ID == "" {
		if cands, err = s.resolveRoutes(ctx, in.Model, uid, orgID); err != nil || len(cands) == 0 {
			return nil, failf(http.StatusBadRequest, "model.unavailable", "模型不可用或管理员尚未配置模型")
		}
	}
	// 思考档位：必须在该模型的档位清单内；不具备思考能力的模型沿用旧的 low / medium / high 校验并忽略
	rc := mi.reasoning()
	var rparam *gateway.ReasoningParam
	reasoningUsed := false
	// effort="auto"：按问题难度在该模型自己的档位里挑一档（规则判断，不额外花 token）；关闭自动判断或模型没有档位时按“未指定”处理
	autoPicked := false
	// 未传 effort 的前台对话按 auto 处理（与 GET /models 的 defaultEffort 一致）；后台任务、线程保持“不指定”
	if in.Effort == "" && !p.Background && kind != "thread" && rc.Type != "none" && len(rc.Levels) > 0 {
		in.Effort = "auto"
	}
	if in.Effort == "auto" {
		in.Effort = ""
		if cfg := s.autoEffortConfig(ctx); cfg.Enabled && rc.Type != "none" {
			tier := autoTier(in.Text, len(in.FileIDs) > 0, in.Research, len(in.Tools) > 0 || len(in.MCPIDs) > 0)
			if id := pickAutoLevel(rc.Levels, tier, cfg.Sensitivity); id != "" {
				in.Effort, autoPicked = id, true
			}
		}
	}
	effortID := in.Effort
	if in.Effort != "" {
		if rc.Type != "none" {
			if rc.level(in.Effort) == nil {
				return nil, failf(http.StatusBadRequest, "request.invalid", "effort 不在该模型的档位内，可选："+strings.Join(rc.levelIDs(), "、"))
			}
			rparam, reasoningUsed = rc.param(in.Effort)
		} else if !slices.Contains(legacyEfforts, in.Effort) {
			return nil, failf(http.StatusBadRequest, "request.invalid", "effort 只能是 low、medium 或 high")
		}
	}
	// 结合已确定的思考档位，精确匹配模型临时调整（支持按档位临时禁用、临时开放或折扣计费）
	activeAdj := s.matchModelAdjustment(ctx, uid, planID, in.Model, effortID, false)
	if activeAdj != nil && activeAdj.AccessMode == "deny" {
		return nil, failf(http.StatusForbidden, "model.temporarily_disabled", cmpOr(activeAdj.DenyReason, "该模型在当前条件下临时暂停使用"))
	}
	if tempAllowed && (activeAdj == nil || activeAdj.AccessMode != "allow") {
		if mi.restricted(planID, orgID) {
			return nil, failf(http.StatusForbidden, "model.not_allowed", "该模型对当前套餐或组织不可用")
		}
		if !s.modelAllowed(ctx, uid, orgID, in.Model) {
			msg, extra := s.notInPlan(ctx, uid, orgID, in.Model)
			f := failf(http.StatusForbidden, "model.not_in_plan", msg)
			f.Extra = extra
			return nil, f
		}
	}
	thinkingModel := rc.Type != "none" || slices.Contains(caps, "reasoning") || mi.Visibility != "none"
	if ok, retry := s.limiter.allow(spaceKeyOf(uid, orgID), s.planRPM(ctx, uid, orgID)); !ok {
		f := failf(http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
		f.RetryAfter = retry
		return nil, f
	}
	promoFree := activeAdj != nil && activeAdj.DiscountRate != nil && *activeAdj.DiscountRate <= 0.0001
	if !price.free() && !promoFree {
		if ge := s.billGate(ctx, uid, orgID, 0); ge != nil {
			return nil, ge.fail()
		}
	}
	// 并发：套餐限制该用户同时进行的生成数（含后台任务与子线程）
	if !s.conc.acquire(gate.spaceKey(uid), gate.concurrencyLimit()) {
		return nil, failf(http.StatusTooManyRequests, "plan.concurrency", fmt.Sprintf("当前套餐最多同时进行 %d 个生成，请等待进行中的回复结束", gate.Concurrency))
	}
	defer s.conc.release(gate.spaceKey(uid))

	// 用户消息（或重新生成时使用已有的用户消息）
	var userMsgID, asstID string
	initial := map[string]any{"text": ""}
	if hybrid != nil {
		initial["routed"] = hybrid.routedEvent() // 混合模式的分工结果随消息保存，刷新后客户端仍能展示
	}
	initialContent, _ := json.Marshal(initial)
	if in.Text != "" || len(in.FileIDs) > 0 {
		parent := in.ParentID
		if in.Root {
			parent = nil
		}
		content := map[string]any{"text": in.Text}
		if len(in.FileIDs) > 0 {
			files := []map[string]string{}
			for _, fid := range in.FileIDs {
				var name, mime string
				if s.DB.QueryRow(ctx, `SELECT name, mime FROM files WHERE id=$1 AND owner_id=$2`, fid, uid).Scan(&name, &mime) == nil {
					files = append(files, map[string]string{"id": fid, "name": name, "mime": mime})
				}
			}
			content["files"] = files
		}
		cb, _ := json.Marshal(content)
		// 回答一并写入并成为当前位置（见 chat_turn.go）：打开运行中的子线程（或异常中断的对话）也能立刻看到任务与当前进度
		var err error
		if userMsgID, asstID, err = s.addTurn(ctx, chatID, uid, parent, !in.Root && parent == nil, cb, initialContent, in.Model); err != nil {
			if errors.Is(err, errBadParent) {
				return nil, failf(http.StatusBadRequest, "message.invalid_parent", "父消息无效")
			}
			return nil, failf(http.StatusInternalServerError, "internal", "服务器错误")
		}
	} else {
		if in.ParentID == nil {
			return nil, failf(http.StatusBadRequest, "message.empty", "消息不能为空")
		}
		var role string
		if err := s.DB.QueryRow(ctx, `SELECT role FROM messages WHERE id=$1 AND chat_id=$2`, *in.ParentID, chatID).Scan(&role); err != nil || role != "user" {
			return nil, failf(http.StatusBadRequest, "message.invalid_parent", "只能对用户消息重新生成")
		}
		userMsgID = *in.ParentID
		if asstID, err = s.addReply(ctx, chatID, userMsgID, initialContent, in.Model); err != nil {
			return nil, failf(http.StatusInternalServerError, "internal", "服务器错误")
		}
	}

	// 视频附件：发送时触发解析（已有任务则复用）；视频以“关键帧 + 带时间戳的转写”进入上下文，不支持看图的模型只给文字（见 video_ctx.go）
	videoJobs := s.startMessageVideos(ctx, uid, orgID, chatID, userMsgID)
	fileOpts := fileCtxOpts{Vision: modelVision(mi), TranscriptBudget: transcriptBudget(mi)}
	history, err := s.historyOpt(ctx, userMsgID, fileOpts)
	if err != nil {
		_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE messages SET status='error', content=jsonb_set(content,'{error}',to_jsonb($2::text)) WHERE id=$1`, asstID, "服务器错误")
		return nil, failf(http.StatusInternalServerError, "internal", "服务器错误")
	}

	// 工具与系统提示
	memPref, approval := s.userPrefs(ctx, uid)
	memoryOn := !temporary && !access.Shared && memPref && gate.feature("memory")
	autoApprove := !p.Background && (approval == "auto" || approval == "turbo")
	env := &toolEnv{s: s, userID: uid, orgID: orgID, chatID: chatID, projectID: projectID, kind: kind, approval: approval, model: in.Model}
	if dev != nil && !dev.remote {
		env.localDev = dev.conn
	}
	registry := map[string]serverTool{}
	// 联网搜索三态（见 search_mode.go）：后台任务与 Code 会话不套用偏好，只认请求里明确给出的 search / tools
	searchMode := s.resolveSearchMode(ctx, in, uid, !p.Background && cs == nil)
	if (in.Research || (searchMode != searchOff && gate.feature("webSearch"))) && s.searchConfigured(ctx) {
		registry["web_search"] = webSearchTool
		if !in.Research {
			env.searchGenMax = searchMaxPerGen
		}
		if gate.planRow != nil {
			env.searchDayMax = gate.Limits.MaxSearchesPerDay
		}
	}
	// web_fetch 对所有聊天默认可用（不需要勾选、不依赖搜索服务）；每次生成最多抓取 fetchMaxPerGen 次，见 webFetchTool
	registry["web_fetch"] = webFetchTool
	// video_inspect：对话里有视频时提供（按时间段取帧与字幕，见 video_tools.go）
	env.vision = fileOpts.Vision
	// media_link：用户消息含白名单平台链接且服务器装了 yt-dlp 时提供（见 media_link_tool.go）
	if len(platformLinksIn(userText(history))) > 0 && s.linkAvailable(ctx) {
		registry["media_link"] = mediaLinkTool
	}
	_, linkTool := registry["media_link"]
	// 视频理解总开关关闭时两个工具都不注册（linkAvailable 已含总开关）
	if s.videoUnderstandingOn(ctx) && (len(videoJobs) > 0 || linkTool || s.chatHasVideos(ctx, chatID, uid)) {
		registry["video_inspect"] = videoInspectTool
	}
	// 记忆工具按用户的记忆设置注册（计划模式只提供只读工具；临时对话、Code 会话、关闭记忆时不检索历史）
	if gate.feature("memory") && !access.Shared {
		s.registerMemoryTools(ctx, registry, uid, memoryOn && !p.Background && !(cs != nil && cs.Permission == "plan"), memoryOn && cs == nil)
	}
	// 任何对话都注入当前日期，避免模型把自己的知识截止日期当作今天
	extra := []string{"当前日期：" + time.Now().Format("2006-01-02") + "。"}
	if _, ok := registry["web_search"]; ok && !in.Research {
		if searchMode == searchOn {
			extra = append(extra, searchOnGuide)
		} else {
			extra = append(extra, searchAutoGuide)
		}
	} else if !in.Research && !p.Background && cs == nil && searchMode != searchOff {
		// 没有搜索工具（套餐不含或平台未配置搜索服务）：让模型如实告知，而不是只回答“知识截止日期”
		extra = append(extra, searchUnavailableGuide)
	}
	maxIter := maxToolIterations
	if in.Research {
		maxIter = maxResearchIterations
		extra = append(extra, researchGuide)
	}
	remoteSave := true // 远程结果是否落库（偏好 remoteSaveResults）
	sandboxOn := false
	// heavyTools：沙箱 / 本机 / 远程电脑工具。只有它们被实际调用过，后续轮次才按 code 用途选路由（只“提供”不算）
	heavyTools := map[string]bool{}
	markHeavy := func(tools map[string]serverTool) map[string]serverTool {
		for k := range tools {
			heavyTools[k] = true
		}
		return tools
	}
	if cs != nil { // Code 会话不看请求里的 tools / desktop，由会话配置决定
		maxIter = maxResearchIterations
		extra = append(extra, codeGuide(cs))
		if cs.Environment == "cloud" {
			sandboxOn = true
			env.workDir = cs.Dir
			for k, t := range markHeavy(codeToolSet(s.sandboxTools(), cs.Permission)) {
				registry[k] = t
			}
		}
	} else if !p.Background && gate.feature("sandbox") && s.sandboxAvailable(ctx, uid, orgID) {
		sandboxOn = true
		for k, t := range markHeavy(s.sandboxTools()) {
			registry[k] = t
		}
		netNote := "沙箱当前没有开放联网：不能 pip install / npm install，只能用镜像里已有的工具（已预装 python-docx、openpyxl、python-pptx、pandas、matplotlib、reportlab 等常用库）。"
		if s.sandboxCfg(ctx).Network {
			netNote = "沙箱可以访问公网（pip install、npm install、apt 下载、curl 都可用；无法访问内网），并且已预装 python-docx、openpyxl、python-pptx、pandas、matplotlib、reportlab、pypdf、Pillow、pandoc、LibreOffice（headless）和中文字体：生成 Word / Excel / PPT / PDF 时直接使用这些库，缺什么库就先 pip install，不要手工拼 XML 或说“沙箱没有网络”。"
		}
		extra = append(extra, "云端沙箱已自动就绪：需要运行代码、验证计算、处理附件或生成文档时，请直接调用 sandbox_exec、code_run 等工具在隔离的云端沙箱中执行（工作目录 /workspace 持久保存），不要凭空猜测输出。"+netNote+sandboxDeliverGuide)
	} else if !p.Background {
		// 沙箱没提供给模型：如实说明原因，别只回答“不能”
		switch {
		case !gate.feature("sandbox"):
			extra = append(extra, "云端沙箱在当前套餐中未开通，你本轮无法运行代码或命令。用户问起时请如实说明“当前套餐不含云端沙箱”，可建议升级套餐；不要编造运行结果。")
		case !s.sandboxAvailable(ctx, uid, orgID):
			extra = append(extra, "平台的云端沙箱当前不可用（管理员尚未配置沙箱节点，或节点暂时离线），你本轮无法运行代码或命令。用户问起时请如实告知并建议联系管理员（后台 → 沙箱 配置节点）；不要编造运行结果。")
		}
	}
	// 项目工具：总助手 / 子线程可派生与汇总子线程；项目里的普通对话与子线程可把成果存进文件库
	extra = append(extra, s.registerProjectTools(registry, env, cs != nil)...)
	var imgUserText string // 本轮（重新生成时是被回复的那条）用户消息，用于判断是否明确要图
	_ = s.DB.QueryRow(ctx, `SELECT coalesce(content->>'text','') FROM messages WHERE id=$1`, userMsgID).Scan(&imgUserText)
	env.attachImages = s.messageImageIDs(ctx, userMsgID, uid)
	extra = append(extra, s.registerMediaTools(ctx, registry, env, gate, mediaOpts{
		Skip: cs != nil || temporary || p.Background || in.Research || !access.Owner, AutoImage: s.userAutoImage(ctx, uid),
		ManualImage: slices.Contains(in.Tools, "generate_image"), ImageModel: in.ImageModel, ImageParams: in.ImageParams,
		ManualVideo: slices.Contains(in.Tools, "generate_video"), VideoModel: in.VideoModel, VideoParams: in.VideoParams,
		UserText: imgUserText})...)
	if skills := s.enabledSkills(ctx, uid, orgID); len(skills) > 0 && gate.feature("skills") {
		for k, t := range s.skillTools(skills, sandboxOn) {
			registry[k] = t
		}
		extra = append(extra, skillsPrompt(skills))
	}
	// Code 计划模式严格保持只读：不注入会写入技能/定时任务的变更工具
	skipAgentMgmt := p.Background || access.Shared || temporary || (cs != nil && cs.Permission == "plan")
	extra = append(extra, s.registerSkillManagementTools(registry, c, gate, skipAgentMgmt)...)
	extra = append(extra, s.registerTaskTools(registry, gate, skipAgentMgmt)...)
	if cs != nil {
		if codeDev != nil {
			for k, t := range markHeavy(s.desktopTools(codeDev, cs.Permission)) {
				registry[k] = t
			}
		}
	} else if dev != nil && dev.remote {
		plat, cname := p.ClientPlatform, p.ClientName
		if p.Background {
			if kind == "thread" {
				plat, cname = "project_thread", "项目子线程"
			} else {
				plat, cname = "scheduled_task", "定时任务"
			}
		}
		for k, t := range markHeavy(s.remoteTools(dev, env, remoteOrigin{platform: plat, clientName: cname, ip: p.ClientIP, userText: imgUserText})) {
			registry[k] = t
		}
		extra = append(extra, remoteGuide(dev.name))
		remoteSave = s.userRemoteSave(ctx, uid)
	} else if dev != nil {
		if tools := markHeavy(s.desktopTools(dev.conn, approval)); len(tools) > 0 {
			for k, t := range tools {
				registry[k] = t
			}
			if approval == "turbo" {
				extra = append(extra, "你可以通过 local__ 开头的工具操作用户的本机。当前为 Turbo 模式：可直接读取/列出/编辑任何非高危路径（支持 ~/Desktop、~/Documents 等路径）并运行常规非破坏性命令，无需用户预先授权目录；涉及删除、系统目录或敏感凭据等高危操作时桌面端会自动向用户确认。需要提前申请权限或访问高危资源时，也可调用 local__request_access 主动向用户申报所需文件和操作。")
			} else {
				extra = append(extra, "你可以通过 local__ 开头的工具操作用户的本机（桌面端会在需要时向用户确认）。无论当前处于手动询问还是自动模式，当你发现需要访问尚未授权的文件/目录（例如用户询问桌面或某个具体路径）或需要执行受限操作时，请主动调用 local__request_access 工具向用户申报所需的路径（支持 ~/Desktop 等）、操作与理由；用户批准后会立即生效，你可紧接着继续完成任务，无需让用户手动去设置里找。")
			}
			if _, hasPi := tools["local__pi_code"]; hasPi {
				extra = append(extra, "本机已就绪 Pi 编码子线程工具（local__pi_code）：遇到独立的多文件编码、重构、排错或测试任务时，你可以在本轮直接并发调用多个 local__pi_code（最多 4 个并行）委派给独立的 Pi 编码代理子线程，等全部返回后统一向用户汇总。")
			}
		}
	} else if !access.Shared && !p.Background {
		extra = append(extra, s.registerAutoRemoteTools(ctx, registry, env, gate, remoteOrigin{platform: p.ClientPlatform, clientName: p.ClientName, ip: p.ClientIP, userText: imgUserText}, false)...)
		if _, hasAutoRemote := registry["remote_call"]; hasAutoRemote {
			heavyTools["remote_call"] = true
			remoteSave = s.userRemoteSave(ctx, uid)
		}
	}
	if installs := s.loadMCP(ctx, uid, orgID, in.MCPIDs); gate.feature("mcp") && len(installs) > 0 && (cs == nil || cs.Permission != "plan") {
		for k, t := range s.mcpTools(installs, autoApprove) {
			registry[k] = t
		}
	}
	if p.Background { // 后台没有人可以确认：需要确认的工具一律不提供
		for k, t := range registry {
			if t.confirm {
				delete(registry, k)
			}
		}
	}
	var enabled []string
	var defs []gateway.ToolDef
	for name, t := range registry {
		enabled = append(enabled, name)
		defs = append(defs, t.def)
	}
	slices.Sort(enabled)
	slices.SortFunc(defs, func(a, b gateway.ToolDef) int { return strings.Compare(a.Name, b.Name) })
	// 用户消息含链接时才提示（不无条件加长系统提示）；重新生成时看被回复的那条用户消息
	if _, ok := registry["media_link"]; ok {
		extra = append(extra, linkGuide)
	} else if hasURL(userText(history)) {
		extra = append(extra, fetchURLHint)
	}
	if len(videoJobs) > 0 {
		extra = append(extra, videoGuide)
	}
	// 服务端预搜索：不依赖模型自觉。on 始终搜；auto 在用户消息（重新生成时是被回复的那条）需要实时信息时搜
	var userQuestion string
	_ = s.DB.QueryRow(ctx, `SELECT coalesce(content->>'text','') FROM messages WHERE id=$1`, userMsgID).Scan(&userQuestion)
	var pre *autoSearchResult
	if _, ok := registry["web_search"]; ok && !in.Research && (searchMode == searchOn || (searchMode == searchAuto && needsFreshInfo(userQuestion))) {
		if q := searchQueryFrom(userQuestion); q != "" {
			r := s.autoSearch(ctx, env, "auto_search_1", q)
			switch r.state {
			case "ok":
				pre = &r
				extra = append(extra, preSearchGuide(q, r.context))
			case "failed", "empty":
				extra = append(extra, preSearchFailedGuide)
			}
		}
	}
	if dp := s.designPrompt(ctx, chatID, projectID); dp != "" {
		extra = append(extra, dp)
	}
	if op := s.orgSystemPrompt(ctx, orgID); op != "" {
		extra = append(extra, op)
	}
	artifacts := in.Artifacts == nil || *in.Artifacts
	// 用户个性化（人格 + 表达偏好）：紧随身份段；临时对话也注入；Code 会话只保留风格、自定义文本与轻量基调
	var persona string
	var hasPersona bool
	if !access.Shared {
		persona, hasPersona = s.personalizationSection(ctx, uid, personaOv, cs != nil)
	}
	// 团队知识库：按本轮问题检索后放进系统提示
	var kbStep *step
	if access.Team {
		var kbText string
		if kbText, kbStep = s.kbContext(ctx, uid, orgID, chatID, projectID, assistantID, userQuestion); kbText != "" {
			extra = append(extra, kbText)
		}
	}
	// 身份段：按本次所用模型（用户所选，不看历史里别的模型）覆盖注入在最前面；Code、研究、子线程、后台任务同样适用。
	// 注入了人格时，人格是对话中的“自我”，底层模型信息降为事实资料
	systemFor := func() string {
		identity := s.identitySection(ctx, in.Model, mi.DisplayName, hasPersona)
		return s.systemPrompt(ctx, uid, projectID, assistantID, memoryOn, enabled, artifacts, identity, persona, extra)
	}
	if sp := systemFor(); sp != "" {
		history = append([]gateway.Message{{Role: "system", Content: sp}}, history...)
	}
	// 粗略裁剪过长的上下文：从最早的非系统消息开始丢（带 tool_calls 的 assistant 与其 tool 结果成组丢弃）
	history = trimHistory(history)

	// 进行中的生成：子线程列表据此显示 running；子线程本身置为 running
	s.tg.beginGen(chatID)
	defer s.tg.endGen(chatID)
	if kind == "thread" {
		_, _ = s.DB.Exec(ctx, `UPDATE chats SET thread_status='running', thread_note=NULL WHERE id=$1`, chatID)
	}

	ev, stopKA := startKeepAlive(begin()) // 工具执行、生图等待等没有输出的阶段也定时发心跳
	defer stopKA()
	env.emit = ev.send
	// line：本次生效的线路（id / label / source；自动时 id="auto"）。不含渠道与上游信息
	ev.send("message.start", map[string]any{"userMessageId": userMsgID, "assistantMessageId": asstID, "line": line.publicJSON()})
	if hybrid != nil {
		ev.send("model.routed", hybrid.routedEvent())
	}
	// 思考过程展示：在任何 delta.reasoning 之前告诉客户端这个模型会不会给出思考过程
	visibility, infoSent := mi.Visibility, false
	sendInfo := func() {
		infoSent = true
		ev.send("reasoning.info", reasoningInfoMap(visibility, reasoningUsed, effortID, autoPicked))
	}
	if thinkingModel {
		sendInfo()
	}
	// 视频还在处理：最多等 waitSeconds，期间推送 video.progress；有任务结束就重建本轮用户消息的上下文
	if len(videoJobs) > 0 {
		if wait := time.Duration(*s.videoCfg(ctx).WaitSeconds) * time.Second; s.awaitVideoJobs(ctx, ev.send, videoJobs, wait) {
			var raw []byte
			if s.DB.QueryRow(ctx, `SELECT content FROM messages WHERE id=$1`, userMsgID).Scan(&raw) == nil {
				var uc msgContent
				_ = json.Unmarshal(raw, &uc)
				fo := fileOpts
				fo.Latest = true
				for i := len(history) - 1; i >= 0; i-- {
					if history[i].Role == "user" {
						history[i].Content = s.withFilesOpt(ctx, uc, fo)
						break
					}
				}
			}
		}
	}

	started := time.Now()
	var text, reasoning strings.Builder
	var steps []step
	var roundTexts []string // 每个工具轮次里模型输出的文本（下标 = 轮次-1），回放历史用
	roundsEnd := 0          // text 中属于工具轮次的部分的结尾位置；其后是最后一轮的回答
	nsAfterTools := s.claudeNoStreamAfterTools(ctx)
	if kbStep != nil {
		steps = append(steps, *kbStep)
		ev.send("tool.call", map[string]any{"id": kbStep.ID, "name": kbStep.Name, "args": kbStep.Args, "auto": true})
		ev.send("tool.result", map[string]any{"id": kbStep.ID, "summary": kbStep.Summary, "error": kbStep.Error, "auto": true})
	}
	if pre != nil { // 预搜索记为一次服务端发起的 web_search：tool.call → tool.result → citation，与模型调用的格式相同
		steps = append(steps, pre.step)
		ev.send("tool.call", map[string]any{"id": pre.step.ID, "name": "web_search", "args": pre.step.Args, "auto": true})
		ev.send("tool.result", map[string]any{"id": pre.step.ID, "summary": pre.step.Summary, "error": "", "auto": true})
		ev.send("citation", map[string]any{"items": pre.cites})
	}
	inTok, outTok, usageSeen := 0, 0, false
	roundSeen, roundIn, roundOut := false, 0, 0 // 最后一轮：上游有没有给用量，没给时的粗估
	cachedTok, cacheWriteTok := 0, 0
	status, errMsg := "done", ""
	var upc upCollector
	msgs := history
	lastFinish := ""                // 最后一轮上游给的 finish_reason：length / max_tokens 表示回答因长度被截断
	heavyUsed := false              // 本次回复里已经实际调用过沙箱 / 本机 / 远程电脑工具
	recPurpose, recReason := "", "" // 记入用量的用途：任何一轮按 code 就记 code（原因取第一次升级的那轮）
	lastFlush := time.Now()
	flushLive := func(force bool) {
		if !p.Background && kind != "thread" {
			return
		}
		if !force && time.Since(lastFlush) < 1200*time.Millisecond {
			return
		}
		lastFlush = time.Now()
		live := map[string]any{"text": text.String(), "reasoning": reasoning.String(), "steps": steps, "citations": env.citations}
		if hybrid != nil {
			live["routed"] = hybrid.routedEvent()
		}
		snap, _ := json.Marshal(live)
		_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE messages SET content=$2 WHERE id=$1`, asstID, snap)
	}

	// 混合模式换模型：选中的模型在输出任何内容前就失败时，换下一个备选。失败的尝试不计费（只按最后回答的模型结算）
	var backups []*hybridPick
	if hybrid != nil {
		backups = hybrid.Next
	}
	switchModel := func() bool {
		for len(backups) > 0 {
			next := *backups[0]
			backups = backups[1:]
			m := next.Model
			// 历史里带图片时，不换到不能看图的模型
			if !modelVision(m) && slices.ContainsFunc(msgs, func(x gateway.Message) bool { _, plain := x.Content.(string); return x.Content != nil && !plain }) {
				continue
			}
			nl, lf := s.chooseLine(ctx, lineReq{Slug: m.Slug, UserID: uid, OrgID: orgID, Admin: isPlatformAdmin(c), UsePref: !p.Background && kind != "thread"})
			if lf != nil {
				continue
			}
			nc := nl.Cands
			if nl.ID == "" {
				var err error
				if nc, err = s.resolveRoutes(ctx, m.Slug, uid, orgID); err != nil || len(nc) == 0 {
					continue
				}
			}
			// 模型临时调整（禁用 / 折扣）按换上的模型和它的档位重新匹配
			nrc, effort, auto := m.reasoning(), "", false
			if cfg := s.autoEffortConfig(ctx); cfg.Enabled && nrc.Type != "none" {
				tier := autoTier(in.Text, len(in.FileIDs) > 0, in.Research, len(in.Tools) > 0 || len(in.MCPIDs) > 0)
				if id := pickAutoLevel(nrc.Levels, tier, cfg.Sensitivity); id != "" {
					effort, auto = id, true
				}
			}
			adj := s.matchModelAdjustment(ctx, uid, planID, m.Slug, effort, false)
			if adj != nil && adj.AccessMode == "deny" {
				continue
			}
			next.Reason += "，原模型不可用已切换"
			next.Next = nil
			hybrid, line, cands = &next, nl, nc
			in.Model, mi, price, caps = m.Slug, m, m.Price, m.Caps
			env.vision = modelVision(m)
			activeAdj, rc, effortID, autoPicked = adj, nrc, effort, auto
			rparam, reasoningUsed = nil, false
			if effort != "" {
				rparam, reasoningUsed = rc.param(effort)
			}
			thinkingModel = rc.Type != "none" || slices.Contains(caps, "reasoning") || mi.Visibility != "none"
			visibility = mi.Visibility
			if len(msgs) > 0 && msgs[0].Role == "system" {
				if sp := systemFor(); sp != "" {
					msgs[0].Content = sp
				}
			}
			status, errMsg = "done", ""
			inTok, outTok, cachedTok, cacheWriteTok, usageSeen = 0, 0, 0, 0, false
			upc = upCollector{}
			recPurpose, recReason = "", ""
			saved, _ := json.Marshal(map[string]any{"text": "", "routed": hybrid.routedEvent()})
			_, _ = s.DB.Exec(context.WithoutCancel(ctx), `UPDATE messages SET model_slug=$2, content=$3 WHERE id=$1`, asstID, in.Model, saved)
			ev.send("model.routed", hybrid.routedEvent())
			if infoSent || thinkingModel {
				sendInfo()
			}
			return true
		}
		return false
	}

loop:
	for iter := 0; iter < maxIter; iter++ {
		cur, withTools := msgs, iter < maxIter-1 // 最后一轮不给工具，强制收尾
		estIn := estimateTokens(cur)
		var lastChanName, lastBaseURL string
		mk := func(rc routeCand, apiKey string) gateway.Request {
			lastChanName, lastBaseURL = rc.ChannelName, rc.BaseURL
			req := gateway.Request{BaseURL: rc.BaseURL, APIKey: apiKey, Model: rc.Upstream, Messages: cur, Reasoning: rparam,
				Temperature: mi.clampTemp(in.Temperature), TopP: mi.clampTopP(in.TopP), NoStream: !mi.Streaming}
			// Claude 路线（经 New API 转 Bedrock）的流式转换会让工具结果后的回复夹带“结果为空”之类的内心独白：
			// 工具循环里上一条消息是 tool 结果时改用非流式，网关再拆成与流式相同的事件，上层与客户端协议不变
			if nsAfterTools && afterToolResult(cur) && isClaudeUpstream(rc.Upstream) {
				req.NoStream = true
			}
			// 输出上限：没指定时按模型 maxOutput（或厂商默认）给足，避免上游缺省的 4096 / 8192 截断长回答与长思考（见 chat_limits.go）
			applyMaxTokens(&req, mi, in.MaxTokens, rparam, estIn)
			if withTools {
				req.Tools = defs
			}
			return req
		}
		// 按用途选路由：每轮重新判定，长程工具循环 / 长上下文可以从日常渠道升级到长程渠道（上游都是 OpenAI 兼容，tool_call 回放格式不变）。
		// 选中了线路时只在线路内按优先级 / 权重 / 熔断选，用途不参与
		routes := cands
		pin := purposeInput{CodeSession: mode == "code", AgentTask: kind == "thread" || p.Background,
			LocalToolsUsed: heavyUsed, HasTools: withTools && len(defs) > 0,
			ToolRoundsDone: iter, EstInputTokens: estIn, UserText: imgUserText}
		var pu, preason string
		if line.ID == "" {
			var pk purposePick
			routes, pk, preason = s.routesForPurpose(ctx, cands, in.Model, pin)
			pu = pk.Purpose
		} else { // 选了线路：用途不参与选路，仍记录判定结果
			pu, preason = s.purposeOf(ctx, pin)
			preason = "line:" + preason
		}
		if recPurpose == "" || (pu == purposeCode && recPurpose != purposeCode) {
			recPurpose, recReason = pu, preason
		}
		events := make(chan gateway.Event, 16)
		go s.streamRouted(ctx, routes, mk, events)

		var iterText strings.Builder
		var calls []gateway.ToolCall
		var iterState json.RawMessage // 厂商的思考块 / reasoning_details，工具循环里原样回传
		finish := ""
		roundSeen, roundIn, roundOut = false, 0, 0
		for _, m := range cur {
			roundIn += contentChars(m) / 4
		}
		ka := time.NewTicker(sseKeepAliveEvery)
		for done := false; !done; {
			var e gateway.Event
			select {
			case ee, ok := <-events:
				if !ok {
					done = true
					continue
				}
				e = ee
			case <-ka.C: // 非流式调用期间没有任何输出：发心跳，避免代理 / 负载均衡断开连接
				if k, ok := ev.(interface{ keepAlive() }); ok {
					k.keepAlive()
				}
				continue
			}
			upc.add(e)
			if e.Err != nil && errors.Is(ctx.Err(), context.Canceled) {
				continue // 用户点了停止：请求是我们自己取消的，不是模型服务出错
			}
			if e.Err != nil {
				s.logAdminUpstreamError(c.OrgID, c.UserID, "chat.upstream_error", "chat", chatID, mi.Slug, lastChanName, lastBaseURL, e.Err)
				status, errMsg = "error", friendlyUpstreamError(e.Err, mi.Slug, lastChanName)
			}
			if e.Usage != nil {
				usageSeen, roundSeen = true, true
				inTok += e.Usage.Input
				outTok += e.Usage.Output
				cachedTok += e.Usage.CachedInput
				cacheWriteTok += e.Usage.CacheWrite
			}
			if e.Reasoning != "" {
				if e.ReasoningSummary && visibility != "summary" { // 上游给的是摘要
					visibility, reasoningUsed = "summary", true
					sendInfo()
				} else if !infoSent || !reasoningUsed {
					reasoningUsed = true
					sendInfo()
				}
				reasoning.WriteString(e.Reasoning)
				ev.send("delta.reasoning", map[string]string{"text": e.Reasoning})
				flushLive(false)
			}
			if e.Text != "" {
				iterText.WriteString(e.Text)
				roundOut += len([]rune(e.Text))
				text.WriteString(e.Text)
				ev.send("delta.text", map[string]string{"text": e.Text})
				flushLive(false)
			}
			if len(e.State) > 0 {
				iterState = e.State
			}
			if len(e.ToolCalls) > 0 {
				calls = e.ToolCalls
			}
			if e.FinishReason != "" {
				finish = e.FinishReason
			}
		}
		ka.Stop()
		lastFinish = finish
		if status == "error" && iter == 0 && ctx.Err() == nil && text.Len() == 0 && reasoning.Len() == 0 && len(calls) == 0 && switchModel() {
			iter-- // 换了模型，重做第一轮
			continue
		}
		if status == "error" || ctx.Err() != nil || len(calls) == 0 {
			break loop
		}

		calls = normalizeToolCalls(calls, iter)
		msgs = append(msgs, gateway.Message{Role: "assistant", Content: iterText.String(), ToolCalls: calls, State: iterState})
		roundTexts = append(roundTexts, iterText.String())
		env.endTurn = false
		// 并行本机 Pi 编码子线程：当本轮所有工具调用都是 local__pi_code（2 个及以上）时并发派发（最多 maxParallelThreads 并发），极大缩短多模块编码耗时
		allParallelPi := len(calls) > 1
		if allParallelPi {
			tPi, okPi := registry["local__pi_code"]
			if !okPi || tPi.confirm {
				allParallelPi = false
			} else {
				for _, c := range calls {
					if c.Function.Name != "local__pi_code" {
						allParallelPi = false
						break
					}
				}
			}
		}
		if allParallelPi {
			type parRes struct {
				st     step
				result string
			}
			results := make([]parRes, len(calls))
			tPi := registry["local__pi_code"]
			heavyUsed = true
			sem := make(chan struct{}, maxParallelThreads)
			var wg sync.WaitGroup
			for i, c := range calls {
				st := step{ID: c.ID, Name: c.Function.Name, Args: json.RawMessage(c.Function.Arguments), Round: iter + 1, Arguments: c.Function.Arguments}
				badArgs := !json.Valid(st.Args)
				if badArgs {
					st.Args = json.RawMessage(`{}`)
				}
				ev.send("tool.call", map[string]any{"id": st.ID, "name": st.Name, "args": st.Args})
				results[i].st = st
				if badArgs {
					results[i].st.Error = "工具参数不是合法的 JSON，请重新调用并给出完整参数"
					results[i].result = "错误：" + results[i].st.Error
					continue
				}
				wg.Add(1)
				go func(idx int, rawArgs json.RawMessage) {
					defer wg.Done()
					sem <- struct{}{}
					defer func() { <-sem }()
					out, err := tPi.run(ctx, env, rawArgs)
					if err != nil {
						results[idx].st.Error = safeErrText(err)
						results[idx].result = "错误：" + results[idx].st.Error
					} else {
						results[idx].result = out
					}
				}(i, st.Args)
			}
			wg.Wait()
			for i, c := range calls {
				st := results[i].st
				result := results[i].result
				st.Summary = trunc(firstLine(result), 80)
				st.Output = clipHeadTail(toolContentFor(result), historyToolOutputMax)
				steps = append(steps, st)
				ev.send("tool.result", map[string]any{"id": st.ID, "summary": st.Summary, "error": st.Error, "output": toolContentFor(result)})
				flushLive(true)
				msgs = append(msgs, gateway.Message{Role: "tool", ToolCallID: c.ID, Content: toolContentFor(result)})
			}
		} else {
			for _, c := range calls {
				st := step{ID: c.ID, Name: c.Function.Name, Args: json.RawMessage(c.Function.Arguments), Round: iter + 1, Arguments: c.Function.Arguments}
				badArgs := !json.Valid(st.Args)
				if badArgs {
					st.Args = json.RawMessage(`{}`)
				}
				ev.send("tool.call", map[string]any{"id": st.ID, "name": st.Name, "args": st.Args})
				before := len(env.citations)
				env.fetchMeta, env.linkMeta = nil, nil
				result := ""
				tool, known := registry[c.Function.Name]
				if known && heavyTools[c.Function.Name] {
					heavyUsed = true
				}
				if known {
					t := tool
					var res string
					var err error
					if badArgs { // 参数不是合法 JSON（流式分片错位等）：明确告诉模型，不拿空参数去执行
						err = errors.New("工具参数不是合法的 JSON，请重新调用并给出完整参数")
					} else if t.confirm && !s.awaitApproval(ctx, env, ev, c.ID, c.Function.Name, t.label, st.Args) {
						err = errors.New("用户拒绝了这次调用")
						if ctx.Err() != nil {
							err = errors.New("已停止，没有执行")
						}
					} else {
						res, err = t.run(ctx, env, st.Args)
					}
					if err != nil {
						st.Error = safeErrText(err)
						result = "错误：" + modelErrText(err)
					} else {
						result = res
					}
				} else {
					st.Error = "未知工具"
					result = "错误：未知工具 " + c.Function.Name
				}
				st.Summary = trunc(firstLine(result), 80)
				if st.Error != "" {
					st.Summary = trunc(firstLine("错误："+st.Error), 80)
				}
				if c.Function.Name == "web_search" && st.Error == "" && !env.searchDenied {
					st.Summary = fmt.Sprintf("找到 %d 条结果", len(env.citations)-before)
				}
				// output：完整的工具输出（超长时头尾截断），与发给模型的 tool 消息内容一致；新增字段，旧客户端忽略即可
				res := map[string]any{"id": st.ID, "summary": st.Summary, "error": st.Error, "output": toolContentFor(result)}
				if c.Function.Name == "web_fetch" && env.fetchMeta != nil { // 来源与标题：新增可选字段，旧客户端忽略即可
					st.SourceURL, st.Title = env.fetchMeta.SourceURL, env.fetchMeta.Title
					res["sourceUrl"] = st.SourceURL
					if st.Title != "" {
						res["title"] = st.Title
					}
					if st.Error == "" {
						st.Summary = fmt.Sprintf("[%d] %s", env.fetchMeta.N, trunc(st.Title, 60))
						res["summary"] = st.Summary
					}
				}
				if c.Function.Name == "media_link" && env.linkMeta != nil { // 链接卡片：新增可选字段，旧客户端忽略即可
					st.SourceURL, st.Title = env.linkMeta.SourceURL, env.linkMeta.Title
					res["sourceUrl"] = st.SourceURL
					if st.Title != "" {
						res["title"] = st.Title
					}
					if env.linkMeta.Card != nil {
						st.Link = env.linkMeta.Card
						res["link"] = st.Link
						res["videoId"] = env.linkMeta.VideoID
						if st.Error == "" {
							st.Summary = trunc(cmpOr(st.Title, st.SourceURL), 80)
							res["summary"] = st.Summary
						}
					}
				}
				st.Output = clipHeadTail(toolContentFor(result), historyToolOutputMax)
				if known && tool.remote != "" { // 远程电脑上的结果：落库只存截断版（回放也用它）；用户关闭保存时只存摘要
					st.Remote = true
					if remoteSave {
						st.Output = clipRemote(toolContentFor(result), tool.remote)
					} else {
						st.Output = ""
						st.Summary = fmt.Sprintf("远程 · 返回 %d 字（按设置未保存内容）", len([]rune(result)))
						if st.Error != "" {
							st.Summary = "远程 · 失败"
						}
					}
				}
				steps = append(steps, st)
				ev.send("tool.result", res)
				flushLive(true)
				if len(env.citations) > before {
					ev.send("citation", map[string]any{"items": env.citations[before:]})
				}
				msgs = append(msgs, gateway.Message{Role: "tool", ToolCallID: c.ID, Content: toolContentFor(result)})
				// sandbox_export_file as=artifact：把产物块追加进正文（客户端按 <artifact> 渲染，产物列表也能汇总到）
				if add := env.takeInjected(); add != "" {
					if text.Len() > 0 {
						add = "\n\n" + add
					}
					text.WriteString(add)
					ev.send("delta.text", map[string]string{"text": add})
				}
			}
		}
		// video_inspect 取到的画面：tool 结果只能是文字，图片放在紧随其后的一条 user 消息里（只发给上游，不落库）
		if im := env.takeInspectImages(); im != nil {
			msgs = append(msgs, *im)
		}
		if env.endTurn { // request_decision：等用户回复，本轮到此结束
			roundsEnd = text.Len()
			if strings.TrimSpace(text.String()) == "" && env.endText != "" {
				text.WriteString(env.endText)
				ev.send("delta.text", map[string]string{"text": env.endText})
			}
			break loop
		}
		if text.Len() > 0 {
			text.WriteString("\n\n")
			ev.send("delta.text", map[string]string{"text": "\n\n"})
		}
		roundsEnd = text.Len()
	}
	if ctx.Err() != nil && status == "done" {
		status = "stopped" // 客户端断开或点了停止
	}
	// 声称查过却没查：回答已流式发出无法撤回，所以在末尾追加服务端补搜的来源；补搜失败则注明未能联网核实
	if _, ok := registry["web_search"]; ok && status == "done" && !in.Research && searchMode != searchOff && userQuestion != "" &&
		!slices.ContainsFunc(steps, func(st step) bool { return st.Name == "web_search" }) && claimsWebSearch(text.String()) {
		r := s.autoSearch(ctx, env, "auto_search_2", searchQueryFrom(userQuestion))
		if r.state == "ok" {
			steps = append(steps, r.step)
			ev.send("tool.call", map[string]any{"id": r.step.ID, "name": "web_search", "args": r.step.Args, "auto": true})
			ev.send("tool.result", map[string]any{"id": r.step.ID, "summary": r.step.Summary, "error": "", "auto": true})
			ev.send("citation", map[string]any{"items": r.cites})
			add := supplementText(r.cites)
			text.WriteString(add)
			ev.send("delta.text", map[string]string{"text": add})
		} else {
			add := "\n\n" + unverifiedNote
			text.WriteString(add)
			ev.send("delta.text", map[string]string{"text": add})
		}
	}

	// 收尾：即使客户端已断开也要保存
	bg := context.WithoutCancel(ctx)
	if !usageSeen { // 上游没给 usage 时按字符数粗估（约 4 字符 1 token）
		outTok = len([]rune(text.String())) / 4
		for _, m := range history {
			inTok += contentChars(m) / 4
		}
	} else if !roundSeen && roundOut > 0 { // 前面几轮有用量，最后一轮说到一半被停止或断开：这一轮也要计入
		inTok += roundIn
		outTok += (roundOut + 3) / 4
	}
	final := strings.TrimSpace(text.String())
	body := map[string]any{"text": final, "reasoning": reasoning.String(), "error": errMsg, "steps": steps, "citations": env.citations}
	if len(roundTexts) > 0 { // 完整回放：各工具轮次的文本与最后一轮的回答（见 replayAssistant）
		body["rounds"] = roundTexts
		body["finalText"] = strings.TrimSpace(text.String()[min(roundsEnd, text.Len()):])
	}
	if len(env.media) > 0 {
		body["media"] = env.media
	}
	if len(env.files) > 0 { // sandbox_export_file 交付的文件：刷新后客户端据此渲染文件卡片
		body["files"] = env.files
	}
	// 回答因长度被截断（finish_reason=length / max_tokens）：标记出来，客户端提示并提供“继续生成”
	truncated := status == "done" && isTruncatedFinish(lastFinish)
	if truncated {
		body["truncated"] = true
	}
	// 开了思考但上游一个字也没返回，且这个模型本来就不展示思考过程：告诉客户端是“没返回”还是“加密”
	hidden := ""
	if reasoningUsed && reasoning.Len() == 0 && status != "error" {
		switch visibility {
		case "encrypted":
			hidden = "encrypted"
		case "none":
			hidden = "not_returned"
		}
	}
	if hidden != "" {
		ev.send("reasoning.hidden", map[string]string{"reason": hidden})
	}
	if infoSent {
		info := reasoningInfoMap(visibility, reasoningUsed, effortID, autoPicked)
		if hidden != "" {
			info["hidden"] = hidden
		}
		body["reasoningInfo"] = info
	}
	if hybrid != nil {
		body["routed"] = hybrid.routedEvent()
	}
	content, _ := json.Marshal(body)
	_, _ = s.DB.Exec(bg, `UPDATE messages SET content=$2, status=$3, input_tokens=$4, output_tokens=$5 WHERE id=$1`, asstID, content, status, inTok, outTok)
	usage := usageCounts{In: inTok, Out: outTok, Cached: cachedTok, CacheWrite: cacheWriteTok}
	listCostM := costMicro(usage, price)
	costM := listCostM
	savedM := int64(0)
	if activeAdj != nil && activeAdj.DiscountRate != nil {
		costM = int64(math.Round(float64(listCostM) * (*activeAdj.DiscountRate)))
		if costM < 0 {
			costM = 0
		}
		savedM = max(0, listCostM-costM)
	}
	ref := upc.ref()
	ref.RouteGroupID = line.ID
	ref.Purpose, ref.PurposeReason = recPurpose, recReason
	if ref.PurposeReason == "" {
		ref.PurposeReason = "disabled"
	}
	ref.Scene = chatScene(mode, kind, p.Background, in.Research)
	for _, st := range steps { // 工具调用成功率：只计模型发起的（服务端预搜索 / 补搜不算）
		if !st.Auto {
			ref.ToolCalls++
			if st.Error != "" {
				ref.ToolErrors++
			}
		}
	}
	if outTok > 0 || usageSeen {
		s.settleUp(bg, orgID, uid, chatID, in.Model, usage, costM, time.Since(started), status, ref)
		if activeAdj != nil {
			s.recordModelAdjustmentUse(bg, activeAdj.ID, uid, savedM)
		}
	}
	newTitle, titlePending := title, false
	if title == "" && (in.Text != "" || final != "") {
		newTitle = truncate(in.Text, 40)
		// 配置了“标题生成”默认模型时，用它起一个更短更准的标题（失败或超时就保留截取）
		if status == "done" && !temporary && kind != "thread" {
			var t string
			if t, titlePending = s.titleFor(bg, uid, orgID, chatID, in.Model, in.Text, final, newTitle); t != "" {
				newTitle = t
			}
		}
	}
	s.finishTurn(bg, chatID, newTitle)

	if kind == "thread" {
		s.finishThread(bg, chatID, status, errMsg, final, env.waiting)
	}
	if status == "error" {
		ev.send("error", map[string]string{"message": errMsg})
	}
	cfg := s.billingCfg(bg)
	usageEv := map[string]any{"inputTokens": inTok, "outputTokens": outTok, "cachedInputTokens": cachedTok, "cacheWriteTokens": cacheWriteTok,
		"credits": cfg.credits(costM), "balance": s.balance(bg, uid), "costAmount": amtOf(costM), "balanceAmount": amtOf(s.balanceMicro(bg, uid)), "currency": cfg.Currency,
		"line": line.publicJSON()}
	if activeAdj != nil && activeAdj.DiscountRate != nil {
		usageEv["promo"] = map[string]any{"name": activeAdj.Name, "badge": activeAdj.effectiveBadge(), "discountRate": *activeAdj.DiscountRate, "savedAmount": amtOf(savedM)}
	}
	if isPlatformAdmin(c) && ref.ChannelID != "" { // 只有平台管理员能看到实际渠道名（不含上游模型名）
		for _, cd := range cands {
			if cd.ChannelID == ref.ChannelID {
				usageEv["channel"] = cd.ChannelName
				break
			}
		}
	}
	ev.send("usage", usageEv)
	end := map[string]any{"status": status, "title": newTitle}
	if truncated {
		end["truncated"] = true
	}
	if titlePending { // 标题还在生成：客户端稍后再取一次
		end["titlePending"] = true
	}
	ev.send("message.end", end)
	return &genResult{Status: status, Err: errMsg}, nil
}
