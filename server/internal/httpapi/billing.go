package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func refTypeOf(chatID string) string {
	if chatID == "" {
		return "api"
	}
	return "chat"
}

// planFor 返回当前生效套餐（没有则 nil）。
func (s *Server) planFor(ctx context.Context, userID, orgID string) (name string, allowed []string, ends time.Time, ok bool) {
	if s.billingCfg(ctx).Disabled { // 开放模式没有套餐概念，已有订阅也不展示
		return
	}
	if g, isTeam := s.teamGate(ctx, orgID, false); isTeam {
		if g.Team.Locked {
			return
		}
		return g.Name, g.AllowedModels, *g.EndsAt, true
	}
	err := s.DB.QueryRow(ctx,
		`SELECT p.name, p.allowed_models, sub.ends_at FROM subscriptions sub JOIN plans p ON p.id=sub.plan_id
		 WHERE sub.user_id=$1 AND sub.ends_at>now() ORDER BY p.tier DESC, sub.ends_at DESC LIMIT 1`, userID).Scan(&name, &allowed, &ends)
	return name, allowed, ends, err == nil
}

// modelAllowed：没有套餐时不限制模型（只受积分约束）；有套餐且列表非空时按列表。
// 同时要求套餐档位够用（模型 minTier 的序号 <= 套餐 tier），见 quota.go 的 modelAccess。
func (s *Server) modelAllowed(ctx context.Context, userID, orgID, slug string) bool {
	return s.modelAccess(ctx, userID, orgID, slug).OK
}

// ---------- 兑换失败限制 ----------

// sweepTimes 清掉早已过期的键：表较大时每分钟最多扫一次。调用方持有锁。
func sweepTimes(m map[string][]time.Time, last *time.Time, window time.Duration) {
	now := time.Now()
	if len(m) < 1000 || now.Sub(*last) < time.Minute {
		return
	}
	*last = now
	for k, ts := range m {
		if len(ts) == 0 || now.Sub(ts[len(ts)-1]) > window {
			delete(m, k)
		}
	}
}

type failTracker struct {
	swept  time.Time
	mu     sync.Mutex
	max    int
	window time.Duration
	m      map[string][]time.Time
}

func newFailTracker(max int, window time.Duration) *failTracker {
	return &failTracker{max: max, window: window, m: map[string][]time.Time{}}
}

func (f *failTracker) recent(k string) []time.Time {
	cut := time.Now().Add(-f.window)
	var keep []time.Time
	for _, t := range f.m[k] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if len(keep) == 0 {
		delete(f.m, k)
	} else {
		f.m[k] = keep
	}
	return keep
}

func (f *failTracker) locked(k string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.recent(k)) >= f.max
}

func (f *failTracker) fail(k string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	sweepTimes(f.m, &f.swept, f.window)
	f.m[k] = append(f.recent(k), time.Now())
}

// ---------- 发放（兑换码与在线支付订单共用）----------

// grantSrc 是一次发放的来源：兑换码（Source=redeem，BatchID / CodeID）或支付订单（Source=order，OrderID / OrderNo）。
type grantSrc struct {
	Source  string // redeem | order
	BatchID string
	CodeID  string
	OrderID string
	OrderNo string
}

// errGrant 是发放失败时的中文原因。
type errGrant string

func (e errGrant) Error() string { return string(e) }

// lockUser 让同一用户的发放、限次检查与回收排队执行，直到事务结束。
// 全站统一的加锁顺序：订单 / 兑换码行 → 用户行 → 商品、余额、订阅。
func lockUser(ctx context.Context, tx pgx.Tx, uid string) error {
	var one int
	return tx.QueryRow(ctx, `SELECT 1 FROM users WHERE id=$1 FOR NO KEY UPDATE`, uid).Scan(&one)
}

