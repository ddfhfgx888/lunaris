package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

func officeCode(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
func officeHash(s string) string {
	digest := sha256.Sum256([]byte(s))
	return hex.EncodeToString(digest[:])
}
func officeEnabled(channel string) bool {
	switch channel {
	case "dingtalk":
		return os.Getenv("LUNARIS_DINGTALK_APP_SECRET") != "" && os.Getenv("LUNARIS_DINGTALK_CORP_ID") != ""
	}
	return false
}

func (s *Server) myOffice(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	ch := r.URL.Query().Get("channel")
	if ch == "" {
		ch = "dingtalk"
	}
	if ch != "dingtalk" {
		w.WriteHeader(400)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "DELETE" {
		if _, err := s.DB.Exec(ctx, "DELETE FROM office_links WHERE user_id=$1 AND channel=$2", uid, ch); err != nil {
			w.WriteHeader(500)
			return
		}
		s.audit(r, "office.unlink", "user", uid, ch)
		w.WriteHeader(204)
		return
	}
	var linked bool
	if err := s.DB.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM office_links WHERE user_id=$1 AND channel=$2 AND identity IS NOT NULL)", uid, ch).Scan(&linked); err != nil {
		w.WriteHeader(500)
		return
	}
	res := map[string]any{"enabled": officeEnabled(ch), "linked": linked}
	if r.Method == "POST" {
		if !officeEnabled(ch) || linked {
			w.WriteHeader(409)
			return
		}
		if ok, _ := s.limiter.allow("office-code:"+uid, 5); !ok {
			w.WriteHeader(429)
			return
		}
		code := officeCode(8)
		tag, err := s.DB.Exec(ctx, `INSERT INTO office_links(user_id,channel,challenge,expires_at) VALUES($1,$2,$3,now()+interval '5 minutes')
 ON CONFLICT(user_id,channel) DO UPDATE SET challenge=EXCLUDED.challenge,expires_at=EXCLUDED.expires_at WHERE office_links.identity IS NULL`, uid, ch, officeHash(code))
		if err != nil || tag.RowsAffected() != 1 {
			w.WriteHeader(409)
			return
		}
		res["code"] = code
	}
	writeJSON(w, 200, res)
}

func (s *Server) officeAllows(ctx context.Context, uid, perm string) bool {
	var role string
	if s.DB.QueryRow(ctx, "SELECT platform_role FROM users WHERE id=$1 AND status='active'", uid).Scan(&role) != nil {
		return false
	}
	var p protection
	return role == "admin" || role == "ops" && s.loadSetting(ctx, protectionKey, &p) && slices.Contains(p.Grants[uid], perm)
}

type officeReview struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

