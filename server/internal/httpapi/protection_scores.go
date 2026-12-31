package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

func defaultScoringConfig() scoringConfig {
	return scoringConfig{
		UnverifiedRisk:    20,
		TriggerRiskEach:   18,
		NewAccountRisk:    15,
		DisabledRisk:      40,
		AutoThrottleAt:    65,
		AutoBlockAt:       90,
		VerifiedTrust:     20,
		AgeTrustPer30d:    8,
		PaidTrust:         25,
		ExpiringSoonBonus: 10,
		RiskPenaltyRatio:  60,
		HighTrustScale:    120,
		LowTrustScale:     75,
	}
}

func (p protection) normalizedScoring() scoringConfig {
	d := defaultScoringConfig()
	c := p.Scoring
	// Treat completely zero struct (legacy saved config) as defaults.
	if c == (scoringConfig{}) {
		return d
	}
	return c
}

func validBenefit(b benefit) bool {
	if b.Discount < 0 || b.Discount > 90 || b.ChatRPM < 0 || b.ChatRPM > 100000 || b.Until < 0 {
		return false
	}
	if b.RiskOverride != nil && (*b.RiskOverride < 0 || *b.RiskOverride > 100) {
		return false
	}
	if b.TrustOverride != nil && (*b.TrustOverride < 0 || *b.TrustOverride > 100) {
		return false
	}
	if b.QuotaScale != 0 && (b.QuotaScale < 20 || b.QuotaScale > 300) {
		return false
	}
	if len(b.Note) > 500 {
		return false
	}
	return true
}

