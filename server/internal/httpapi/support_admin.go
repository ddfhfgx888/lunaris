package httpapi

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

// 平台管理员端客服管理接口（/api/v1/platform/support/*）：
//   - 管理独立客服坐席账号（新建、细粒度权限下发、停用/启用、重置密码、删除）
//   - 配置 AI 客服规则、知识库、工具边界、坐席风控上限
//   - 全局工单监控与客服敏感操作审计日志

var supportUsernameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{2,31}$`)

func (s *Server) adminSupportOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var waiting, openAI, openHuman, resolved7d, total7d, aiResolved7d, onlineAgents, totalAgents, pendingAvatars int
	_ = s.DB.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status='waiting_human'),
			count(*) FILTER (WHERE status='open' AND handler_mode='ai'),
			count(*) FILTER (WHERE status='open' AND handler_mode='human'),
			count(*) FILTER (WHERE status IN ('resolved','closed') AND updated_at > now() - interval '7 days'),
			count(*) FILTER (WHERE created_at > now() - interval '7 days'),
			count(*) FILTER (WHERE handler_mode='ai' AND created_at > now() - interval '7 days')
		FROM support_tickets`).Scan(&waiting, &openAI, &openHuman, &resolved7d, &total7d, &aiResolved7d)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='active' AND online), count(*), count(*) FILTER (WHERE pending_avatar_url <> '') FROM support_agents`).Scan(&onlineAgents, &totalAgents, &pendingAvatars)

	var aiReplies, aiGuestReplies int
	var aiCost int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE guest), COALESCE(sum(cost_micro),0)::bigint
		FROM support_ai_usage WHERE created_at > now() - interval '24 hours'`).Scan(&aiReplies, &aiGuestReplies, &aiCost)

	var aiRate float64
	if total7d > 0 {
		aiRate = float64(aiResolved7d) / float64(total7d)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"waitingHuman":      waiting,
		"openAI":            openAI,
		"openHuman":         openHuman,
		"resolved7d":        resolved7d,
		"total7d":           total7d,
		"aiSelfHandleRate":  aiRate,
		"onlineAgents":      onlineAgents,
		"totalAgents":       totalAgents,
		"pendingAvatars":    pendingAvatars,
		"aiReplies24h":      aiReplies,
		"aiGuestReplies24h": aiGuestReplies,
		"aiCost24h":         amtOf(aiCost),
		"currency":          s.currencyOf(ctx),
		"deskUrl":           s.integrationBaseURL(r) + "/app/support-desk",
	})
}

func (s *Server) adminSupportPermissions(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"permissions": supportPermissionCatalog,
		"presets":     supportRolePresets,
	})
}

func (s *Server) adminGetSupportSettings(w http.ResponseWriter, r *http.Request) {
	cfg := s.supportCfg(r.Context())
	cfg.EmailWebhookSecretEnc = ""
	cfg.ResendAPIKeyEnc = ""
	cfg.EmailWebhookSecret = ""
	cfg.ResendAPIKey = ""
	writeJSON(w, http.StatusOK, cfg)
}

