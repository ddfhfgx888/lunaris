package httpapi

import (
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"
)

const protectionKey = "platform.protection"

type benefit struct {
	Discount       int64  `json:"discount"`
	Until          int64  `json:"until"`
	ChatRPM        int    `json:"chatRpm"`
	PaymentBlocked bool   `json:"paymentBlocked"`
	ChatBlocked    bool   `json:"chatBlocked"`
	RiskOverride   *int   `json:"riskOverride,omitempty"`
	TrustOverride  *int   `json:"trustOverride,omitempty"`
	QuotaScale     int    `json:"quotaScale,omitempty"`
	Note           string `json:"note,omitempty"`
}

type scoringConfig struct {
	UnverifiedRisk    int `json:"unverifiedRisk"`
	TriggerRiskEach   int `json:"triggerRiskEach"`
	NewAccountRisk    int `json:"newAccountRisk"`
	DisabledRisk      int `json:"disabledRisk"`
	AutoThrottleAt    int `json:"autoThrottleAt"`
	AutoBlockAt       int `json:"autoBlockAt"`
	VerifiedTrust     int `json:"verifiedTrust"`
	AgeTrustPer30d    int `json:"ageTrustPer30d"`
	PaidTrust         int `json:"paidTrust"`
	ExpiringSoonBonus int `json:"expiringSoonBonus"`
	RiskPenaltyRatio  int `json:"riskPenaltyRatio"`
	HighTrustScale    int `json:"highTrustScale"`
	LowTrustScale     int `json:"lowTrustScale"`
}

type protection struct {
	Benefits            map[string]benefit  `json:"benefits"`
	Scoring             scoringConfig       `json:"scoring"`
	MaxOrder            int64               `json:"maxOrder"`
	MaxDaily            int64               `json:"maxDaily"`
	PaymentAge          int                 `json:"paymentAge"`
	RequireVerified     bool                `json:"requireVerified"`
	LoginNotices        bool                `json:"loginNotices"`
	RequireVerifiedChat bool                `json:"requireVerifiedChat"`
	BlockedMethods      string              `json:"blockedMethods"`
	TimeOffset          int                 `json:"timeOffset"`
	Enabled             bool                `json:"enabled"`
	Observe             bool                `json:"observe"`
	Languages           string              `json:"languages"`
	Platforms           string              `json:"platforms"`
	Blocked             string              `json:"blocked"`
	Words               string              `json:"words"`
	Start               int                 `json:"start"`
	End                 int                 `json:"end"`
	Register            int                 `json:"register"`
	Login               int                 `json:"login"`
	Chat                int                 `json:"chat"`
	Payment             int                 `json:"payment"`
	Notices             bool                `json:"notices"`
	Grants              map[string][]string `json:"grants"`
}

var opsReads = map[string]string{"/api/v1/platform/revenue/overview": "finance", "/api/v1/platform/support/overview": "support", "/api/v1/platform/updates": "updates", "/api/v1/platform/stats": "stats", "/api/v1/platform/system": "system", "/api/v1/platform/usage/ranking": "usage", "/api/v1/platform/audit": "audit", "/api/v1/platform/users": "users"}

func (s *Server) platformAccess(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c := claimsOf(r)
		if c.PlatformRole == "ops" && (r.Method == "GET" || r.Method == "POST" && r.URL.Path == "/api/v1/platform/updates") {
			// Only canonical literal routes. Never match a child resource by prefix.
			if perm, ok := opsReads[r.URL.Path]; ok {
				var p protection
				if s.loadSetting(r.Context(), protectionKey, &p) {
					for _, v := range p.Grants[c.UserID] {
						if v == perm {
							next.ServeHTTP(w, r)
							return
						}
					}
				}
			}
		}
		requirePlatformAdmin(next).ServeHTTP(w, r)
	})
}

