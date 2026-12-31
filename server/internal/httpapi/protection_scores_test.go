package httpapi

import "testing"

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
