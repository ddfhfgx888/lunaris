package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// 用户端 & 访客端客服接口：
//   - 登录用户：/api/v1/support/tickets（全站悬浮入口、账户菜单、购买页均可调用）
//   - 访客（官网、登录页）：/api/v1/support/guest/tickets（签发匿名 guestToken，服务端存 SHA-256 哈希）

const supportTicketSelect = `
	t.id::text, t.ticket_no, COALESCE(t.user_id::text,''), COALESCE(u.email,''), COALESCE(u.display_name,''),
	t.guest_email, t.guest_name, t.source, t.category, t.subject, t.status, t.handler_mode,
	COALESCE(t.assigned_agent_id::text,''), COALESCE(a.display_name,''), COALESCE(a.avatar_url,''), t.priority, t.handoff_summary,
	t.rating, t.rating_note, t.last_message_preview, t.last_message_at,
	t.unread_for_agent, t.unread_for_user, t.created_at, t.updated_at, t.closed_at,
	t.automation_status, t.queue, t.intent, t.intent_confidence, t.email_from, t.email_last_message_id
	FROM support_tickets t
	LEFT JOIN users u ON u.id=t.user_id
	LEFT JOIN support_agents a ON a.id=t.assigned_agent_id`

type supportTicketRow struct {
	ID, UserID, UserEmail, UserDisplayName                  string
	TicketNo                                                int64
	GuestEmail, GuestName                                   string
	Source, Category, Subject                               string
	Status, HandlerMode                                     string
	AssignedAgentID, AssignedAgentName, AssignedAgentAvatar string
	Priority, HandoffSummary                                string
	Rating                                                  *int
	RatingNote, LastMessagePreview                          string
	LastMessageAt                                           time.Time
	UnreadForAgent, UnreadForUser                           int
	CreatedAt, UpdatedAt                                    time.Time
	ClosedAt                                                *time.Time
	AutomationStatus, Queue, Intent                         string
	IntentConfidence                                        float64
	EmailFrom, EmailLastMessageID                           string
}

func scanSupportTicket(scan func(dest ...any) error) (*supportTicketRow, error) {
	t := &supportTicketRow{}
	err := scan(
		&t.ID, &t.TicketNo, &t.UserID, &t.UserEmail, &t.UserDisplayName,
		&t.GuestEmail, &t.GuestName, &t.Source, &t.Category, &t.Subject, &t.Status, &t.HandlerMode,
		&t.AssignedAgentID, &t.AssignedAgentName, &t.AssignedAgentAvatar, &t.Priority, &t.HandoffSummary,
		&t.Rating, &t.RatingNote, &t.LastMessagePreview, &t.LastMessageAt,
		&t.UnreadForAgent, &t.UnreadForUser, &t.CreatedAt, &t.UpdatedAt, &t.ClosedAt,
		&t.AutomationStatus, &t.Queue, &t.Intent, &t.IntentConfidence, &t.EmailFrom, &t.EmailLastMessageID,
	)
	return t, err
}

func effectiveAutomationStatus(status, handlerMode, saved string) string {
	if status == "resolved" || status == "closed" {
		return status
	}
	if saved != "" {
		return saved
	}
	if status == "waiting_human" {
		return "pending_human"
	}
	if handlerMode == "human" {
		return "human_handling"
	}
	return "ai_handling"
}

func (t *supportTicketRow) json(forStaff bool) map[string]any {
	m := map[string]any{
		"id":                     t.ID,
		"ticketNo":               t.TicketNo,
		"userId":                 t.UserID,
		"userEmail":              t.UserEmail,
		"userDisplayName":        t.UserDisplayName,
		"guestEmail":             t.GuestEmail,
		"guestName":              t.GuestName,
		"source":                 t.Source,
		"category":               t.Category,
		"subject":                t.Subject,
		"status":                 t.Status,
		"handlerMode":            t.HandlerMode,
		"assignedAgentId":        t.AssignedAgentID,
		"assignedAgentName":      t.AssignedAgentName,
		"assignedAgentAvatarUrl": t.AssignedAgentAvatar,
		"priority":               t.Priority,
		"rating":                 t.Rating,
		"ratingNote":             t.RatingNote,
		"lastMessagePreview":     t.LastMessagePreview,
		"lastMessageAt":          t.LastMessageAt,
		"unreadForUser":          t.UnreadForUser,
		"createdAt":              t.CreatedAt,
		"updatedAt":              t.UpdatedAt,
		"closedAt":               t.ClosedAt,
		"automationStatus":       effectiveAutomationStatus(t.Status, t.HandlerMode, t.AutomationStatus),
		"queue":                  t.Queue,
		"intent":                 t.Intent,
		"intentConfidence":       t.IntentConfidence,
		"emailFrom":              t.EmailFrom,
		"emailLastMessageId":     t.EmailLastMessageID,
	}
	if forStaff {
		m["handoffSummary"] = t.HandoffSummary
		m["unreadForAgent"] = t.UnreadForAgent
	}
	return m
}

