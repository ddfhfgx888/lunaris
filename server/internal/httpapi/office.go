package httpapi

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// Office destinations receive aggregate counts only. No chat, ticket, email,
// payment identifiers or authorization material are included.
type officeTarget struct{ kind, endpoint, chat string }

func officeTargets() []officeTarget {
	var out []officeTarget
	for _, kind := range []string{"feishu", "dingtalk", "webhook"} {
		key := "LUNARIS_" + strings.ToUpper(kind) + "_WEBHOOK"
		if kind == "webhook" {
			key = "LUNARIS_OFFICE_WEBHOOK"
		}
		raw := strings.TrimSpace(os.Getenv(key))
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			continue
		}
		if kind == "feishu" && (u.Host != "open.feishu.cn" || !strings.HasPrefix(u.Path, "/open-apis/bot/v2/hook/")) {
			continue
		}
		if kind == "dingtalk" && (u.Host != "oapi.dingtalk.com" || u.Path != "/robot/send" || u.Query().Get("access_token") == "") {
			continue
		}
		out = append(out, officeTarget{kind, raw, ""})
	}
	token, chat := os.Getenv("LUNARIS_TELEGRAM_BOT_TOKEN"), os.Getenv("LUNARIS_TELEGRAM_CHAT_ID")
	if token != "" && chat != "" && !strings.ContainsAny(token, "/?# ") {
		out = append(out, officeTarget{"telegram", "https://api.telegram.org/bot" + token + "/sendMessage", chat})
	}
	return out
}

func (t officeTarget) send(ctx context.Context, client *http.Client, text string) bool {
	payload := map[string]any{"text": text}
	switch t.kind {
	case "telegram":
		payload["chat_id"] = t.chat
	case "feishu":
		payload = map[string]any{"msg_type": "text", "content": payload}
	case "ding-reply":
		payload = map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
	case "dingtalk":
		payload = dingMessage(text, os.Getenv("LUNARIS_PUBLIC_URL"))
		if secret := os.Getenv("LUNARIS_DINGTALK_SECRET"); secret != "" {
			t.endpoint = dingSignedURL(t.endpoint, secret, time.Now())
		}
	}
	b, _ := json.Marshal(payload)
	req, err := http.NewRequestWithContext(ctx, "POST", t.endpoint, bytes.NewReader(b))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	if t.kind == "webhook" {
		return true
	}
	var ack struct {
		Code    *int
		Errcode *int
		OK      bool
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&ack) != nil {
		return false
	}
	switch t.kind {
	case "telegram":
		return ack.OK
	case "dingtalk", "ding-reply":
		return ack.Errcode != nil && *ack.Errcode == 0
	default:
		return ack.Code != nil && *ack.Code == 0
	}
}

func (s *Server) notifyOffice(ctx context.Context) {
	targets := officeTargets()
	if len(targets) == 0 {
		return
	}
	client := netguard.Client(8*time.Second, false)
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	for _, t := range targets {
		s.officeDigest(ctx, time.Now().UTC(), t.kind, func(text string) bool { return t.send(ctx, client, text) })
	}
}

func (s *Server) officeDigest(ctx context.Context, now time.Time, channel string, send func(string) bool) {
	// A short DB lease prevents concurrent workers from sending the same report.
	// Failed deliveries can be retried on a subsequent sweep.
	bucket := now.UTC().Truncate(15 * time.Minute)
	key := "office.digest." + channel
	tag, err := s.DB.Exec(ctx, `INSERT INTO settings(key,value) VALUES($1,jsonb_build_object('period',$2::bigint,'lease',now()+interval '2 min'))
 ON CONFLICT(key) DO UPDATE SET value=EXCLUDED.value
 WHERE (settings.value->>'period')::bigint<$2 OR
 ((settings.value->>'period')::bigint=$2 AND (settings.value->>'lease')::timestamptz<now())`, key, bucket.Unix())
	if err != nil || tag.RowsAffected() == 0 {
		return
	}
	var queue, payments, risk, pending int
	err = s.DB.QueryRow(ctx, `SELECT
 (SELECT count(*) FROM users WHERE status='pending'),
 (SELECT count(*) FROM support_tickets WHERE status='waiting_human' AND assigned_agent_id IS NULL),
 (SELECT count(*) FROM payment_orders WHERE review_reason IS NOT NULL OR status IN ('failed','refunding')),
 (SELECT count(*) FROM audit_logs WHERE action='risk.trigger' AND created_at >= $1::timestamptz-interval '15 min' AND created_at<$1)`, bucket).Scan(&pending, &queue, &payments, &risk)
	if err != nil {
		return
	}
	daily := bucket.Hour() == 0 && bucket.Minute() == 0
	if pending+queue+payments+risk > 0 || daily {
		msg := fmt.Sprintf("Lunaris · %s UTC\n待审核账号 %d 个，待接入人工客服 %d 件，待核对订单 %d 笔，前 15 分钟风控记录 %d 条。", bucket.Format("2006-01-02 15:04"), pending, queue, payments, risk)
		if daily {
			var orders, cents int64
			if s.DB.QueryRow(ctx, `SELECT count(*),COALESCE(sum(paid_cents),0) FROM payment_orders WHERE paid_at >= $1::timestamptz-interval '24 hours' AND paid_at<$1 AND paid_cents>0`, bucket).Scan(&orders, &cents) != nil {
				return
			}
			msg += fmt.Sprintf("\n过去 24 小时收款 %d 笔，实收合计 %d.%02d 元，未扣退款。", orders, cents/100, cents%100)
		}
		if !send(msg) {
			log.Printf("office notification delivery failed for %s, retry after lease expiry", channel)
			return
		}
	}
	_, _ = s.DB.Exec(ctx, `UPDATE settings SET value=value-'lease' WHERE key=$1 AND (value->>'period')::bigint=$2`, key, bucket.Unix())
}

func dingSignedURL(endpoint, secret string, now time.Time) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return ""
	}
	stamp := strconv.FormatInt(now.UnixMilli(), 10)
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(stamp + "\n" + secret))
	q := u.Query()
	q.Set("timestamp", stamp)
	q.Set("sign", base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	u.RawQuery = q.Encode()
	return u.String()
}

func dingMessage(text, site string) map[string]any {
	u, err := url.Parse(site)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return map[string]any{"msgtype": "text", "text": map[string]string{"content": text}}
	}
	base := "https://" + u.Host + "/app/#admin/"
	buttons := []map[string]string{}
	for _, pair := range [][2]string{{"审核账号", "users"}, {"核对订单", "payments"}, {"客服管理", "support"}, {"查看风控", "audit"}} {
		buttons = append(buttons, map[string]string{"title": pair[0], "actionURL": base + pair[1]})
	}
	return map[string]any{"msgtype": "actionCard", "actionCard": map[string]any{
		"title": "Lunaris 运营提醒", "text": "### " + strings.ReplaceAll(text, "\n", "\n\n"), "btnOrientation": "0", "btns": buttons}}
}