func (s *Server) adminPutSupportSettings(w http.ResponseWriter, r *http.Request) {
	var in supportSettings
	if !decode(w, r, &in) {
		return
	}
	if in.AgentMaxCreditAdjust <= 0 || in.AgentMaxCreditAdjust > 100000 {
		in.AgentMaxCreditAdjust = 100
	}
	if in.AgentMaxPlanDays <= 0 || in.AgentMaxPlanDays > 3650 {
		in.AgentMaxPlanDays = 31
	}
	// 旧版页面不带这几项：保留现值
	cur := s.supportCfg(r.Context())
	if in.AIRepliesBeforeHuman < 0 || in.AIRepliesBeforeHuman > 10 {
		writeErr(w, 400, "setting.invalid", "转人工轮数应在 0 到 10 之间")
		return
	}
	if in.GuestAIEnabled == nil {
		in.GuestAIEnabled = cur.GuestAIEnabled
	}
	if in.AIDailyPerVisitor <= 0 {
		in.AIDailyPerVisitor = cur.AIDailyPerVisitor
	}
	if in.AIDailyTotal <= 0 {
		in.AIDailyTotal = cur.AIDailyTotal
	}
	if in.AIDailyBudget <= 0 {
		in.AIDailyBudget = cur.AIDailyBudget
	}
	// 邮件自动化敏感密钥加密留存，不落明文
	in.EmailWebhookSecretEnc = cur.EmailWebhookSecretEnc
	if strings.TrimSpace(in.EmailWebhookSecret) != "" && s.Vault != nil {
		in.EmailWebhookSecretEnc = s.seal(strings.TrimSpace(in.EmailWebhookSecret))
	}
	in.EmailWebhookSecret = ""
	in.ResendAPIKeyEnc = cur.ResendAPIKeyEnc
	if strings.TrimSpace(in.ResendAPIKey) != "" && s.Vault != nil {
		in.ResendAPIKeyEnc = s.seal(strings.TrimSpace(in.ResendAPIKey))
	}
	in.ResendAPIKey = ""
	if strings.TrimSpace(in.SupportFromEmail) == "" {
		in.SupportFromEmail = cur.SupportFromEmail
	}
	if strings.TrimSpace(in.SupportFromName) == "" {
		in.SupportFromName = cur.SupportFromName
	}
	if in.EmailIntentThreshold <= 0 || in.EmailIntentThreshold > 1 {
		in.EmailIntentThreshold = cur.EmailIntentThreshold
	}
	if in.EmailAutoReplyEnabled == nil {
		in.EmailAutoReplyEnabled = cur.EmailAutoReplyEnabled
	}
	b, _ := json.Marshal(in)
	if _, err := s.DB.Exec(r.Context(), `
		INSERT INTO settings (key, value, updated_at) VALUES ('support', $1::jsonb, now())
		ON CONFLICT (key) DO UPDATE SET value=$1::jsonb, updated_at=now()`, b); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "保存客服设置失败")
		return
	}
	s.audit(r, "support.settings_update", "setting", "support", map[string]any{"enabled": in.Enabled, "aiEnabled": in.AIEnabled, "aiModel": in.AIModel, "emailInbound": in.EmailInboundEnabled})
	out := s.supportCfg(r.Context())
	out.EmailWebhookSecretEnc = ""
	out.ResendAPIKeyEnc = ""
	out.EmailWebhookSecret = ""
	out.ResendAPIKey = ""
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) adminListSupportAgents(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `
		SELECT a.id::text, a.username, a.display_name, COALESCE(a.avatar_url,''), COALESCE(a.pending_avatar_url,''), a.pending_avatar_at,
		       a.status, a.online, a.max_concurrent, a.permissions, a.note, a.last_login_at, a.last_seen_at, a.created_at,
		       (SELECT count(*) FROM support_tickets t WHERE t.assigned_agent_id=a.id AND t.status IN ('open','waiting_human'))
		FROM support_agents a ORDER BY (a.pending_avatar_url <> '') DESC, a.created_at DESC`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取客服坐席列表失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		a := &supportAgentInfo{}
		var activeTickets int
		if rows.Scan(&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt,
			&a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt, &activeTickets) == nil {
			m := a.json()
			m["activeTickets"] = activeTickets
			out = append(out, m)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":        out,
		"permissions": supportPermissionCatalog,
		"presets":     supportRolePresets,
		"deskUrl":     s.integrationBaseURL(r) + "/app/support-desk",
	})
}