func (s *Server) loadSupportMessages(ctx context.Context, ticketID string, includeInternal bool) ([]map[string]any, error) {
	cond := "m.ticket_id=$1::uuid"
	if !includeInternal {
		cond += " AND NOT m.internal_note"
	}
	rows, err := s.DB.Query(ctx, `
		SELECT m.id::text, m.sender_type, m.sender_id, m.sender_name,
		       CASE WHEN m.sender_type='agent' THEN COALESCE(a.avatar_url,'') ELSE '' END,
		       m.content, m.internal_note, m.tool_actions, m.email_message_id, m.email_attachments, m.created_at
		FROM support_messages m
		LEFT JOIN support_agents a ON m.sender_type='agent' AND m.sender_id = a.id::text
		WHERE `+cond+` ORDER BY m.created_at ASC LIMIT 300`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, st, sid, sname, savatar, content, emailMID string
		var internal bool
		var toolsRaw, attRaw json.RawMessage
		var at time.Time
		if rows.Scan(&id, &st, &sid, &sname, &savatar, &content, &internal, &toolsRaw, &emailMID, &attRaw, &at) == nil {
			var tools any = []any{}
			if len(toolsRaw) > 0 {
				_ = json.Unmarshal(toolsRaw, &tools)
			}
			var atts any = []any{}
			if len(attRaw) > 0 {
				_ = json.Unmarshal(attRaw, &atts)
			}
			out = append(out, map[string]any{
				"id":               id,
				"ticketId":         ticketID,
				"senderType":       st,
				"senderId":         sid,
				"senderName":       sname,
				"senderAvatarUrl":  savatar,
				"content":          content,
				"internalNote":     internal,
				"toolActions":      tools,
				"emailMessageId":   emailMID,
				"emailAttachments": atts,
				"createdAt":        at,
			})
		}
	}
	return out, nil
}

func hashGuestToken(tok string) string {
	sum := sha256.Sum256([]byte("lxg:" + strings.TrimSpace(tok)))
	return hex.EncodeToString(sum[:])
}

func validSupportCategory(c string) string {
	switch strings.TrimSpace(c) {
	case "account", "billing", "model", "desktop", "general":
		return strings.TrimSpace(c)
	default:
		return "general"
	}
}

// ---------- 登录用户客服接口 ----------

func (s *Server) userListSupportTickets(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	rows, err := s.DB.Query(r.Context(), `SELECT `+supportTicketSelect+` WHERE t.user_id=$1::uuid ORDER BY t.last_message_at DESC LIMIT 50`, uid)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加载客服会话失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	unreadTotal := 0
	for rows.Next() {
		if t, err := scanSupportTicket(rows.Scan); err == nil {
			unreadTotal += t.UnreadForUser
			out = append(out, t.json(false))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "unreadTotal": unreadTotal, "config": s.supportPublicBootstrap(w, r.Context())})
}