func (s *Server) protectionSettings(w http.ResponseWriter, r *http.Request) {
	var p protection
	if r.Method == "PUT" {
		if !decode(w, r, &p) {
			return
		}
		invalid := func() { writeErr(w, 400, "setting.invalid", "请检查 IP、时段、频率和授权范围") }
		if p.Start < 0 || p.Start > 23 || p.End < 0 || p.End > 23 || len(p.Languages) > 1024 || len(p.Platforms) > 1024 || len(p.Words) > 8192 || len(p.Blocked) > 8192 {
			invalid()
			return
		}
		for _, n := range []int{p.Login, p.Register, p.Chat, p.Payment} {
			if n < 0 || n > 100000 {
				invalid()
				return
			}
		}
		for _, cidr := range strings.Fields(p.Blocked) {
			if _, e := netip.ParsePrefix(cidr); e != nil {
				if _, e = netip.ParseAddr(cidr); e != nil {
					invalid()
					return
				}
			}
		}
		if p.MaxOrder < 0 || p.MaxDaily < 0 || p.MaxOrder > 1000000000 || p.MaxDaily > 1000000000 || p.PaymentAge < 0 || p.PaymentAge > 8760 || p.TimeOffset < -12 || p.TimeOffset > 14 || len(p.Benefits) > 2000 || len(p.BlockedMethods) > 100 {
			invalid()
			return
		}
		for id, b := range p.Benefits {
			if !uuidRe.MatchString(id) || !validBenefit(b) {
				invalid()
				return
			}
		}
		if !validScoring(p.Scoring) {
			invalid()
			return
		}
		for id, grants := range p.Grants {
			if !uuidRe.MatchString(id) {
				invalid()
				return
			}
			for _, g := range grants {
				if !slices.Contains([]string{"audit", "usage", "users", "system", "stats", "review", "finance", "support", "updates"}, g) {
					invalid()
					return
				}
			}
		}
		if s.saveSetting(r.Context(), protectionKey, p) != nil {
			writeErr(w, 500, "internal", "保存失败")
			return
		}
		s.audit(r, "settings.protection", "setting", protectionKey, map[string]any{"enabled": p.Enabled, "observe": p.Observe, "grants": p.Grants})
	} else {
		s.loadSetting(r.Context(), protectionKey, &p)
	}
	p.Scoring = p.normalizedScoring()
	writeJSON(w, 200, p)
}

var riskInvisibleReplacer = strings.NewReplacer(
	"\u200b", "", "\u200c", "", "\u200d", "", "\ufeff", "", "\u00ad", "",
)

func normalizeRiskText(s string) string {
	return strings.ToLower(riskInvisibleReplacer.Replace(s))
}

func (p protection) reason(kind, ip, body string, hour int) string {
	a, _ := netip.ParseAddr(ip)
	for _, item := range strings.Fields(p.Blocked) {
		if prefix, e := netip.ParsePrefix(item); e == nil && prefix.Contains(a.Unmap()) {
			return "network"
		}
		if b, e := netip.ParseAddr(item); e == nil && b.Unmap() == a.Unmap() {
			return "network"
		}
	}
	if kind == "payment" || kind == "chat" {
		if (p.Start < p.End && hour >= p.Start && hour < p.End) || (p.Start > p.End && (hour >= p.Start || hour < p.End)) {
			return "hours"
		}
	}
	if kind == "chat" && p.Words != "" {
		lower := normalizeRiskText(body)
		for _, word := range strings.Split(p.Words, "\n") {
			if word = strings.TrimSpace(word); word != "" && strings.Contains(lower, normalizeRiskText(word)) {
				return "content"
			}
		}
	}
	return ""
}
func (s *Server) logRiskTrigger(ctx context.Context, ip, kind, uid, reason string, observe bool) {
	if s.DB == nil {
		return
	}
	if ok, _ := s.limiter.allow("risk-log:"+ip, 10); ok {
		_, _ = s.DB.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,target_type,detail,ip) VALUES ($1,'risk.trigger',$2,jsonb_build_object('reason',$3::text,'observe',$4::boolean),$5)", nullIfEmpty(uid), kind, reason, observe, ip)
	}
}