func validScoring(c scoringConfig) bool {
	for _, n := range []int{
		c.UnverifiedRisk, c.TriggerRiskEach, c.NewAccountRisk, c.DisabledRisk,
		c.AutoThrottleAt, c.AutoBlockAt, c.VerifiedTrust, c.AgeTrustPer30d,
		c.PaidTrust, c.ExpiringSoonBonus, c.RiskPenaltyRatio,
	} {
		if n < 0 || n > 100 {
			return false
		}
	}
	for _, sc := range []int{c.HighTrustScale, c.LowTrustScale} {
		if sc != 0 && (sc < 20 || sc > 300) {
			return false
		}
	}
	return true
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func scaleQuotaMicro(limit int64, pct int) int64 {
	if limit <= 0 || pct <= 0 || pct == 100 {
		return limit
	}
	p := int64(pct)
	scaled := limit/100*p + (limit%100)*p/100
	if scaled < 1 {
		return 1
	}
	return scaled
}

type userScoreInput struct {
	EmailVerified bool
	TotpEnabled   bool
	Status        string
	AgeDays       int
	Triggers24h   int
	HasPaidPlan   bool
	ExpiringSoon  bool
	PaidOrders    int
}

type computedUserScore struct {
	AutoRisk            int
	RiskScore           int
	RiskOverridden      bool
	AutoTrust           int
	TrustScore          int
	TrustOverridden     bool
	EffectiveQuotaScale int
	RiskFactors         []string
	TrustFactors        []string
}

func computeUserScores(in userScoreInput, cfg scoringConfig, b benefit, policyEnabled bool) computedUserScore {
	risk := 0
	var riskFactors []string
	if !in.EmailVerified && cfg.UnverifiedRisk > 0 {
		risk += cfg.UnverifiedRisk
		riskFactors = append(riskFactors, "unverified_email")
	}
	if in.Triggers24h > 0 && cfg.TriggerRiskEach > 0 {
		add := min(in.Triggers24h*cfg.TriggerRiskEach, 60)
		risk += add
		riskFactors = append(riskFactors, "risk_triggers_24h")
	}
	if in.AgeDays < 7 && cfg.NewAccountRisk > 0 {
		risk += cfg.NewAccountRisk
		riskFactors = append(riskFactors, "new_account")
	}
	if in.Status == "disabled" && cfg.DisabledRisk > 0 {
		risk += cfg.DisabledRisk
		riskFactors = append(riskFactors, "account_disabled")
	}
	if b.ChatBlocked || b.PaymentBlocked {
		risk += 25
		riskFactors = append(riskFactors, "manual_restriction")
	}
	autoRisk := clampInt(risk, 0, 100)
	finalRisk := autoRisk
	riskOverridden := false
	if b.RiskOverride != nil {
		finalRisk = clampInt(*b.RiskOverride, 0, 100)
		riskOverridden = true
	}

	trust := 40
	var trustFactors []string
	if in.EmailVerified && cfg.VerifiedTrust > 0 {
		trust += cfg.VerifiedTrust
		trustFactors = append(trustFactors, "verified_email")
	}
	if in.TotpEnabled {
		trust += 10
		trustFactors = append(trustFactors, "twofa_enabled")
	}
	months := in.AgeDays / 30
	if months > 4 {
		months = 4
	}
	if months > 0 && cfg.AgeTrustPer30d > 0 {
		trust += months * cfg.AgeTrustPer30d
		trustFactors = append(trustFactors, "loyal_tenure")
	}
	if (in.HasPaidPlan || in.PaidOrders > 0) && cfg.PaidTrust > 0 {
		trust += cfg.PaidTrust
		trustFactors = append(trustFactors, "paid_customer")
	}
	if in.ExpiringSoon && cfg.ExpiringSoonBonus > 0 {
		trust += cfg.ExpiringSoonBonus
		trustFactors = append(trustFactors, "expiring_soon")
	}
	if cfg.RiskPenaltyRatio > 0 && finalRisk > 0 {
		trust -= finalRisk * cfg.RiskPenaltyRatio / 100
	}
	autoTrust := clampInt(trust, 0, 100)
	finalTrust := autoTrust
	trustOverridden := false
	if b.TrustOverride != nil {
		finalTrust = clampInt(*b.TrustOverride, 0, 100)
		trustOverridden = true
	}

	scale := 100
	if b.QuotaScale >= 20 && b.QuotaScale <= 300 {
		scale = b.QuotaScale
	} else if policyEnabled {
		if cfg.AutoThrottleAt > 0 && finalRisk >= cfg.AutoThrottleAt && cfg.LowTrustScale >= 20 && cfg.LowTrustScale <= 300 {
			scale = cfg.LowTrustScale
		} else if finalTrust >= 80 && cfg.HighTrustScale >= 20 && cfg.HighTrustScale <= 300 {
			scale = cfg.HighTrustScale
		}
	}

	if riskFactors == nil {
		riskFactors = []string{}
	}
	if trustFactors == nil {
		trustFactors = []string{}
	}
	return computedUserScore{
		AutoRisk:            autoRisk,
		RiskScore:           finalRisk,
		RiskOverridden:      riskOverridden,
		AutoTrust:           autoTrust,
		TrustScore:          finalTrust,
		TrustOverridden:     trustOverridden,
		EffectiveQuotaScale: scale,
		RiskFactors:         riskFactors,
		TrustFactors:        trustFactors,
	}
}

func (s *Server) userAutoRiskScore(ctx context.Context, uid string, sc scoringConfig, b benefit) int {
	if uid == "" || s.DB == nil {
		return 0
	}
	var verified bool
	var status, role string
	var created time.Time
	if s.DB.QueryRow(ctx, `SELECT email_verified_at IS NOT NULL, status, platform_role, created_at FROM users WHERE id=$1`, uid).Scan(&verified, &status, &role, &created) != nil {
		return 0
	}
	if role == "admin" {
		return 0
	}
	var triggers int
	_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE actor_id=$1 AND action='risk.trigger' AND created_at > now() - interval '24 hours'`, uid).Scan(&triggers)
	res := computeUserScores(userScoreInput{
		EmailVerified: verified,
		Status:        status,
		AgeDays:       max(0, int(time.Since(created).Hours()/24)),
		Triggers24h:   triggers,
	}, sc, b, true)
	return res.RiskScore
}

func (s *Server) userImplicitQuotaScale(ctx context.Context, uid string) int {
	if uid == "" {
		return 100
	}
	var p protection
	if !s.loadSetting(ctx, protectionKey, &p) {
		return 100
	}
	b := p.currentBenefit(uid)
	if b.QuotaScale >= 20 && b.QuotaScale <= 300 {
		return b.QuotaScale
	}
	if !p.Enabled {
		return 100
	}
	sc := p.normalizedScoring()
	if (sc.HighTrustScale == 0 || sc.HighTrustScale == 100) && (sc.LowTrustScale == 0 || sc.LowTrustScale == 100) {
		return 100
	}
	var verified, totpEnabled bool
	var status string
	var created time.Time
	if s.DB.QueryRow(ctx, `SELECT email_verified_at IS NOT NULL, totp_enabled, status, created_at FROM users WHERE id=$1`, uid).Scan(&verified, &totpEnabled, &status, &created) != nil {
		return 100
	}
	var triggers int
	_ = s.DB.QueryRow(ctx, `SELECT COUNT(*) FROM audit_logs WHERE actor_id=$1 AND action='risk.trigger' AND created_at > now() - interval '24 hours'`, uid).Scan(&triggers)
	var paid bool
	var expSoon bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM subscriptions WHERE user_id=$1 AND status='active' AND (ends_at IS NULL OR ends_at > now())),
		EXISTS(SELECT 1 FROM subscriptions WHERE user_id=$1 AND status='active' AND ends_at IS NOT NULL AND ends_at > now() AND ends_at < now() + interval '7 days')`, uid).Scan(&paid, &expSoon)
	res := computeUserScores(userScoreInput{
		EmailVerified: verified,
		TotpEnabled:   totpEnabled,
		Status:        status,
		AgeDays:       int(time.Since(created).Hours() / 24),
		Triggers24h:   triggers,
		HasPaidPlan:   paid,
		ExpiringSoon:  expSoon,
	}, sc, b, p.Enabled)
	return res.EffectiveQuotaScale
}