func (s *Server) userCreateSupportTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.supportCfg(ctx)
	if !cfg.Enabled {
		writeErr(w, http.StatusServiceUnavailable, "support.disabled", "客服系统暂未开放")
		return
	}
	var in struct {
		Category    string `json:"category"`
		Subject     string `json:"subject"`
		Message     string `json:"message"`
		Source      string `json:"source"`
		RequestMode string `json:"requestMode"` // ai | human
	}
	if !decode(w, r, &in) {
		return
	}
	content := strings.TrimSpace(in.Message)
	if content == "" || len([]rune(content)) > 4000 {
		writeErr(w, http.StatusBadRequest, "support.invalid_message", "请输入咨询内容（1-4000 字）")
		return
	}
	uid := claimsOf(r).UserID
	visitor := supportUserVisitor(uid)
	if !s.allowSupportMessage(w, visitor) {
		return
	}
	var uName, uEmail string
	_ = s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,'') FROM users WHERE id=$1::uuid`, uid).Scan(&uEmail, &uName)
	if uName == "" {
		uName = uEmail
	}
	cat := validSupportCategory(in.Category)
	subj := strings.TrimSpace(in.Subject)
	if subj == "" {
		subj = trunc(strings.ReplaceAll(content, "\n", " "), 36)
	}
	src := strings.TrimSpace(in.Source)
	if src == "" {
		src = "app"
	}
	mode := "ai"
	status := "open"
	if !cfg.AIEnabled || (cfg.AIRepliesBeforeHuman == 0 && (in.RequestMode == "human" || wantsHumanTransfer(content))) {
		mode = "human"
		status = "waiting_human"
	}

	var ticketID string
	err := s.DB.QueryRow(ctx, `
		INSERT INTO support_tickets (user_id, source, category, subject, status, handler_mode, last_message_preview, unread_for_agent)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7,1) RETURNING id::text`,
		uid, src, cat, subj, status, mode, trunc(content, 120)).Scan(&ticketID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建客服会话失败")
		return
	}
	_, _ = s.insertSupportMessage(ctx, ticketID, "user", uid, uName, content, false, nil)

	if mode == "ai" {
		_, _ = s.runSupportAI(ctx, ticketID, uid, visitor, content)
	} else {
		_, _ = s.insertSupportMessage(ctx, ticketID, "system", "", "系统", "已为你接入人工客服队列。"+cfg.WorkingHoursNote, false, nil)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, ticketID)
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, ticketID).Scan)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取会话失败")
		return
	}
	msgs, _ := s.loadSupportMessages(ctx, ticketID, false)
	writeJSON(w, http.StatusCreated, map[string]any{"ticket": t.json(false), "messages": msgs})
}

func (s *Server) userGetSupportTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "会话 ID 无效")
		return
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid AND t.user_id=$2::uuid`, id, uid).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在")
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, id)
	t.UnreadForUser = 0
	msgs, _ := s.loadSupportMessages(ctx, id, false)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t.json(false), "messages": msgs})
}

func (s *Server) userSendSupportMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "会话 ID 无效")
		return
	}
	var in struct {
		Content string `json:"content"`
	}
	if !decode(w, r, &in) {
		return
	}
	content := strings.TrimSpace(in.Content)
	if content == "" || len([]rune(content)) > 4000 {
		writeErr(w, http.StatusBadRequest, "support.invalid_message", "请输入消息内容（1-4000 字）")
		return
	}
	visitor := supportUserVisitor(uid)
	if !s.allowSupportMessage(w, visitor) {
		return
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid AND t.user_id=$2::uuid`, id, uid).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在")
		return
	}
	if t.Status == "closed" || t.Status == "resolved" {
		// 用户追问自动重开会话
		newStatus := "open"
		if t.HandlerMode == "human" && t.AssignedAgentID == "" {
			newStatus = "waiting_human"
		}
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET status=$2, closed_at=NULL, updated_at=now() WHERE id=$1::uuid`, id, newStatus)
		t.Status = newStatus
	}
	senderName := t.UserDisplayName
	if senderName == "" {
		senderName = t.UserEmail
	}
	_, err = s.insertSupportMessage(ctx, id, "user", uid, senderName, content, false, nil)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "发送消息失败")
		return
	}
	if t.HandlerMode == "ai" && s.supportCfg(ctx).AIEnabled {
		_, _ = s.runSupportAI(ctx, id, uid, visitor, content)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, id)
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	msgs, _ := s.loadSupportMessages(ctx, id, false)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t2.json(false), "messages": msgs})
}

func (s *Server) userEscalateSupportTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	if !s.allowSupportMessage(w, supportUserVisitor(uid)) {
		return
	}
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "会话 ID 无效")
		return
	}
	var in struct {
		Reason string `json:"reason"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid AND t.user_id=$2::uuid`, id, uid).Scan)
	if err != nil {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在")
		return
	}
	if !s.canRequestHuman(ctx, t.ID, t.HandlerMode) && s.supportCfg(ctx).aiFor(false) {
		writeErr(w, 409, "support.ai_first", "请先与智能客服沟通")
		return
	}
	summary := strings.TrimSpace(in.Reason)
	if summary == "" {
		summary = "用户点击了「转人工客服」"
	}
	summary = trunc(summary, 500)
	newStatus := "waiting_human"
	if t.AssignedAgentID != "" {
		newStatus = "open"
	}
	_, _ = s.DB.Exec(ctx, `
		UPDATE support_tickets
		SET handler_mode='human', status=$2, handoff_summary=CASE WHEN handoff_summary='' THEN $3 ELSE handoff_summary END,
		    unread_for_agent=unread_for_agent+1, updated_at=now(), closed_at=NULL
		WHERE id=$1::uuid`, id, newStatus, summary)
	cfg := s.supportCfg(ctx)
	_, _ = s.insertSupportMessage(ctx, id, "system", "", "系统", "已为你转接人工客服队列。"+cfg.WorkingHoursNote, false, nil)
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, id)
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	msgs, _ := s.loadSupportMessages(ctx, id, false)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t2.json(false), "messages": msgs})
}

