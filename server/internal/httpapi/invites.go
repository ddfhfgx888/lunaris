package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
)

// 注册邀请码（用户推广）与邀请奖励（迁移 00039，见 api/CHANGES.md 客户运营一节）。
//
//   - 每个用户有一个个人邀请码（首次打开“邀请好友”时生成），链接 /invite/<code> 或 ?ref=<code>；注册时带 inviteCode，写入 users.invited_by。
//     平台设置 invite_rewards.personalCodes 关闭后个人邀请码不可用（已注册的关系不变）。
//   - 管理员可批量生成邀请码：可设次数、有效期、赠送额外用量积分（官方额度口径）、套餐试用天数、渠道 / 备注标签（推广来源统计）。
//   - 注册策略 registration 新增 invite_only：必须带有效邀请码（或组织邀请链接）才能注册。
//   - 奖励（invite_rewards）：被邀请人注册即得 inviteeCredits（+ 管理员码的 bonus）；邀请人在被邀请人首次使用 / 首次付费且过了 delayHours 后得 inviterCredits，
//     每个邀请人最多 inviterMaxRewards 次（0 = 不限）。防刷：同一规范化邮箱只拿一次被邀请奖励（删号重注册也不行）；个人邀请码同一 IP 24 小时内
//     最多 ipDailyLimit 个注册拿奖励；同一设备（X-Lunaris-Device-Id）只拿一次；被判为重复的注册，邀请人奖励也不发。
//     发放写余额流水 reason = invite_reward（“邀请奖励”）。

type inviteRewards struct {
	PersonalCodes     bool    `json:"personalCodes"`
	InviteeCredits    float64 `json:"inviteeCredits"`
	InviterCredits    float64 `json:"inviterCredits"`
	InviterTrigger    string  `json:"inviterTrigger"` // first_use | first_paid
	InviterMaxRewards int     `json:"inviterMaxRewards"`
	IPDailyLimit      int     `json:"ipDailyLimit"`
	DelayHours        int     `json:"delayHours"`
	DeviceOnce        bool    `json:"deviceOnce"`
}

func defaultInviteRewards() inviteRewards {
	return inviteRewards{PersonalCodes: true, InviterTrigger: "first_use", InviterMaxRewards: 50, IPDailyLimit: 3, DelayHours: 24, DeviceOnce: true}
}

func (s *Server) inviteCfg(ctx context.Context) inviteRewards { return inviteCfgOn(ctx, s.DB) }

func inviteCfgOn(ctx context.Context, q rowQuerier) inviteRewards {
	c := defaultInviteRewards()
	var v json.RawMessage
	if q.QueryRow(ctx, `SELECT value FROM settings WHERE key='invite_rewards'`).Scan(&v) == nil {
		_ = json.Unmarshal(v, &c)
	}
	if c.InviterTrigger != "first_paid" {
		c.InviterTrigger = "first_use"
	}
	return c
}

// validInviteRewards 校验平台设置 invite_rewards（PUT /platform/settings/invite_rewards）。
func validInviteRewards(raw json.RawMessage) string {
	c := defaultInviteRewards()
	if json.Unmarshal(raw, &c) != nil {
		return "invite_rewards 必须是对象"
	}
	switch {
	case math.IsNaN(c.InviteeCredits) || c.InviteeCredits < 0 || c.InviteeCredits > 1e6, math.IsNaN(c.InviterCredits) || c.InviterCredits < 0 || c.InviterCredits > 1e6:
		return "奖励额度需在 0 到 1000000 之间"
	case c.InviterTrigger != "first_use" && c.InviterTrigger != "first_paid":
		return "inviterTrigger 只能是 first_use 或 first_paid"
	case c.InviterMaxRewards < 0 || c.IPDailyLimit < 0 || c.DelayHours < 0 || c.DelayHours > 24*90:
		return "次数上限 / 每 IP 上限不能为负，延迟 0 到 2160 小时"
	}
	return ""
}

// ---------- 公共 SQL 片段 ----------

// “已使用”：有过任意用量记录；“已付费”：兑换过额外用量积分码或套餐码，或有已支付的在线订单（含已退款）。{u} 换成用户 id 表达式。
const sqlUserUsed = `EXISTS (SELECT 1 FROM usage_records uu WHERE uu.user_id={u})`
const sqlUserPaid = `(EXISTS (SELECT 1 FROM redemptions rr JOIN redeem_codes rc ON rc.id=rr.code_id JOIN redeem_batches rb ON rb.id=rc.batch_id WHERE rr.user_id={u} AND rb.type IN ('credits','plan'))
  OR EXISTS (SELECT 1 FROM payment_orders po WHERE po.user_id={u} AND po.status IN ('paid','refunding','refunded','failed')))`
const sqlFirstUse = `(SELECT min(uu.created_at) FROM usage_records uu WHERE uu.user_id={u})`
const sqlFirstPaid = `LEAST((SELECT min(rr.redeemed_at) FROM redemptions rr JOIN redeem_codes rc ON rc.id=rr.code_id JOIN redeem_batches rb ON rb.id=rc.batch_id WHERE rr.user_id={u} AND rb.type IN ('credits','plan')),
  (SELECT min(po.paid_at) FROM payment_orders po WHERE po.user_id={u} AND po.status IN ('paid','refunding','refunded','failed')))`