func (s *Server) riskGate(w http.ResponseWriter, r *http.Request, kind, uid, body string) bool {
	ip := clientIP(r)
	if uid != "" && (kind == "chat" || kind == "payment") {
		var blocked bool
		if s.DB.QueryRow(r.Context(), "SELECT EXISTS(SELECT 1 FROM operator_actions a JOIN users u ON u.id::text=a.target WHERE kind='restrict' AND target=$1 AND expires>now() AND platform_role='')", uid).Scan(&blocked) == nil && blocked {
			s.logRiskTrigger(r.Context(), ip, kind, uid, "operator_restrict", false)
			writeErr(w, 403, "risk.denied", "此请求受平台访问策略限制，请联系支持")
			return false
		}
	}
	var p protection
	if !s.loadSetting(r.Context(), protectionKey, &p) {
		return true
	}
	b := p.currentBenefit(uid)
	// 管理员显式针对单用户设置的封禁/限速，即使全局开关关闭也应立即生效（与隐形额度倍率保持一致）
	if uid != "" && ((kind == "chat" && b.ChatBlocked) || (kind == "payment" && b.PaymentBlocked)) {
		if !p.Enabled {
			s.logRiskTrigger(r.Context(), ip, kind, uid, "personal_block", false)
			writeErr(w, 403, "risk.denied", "此请求受平台访问策略限制，请联系支持")
			return false
		}
	}
	if !p.Enabled {
		if uid != "" && kind == "chat" && b.ChatRPM > 0 {
			if ok, _ := s.limiter.allow("personal-chat:"+uid, b.ChatRPM); !ok {
				s.logRiskTrigger(r.Context(), ip, kind, uid, "personal_rate", false)
				writeErr(w, 429, "risk.denied", "此请求受平台访问策略限制，请联系支持")
				return false
			}
		}
		return true
	}
	reason := p.reason(kind, ip, body, time.Now().UTC().Add(time.Duration(p.TimeOffset)*time.Hour).Hour())
	if reason == "" && (kind == "chat" || kind == "payment") {
		lang, _, _ := strings.Cut(r.Header.Get("Accept-Language"), ",")
		lang, _, _ = strings.Cut(lang, ";")
		for _, match := range strings.Fields(strings.ToLower(p.Languages)) {
			if strings.EqualFold(lang, match) || strings.HasPrefix(strings.ToLower(lang), match+"-") {
				reason = "language"
				break
			}
		}
		if reason == "" && slices.Contains(strings.Fields(strings.ToLower(p.Platforms)), strings.ToLower(clientFrom(r.Context()))) {
			reason = "platform"
		}
	}
	if reason == "" && ((kind == "chat" && b.ChatBlocked) || (kind == "payment" && b.PaymentBlocked)) {
		reason = "account"
	}
	n := map[string]int{"payment": p.Payment, "chat": p.Chat, "register": p.Register, "login": p.Login}[kind]
	// 同时支持人工风控覆盖分与自动计算风控分触发 AutoBlockAt 拦截与 AutoThrottleAt 自动降速
	if reason == "" && uid != "" && (kind == "chat" || kind == "payment") {
		sc := p.normalizedScoring()
		if sc.AutoBlockAt > 0 || sc.AutoThrottleAt > 0 {
			riskScore := 0
			if b.RiskOverride != nil {
				riskScore = clampInt(*b.RiskOverride, 0, 100)
			} else {
				riskScore = s.userAutoRiskScore(r.Context(), uid, sc, b)
			}
			if sc.AutoBlockAt > 0 && riskScore >= sc.AutoBlockAt {
				reason = "score"
			} else if sc.AutoThrottleAt > 0 && riskScore >= sc.AutoThrottleAt {
				throttledRPM := 5
				if n > 0 {
					throttledRPM = max(1, n/3)
				}
				if ok, _ := s.limiter.allow("risk:throttle:"+kind+":user:"+uid, throttledRPM); !ok {
					reason = "throttle"
				}
			}
		}
	}
	if reason == "" && uid != "" && (kind == "payment" && (p.PaymentAge > 0 || p.RequireVerified) || kind == "chat" && p.RequireVerifiedChat) {
		var verified bool
		var created time.Time
		if s.DB.QueryRow(r.Context(), "SELECT email_verified_at IS NOT NULL,created_at FROM users WHERE id=$1", uid).Scan(&verified, &created) != nil {
			reason = "account"
		} else if !verified && (kind == "chat" && p.RequireVerifiedChat || kind == "payment" && p.RequireVerified) {
			reason = "verification"
		} else if kind == "payment" && time.Since(created) < time.Duration(p.PaymentAge)*time.Hour {
			reason = "age"
		}
	}
	if reason == "" && kind == "chat" && b.ChatRPM > 0 {
		if ok, _ := s.limiter.allow("personal-chat:"+uid, b.ChatRPM); !ok {
			reason = "rate"
		}
	}
	if n > 0 && reason == "" {
		for _, key := range []string{"ip:" + ip, "user:" + uid} {
			if uid == "" && key == "user:" {
				continue
			}
			if ok, _ := s.limiter.allow("risk:"+kind+":"+key, n); !ok {
				reason = "rate"
				break
			}
		}
	}
	return s.riskDecision(w, r, p, kind, uid, reason)
}