type protectionUserRow struct {
	ID                  string   `json:"id"`
	Email               string   `json:"email"`
	Status              string   `json:"status"`
	PlatformRole        string   `json:"platformRole"`
	EmailVerified       bool     `json:"emailVerified"`
	CreatedAt           string   `json:"createdAt"`
	AgeDays             int      `json:"ageDays"`
	PlanName            string   `json:"planName"`
	PlanEndsAt          *string  `json:"planEndsAt"`
	ExpiringSoon        bool     `json:"expiringSoon"`
	Triggers24h         int      `json:"triggers24h"`
	Boost5h             int      `json:"boost5h"`
	Boost7d             int      `json:"boost7d"`
	BoostUntil          *string  `json:"boostUntil"`
	AutoRisk            int      `json:"autoRisk"`
	RiskScore           int      `json:"riskScore"`
	RiskOverridden      bool     `json:"riskOverridden"`
	AutoTrust           int      `json:"autoTrust"`
	TrustScore          int      `json:"trustScore"`
	TrustOverridden     bool     `json:"trustOverridden"`
	EffectiveQuotaScale int      `json:"effectiveQuotaScale"`
	RiskFactors         []string `json:"riskFactors"`
	TrustFactors        []string `json:"trustFactors"`
	Benefit             benefit  `json:"benefit"`
}