func (s *Server) userCloseSupportTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "会话 ID 无效")
		return
	}
	var in struct {
		Rating *int   `json:"rating"`
		Note   string `json:"note"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	var rating any
	if in.Rating != nil && *in.Rating >= 1 && *in.Rating <= 5 {
		rating = *in.Rating
	}
	tag, err := s.DB.Exec(ctx, `
		UPDATE support_tickets
		SET status='resolved', rating=COALESCE($3, rating), rating_note=CASE WHEN $4<>'' THEN $4 ELSE rating_note END, closed_at=now(), updated_at=now()
		WHERE id=$1::uuid AND user_id=$2::uuid`, id, uid, rating, trunc(strings.TrimSpace(in.Note), 300))
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在")
		return
	}
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, id).Scan)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t2.json(false)})
}

// ---------- 访客客服接口（官网 / 登录页未登录用户） ----------

func (s *Server) guestCreateSupportTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.supportCfg(ctx)
	if !cfg.Enabled || !cfg.GuestEnabled {
		writeErr(w, http.StatusServiceUnavailable, "support.guest_disabled", "访客客服暂未开放，请登录后联系客服")
		return
	}
	if ok, _ := s.limiter.allow("support_guest:"+clientIP(r), 12); !ok {
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "请求过于频繁，请稍后再试")
		return
	}
	var in struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Category string `json:"category"`
		Message  string `json:"message"`
		Source   string `json:"source"`
	}
	if !decode(w, r, &in) {
		return
	}
	content := strings.TrimSpace(in.Message)
	if content == "" || len([]rune(content)) > 2000 {
		writeErr(w, http.StatusBadRequest, "support.invalid_message", "请输入咨询内容（1-2000 字）")
		return
	}
	guestTok := "lxg_" + randToken(24)
	tokHash := hashGuestToken(guestTok)
	gName := trunc(strings.TrimSpace(in.Name), 40)
	if gName == "" {
		gName = "访客"
	}
	gEmail := trunc(strings.ToLower(strings.TrimSpace(in.Email)), 120)
	src := strings.TrimSpace(in.Source)
	if src == "" {
		src = "landing"
	}
	mode := "ai"
	status := "open"
	if !cfg.aiFor(true) || (cfg.AIRepliesBeforeHuman == 0 && wantsHumanTransfer(content)) {
		mode = "human"
		status = "waiting_human"
	}
	var ticketID string
	err := s.DB.QueryRow(ctx, `
		INSERT INTO support_tickets (guest_token_hash, guest_email, guest_name, source, category, subject, status, handler_mode, last_message_preview, unread_for_agent)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,1) RETURNING id::text`,
		tokHash, gEmail, gName, src, validSupportCategory(in.Category), trunc(strings.ReplaceAll(content, "\n", " "), 36), status, mode, trunc(content, 120)).Scan(&ticketID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "创建咨询失败")
		return
	}
	_, _ = s.insertSupportMessage(ctx, ticketID, "guest", "", gName, content, false, nil)
	if mode == "ai" {
		_, _ = s.runSupportAI(ctx, ticketID, "", supportGuestVisitor(r), content)
	} else {
		_, _ = s.insertSupportMessage(ctx, ticketID, "system", "", "系统", "已为你转接人工客服队列。"+cfg.WorkingHoursNote, false, nil)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, ticketID)
	t, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, ticketID).Scan)
	msgs, _ := s.loadSupportMessages(ctx, ticketID, false)
	writeJSON(w, http.StatusCreated, map[string]any{"ticket": t.json(false), "guestToken": guestTok, "messages": msgs})
}

func (s *Server) guestLoadTicket(r *http.Request) (*supportTicketRow, bool) {
	id := chi.URLParam(r, "id")
	tok := strings.TrimSpace(r.Header.Get("X-Guest-Token"))
	if !uuidRe.MatchString(id) || tok == "" {
		return nil, false
	}
	t, err := scanSupportTicket(s.DB.QueryRow(r.Context(),
		`SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid AND t.guest_token_hash=$2`, id, hashGuestToken(tok)).Scan)
	return t, err == nil
}

func (s *Server) guestGetSupportTicket(w http.ResponseWriter, r *http.Request) {
	t, ok := s.guestLoadTicket(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在或凭证无效")
		return
	}
	_, _ = s.DB.Exec(r.Context(), `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, t.ID)
	t.UnreadForUser = 0
	msgs, _ := s.loadSupportMessages(r.Context(), t.ID, false)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t.json(false), "messages": msgs})
}

