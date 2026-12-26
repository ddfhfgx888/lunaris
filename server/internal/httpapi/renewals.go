package httpapi

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Claim a small batch atomically across instances. Renewing changes ends_at
// and makes the new term eligible again.
func (s *Server) notifyRenewals(ctx context.Context) int {
	var p protection
	if !s.loadSetting(ctx, protectionKey, &p) || !p.Notices || !s.emailEnabled(ctx) {
		return 0
	}
	brand, _ := s.brandConfig(ctx)["name"].(string)
	rows, err := s.DB.Query(ctx, `WITH due AS (
 SELECT sub.id,u.email,u.preferences->>'locale' AS lang,pl.name
 FROM subscriptions sub JOIN users u ON u.id=sub.user_id JOIN plans pl ON pl.id=sub.plan_id
 WHERE sub.source<>'stripe' AND sub.canceled_at IS NULL AND sub.starts_at<=now() AND sub.ends_at>now() AND sub.ends_at<=now()+interval '72 hours'
 AND sub.reminded_until IS DISTINCT FROM sub.ends_at AND u.status='active' AND u.email_verified_at IS NOT NULL
 AND (u.preferences->>'renewalReminder') IS DISTINCT FROM 'false'
 AND NOT EXISTS(SELECT 1 FROM subscriptions other JOIN plans op ON op.id=other.plan_id
 WHERE other.user_id=sub.user_id AND other.canceled_at IS NULL AND other.starts_at<=sub.ends_at
 AND other.ends_at>sub.ends_at AND op.tier>=pl.tier)
 ORDER BY sub.ends_at LIMIT 15 FOR UPDATE OF sub SKIP LOCKED
 )
 UPDATE subscriptions sub SET reminded_until=sub.ends_at FROM due WHERE sub.id=due.id
 RETURNING due.email,COALESCE(due.lang,''),due.name,sub.ends_at`)
	if err != nil {
		return 0
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var addr, lang, name string
		var until time.Time
		if rows.Scan(&addr, &lang, &name, &until) != nil {
			continue
		}
		date := until.UTC().Format("2006-01-02 15:04 UTC")
		title := "订阅即将到期"
		body := fmt.Sprintf("你的 %s 订阅将于 %s 到期。系统不会自动扣款。如需续费，请打开应用，在设置中管理订阅。你也可以在那里关闭到期提醒。", name, date)
		if strings.HasPrefix(strings.ToLower(lang), "en") {
			title = "Your subscription is ending soon"
			body = fmt.Sprintf("Your %s subscription ends on %s. You will not be charged automatically. Open subscription settings in the app to renew or turn off these reminders.", name, date)
		}
		s.enqueueMail("renewal", mailerMessage{To: addr, Subject: brand + " · " + title, Text: body})
		n++
	}
	return n
}
