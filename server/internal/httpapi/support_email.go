package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/mail"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/mailer"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// 邮件客服自动化 + Cloudflare Email Worker 入站 Webhook：
//   - 入口：POST /api/webhooks/email-inbound（同步别名 POST /api/v1/webhooks/email-inbound）
//   - 验签：X-Lunaris-Timestamp（±300s 防重放）+ X-Lunaris-Signature: sha256=HMAC-SHA256(secret, timestamp + "." + rawBody)
//   - 防回环：自动忽略 noreply@ / no-reply@ / mailer-daemon@ / postmaster@ / Auto-Submitted / Precedence:bulk|auto_reply / 自身发信地址
//   - 线程串联：按 In-Reply-To / References（辅以主题 [#单号]）匹配同一工单；新建工单默认 automation_status='ai_handling'
//   - 状态机：
//       * human_handling / pending_human -> 仅追加消息并通知人工，不触发 AI
//       * ai_handling -> 结构化意图识别（need_human / intent / confidence / summary）；命中转人工条件 -> pending_human + 分配队列 + 发确认邮件；否则调用 AI 客服结合知识库生成回复并通过 Resend 原线程回信

const emailWebhookReplayWindow = 5 * time.Minute

var ticketNoInSubjectRe = regexp.MustCompile(`\[#(\d{1,10})\]`)

