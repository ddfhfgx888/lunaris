package httpapi

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func signEmailWebhook(secret, ts string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(ts))
	mac.Write([]byte("."))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestEmailInboundWebhookSecurityLoopThreadingAndEscalation(t *testing.T) {
	e := tSetup(t)
	secret := "cf-worker-hmac-secret-test"
	t.Setenv("LUNARIS_EMAIL_WEBHOOK_SECRET", secret)

	// Mock Resend API to inspect outbound threaded emails
	var mu sync.Mutex
	var sentMails []map[string]any
	resendMock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		mu.Lock()
		sentMails = append(sentMails, m)
		mu.Unlock()
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"id":"re_test_1"}`))
	}))
	defer resendMock.Close()
	t.Setenv("LUNARIS_RESEND_API_URL", resendMock.URL)
	t.Setenv("LUNARIS_RESEND_API_KEY", "re_test_key")

	postSigned := func(payload map[string]any, tsOverride, sigOverride string) (int, []byte) {
		raw, _ := json.Marshal(payload)
		ts := tsOverride
		if ts == "" {
			ts = strconv.FormatInt(time.Now().Unix(), 10)
		}
		sig := sigOverride
		if sig == "" {
			sig = signEmailWebhook(secret, ts, raw)
		}
		req, _ := http.NewRequest("POST", e.srv.URL+"/api/webhooks/email-inbound", bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Lunaris-Timestamp", ts)
		req.Header.Set("X-Lunaris-Signature", sig)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		return resp.StatusCode, b
	}

	// 1. Invalid signature -> 401
	code, _ := postSigned(map[string]any{"from": "alice@example.com", "subject": "Hi", "text": "Help"}, "", "sha256=deadbeef")
	if code != 401 {
		t.Fatalf("expected 401 for bad signature, got %d", code)
	}
	// 2. Expired timestamp -> 401
	oldTS := strconv.FormatInt(time.Now().Add(-15*time.Minute).Unix(), 10)
	code, _ = postSigned(map[string]any{"from": "alice@example.com", "subject": "Hi", "text": "Help"}, oldTS, "")
	if code != 401 {
		t.Fatalf("expected 401 for expired replay timestamp, got %d", code)
	}

	// 3. Loop prevention: noreply@ & Auto-Submitted
	code, b := postSigned(map[string]any{"from": "noreply@other.com", "subject": "Auto", "text": "hi"}, "", "")
	if code != 200 || !strings.Contains(string(b), `"ignored":true`) {
		t.Fatalf("expected noreply ignored, got %d %s", code, b)
	}
	code, b = postSigned(map[string]any{
		"from": "user@example.com", "subject": "OOO", "text": "Out of office",
		"headers": map[string]string{"Auto-Submitted": "auto-replied"},
	}, "", "")
	if code != 200 || !strings.Contains(string(b), `"ignored":true`) {
		t.Fatalf("expected Auto-Submitted ignored, got %d %s", code, b)
	}

	// 4. Refund email -> structured intent classifies high-confidence need_human -> pending_human + billing queue + confirmation email
	code, b = postSigned(map[string]any{
		"eventId":   "evt-1001",
		"messageId": "<msg-cust-1@example.com>",
		"from":      "Alice <alice@example.com>",
		"to":        "support@lunariscloud.com",
		"subject":   "Duplicate charge refund request",
		"text":      "我被重复扣款了，请帮我退款并转人工客服处理！",
		"attachments": []map[string]any{
			{"filename": "big.zip", "contentType": "application/zip", "size": 9000000, "filtered": true, "reason": "exceeds_5mb_limit"},
		},
	}, "", "")
	if code != 200 {
		t.Fatalf("expected 200 for inbound refund email, got %d %s", code, b)
	}
	var r1 struct {
		TicketID          string `json:"ticketId"`
		TicketNo          int64  `json:"ticketNo"`
		AutomationStatus  string `json:"automationStatus"`
		Queue             string `json:"queue"`
		Escalated         bool   `json:"escalated"`
		OutboundMessageID string `json:"outboundMessageId"`
	}
	if err := json.Unmarshal(b, &r1); err != nil {
		t.Fatal(err)
	}
	if r1.AutomationStatus != "pending_human" || r1.Queue != "billing" || !r1.Escalated {
		t.Fatalf("expected pending_human+billing escalation, got %+v", r1)
	}
	if r1.OutboundMessageID == "" {
		t.Fatalf("expected confirmation email outboundMessageId, got %+v", r1)
	}
	mu.Lock()
	if len(sentMails) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 Resend outbound confirmation email, got %d", len(sentMails))
	}
	hdrs, _ := sentMails[0]["headers"].(map[string]any)
	if hdrs["In-Reply-To"] != "<msg-cust-1@example.com>" {
		mu.Unlock()
		t.Fatalf("expected In-Reply-To=<msg-cust-1@example.com>, got %+v", hdrs)
	}
	if !strings.HasPrefix(sentMails[0]["subject"].(string), "Re: ") {
		mu.Unlock()
		t.Fatalf("expected Re: subject, got %v", sentMails[0]["subject"])
	}
	mu.Unlock()

	// 5. Duplicate Message-ID is idempotent
	code, b = postSigned(map[string]any{
		"messageId": "<msg-cust-1@example.com>",
		"from":      "alice@example.com",
		"subject":   "Duplicate charge refund request",
		"text":      "重复投递",
	}, "", "")
	if code != 200 || !strings.Contains(string(b), `"duplicate":true`) {
		t.Fatalf("expected duplicate:true, got %d %s", code, b)
	}

	// 6. Follow-up email referencing outboundMessageId appends to SAME ticket without triggering AI
	code, b = postSigned(map[string]any{
		"messageId":  "<msg-cust-2@example.com>",
		"inReplyTo":  r1.OutboundMessageID,
		"references": []string{"<msg-cust-1@example.com>", r1.OutboundMessageID},
		"from":       "alice@example.com",
		"subject":    "Re: Duplicate charge refund request",
		"text":       "Here is my order number #ORD-9988.",
	}, "", "")
	if code != 200 {
		t.Fatalf("follow-up failed: %d %s", code, b)
	}
	var r2 struct {
		TicketID    string `json:"ticketId"`
		AITriggered bool   `json:"aiTriggered"`
	}
	_ = json.Unmarshal(b, &r2)
	if r2.TicketID != r1.TicketID || r2.AITriggered {
		t.Fatalf("expected same ticket %s and aiTriggered=false, got %+v", r1.TicketID, r2)
	}
}