// grantReset：重置卡 —— 把用户的 5 小时 / 7 天窗口从现在重新算。事务内调用。
func (s *Server) grantReset(ctx context.Context, tx pgx.Tx, uid string) (map[string]any, error) {
	if _, err := tx.Exec(ctx, `UPDATE users SET limits_reset_at=now() WHERE id=$1`, uid); err != nil {
		return nil, errGrant("服务器错误")
	}
	var bal int64
	_ = tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance_micro FROM credit_accounts WHERE user_id=$1),0)`, uid).Scan(&bal)
	return map[string]any{"currency": s.billingCfg(ctx).Currency, "limitsResetAt": time.Now(), "effect": "已重置你的 5 小时与 7 天用量窗口，可以立即继续使用",
		"extraCreditsAmount": amtOf(bal), "balanceAmount": amtOf(bal)}, nil
}

// grantCredits：额外用量积分入账。兑换码写流水 reason=redeem（ref=code）；订单写 reason=purchase（ref=order / out_trade_no，order_id）。
func (s *Server) grantCredits(ctx context.Context, tx pgx.Tx, uid string, amountMicro int64, src grantSrc) (map[string]any, error) {
	cfg := s.billingCfg(ctx)
	reason, refType, refID := "redeem", "code", src.CodeID
	if src.Source == "order" {
		reason, refType, refID = "purchase", "order", src.OrderNo
	}
	bal, err := s.adjustBalanceRef(ctx, tx, uid, amountMicro, reason, refType, refID, src.BatchID, src.OrderID)
	if err != nil {
		return nil, errGrant("服务器错误")
	}
	return map[string]any{"currency": cfg.Currency, "amount": amtOf(amountMicro), "balanceAmount": amtOf(bal),
		"credits": cfg.credits(amountMicro), "balance": cfg.credits(bal), // 旧字段，由金额派生
		"extraCreditsAmount": amtOf(bal),
		"effect":             fmt.Sprintf("已充值 %s%s 额外用量积分（套餐用量用完后，开启“额外用量”才会使用）", cfg.Symbol, strconv.FormatFloat(amtOf(amountMicro), 'f', -1, 64)),
	}, nil
}

// grantPlan：开通 / 续期套餐（同套餐有效期内顺延，否则从现在开始）；套餐本身的 quotaAmount 与订单附赠的 bonusMicro 写入额外用量积分。
func (s *Server) grantPlan(ctx context.Context, tx pgx.Tx, uid, planID string, days int, bonusMicro int64, src grantSrc) (map[string]any, error) {
	cfg := s.billingCfg(ctx)
	var name string
	var grant int64
	if err := tx.QueryRow(ctx, `SELECT name, quota_micro FROM plans WHERE id=$1 AND audience='personal'`, planID).Scan(&name, &grant); err != nil {
		return nil, errGrant("套餐不存在")
	}
	if days <= 0 {
		return nil, errGrant("套餐天数无效")
	}
	if err := lockUser(ctx, tx, uid); err != nil { // 同时开通两次时，第二次要接在第一次后面，不能重叠
		return nil, errGrant("服务器错误")
	}
	var start time.Time
	if err := tx.QueryRow(ctx, `SELECT COALESCE(max(ends_at), now()) FROM subscriptions WHERE user_id=$1 AND plan_id=$2 AND ends_at>now()`, uid, planID).Scan(&start); err != nil {
		return nil, errGrant("服务器错误")
	}
	ends := start.AddDate(0, 0, days)
	source := src.Source
	if source == "" {
		source = "redeem"
	}
	var subID string
	if err := tx.QueryRow(ctx, `INSERT INTO subscriptions (user_id, plan_id, starts_at, ends_at, source, order_id) VALUES ($1,$2,$3,$4,$5,$6::uuid) RETURNING id`,
		uid, planID, start, ends, source, nullIfEmpty(src.OrderID)).Scan(&subID); err != nil {
		return nil, errGrant("服务器错误")
	}
	var bal int64
	_ = tx.QueryRow(ctx, `SELECT COALESCE((SELECT balance_micro FROM credit_accounts WHERE user_id=$1),0)`, uid).Scan(&bal)
	if total := grant + bonusMicro; total > 0 {
		var err error
		if bal, err = s.adjustBalanceRef(ctx, tx, uid, total, "plan_grant", "plan", planID, src.BatchID, src.OrderID); err != nil {
			return nil, errGrant("服务器错误")
		}
	}
	return map[string]any{"currency": cfg.Currency, "plan": name, "endsAt": ends, "startsAt": start, "subscriptionId": subID,
		"credits": cfg.credits(grant + bonusMicro), "balance": cfg.credits(bal),
		"quotaAmount": amtOf(grant + bonusMicro), "amount": amtOf(grant + bonusMicro), "balanceAmount": amtOf(bal), "extraCreditsAmount": amtOf(bal),
		"planId": planID, "planDays": days,
		"effect": fmt.Sprintf("已开通 %s，有效期至 %s，到期后回到默认套餐", name, ends.In(cnZone).Format("2006-01-02")),
	}, nil
}

// ---------- 用户端：兑换、用量 ----------

func (s *Server) redeem(w http.ResponseWriter, r *http.Request) {
	uid := claimsOf(r).UserID
	if !s.riskGate(w, r, "payment", uid, "") {
		return
	}
	var in struct {
		Code  string `json:"code"`
		OrgID string `json:"orgId"` // 非空：用到这个团队上（团队套餐码、额度码）
	}
	if !decode(w, r, &in) {
		return
	}
	if s.redeemFails.locked(uid) {
		writeErr(w, http.StatusTooManyRequests, "redeem.locked", "尝试次数过多，请 15 分钟后再试")
		return
	}
	ctx := r.Context()
	gctx := withBillingCfg(ctx, s.billingCfg(ctx)) // 只用于事务内的发放
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)

	var codeID, typ, batchID string
	var amountMicro int64
	var planID *string
	var planDays, planSeats, maxUses, used, resetMax int
	var disabled bool
	var expires *time.Time
	err = tx.QueryRow(ctx,
		`SELECT c.id, b.id, b.type, b.amount_micro, b.plan_id, b.plan_days, b.max_uses, c.used_count, c.disabled, b.expires_at, b.reset_max_per_7d, b.plan_seats
		 FROM redeem_codes c JOIN redeem_batches b ON b.id=c.batch_id WHERE c.code_hash=$1 AND (c.recipient IS NULL OR c.recipient=$2) FOR UPDATE OF c`,
		hashCode(in.Code), uid).Scan(&codeID, &batchID, &typ, &amountMicro, &planID, &planDays, &maxUses, &used, &disabled, &expires, &resetMax, &planSeats)
	fail := func(status int, code, msg string) {
		s.redeemFails.fail(uid)
		writeErr(w, status, code, msg)
	}
	if err != nil {
		fail(http.StatusNotFound, "redeem.invalid", "兑换码无效")
		return
	}
	if disabled || used >= maxUses || (expires != nil && expires.Before(time.Now())) {
		fail(http.StatusGone, "redeem.unavailable", "兑换码已失效或已被用完")
		return
	}
	in.OrgID = strings.TrimSpace(in.OrgID)
	switch { // 码与空间不匹配：说明原因，不消耗兑换码
	case typ == "team_plan" && in.OrgID == "":
		writeErr(w, http.StatusConflict, "redeem.team_required", "这是团队套餐兑换码，请先创建或切换到团队，再在团队的套餐页兑换")
		return
	case (typ == "plan" || typ == "reset") && in.OrgID != "":
		writeErr(w, http.StatusConflict, "redeem.personal_only", "这是个人兑换码，请切换到个人空间后兑换")
		return
	}
	if typ == "reset" && resetMax > 0 { // 重置卡：每用户每 7 天最多用 N 张
		if err := lockUser(ctx, tx, uid); err != nil { // 同时用两张时逐张检查
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		var n int
		_ = tx.QueryRow(ctx, `SELECT count(*) FROM redemptions r JOIN redeem_codes c ON c.id=r.code_id WHERE r.user_id=$1 AND c.batch_id=$2 AND r.redeemed_at > now() - interval '7 days'`, uid, batchID).Scan(&n)
		if n >= resetMax {
			writeErr(w, http.StatusTooManyRequests, "redeem.reset_limit", fmt.Sprintf("重置卡每 7 天最多使用 %d 张，请稍后再试", resetMax))
			return
		}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO redemptions (code_id, user_id) VALUES ($1,$2)`, codeID, uid); err != nil {
		fail(http.StatusConflict, "redeem.already_used", "你已使用过这个兑换码")
		return
	}
	_, _ = tx.Exec(ctx, `UPDATE redeem_codes SET used_count=used_count+1 WHERE id=$1`, codeID)

	if in.OrgID != "" {
		result, te := s.redeemForTeam(ctx, tx, uid, in.OrgID, typ, deref(planID), batchID, codeID, planSeats, planDays, amountMicro)
		if te == nil && tx.Commit(ctx) != nil {
			te = errTeamInternal
		}
		if te != nil {
			te.write(w)
			return
		}
		result["type"], result["kind"], result["currency"], result["effect"] = typ, typ, s.currencyOf(ctx), i18n.For(w, result["effect"].(string))
		s.auditAs(ctx, uid, in.OrgID, "redeem.use", "code", codeID, nil)
		writeJSON(w, http.StatusOK, result)
		return
	}
	var result map[string]any
	src := grantSrc{Source: "redeem", BatchID: batchID, CodeID: codeID}
	switch typ {
	case "reset":
		result, err = s.grantReset(gctx, tx, uid)
	case "credits":
		result, err = s.grantCredits(gctx, tx, uid, amountMicro, src)
	default:
		if planID == nil {
			writeErr(w, http.StatusInternalServerError, "internal", "套餐不存在")
			return
		}
		result, err = s.grantPlan(gctx, tx, uid, *planID, planDays, 0, src)
	}
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	result["type"], result["kind"] = typ, typ
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.auditUser(r, uid, "redeem.use", "code", codeID, nil)
	writeJSON(w, http.StatusOK, result)
}

