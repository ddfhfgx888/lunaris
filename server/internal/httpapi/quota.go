package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 套餐档位、滚动窗口金额限额、额外用量、图片额度。
//
// 窗口限额（plans.limit_5h_micro / limit_7d_micro，微单位，0 = 不限）基于 usage_records.cost_micro 滚动统计，
// 只统计 max(现在 - 窗口长度, users.limits_reset_at) 之后的用量。
// 套餐两个窗口都为 0（含没有套餐）时走旧的“余额计费”：余额 <= 0 返回 402 billing.insufficient，每次用量扣余额。
// 套餐至少有一个窗口限额时：窗口内未超限只记用量不扣余额；超限后若用户开启了“额外用量”且余额足够则扣余额继续，否则 429。

const (
	window5h = 5 * time.Hour // 限额判断、用量统计与提示文字都由这两个常量推出
	window7d = 7 * 24 * time.Hour
)

// windowLabel 是提示文字里的窗口长度，如“5 小时”“7 天”。
func windowLabel(d time.Duration) string {
	if h := int(d.Hours()); h < 48 {
		return fmt.Sprintf("%d 小时", h)
	} else {
		return fmt.Sprintf("%d 天", h/24)
	}
}

// ---------- 模型档位 ----------

var minTiers = []string{"free", "plus", "pro"}

// tierRank 是模型 minTier 的序号（与套餐 tier 对齐：free0 plus1 pro2）；未知值按最高档处理。
func tierRank(minTier string) int {
	if i := slices.Index(minTiers, minTier); i >= 0 {
		return i
	}
	return len(minTiers) - 1
}

var (
	// 与迁移 00017 里回填模型 min_tier 的 SQL 保持一致。
	tierGrokMiniRe = regexp.MustCompile(`grok.*mini`)
	tierFreeRe     = regexp.MustCompile(`haiku|flash[-_. ]?lite|nano|(^|[-_. /])mini($|[-_. ])|[-_]lite`)
	tierPlusRe     = regexp.MustCompile(`flash|sonnet|kimi|moonshot|deepseek-chat|deepseek-v3|qwen[0-9.]*-(plus|turbo|flash)`)
)

// inferMinTier 按名称（对外名称与上游名称拼在一起）推断最低档位；非聊天类（听写、朗读、绘图、嵌入等）一律 free，由各自的功能开关和额度控制。
func inferMinTier(name string, caps []string) string {
	if slices.Contains(caps, "image_gen") && inferImageTier(name) == "advanced" {
		return "pro" // 高级生图模型从 pro 起
	}
	if slices.ContainsFunc(caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) }) {
		return "free"
	}
	n := strings.ToLower(name)
	switch {
	case tierGrokMiniRe.MatchString(n):
		return "plus"
	case tierFreeRe.MatchString(n):
		return "free"
	case tierPlusRe.MatchString(n):
		return "plus"
	}
	return "pro"
}

var imageBasicRe = regexp.MustCompile(`mini|flash|lite|nano|turbo|fast|schnell|dall-e-2|sdxl-?turbo`)

// inferImageTier：基础模型（便宜 / 快速的一档）返回 basic，其余 advanced。
func inferImageTier(name string) string {
	if imageBasicRe.MatchString(strings.ToLower(name)) {
		return "basic"
	}
	return "advanced"
}

// effImageTier 是图片模型的生效档位：显式配置优先，否则按名称推断。
func effImageTier(cfg *mediaCfg, names ...string) string {
	if cfg != nil && cfg.ImageTier != "" {
		return cfg.ImageTier
	}
	return inferImageTier(strings.Join(names, " "))
}

func (g effPlan) tierValue() int {
	if g.planRow == nil {
		return 1 << 20
	}
	return g.Tier
}

// tierOK：套餐档位是否够用该 minTier 的模型（没有套餐不限）。
func (g effPlan) tierOK(minTier string) bool { return g.tierValue() >= tierRank(minTier) }