func sqlU(tpl, u string) string { return strings.ReplaceAll(tpl, "{u}", u) }

// ---------- 码 ----------

var inviteCodeRe = regexp.MustCompile(`^[A-Z0-9][A-Z0-9-]{3,31}$`)

// normInviteCode：去空白、转大写；不合法返回空串。
func normInviteCode(c string) string {
	c = strings.ToUpper(strings.ReplaceAll(strings.TrimSpace(c), " ", ""))
	if !inviteCodeRe.MatchString(c) {
		return ""
	}
	return c
}

func genInviteCode(prefix string, n int) string {
	raw := strings.ReplaceAll(genCode(""), "-", "")
	if n > len(raw) {
		n = len(raw)
	}
	if prefix != "" {
		return prefix + "-" + raw[:n]
	}
	return raw[:n]
}

// inviteNormEmail：邮箱去重用的规范形式：小写、去掉 +标签；gmail 去掉点。
func inviteNormEmail(e string) string {
	e = strings.ToLower(strings.TrimSpace(e))
	at := strings.LastIndexByte(e, '@')
	if at <= 0 {
		return e
	}
	local, domain := e[:at], e[at+1:]
	if i := strings.IndexByte(local, '+'); i > 0 {
		local = local[:i]
	}
	if domain == "googlemail.com" {
		domain = "gmail.com"
	}
	if domain == "gmail.com" {
		local = strings.ReplaceAll(local, ".", "")
	}
	return local + "@" + domain
}

type signupInvite struct {
	ID, Kind, OwnerID, TrialPlanID string
	Bonus                          int64
	TrialDays                      int
}

var errInviteInvalid = errors.New("邀请码无效")

// lookupSignupInvite 在注册事务内锁定并校验邀请码；返回 nil 和原因表示不可用。
func (s *Server) lookupSignupInvite(ctx context.Context, tx pgx.Tx, code string) (*signupInvite, string) {
	code = normInviteCode(code)
	if code == "" {
		return nil, "邀请码格式不正确"
	}
	var inv signupInvite
	var owner, plan *string
	var maxUses *int
	var used int
	var expires *time.Time
	var disabled bool
	var ownerStatus *string
	err := tx.QueryRow(ctx, `SELECT i.id::text, i.kind, i.owner_id::text, i.trial_plan_id::text, i.bonus_micro, i.trial_days, i.max_uses, i.used_count, i.expires_at, i.disabled, u.status
		FROM user_invites i LEFT JOIN users u ON u.id=i.owner_id WHERE upper(i.code)=$1 FOR UPDATE OF i`, code).
		Scan(&inv.ID, &inv.Kind, &owner, &plan, &inv.Bonus, &inv.TrialDays, &maxUses, &used, &expires, &disabled, &ownerStatus)
	if err != nil {
		return nil, "邀请码不存在"
	}
	if owner != nil {
		inv.OwnerID = *owner
	}
	if plan != nil {
		inv.TrialPlanID = *plan
	}
	switch {
	case disabled:
		return nil, "邀请码已停用"
	case expires != nil && !expires.After(time.Now()):
		return nil, "邀请码已过期"
	case maxUses != nil && used >= *maxUses:
		return nil, "邀请码使用次数已满"
	case inv.Kind == "personal" && !inviteCfgOn(ctx, tx).PersonalCodes:
		return nil, "个人邀请码暂未开放"
	case inv.Kind == "personal" && (ownerStatus == nil || *ownerStatus != "active"):
		return nil, "邀请人账号不可用"
	}
	return &inv, ""
}

