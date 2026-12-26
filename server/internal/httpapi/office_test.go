package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOfficeFormats(t *testing.T) {
	t.Setenv("LUNARIS_PUBLIC_URL", "")
	t.Setenv("LUNARIS_DINGTALK_SECRET", "")
	for _, tc := range []struct{ kind, field, ack string }{{"feishu", "content", `{"code":0}`}, {"dingtalk", "text", `{"errcode":0}`}, {"telegram", "chat_id", `{"ok":true}`}, {"webhook", "text", ""}} {
		t.Run(tc.kind, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data map[string]any
				if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&data) != nil || data[tc.field] == nil {
					t.Error("missing payload")
				}
				_, _ = w.Write([]byte(tc.ack))
			}))
			defer srv.Close()
			target := officeTarget{tc.kind, srv.URL, "test"}
			if !target.send(context.Background(), srv.Client(), "Lunaris") {
				t.Fatal(tc.kind)
			}
		})
	}
}
func TestOfficeDigest(t *testing.T) {
	e := tSetup(t)
	ctx := context.Background()
	day := time.Now().UTC().Truncate(24 * time.Hour)
	sent := 0
	deliver := func(text string) bool {
		sent++
		if !strings.Contains(text, "Lunaris") || strings.Contains(text, "@") {
			t.Error(text)
		}
		return true
	}
	for range 2 {
		e.s.officeDigest(ctx, day, "test", deliver)
	}
	if sent != 1 {
		t.Fatalf("daily digest count %d", sent)
	}
	if _, err := e.s.DB.Exec(ctx, "INSERT INTO support_tickets(subject,status) VALUES('test@example.invalid','waiting_human')"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		e.s.officeDigest(ctx, day.Add(time.Hour), "test", deliver)
	}
	if sent != 2 {
		t.Fatalf("alert count %d", sent)
	}
}

func TestDingCard(t *testing.T) {
	t.Setenv("LUNARIS_PUBLIC_URL", "https://demo.example")
	t.Setenv("LUNARIS_DINGTALK_SECRET", "SEC-demo")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var card struct {
			Msgtype    string
			ActionCard struct{ Btns []struct{ ActionURL string } }
		}
		if json.NewDecoder(r.Body).Decode(&card) != nil || card.Msgtype != "actionCard" || len(card.ActionCard.Btns) != 4 || card.ActionCard.Btns[0].ActionURL != "https://demo.example/app/#admin/users" {
			t.Error("bad card")
		}
		if r.URL.Query().Get("sign") == "" || r.URL.Query().Get("timestamp") == "" || r.URL.Query().Get("access_token") != "demo" || strings.Contains(r.URL.String(), "SEC-demo") {
			t.Error("bad signed URL")
		}
		_, _ = w.Write([]byte(`{"errcode":0}`))
	}))
	defer srv.Close()
	if !(officeTarget{"dingtalk", srv.URL + "?access_token=demo", ""}).send(context.Background(), srv.Client(), "Lunaris") {
		t.Fatal("delivery failed")
	}
}
