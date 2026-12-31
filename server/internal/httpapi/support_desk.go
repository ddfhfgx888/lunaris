package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 独立客服专管工作台接口（/api/v1/support-desk/*）：
//   - 使用独立的 support_agents 表与 SupportClaims JWT（与普通用户账号完全隔离）
//   - 所有读取与修改用户的动作均严格按管理员下发的 permissions 细粒度鉴权，并写入 support_audit_logs 与工单时间线

type supportAgentCtxKey struct{}

type supportAgentInfo struct {
	ID               string
	Username         string
	DisplayName      string
	AvatarURL        string
	PendingAvatarURL string
	PendingAvatarAt  *time.Time
	Status           string
	Online           bool
	MaxConcurrent    int
	Permissions      []string
	TokenVersion     int
	Note             string
	LastLoginAt      *time.Time
	LastSeenAt       *time.Time
	CreatedAt        time.Time
}

func (a *supportAgentInfo) has(perm string) bool {
	return slices.Contains(a.Permissions, perm)
}

func (a *supportAgentInfo) json() map[string]any {
	perms := a.Permissions
	if perms == nil {
		perms = []string{}
	}
	return map[string]any{
		"id":               a.ID,
		"username":         a.Username,
		"displayName":      a.DisplayName,
		"avatarUrl":        a.AvatarURL,
		"pendingAvatarUrl": a.PendingAvatarURL,
		"pendingAvatarAt":  a.PendingAvatarAt,
		"status":           a.Status,
		"online":           a.Online,
		"maxConcurrent":    a.MaxConcurrent,
		"permissions":      perms,
		"note":             a.Note,
		"lastLoginAt":      a.LastLoginAt,
		"lastSeenAt":       a.LastSeenAt,
		"createdAt":        a.CreatedAt,
	}
}

func agentOf(r *http.Request) *supportAgentInfo {
	a, _ := r.Context().Value(supportAgentCtxKey{}).(*supportAgentInfo)
	return a
}

// requireSupportAuth 校验独立客服 JWT，并核对数据库中的账号状态与 token_version（停用或重置密码立刻踢下线）。
func (s *Server) requireSupportAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(hdr, "Bearer ") {
			writeErr(w, http.StatusUnauthorized, "support.unauthorized", "请先登录客服工作台")
			return
		}
		claims, err := s.Signer.ParseSupport(strings.TrimSpace(strings.TrimPrefix(hdr, "Bearer ")))
		if err != nil {
			writeErr(w, http.StatusUnauthorized, "support.unauthorized", "客服登录状态无效或已过期")
			return
		}
		a := &supportAgentInfo{}
		err = s.DB.QueryRow(r.Context(), `
			SELECT id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at,
			       status, online, max_concurrent, permissions, token_version, note, last_login_at, last_seen_at, created_at
			FROM support_agents WHERE id=$1::uuid`, claims.AgentID).Scan(
			&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt,
			&a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.TokenVersion, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt)
		if err != nil || a.Status != "active" || a.TokenVersion != claims.TokenVersion {
			writeErr(w, http.StatusUnauthorized, "support.unauthorized", "客服账号已停用或密码已变更，请重新登录")
			return
		}
		_, _ = s.DB.Exec(r.Context(), `UPDATE support_agents SET last_seen_at=now() WHERE id=$1::uuid AND (last_seen_at IS NULL OR last_seen_at < now() - interval '30 seconds')`, a.ID)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), supportAgentCtxKey{}, a)))
	})
}

func requireSupportPerm(perm string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			a := agentOf(r)
			if a == nil || !a.has(perm) {
				writeErr(w, http.StatusForbidden, "support.forbidden", "当前客服账号缺少权限："+perm)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func (s *Server) logSupportAudit(ctx context.Context, agent *supportAgentInfo, ticketID, targetUserID, action, reason string, detail any) {
	b, _ := json.Marshal(detail)
	if len(b) == 0 || string(b) == "null" {
		b = []byte("{}")
	}
	var tid, uid any
	if uuidRe.MatchString(ticketID) {
		tid = ticketID
	}
	if uuidRe.MatchString(targetUserID) {
		uid = targetUserID
	}
	_, _ = s.DB.Exec(ctx, `
		INSERT INTO support_audit_logs (agent_id, agent_name, ticket_id, target_user_id, action, reason, detail)
		VALUES ($1::uuid, $2, $3::uuid, $4::uuid, $5, $6, $7::jsonb)`,
		agent.ID, agent.DisplayName, tid, uid, action, reason, b)
}

// ---------- 客服独立登录与个人状态 ----------

func (s *Server) supportDeskLogin(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if ok, _ := s.limiter.allow("support_login:"+clientIP(r), 20); !ok {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "尝试次数过多，请稍后再试")
		return
	}
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !decode(w, r, &in) {
		return
	}
	uname := strings.ToLower(strings.TrimSpace(in.Username))
	if uname == "" || in.Password == "" {
		writeErr(w, http.StatusBadRequest, "support.invalid_login", "请输入客服账号与密码")
		return
	}
	a := &supportAgentInfo{}
	var hash string
	err := s.DB.QueryRow(ctx, `
		SELECT id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at,
		       password_hash, status, online, max_concurrent, permissions, token_version, note, last_login_at, last_seen_at, created_at
		FROM support_agents WHERE lower(username)=$1`, uname).Scan(
		&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt,
		&hash, &a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.TokenVersion, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt)
	if err != nil || !auth.VerifyPassword(in.Password, hash) {
		writeErr(w, http.StatusUnauthorized, "support.invalid_credentials", "客服账号或密码不正确")
		return
	}
	if a.Status != "active" {
		writeErr(w, http.StatusForbidden, "support.disabled", "该客服账号已被停用，请联系平台管理员")
		return
	}
	tok, err := s.Signer.SignSupport(auth.SupportClaims{
		AgentID:      a.ID,
		Username:     a.Username,
		TokenVersion: a.TokenVersion,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "签发登录令牌失败")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_agents SET online=true, last_login_at=now(), last_seen_at=now() WHERE id=$1::uuid`, a.ID)
	a.Online = true
	cfg := s.supportCfg(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": tok,
		"agent":       a.json(),
		"catalog":     supportPermissionCatalog,
		"caps": map[string]any{
			"maxCreditAdjust":       cfg.AgentMaxCreditAdjust,
			"maxPlanDays":           cfg.AgentMaxPlanDays,
			"avatarRequireApproval": cfg.AvatarRequireApproval,
		},
	})
}

func (s *Server) supportDeskMe(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.supportCfg(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"agent":   agentOf(r).json(),
		"brand":   s.brandConfig(ctx),
		"catalog": supportPermissionCatalog,
		"caps": map[string]any{
			"maxCreditAdjust":       cfg.AgentMaxCreditAdjust,
			"maxPlanDays":           cfg.AgentMaxPlanDays,
			"avatarRequireApproval": cfg.AvatarRequireApproval,
		},
	})
}

func (s *Server) supportDeskSetStatus(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Online bool `json:"online"`
	}
	if !decode(w, r, &in) {
		return
	}
	a := agentOf(r)
	_, _ = s.DB.Exec(r.Context(), `UPDATE support_agents SET online=$2, last_seen_at=now() WHERE id=$1::uuid`, a.ID, in.Online)
	writeJSON(w, http.StatusOK, map[string]any{"online": in.Online})
}

func (s *Server) supportDeskChangePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if !decode(w, r, &in) {
		return
	}
	if len(in.NewPassword) < 8 || len(in.NewPassword) > 128 {
		writeErr(w, http.StatusBadRequest, "password.invalid", "新密码长度需在 8-128 位之间")
		return
	}
	a := agentOf(r)
	var curHash string
	if s.DB.QueryRow(r.Context(), `SELECT password_hash FROM support_agents WHERE id=$1::uuid`, a.ID).Scan(&curHash) != nil || !auth.VerifyPassword(in.CurrentPassword, curHash) {
		writeErr(w, http.StatusBadRequest, "password.mismatch", "当前密码不正确")
		return
	}
	newHash, err := auth.HashPassword(in.NewPassword)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加密密码失败")
		return
	}
	var tv int
	if err := s.DB.QueryRow(r.Context(), `UPDATE support_agents SET password_hash=$2, token_version=token_version+1, updated_at=now() WHERE id=$1::uuid RETURNING token_version`, a.ID, newHash).Scan(&tv); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "更新密码失败")
		return
	}
	tok, _ := s.Signer.SignSupport(auth.SupportClaims{AgentID: a.ID, Username: a.Username, TokenVersion: tv})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "accessToken": tok})
}

func (s *Server) supportDeskListAgents(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT id::text, username, display_name, COALESCE(avatar_url,''), online FROM support_agents WHERE status='active' ORDER BY online DESC, display_name ASC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加载坐席列表失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, u, dn, av string
		var on bool
		if rows.Scan(&id, &u, &dn, &av, &on) == nil {
			out = append(out, map[string]any{"id": id, "username": u, "displayName": dn, "avatarUrl": av, "online": on})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

// ---------- 工单队列、回复与调度 ----------

func (s *Server) supportDeskListTickets(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	qs := r.URL.Query()
	scope := qs.Get("scope")
	if scope == "" {
		scope = "waiting"
	}
	where := []string{"TRUE"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	viewAll := a.has("ticket:view_all")
	switch scope {
	case "waiting":
		where = append(where, "t.status='waiting_human'")
	case "mine":
		add("t.assigned_agent_id=$?::uuid AND t.status IN ('open','waiting_human')", a.ID)
	case "ai":
		where = append(where, "t.handler_mode='ai' AND t.status='open'")
		if !viewAll {
			where = append(where, "t.assigned_agent_id IS NULL")
		}
	case "resolved":
		where = append(where, "t.status IN ('resolved','closed')")
		if !viewAll {
			add("t.assigned_agent_id=$?::uuid", a.ID)
		}
	default: // all
		if !viewAll {
			add("(t.assigned_agent_id=$?::uuid OR t.status='waiting_human' OR t.assigned_agent_id IS NULL)", a.ID)
		}
	}
	if q := strings.TrimSpace(qs.Get("q")); q != "" {
		add("(COALESCE(u.email,'') ILIKE '%' || $? || '%' OR t.guest_email ILIKE '%' || $? || '%' OR t.subject ILIKE '%' || $? || '%' OR t.ticket_no::text = $?)", q)
	}
	if queue := strings.TrimSpace(qs.Get("queue")); queue != "" && queue != "all" {
		add("t.queue=$?", validSupportQueue(queue))
	}
	rows, err := s.DB.Query(ctx, `SELECT `+supportTicketSelect+` WHERE `+strings.Join(where, " AND ")+` ORDER BY t.last_message_at DESC LIMIT 100`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加载工单失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if t, err := scanSupportTicket(rows.Scan); err == nil {
			out = append(out, t.json(true))
		}
	}
	// 各队列计数
	var cWaiting, cMine, cAI, cResolved int
	_ = s.DB.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status='waiting_human'),
			count(*) FILTER (WHERE assigned_agent_id=$1::uuid AND status IN ('open','waiting_human')),
			count(*) FILTER (WHERE handler_mode='ai' AND status='open'),
			count(*) FILTER (WHERE status IN ('resolved','closed'))
		FROM support_tickets`, a.ID).Scan(&cWaiting, &cMine, &cAI, &cResolved)

	writeJSON(w, http.StatusOK, map[string]any{
		"data": out,
		"counts": map[string]int{
			"waiting":  cWaiting,
			"mine":     cMine,
			"ai":       cAI,
			"resolved": cResolved,
		},
	})
}

func (s *Server) supportDeskCanAccessTicket(a *supportAgentInfo, t *supportTicketRow) bool {
	if a.has("ticket:view_all") {
		return true
	}
	return t.AssignedAgentID == "" || t.AssignedAgentID == a.ID || t.Status == "waiting_human"
}

func (s *Server) supportDeskGetTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "工单 ID 无效")
		return
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.not_found", "工单不存在")
		return
	}
	if !s.supportDeskCanAccessTicket(agentOf(r), t) {
		writeErr(w, http.StatusForbidden, "support.forbidden", "无权查看其他坐席的工单（需 ticket:view_all 权限）")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_agent=0 WHERE id=$1::uuid`, id)
	t.UnreadForAgent = 0
	msgs, _ := s.loadSupportMessages(ctx, id, true)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t.json(true), "messages": msgs})
}

func (s *Server) supportDeskClaimTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "工单 ID 无效")
		return
	}
	tag, err := s.DB.Exec(ctx, `
		UPDATE support_tickets
		SET assigned_agent_id=$2::uuid, handler_mode='human', status='open', automation_status='human_handling', unread_for_agent=0, updated_at=now()
		WHERE id=$1::uuid AND (assigned_agent_id IS NULL OR assigned_agent_id=$2::uuid OR $3)`,
		id, a.ID, a.has("ticket:view_all"))
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusConflict, "support.claim_conflict", "工单不存在或已由其他坐席接管")
		return
	}
	_, _ = s.insertSupportMessage(ctx, id, "system", a.ID, "系统", fmt.Sprintf("人工客服「%s」已接入本次对话。", a.DisplayName), false, nil)
	s.logSupportAudit(ctx, a, id, "", "ticket.claim", "认领并接入会话", nil)
	t, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	msgs, _ := s.loadSupportMessages(ctx, id, true)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t.json(true), "messages": msgs})
}

func (s *Server) supportDeskReplyTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "工单 ID 无效")
		return
	}
	var in struct {
		Content      string `json:"content"`
		InternalNote bool   `json:"internalNote"`
	}
	if !decode(w, r, &in) {
		return
	}
	content := strings.TrimSpace(in.Content)
	if content == "" || len([]rune(content)) > 6000 {
		writeErr(w, http.StatusBadRequest, "support.invalid_message", "请输入回复内容")
		return
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.not_found", "工单不存在")
		return
	}
	if !s.supportDeskCanAccessTicket(a, t) {
		writeErr(w, http.StatusForbidden, "support.forbidden", "无权操作其他坐席的工单（需 ticket:view_all 权限）")
		return
	}
	if !s.supportDeskCanAccessTicket(a, t) {
		writeErr(w, http.StatusForbidden, "support.forbidden", "无权操作该工单")
		return
	}
	// 发送公开回复时自动切为人工模式并绑定当前坐席
	if !in.InternalNote {
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET handler_mode='human',
			    automation_status='human_handling',
			    status=CASE WHEN status='waiting_human' THEN 'open' ELSE status END,
			    assigned_agent_id=COALESCE(assigned_agent_id, $2::uuid),
			    unread_for_agent=0, updated_at=now()
			WHERE id=$1::uuid`, id, a.ID)
	}
	msg, err := s.insertSupportMessage(ctx, id, "agent", a.ID, a.DisplayName, content, in.InternalNote, nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "发送失败")
		return
	}
	// 若为邮件工单且是公开回复，自动沿原邮件线程发回给客户
	var emailSent bool
	var emailErr string
	if !in.InternalNote && (t.Source == "email" || t.EmailFrom != "") {
		outMID, serr := s.sendSupportThreadEmail(ctx, t, "人工客服 · "+a.DisplayName, content, t.EmailLastMessageID)
		if serr != nil {
			emailErr = serr.Error()
		} else {
			emailSent = true
			if outMID != "" {
				s.recordOutboundSupportMessageID(ctx, id, fmt.Sprint(msg["id"]), outMID, t.EmailLastMessageID)
				msg["emailMessageId"] = outMID
			}
		}
	}
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	writeJSON(w, http.StatusCreated, map[string]any{"message": msg, "ticket": t2.json(true), "emailSent": emailSent, "emailError": emailErr})
}

func (s *Server) supportDeskPatchTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "工单 ID 无效")
		return
	}
	var in struct {
		Status          *string `json:"status"`
		HandlerMode     *string `json:"handlerMode"`
		AssignedAgentID *string `json:"assignedAgentId"`
		Priority        *string `json:"priority"`
		Queue           *string `json:"queue"`
	}
	if !decode(w, r, &in) {
		return
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.not_found", "工单不存在")
		return
	}
	if !s.supportDeskCanAccessTicket(a, t) {
		writeErr(w, http.StatusForbidden, "support.forbidden", "无权操作其他坐席的工单（需 ticket:view_all 权限）")
		return
	}
	if in.HandlerMode != nil && *in.HandlerMode != t.HandlerMode {
		if !a.has("ticket:ai_toggle") {
			writeErr(w, http.StatusForbidden, "support.forbidden", "缺少 ticket:ai_toggle 权限")
			return
		}
		if *in.HandlerMode != "ai" && *in.HandlerMode != "human" {
			writeErr(w, http.StatusBadRequest, "request.invalid", "handlerMode 只能是 ai 或 human")
			return
		}
		autoNext := "human_handling"
		if *in.HandlerMode == "ai" {
			autoNext = "ai_handling"
		}
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET handler_mode=$2, automation_status=$3, updated_at=now() WHERE id=$1::uuid`, id, *in.HandlerMode, autoNext)
		note := "已切换为人工客服模式。"
		if *in.HandlerMode == "ai" {
			note = "会话已交回智能客服继续服务。"
		}
		_, _ = s.insertSupportMessage(ctx, id, "system", a.ID, "系统", note, false, nil)
		s.logSupportAudit(ctx, a, id, t.UserID, "ticket.handler_mode", note, map[string]any{"mode": *in.HandlerMode})
	}
	if in.Status != nil {
		if !a.has("ticket:assign") {
			writeErr(w, http.StatusForbidden, "support.forbidden", "缺少 ticket:assign 权限")
			return
		}
		st := *in.Status
		if st != "open" && st != "waiting_human" && st != "resolved" && st != "closed" {
			writeErr(w, http.StatusBadRequest, "request.invalid", "状态无效")
			return
		}
		if st == "resolved" || st == "closed" {
			_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET status=$2, automation_status=$2, closed_at=now(), updated_at=now() WHERE id=$1::uuid`, id, st)
			_, _ = s.insertSupportMessage(ctx, id, "system", a.ID, "系统", fmt.Sprintf("客服「%s」已将工单标记为已解决。", a.DisplayName), false, nil)
		} else {
			autoNext := "human_handling"
			if st == "waiting_human" {
				autoNext = "pending_human"
			} else if t.HandlerMode == "ai" {
				autoNext = "ai_handling"
			}
			_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET status=$2, automation_status=$3, closed_at=NULL, updated_at=now() WHERE id=$1::uuid`, id, st, autoNext)
		}
		s.logSupportAudit(ctx, a, id, t.UserID, "ticket.status", "状态改为 "+st, map[string]any{"status": st})
	}
	if in.Queue != nil {
		if !a.has("ticket:assign") {
			writeErr(w, http.StatusForbidden, "support.forbidden", "缺少 ticket:assign 权限")
			return
		}
		q := validSupportQueue(*in.Queue)
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET queue=$2, updated_at=now() WHERE id=$1::uuid`, id, q)
		s.logSupportAudit(ctx, a, id, t.UserID, "ticket.queue", "队列改为 "+q, map[string]any{"queue": q})
	}
	if in.AssignedAgentID != nil {
		if !a.has("ticket:assign") {
			writeErr(w, http.StatusForbidden, "support.forbidden", "缺少 ticket:assign 权限")
			return
		}
		aid := strings.TrimSpace(*in.AssignedAgentID)
		if aid == "" {
			_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET assigned_agent_id=NULL, status='waiting_human', updated_at=now() WHERE id=$1::uuid`, id)
		} else if uuidRe.MatchString(aid) {
			var targetName string
			if s.DB.QueryRow(ctx, `SELECT display_name FROM support_agents WHERE id=$1::uuid AND status='active'`, aid).Scan(&targetName) != nil {
				writeErr(w, http.StatusBadRequest, "support.agent_not_found", "目标坐席不存在或已停用")
				return
			}
			_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET assigned_agent_id=$2::uuid, handler_mode='human', status='open', updated_at=now() WHERE id=$1::uuid`, id, aid)
			_, _ = s.insertSupportMessage(ctx, id, "system", a.ID, "系统", fmt.Sprintf("会话已转派给客服「%s」。", targetName), false, nil)
			s.logSupportAudit(ctx, a, id, t.UserID, "ticket.transfer", "转派给 "+targetName, map[string]any{"toAgentId": aid})
		}
	}
	if in.Priority != nil {
		if !a.has("ticket:assign") && !a.has("ticket:reply") {
			writeErr(w, http.StatusForbidden, "support.forbidden", "缺少修改工单优先级的权限")
			return
		}
		if *in.Priority != "low" && *in.Priority != "normal" && *in.Priority != "high" && *in.Priority != "urgent" {
			writeErr(w, http.StatusBadRequest, "request.invalid", "优先级无效")
			return
		}
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET priority=$2, updated_at=now() WHERE id=$1::uuid`, id, *in.Priority)
	}
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	msgs, _ := s.loadSupportMessages(ctx, id, true)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t2.json(true), "messages": msgs})
}

// ---------- 客户 360° 档案与细粒度权限处置接口 ----------

func (s *Server) supportDeskUserContext(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	uid := chi.URLParam(r, "userId")
	if !uuidRe.MatchString(uid) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "用户 ID 无效")
		return
	}
	out := map[string]any{"userId": uid, "currency": s.currencyOf(ctx)}
	if a.has("user:read") {
		var email, displayName, status, role string
		var createdAt time.Time
		if err := s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,''), status, COALESCE(platform_role,''), created_at FROM users WHERE id=$1::uuid`, uid).
			Scan(&email, &displayName, &status, &role, &createdAt); err != nil {
			writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
			return
		}
		g := s.planGate(ctx, uid, "")
		cur := s.currencyOf(ctx)
		q := s.quotaOf(ctx, uid, g)
		bal := s.balanceMicro(ctx, uid)
		planObj := map[string]any{"name": "无套餐", "tier": 0}
		if g.planRow != nil {
			planObj = map[string]any{"id": g.ID, "name": g.Name, "slug": g.Slug, "tier": g.Tier, "endsAt": g.EndsAt}
		}
		out["user"] = map[string]any{
			"id":                uid,
			"email":             email,
			"displayName":       displayName,
			"status":            status,
			"isAdmin":           role == "admin",
			"createdAt":         createdAt,
			"plan":              planObj,
			"balanceAmount":     amtOf(bal),
			"extraUsageEnabled": s.extraUsageEnabled(ctx, uid),
			"windows":           map[string]any{"fiveHour": q.W5.json(cur), "sevenDay": q.W7.json(cur)},
		}
	}
	if a.has("user:view_orders") {
		orders := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `
			SELECT id::text, out_trade_no, kind, status, method, amount_cents, COALESCE(paid_cents,0), refund_cents, created_at, paid_at
			FROM payment_orders WHERE user_id=$1::uuid ORDER BY created_at DESC LIMIT 12`, uid); err == nil {
			for rows.Next() {
				var oid, no, kind, st, method string
				var amt, paid, ref int64
				var cat time.Time
				var pat *time.Time
				if rows.Scan(&oid, &no, &kind, &st, &method, &amt, &paid, &ref, &cat, &pat) == nil {
					orders = append(orders, map[string]any{
						"id": oid, "outTradeNo": no, "kind": kind, "status": st, "method": method,
						"amount": float64(amt) / 100.0, "paid": float64(paid) / 100.0, "refund": float64(ref) / 100.0,
						"createdAt": cat, "paidAt": pat,
					})
				}
			}
			rows.Close()
		}
		out["orders"] = orders
	}
	if a.has("user:view_usage") {
		usage := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `
			SELECT model_slug, input_tokens, output_tokens, cost_micro, created_at
			FROM usage_records WHERE user_id=$1::uuid ORDER BY created_at DESC LIMIT 15`, uid); err == nil {
			for rows.Next() {
				var m string
				var inT, outT int
				var cost int64
				var at time.Time
				if rows.Scan(&m, &inT, &outT, &cost, &at) == nil {
					usage = append(usage, map[string]any{"model": m, "inputTokens": inT, "outputTokens": outT, "costAmount": amtOf(cost), "createdAt": at})
				}
			}
			rows.Close()
		}
		out["usage"] = usage
	}
	if a.has("user:manage_plan") || a.has("code:issue_comp") {
		plans := []map[string]any{}
		if rows, err := s.DB.Query(ctx, `SELECT id::text, name, COALESCE(slug,''), tier FROM plans WHERE audience='personal' ORDER BY tier ASC, name ASC`); err == nil {
			for rows.Next() {
				var pid, name, slug string
				var tier int
				if rows.Scan(&pid, &name, &slug, &tier) == nil {
					plans = append(plans, map[string]any{"id": pid, "name": name, "slug": slug, "tier": tier})
				}
			}
			rows.Close()
		}
		out["plans"] = plans
	}
	writeJSON(w, http.StatusOK, out)
}

// canPostTicketNoteForUser 校验工单属于目标用户且当前坐席有权访问，防止向无关工单注入系统消息。
func (s *Server) canPostTicketNoteForUser(ctx context.Context, a *supportAgentInfo, ticketID, userID string) bool {
	if !uuidRe.MatchString(ticketID) || !uuidRe.MatchString(userID) {
		return false
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, ticketID).Scan)
	if err != nil || t.UserID != userID {
		return false
	}
	return s.supportDeskCanAccessTicket(a, t)
}

func (s *Server) supportDeskResetLimits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	uid := chi.URLParam(r, "userId")
	if !uuidRe.MatchString(uid) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "用户 ID 无效")
		return
	}
	var in struct {
		TicketID string `json:"ticketId"`
		Reason   string `json:"reason"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "客服人工重置滚动窗口限额"
	}
	tag, err := s.DB.Exec(ctx, `UPDATE users SET limits_reset_at=now() WHERE id=$1::uuid`, uid)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	s.logSupportAudit(ctx, a, in.TicketID, uid, "user.reset_limits", reason, nil)
	if s.canPostTicketNoteForUser(ctx, a, in.TicketID, uid) {
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统", fmt.Sprintf("客服「%s」已为你重置 5 小时与 7 天用量限额窗口。", a.DisplayName), false, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) supportDeskAdjustCredits(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	uid := chi.URLParam(r, "userId")
	if !uuidRe.MatchString(uid) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "用户 ID 无效")
		return
	}
	var in struct {
		TicketID    string  `json:"ticketId"`
		AmountDelta float64 `json:"amountDelta"`
		Reason      string  `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		writeErr(w, http.StatusBadRequest, "support.reason_required", "调整额度必须填写原因（用于审计）")
		return
	}
	capAmt := s.supportCfg(ctx).AgentMaxCreditAdjust
	if math.IsNaN(in.AmountDelta) || in.AmountDelta == 0 || math.Abs(in.AmountDelta) > capAmt {
		writeErr(w, http.StatusBadRequest, "support.amount_over_limit", fmt.Sprintf("单次额度调整需非 0 且绝对值不超过 %.2f", capAmt))
		return
	}
	gctx := withBillingCfg(ctx, s.billingCfg(ctx)) // 只用于事务内改余额
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	newBal, err := s.adjustBalance(gctx, tx, uid, microOf(in.AmountDelta), "admin_adjust", "support", a.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "调整余额失败")
		return
	}
	if in.AmountDelta < 0 && newBal < 0 {
		writeErr(w, http.StatusBadRequest, "user.balance_negative", overdrawMsg(newBal-microOf(in.AmountDelta)))
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "提交事务失败")
		return
	}
	s.logSupportAudit(ctx, a, in.TicketID, uid, "user.adjust_credits", reason, map[string]any{"amountDelta": in.AmountDelta, "newBalance": amtOf(newBal)})
	s.accountNotice(ctx, uid, "balance.changed")
	if s.canPostTicketNoteForUser(ctx, a, in.TicketID, uid) {
		sign := "+"
		if in.AmountDelta < 0 {
			sign = ""
		}
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统",
			fmt.Sprintf("客服「%s」调整了额外用量积分（%s%.2f，原因：%s）。", a.DisplayName, sign, in.AmountDelta, reason), false, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "balanceAmount": amtOf(newBal)})
}

func (s *Server) supportDeskGrantPlan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	uid := chi.URLParam(r, "userId")
	if !uuidRe.MatchString(uid) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "用户 ID 无效")
		return
	}
	var in struct {
		TicketID string `json:"ticketId"`
		PlanID   string `json:"planId"`
		Days     int    `json:"days"`
		Reason   string `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		writeErr(w, http.StatusBadRequest, "support.reason_required", "变更套餐必须填写原因")
		return
	}
	maxDays := s.supportCfg(ctx).AgentMaxPlanDays
	if in.Days < 1 || in.Days > maxDays {
		writeErr(w, http.StatusBadRequest, "support.days_over_limit", fmt.Sprintf("客服单次开通/赠送套餐天数需在 1-%d 天内", maxDays))
		return
	}
	pid, _, pname, _, ok := s.resolvePlanRef(ctx, in.PlanID)
	if !ok {
		writeErr(w, http.StatusBadRequest, "plan.not_found", "套餐不存在")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	res, err := s.grantPlan(ctx, tx, uid, pid, in.Days, 0, grantSrc{Source: "support", OrderNo: a.Username})
	if err != nil {
		writeErr(w, http.StatusConflict, "plan.grant_failed", err.Error())
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "提交失败")
		return
	}
	s.logSupportAudit(ctx, a, in.TicketID, uid, "user.manage_plan", reason, map[string]any{"planId": pid, "planName": pname, "days": in.Days})
	s.accountNotice(ctx, uid, "user.subscription_set")
	if s.canPostTicketNoteForUser(ctx, a, in.TicketID, uid) {
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统",
			fmt.Sprintf("客服「%s」已为你开通/延长套餐「%s」%d 天。", a.DisplayName, pname, in.Days), false, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "result": res})
}

func (s *Server) supportDeskResetPassword(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	uid := chi.URLParam(r, "userId")
	if !uuidRe.MatchString(uid) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "用户 ID 无效")
		return
	}
	var in struct {
		TicketID string `json:"ticketId"`
		Reason   string `json:"reason"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	var role string
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(platform_role,'') FROM users WHERE id=$1::uuid`, uid).Scan(&role); err != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	if role == "admin" || role == "ops" {
		writeErr(w, http.StatusForbidden, "support.admin_protected", "出于安全策略，客服无权重置平台管理员或运维人员密码")
		return
	}
	tempPw := "Lx" + randToken(8)
	hash, err := auth.HashPassword(tempPw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "生成临时密码失败")
		return
	}
	_, err = s.DB.Exec(ctx, `UPDATE users SET password_hash=$2, must_change_password=true, password_changed_at=now() WHERE id=$1::uuid`, uid, hash)
	if err == nil {
		_, err = revokeLogins(ctx, s.DB, uid)
	}
	if err == nil {
		_, err = revokeKeys(ctx, s.DB, uid)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "重置密码失败")
		return
	}
	s.cutUser(uid, "登录已失效，请重新登录")
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "客服人工重置用户临时密码"
	}
	s.logSupportAudit(ctx, a, in.TicketID, uid, "user.reset_password", reason, nil)
	s.accountNotice(ctx, uid, "user.password_reset")
	if s.canPostTicketNoteForUser(ctx, a, in.TicketID, uid) {
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统",
			fmt.Sprintf("客服「%s」已重置账号临时密码（下次登录需修改密码）。", a.DisplayName), true, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "temporaryPassword": tempPw})
}

func (s *Server) supportDeskToggleUserStatus(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	uid := chi.URLParam(r, "userId")
	if !uuidRe.MatchString(uid) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "用户 ID 无效")
		return
	}
	var in struct {
		TicketID string `json:"ticketId"`
		Status   string `json:"status"` // active | disabled
		Reason   string `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Status != "active" && in.Status != "disabled" {
		writeErr(w, http.StatusBadRequest, "user.invalid", "状态只能是 active 或 disabled")
		return
	}
	var role string
	if err := s.DB.QueryRow(ctx, `SELECT COALESCE(platform_role,'') FROM users WHERE id=$1::uuid`, uid).Scan(&role); err != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	if role == "admin" || role == "ops" {
		writeErr(w, http.StatusForbidden, "support.admin_protected", "出于安全策略，客服无权变更平台管理员或运维人员状态")
		return
	}
	_, err := s.DB.Exec(ctx, `UPDATE users SET status=$2 WHERE id=$1::uuid`, uid, in.Status)
	if err == nil && in.Status == "disabled" {
		_, err = revokeLogins(ctx, s.DB, uid)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	if in.Status == "disabled" {
		s.cutUser(uid, "账号已停用")
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		reason = "客服变更用户状态为 " + in.Status
	}
	s.logSupportAudit(ctx, a, in.TicketID, uid, "user.toggle_status", reason, map[string]any{"status": in.Status})
	s.accountNotice(ctx, uid, "status."+in.Status)
	if uuidRe.MatchString(in.TicketID) {
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统",
			fmt.Sprintf("客服「%s」已将账号状态变更为 %s（原因：%s）。", a.DisplayName, in.Status, reason), true, nil)
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "status": in.Status})
}

func (s *Server) supportDeskSyncOrder(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	oid := chi.URLParam(r, "orderId")
	var in struct {
		TicketID string `json:"ticketId"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	o, err := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", oid)
	if err != nil {
		writeErr(w, http.StatusNotFound, "pay.order_not_found", "订单不存在")
		return
	}
	q, msg := s.syncOrderOnce(ctx, o.ID, "admin")
	uid := ""
	if o.UserID != nil {
		uid = *o.UserID
	}
	s.logSupportAudit(ctx, a, in.TicketID, uid, "order.sync", "主动查单 "+o.OutTradeNo, map[string]any{"outTradeNo": o.OutTradeNo, "message": msg})
	if uuidRe.MatchString(in.TicketID) && q != nil && q.Found && q.Paid {
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统",
			fmt.Sprintf("客服「%s」核对订单 %s 已支付并触发到账发放。", a.DisplayName, o.OutTradeNo), false, nil)
	}
	o2, _ := s.loadPayOrder(ctx, s.DB, "o.id::text=$1", o.ID)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "message": msg, "order": o2.view(w, true)})
}

func (s *Server) supportDeskIssueCompCode(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	a := agentOf(r)
	var in struct {
		TicketID string  `json:"ticketId"`
		UserID   string  `json:"userId"`
		Kind     string  `json:"kind"` // credits | plan | reset
		Amount   float64 `json:"amount"`
		PlanID   string  `json:"planId"`
		PlanDays int     `json:"planDays"`
		Reason   string  `json:"reason"`
	}
	if !decode(w, r, &in) {
		return
	}
	reason := strings.TrimSpace(in.Reason)
	if reason == "" {
		writeErr(w, http.StatusBadRequest, "support.reason_required", "签发补偿兑换码必须填写原因")
		return
	}
	cfg := s.supportCfg(ctx)
	var amountM int64
	var planID *string
	planDays := 0
	switch in.Kind {
	case "credits":
		if in.Amount <= 0 || in.Amount > cfg.AgentMaxCreditAdjust {
			writeErr(w, http.StatusBadRequest, "support.amount_over_limit", fmt.Sprintf("补偿积分面额需在 0.01 - %.2f 之间", cfg.AgentMaxCreditAdjust))
			return
		}
		amountM = microOf(in.Amount)
	case "plan":
		if in.PlanDays < 1 || in.PlanDays > cfg.AgentMaxPlanDays {
			writeErr(w, http.StatusBadRequest, "support.days_over_limit", fmt.Sprintf("补偿套餐天数需在 1 - %d 天内", cfg.AgentMaxPlanDays))
			return
		}
		pid, _, _, _, ok := s.resolvePlanRef(ctx, in.PlanID)
		if !ok {
			writeErr(w, http.StatusBadRequest, "plan.not_found", "套餐不存在")
			return
		}
		planID = &pid
		planDays = in.PlanDays
	case "reset":
	default:
		writeErr(w, http.StatusBadRequest, "redeem.invalid", "kind 必须是 credits、plan 或 reset")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	zeroPaid := int64(0)
	var paidPtr *int64
	if in.Kind != "reset" {
		paidPtr = &zeroPaid // 补偿码实收为 0，避免虚增盈利收入
	}
	batchName := trunc(fmt.Sprintf("[客服补偿·%s] %s", a.DisplayName, reason), 80)
	var batchID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO redeem_batches (name, type, credits, amount_micro, paid_micro, plan_id, plan_days, max_uses, reset_max_per_7d)
		VALUES ($1,$2,0,$3,$4,$5,$6,1,1) RETURNING id::text`,
		batchName, in.Kind, amountM, paidPtr, planID, planDays).Scan(&batchID); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建补偿批次失败")
		return
	}
	code := genCode("COMP")
	if _, err := tx.Exec(ctx, `INSERT INTO redeem_codes (batch_id, code_hash, code_prefix) VALUES ($1::uuid,$2,$3)`, batchID, hashCode(code), code[:min(len(code), 8)]); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "生成补偿码失败")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "提交失败")
		return
	}
	s.logSupportAudit(ctx, a, in.TicketID, in.UserID, "code.issue_comp", reason, map[string]any{"kind": in.Kind, "amount": in.Amount, "planDays": planDays, "batchId": batchID})
	if uuidRe.MatchString(in.TicketID) {
		_, _ = s.insertSupportMessage(ctx, in.TicketID, "system", a.ID, "系统",
			fmt.Sprintf("客服「%s」签发了 1 张补偿兑换码（类型：%s，原因：%s）。", a.DisplayName, in.Kind, reason), true, nil)
	}
	writeJSON(w, http.StatusCreated, map[string]any{"ok": true, "code": code, "batchId": batchID})
}

// ---------- 快捷话术（工作台与管理员共用表） ----------

func (s *Server) listSupportQuickReplies(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `SELECT id::text, title, shortcut, category, content, created_by, is_preset, sort, created_at FROM support_quick_replies ORDER BY sort ASC, category ASC, title ASC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取快捷话术失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, title, sc, cat, content, by string
		var isPreset bool
		var sortOrder int
		var at time.Time
		if rows.Scan(&id, &title, &sc, &cat, &content, &by, &isPreset, &sortOrder, &at) == nil {
			out = append(out, map[string]any{"id": id, "title": title, "shortcut": sc, "category": cat, "content": content, "createdBy": by, "isPreset": isPreset, "sort": sortOrder, "createdAt": at})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) createSupportQuickReply(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title    string `json:"title"`
		Shortcut string `json:"shortcut"`
		Category string `json:"category"`
		Content  string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	if strings.TrimSpace(in.Title) == "" || strings.TrimSpace(in.Content) == "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "标题和话术内容不能为空")
		return
	}
	by := "admin"
	if a := agentOf(r); a != nil {
		by = a.DisplayName
	}
	var id string
	err := s.DB.QueryRow(r.Context(), `
		INSERT INTO support_quick_replies (title, shortcut, category, content, created_by)
		VALUES ($1,$2,$3,$4,$5) RETURNING id::text`,
		trunc(strings.TrimSpace(in.Title), 60), trunc(strings.TrimSpace(in.Shortcut), 24),
		validSupportCategory(in.Category), strings.TrimSpace(in.Content), by).Scan(&id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存失败")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

func (s *Server) deleteSupportQuickReply(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "ID 无效")
		return
	}
	_, _ = s.DB.Exec(r.Context(), `DELETE FROM support_quick_replies WHERE id=$1::uuid`, id)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