// applySignupInvite 在注册事务内记下邀请关系、计数并按规则发放被邀请人奖励与套餐试用。
func (s *Server) applySignupInvite(ctx context.Context, tx pgx.Tx, r *http.Request, userID, email string, inv *signupInvite) error {
	cfg := inviteCfgOn(ctx, tx)
	if _, err := tx.Exec(ctx, `UPDATE user_invites SET used_count=used_count+1 WHERE id=$1`, inv.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET invited_by=$2::uuid, invite_code_id=$3 WHERE id=$1`, userID, nullIfEmpty(inv.OwnerID), inv.ID); err != nil {
		return err
	}
	ip := clientIP(r)
	device := trunc(strings.TrimSpace(r.Header.Get("X-Lunaris-Device-Id")), 100)
	en := inviteNormEmail(email)
	// 防刷判定
	note := ""
	var n int
	if tx.QueryRow(ctx, `SELECT count(*) FROM invite_signups WHERE email_norm=$1 AND invitee_status='granted'`, en).Scan(&n) == nil && n > 0 {
		note = "同一邮箱已领取过邀请奖励"
	}
	if note == "" && inv.Kind == "personal" && cfg.IPDailyLimit > 0 && ip != "" {
		if tx.QueryRow(ctx, `SELECT count(*) FROM invite_signups s JOIN user_invites i ON i.id=s.code_id
			WHERE s.ip=$1 AND i.kind='personal' AND s.created_at > now() - interval '24 hours' AND s.invitee_status='granted'`, ip).Scan(&n) == nil && n >= cfg.IPDailyLimit {
			note = "同一 IP 24 小时内注册过多"
		}
	}
	if note == "" && cfg.DeviceOnce && device != "" {
		if tx.QueryRow(ctx, `SELECT count(*) FROM invite_signups WHERE device=$1 AND invitee_status='granted'`, device).Scan(&n) == nil && n > 0 {
			note = "同一设备已领取过邀请奖励"
		}
	}
	reward := inv.Bonus + microOf(cfg.InviteeCredits)
	inviteeStatus := "none"
	hasTrial := inv.TrialPlanID != "" && inv.TrialDays > 0
	if reward > 0 || hasTrial {
		inviteeStatus = "granted"
		if note != "" {
			inviteeStatus, reward = "skipped", 0
		}
	}
	inviterStatus, inviterReward, inviterNote := "none", int64(0), ""
	if inv.OwnerID != "" && cfg.InviterCredits > 0 {
		inviterStatus, inviterReward = "pending", microOf(cfg.InviterCredits)
		if note != "" {
			inviterStatus, inviterReward, inviterNote = "skipped", 0, note
		}
	}
	var sid int64
	if err := tx.QueryRow(ctx, `INSERT INTO invite_signups (user_id, code_id, inviter_id, email_norm, ip, device, invitee_reward_micro, invitee_status, invitee_note,
		inviter_reward_micro, inviter_status, inviter_note) VALUES ($1,$2,$3::uuid,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`,
		userID, inv.ID, nullIfEmpty(inv.OwnerID), en, ip, device, reward, inviteeStatus, note, inviterReward, inviterStatus, inviterNote).Scan(&sid); err != nil {
		return err
	}
	if inviteeStatus != "granted" {
		return nil
	}
	if reward > 0 {
		if _, err := s.adjustBalance(ctx, tx, userID, reward, "invite_reward", "invite", strconv.FormatInt(sid, 10)); err != nil {
			return err
		}
	}
	if hasTrial {
		if _, err := tx.Exec(ctx, `INSERT INTO subscriptions (user_id, plan_id, starts_at, ends_at, source, note) VALUES ($1,$2,now(),now() + make_interval(days => $3),'invite','邀请码试用')`,
			userID, inv.TrialPlanID, inv.TrialDays); err != nil {
			return err
		}
	}
	return nil
}

// processInviteRewards：给满足条件（被邀请人首次使用 / 首次付费且已过延迟）的邀请人发奖励。后台每分钟跑一次；返回本次发放数。
func (s *Server) processInviteRewards(ctx context.Context) int {
	cfg := s.inviteCfg(ctx)
	_, _ = s.DB.Exec(ctx, `UPDATE invite_signups SET inviter_status='skipped', inviter_note='被邀请人已注销' WHERE inviter_status='pending' AND user_id IS NULL`)
	_, _ = s.DB.Exec(ctx, `UPDATE invite_signups SET inviter_status='skipped', inviter_note='邀请人已注销' WHERE inviter_status='pending' AND inviter_id IS NULL`)
	trig := sqlFirstUse
	if cfg.InviterTrigger == "first_paid" {
		trig = sqlFirstPaid
	}
	rows, err := s.DB.Query(ctx, `SELECT g.id FROM invite_signups g WHERE g.inviter_status='pending' AND g.user_id IS NOT NULL AND g.inviter_id IS NOT NULL
		AND `+sqlU(trig, "g.user_id")+` <= now() - make_interval(hours => $1) ORDER BY g.id LIMIT 500`, cfg.DelayHours)
	if err != nil {
		return 0
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	granted := 0
	for _, id := range ids {
		if s.grantInviterReward(ctx, id, cfg) {
			granted++
		}
	}
	return granted
}

func (s *Server) grantInviterReward(ctx context.Context, id int64, cfg inviteRewards) bool {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false
	}
	defer tx.Rollback(ctx)
	var inviter string
	var reward int64
	if tx.QueryRow(ctx, `SELECT inviter_id::text, inviter_reward_micro FROM invite_signups WHERE id=$1 AND inviter_status='pending' FOR UPDATE SKIP LOCKED`, id).Scan(&inviter, &reward) != nil {
		return false
	}
	// 同一邀请人的发放串行化，保证上限准确
	_, _ = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7101, hashtext($1))`, inviter)
	var status string
	_ = tx.QueryRow(ctx, `SELECT status FROM users WHERE id=$1`, inviter).Scan(&status)
	var n int
	_ = tx.QueryRow(ctx, `SELECT count(*) FROM invite_signups WHERE inviter_id=$1 AND inviter_status='granted'`, inviter).Scan(&n)
	switch {
	case status != "active":
		_, err = tx.Exec(ctx, `UPDATE invite_signups SET inviter_status='skipped', inviter_note='邀请人账号不可用' WHERE id=$1`, id)
	case cfg.InviterMaxRewards > 0 && n >= cfg.InviterMaxRewards:
		_, err = tx.Exec(ctx, `UPDATE invite_signups SET inviter_status='capped', inviter_note='已达每人奖励上限' WHERE id=$1`, id)
	default:
		if reward > 0 {
			if _, err = s.adjustBalance(ctx, tx, inviter, reward, "invite_reward", "invite", strconv.FormatInt(id, 10)); err != nil {
				return false
			}
		}
		_, err = tx.Exec(ctx, `UPDATE invite_signups SET inviter_status='granted', inviter_rewarded_at=now() WHERE id=$1`, id)
		if err == nil && tx.Commit(ctx) == nil {
			return true
		}
		return false
	}
	if err == nil {
		_ = tx.Commit(ctx)
	}
	return false
}

// ---------- 用户：我的邀请 ----------

// ensurePersonalInvite 返回（必要时生成）用户的个人邀请码。
func (s *Server) ensurePersonalInvite(ctx context.Context, uid string) (string, error) {
	var code string
	if s.DB.QueryRow(ctx, `SELECT code FROM user_invites WHERE owner_id=$1 AND kind='personal'`, uid).Scan(&code) == nil {
		return code, nil
	}
	for range 5 {
		c := genInviteCode("", 8)
		err := s.DB.QueryRow(ctx, `INSERT INTO user_invites (code, kind, owner_id) VALUES ($1,'personal',$2) ON CONFLICT DO NOTHING RETURNING code`, c, uid).Scan(&code)
		if err == nil {
			return code, nil
		}
		if s.DB.QueryRow(ctx, `SELECT code FROM user_invites WHERE owner_id=$1 AND kind='personal'`, uid).Scan(&code) == nil {
			return code, nil
		}
	}
	return "", errors.New("生成邀请码失败")
}

func inviteMaskEmail(e string) string {
	at := strings.IndexByte(e, '@')
	if at <= 0 {
		return "***"
	}
	local := []rune(e[:at])
	keep := 1
	if len(local) > 4 {
		keep = 2
	}
	return string(local[:keep]) + "***" + e[at:]
}

// myInvite：GET /me/invite —— 我的邀请码 / 链接、统计、规则与最近邀请的人（邮箱打码）。
func (s *Server) myInvite(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid := claimsOf(r).UserID
	cfg := s.inviteCfg(ctx)
	if s.billingCfg(ctx).Disabled { // 计费关闭：奖励额度没有意义，不向用户宣传
		cfg.InviteeCredits, cfg.InviterCredits = 0, 0
	}
	out := map[string]any{"enabled": cfg.PersonalCodes, "currency": s.currencyOf(ctx),
		"rules": map[string]any{"inviteeAmount": cfg.InviteeCredits, "inviterAmount": cfg.InviterCredits, "inviterTrigger": cfg.InviterTrigger,
			"inviterMaxRewards": cfg.InviterMaxRewards, "delayHours": cfg.DelayHours}}
	if cfg.PersonalCodes {
		code, err := s.ensurePersonalInvite(ctx, uid)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
			return
		}
		out["code"], out["path"], out["query"] = code, "/invite/"+code, "?ref="+code
	}
	var reg, used, paid, pending int64
	var earned int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE g.user_id IS NOT NULL AND `+sqlU(sqlUserUsed, "g.user_id")+`),
		count(*) FILTER (WHERE g.user_id IS NOT NULL AND `+sqlU(sqlUserPaid, "g.user_id")+`), count(*) FILTER (WHERE g.inviter_status='pending'),
		COALESCE(sum(g.inviter_reward_micro) FILTER (WHERE g.inviter_status='granted'),0)::bigint
		FROM invite_signups g WHERE g.inviter_id=$1`, uid).Scan(&reg, &used, &paid, &pending, &earned)
	out["stats"] = map[string]any{"registered": reg, "used": used, "paid": paid, "pendingRewards": pending, "rewardAmount": amtOf(earned)}
	rows, err := s.DB.Query(ctx, `SELECT COALESCE(u.email,''), g.created_at, g.user_id IS NOT NULL AND `+sqlU(sqlUserUsed, "g.user_id")+`,
		g.user_id IS NOT NULL AND `+sqlU(sqlUserPaid, "g.user_id")+`, g.inviter_status, g.inviter_reward_micro
		FROM invite_signups g LEFT JOIN users u ON u.id=g.user_id WHERE g.inviter_id=$1 ORDER BY g.id DESC LIMIT 50`, uid)
	list := []map[string]any{}
	if err == nil {
		for rows.Next() {
			var email, st string
			var at time.Time
			var u, p bool
			var rw int64
			if rows.Scan(&email, &at, &u, &p, &st, &rw) == nil {
				list = append(list, map[string]any{"email": inviteMaskEmail(email), "registeredAt": at, "used": u, "paid": p, "rewardStatus": st, "rewardAmount": amtOf(rw)})
			}
		}
		rows.Close()
	}
	out["invitees"] = list
	writeJSON(w, http.StatusOK, out)
}

// publicInviteRPM：GET /invites/{code} 每个 IP 每分钟最多请求次数（超限 429 rate.limited）。
const publicInviteRPM = 30

// publicInvite：GET /invites/{code}（公开）—— 注册页校验并展示邀请码：是否可用、邀请人昵称（打码）、赠送额度与试用。
func (s *Server) publicInvite(w http.ResponseWriter, r *http.Request) {
	// 公开接口：同 IP 每分钟最多 30 次，防止枚举邀请码
	if ok, retry := s.limiter.allow("invitechk:"+clientIP(r), publicInviteRPM); !ok {
		w.Header().Set("Retry-After", fmt.Sprint(retry))
		writeErr(w, http.StatusTooManyRequests, "rate.limited", "请求过于频繁，请稍后再试")
		return
	}
	ctx := r.Context()
	code := normInviteCode(chi.URLParam(r, "code"))
	if code == "" {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "reason": "邀请码格式不正确"})
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	inv, why := s.lookupSignupInvite(ctx, tx, code)
	if inv == nil {
		writeJSON(w, http.StatusOK, map[string]any{"valid": false, "code": code, "reason": why})
		return
	}
	cfg := inviteCfgOn(ctx, tx)
	// 漏斗“打开邀请链接”：按码 × 北京时间自然日计数（同一页面多次校验也会计入，是打开次数不是人数）
	_, _ = tx.Exec(ctx, `INSERT INTO invite_visits (code_id, day, views) VALUES ($1, (now() AT TIME ZONE 'Asia/Shanghai')::date, 1)
		ON CONFLICT (code_id, day) DO UPDATE SET views = invite_visits.views + 1`, inv.ID)
	bonus := amtOf(inv.Bonus + microOf(cfg.InviteeCredits))
	out := map[string]any{"valid": true, "code": code, "kind": inv.Kind, "bonusAmount": bonus, "currency": s.billingCfgOn(ctx, tx).Currency, "trialDays": 0}
	if inv.OwnerID != "" {
		var name, email string
		_ = tx.QueryRow(ctx, `SELECT COALESCE(display_name,''), email FROM users WHERE id=$1`, inv.OwnerID).Scan(&name, &email)
		if name == "" {
			name = inviteMaskEmail(email)
		}
		out["inviter"] = name
	}
	if inv.TrialPlanID != "" && inv.TrialDays > 0 {
		var pn string
		_ = tx.QueryRow(ctx, `SELECT name FROM plans WHERE id=$1`, inv.TrialPlanID).Scan(&pn)
		out["trialDays"], out["trialPlan"] = inv.TrialDays, pn
	}
	_ = tx.Commit(ctx)
	writeJSON(w, http.StatusOK, out)
}

// ---------- 管理端 ----------

// createInvites：POST /platform/invites —— 批量生成邀请码。
func (s *Server) createInvites(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Count       int        `json:"count"`
		Code        string     `json:"code"` // 自定义码（count 必须为 1）
		Prefix      string     `json:"prefix"`
		MaxUses     *int       `json:"maxUses"` // 缺省 1；0 或 null 表示不限
		ExpiresAt   *time.Time `json:"expiresAt"`
		ValidDays   int        `json:"validDays"`
		BonusAmount float64    `json:"bonusAmount"`
		TrialPlanID string     `json:"trialPlanId"`
		TrialDays   int        `json:"trialDays"`
		Channel     string     `json:"channel"`
		Note        string     `json:"note"`
		BatchName   string     `json:"batchName"`
	}
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if in.Count == 0 {
		in.Count = 1
	}
	prefix := strings.ToUpper(strings.TrimSpace(in.Prefix))
	custom := ""
	if strings.TrimSpace(in.Code) != "" {
		custom = normInviteCode(in.Code)
		if custom == "" || in.Count != 1 {
			writeErr(w, http.StatusBadRequest, "invite.invalid", "自定义邀请码为 4 到 32 位字母、数字或 -，且只能生成 1 个")
			return
		}
	}
	maxUses := any(1)
	if in.MaxUses != nil {
		if *in.MaxUses < 0 || *in.MaxUses > 1_000_000 {
			writeErr(w, http.StatusBadRequest, "invite.invalid", "maxUses 需在 0 到 1000000 之间（0 = 不限）")
			return
		}
		if *in.MaxUses == 0 {
			maxUses = nil
		} else {
			maxUses = *in.MaxUses
		}
	}
	if in.ExpiresAt == nil && in.ValidDays > 0 {
		t := time.Now().AddDate(0, 0, in.ValidDays)
		in.ExpiresAt = &t
	}
	bad := in.Count < 1 || in.Count > 1000 || len(prefix) > 8 || (prefix != "" && !regexp.MustCompile(`^[A-Z0-9]+$`).MatchString(prefix)) ||
		math.IsNaN(in.BonusAmount) || in.BonusAmount < 0 || in.BonusAmount > 1e6 || in.TrialDays < 0 || in.TrialDays > 366 || in.ValidDays < 0 ||
		(in.TrialDays > 0) != (in.TrialPlanID != "") || len([]rune(in.Channel)) > 40 || len([]rune(in.Note)) > 200 || len([]rune(in.BatchName)) > 60 ||
		(in.ExpiresAt != nil && !in.ExpiresAt.After(time.Now()))
	if bad {
		writeErr(w, http.StatusBadRequest, "invite.invalid", "参数无效：数量 1 到 1000；前缀最多 8 位字母数字；赠送额度 0 到 1000000；试用需同时给套餐与天数（1 到 366）；有效期须在未来；渠道 ≤ 40 字、备注 ≤ 200 字")
		return
	}
	if in.TrialPlanID != "" {
		var one int
		if !uuidRe.MatchString(in.TrialPlanID) || s.DB.QueryRow(ctx, `SELECT 1 FROM plans WHERE id=$1 AND audience='personal'`, in.TrialPlanID).Scan(&one) != nil {
			writeErr(w, http.StatusBadRequest, "invite.invalid", "试用套餐不存在")
			return
		}
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	var batchID string
	_ = tx.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&batchID)
	codes := make([]string, 0, in.Count)
	for i := 0; i < in.Count; i++ {
		var got string
		for try := 0; try < 5 && got == ""; try++ {
			c := custom
			if c == "" {
				c = genInviteCode(prefix, 10)
			}
			err := tx.QueryRow(ctx, `INSERT INTO user_invites (code, kind, batch_id, batch_name, channel, note, max_uses, expires_at, bonus_micro, trial_plan_id, trial_days, created_by)
				VALUES ($1,'admin',$2,$3,$4,$5,$6,$7,$8,$9::uuid,$10,$11) ON CONFLICT DO NOTHING RETURNING code`,
				c, batchID, strings.TrimSpace(in.BatchName), strings.TrimSpace(in.Channel), strings.TrimSpace(in.Note), maxUses, in.ExpiresAt,
				microOf(in.BonusAmount), nullIfEmpty(in.TrialPlanID), in.TrialDays, claimsOf(r).UserID).Scan(&got)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
				return
			}
			if got == "" && custom != "" {
				writeErr(w, http.StatusConflict, "invite.code_taken", "该邀请码已存在")
				return
			}
		}
		if got == "" {
			writeErr(w, http.StatusInternalServerError, "internal", "生成邀请码失败，请重试")
			return
		}
		codes = append(codes, got)
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "invite.create", "invite_batch", batchID, map[string]any{"count": in.Count, "channel": in.Channel, "bonusAmount": in.BonusAmount, "trialDays": in.TrialDays, "maxUses": maxUses})
	writeJSON(w, http.StatusCreated, map[string]any{"batchId": batchID, "codes": codes})
}

const inviteCols = `i.id::text, i.code, i.kind, COALESCE(i.owner_id::text,''), COALESCE(ou.email,''), COALESCE(i.batch_id::text,''), i.batch_name, i.channel, i.note,
  i.max_uses, i.used_count, i.expires_at, i.bonus_micro, COALESCE(i.trial_plan_id::text,''), COALESCE(p.name,''), i.trial_days, i.disabled, i.created_at,
  (SELECT count(*) FROM invite_signups g WHERE g.code_id=i.id),
  (SELECT count(*) FROM invite_signups g WHERE g.code_id=i.id AND g.user_id IS NOT NULL AND ` + `{used}` + `),
  (SELECT count(*) FROM invite_signups g WHERE g.code_id=i.id AND g.user_id IS NOT NULL AND ` + `{paid}` + `)`

func inviteColsSQL() string {
	return strings.NewReplacer("{used}", sqlU(sqlUserUsed, "g.user_id"), "{paid}", sqlU(sqlUserPaid, "g.user_id")).Replace(inviteCols)
}

const inviteFrom = ` FROM user_invites i LEFT JOIN users ou ON ou.id=i.owner_id LEFT JOIN plans p ON p.id=i.trial_plan_id `

func scanInvite(row pgx.Row) (map[string]any, error) {
	var id, code, kind, owner, ownerEmail, batch, batchName, channel, note, plan, planName string
	var maxUses *int
	var used, trialDays int
	var expires *time.Time
	var bonus int64
	var disabled bool
	var created time.Time
	var signups, nUsed, nPaid int64
	if err := row.Scan(&id, &code, &kind, &owner, &ownerEmail, &batch, &batchName, &channel, &note, &maxUses, &used, &expires, &bonus, &plan, &planName,
		&trialDays, &disabled, &created, &signups, &nUsed, &nPaid); err != nil {
		return nil, err
	}
	status := "active"
	switch {
	case disabled:
		status = "disabled"
	case expires != nil && !expires.After(time.Now()):
		status = "expired"
	case maxUses != nil && used >= *maxUses:
		status = "exhausted"
	}
	return map[string]any{"id": id, "code": code, "kind": kind, "ownerId": owner, "ownerEmail": ownerEmail, "batchId": batch, "batchName": batchName,
		"channel": channel, "note": note, "maxUses": maxUses, "usedCount": used, "expiresAt": expires, "bonusAmount": amtOf(bonus), "trialPlanId": plan,
		"trialPlanName": planName, "trialDays": trialDays, "disabled": disabled, "status": status, "createdAt": created,
		"signups": signups, "usedUsers": nUsed, "paidUsers": nPaid}, nil
}

// listInvites：GET /platform/invites?kind=admin|personal&q=&channel=&batchId=&status=&page=&pageSize=
func (s *Server) listInvites(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()
	kind := q.Get("kind")
	if kind != "" && kind != "admin" && kind != "personal" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "kind 只能是 admin 或 personal")
		return
	}
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	batch := q.Get("batchId")
	if batch != "" && !uuidRe.MatchString(batch) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "batchId 无效")
		return
	}
	where := ` WHERE ($1 = '' OR i.kind=$1) AND ($2 = '' OR strpos(upper(i.code), upper($2)) > 0 OR strpos(lower(ou.email), lower($2)) > 0 OR strpos(lower(i.note), lower($2)) > 0)
	  AND ($3 = '' OR i.channel=$3) AND ($4 = '' OR i.batch_id=$4::uuid) `
	args := []any{kind, strings.TrimSpace(q.Get("q")), q.Get("channel"), batch}
	var total int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*)`+inviteFrom+where, args...).Scan(&total)
	rows, err := s.DB.Query(ctx, `SELECT `+inviteColsSQL()+inviteFrom+where+` ORDER BY i.created_at DESC, i.code LIMIT `+strconv.Itoa(size)+` OFFSET `+strconv.Itoa((page-1)*size), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		if m, err := scanInvite(rows); err == nil {
			data = append(data, m)
		}
	}
	// 渠道列表（筛选用）
	chs := []string{}
	if cr, err := s.DB.Query(ctx, `SELECT DISTINCT channel FROM user_invites WHERE channel <> '' ORDER BY 1`); err == nil {
		for cr.Next() {
			var c string
			if cr.Scan(&c) == nil {
				chs = append(chs, c)
			}
		}
		cr.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "total": total, "page": page, "pageSize": size, "channels": chs, "settings": s.inviteCfg(ctx)})
}

