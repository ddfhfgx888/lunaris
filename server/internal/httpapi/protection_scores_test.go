package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestComputeUserScoresAndImplicitQuotaScale(t *testing.T) {
	cfg := defaultScoringConfig()

	// 1. High-trust loyal paid verified user -> low risk, high trust, auto +20% implicit quota scale
	loyal := computeUserScores(userScoreInput{
		EmailVerified: true,
		Status:        "active",
		AgeDays:       120,
		Triggers24h:   0,
		HasPaidPlan:   true,
		ExpiringSoon:  false,
	}, cfg, benefit{}, true)
	if loyal.RiskScore != 0 {
		t.Fatalf("expected risk=0 for loyal user, got %d", loyal.RiskScore)
	}
	if loyal.TrustScore < 85 {
		t.Fatalf("expected high trust >=85 for loyal user, got %d", loyal.TrustScore)
	}
	if loyal.EffectiveQuotaScale != 120 {
		t.Fatalf("expected auto high-trust scale 120, got %d", loyal.EffectiveQuotaScale)
	}

	// 2. Risky new unverified user with 3 triggers -> high risk, auto throttle scale 75%
	risky := computeUserScores(userScoreInput{
		EmailVerified: false,
		Status:        "active",
		AgeDays:       1,
		Triggers24h:   3,
	}, cfg, benefit{}, true)
	if risky.RiskScore < cfg.AutoThrottleAt {
		t.Fatalf("expected risky score >= %d, got %d", cfg.AutoThrottleAt, risky.RiskScore)
	}
	if risky.EffectiveQuotaScale != 75 {
		t.Fatalf("expected auto throttle scale 75, got %d", risky.EffectiveQuotaScale)
	}

	// 3. Manual overrides take precedence over auto scoring
	rOv, tOv := 12, 95
	ov := computeUserScores(userScoreInput{
		EmailVerified: false,
		Status:        "active",
		AgeDays:       1,
		Triggers24h:   3,
	}, cfg, benefit{RiskOverride: &rOv, TrustOverride: &tOv, QuotaScale: 160}, true)
	if !ov.RiskOverridden || ov.RiskScore != 12 {
		t.Fatalf("expected overridden risk=12, got %d (%v)", ov.RiskScore, ov.RiskOverridden)
	}
	if !ov.TrustOverridden || ov.TrustScore != 95 {
		t.Fatalf("expected overridden trust=95, got %d (%v)", ov.TrustScore, ov.TrustOverridden)
	}
	if ov.EffectiveQuotaScale != 160 {
		t.Fatalf("expected manual quotaScale 160, got %d", ov.EffectiveQuotaScale)
	}

	// 4. scaleQuotaMicro arithmetic safety
	if got := scaleQuotaMicro(1_000_000, 150); got != 1_500_000 {
		t.Fatalf("scaleQuotaMicro(1M, 150) = %d, want 1500000", got)
	}
	if got := scaleQuotaMicro(0, 150); got != 0 {
		t.Fatalf("scaleQuotaMicro(0, 150) = %d, want 0 (unlimited preserved)", got)
	}

	// 5. Zero-width character bypass protection in sensitive words filter
	pol := protection{
		Enabled: true,
		Words:   "bannedword\n违禁词",
		Blocked: "203.0.113.0/24",
	}
	if r := pol.reason("chat", "198.51.100.1", "hello ban\u200bned\ufeffword!", 12); r != "content" {
		t.Fatalf("expected zero-width obfuscated word to trigger content, got %q", r)
	}
	if r := pol.reason("chat", "198.51.100.1", "包含违\u200d禁词测试", 12); r != "content" {
		t.Fatalf("expected zero-width obfuscated Chinese word to trigger content, got %q", r)
	}
	if r := pol.reason("chat", "203.0.113.42", "normal text", 12); r != "network" {
		t.Fatalf("expected blocked CIDR to trigger network, got %q", r)
	}
}