// needPlanFor 返回满足该 minTier 的最低档套餐（id 优先用 slug），没有则 nil。
func (s *Server) needPlanFor(ctx context.Context, minTier string) map[string]any {
	var id, name string
	var tier int
	if s.DB.QueryRow(ctx, `SELECT COALESCE(slug, id::text), name, tier FROM plans WHERE audience='personal' AND tier >= $1 ORDER BY tier, created_at LIMIT 1`, tierRank(minTier)).Scan(&id, &name, &tier) != nil {
		return nil
	}
	return map[string]any{"id": id, "name": name, "tier": tier}
}

// ---------- 模型可用性（白名单 + 档位）----------

type modelAccess struct {
	OK         bool
	TierLocked bool   // 因档位不够被挡
	MinTier    string // 模型要求的最低档位
	TeamLocked bool   // 团队没有有效套餐
	TeamOff    bool   // 团队关闭了该模型
}

func (s *Server) modelAccess(ctx context.Context, userID, orgID, slug string) modelAccess {
	g := s.planGate(ctx, userID, orgID)
	if g.Team != nil && g.Team.Locked {
		return modelAccess{TeamLocked: true}
	}
	if g.modelOff(slug) {
		return modelAccess{TeamOff: true}
	}
	if !g.modelListed(slug) {
		return modelAccess{}
	}
	if g.planRow == nil {
		return modelAccess{OK: true}
	}
	var mt string
	if s.DB.QueryRow(ctx, `SELECT min_tier FROM models WHERE slug=$1`, slug).Scan(&mt) == nil && !g.tierOK(mt) {
		return modelAccess{TierLocked: g.Team == nil, MinTier: mt}
	}
	return modelAccess{OK: true}
}

// notInPlan 生成“当前套餐不包含该模型”的 403 说明；因档位被挡时带 locked / needTier / needPlan。
func (s *Server) notInPlan(ctx context.Context, userID, orgID, slug string) (msg string, extra map[string]any) {
	a := s.modelAccess(ctx, userID, orgID, slug)
	switch {
	case a.TeamLocked:
		return msgTeamPlanRequired, map[string]any{"code": codeTeamPlanRequired}
	case a.TeamOff:
		return "团队管理员已关闭该模型", nil
	case !a.TierLocked:
		return "当前套餐不包含该模型", nil
	}
	extra = map[string]any{"locked": true, "needTier": a.MinTier}
	msg = "当前套餐不包含该模型，升级后可用"
	if np := s.needPlanFor(ctx, a.MinTier); np != nil {
		extra["needPlan"] = np
		msg = fmt.Sprintf("当前套餐不包含该模型，升级到 %s 后可用", np["name"])
	}
	return msg, extra
}

// ---------- 滚动窗口 ----------

type windowStat struct {
	Name         string // "5h" | "7d"
	Window       time.Duration
	LimitMicro   int64
	UsedMicro    int64
	BonusMicro   int64
	BoostPercent int // 临时加成百分比，如 100 表示翻倍（2x）
	BonusUntil   *time.Time
	ResetAt      *time.Time // 窗口内最早一笔用量滚出的时间；窗口内没有用量为 nil
}

func (w windowStat) exceeded() bool { return w.LimitMicro > 0 && w.UsedMicro >= w.LimitMicro }

func (w windowStat) json(cur string) map[string]any {
	remaining, pct := any(nil), 0.0
	if w.LimitMicro > 0 {
		remaining = amtOf(max(0, w.LimitMicro-w.UsedMicro))
		pct = min(1, float64(w.UsedMicro)/float64(w.LimitMicro))
	}
	return map[string]any{"window": w.Name, "bonusAmount": amtOf(w.BonusMicro), "boostPercent": w.BoostPercent, "bonusUntil": w.BonusUntil, "windowHours": int(w.Window.Hours()), "limitAmount": amtOf(w.LimitMicro), "usedAmount": amtOf(w.UsedMicro),
		"remainingAmount": remaining, "percent": pct, "unlimited": w.LimitMicro == 0, "exceeded": w.exceeded(), "resetAt": w.ResetAt, "currency": cur}
}

func (s *Server) limitsResetAt(ctx context.Context, uid string) (t *time.Time) {
	_ = s.DB.QueryRow(ctx, `SELECT limits_reset_at FROM users WHERE id=$1`, uid).Scan(&t)
	return
}

