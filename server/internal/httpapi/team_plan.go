// Team 版：团队空间的套餐、席位与开通状态。
//
// 团队空间只看团队自己的套餐（org_subscriptions），个人套餐在里面不起作用；反过来也一样。
// 关闭计费（自部署）时团队功能全部开放，不检查套餐与席位。
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

const (
	audiencePersonal = "personal"
	audienceTeam     = "team"

	roleAnalyst       = "00000000-0000-0000-0000-0000000000a4" // 内置角色“数据查看者”
	permBillingManage = "billing:manage"                       // 团队套餐、席位、团队额度；默认只有所有者

	codeTeamPlanRequired = "team.plan_required"
	msgTeamPlanRequired  = "团队还没有可用的 Team 套餐：已有内容可以查看，开通或续费后才能新建、共享、上传和邀请"
)

// dbq 是连接池与事务的公共部分。
type dbq interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// teamErr 是团队相关操作被拒绝的原因。
type teamErr struct {
	Status    int
	Code, Msg string
	Extra     map[string]any
}

func (e *teamErr) Error() string { return e.Msg }

func (e *teamErr) write(w http.ResponseWriter) {
	body := map[string]any{}
	for k, v := range e.Extra {
		body[k] = v
	}
	body["code"], body["message"] = e.Code, i18n.For(w, e.Msg)
	writeJSON(w, e.Status, body)
}

func terr(status int, code, msg string) *teamErr {
	return &teamErr{Status: status, Code: code, Msg: msg}
}

func errTeamPlanRequired() *teamErr {
	return terr(http.StatusForbidden, codeTeamPlanRequired, msgTeamPlanRequired)
}

var errTeamInternal = terr(http.StatusInternalServerError, "internal", "服务器错误")

// ---------- 团队空间的生效套餐 ----------

// teamPlan 是当前空间为团队时 effPlan 附带的信息。
type teamPlan struct {
	OrgID       string
	Seats       int // 有效席位（时段席位 + 加购）
	Shared      bool
	SharedPct   int // 共用额度时单个成员的上限（占总额百分比），0 = 不限
	ExtraOn     bool
	DefaultCap  *int64
	Locked      bool // 开着计费但没有有效的团队套餐
	featuresOff []string
	modelsOff   []string
}

func (g effPlan) teamLocked() bool { return g.Team != nil && g.Team.Locked }

// lockedTeamPlan：没有团队套餐时代替套餐行，所有功能与模型都不可用（nil 表示“不限”，不能用）。
func lockedTeamPlan() *planRow {
	p := &planRow{Tier: -1, AllowedModels: []string{}, Features: map[string]bool{}}
	for k := range planFeatureLabels {
		p.Features[k] = false
	}
	return p
}

// teamGate：orgID 是团队时返回团队套餐；不是团队（含空值、个人空间）返回 false。
func (s *Server) teamGate(ctx context.Context, orgID string, billingOff bool) (effPlan, bool) {
	if orgID == "" {
		return effPlan{}, false
	}
	t := &teamPlan{OrgID: orgID}
	var raw []byte
	var mode string
	var pct *int
	if s.DB.QueryRow(ctx,
		`SELECT o.settings, COALESCE(b.quota_mode,'member'), b.shared_member_pct, COALESCE(b.extra_enabled,false), b.default_member_cap_micro
		 FROM organizations o LEFT JOIN org_billing b ON b.org_id=o.id WHERE o.id=$1 AND o.type='team'`, orgID).
		Scan(&raw, &mode, &pct, &t.ExtraOn, &t.DefaultCap) != nil {
		return effPlan{}, false
	}
	var pol orgPolicy
	_ = json.Unmarshal(raw, &pol)
	t.Shared, t.featuresOff, t.modelsOff = mode == "shared", pol.DisabledFeatures, pol.DisabledModels
	if pct != nil {
		t.SharedPct = *pct
	}
	if billingOff {
		return effPlan{Team: t}, true
	}
	per, err := s.teamPeriod(ctx, s.DB, orgID)
	if err == nil && per != nil {
		if p, err := s.loadPlan(ctx, per.PlanID); err == nil {
			t.Seats = per.Seats
			ends := per.ChainEnd
			return effPlan{planRow: p, EndsAt: &ends, Team: t}, true
		}
	}
	t.Locked = true
	return effPlan{planRow: lockedTeamPlan(), Team: t}, true
}