var supportQueueLabels = map[string]string{
	"billing":   "账单与支付",
	"account":   "账号与安全",
	"technical": "技术支持",
	"abuse":     "风控与申诉",
	"sales":     "商务与定制",
	"general":   "常规咨询",
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func validSupportQueue(q string) string {
	q = strings.ToLower(strings.TrimSpace(q))
	if _, ok := supportQueueLabels[q]; ok {
		return q
	}
	return "general"
}

func queueForIntent(intent string) string {
	switch strings.ToLower(strings.TrimSpace(intent)) {
	case "billing", "refund", "payment", "invoice", "subscription":
		return "billing"
	case "account", "login", "password", "security", "mfa", "ban", "account_ban":
		return "account"
	case "technical", "bug", "api", "error", "outage", "sandbox", "desktop", "android":
		return "technical"
	case "abuse", "risk", "appeal", "compliance", "legal", "privacy":
		return "abuse"
	case "sales", "enterprise", "partnership", "pricing":
		return "sales"
	default:
		return "general"
	}
}

func categoryForQueue(queue string) string {
	switch queue {
	case "billing":
		return "billing"
	case "account", "abuse":
		return "account"
	case "technical":
		return "model"
	default:
		return "general"
	}
}

type emailAttachmentMeta struct {
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	URL         string `json:"url,omitempty"`
	StoredInR2  bool   `json:"storedInR2,omitempty"`
	Filtered    bool   `json:"filtered,omitempty"`
	Reason      string `json:"reason,omitempty"`
}

type emailInboundPayload struct {
	EventID     string                `json:"eventId"`
	MessageID   string                `json:"messageId"`
	InReplyTo   string                `json:"inReplyTo"`
	References  []string              `json:"references"`
	From        string                `json:"from"`
	FromName    string                `json:"fromName"`
	To          string                `json:"to"`
	Subject     string                `json:"subject"`
	Text        string                `json:"text"`
	HTML        string                `json:"html"`
	Headers     map[string]string     `json:"headers"`
	Attachments []emailAttachmentMeta `json:"attachments"`
	ReceivedAt  string                `json:"receivedAt"`
}

type emailIntentResult struct {
	NeedHuman  bool    `json:"need_human"`
	Intent     string  `json:"intent"`
	Confidence float64 `json:"confidence"`
	Summary    string  `json:"summary"`
}

func normalizeMessageID(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip surrounding angle brackets for canonical storage/compare, then re-wrap with <>
	s = strings.TrimPrefix(s, "<")
	s = strings.TrimSuffix(s, ">")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return "<" + s + ">"
}

func normalizeReferences(refs []string, extra ...string) []string {
	out := make([]string, 0, len(refs)+len(extra))
	add := func(raw string) {
		for _, part := range strings.Fields(raw) {
			if n := normalizeMessageID(part); n != "" && !slices.Contains(out, n) {
				out = append(out, n)
			}
		}
	}
	for _, r := range refs {
		add(r)
	}
	for _, e := range extra {
		add(e)
	}
	if len(out) > 40 {
		out = out[len(out)-40:]
	}
	return out
}

func parseSenderEmail(raw string) (addr, name string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if a, err := mail.ParseAddress(raw); err == nil {
		return strings.ToLower(strings.TrimSpace(a.Address)), strings.TrimSpace(a.Name)
	}
	return strings.ToLower(raw), ""
}

func shouldIgnoreInboundEmail(fromAddr, supportFrom string, headers map[string]string) string {
	low := strings.ToLower(strings.TrimSpace(fromAddr))
	if low == "" {
		return "empty_sender"
	}
	if supportFrom != "" && low == strings.ToLower(strings.TrimSpace(supportFrom)) {
		return "self_sender"
	}
	local := low
	if i := strings.Index(low, "@"); i > 0 {
		local = low[:i]
	}
	for _, blocked := range []string{"noreply", "no-reply", "donotreply", "do-not-reply", "mailer-daemon", "postmaster", "bounces", "bounce", "auto-reply", "autoreply"} {
		if local == blocked || strings.HasPrefix(local, blocked+"+") || strings.HasPrefix(local, blocked+"-") {
			return "automated_sender:" + blocked
		}
	}
	hdr := func(k string) string {
		for hk, hv := range headers {
			if strings.EqualFold(strings.TrimSpace(hk), k) {
				return strings.ToLower(strings.TrimSpace(hv))
			}
		}
		return ""
	}
	if v := hdr("Auto-Submitted"); v != "" && v != "no" {
		return "auto_submitted:" + v
	}
	if v := hdr("Precedence"); v == "bulk" || v == "junk" || v == "auto_reply" || v == "list" {
		return "precedence:" + v
	}
	if hdr("X-Auto-Response-Suppress") != "" {
		return "x_auto_response_suppress"
	}
	if hdr("X-Lunaris-Auto-Reply") != "" {
		return "self_auto_reply_header"
	}
	return ""
}

func (s *Server) emailWebhookSecret(ctx context.Context, cfg supportSettings) string {
	if cfg.EmailWebhookSecretEnc != "" {
		if sec, ok := s.unseal(cfg.EmailWebhookSecretEnc); ok && strings.TrimSpace(sec) != "" {
			return strings.TrimSpace(sec)
		}
	}
	return strings.TrimSpace(os.Getenv("LUNARIS_EMAIL_WEBHOOK_SECRET"))
}

func (s *Server) supportResendAPIKey(ctx context.Context, cfg supportSettings) string {
	if cfg.ResendAPIKeyEnc != "" {
		if sec, ok := s.unseal(cfg.ResendAPIKeyEnc); ok && strings.TrimSpace(sec) != "" {
			return strings.TrimSpace(sec)
		}
	}
	return strings.TrimSpace(os.Getenv("LUNARIS_RESEND_API_KEY"))
}

func verifyEmailWebhookSignature(secret, tsHeader, sigHeader string, rawBody []byte, now time.Time) error {
	if strings.TrimSpace(secret) == "" {
		return errors.New("webhook secret not configured")
	}
	tsHeader = strings.TrimSpace(tsHeader)
	sigHeader = strings.TrimSpace(sigHeader)
	if tsHeader == "" || sigHeader == "" {
		return errors.New("missing signature or timestamp header")
	}
	ts, err := strconv.ParseInt(tsHeader, 10, 64)
	if err != nil {
		return errors.New("invalid timestamp")
	}
	diff := now.Sub(time.Unix(ts, 0))
	if diff < -emailWebhookReplayWindow || diff > emailWebhookReplayWindow {
		return errors.New("timestamp outside replay window")
	}
	gotHex := strings.TrimPrefix(strings.ToLower(sigHeader), "sha256=")
	gotBytes, err := hex.DecodeString(gotHex)
	if err != nil || len(gotBytes) != sha256.Size {
		return errors.New("malformed signature")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(tsHeader))
	mac.Write([]byte("."))
	mac.Write(rawBody)
	expected := mac.Sum(nil)
	if !hmac.Equal(gotBytes, expected) {
		return errors.New("signature mismatch")
	}
	return nil
}

func ensureReplySubject(subject string, ticketNo int64) string {
	subj := strings.TrimSpace(subject)
	if subj == "" {
		subj = "Lunaris Support"
	}
	tag := fmt.Sprintf("[#%d]", ticketNo)
	if ticketNo > 0 && !strings.Contains(subj, tag) {
		subj = subj + " " + tag
	}
	low := strings.ToLower(subj)
	if !strings.HasPrefix(low, "re:") && !strings.HasPrefix(subj, "回复：") && !strings.HasPrefix(subj, "回复:") {
		subj = "Re: " + subj
	}
	return subj
}

func stripHTMLTagsSimple(s string) string {
	re := regexp.MustCompile(`<[^>]+>`)
	txt := re.ReplaceAllString(s, " ")
	txt = regexp.MustCompile(`[ \t]+`).ReplaceAllString(txt, " ")
	return strings.TrimSpace(txt)
}

func formatInboundEmailBody(text, htmlBody string, atts []emailAttachmentMeta) string {
	body := strings.TrimSpace(text)
	if body == "" && strings.TrimSpace(htmlBody) != "" {
		body = stripHTMLTagsSimple(htmlBody)
	}
	if body == "" {
		body = "（空邮件正文）"
	}
	if len(atts) > 0 {
		var sb strings.Builder
		sb.WriteString(body)
		sb.WriteString("\n\n---\n附件：")
		for _, a := range atts {
			sb.WriteString("\n- ")
			sb.WriteString(a.Filename)
			if a.Size > 0 {
				sb.WriteString(fmt.Sprintf(" (%.1f KB)", float64(a.Size)/1024.0))
			}
			if a.Filtered {
				sb.WriteString(" [已过滤：")
				if a.Reason != "" {
					sb.WriteString(a.Reason)
				} else {
					sb.WriteString("超出大小限制")
				}
				sb.WriteString("]")
			} else if a.URL != "" {
				sb.WriteString(" → " + a.URL)
			}
		}
		body = sb.String()
	}
	return trunc(body, 6000)
}

// ---------- 入站邮件 Webhook (POST /api/webhooks/email-inbound) ----------

func (s *Server) handleEmailInboundWebhook(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	cfg := s.supportCfg(ctx)
	secret := s.emailWebhookSecret(ctx, cfg)
	if secret == "" {
		writeErr(w, http.StatusServiceUnavailable, "email_inbound.unconfigured", "邮件入站 Webhook 密钥未配置")
		return
	}

	raw, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	if err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "无法读取请求体")
		return
	}
	if err := verifyEmailWebhookSignature(secret, r.Header.Get("X-Lunaris-Timestamp"), r.Header.Get("X-Lunaris-Signature"), raw, time.Now()); err != nil {
		writeErr(w, http.StatusUnauthorized, "webhook.invalid_signature", "签名校验失败："+err.Error())
		return
	}

	var in emailInboundPayload
	if err := json.Unmarshal(raw, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "request.invalid", "JSON 格式无效")
		return
	}

	fromAddr, parsedName := parseSenderEmail(in.From)
	if strings.TrimSpace(in.FromName) != "" {
		parsedName = strings.TrimSpace(in.FromName)
	}
	if parsedName == "" {
		parsedName = fromAddr
	}
	if reason := shouldIgnoreInboundEmail(fromAddr, cfg.SupportFromEmail, in.Headers); reason != "" {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "ignored": true, "reason": reason})
		return
	}

	msgID := normalizeMessageID(in.MessageID)
	inReplyTo := normalizeMessageID(in.InReplyTo)
	refs := normalizeReferences(in.References, inReplyTo)

	// 防重放事件去重
	if evID := strings.TrimSpace(in.EventID); evID != "" {
		var inserted string
		_ = s.DB.QueryRow(ctx, `INSERT INTO support_email_webhook_events (event_id, message_id) VALUES ($1,$2) ON CONFLICT (event_id) DO NOTHING RETURNING event_id`, evID, msgID).Scan(&inserted)
		if inserted == "" {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true})
			return
		}
	}
	// Message-ID 幂等去重
	if msgID != "" {
		var dup bool
		if s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM support_messages WHERE email_message_id=$1)`, msgID).Scan(&dup) == nil && dup {
			writeJSON(w, http.StatusOK, map[string]any{"ok": true, "duplicate": true})
			return
		}
	}

	// 按 In-Reply-To / References 匹配已有工单；其次尝试主题 [#ticketNo] + 同发件邮箱匹配
	ticket, err := s.findEmailTicket(ctx, fromAddr, in.Subject, inReplyTo, refs)
	isNewTicket := false
	var userID string
	_ = s.DB.QueryRow(ctx, `SELECT id::text FROM users WHERE lower(email)=$1 LIMIT 1`, fromAddr).Scan(&userID)

	subj := strings.TrimSpace(in.Subject)
	if subj == "" {
		subj = "邮件咨询"
	}
	if ticket == nil {
		isNewTicket = true
		var uidArg any
		if userID != "" {
			uidArg = userID
		}
		allRefs := normalizeReferences(refs, msgID)
		var tid string
		err = s.DB.QueryRow(ctx, `
			INSERT INTO support_tickets (
				user_id, guest_email, guest_name, source, category, subject,
				status, handler_mode, automation_status, queue,
				email_thread_root, email_last_message_id, email_references, email_from, email_to
			)
			VALUES ($1::uuid, $2, $3, 'email', 'general', $4, 'open', 'ai', 'ai_handling', 'general', $5, $5, $6, $2, $7)
			RETURNING id::text`,
			uidArg, fromAddr, parsedName, trunc(subj, 180), msgID, allRefs, strings.TrimSpace(in.To),
		).Scan(&tid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "创建邮件工单失败")
			return
		}
		ticket, err = scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, tid).Scan)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "读取新建工单失败")
			return
		}
	} else {
		// 追加新入站邮件 Message-ID 到线程引用链
		allRefs := normalizeReferences(append(refs, ticket.EmailLastMessageID), msgID)
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET email_last_message_id=CASE WHEN $2<>'' THEN $2 ELSE email_last_message_id END,
			    email_references=(SELECT ARRAY(SELECT DISTINCT x FROM unnest(email_references || $3::text[]) AS x WHERE x <> '')),
			    email_from=CASE WHEN email_from='' THEN $4 ELSE email_from END,
			    updated_at=now()
			WHERE id=$1::uuid`, ticket.ID, msgID, allRefs, fromAddr)
		if msgID != "" {
			ticket.EmailLastMessageID = msgID
		}
	}

	// 落库用户入站消息
	senderType := "guest"
	senderID := fromAddr
	if userID != "" {
		senderType = "user"
		senderID = userID
	}
	bodyText := formatInboundEmailBody(in.Text, in.HTML, in.Attachments)
	userMsg, err := s.insertSupportEmailMessage(ctx, ticket.ID, senderType, senderID, parsedName, bodyText, false, nil, msgID, inReplyTo, refs, in.Attachments)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "写入邮件消息失败")
		return
	}

	autoStatus := effectiveAutomationStatus(ticket.Status, ticket.HandlerMode, ticket.AutomationStatus)

	// 情况 A：工单已是 human_handling / pending_human -> 仅追加消息并通知人工，不触发 AI
	if !isNewTicket && (autoStatus == "human_handling" || autoStatus == "pending_human" || ticket.HandlerMode == "human" || ticket.Status == "waiting_human") {
		if ticket.Status == "resolved" || ticket.Status == "closed" {
			_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET status='waiting_human', automation_status='pending_human', closed_at=NULL, updated_at=now() WHERE id=$1::uuid`, ticket.ID)
			autoStatus = "pending_human"
		}
		s.notifyHumanSupportEmail(ctx, cfg, ticket, "客户回复了人工处理中的邮件工单", bodyText)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":               true,
			"ticketId":         ticket.ID,
			"ticketNo":         ticket.TicketNo,
			"automationStatus": autoStatus,
			"queue":            ticket.Queue,
			"aiTriggered":      false,
			"messageId":        userMsg["id"],
		})
		return
	}

	// 若之前已解决的 AI 工单被用户回信，重新打开进入 ai_handling
	if ticket.Status == "resolved" || ticket.Status == "closed" {
		_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET status='open', handler_mode='ai', automation_status='ai_handling', closed_at=NULL, updated_at=now() WHERE id=$1::uuid`, ticket.ID)
		ticket.Status = "open"
		ticket.HandlerMode = "ai"
		ticket.AutomationStatus = "ai_handling"
	}

	// 情况 B：ai_handling -> 先做结构化意图识别
	intentRes := s.classifySupportEmailIntent(ctx, cfg, subj, bodyText)
	queue := queueForIntent(intentRes.Intent)
	cat := categoryForQueue(queue)
	threshold := cfg.EmailIntentThreshold
	if threshold <= 0 || threshold > 1 {
		threshold = 0.75
	}
	explicitHuman := wantsHumanTransfer(bodyText)
	shouldEscalate := explicitHuman || (intentRes.NeedHuman && intentRes.Confidence >= threshold)

	_, _ = s.DB.Exec(ctx, `
		UPDATE support_tickets
		SET intent=$2, intent_confidence=$3, queue=$4, category=$5,
		    handoff_summary=CASE WHEN $6<>'' THEN $6 ELSE handoff_summary END,
		    updated_at=now()
		WHERE id=$1::uuid`,
		ticket.ID, intentRes.Intent, intentRes.Confidence, queue, cat, intentRes.Summary)
	ticket.Intent = intentRes.Intent
	ticket.IntentConfidence = intentRes.Confidence
	ticket.Queue = queue
	ticket.HandoffSummary = intentRes.Summary

	if shouldEscalate {
		summary := intentRes.Summary
		if summary == "" {
			summary = "邮件客服意图识别触发转人工：" + trunc(bodyText, 120)
		}
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET status='waiting_human', handler_mode='human', automation_status='pending_human',
			    queue=$2, handoff_summary=$3, unread_for_agent=unread_for_agent+1, updated_at=now()
			WHERE id=$1::uuid`, ticket.ID, queue, summary)
		ticket.Status = "waiting_human"
		ticket.HandlerMode = "human"
		ticket.AutomationStatus = "pending_human"

		confirmText := fmt.Sprintf(
			"您好，我们已收到您的邮件（工单 #%d），并已将您的问题分配至「%s」人工客服专席处理。\n\n%s\n\n您可以直接回复本邮件补充更多信息（如订单号、报错截图描述等），人工坐席接入后会第一时间沿本邮件线程与您联系。",
			ticket.TicketNo, supportQueueLabels[queue], cfg.WorkingHoursNote,
		)
		aiMsg, _ := s.insertSupportMessage(ctx, ticket.ID, "ai", "ai", "智能客服", confirmText, false, []supportToolAction{
			{Tool: "escalate_to_human", Label: "意图识别转人工", Summary: fmt.Sprintf("队列：%s（置信度 %.0f%%）", supportQueueLabels[queue], intentRes.Confidence*100), OK: true},
		})
		var sentMID string
		if cfg.EmailAutoReplyEnabled == nil || *cfg.EmailAutoReplyEnabled {
			var sendErr error
			sentMID, sendErr = s.sendSupportThreadEmail(ctx, ticket, "智能客服 · 已转人工", confirmText, msgID)
			if sendErr != nil {
				slog.Warn("邮件转人工确认回信发送失败", "ticket", ticket.ID, "err", sendErr)
			} else if aiMsg != nil && sentMID != "" {
				s.recordOutboundSupportMessageID(ctx, ticket.ID, fmt.Sprint(aiMsg["id"]), sentMID, msgID)
			}
		}
		s.notifyHumanSupportEmail(ctx, cfg, ticket, "新邮件工单已转人工（"+supportQueueLabels[queue]+"）", summary)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                true,
			"ticketId":          ticket.ID,
			"ticketNo":          ticket.TicketNo,
			"automationStatus":  "pending_human",
			"queue":             queue,
			"intent":            intentRes.Intent,
			"confidence":        intentRes.Confidence,
			"summary":           summary,
			"aiTriggered":       false,
			"escalated":         true,
			"outboundMessageId": sentMID,
		})
		return
	}

	// 否则调用现有 AI 客服结合知识库生成回复并通过 Resend 原线程回信
	visitor := supportVisitor{Key: userID, Guest: userID == ""}
	if visitor.Key == "" {
		visitor.Key = "email:" + fromAddr
	}
	aiMsg, _ := s.runSupportAI(ctx, ticket.ID, userID, visitor, bodyText)

	// 同步 AI 执行过程中是否主动调用了 escalate_to_human
	var stNow, hmNow string
	_ = s.DB.QueryRow(ctx, `SELECT status, handler_mode FROM support_tickets WHERE id=$1::uuid`, ticket.ID).Scan(&stNow, &hmNow)
	finalAuto := "ai_handling"
	if stNow == "waiting_human" || hmNow == "human" {
		finalAuto = "pending_human"
	}
	_, _ = s.DB.Exec(ctx, `UPDATE support_tickets SET automation_status=$2, updated_at=now() WHERE id=$1::uuid`, ticket.ID, finalAuto)

	var sentMID string
	if aiMsg != nil && (cfg.EmailAutoReplyEnabled == nil || *cfg.EmailAutoReplyEnabled) {
		replyBody := fmt.Sprint(aiMsg["content"])
		if strings.TrimSpace(replyBody) != "" {
			var sendErr error
			sentMID, sendErr = s.sendSupportThreadEmail(ctx, ticket, "智能客服", replyBody, msgID)
			if sendErr != nil {
				slog.Warn("邮件 AI 自动回信发送失败", "ticket", ticket.ID, "err", sendErr)
			} else if sentMID != "" {
				s.recordOutboundSupportMessageID(ctx, ticket.ID, fmt.Sprint(aiMsg["id"]), sentMID, msgID)
			}
		}
	}
	if finalAuto == "pending_human" {
		s.notifyHumanSupportEmail(ctx, cfg, ticket, "AI 客服处理中主动转交人工", bodyText)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":                true,
		"ticketId":          ticket.ID,
		"ticketNo":          ticket.TicketNo,
		"automationStatus":  finalAuto,
		"queue":             queue,
		"intent":            intentRes.Intent,
		"confidence":        intentRes.Confidence,
		"summary":           intentRes.Summary,
		"aiTriggered":       true,
		"escalated":         finalAuto == "pending_human",
		"outboundMessageId": sentMID,
	})
}

func (s *Server) findEmailTicket(ctx context.Context, fromAddr, subject, inReplyTo string, refs []string) (*supportTicketRow, error) {
	cands := []string{}
	if inReplyTo != "" {
		cands = append(cands, inReplyTo)
	}
	for i := len(refs) - 1; i >= 0; i-- {
		if !slices.Contains(cands, refs[i]) {
			cands = append(cands, refs[i])
		}
	}
	if len(cands) > 0 {
		var tid string
		if s.DB.QueryRow(ctx, `SELECT ticket_id::text FROM support_messages WHERE email_message_id = ANY($1::text[]) ORDER BY created_at DESC LIMIT 1`, cands).Scan(&tid) == nil && tid != "" {
			if t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, tid).Scan); err == nil {
				return t, nil
			}
		}
		if s.DB.QueryRow(ctx, `SELECT id::text FROM support_tickets WHERE email_last_message_id = ANY($1::text[]) OR email_references && $1::text[] ORDER BY last_message_at DESC LIMIT 1`, cands).Scan(&tid) == nil && tid != "" {
			if t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.id=$1::uuid`, tid).Scan); err == nil {
				return t, nil
			}
		}
	}
	// 兜底：若主题含 [#单号] 且发件邮箱匹配该工单用户/访客邮箱
	if m := ticketNoInSubjectRe.FindStringSubmatch(subject); len(m) == 2 {
		if no, err := strconv.ParseInt(m[1], 10, 64); err == nil {
			t, err := scanSupportTicket(s.DB.QueryRow(ctx, `SELECT `+supportTicketSelect+` WHERE t.ticket_no=$1`, no).Scan)
			if err == nil && (strings.EqualFold(t.EmailFrom, fromAddr) || strings.EqualFold(t.GuestEmail, fromAddr) || strings.EqualFold(t.UserEmail, fromAddr)) {
				return t, nil
			}
		}
	}
	return nil, nil
}

