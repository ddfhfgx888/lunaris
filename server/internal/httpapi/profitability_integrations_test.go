package httpapi

import (
	"testing"
	"time"
)

func TestDetectBrandAssetMIME(t *testing.T) {
	cases := []struct {
		name     string
		data     []byte
		filename string
		wantMime string
		wantErr  bool
	}{
		{"png", []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a, 0x00}, "logo.png", "image/png", false},
		{"ico", []byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00}, "favicon.ico", "image/x-icon", false},
		{"webp", []byte("RIFF\x00\x00\x00\x00WEBP"), "a.webp", "image/webp", false},
		{"svg_ok", []byte(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24"><circle cx="12" cy="12" r="10"/></svg>`), "mark.svg", "image/svg+xml", false},
		{"svg_xss", []byte(`<svg><script>alert(1)</script></svg>`), "bad.svg", "", true},
		{"svg_onload", []byte(`<svg onload="alert(1)"></svg>`), "bad.svg", "", true},
		{"unknown", []byte("hello world"), "test.txt", "", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mime, msg := detectBrandAssetMIME(tc.data, tc.filename)
			if tc.wantErr {
				if msg == "" {
					t.Fatalf("expected error, got mime=%q", mime)
				}
			} else {
				if msg != "" || mime != tc.wantMime {
					t.Fatalf("got mime=%q msg=%q, want %q", mime, msg, tc.wantMime)
				}
			}
		})
	}
}

func TestOverlapDaysAndProfitSort(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, loc)
	to := time.Date(2026, 12, 31, 0, 0, 0, 0, loc)
	// 15 days overlap
	ov := overlapDays(time.Date(2026, 11, 20, 0, 0, 0, 0, loc), time.Date(2026, 12, 16, 0, 0, 0, 0, loc), from, to)
	if ov != 15 {
		t.Fatalf("expected 15 overlap days, got %v", ov)
	}

	r1 := 1.5
	r2 := 0.2
	rows := []userProfitRow{
		{UserID: "1", Email: "healthy@example.com", PlanID: "p1", PlanName: "Pro", EffectiveRev: 30_000_000, ActualCost: 6_000_000, NetProfit: 24_000_000, CostRatio: &r2, IsLoss: false},
		{UserID: "2", Email: "heavy@example.com", PlanID: "p1", PlanName: "Pro", EffectiveRev: 30_000_000, ActualCost: 45_000_000, NetProfit: -15_000_000, CostRatio: &r1, IsLoss: true, LossMicro: 15_000_000},
	}
	sorted := filterSortProfitUsers(rows, "", "", false, "loss", "desc")
	if len(sorted) != 2 || sorted[0].Email != "heavy@example.com" {
		t.Fatalf("expected heavy loser first, got %+v", sorted)
	}
	onlyLoss := filterSortProfitUsers(rows, "", "", true, "loss", "desc")
	if len(onlyLoss) != 1 || onlyLoss[0].Email != "heavy@example.com" {
		t.Fatalf("expected only 1 loss user, got %+v", onlyLoss)
	}
}