func (s *Server) windowStat(ctx context.Context, uid, name string, d time.Duration, limit int64, floor *time.Time) windowStat {
	since := time.Now().Add(-d)
	if floor != nil && floor.After(since) {
		since = *floor
	}
	w := windowStat{Name: name, Window: d, LimitMicro: limit}
	var oldest *time.Time
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(cost_micro),0)::bigint, min(created_at) FILTER (WHERE cost_micro>0) FROM usage_records WHERE user_id=$1 AND NOT team_usage AND created_at > $2`,
		uid, since).Scan(&w.UsedMicro, &oldest)
	if oldest != nil && w.UsedMicro > 0 {
		t := oldest.Add(d)
		w.ResetAt = &t
	}
	return w
}

type quotaState struct {
	Limited bool // 套餐至少有一个窗口限额
	W5, W7  windowStat
	Member  []windowStat // 团队共用额度时，单个成员的占比上限
}

// planLimited：套餐是否启用了窗口限额（否则走旧的余额计费）。
func (g effPlan) planLimited() bool {
	return g.planRow != nil && (g.Limit5hMicro > 0 || g.Limit7dMicro > 0)
}

func (s *Server) quotaOf(ctx context.Context, uid string, g effPlan) quotaState {
	if g.Team != nil {
		return s.teamQuotaOf(ctx, uid, g)
	}
	var floor *time.Time
	var boost quotaIncrease
	_ = s.DB.QueryRow(ctx, `SELECT limits_reset_at, boost_5h, boost_7d, boost_until FROM users WHERE id=$1`, uid).Scan(&floor, &boost.five, &boost.seven, &boost.until)
	var l5, l7 int64
	if g.planRow != nil {
		l5, l7 = g.Limit5hMicro, g.Limit7dMicro
	}
	if scale := s.userImplicitQuotaScale(ctx, uid); scale > 0 && scale != 100 {
		l5 = scaleQuotaMicro(l5, scale)
		l7 = scaleQuotaMicro(l7, scale)
	}
	q := quotaState{Limited: g.planLimited(),
		W5: s.windowStat(ctx, uid, "5h", window5h, l5, floor), W7: s.windowStat(ctx, uid, "7d", window7d, l7, floor)}
	q.applyIncrease(boost)
	return q
}

type quotaIncrease struct {
	five, seven int
	until       *time.Time
}

func (q *quotaState) applyIncrease(b quotaIncrease) {
	if b.until != nil && b.until.After(time.Now()) {
		q.W5.applyBonus(b.five, b.until)
		q.W7.applyBonus(b.seven, b.until)
	}
}

// Preserve zero (unlimited) and round fractional micro-units down.
func (w *windowStat) applyBonus(percent int, until *time.Time) {
	if percent <= 0 || w.LimitMicro <= 0 || w.LimitMicro > (1<<63-1)/6 {
		return
	}
	p := int64(percent)
	w.BoostPercent = percent
	w.BonusMicro = w.LimitMicro/100*p + w.LimitMicro%100*p/100
	w.LimitMicro += w.BonusMicro
	w.BonusUntil = until
}

// extraUsageEnabled：用户偏好 allowExtraUsage（默认关）。
func (s *Server) extraUsageEnabled(ctx context.Context, uid string) bool {
	var on bool
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE((preferences->>'allowExtraUsage')::boolean, false) FROM users WHERE id=$1`, uid).Scan(&on)
	return on
}

// shouldCharge：这次用量是否要扣费、由谁付。个人空间扣余额（额外用量积分），团队空间只可能扣团队额度。
// 没有窗口限额的套餐（含没有套餐）沿用旧的余额计费；有窗口限额时，只有“窗口已超限”并且用户开启了额外用量才扣。
// 没开启时，已经答完的那次请求按套餐用量记下，不动余额。
func (s *Server) shouldCharge(ctx context.Context, uid, orgID string) payer {
	if s.billingCfg(ctx).Disabled {
		return payer{}
	}
	g := s.planGate(ctx, uid, orgID)
	if g.Team != nil {
		return s.teamPayer(ctx, uid, g)
	}
	if !g.planLimited() {
		return payer{On: true}
	}
	q := s.quotaOf(ctx, uid, g)
	return payer{On: (q.W5.exceeded() || q.W7.exceeded()) && s.extraUsageEnabled(ctx, uid)}
}