func (s *Server) pendingReviews(ctx context.Context, uid string) ([]officeReview, error) {
	rows, err := s.DB.Query(ctx, `SELECT id,email FROM users WHERE status='pending' AND platform_role='' ORDER BY created_at,id LIMIT 10`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []officeReview{}
	var ids []string
	for rows.Next() {
		var id, email string
		if err := rows.Scan(&id, &email); err != nil {
			return nil, err
		}
		ids = append(ids, id)
		items = append(items, officeReview{email, officeCode(6)})
	}
	if rows.Err() != nil {
		return nil, rows.Err()
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "DELETE FROM office_decisions WHERE expires_at<=now()"); err != nil {
		return nil, err
	}
	for i, id := range ids {
		if _, err = tx.Exec(ctx, "INSERT INTO office_decisions(code,actor,target) VALUES($1,$2,$3)", items[i].Code, uid, id); err != nil {
			return nil, err
		}
	}
	return items, tx.Commit(ctx)
}

func (s *Server) decideReview(r *http.Request, uid, code, decision, source string) bool {
	ctx := r.Context()
	if !s.officeAllows(ctx, uid, "review") || len(code) != 12 || decision != "active" && decision != "disabled" {
		return false
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false
	}
	defer tx.Rollback(ctx)
	var id string
	// Only one decision wins, including concurrent requests from different reviewers.
	err = tx.QueryRow(ctx, `UPDATE users SET status=$3 WHERE status='pending' AND platform_role='' AND id<>$2
 AND id=(SELECT target FROM office_decisions WHERE code=$1 AND actor=$2 AND expires_at>now()) RETURNING id`, code, uid, decision).Scan(&id)
	if err != nil {
		return false
	}
	if decision == "disabled" {
		if _, err = revokeLogins(ctx, tx, id); err != nil {
			return false
		}
	}
	if _, err = tx.Exec(ctx, "DELETE FROM office_decisions WHERE target=$1", id); err != nil {
		return false
	}
	if _, err = tx.Exec(ctx, `INSERT INTO audit_logs(actor_id,action,target_type,target_id,detail,ip)
 VALUES($1,'office.review','user',$2,jsonb_build_object('status',$3::text,'source',$4::text),$5)`, uid, id, decision, source, clientIP(r)); err != nil {
		return false
	}
	if tx.Commit(ctx) != nil {
		return false
	}
	if decision == "disabled" {
		s.cutUser(id, "账号已停用")
	}
	s.accountNotice(ctx, id, "status."+decision)
	return true
}

func (s *Server) officeReviews(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	if !s.officeAllows(r.Context(), uid, "review") {
		w.WriteHeader(403)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == "GET" {
		items, err := s.pendingReviews(r.Context(), uid)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		writeJSON(w, 200, items)
		return
	}
	var in struct {
		Code   string `json:"code"`
		Status string `json:"status"`
	}
	if !decode(w, r, &in) {
		return
	}
	if !s.decideReview(r, uid, in.Code, in.Status, "web") {
		w.WriteHeader(409)
		return
	}
	w.WriteHeader(204)
}

func (s *Server) officeCommand(r *http.Request, ch, identity, text string) string {
	ctx := r.Context()
	args := strings.Fields(text)
	var uid string
	if len(args) == 2 && args[0] == "绑定" {
		err := s.DB.QueryRow(ctx, `UPDATE office_links SET identity=$1,challenge=NULL,expires_at=NULL WHERE channel=$2 AND identity IS NULL
 AND challenge=$3 AND expires_at>now() RETURNING user_id`, identity, ch, officeHash(args[1])).Scan(&uid)
		if err != nil {
			return "绑定失败，请在账号与安全中重新获取绑定码。"
		}
		s.auditUser(r, uid, "office.link", "user", uid, ch)
		return "已绑定。发送 额度、待办、客服 或 帮助。"
	}
	if s.DB.QueryRow(ctx, `SELECT l.user_id FROM office_links l JOIN users u ON l.user_id=u.id WHERE l.channel=$1 AND l.identity=$2 AND u.status='active'`, ch, identity).Scan(&uid) != nil {
		return "请在 Lunaris 的账号与安全中获取绑定码。"
	}
	if len(args) == 2 && (args[0] == "通过" || args[0] == "拒绝") {
		status := "active"
		if args[0] == "拒绝" {
			status = "disabled"
		}
		if s.decideReview(r, uid, args[1], status, ch) {
			return "审核完成。"
		}
		return "无权限、已处理或审批码过期，请重新查看待办。"
	}
	switch strings.TrimSpace(text) {
	case "额度":
		q := s.quotaOf(ctx, uid, s.planGate(ctx, uid, ""))
		usage := func(w windowStat) string {
			if w.LimitMicro <= 0 {
				return "未设上限"
			}
			return fmt.Sprintf("已用 %.1f%%", 100*float64(w.UsedMicro)/float64(w.LimitMicro))
		}
		return "个人额度 · 5 小时 " + usage(q.W5) + "，7 天 " + usage(q.W7)
	case "待办":
		if !s.officeAllows(ctx, uid, "review") {
			return "没有账号审核权限。"
		}
		items, err := s.pendingReviews(ctx, uid)
		if err != nil {
			return "暂时无法读取待办。"
		}
		if len(items) == 0 {
			return "没有待审核的账号。"
		}
		var b strings.Builder
		b.WriteString("回复 通过 或 拒绝，后接空格和审批码。10 分钟内有效。")
		for _, v := range items {
			fmt.Fprintf(&b, "\n%s · %s", v.Email, v.Code)
		}
		return b.String()
	case "客服":
		if base := officeSite(); base != "" {
			return base + "/app/support-desk"
		}
	case "财报":
		if !s.officeAllows(ctx, uid, "finance") {
			return "没有查看财报的权限。"
		}
		var n, total int64
		if s.DB.QueryRow(ctx, "SELECT count(*),coalesce(sum(paid_cents),0) FROM payment_orders WHERE paid_at>=now()-interval '24 hours' AND paid_cents>0").Scan(&n, &total) == nil {
			return fmt.Sprintf("24 小时收款 %d 笔，合计 %d.%02d 元，未扣退款。", n, total/100, total%100)
		}
	}
	return "可用命令：额度、待办、通过 审批码、拒绝 审批码、财报、客服。权限由 Lunaris 账号决定。"
}

func officeSite() string {
	u, err := url.Parse(os.Getenv("LUNARIS_PUBLIC_URL"))
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return ""
	}
	return "https://" + u.Host
}
func (s *Server) firstOfficeMessage(ctx context.Context, ch, id string) bool {
	if id == "" || len(id) > 512 {
		return false
	}
	_, _ = s.DB.Exec(ctx, "DELETE FROM office_messages WHERE received_at<now()-interval '24 hours'")
	tag, err := s.DB.Exec(ctx, "INSERT INTO office_messages(channel,message_id) VALUES($1,$2) ON CONFLICT DO NOTHING", ch, id)
	return err == nil && tag.RowsAffected() == 1
}
func (s *Server) dingInbound(w http.ResponseWriter, r *http.Request) {
	stamp := r.Header.Get("timestamp")
	ms, err := strconv.ParseInt(stamp, 10, 64)
	secret := os.Getenv("LUNARIS_DINGTALK_APP_SECRET")
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(stamp + "\n" + secret))
	sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	now := time.Now().UnixMilli()
	if !officeEnabled("dingtalk") || err != nil || ms < now-5*60000 || ms > now+5*60000 || !hmac.Equal([]byte(sig), []byte(r.Header.Get("sign"))) {
		w.WriteHeader(403)
		return
	}
	var msg struct {
		MsgID, Msgtype, ConversationType, SenderCorpID, SenderStaffID, SessionWebhook string
		Text                                                                          struct{ Content string }
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 65536)).Decode(&msg) != nil || msg.ConversationType != "1" || msg.Msgtype != "text" || msg.SenderCorpID != os.Getenv("LUNARIS_DINGTALK_CORP_ID") || msg.SenderStaffID == "" {
		w.WriteHeader(400)
		return
	}
	u, e := url.Parse(msg.SessionWebhook)
	if e != nil || u.Scheme != "https" || u.Host != "oapi.dingtalk.com" || u.User != nil || u.Path != "/robot/sendBySession" || u.Query().Get("session") == "" {
		w.WriteHeader(400)
		return
	}
	if s.firstOfficeMessage(r.Context(), "dingtalk", msg.MsgID) {
		reply := s.officeCommand(r, "dingtalk", msg.SenderCorpID+"/"+msg.SenderStaffID, msg.Text.Content)
		client := netguard.Client(4*time.Second, false)
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		target := officeTarget{"ding-reply", u.String(), ""}
		if !target.send(r.Context(), client, reply) {
			w.WriteHeader(502)
			return
		}
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}