// modelListed：套餐的模型清单与团队的模型开关都允许。
func (g effPlan) modelListed(slug string) bool {
	if g.planRow != nil && len(g.AllowedModels) > 0 && !slices.Contains(g.AllowedModels, slug) {
		return false
	}
	return !g.modelOff(slug)
}

func (g effPlan) modelOff(slug string) bool {
	return g.Team != nil && slices.Contains(g.Team.modelsOff, slug)
}

func (g effPlan) featureOffByTeam(name string) bool {
	return g.Team != nil && slices.Contains(g.Team.featuresOff, name)
}

// needPlanIn：个人空间提示可升级到哪个套餐；团队空间不推荐个人套餐。
func (s *Server) needPlanIn(ctx context.Context, g effPlan, minTier string) map[string]any {
	if g.Team != nil {
		return nil
	}
	return s.needPlanFor(ctx, minTier)
}

// spaceKey：并发与限频按“用户 @ 空间”分别计数。个人空间沿用用户 id。
func (g effPlan) spaceKey(uid string) string {
	if g.Team == nil {
		return uid
	}
	return uid + "@" + g.Team.OrgID
}

// spaceKeyOf 是限频用的键：每个空间各算各的。
func spaceKeyOf(uid, orgID string) string { return uid + "@" + orgID }

// spaceSQL：$2 是团队时只算该团队里的，否则只算不属于任何团队的。x 是带 org_id 的表别名。
const spaceSQL = ` AND CASE WHEN EXISTS(SELECT 1 FROM organizations o WHERE o.id=$2::uuid AND o.type='team') THEN x.org_id=$2::uuid
  ELSE NOT EXISTS(SELECT 1 FROM organizations o WHERE o.id=x.org_id AND o.type='team') END`

// ---------- 时段与席位 ----------

// teamPeriodInfo 是当前有效的一段套餐。
type teamPeriodInfo struct {
	ID, PlanID, PlanName, Source string
	BaseSeats, Seats             int // 本段席位；含加购的有效席位
	StartsAt, EndsAt             time.Time
	ChainEnd                     time.Time // 连同已续的后续时段，一共到什么时候
}

func (p *teamPeriodInfo) free() bool { return p.Source == "trial" || p.Source == "migration" }

// teamPeriod 返回当前时段；没有返回 nil。用 clock_timestamp()：等锁的事务里 now() 停在事务开始的时刻。
func (s *Server) teamPeriod(ctx context.Context, q dbq, orgID string) (*teamPeriodInfo, error) {
	p := &teamPeriodInfo{}
	err := q.QueryRow(ctx,
		`SELECT b.id::text, b.plan_id::text, p.name, b.source, b.seats, b.starts_at, b.ends_at,
		   b.seats + COALESCE((SELECT sum(a.seats) FROM org_seat_addons a WHERE a.org_id=b.org_id AND a.canceled_at IS NULL
		                       AND a.starts_at<=clock_timestamp() AND a.ends_at>clock_timestamp()),0)::int,
		   (SELECT max(e.ends_at) FROM org_subscriptions e WHERE e.org_id=b.org_id AND e.canceled_at IS NULL)
		 FROM org_subscriptions b JOIN plans p ON p.id=b.plan_id
		 WHERE b.org_id=$1 AND b.canceled_at IS NULL AND b.starts_at<=clock_timestamp() AND b.ends_at>clock_timestamp()
		 ORDER BY b.starts_at DESC LIMIT 1`, orgID).
		Scan(&p.ID, &p.PlanID, &p.PlanName, &p.Source, &p.BaseSeats, &p.StartsAt, &p.EndsAt, &p.Seats, &p.ChainEnd)
	if err == pgx.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return p, nil
}

func (s *Server) activeMembers(ctx context.Context, q dbq, orgID string) (n int) {
	_ = q.QueryRow(ctx, `SELECT count(*) FROM org_members WHERE org_id=$1 AND status='active'`, orgID).Scan(&n)
	return
}

