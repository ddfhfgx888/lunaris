package httpapi

import (
	"context"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLunarisPolicy(t *testing.T) {
	p := protection{Blocked: "192.0.2.0/24\n2001:db8::1", Words: "Restricted\n受限", Start: 23, End: 5}
	for _, test := range []struct {
		kind, addr, text string
		hour             int
		want             string
	}{
		{"login", "192.0.2.2", "", 2, "network"}, {"register", "2001:db8::1", "", 8, "network"}, {"chat", "::1", "restricted", 6, "content"}, {"payment", "::1", "", 0, "hours"}, {"payment", "::1", "", 5, ""}, {"login", "::1", "", 0, ""},
	} {
		if got := p.reason(test.kind, test.addr, test.text, test.hour); got != test.want {
			t.Fatal(test, got)
		}
	}
	for _, name := range []string{"github", "wechat", "qq"} {
		u, e := url.Parse(oauthProviders[name].authURL(oauthConf{ClientID: "id", ClientSecret: "never"}, "https://example.org/callback", "state", "", "challenge"))
		if e != nil || u.Scheme != "https" || u.Query().Get("state") != "state" || strings.Contains(u.String(), "never") {
			t.Fatal(name, u)
		}
	}
}
func TestLunarisPlatform(t *testing.T) {
	e, admin, smtp := authSetup(t)
	ctx := context.Background()
	call := func(method, path, token string, body any, want int) []byte {
		t.Helper()
		code, data := e.call(method, api5+path, token, body)
		if code != want {
			t.Fatalf("%s %s got %d expected %d %s", method, path, code, want, data)
		}
		return data
	}
	var id string
	if err := e.s.DB.QueryRow(ctx, "UPDATE users SET email_verified_at=now() WHERE email='admin@x.com' RETURNING id").Scan(&id); err != nil {
		t.Fatal(err)
	}
	p := protection{Notices: true, Grants: map[string][]string{id: {"stats"}}}
	call("PUT", "/platform/protection", admin, p, 200)
	e.s.accountNotice(ctx, id, "user.password_change")
	smtp.wait(t, 1)
	plan := jsonOf[map[string]any](call("POST", "/platform/plans", admin, map[string]any{"slug": "notify-test", "name": "Notify", "tier": 1}, 201))
	if _, err := e.s.DB.Exec(ctx, "INSERT INTO subscriptions(user_id,plan_id,starts_at,ends_at) VALUES($1,$2,now(),now()+interval '2 days')", id, plan["id"]); err != nil {
		t.Fatal(err)
	}
	call("PUT", "/me/preferences", admin, map[string]bool{"renewalReminder": false}, 204)
	if e.s.notifyRenewals(ctx) != 0 {
		t.Fatal("opt out ignored")
	}
	call("PUT", "/me/preferences", admin, map[string]bool{"renewalReminder": true}, 204)
	if e.s.notifyRenewals(ctx) != 1 || e.s.notifyRenewals(ctx) != 0 {
		t.Fatal("reminder must be unique")
	}
	smtp.wait(t, 2)
	var ticket string
	if err := e.s.DB.QueryRow(ctx, "INSERT INTO support_tickets(user_id) VALUES ($1) RETURNING id", id).Scan(&ticket); err != nil {
		t.Fatal(err)
	}
	endpointTicket := "/support/tickets/" + ticket + "/escalate"
	for replies := 0; replies < 2; replies++ {
		call("POST", endpointTicket, admin, nil, 409)
		if _, err := e.s.insertSupportMessage(ctx, ticket, "ai", "ai", "Support", "reply", false, nil); err != nil {
			t.Fatal(err)
		}
	}
	call("POST", endpointTicket, admin, nil, 200)
	p.Enabled = true
	p.Words = "blocked"
	call("PUT", "/platform/protection", admin, p, 200)
	call("POST", "/chats/"+id+"/messages", admin, map[string]string{"text": "BLOCKED"}, 403)
	var count int
	if err := e.s.DB.QueryRow(ctx, "SELECT count(*) FROM audit_logs WHERE action='risk.trigger' AND detail->>'reason'='content'").Scan(&count); err != nil || count != 1 {
		t.Fatal("missing risk audit", count, err)
	}

	for _, name := range []string{"github", "wechat", "qq"} {
		b := call("PUT", "/platform/auth-settings/"+name, admin, map[string]any{"enabled": true, "clientId": "testid", "clientSecret": "do-not-disclose"}, 200)
		if strings.Contains(string(b), "do-not-disclose") {
			t.Fatal("secret returned")
		}
		if _, ok := oauthProviders[name].config(ctx, e.s); !ok {
			t.Fatal("missing provider", name)
		}
	}
	call("POST", "/voice/realtime", admin, map[string]string{}, 404)
	dir := t.TempDir()
	t.Setenv("LUNARIS_UPDATE_DIR", dir)
	st := releaseState{Latest: strings.Repeat("f", 40), State: "available", Checked: time.Now().Unix()}
	raw, _ := json.Marshal(st)
	if err := os.WriteFile(filepath.Join(dir, "status.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	call("POST", "/platform/updates", admin, map[string]string{"latest": "stale"}, 409)
	call("POST", "/platform/updates", admin, map[string]string{"latest": st.Latest}, 200)
	call("POST", "/platform/updates", admin, map[string]string{"latest": st.Latest}, 409)
	if readReleaseState(dir).State != "queued" {
		t.Fatal("missing queued request")
	}
	endpoint := "/platform/auth-settings/turnstile"
	call("PUT", endpoint, admin, map[string]any{"siteKey": "test", "secretKey": "secret", "enabled": true}, 200)
	call("PUT", endpoint, admin, map[string]any{"siteKey": "test", "enabled": true, "provider": "recaptcha"}, 400)
	for _, name := range []string{"hcaptcha", "recaptcha", "smartcaptcha"} {
		call("PUT", endpoint, admin, map[string]any{"siteKey": "test", "secretKey": "sensitive", "enabled": true, "provider": name}, 200)
		if b := call("GET", "/auth/turnstile/widget", "", nil, 200); strings.Contains(string(b), "sensitive") || !strings.Contains(string(b), name) {
			t.Fatalf("widget %s", name)
		}
	}
	if _, err := e.s.DB.Exec(ctx, "UPDATE users SET platform_role='ops' WHERE id=$1", id); err != nil {
		t.Fatal(err)
	}
	call("GET", "/platform/stats", admin, nil, 200)
	call("GET", "/platform/users", admin, nil, 403)
	call("PUT", "/platform/protection", admin, p, 403)
}