func (s *Server) protectionUserScores(w http.ResponseWriter, r *http.Request) {
	var p protection
	s.loadSetting(r.Context(), protectionKey, &p)
	sc := p.normalizedScoring()

	q := strings.TrimSpace(r.URL.Query().Get("q"))
	filter := strings.TrimSpace(r.URL.Query().Get("filter"))
	sortBy := strings.TrimSpace(r.URL.Query().Get("sort"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
	}

	rows, err := s.DB.Query(r.Context(), `
		SELECT u.id::text, u.email, u.status, u.platform_role,
		       u.email_verified_at IS NOT NULL, u.totp_enabled, u.created_at,
		       COALESCE(u.boost_5h, 0), COALESCE(u.boost_7d, 0), u.boost_until,
		       COALESCE(pl.name, ''), sub.ends_at,
		       COALESCE(tr.cnt, 0), COALESCE(po.cnt, 0)
		FROM users u
		LEFT JOIN LATERAL (
			SELECT s.plan_id, s.ends_at
			FROM subscriptions s
			WHERE s.user_id = u.id AND s.status = 'active' AND (s.ends_at IS NULL OR s.ends_at > now())
			ORDER BY s.created_at DESC
			LIMIT 1
		) sub ON true
		LEFT JOIN plans pl ON pl.id = sub.plan_id
		LEFT JOIN LATERAL (
			SELECT COUNT(*)::int AS cnt
			FROM audit_logs a
			WHERE a.actor_id = u.id AND a.action = 'risk.trigger' AND a.created_at > now() - interval '24 hours'
		) tr ON true
		LEFT JOIN LATERAL (
			SELECT COUNT(*)::int AS cnt
			FROM payment_orders o
			WHERE o.user_id = u.id AND o.status = 'paid'
		) po ON true
		WHERE ($1 = '' OR u.email ILIKE '%' || $1 || '%')
		ORDER BY u.created_at DESC
		LIMIT 1000
	`, q)
	if err != nil {
		writeErr(w, 500, "internal", "读取用户风控评分失败")
		return
	}
	defer rows.Close()

	now := time.Now()
	all := make([]protectionUserRow, 0, 64)
	var sumHighRisk, sumHighTrust, sumOverridden, sumRestricted int

	for rows.Next() {
		var (
			id, email, status, role, planName string
			verified, totpEnabled             bool
			created                           time.Time
			boost5h, boost7d                  int
			boostUntil, planEnds              *time.Time
			triggers24h, paidOrders           int
		)
		if rows.Scan(&id, &email, &status, &role, &verified, &totpEnabled, &created, &boost5h, &boost7d, &boostUntil, &planName, &planEnds, &triggers24h, &paidOrders) != nil {
			continue
		}
		ageDays := int(now.Sub(created).Hours() / 24)
		if ageDays < 0 {
			ageDays = 0
		}
		expSoon := planEnds != nil && planEnds.After(now) && planEnds.Before(now.Add(7*24*time.Hour))
		b := p.currentBenefit(id)
		rawBenefit := p.Benefits[id]
		comp := computeUserScores(userScoreInput{
			EmailVerified: verified,
			TotpEnabled:   totpEnabled,
			Status:        status,
			AgeDays:       ageDays,
			Triggers24h:   triggers24h,
			HasPaidPlan:   planName != "",
			ExpiringSoon:  expSoon,
			PaidOrders:    paidOrders,
		}, sc, b, p.Enabled)

		var planEndsStr, boostUntilStr *string
		if planEnds != nil {
			v := planEnds.UTC().Format(time.RFC3339)
			planEndsStr = &v
		}
		if boostUntil != nil && boostUntil.After(now) {
			v := boostUntil.UTC().Format(time.RFC3339)
			boostUntilStr = &v
		} else {
			boost5h, boost7d = 0, 0
		}

		if sc.AutoThrottleAt > 0 && comp.RiskScore >= sc.AutoThrottleAt {
			sumHighRisk++
		}
		if comp.TrustScore >= 75 {
			sumHighTrust++
		}
		if comp.RiskOverridden || comp.TrustOverridden || rawBenefit.QuotaScale != 0 || rawBenefit.Discount > 0 || rawBenefit.ChatRPM > 0 {
			sumOverridden++
		}
		if rawBenefit.ChatBlocked || rawBenefit.PaymentBlocked || status == "disabled" {
			sumRestricted++
		}

		row := protectionUserRow{
			ID:                  id,
			Email:               email,
			Status:              status,
			PlatformRole:        role,
			EmailVerified:       verified,
			CreatedAt:           created.UTC().Format(time.RFC3339),
			AgeDays:             ageDays,
			PlanName:            planName,
			PlanEndsAt:          planEndsStr,
			ExpiringSoon:        expSoon,
			Triggers24h:         triggers24h,
			Boost5h:             boost5h,
			Boost7d:             boost7d,
			BoostUntil:          boostUntilStr,
			AutoRisk:            comp.AutoRisk,
			RiskScore:           comp.RiskScore,
			RiskOverridden:      comp.RiskOverridden,
			AutoTrust:           comp.AutoTrust,
			TrustScore:          comp.TrustScore,
			TrustOverridden:     comp.TrustOverridden,
			EffectiveQuotaScale: comp.EffectiveQuotaScale,
			RiskFactors:         comp.RiskFactors,
			TrustFactors:        comp.TrustFactors,
			Benefit:             rawBenefit,
		}

		switch filter {
		case "high_risk":
			if comp.RiskScore < max(sc.AutoThrottleAt, 50) {
				continue
			}
		case "high_trust":
			if comp.TrustScore < 75 {
				continue
			}
		case "overridden":
			if !comp.RiskOverridden && !comp.TrustOverridden && rawBenefit.QuotaScale == 0 && rawBenefit.Discount == 0 && rawBenefit.ChatRPM == 0 && !rawBenefit.ChatBlocked && !rawBenefit.PaymentBlocked {
				continue
			}
		case "restricted":
			if !rawBenefit.ChatBlocked && !rawBenefit.PaymentBlocked && status != "disabled" {
				continue
			}
		case "expiring":
			if !expSoon {
				continue
			}
		}
		all = append(all, row)
	}

	switch sortBy {
	case "trust_desc":
		sort.SliceStable(all, func(i, j int) bool { return all[i].TrustScore > all[j].TrustScore })
	case "trust_asc":
		sort.SliceStable(all, func(i, j int) bool { return all[i].TrustScore < all[j].TrustScore })
	case "risk_asc":
		sort.SliceStable(all, func(i, j int) bool { return all[i].RiskScore < all[j].RiskScore })
	default: // risk_desc
		sort.SliceStable(all, func(i, j int) bool {
			if all[i].RiskScore != all[j].RiskScore {
				return all[i].RiskScore > all[j].RiskScore
			}
			return all[i].TrustScore < all[j].TrustScore
		})
	}

	total := len(all)
	if offset > total {
		offset = total
	}
	end := offset + limit
	if end > total {
		end = total
	}

	writeJSON(w, 200, map[string]any{
		"data":    all[offset:end],
		"total":   total,
		"scoring": sc,
		"summary": map[string]int{
			"totalUsers": len(all),
			"highRisk":   sumHighRisk,
			"highTrust":  sumHighTrust,
			"overridden": sumOverridden,
			"restricted": sumRestricted,
		},
	})
}

func (s *Server) updateProtectionUserScore(w http.ResponseWriter, r *http.Request) {
	uid := chi.URLParam(r, "id")
	if !uuidRe.MatchString(uid) {
		writeErr(w, 400, "invalid", "无效的用户 ID")
		return
	}
	var req struct {
		Clear          bool   `json:"clear"`
		RiskOverride   *int   `json:"riskOverride"`
		TrustOverride  *int   `json:"trustOverride"`
		QuotaScale     int    `json:"quotaScale"`
		Discount       int64  `json:"discount"`
		ChatRPM        int    `json:"chatRpm"`
		Until          int64  `json:"until"`
		ChatBlocked    bool   `json:"chatBlocked"`
		PaymentBlocked bool   `json:"paymentBlocked"`
		Note           string `json:"note"`
	}
	if !decode(w, r, &req) {
		return
	}
	var exists bool
	if s.DB.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM users WHERE id=$1)`, uid).Scan(&exists) != nil || !exists {
		writeErr(w, 404, "not_found", "用户不存在")
		return
	}

	tx, err := s.DB.Begin(r.Context())
	if err != nil {
		writeErr(w, 500, "internal", "保存失败")
		return
	}
	defer tx.Rollback(r.Context())
	var p protection
	var raw []byte
	if tx.QueryRow(r.Context(), `SELECT value FROM settings WHERE key=$1 FOR UPDATE`, protectionKey).Scan(&raw) == nil {
		_ = json.Unmarshal(raw, &p)
	}
	if p.Benefits == nil {
		p.Benefits = map[string]benefit{}
	}
	if req.Clear {
		delete(p.Benefits, uid)
	} else {
		b := benefit{
			Discount:       req.Discount,
			Until:          req.Until,
			ChatRPM:        req.ChatRPM,
			PaymentBlocked: req.PaymentBlocked,
			ChatBlocked:    req.ChatBlocked,
			RiskOverride:   req.RiskOverride,
			TrustOverride:  req.TrustOverride,
			QuotaScale:     req.QuotaScale,
			Note:           strings.TrimSpace(req.Note),
		}
		if !validBenefit(b) {
			writeErr(w, 400, "setting.invalid", "请检查分值（0–100）、额度系数（20–300%）、优惠（0–90%）与限额范围")
			return
		}
		if b == (benefit{}) {
			delete(p.Benefits, uid)
		} else {
			p.Benefits[uid] = b
		}
	}

	nb, _ := json.Marshal(p)
	if _, err := tx.Exec(r.Context(), `INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, protectionKey, nb); err != nil || tx.Commit(r.Context()) != nil {
		writeErr(w, 500, "internal", "保存失败")
		return
	}
	s.audit(r, "protection.user_score", "user", uid, map[string]any{
		"clear":          req.Clear,
		"riskOverride":   req.RiskOverride,
		"trustOverride":  req.TrustOverride,
		"quotaScale":     req.QuotaScale,
		"discount":       req.Discount,
		"chatRpm":        req.ChatRPM,
		"chatBlocked":    req.ChatBlocked,
		"paymentBlocked": req.PaymentBlocked,
	})
	writeJSON(w, 200, map[string]any{"ok": true, "benefit": p.Benefits[uid]})
}
