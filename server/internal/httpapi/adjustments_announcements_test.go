package httpapi

import (
	"testing"
	"time"
)

func TestModelAdjustmentMatchingAndBadges(t *testing.T) {
	half := 0.5
	free := 0.0
	maxTotal := 10
	maxUser := 2
	now := time.Now()
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	a := modelAdjustment{
		Name:           "Gemini 5折",
		Enabled:        true,
		ModelSlugs:     []string{"gemini-4-neon", "gemini-3.8-flash"},
		PlanIDs:        []string{"11111111-1111-1111-1111-111111111111"},
		Efforts:        []string{"low", "medium"},
		AccessMode:     "allow",
		DiscountRate:   &half,
		StartsAt:       &past,
		EndsAt:         &future,
		MaxTotalUses:   &maxTotal,
		MaxUsesPerUser: &maxUser,
		UsedCount:      3,
		UserUsedCount:  1,
	}
	if a.effectiveBadge() != "特价 5折" {
		t.Fatalf("unexpected badge: %q", a.effectiveBadge())
	}
	if !a.activeForUser(now) {
		t.Fatal("expected activeForUser=true")
	}
	if !a.matches("11111111-1111-1111-1111-111111111111", "u1", "gemini-4-neon", "low", false) {
		t.Fatal("expected match for gemini-4-neon low")
	}
	if a.matches("11111111-1111-1111-1111-111111111111", "u1", "gemini-4-neon", "high", false) {
		t.Fatal("did not expect match for effort=high")
	}
	if !a.matches("11111111-1111-1111-1111-111111111111", "u1", "gemini-4-neon", "", true) {
		t.Fatal("expected match when ignoreEffort=true")
	}
	a.UserUsedCount = 2
	if a.activeForUser(now) {
		t.Fatal("expected activeForUser=false when per-user quota reached")
	}

	b := modelAdjustment{DiscountRate: &free}
	if b.effectiveBadge() != "限免" {
		t.Fatalf("expected 限免, got %q", b.effectiveBadge())
	}
}

func TestValidateAnnouncementBlocks(t *testing.T) {
	blocks := []announcementBlock{
		{Type: "markdown", Text: "Gemini 4 已接入 **Google Vertex AI**"},
		{Type: "image", URL: "https://old.example.com/assets/banner.png", Caption: "Vertex AI 专享"},
		{Type: "action", Label: "立即试用", ActionType: "select_model", Target: "gemini-4-neon"},
	}
	if _, msg := validateBlocks(blocks); msg != "" {
		t.Fatalf("unexpected validation error: %s", msg)
	}
	if _, msg := validateBlocks([]announcementBlock{{Type: "script"}}); msg == "" {
		t.Fatal("expected error for invalid block type")
	}
	if _, msg := validateBlocks([]announcementBlock{{Type: "image", URL: "javascript:alert(1)"}}); msg == "" {
		t.Fatal("expected error for javascript: image URL")
	}
}