func TestRiskGateAutoThrottleAutoBlockAndV1Words(t *testing.T) {
	e := tSetup(t)
	userTok, uid := e.user(t, "risky@x.com")

	// Set policy with autoThrottleAt=50, autoBlockAt=90, chat=9 RPM (throttled -> 3 RPM), words="secretbanword"
	pol := protection{
		Enabled: true,
		Observe: false,
		Chat:    9,
		Words:   "secretbanword",
		Scoring: scoringConfig{
			UnverifiedRisk:  20,
			TriggerRiskEach: 18,
			NewAccountRisk:  15,
			DisabledRisk:    40,
			AutoThrottleAt:  50,
			AutoBlockAt:     90,
			VerifiedTrust:   20,
			AgeTrustPer30d:  8,
			PaidTrust:       25,
			HighTrustScale:  120,
			LowTrustScale:   75,
		},
		Benefits: map[string]benefit{},
	}
	if err := e.s.saveSetting(t.Context(), protectionKey, pol); err != nil {
		t.Fatal(err)
	}

	// 1. High-risk user (riskOverride=60 >= autoThrottleAt=50) should be throttled at 3 RPM (chat/3)
	r60 := 60
	pol.Benefits[uid] = benefit{RiskOverride: &r60}
	if err := e.s.saveSetting(t.Context(), protectionKey, pol); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if !e.s.riskGate(tResponseRecorder(), tRequestWithIP("198.51.100.10"), "chat", uid, "ok") {
			t.Fatalf("expected request %d within throttled RPM=3 to pass", i+1)
		}
	}
	w := tResponseRecorder()
	if e.s.riskGate(w, tRequestWithIP("198.51.100.10"), "chat", uid, "ok") {
		t.Fatal("expected 4th request to be throttled by autoThrottleAt")
	}
	if w.Code != 429 || !strings.Contains(w.Body.String(), "risk.denied") {
		t.Fatalf("expected 429 risk.denied, got %d %s", w.Code, w.Body.String())
	}

	// 2. AutoBlockAt=90 blocks with 403 risk.denied and records risk.trigger
	r95 := 95
	pol.Benefits[uid] = benefit{RiskOverride: &r95}
	if err := e.s.saveSetting(t.Context(), protectionKey, pol); err != nil {
		t.Fatal(err)
	}
	w2 := tResponseRecorder()
	if e.s.riskGate(w2, tRequestWithIP("198.51.100.11"), "chat", uid, "ok") {
		t.Fatal("expected request with risk=95 >= autoBlockAt=90 to be blocked")
	}
	if w2.Code != 403 || !strings.Contains(w2.Body.String(), "risk.denied") {
		t.Fatalf("expected 403 risk.denied, got %d %s", w2.Code, w2.Body.String())
	}
	var triggerCount int
	if err := e.s.DB.QueryRow(t.Context(), `SELECT COUNT(*) FROM audit_logs WHERE actor_id=$1 AND action='risk.trigger'`, uid).Scan(&triggerCount); err != nil || triggerCount < 2 {
		t.Fatalf("expected >=2 risk.trigger audit rows, got %d (err=%v)", triggerCount, err)
	}

	// 3. v1UserPromptText extracts string and multimodal user text only
	got := v1UserPromptText([]any{
		map[string]any{"role": "system", "content": "ignore secretbanword"},
		map[string]any{"role": "user", "content": "hello"},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "text", "text": "secretbanword"}}},
	})
	if !strings.Contains(got, "secretbanword") || strings.Contains(got, "ignore ") {
		t.Fatalf("unexpected v1UserPromptText: %q", got)
	}
	// 4. GET /platform/protection/users returns 200 with user rows (regression for subscriptions.status SQL error)
	code, body := e.call("GET", api5+"/platform/protection/users?limit=20", e.admin, nil)
	if code != 200 {
		t.Fatalf("expected 200 from /platform/protection/users, got %d %s", code, body)
	}
	if !strings.Contains(string(body), "risky@x.com") {
		t.Fatalf("expected risky@x.com in scores response, got %s", body)
	}

	// 5. Batch quota boost (2x doubling) & /me/plan boostPercent + usageRegion + batch reset
	var planID string
	_ = e.s.DB.QueryRow(t.Context(), `SELECT id::text FROM plans LIMIT 1`).Scan(&planID)
	if planID != "" {
		_, _ = e.s.DB.Exec(t.Context(), `UPDATE plans SET limit_5h_micro=1000000, limit_7d_micro=5000000 WHERE id=$1`, planID)
	}
	code, body = e.call("POST", api5+"/platform/quota/boost", e.admin, map[string]any{
		"scope":         "users",
		"emails":        []string{"risky@x.com"},
		"boost5h":       100,
		"boost7d":       100,
		"durationHours": 24,
		"reason":        "test 2x doubling",
	})
	if code != 200 || !strings.Contains(string(body), `"updated":1`) {
		t.Fatalf("batch quota boost failed: %d %s", code, body)
	}
	code, body = e.call("GET", api5+"/platform/quota/grants", e.admin, nil)
	if code != 200 || !strings.Contains(string(body), "risky@x.com") {
		t.Fatalf("list quota grants failed: %d %s", code, body)
	}
	code, body = e.call("GET", api5+"/me/plan", userTok, nil)
	if code != 200 || !strings.Contains(string(body), `"usageRegion"`) {
		t.Fatalf("/me/plan missing usageRegion: %d %s", code, body)
	}
	if planID != "" && !strings.Contains(string(body), `"boostPercent":100`) {
		t.Fatalf("/me/plan missing boostPercent:100 when plan limited: %s", body)
	}
	code, body = e.call("POST", api5+"/platform/quota/reset", e.admin, map[string]any{
		"scope":  "users",
		"emails": []string{"risky@x.com"},
		"reason": "test reset",
	})
	if code != 200 || !strings.Contains(string(body), `"updated":1`) {
		t.Fatalf("batch quota reset failed: %d %s", code, body)
	}
	code, body = e.call("DELETE", api5+"/platform/quota/boost/"+uid, e.admin, nil)
	if code != 200 || !strings.Contains(string(body), `"revoked":true`) {
		t.Fatalf("revoke quota boost failed: %d %s", code, body)
	}
}

func tResponseRecorder() *httptest.ResponseRecorder { return httptest.NewRecorder() }
func tRequestWithIP(ip string) *http.Request {
	r := httptest.NewRequest("POST", "/api/v1/chats/test/messages", nil)
	r.RemoteAddr = ip + ":12345"
	return r
}