func (s *Server) adminCreateSupportAgent(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username      string   `json:"username"`
		DisplayName   string   `json:"displayName"`
		Password      string   `json:"password"`
		MaxConcurrent int      `json:"maxConcurrent"`
		Permissions   []string `json:"permissions"`
		Note          string   `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	uname := strings.ToLower(strings.TrimSpace(in.Username))
	if !supportUsernameRe.MatchString(uname) {
		writeErr(w, http.StatusBadRequest, "support.invalid_username", "客服登录账号需为 3-32 位字母/数字/点/下划线/连字符")
		return
	}
	dn := strings.TrimSpace(in.DisplayName)
	if dn == "" {
		dn = uname
	}
	pw := strings.TrimSpace(in.Password)
	generated := ""
	if pw == "" {
		generated = "Kf" + randToken(8)
		pw = generated
	}
	if len(pw) < 8 || len(pw) > 128 {
		writeErr(w, http.StatusBadRequest, "password.invalid", "密码需为 8-128 位")
		return
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加密密码失败")
		return
	}
	maxC := in.MaxConcurrent
	if maxC <= 0 || maxC > 500 {
		maxC = 20
	}
	perms := sanitizeSupportPerms(in.Permissions)
	if len(perms) == 0 {
		perms = supportRolePresets[0].Permissions
	}
	a := &supportAgentInfo{}
	err = s.DB.QueryRow(r.Context(), `
		INSERT INTO support_agents (username, display_name, password_hash, max_concurrent, permissions, note, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7::uuid)
		RETURNING id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at, status, online, max_concurrent, permissions, note, last_login_at, last_seen_at, created_at`,
		uname, trunc(dn, 40), hash, maxC, perms, trunc(strings.TrimSpace(in.Note), 200), claimsOf(r).UserID).Scan(
		&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt, &a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.Note, &a.LastLoginAt, &a.LastSeenAt, &a.CreatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			writeErr(w, http.StatusConflict, "support.username_exists", "该客服登录账号已存在")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "创建客服账号失败")
		return
	}
	s.audit(r, "support.agent_create", "support_agent", a.ID, map[string]any{"username": a.Username, "permissions": perms})
	res := a.json()
	if generated != "" {
		res["generatedPassword"] = generated
	}
	writeJSON(w, http.StatusCreated, res)
}

func (s *Server) adminPatchSupportAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	var in struct {
		DisplayName   *string   `json:"displayName"`
		Status        *string   `json:"status"`
		MaxConcurrent *int      `json:"maxConcurrent"`
		Permissions   *[]string `json:"permissions"`
		Note          *string   `json:"note"`
	}
	if !decode(w, r, &in) {
		return
	}
	a := &supportAgentInfo{}
	if err := s.DB.QueryRow(r.Context(), `SELECT id::text, username, display_name, COALESCE(avatar_url,''), COALESCE(pending_avatar_url,''), pending_avatar_at, status, online, max_concurrent, permissions, token_version, note FROM support_agents WHERE id=$1::uuid`, id).
		Scan(&a.ID, &a.Username, &a.DisplayName, &a.AvatarURL, &a.PendingAvatarURL, &a.PendingAvatarAt, &a.Status, &a.Online, &a.MaxConcurrent, &a.Permissions, &a.TokenVersion, &a.Note); err != nil {
		writeErr(w, http.StatusNotFound, "support.agent_not_found", "客服账号不存在")
		return
	}
	if in.DisplayName != nil && strings.TrimSpace(*in.DisplayName) != "" {
		a.DisplayName = trunc(strings.TrimSpace(*in.DisplayName), 40)
	}
	bumpTV := false
	if in.Status != nil && (*in.Status == "active" || *in.Status == "disabled") {
		if *in.Status == "disabled" && a.Status != "disabled" {
			bumpTV = true
			a.Online = false
		}
		a.Status = *in.Status
	}
	if in.MaxConcurrent != nil && *in.MaxConcurrent > 0 && *in.MaxConcurrent <= 500 {
		a.MaxConcurrent = *in.MaxConcurrent
	}
	if in.Permissions != nil {
		a.Permissions = sanitizeSupportPerms(*in.Permissions)
	}
	if in.Note != nil {
		a.Note = trunc(strings.TrimSpace(*in.Note), 200)
	}
	if bumpTV {
		a.TokenVersion++
	}
	_, err := s.DB.Exec(r.Context(), `
		UPDATE support_agents
		SET display_name=$2, status=$3, online=$4, max_concurrent=$5, permissions=$6, token_version=$7, note=$8, updated_at=now()
		WHERE id=$1::uuid`,
		id, a.DisplayName, a.Status, a.Online, a.MaxConcurrent, a.Permissions, a.TokenVersion, a.Note)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "更新客服账号失败")
		return
	}
	s.audit(r, "support.agent_update", "support_agent", id, map[string]any{"status": a.Status, "permissions": a.Permissions})
	writeJSON(w, http.StatusOK, a.json())
}

func (s *Server) adminResetSupportAgentPassword(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if !decodeOptional(w, r, &in) {
		return
	}
	pw := strings.TrimSpace(in.Password)
	if pw == "" {
		pw = "Kf" + randToken(8)
	}
	if len(pw) < 8 || len(pw) > 128 {
		writeErr(w, http.StatusBadRequest, "password.invalid", "密码需为 8-128 位")
		return
	}
	hash, err := auth.HashPassword(pw)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "加密密码失败")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE support_agents SET password_hash=$2, token_version=token_version+1, updated_at=now() WHERE id=$1::uuid`, id, hash)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.agent_not_found", "客服账号不存在")
		return
	}
	s.audit(r, "support.agent_reset_password", "support_agent", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "password": pw})
}

func (s *Server) adminDeleteSupportAgent(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "坐席 ID 无效")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `DELETE FROM support_agents WHERE id=$1::uuid`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "support.agent_not_found", "客服账号不存在")
		return
	}
	s.audit(r, "support.agent_delete", "support_agent", id, nil)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) adminListSupportTickets(w http.ResponseWriter, r *http.Request) {
	status := strings.TrimSpace(r.URL.Query().Get("status"))
	where := "TRUE"
	args := []any{}
	if status != "" && (status == "open" || status == "waiting_human" || status == "resolved" || status == "closed") {
		where = "t.status=$1"
		args = append(args, status)
	}
	rows, err := s.DB.Query(r.Context(), `SELECT `+supportTicketSelect+` WHERE `+where+` ORDER BY t.last_message_at DESC LIMIT 80`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取工单失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		if t, err := scanSupportTicket(rows.Scan); err == nil {
			out = append(out, t.json(true))
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}

func (s *Server) adminSupportAudit(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(), `
		SELECT l.id, l.agent_name, COALESCE(l.ticket_id::text,''), COALESCE(l.target_user_id::text,''), COALESCE(u.email,''), l.action, l.reason, l.detail, l.created_at
		FROM support_audit_logs l
		LEFT JOIN users u ON u.id=l.target_user_id
		ORDER BY l.id DESC LIMIT 100`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "读取客服审计日志失败")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id int64
		var agentName, tid, uid, uemail, action, reason string
		var detail json.RawMessage
		var at time.Time
		if rows.Scan(&id, &agentName, &tid, &uid, &uemail, &action, &reason, &detail, &at) == nil {
			var det any
			_ = json.Unmarshal(detail, &det)
			out = append(out, map[string]any{
				"id": id, "agentName": agentName, "ticketId": tid, "targetUserId": uid,
				"targetUserEmail": uemail, "action": action, "reason": reason, "detail": det, "createdAt": at,
			})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out})
}