func (s *Server) insertSupportEmailMessage(ctx context.Context, ticketID, senderType, senderID, senderName, content string, internalNote bool, actions []supportToolAction, emailMID, inReplyTo string, refs []string, atts []emailAttachmentMeta) (map[string]any, error) {
	if actions == nil {
		actions = []supportToolAction{}
	}
	if refs == nil {
		refs = []string{}
	}
	if atts == nil {
		atts = []emailAttachmentMeta{}
	}
	ab, _ := json.Marshal(actions)
	attb, _ := json.Marshal(atts)
	var id string
	var createdAt time.Time
	err := s.DB.QueryRow(ctx, `
		INSERT INTO support_messages (ticket_id, sender_type, sender_id, sender_name, content, internal_note, tool_actions, email_message_id, email_in_reply_to, email_references, email_attachments)
		VALUES ($1::uuid,$2,$3,$4,$5,$6,$7::jsonb,$8,$9,$10,$11::jsonb)
		RETURNING id::text, created_at`,
		ticketID, senderType, senderID, senderName, content, internalNote, ab, emailMID, inReplyTo, refs, attb).Scan(&id, &createdAt)
	if err != nil {
		return nil, err
	}
	if !internalNote {
		preview := trunc(strings.ReplaceAll(strings.TrimSpace(content), "\n", " "), 120)
		incAgent, incUser := 0, 0
		if senderType == "user" || senderType == "guest" {
			incAgent = 1
		} else if senderType == "ai" || senderType == "agent" {
			incUser = 1
		}
		_, _ = s.DB.Exec(ctx, `
			UPDATE support_tickets
			SET last_message_preview=$2, last_message_at=now(), updated_at=now(),
			    unread_for_agent=unread_for_agent+$3, unread_for_user=unread_for_user+$4
			WHERE id=$1::uuid`, ticketID, preview, incAgent, incUser)
	}
	return map[string]any{
		"id":               id,
		"ticketId":         ticketID,
		"senderType":       senderType,
		"senderId":         senderID,
		"senderName":       senderName,
		"content":          content,
		"internalNote":     internalNote,
		"toolActions":      actions,
		"emailMessageId":   emailMID,
		"emailAttachments": atts,
		"createdAt":        createdAt,
	}, nil
}