// ---------- 统一的计费闸门 ----------

type gateErr struct {
	Status     int
	Code, Msg  string
	Extra      map[string]any
	RetryAfter int
}

var cnZone = time.FixedZone("UTC+8", 8*3600)

func fmtReset(name string, t *time.Time) string {
	if t == nil {
		return ""
	}
	if name == "5h" || name == "day" {
		return t.In(cnZone).Format("15:04")
	}
	return t.In(cnZone).Format("01-02 15:04")
}

// billGate 在请求开始前检查能否继续：est 是预计费用（微单位，0 = 未知，只要求余额为正）。返回 nil 表示放行。
func (s *Server) billGate(ctx context.Context, uid, orgID string, est int64) *gateErr {
	if s.billingCfg(ctx).Disabled {
		return nil
	}
	g := s.planGate(ctx, uid, orgID)
	if g.Team != nil {
		return s.teamBillGate(ctx, uid, g, est)
	}
	bal := s.balanceMicro(ctx, uid)
	insufficient := func() bool {
		if est > 0 {
			return bal < est
		}
		return bal <= 0
	}
	if !g.planLimited() { // 旧的余额计费
		if insufficient() {
			return &gateErr{Status: http.StatusPaymentRequired, Code: "billing.insufficient", Msg: msgInsufficient}
		}
		return nil
	}
	q := s.quotaOf(ctx, uid, g)
	hit, _ := q.hit()
	if hit == nil {
		return nil
	}
	extraOn := s.extraUsageEnabled(ctx, uid)
	if extraOn && !insufficient() {
		return nil // 用额外用量积分继续
	}
	msg := fmt.Sprintf("已达到当前套餐的%s配额上限（100%%）", windowLabel(hit.Window))
	if t := fmtReset(hit.Name, hit.ResetAt); t != "" {
		msg += "，预计 " + t + "（北京时间）后恢复"
	}
	if extraOn {
		msg += "；额外用量积分不足，请兑换积分后继续使用"
	} else {
		msg += "；也可以在设置中开启“额外用量”并兑换积分后继续使用"
	}
	ge := &gateErr{Status: http.StatusTooManyRequests, Code: "plan.limit_" + hit.Name, Msg: msg, Extra: map[string]any{
		"window": hit.Name, "resetAt": hit.ResetAt, "usedAmount": amtOf(hit.UsedMicro), "limitAmount": amtOf(hit.LimitMicro), "currency": s.currencyOf(ctx),
		"extraUsageEnabled": extraOn, "extraCreditsAmount": amtOf(bal),
	}}
	if hit.ResetAt != nil {
		ge.RetryAfter = max(1, int(time.Until(*hit.ResetAt).Seconds())+1)
	}
	return ge
}

func (e *gateErr) write(w http.ResponseWriter) {
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	body := map[string]any{"code": e.Code, "message": i18n.For(w, e.Msg)}
	for k, v := range e.Extra {
		body[k] = v
	}
	writeJSON(w, e.Status, body)
}

func (e *gateErr) oai(w http.ResponseWriter) {
	code := e.Code
	if code == "billing.insufficient" {
		code = "insufficient_credits"
	}
	if e.RetryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(e.RetryAfter))
	}
	oaiErr(w, e.Status, code, e.Msg)
}

func (e *gateErr) fail() *genFail {
	return &genFail{Status: e.Status, Code: e.Code, Msg: e.Msg, Extra: e.Extra, RetryAfter: e.RetryAfter}
}

// gateWrite：billGate + 直接写响应；返回 true 表示已拒绝。
func (s *Server) gateWrite(w http.ResponseWriter, ctx context.Context, uid, orgID string, est int64) bool {
	if ge := s.billGate(ctx, uid, orgID, est); ge != nil {
		ge.write(w)
		return true
	}
	return false
}

