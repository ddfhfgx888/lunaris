package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHostedSitesLifecycleAndDistributedNodes(t *testing.T) {
	e := tSetup(t)
	adminTok := e.admin
	userTok, _ := e.user(t, "siteowner@x.com")

	// 1. Register a remote distributed hosting node and verify HMAC push on publish
	var mu sync.Mutex
	var received []string
	var lastSig string
	nodeSecret := "dist-node-secret-999"
	remoteNode := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte(nodeSecret))
		mac.Write(raw)
		want := "sha256=" + hex.EncodeToString(mac.Sum(nil))
		mu.Lock()
		lastSig = r.Header.Get("X-Lunaris-Site-Signature")
		var payload struct{ Action string }
		_ = json.Unmarshal(raw, &payload)
		received = append(received, payload.Action)
		mu.Unlock()
		if r.Header.Get("X-Lunaris-Site-Signature") != want {
			http.Error(w, "bad sig", 401)
			return
		}
		w.WriteHeader(200)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer remoteNode.Close()

	code, b := e.call("POST", api5+"/platform/sites/nodes", adminTok, map[string]any{
		"name":           "Edge Tokyo",
		"region":         "ap-northeast-1",
		"publicBaseUrl":  "https://jp-edge.lunariscloud.com/s",
		"deployEndpoint": remoteNode.URL,
		"apiSecret":      nodeSecret,
		"isDefault":      true,
		"weight":         100,
	})
	if code != 201 {
		t.Fatalf("create node: %d %s", code, b)
	}
	nodeID := jsonOf[struct{ ID string }](b).ID

	// Test remote node connectivity
	code, b = e.call("POST", api5+"/platform/sites/nodes/"+nodeID+"/test", adminTok, nil)
	if code != 200 || !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("test node: %d %s", code, b)
	}

	// 2. User publishes a site with visibility=users shared to a specific email
	code, b = e.call("POST", api5+"/sites", userTok, map[string]any{
		"title":      "Demo Landing",
		"slug":       "demo-landing-1",
		"runtime":    "html",
		"content":    "<!doctype html><html><body><h1>Hello Hosted Lunaris</h1></body></html>",
		"visibility": "users",
		"published":  true,
		"nodeId":     nodeID,
		"shares":     []map[string]any{{"targetType": "email", "targetValue": "friend@test.local", "role": "viewer"}},
	})
	if code != 201 {
		t.Fatalf("create site: %d %s", code, b)
	}
	var created struct {
		Site hostedSiteView `json:"site"`
	}
	if err := json.Unmarshal(b, &created); err != nil {
		t.Fatal(err)
	}
	if created.Site.URL != "https://jp-edge.lunariscloud.com/s/demo-landing-1" {
		t.Fatalf("unexpected url: %s", created.Site.URL)
	}
	if len(created.Site.Shares) != 1 || created.Site.Shares[0].TargetValue != "friend@test.local" {
		t.Fatalf("unexpected shares: %+v", created.Site.Shares)
	}
	mu.Lock()
	if !strings.HasPrefix(lastSig, "sha256=") || len(received) < 2 {
		mu.Unlock()
		t.Fatalf("expected remote node webhook push, got sig=%q actions=%v", lastSig, received)
	}
	mu.Unlock()

	// 3. Unauthenticated request to visibility=users must be rejected (403)
	resp, err := http.Get(e.srv.URL + "/s/demo-landing-1")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("expected 403 for unshared visitor, got %d", resp.StatusCode)
	}

	// 4. Shared user (friend@test.local) can view & list it under scope=shared
	friendTok, _ := e.user(t, "friend@test.local")
	req, _ := http.NewRequest("GET", e.srv.URL+"/s/demo-landing-1", nil)
	req.Header.Set("Authorization", "Bearer "+friendTok)
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	bodyBytes, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if resp2.StatusCode != 200 || !strings.Contains(string(bodyBytes), "Hello Hosted Lunaris") {
		t.Fatalf("shared user view failed: %d %s", resp2.StatusCode, bodyBytes)
	}
	if !strings.Contains(resp2.Header.Get("Content-Security-Policy"), "sandbox ") || strings.Contains(resp2.Header.Get("Content-Security-Policy"), "allow-same-origin") {
		t.Fatalf("expected strict sandbox CSP without allow-same-origin, got %q", resp2.Header.Get("Content-Security-Policy"))
	}

	code, b = e.call("GET", api5+"/sites?scope=shared", friendTok, nil)
	if code != 200 || !strings.Contains(string(b), "demo-landing-1") {
		t.Fatalf("friend shared list missing site: %d %s", code, b)
	}

	// 5. Switch to visibility=link -> public access via /s/demo-landing-1 succeeds
	code, b = e.call("PATCH", api5+"/sites/"+created.Site.ID, userTok, map[string]any{"visibility": "link"})
	if code != 200 {
		t.Fatalf("patch visibility: %d %s", code, b)
	}
	resp3, err := http.Get(e.srv.URL + "/s/demo-landing-1")
	if err != nil {
		t.Fatal(err)
	}
	resp3.Body.Close()
	if resp3.StatusCode != 200 {
		t.Fatalf("expected 200 for link-visible site, got %d", resp3.StatusCode)
	}

	// 6. Delete site -> remote node receives delete action
	code, _ = e.call("DELETE", api5+"/sites/"+created.Site.ID, userTok, nil)
	if code != 200 {
		t.Fatalf("delete site: %d", code)
	}
	mu.Lock()
	lastAct := received[len(received)-1]
	mu.Unlock()
	if lastAct != "delete" {
		t.Fatalf("expected delete webhook on remote node, got %v", received)
	}
}