// ---------- 结构化意图识别（规则 + LLM JSON 输出） ----------

func heuristicEmailIntent(subject, body string) emailIntentResult {
	low := strings.ToLower(subject + "\n" + body)
	explicitHuman := wantsHumanTransfer(low)
	var res emailIntentResult
	switch {
	case containsAny(low, "退款", "退钱", "扣错了", "重复扣款", "chargeback", "refund", "dispute", "发票", "invoice"):
		res = emailIntentResult{NeedHuman: true, Intent: "refund", Confidence: 0.92, Summary: "涉及退款/账单争议，需人工核查处理：" + trunc(subject, 80)}
	case containsAny(low, "解封", "封号", "申诉", "suspended", "banned", "appeal", "风控误杀", "盗号", "compromised"):
		res = emailIntentResult{NeedHuman: true, Intent: "abuse", Confidence: 0.90, Summary: "涉及账号封禁或安全申诉，需人工审核：" + trunc(subject, 80)}
	case containsAny(low, "企业采购", "商务合作", "定制报价", "enterprise", "partnership"):
		res = emailIntentResult{NeedHuman: true, Intent: "sales", Confidence: 0.85, Summary: "商务合作或企业采购咨询：" + trunc(subject, 80)}
	case containsAny(low, "订单", "付款", "支付", "套餐", "充值", "billing", "payment", "subscription"):
		res = emailIntentResult{NeedHuman: false, Intent: "billing", Confidence: 0.65, Summary: "账单与套餐咨询：" + trunc(subject, 80)}
	case containsAny(low, "登录", "密码", "验证码", "两步验证", "totp", "2fa", "account"):
		res = emailIntentResult{NeedHuman: false, Intent: "account", Confidence: 0.65, Summary: "账号登录或验证咨询：" + trunc(subject, 80)}
	case containsAny(low, "报错", "错误", "bug", "500", "403", "api", "沙箱", "客户端", "崩溃"):
		res = emailIntentResult{NeedHuman: false, Intent: "technical", Confidence: 0.65, Summary: "技术与报错排查：" + trunc(subject, 80)}
	default:
		res = emailIntentResult{NeedHuman: false, Intent: "general", Confidence: 0.60, Summary: trunc(subject+" "+body, 100)}
	}
	if explicitHuman {
		res.NeedHuman = true
		if res.Confidence < 0.98 {
			res.Confidence = 0.98
		}
		if res.Intent == "general" {
			res.Summary = "用户明确要求人工客服介入：" + trunc(subject, 80)
		}
	}
	return res
}