func (s *Server) guestSendSupportMessage(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	visitor := supportGuestVisitor(r)
	if !s.allowSupportMessage(w, visitor) {
		return
	}
	t, ok := s.guestLoadTicket(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在或凭证无效")
		return
	}
	var in struct {
		Content string `json:"content"`
		Email   string `json:"email"`
	}
	if !decode(w, r, &in) {
		return
	}
	content := strings.TrimSpace(in.Content)
	if content == "" || len([]rune(content)) > 2000 {
		writeErr(w, http.StatusBadRequest, "support.invalid_message", "请输入消息内容")
		return
	}
	if em := trunc(strings.ToLower(strings.TrimSpace(in.Email)), 120); em != "" {
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET guest_email=$2 WHERE id=$1::uuid`, t.ID, em)
	}
	gName := t.GuestName
	if gName == "" {
		gName = "访客"
	}
	_, _ = s.insertSupportMessage(ctx, t.ID, "guest", "", gName, content, false, nil)
	if t.HandlerMode == "ai" && s.supportCfg(ctx).aiFor(true) {
		_, _ = s.runSupportAI(ctx, t.ID, "", visitor, content)
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET unread_for_user=0 WHERE id=$1::uuid`, t.ID)
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, t.ID).Scan)
	msgs, _ := s.loadSupportMessages(ctx, t.ID, false)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t2.json(false), "messages": msgs})
}

func (s *Server) guestEscalateSupportTicket(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if !s.allowSupportMessage(w, supportGuestVisitor(r)) {
		return
	}
	t, ok := s.guestLoadTicket(r)
	if !ok {
		writeErr(w, http.StatusNotFound, "support.not_found", "会话不存在或凭证无效")
		return
	}
	var in struct {
		Email  string `json:"email"`
		Reason string `json:"reason"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	if !s.canRequestHuman(ctx, t.ID, t.HandlerMode) && s.supportCfg(ctx).aiFor(true) {
		writeErr(w, 409, "support.ai_first", "请先与智能客服沟通")
		return
	}
	em := trunc(strings.ToLower(strings.TrimSpace(in.Email)), 120)
	summary := strings.TrimSpace(in.Reason)
	if summary == "" {
		summary = "访客点击了「转人工客服」"
	}
	summary = trunc(summary, 500)
	_, _ = s.DB.Exec(ctx, `
		UPDATE support_tickets
		SET handler_mode='human', status='waiting_human', guest_email=CASE WHEN $2<>'' THEN $2 ELSE guest_email END,
		    handoff_summary=CASE WHEN handoff_summary='' THEN $3 ELSE handoff_summary END,
		    unread_for_agent=unread_for_agent+1, updated_at=now()
		WHERE id=$1::uuid`, t.ID, em, summary)
	cfg := s.supportCfg(ctx)
	_, _ = s.insertSupportMessage(ctx, t.ID, "system", "", "系统", "已为你转接人工客服队列。"+cfg.WorkingHoursNote, false, nil)
	t2, _ := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, t.ID).Scan)
	msgs, _ := s.loadSupportMessages(ctx, t.ID, false)
	writeJSON(w, http.StatusOK, map[string]any{"ticket": t2.json(false), "messages": msgs})
}

func (s *Server) canRequestHuman(ctx context.Context, id, mode string) bool {
	cfg := s.supportCfg(ctx)
	if mode == "human" || !cfg.AIEnabled || cfg.AIRepliesBeforeHuman <= 0 {
		return true
	}
	var n int
	return s.DB.QueryRow(ctx, "SELECT count(*) FROM support_messages WHERE ticket_id=$1 AND sender_type='ai' AND NOT internal_note", id).Scan(&n) == nil && n >= cfg.AIRepliesBeforeHuman
}