func (p protection) currentBenefit(uid string) benefit {
	b := p.Benefits[uid]
	if b.Until > 0 && time.Now().Unix() >= b.Until {
		return benefit{}
	}
	return b
}
func (p protection) price(uid string, x *priceItem, first bool) int64 {
	pay := x.PriceCents
	if first {
		pay = *x.FirstPriceCents
	}
	if x.Kind == kindPlanSub {
		if discount := p.currentBenefit(uid).Discount; discount > 0 && discount <= 90 {
			pay = min(pay, max(int64(1), x.PriceCents*(100-discount)/100))
		}
	}
	return pay
}
func (s *Server) riskDecision(w http.ResponseWriter, r *http.Request, p protection, kind, uid, reason string) bool {
	if reason == "" || !p.Enabled {
		return true
	}
	s.logRiskTrigger(r.Context(), clientIP(r), kind, uid, reason, p.Observe)
	if p.Observe {
		return true
	}
	status := 403
	if reason == "rate" || reason == "throttle" {
		status = 429
	}
	writeErr(w, status, "risk.denied", "此请求受平台访问策略限制，请联系支持")
	return false
}

var accountEvents = map[string]string{"user.login": "账号登录成功", "office.link": "工作账号已绑定", "office.unlink": "工作账号已解绑",
	"user.register": "注册成功", "user.password_change": "登录密码已修改", "user.password_reset": "登录密码已重置", "user.password_reset_email": "登录密码已重置",
	"user.identity_link": "已关联第三方账号", "user.identity_unlink": "已解除第三方账号关联", "status.disabled": "账号已停用", "status.active": "账号已启用", "status.pending": "账号等待审核",
	"balance.changed": "账户余额已调整", "payment.paid": "付款成功，请核对订单及到账情况", "user.subscription_set": "订阅已更新", "user.subscription_cancel": "订阅已取消",
	"user.2fa_enable": "已开启两步验证（2FA）", "user.2fa_disable": "已关闭两步验证（2FA）",
}

func (s *Server) accountNotice(ctx context.Context, uid, event string) {
	label := accountEvents[event]
	if label == "" || uid == "" {
		return
	}
	var p protection
	if !s.loadSetting(ctx, protectionKey, &p) || !p.Notices || !s.emailEnabled(ctx) {
		return
	}
	if event == "user.login" && !p.LoginNotices {
		return
	}
	var email string
	if s.DB.QueryRow(ctx, "SELECT email FROM users WHERE id=$1 AND email_verified_at IS NOT NULL", uid).Scan(&email) != nil {
		return
	}
	brand, _ := s.brandConfig(ctx)["name"].(string)
	body := label + "。\n" + time.Now().UTC().Format(time.RFC3339) + "\n如非本人操作，请从常用入口登录并联系平台支持。请勿向他人提供密码或验证码。"
	s.enqueueMail("account", mailerMessage{To: email, Subject: brand + " · " + label, Text: body, HTML: mailHTML(htmlEsc(brand), label, strings.ReplaceAll(htmlEsc(body), "\n", "<br>"))})
}