func containsAny(haystack string, needles ...string) bool {
	for _, n := range needles {
		if strings.Contains(haystack, n) {
			return true
		}
	}
	return false
}

func (s *Server) classifySupportEmailIntent(ctx context.Context, cfg supportSettings, subject, body string) emailIntentResult {
	h := heuristicEmailIntent(subject, body)
	// 高确定性的显式转人工 / 退款 / 封号申诉直接命中，零延迟
	if h.NeedHuman && h.Confidence >= 0.90 {
		return h
	}
	routes, mi, _ := s.pickSupportRoutes(ctx, cfg)
	if len(routes) == 0 || mi == nil {
		return h
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	events := make(chan gateway.Event, 16)
	prompt := fmt.Sprintf(`你是邮件客服意图分类器。请分析以下客户邮件，并只输出一个严格 JSON 对象（不要包含 Markdown 代码块或任何解释文字）：
{"need_human": boolean, "intent": "billing|refund|account|technical|abuse|sales|general", "confidence": 0.0-1.0, "summary": "中文1句话摘要"}

判定规则：
- need_human=true 的典型场景：明确要求人工、退款/重复扣款/账单纠纷、账号封禁申诉/盗号、需要人工改密/补发积分/手动改套餐、企业商务定制、情绪非常激动或复杂故障。
- 常规问答、功能使用、模型说明、自助排查等设 need_human=false。

主题：%s
正文：
%s`, trunc(subject, 200), trunc(body, 2000))

	go s.streamRouted(runCtx, routes, func(c routeCand, apiKey string) gateway.Request {
		return gateway.Request{
			BaseURL:   c.BaseURL,
			APIKey:    apiKey,
			Model:     c.Upstream,
			Messages:  []gateway.Message{{Role: "user", Content: prompt}},
			MaxTokens: 250,
		}
	}, events)

	var sb strings.Builder
	for ev := range events {
		sb.WriteString(ev.Text)
	}
	raw := strings.TrimSpace(sb.String())
	if i := strings.LastIndex(raw, "</think>"); i >= 0 {
		raw = strings.TrimSpace(raw[i+len("</think>"):])
	}
	if start, end := strings.Index(raw, "{"), strings.LastIndex(raw, "}"); start >= 0 && end > start {
		var parsed emailIntentResult
		if json.Unmarshal([]byte(raw[start:end+1]), &parsed) == nil && parsed.Intent != "" {
			if parsed.Confidence < 0 {
				parsed.Confidence = 0
			}
			if parsed.Confidence > 1 {
				parsed.Confidence = 1
			}
			if strings.TrimSpace(parsed.Summary) == "" {
				parsed.Summary = h.Summary
			}
			return parsed
		}
	}
	return h
}

// ---------- 出站线程回信（支持 Resend REST API 与 Resend/通用 SMTP） ----------

func (s *Server) sendSupportThreadEmail(ctx context.Context, ticket *supportTicketRow, senderLabel, replyText, inReplyToOverride string) (string, error) {
	if ticket == nil {
		return "", errors.New("nil ticket")
	}
	toAddr := strings.TrimSpace(ticket.EmailFrom)
	if toAddr == "" {
		toAddr = strings.TrimSpace(ticket.GuestEmail)
	}
	if toAddr == "" {
		toAddr = strings.TrimSpace(ticket.UserEmail)
	}
	if toAddr == "" {
		return "", errors.New("missing recipient email")
	}

	cfg := s.supportCfg(ctx)
	fromAddr := strings.TrimSpace(cfg.SupportFromEmail)
	if fromAddr == "" {
		fromAddr = "support@lunariscloud.com"
	}
	fromName := strings.TrimSpace(cfg.SupportFromName)
	brandName, _ := s.brandConfig(ctx)["name"].(string)
	if brandName == "" {
		brandName = "Lunaris"
	}
	if fromName == "" {
		fromName = brandName + " Support"
	}

	// 读取完整 References 链
	var dbRefs []string
	var lastMID string
	_ = s.DB.QueryRow(ctx, `SELECT email_references, email_last_message_id FROM support_tickets WHERE id=$1::uuid`, ticket.ID).Scan(&dbRefs, &lastMID)
	inReplyTo := normalizeMessageID(inReplyToOverride)
	if inReplyTo == "" {
		inReplyTo = normalizeMessageID(lastMID)
	}
	refs := normalizeReferences(dbRefs, inReplyTo)
	subject := ensureReplySubject(ticket.Subject, ticket.TicketNo)
	queueLabel := supportQueueLabels[validSupportQueue(ticket.Queue)]
	htmlBody := supportThreadMailHTML(brandName, ticket.TicketNo, subject, senderLabel, queueLabel, replyText, "")
	outMID := "<support-" + ticket.ID + "-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "@" + emailDomainOf(fromAddr) + ">"

	// 1. 优先支持 Resend REST API（若配置了 ResendAPIKey 或 LUNARIS_RESEND_API_KEY）
	if resendKey := s.supportResendAPIKey(ctx, cfg); resendKey != "" {
		headers := map[string]string{
			"Message-ID":           outMID,
			"X-Lunaris-Auto-Reply": "1",
		}
		if inReplyTo != "" {
			headers["In-Reply-To"] = inReplyTo
		}
		if len(refs) > 0 {
			headers["References"] = strings.Join(refs, " ")
		}
		payload := map[string]any{
			"from":     (&mail.Address{Name: fromName, Address: fromAddr}).String(),
			"to":       []string{toAddr},
			"reply_to": fromAddr,
			"subject":  subject,
			"text":     replyText,
			"html":     htmlBody,
			"headers":  headers,
		}
		raw, _ := json.Marshal(payload)
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, envOr("LUNARIS_RESEND_API_URL", "https://api.resend.com/emails"), bytes.NewReader(raw))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+resendKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := netguard.Client(15*time.Second, s.AllowPrivateNet).Do(req)
		if err != nil {
			return "", err
		}
		defer resp.Body.Close()
		respRaw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return "", fmt.Errorf("Resend API 返回 HTTP %d: %s", resp.StatusCode, string(respRaw))
		}
		return outMID, nil
	}

	// 2. 复用平台既有 SMTP 发信配置（支持 Resend SMTP / 任意 SMTP）
	mcfg, _, ok := s.emailCfg(ctx)
	if !ok {
		return "", errMailDisabled
	}
	msg := mailer.Message{
		To:          toAddr,
		Subject:     subject,
		Text:        replyText,
		HTML:        htmlBody,
		FromAddress: fromAddr,
		FromName:    fromName,
		ReplyTo:     fromAddr,
		MessageID:   outMID,
		InReplyTo:   inReplyTo,
		References:  refs,
		Headers:     map[string]string{"X-Lunaris-Auto-Reply": "1"},
	}
	return mailer.SendWithID(ctx, mcfg, msg, s.mailDial)
}