// patchInvite：PATCH /platform/invites/{id} {disabled?, note?, channel?, maxUses?(0=不限), expiresAt?(null 清除)}
func (s *Server) patchInvite(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in map[string]json.RawMessage
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "invite.not_found", "邀请码不存在")
		return
	}
	sets, args := []string{}, []any{id}
	add := func(col string, v any) {
		args = append(args, v)
		sets = append(sets, fmt.Sprintf("%s=$%d", col, len(args)))
	}
	bad := func() { writeErr(w, http.StatusBadRequest, "invite.invalid", "参数无效") }
	if v, ok := in["disabled"]; ok {
		var b bool
		if json.Unmarshal(v, &b) != nil {
			bad()
			return
		}
		add("disabled", b)
	}
	for _, k := range []string{"note", "channel"} {
		if v, ok := in[k]; ok {
			var x string
			if json.Unmarshal(v, &x) != nil || len([]rune(x)) > 200 {
				bad()
				return
			}
			add(k, strings.TrimSpace(x))
		}
	}
	if v, ok := in["maxUses"]; ok {
		var n *int
		if json.Unmarshal(v, &n) != nil || (n != nil && *n < 0) {
			bad()
			return
		}
		if n != nil && *n == 0 {
			n = nil
		}
		add("max_uses", n)
	}
	if v, ok := in["expiresAt"]; ok {
		var t *time.Time
		if json.Unmarshal(v, &t) != nil {
			bad()
			return
		}
		add("expires_at", t)
	}
	if len(sets) == 0 {
		bad()
		return
	}
	tag, err := s.DB.Exec(ctx, `UPDATE user_invites SET `+strings.Join(sets, ", ")+` WHERE id=$1`, args...)
	if err != nil {
		bad()
		return
	}
	if tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "invite.not_found", "邀请码不存在")
		return
	}
	s.audit(r, "invite.update", "invite", id, in)
	m, _ := scanInvite(s.DB.QueryRow(ctx, `SELECT `+inviteColsSQL()+inviteFrom+` WHERE i.id=$1`, id))
	writeJSON(w, http.StatusOK, m)
}