// lockTeam 锁住团队行，之后同一团队的席位、时段变更排队进行。加锁顺序：订单 → 用户 → 团队。
func lockTeam(ctx context.Context, tx pgx.Tx, orgID string) *teamErr {
	var typ, status string
	if !uuidRe.MatchString(orgID) {
		return terr(http.StatusNotFound, "org.not_found", "团队不存在")
	}
	err := tx.QueryRow(ctx, `SELECT type, status FROM organizations WHERE id=$1 FOR NO KEY UPDATE`, orgID).Scan(&typ, &status)
	switch {
	case err == pgx.ErrNoRows:
		return terr(http.StatusNotFound, "org.not_found", "团队不存在")
	case err != nil:
		return errTeamInternal
	case typ != "team":
		return terr(http.StatusBadRequest, "team.required", "个人空间不能添加成员，请先创建一个团队")
	case status != "active":
		return terr(http.StatusConflict, "org.unavailable", "该团队已被停用")
	}
	return nil
}

// takeSeat 检查还有没有空席位。调用方已 lockTeam；billingOff 须在开事务前取好。
func (s *Server) takeSeat(ctx context.Context, tx pgx.Tx, orgID string, billingOff bool) *teamErr {
	if billingOff {
		return nil
	}
	per, err := s.teamPeriod(ctx, tx, orgID)
	if err != nil {
		return errTeamInternal
	}
	if per == nil {
		return terr(http.StatusForbidden, codeTeamPlanRequired, "该团队还没有可用的 Team 套餐，请联系团队所有者开通后再加入")
	}
	if used := s.activeMembers(ctx, tx, orgID); used >= per.Seats {
		e := terr(http.StatusConflict, "team.seats_full", "团队席位已满，请联系团队所有者增加席位")
		e.Extra = map[string]any{"seats": per.Seats, "used": used}
		return e
	}
	return nil
}

// joinTeam 让用户成为成员（调用方已锁团队）。reactivate：指定邮箱的邀请可以让被停用的成员重新加入，公开链接不行。
func (s *Server) joinTeam(ctx context.Context, tx pgx.Tx, orgID, userID, roleID string, reactivate, billingOff bool) (joined bool, te *teamErr) {
	var status string
	err := tx.QueryRow(ctx, `SELECT status FROM org_members WHERE org_id=$1 AND user_id=$2`, orgID, userID).Scan(&status)
	if err != nil && err != pgx.ErrNoRows {
		return false, errTeamInternal
	}
	if status == "active" {
		return false, nil
	}
	if status != "" && !reactivate {
		return false, terr(http.StatusForbidden, "member.disabled", "你在该团队中已被停用，请联系团队管理员")
	}
	if te := s.takeSeat(ctx, tx, orgID, billingOff); te != nil {
		return false, te
	}
	if _, err := tx.Exec(ctx, `INSERT INTO org_members (org_id,user_id,role_id) VALUES ($1,$2,$3)
		ON CONFLICT (org_id,user_id) DO UPDATE SET status='active', role_id=EXCLUDED.role_id, joined_at=now()`, orgID, userID, roleID); err != nil {
		return false, errTeamInternal
	}
	return true, nil
}

// ---------- 没有团队套餐时：能看，不能新建 ----------

// teamOpenPaths：没有团队套餐时仍然放行的写操作（个人账号、账单、成员与资料管理）。DELETE 一律放行。
var teamOpenPaths = regexp.MustCompile(`^/api/v1/(me|auth|orgs|invitations|redeem|payments|support|announcements|platform|memories|desktop)(/|$)` +
	`|^/api/v1/console/(org|members/[^/]+)(/|$)|^/api/v1/team/(billing|quote|setup|members/[^/]+/cap)(/|$)|^/api/v1/console/invitations/[^/]+/decline$`)

// teamOpenPatch：改名、归档、停用这类不产生新内容的修改；共享与换知识库在 patchChatTeam 里另外检查。
var teamOpenPatch = regexp.MustCompile(`^/api/v1/(chats|tasks)/[^/]+$`)