func (s *Server) myUsage(w http.ResponseWriter, r *http.Request) {
	uid, orgID := claimsOf(r).UserID, claimsOf(r).OrgID
	ctx := r.Context()
	rows, err := s.DB.Query(ctx,
		`SELECT model_slug, input_tokens, output_tokens, cached_input_tokens, cache_write_tokens, credits, cost_micro, status, created_at
		 FROM usage_records WHERE user_id=$1 AND CASE WHEN EXISTS(SELECT 1 FROM organizations o WHERE o.id=$2::uuid AND o.type='team')
		   THEN team_usage AND org_id=$2::uuid ELSE NOT team_usage END ORDER BY id DESC LIMIT 100`, uid, nullIfEmpty(orgID))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var model, status string
		var in, o, cached, cw int
		var c, cm int64
		var at time.Time
		if rows.Scan(&model, &in, &o, &cached, &cw, &c, &cm, &status, &at) == nil {
			out = append(out, map[string]any{"model": model, "inputTokens": in, "outputTokens": o, "cachedInputTokens": cached, "cacheWriteTokens": cw,
				"credits": c, "costAmount": amtOf(cm), "status": status, "createdAt": at})
		}
	}
	plan, _, ends, ok := s.planFor(ctx, uid, orgID)
	bm := s.balanceMicro(ctx, uid)
	res := map[string]any{"balance": s.balance(ctx, uid), "balanceAmount": amtOf(bm), "extraCreditsAmount": amtOf(bm), "currency": s.currencyOf(ctx), "records": out}
	if ok {
		res["plan"], res["planEndsAt"] = plan, ends
	}
	writeJSON(w, http.StatusOK, res)
}

// ---------- 套餐限频（滑动窗口，每分钟请求数）----------

type rateLimiter struct {
	mu    sync.Mutex
	m     map[string][]time.Time
	swept time.Time
}

func newRateLimiter() *rateLimiter { return &rateLimiter{m: map[string][]time.Time{}} }

// allow 在 rpm<=0 时不限制。返回是否放行，以及被拒绝时建议的等待秒数。
func (l *rateLimiter) allow(key string, rpm int) (bool, int) {
	if rpm <= 0 {
		return true, 0
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	sweepTimes(l.m, &l.swept, time.Minute)
	now := time.Now()
	cut := now.Add(-time.Minute)
	var keep []time.Time
	for _, t := range l.m[key] {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	if len(keep) >= rpm {
		l.m[key] = keep
		return false, int(keep[0].Add(time.Minute).Sub(now).Seconds()) + 1
	}
	l.m[key] = append(keep, now)
	return true, 0
}

func (s *Server) planRPM(ctx context.Context, userID, orgID string) int {
	if g := s.planGate(ctx, userID, orgID); g.planRow != nil {
		return g.RateLimitRpm
	}
	return 0
}