// disableInviteBatch：POST /platform/invites/batches/{batchId}/disable —— 停用整批。
func (s *Server) disableInviteBatch(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "batchId")
	if !uuidRe.MatchString(id) {
		writeErr(w, http.StatusNotFound, "invite.not_found", "批次不存在")
		return
	}
	tag, err := s.DB.Exec(r.Context(), `UPDATE user_invites SET disabled=true WHERE batch_id=$1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		writeErr(w, http.StatusNotFound, "invite.not_found", "批次不存在")
		return
	}
	s.audit(r, "invite.batch_disable", "invite_batch", id, map[string]any{"count": tag.RowsAffected()})
	writeJSON(w, http.StatusOK, map[string]any{"disabled": tag.RowsAffected()})
}

// inviteSignups：GET /platform/invites/signups?codeId=&inviterId=&channel=&page=&pageSize=&format=csv —— 使用明细。
func (s *Server) inviteSignups(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ctx := r.Context()
	codeID, inviter := q.Get("codeId"), q.Get("inviterId")
	if (codeID != "" && !uuidRe.MatchString(codeID)) || (inviter != "" && !uuidRe.MatchString(inviter)) {
		writeErr(w, http.StatusBadRequest, "request.invalid", "codeId / inviterId 无效")
		return
	}
	csvOut := q.Get("format") == "csv"
	page, _ := strconv.Atoi(q.Get("page"))
	size, _ := strconv.Atoi(q.Get("pageSize"))
	if page < 1 {
		page = 1
	}
	if size < 1 || size > 200 {
		size = 50
	}
	if csvOut {
		page, size = 1, 200000
	}
	where := ` WHERE ($1 = '' OR g.code_id=$1::uuid) AND ($2 = '' OR g.inviter_id=$2::uuid) AND ($3 = '' OR i.channel=$3) `
	args := []any{codeID, inviter, q.Get("channel")}
	from := ` FROM invite_signups g LEFT JOIN user_invites i ON i.id=g.code_id LEFT JOIN users u ON u.id=g.user_id LEFT JOIN users iv ON iv.id=g.inviter_id `
	var total int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*)`+from+where, args...).Scan(&total)
	rows, err := s.DB.Query(ctx, `SELECT g.id, COALESCE(g.user_id::text,''), COALESCE(u.email,''), COALESCE(i.code,''), COALESCE(i.kind,''), COALESCE(i.channel,''),
		COALESCE(iv.email,''), g.ip, g.created_at, `+sqlU(sqlFirstUse, "g.user_id")+`, `+sqlU(sqlFirstPaid, "g.user_id")+`,
		g.invitee_reward_micro, g.invitee_status, g.invitee_note, g.inviter_reward_micro, g.inviter_status, g.inviter_note, g.inviter_rewarded_at`+from+where+
		` ORDER BY g.id DESC LIMIT `+strconv.Itoa(size)+` OFFSET `+strconv.Itoa((page-1)*size), args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var id, eeR, erR int64
		var uid, email, code, kind, ch, ivEmail, ip, eeS, eeN, erS, erN string
		var at time.Time
		var firstUse, firstPaid, rewardedAt *time.Time
		if rows.Scan(&id, &uid, &email, &code, &kind, &ch, &ivEmail, &ip, &at, &firstUse, &firstPaid, &eeR, &eeS, &eeN, &erR, &erS, &erN, &rewardedAt) != nil {
			continue
		}
		data = append(data, map[string]any{"id": id, "userId": uid, "email": email, "code": code, "codeKind": kind, "channel": ch, "inviterEmail": ivEmail,
			"ip": ip, "registeredAt": at, "firstUseAt": firstUse, "firstPaidAt": firstPaid, "inviteeRewardAmount": amtOf(eeR), "inviteeStatus": eeS,
			"inviteeNote": eeN, "inviterRewardAmount": amtOf(erR), "inviterStatus": erS, "inviterNote": erN, "inviterRewardedAt": rewardedAt})
	}
	if csvOut {
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="invite-signups.csv"`)
		_, _ = w.Write([]byte("\xEF\xBB\xBF"))
		cw := csv.NewWriter(w)
		_ = cw.Write([]string{"用户", "邀请码", "类型", "渠道", "邀请人", "注册时间", "首次使用", "首次付费", "被邀请奖励", "被邀请奖励状态", "邀请人奖励", "邀请人奖励状态", "说明"})
		tf := func(t any) string {
			if p, ok := t.(*time.Time); ok && p != nil {
				return p.In(cnZone).Format("2006-01-02 15:04")
			}
			if p, ok := t.(time.Time); ok {
				return p.In(cnZone).Format("2006-01-02 15:04")
			}
			return ""
		}
		for _, d := range data {
			_ = cw.Write([]string{csvSafe(d["email"].(string)), csvSafe(d["code"].(string)), d["codeKind"].(string), csvSafe(d["channel"].(string)), csvSafe(d["inviterEmail"].(string)),
				tf(d["registeredAt"]), tf(d["firstUseAt"]), tf(d["firstPaidAt"]), fmt.Sprint(d["inviteeRewardAmount"]), d["inviteeStatus"].(string),
				fmt.Sprint(d["inviterRewardAmount"]), d["inviterStatus"].(string), csvSafe(strings.TrimSpace(d["inviteeNote"].(string)+" "+d["inviterNote"].(string)))})
		}
		cw.Flush()
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data, "total": total, "page": page, "pageSize": size, "currency": s.currencyOf(ctx)})
}

// inviteChannels：GET /platform/invites/channels —— 按渠道标签统计（推广来源）：码数、注册、已使用、已付费与转化率。个人邀请码记为“用户邀请”。
func (s *Server) inviteChannels(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT CASE WHEN i.kind='personal' THEN '用户邀请' WHEN i.channel='' THEN '未标注' ELSE i.channel END AS ch,
		count(DISTINCT i.id), count(g.id), count(g.id) FILTER (WHERE g.user_id IS NOT NULL AND `+sqlU(sqlUserUsed, "g.user_id")+`),
		count(g.id) FILTER (WHERE g.user_id IS NOT NULL AND `+sqlU(sqlUserPaid, "g.user_id")+`),
		COALESCE(sum(g.invitee_reward_micro) FILTER (WHERE g.invitee_status='granted'),0)::bigint + COALESCE(sum(g.inviter_reward_micro) FILTER (WHERE g.inviter_status='granted'),0)::bigint
		FROM user_invites i LEFT JOIN invite_signups g ON g.code_id=i.id GROUP BY 1 ORDER BY 3 DESC, 1`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	data := []map[string]any{}
	for rows.Next() {
		var ch string
		var codes, reg, used, paid, rew int64
		if rows.Scan(&ch, &codes, &reg, &used, &paid, &rew) != nil {
			continue
		}
		data = append(data, map[string]any{"channel": ch, "codes": codes, "registered": reg, "used": used, "paid": paid,
			"useRate": rateOf(used, reg), "paidRate": rateOf(paid, reg), "rewardAmount": amtOf(rew)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": data})
}

// rateOf：a ÷ b，4 位小数；b 为 0 时 null。
func rateOf(a, b int64) any {
	if b <= 0 {
		return nil
	}
	return math.Round(float64(a)/float64(b)*1e4) / 1e4
}