func (s *Server) recordOutboundSupportMessageID(ctx context.Context, ticketID, msgUUID, outMID, inReplyTo string) {
	outMID = normalizeMessageID(outMID)
	if outMID == "" {
		return
	}
	if uuidRe.MatchString(msgUUID) {
		_, _ = s.DB.Exec(ctx, `UPDATE support_messages SET email_message_id=$2, email_in_reply_to=$3 WHERE id=$1::uuid`, msgUUID, outMID, normalizeMessageID(inReplyTo))
	}
	_, _ = s.DB.Exec(ctx, `
		UPDATE support_tickets
		SET email_last_message_id=$2,
		    email_references=(SELECT ARRAY(SELECT DISTINCT x FROM unnest(email_references || ARRAY[$2]::text[]) AS x WHERE x <> '')),
		    updated_at=now()
		WHERE id=$1::uuid`, ticketID, outMID)
}

func (s *Server) notifyHumanSupportEmail(ctx context.Context, cfg supportSettings, ticket *supportTicketRow, title, detail string) {
	to := strings.TrimSpace(cfg.EmailHumanNotifyTo)
	if to == "" || ticket == nil {
		return
	}
	brandName, _ := s.brandConfig(ctx)["name"].(string)
	if brandName == "" {
		brandName = "Lunaris"
	}
	subj := fmt.Sprintf("[%s 客服待接管] #%d %s", brandName, ticket.TicketNo, title)
	text := fmt.Sprintf("工单 #%d（队列：%s）\n客户：%s\n主题：%s\n摘要：%s\n", ticket.TicketNo, supportQueueLabels[validSupportQueue(ticket.Queue)], ticket.EmailFrom, ticket.Subject, trunc(detail, 500))
	body := `<p style="margin:0 0 12px 0"><strong>工单号：</strong>#` + strconv.FormatInt(ticket.TicketNo, 10) + `</p>` +
		`<p style="margin:0 0 12px 0"><strong>分配队列：</strong>` + htmlEsc(supportQueueLabels[validSupportQueue(ticket.Queue)]) + `</p>` +
		`<p style="margin:0 0 12px 0"><strong>发件客户：</strong>` + htmlEsc(ticket.EmailFrom) + `</p>` +
		`<div style="padding:14px 16px;border-radius:12px;background:#FAF8F4;border:1px solid #EAE5DC;white-space:pre-wrap">` + htmlEsc(trunc(detail, 800)) + `</div>`
	s.enqueueMail("support:notify", mailer.Message{
		To:          to,
		Subject:     subj,
		Text:        text,
		HTML:        mailHTMLWithOpts(brandName, title, body, "人工客服待接入", "请登录 Lunaris 客服专管工作台及时处理该邮件工单。"),
		FromAddress: cfg.SupportFromEmail,
		FromName:    cfg.SupportFromName,
	})
}

func emailDomainOf(addr string) string {
	if i := strings.LastIndex(addr, "@"); i >= 0 && i+1 < len(addr) {
		return addr[i+1:]
	}
	return "lunariscloud.com"
}