// teamPlanGuard：当前空间是团队且没有有效套餐时，拦下新建、共享、上传、邀请等写操作，统一返回 team.plan_required；已不是团队成员的同样拦下。
func (s *Server) teamPlanGuard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions, http.MethodDelete:
			next.ServeHTTP(w, r)
			return
		}
		if teamOpenPaths.MatchString(r.URL.Path) || (r.Method == http.MethodPatch && teamOpenPatch.MatchString(r.URL.Path)) {
			next.ServeHTTP(w, r)
			return
		}
		c := claimsOf(r)
		if !s.teamAccessOK(r.Context(), c.UserID, c.OrgID) { // 被移除、停用后，旧令牌不能再往团队里写内容
			terr(http.StatusForbidden, "org.not_member", "你不属于该组织").write(w)
			return
		}
		if s.teamLocked(r.Context(), c.OrgID) {
			errTeamPlanRequired().write(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// teamLocked：orgID 是团队，开着计费，且没有有效套餐。
func (s *Server) teamLocked(ctx context.Context, orgID string) bool {
	if orgID == "" || s.billingCfg(ctx).Disabled {
		return false
	}
	var locked bool
	_ = s.DB.QueryRow(ctx, `SELECT NOT EXISTS(SELECT 1 FROM org_subscriptions b WHERE b.org_id=o.id AND b.canceled_at IS NULL AND b.starts_at<=now() AND b.ends_at>now())
		FROM organizations o WHERE o.id=$1 AND o.type='team'`, orgID).Scan(&locked)
	return locked
}

// requireTeamSpace：成员、角色、邀请的新增与修改只在团队里有；个人空间不能有别的成员。
func (s *Server) requireTeamSpace(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var typ string
		_ = s.DB.QueryRow(r.Context(), `SELECT type FROM organizations WHERE id=$1`, claimsOf(r).OrgID).Scan(&typ)
		if typ != "team" {
			writeErr(w, http.StatusBadRequest, "team.required", "个人空间不能添加成员，请先创建一个团队")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// ---------- 套餐里的团队字段 ----------

type planTeam struct {
	Audience      string
	SeatMin       int
	SeatMax       int
	SeatPrice     int64 // 分 / 席位 / 周期；0 = 不在线出售
	BillingPeriod string
}

const planTeamCols = `p.audience, p.seat_min, p.seat_max, p.seat_price, p.billing_period`

func (t *planTeam) dest() []any {
	return []any{&t.Audience, &t.SeatMin, &t.SeatMax, &t.SeatPrice, &t.BillingPeriod}
}

// periodDays：一个计费周期的天数。
func (t planTeam) periodDays() int {
	if t.BillingPeriod == "year" {
		return 365
	}
	return 30
}

func (t planTeam) json(j map[string]any) {
	j["audience"], j["billingPeriod"], j["periodDays"] = t.Audience, t.BillingPeriod, t.periodDays()
	j["seatMin"], j["seatMax"] = t.SeatMin, t.SeatMax
	j["seatPriceCents"], j["seatPriceAmount"] = t.SeatPrice, float64(t.SeatPrice)/100
}

type planTeamIn struct {
	Audience       *string `json:"audience"` // 只在新建时可设
	SeatMin        *int    `json:"seatMin"`
	SeatMax        *int    `json:"seatMax"`
	SeatPriceCents *int64  `json:"seatPriceCents"`
	BillingPeriod  *string `json:"billingPeriod"`
}

// applyPlanTeamIn 合并并校验团队字段；返回非空字符串表示校验失败。
func applyPlanTeamIn(p *planRow, in *planTeamIn, create bool) string {
	t := &p.Team
	if in.Audience != nil && *in.Audience != t.Audience {
		if !create {
			return "套餐的适用对象创建后不能修改"
		}
		if *in.Audience != audiencePersonal && *in.Audience != audienceTeam {
			return "适用对象只能是 personal 或 team"
		}
		t.Audience = *in.Audience
		if t.Audience == audienceTeam {
			t.SeatMin, t.SeatMax = 2, 200
		}
	}
	if in.BillingPeriod != nil {
		if *in.BillingPeriod != "month" && *in.BillingPeriod != "year" {
			return "计费周期只能是 month 或 year"
		}
		t.BillingPeriod = *in.BillingPeriod
	}
	if in.SeatMin != nil {
		t.SeatMin = *in.SeatMin
	}
	if in.SeatMax != nil {
		t.SeatMax = *in.SeatMax
	}
	if t.SeatMin < 1 || t.SeatMax < t.SeatMin || t.SeatMax > 10000 {
		return "席位范围无效：最少 1 席，最多 10000 席，且上限不小于下限"
	}
	if in.SeatPriceCents != nil {
		if *in.SeatPriceCents < 0 || *in.SeatPriceCents > 100_000_000 {
			return "每席位价格超出范围"
		}
		t.SeatPrice = *in.SeatPriceCents
	}
	if t.Audience == audienceTeam && p.IsDefault {
		return "团队套餐不能设为默认套餐"
	}
	return ""
}

// savePlanTeam 写入团队字段（与 savePlan 同一事务，单独一条语句，少和别处的改动冲突）。
func savePlanTeam(ctx context.Context, tx pgx.Tx, p *planRow) error {
	_, err := tx.Exec(ctx, `UPDATE plans SET audience=$2, seat_min=$3, seat_max=$4, seat_price=$5, billing_period=$6 WHERE id=$1`,
		p.ID, p.Team.Audience, p.Team.SeatMin, p.Team.SeatMax, p.Team.SeatPrice, p.Team.BillingPeriod)
	return err
}

// teamPlanByRef：id 或 slug → 团队套餐；个人套餐返回 nil。
func (s *Server) teamPlanByRef(ctx context.Context, ref string) *planRow {
	p, err := s.loadPlan(ctx, ref)
	if err != nil || p.Team.Audience != audienceTeam {
		return nil
	}
	return p
}

// defaultTeamPlan：试用与管理员发放的缺省套餐：slug 为 team 的优先，否则最早建的团队套餐。
func (s *Server) defaultTeamPlan(ctx context.Context) *planRow {
	p, err := scanPlan(s.DB.QueryRow(ctx, `SELECT `+planCols+` FROM plans p WHERE p.audience='team' ORDER BY (p.slug='team') DESC NULLS LAST, p.created_at LIMIT 1`))
	if err != nil {
		return nil
	}
	return p
}

// ---------- 平台设置 ----------

const defaultTrialSeats = 5

// validateTeamSettings 校验 PUT /platform/settings/team。
func validateTeamSettings(v json.RawMessage) (json.RawMessage, string) {
	var in teamSettings
	if json.Unmarshal(v, &in) != nil {
		return nil, `team 应形如 {"embedModel":"","trialDays":0,"trialSeats":5}`
	}
	in.EmbedModel = strings.TrimSpace(in.EmbedModel)
	if in.TrialDays < 0 || in.TrialDays > 365 {
		return nil, "新团队试用天数应在 0 到 365 之间"
	}
	if in.TrialSeats == 0 {
		in.TrialSeats = defaultTrialSeats
	}
	if in.TrialSeats < 1 || in.TrialSeats > 1000 {
		return nil, "试用席位应在 1 到 1000 之间"
	}
	b, _ := json.Marshal(in)
	return b, ""
}

// startTrial：平台设置了试用天数时，给新团队开通一次试用（每个创建者只有一次）。在建团队的事务里调用。
func (s *Server) startTrial(ctx context.Context, tx pgx.Tx, orgID, userID string, cfg teamSettings, plan *planRow) error {
	if cfg.TrialDays <= 0 || plan == nil {
		return nil
	}
	tag, err := tx.Exec(ctx, `UPDATE users SET team_trial_used_at=now() WHERE id=$1 AND team_trial_used_at IS NULL`, userID)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	seats := min(max(cfg.TrialSeats, plan.Team.SeatMin), plan.Team.SeatMax)
	_, err = s.startPeriod(ctx, tx, periodIn{OrgID: orgID, PlanID: plan.ID, Seats: seats, Days: cfg.TrialDays, Source: "trial", By: userID})
	return err
}