// ---------- 图片额度 ----------

// imageQuota：0 = 不限，-1 = 不可用。
type imageQuota struct {
	BasicPerDay    int `json:"basicPerDay"`
	BasicPer7d     int `json:"basicPer7d"`
	AdvancedPerDay int `json:"advancedPerDay"`
	AdvancedPer7d  int `json:"advancedPer7d"`
}

func (q imageQuota) limits(tier string) (day, week int) {
	if tier == "basic" {
		return q.BasicPerDay, q.BasicPer7d
	}
	return q.AdvancedPerDay, q.AdvancedPer7d
}

type imgWindow struct {
	Name    string
	Limit   int
	Used    int
	ResetAt *time.Time
}

func (w imgWindow) json() map[string]any {
	var remaining any
	if w.Limit > 0 {
		remaining = max(0, w.Limit-w.Used)
	}
	return map[string]any{"limit": w.Limit, "used": w.Used, "remaining": remaining, "unlimited": w.Limit == 0, "unavailable": w.Limit < 0, "resetAt": w.ResetAt}
}

func (s *Server) imageWindow(ctx context.Context, uid, orgID string, g effPlan, tier, name string, d time.Duration, limit int) imgWindow {
	whole, limit := g.imageScope(limit)
	w := imgWindow{Name: name, Limit: limit}
	var oldest *time.Time
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(GREATEST(COALESCE((params->>'n')::int,1),1)),0)::int, min(created_at) FROM generations x
		 WHERE ($5 OR user_id=$1) AND kind='image' AND image_tier=$3 AND status NOT IN ('failed','canceled') AND created_at > $4`+spaceSQL,
		uid, nullIfEmpty(orgID), tier, time.Now().Add(-d), whole).Scan(&w.Used, &oldest)
	if oldest != nil && w.Used > 0 {
		t := oldest.Add(d)
		w.ResetAt = &t
	}
	return w
}

// imageQuotaState：当前用户某一档图片的“每天 / 每 7 天”窗口（滚动 24 小时 / 7 天）。
func (s *Server) imageQuotaState(ctx context.Context, uid, orgID string, g effPlan, tier string) (day, week imgWindow) {
	var q imageQuota
	if g.planRow != nil {
		q = g.ImageQuota
	}
	d, w := q.limits(tier)
	return s.imageWindow(ctx, uid, orgID, g, tier, "day", 24*time.Hour, d), s.imageWindow(ctx, uid, orgID, g, tier, "7d", window7d, w)
}

var imageTierLabel = map[string]string{"basic": "基础", "advanced": "高级"}

// imageQuotaCheck 在创建图片任务前检查额度；n 是本次张数。nil 表示放行。
func (s *Server) imageQuotaCheck(ctx context.Context, uid, orgID string, g effPlan, tier string, n int) *genErr {
	if g.planRow == nil {
		return nil
	}
	day, week := s.imageQuotaState(ctx, uid, orgID, g, tier)
	label := imageTierLabel[tier] + "图片模型"
	for _, w := range []imgWindow{day, week} {
		if w.Limit < 0 {
			return gerr(http.StatusForbidden, "plan.image_quota", "当前套餐不包含"+label, "tier", tier, "limit", -1, "window", w.Name)
		}
	}
	for _, w := range []imgWindow{day, week} {
		if w.Limit > 0 && w.Used+n > w.Limit {
			span := map[string]string{"day": "每天", "7d": "每 7 天"}[w.Name]
			msg := fmt.Sprintf("已达到当前套餐%s可生成的%s张数（%d 张）", span, label, w.Limit)
			if t := fmtReset(w.Name, w.ResetAt); t != "" {
				msg += "，预计 " + t + "（北京时间）后恢复"
			}
			ge := gerr(http.StatusTooManyRequests, "plan.image_quota", msg, "tier", tier, "window", w.Name, "limit", w.Limit, "used", w.Used, "resetAt", w.ResetAt)
			if w.ResetAt != nil {
				ge.RetryAfter = max(1, int(time.Until(*w.ResetAt).Seconds())+1)
			}
			return ge
		}
	}
	return nil
}
