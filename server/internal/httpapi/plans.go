package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 精细套餐：额度、限制与功能开关。
// 没有有效订阅的用户使用默认套餐；没有默认套餐时不做任何限制（保持旧行为）。

// planFeatureLabels 是功能开关名与中文名；缺省全部开启。
var planFeatureLabels = map[string]string{
	"webSearch":      "联网搜索",
	"research":       "研究模式",
	"sandbox":        "云端沙箱",
	"code":           "Code 会话",
	"mcp":            "MCP 连接器",
	"skills":         "技能",
	"transcribe":     "语音听写",
	"speech":         "语音朗读",
	"artifactShare":  "产物分享",
	"memory":         "记忆",
	"apiAccess":      "开放 API",
	"scheduledTasks": "定时任务",
	"imageGen":       "图片生成",
	"videoGen":       "视频生成",
	"remoteControl":  "远程控制电脑",
	"remoteWrite":    "远程写入与命令",
	"codeAgent":      "高级编码代理",
}

// planFeatureDefaultOff 是缺省关闭的功能开关：只有套餐显式开启才可用（没有套餐时也视为关闭）。
var planFeatureDefaultOff = map[string]bool{"remoteWrite": true}

var planFeatureOrder = []string{"webSearch", "research", "sandbox", "code", "mcp", "skills", "transcribe", "speech", "artifactShare", "memory", "apiAccess", "scheduledTasks", "imageGen", "videoGen", "remoteControl", "remoteWrite", "codeAgent"}

// planLimits 中 0 表示不限。
type planLimits struct {
	MaxProjects       int `json:"maxProjects"`
	MaxStorageMB      int `json:"maxStorageMB"`
	MaxFileMB         int `json:"maxFileMB"`
	MaxScheduledTasks int `json:"maxScheduledTasks"`
	MaxAPIKeys        int `json:"maxApiKeys"`
	// 图片 / 视频生成：每天次数、生成结果总容量（MB）
	MaxGenerationsPerDay int `json:"maxGenerationsPerDay"`
	MaxMediaStorageMB    int `json:"maxMediaStorageMB"`
	// 联网搜索：每天搜索次数（0 = 不限）
	MaxSearchesPerDay int `json:"maxSearchesPerDay"`
	// 远程控制：已注册设备数上限（0 = 默认 10 台）、每天远程工具调用次数（0 = 不限）
	MaxDevices        int `json:"maxDevices"`
	RemoteCallsPerDay int `json:"remoteCallsPerDay"`
	// 视频理解：单个视频时长上限（分钟，0 = 不限）
	MaxVideoMinutes int `json:"maxVideoMinutes"`
}

var planLimitLabels = map[string]string{
	"maxProjects": "项目数", "maxStorageMB": "文件总容量(MB)", "maxFileMB": "单个文件大小(MB)",
	"maxScheduledTasks": "定时任务数", "maxApiKeys": "API Key 数",
	"maxGenerationsPerDay": "每日生成次数", "maxMediaStorageMB": "生成结果总容量(MB)",
	"maxSearchesPerDay": "每日联网搜索次数",
	"maxDevices":        "设备数", "remoteCallsPerDay": "每日远程调用次数",
	"maxVideoMinutes": "单个视频时长(分钟)",
}

type planRow struct {
	ID, Name, Description string
	Slug                  string // 固定 slug（free / plus / pro / elite / ultra / max），自建套餐可为空
	Tier                  int    // 档位序号：free0 … max5；模型 minTier 的序号 <= Tier 才可用
	Limit5hMicro          int64  // 5 小时滚动窗口金额限额（微单位），0 = 不限
	Limit7dMicro          int64  // 7 天滚动窗口金额限额（微单位），0 = 不限
	MonthlyPriceCents     int64  // 套餐参考月价（分），用于“套餐价格 vs 实际模型成本”盈亏分析；0 时自动回退价目表
	ImageQuota            imageQuota
	IsDefault             bool
	CreditsPerCycle       int64 // 旧字段（已废弃）：由 QuotaMicro 派生
	QuotaMicro            int64 // 已废弃：兑换套餐码时可选发放到余额的额度（微单位）；计费不再依赖
	CycleDays             int
	AllowedModels         []string
	RateLimitRpm          int
	Concurrency           int
	Limits                planLimits
	Features              map[string]bool
	Site                  planSite // 官网展示（plan_site.go）
	CreatedAt             time.Time
	Team                  planTeam // 适用对象与席位（team_plan.go）
	hideVideo             bool // 平台关闭了视频生成：对用户端的功能清单隐藏 videoGen（管理端不受影响）
}

const planCols = `p.id::text, p.name, p.description, p.is_default, p.credits_per_cycle, p.quota_micro, p.cycle_days, p.allowed_models, p.rate_limit_rpm,
  p.site_visible, p.site_highlight, p.site_sort, p.site_price, p.site_cta_url, p.site_text,
  p.concurrency, p.max_projects, p.max_storage_mb, p.max_file_mb, p.max_scheduled_tasks, p.max_api_keys, p.max_generations_per_day, p.max_media_storage_mb, p.features, p.created_at,
  COALESCE(p.slug,''), p.tier, p.limit_5h_micro, p.limit_7d_micro, p.img_basic_day, p.img_basic_7d, p.img_adv_day, p.img_adv_7d, p.max_searches_per_day,
  p.max_devices, p.remote_calls_per_day, p.max_video_minutes, p.monthly_price_cents, ` + planTeamCols

func scanPlan(row pgx.Row, extra ...any) (*planRow, error) {
	p := &planRow{}
	var feats []byte
	dest := append(append([]any{&p.ID, &p.Name, &p.Description, &p.IsDefault, &p.CreditsPerCycle, &p.QuotaMicro, &p.CycleDays, &p.AllowedModels, &p.RateLimitRpm,
		&p.Site.Visible, &p.Site.Highlight, &p.Site.Sort, &p.Site.Price, &p.Site.CTAURL, &p.Site.Text,
		&p.Concurrency, &p.Limits.MaxProjects, &p.Limits.MaxStorageMB, &p.Limits.MaxFileMB, &p.Limits.MaxScheduledTasks, &p.Limits.MaxAPIKeys, &p.Limits.MaxGenerationsPerDay, &p.Limits.MaxMediaStorageMB, &feats, &p.CreatedAt,
		&p.Slug, &p.Tier, &p.Limit5hMicro, &p.Limit7dMicro, &p.ImageQuota.BasicPerDay, &p.ImageQuota.BasicPer7d, &p.ImageQuota.AdvancedPerDay, &p.ImageQuota.AdvancedPer7d, &p.Limits.MaxSearchesPerDay,
		&p.Limits.MaxDevices, &p.Limits.RemoteCallsPerDay, &p.Limits.MaxVideoMinutes, &p.MonthlyPriceCents}, p.Team.dest()...), extra...)
	if err := row.Scan(dest...); err != nil {
		return nil, err
	}
	if p.AllowedModels == nil {
		p.AllowedModels = []string{}
	}
	p.Features = map[string]bool{}
	_ = json.Unmarshal(feats, &p.Features)
	return p, nil
}

// feature：缺省视为开启；planFeatureDefaultOff 里的开关缺省关闭。
func (p *planRow) feature(name string) bool {
	if p == nil {
		return !planFeatureDefaultOff[name]
	}
	v, ok := p.Features[name]
	if !ok {
		return !planFeatureDefaultOff[name]
	}
	return v
}

// featureMap 返回完整的功能开关。
func (p *planRow) featureMap() map[string]bool {
	out := make(map[string]bool, len(planFeatureOrder))
	for _, k := range planFeatureOrder {
		if k == "videoGen" && p != nil && p.hideVideo {
			continue
		}
		out[k] = p.feature(k)
	}
	return out
}

func (p *planRow) json() map[string]any {
	j := map[string]any{
		"id": p.ID, "name": p.Name, "description": p.Description, "isDefault": p.IsDefault,
		"creditsPerCycle": p.CreditsPerCycle, "quotaAmount": amtOf(p.QuotaMicro), "cycleDays": p.CycleDays, "allowedModels": p.AllowedModels,
		"rateLimitRpm": p.RateLimitRpm, "concurrency": p.Concurrency, "limits": p.Limits, "features": p.featureMap(),
		"site": p.Site,
		"createdAt": p.CreatedAt,
		"slug":               p.Slug, "tier": p.Tier, "limit5hAmount": amtOf(p.Limit5hMicro), "limit7dAmount": amtOf(p.Limit7dMicro), "imageQuota": p.ImageQuota,
		"monthlyPriceCents":  p.MonthlyPriceCents, "monthlyPriceAmount": float64(p.MonthlyPriceCents) / 100.0,
	}
	p.Team.json(j)
	return j
}

func (s *Server) planJSON(ctx context.Context, p *planRow) map[string]any {
	j := p.json()
	j["currency"] = s.currencyOf(ctx)
	return j
}

// effPlan 是用户当前生效的套餐：有效订阅优先，其次默认套餐；都没有时 plan 为 nil（不限制）。
type effPlan struct {
	*planRow
	EndsAt  *time.Time
	noVideo bool // 平台总开关关闭了视频生成
	Team    *teamPlan // 当前空间是团队时非空（team_plan.go）
}

// planGate 返回用户在 orgID 这个空间里的生效套餐：团队空间看团队套餐，其余看个人套餐的限制与功能开关（每次调用查一次库，不缓存，保证管理员改动立刻生效）。
func (s *Server) planGate(ctx context.Context, userID, orgID string) effPlan {
	g := s.planGateRaw(ctx, userID, orgID)
	if !s.videoEnabled(ctx) {
		g.noVideo = true
		if g.planRow != nil {
			cp := *g.planRow
			cp.hideVideo = true
			g.planRow = &cp
		}
	}
	return g
}

func (s *Server) planGateRaw(ctx context.Context, userID, orgID string) effPlan {
	off := s.billingCfg(ctx).Disabled
	if g, ok := s.teamGate(ctx, orgID, off); ok {
		return g
	}
	if off { // 开放模式：没有套餐 = 不限
		return effPlan{}
	}
	var ends time.Time
	p, err := scanPlan(s.DB.QueryRow(ctx,
		`SELECT `+planCols+`, sub.ends_at FROM subscriptions sub JOIN plans p ON p.id=sub.plan_id
		 WHERE sub.user_id=$1 AND sub.ends_at>now() ORDER BY p.tier DESC, sub.ends_at DESC LIMIT 1`, userID), &ends)
	if err == nil {
		return effPlan{planRow: p, EndsAt: &ends}
	}
	if p, err := scanPlan(s.DB.QueryRow(ctx, `SELECT `+planCols+` FROM plans p WHERE p.is_default LIMIT 1`)); err == nil {
		return effPlan{planRow: p}
	}
	return effPlan{}
}

func (g effPlan) feature(name string) bool {
	if (name == "videoGen" && g.noVideo) || g.featureOffByTeam(name) {
		return false
	}
	return g.planRow.feature(name)
}

// featureMap 是用户端看到的功能开关（含团队自己的开关）。
func (g effPlan) featureMap() map[string]bool {
	p := g.planRow
	if p == nil {
		p = &planRow{hideVideo: g.noVideo}
	}
	out := p.featureMap()
	for k := range out {
		out[k] = out[k] && !g.featureOffByTeam(k)
	}
	return out
}

// limits 返回生效套餐的限额；没有套餐时为零值（不限）。
func (g effPlan) limits() planLimits {
	if g.planRow == nil {
		return planLimits{}
	}
	return g.Limits
}

func (g effPlan) concurrencyLimit() int {
	if g.planRow == nil {
		return 0
	}
	return g.Concurrency
}

// ---------- 拒绝响应 ----------

func featureLabel(feat string) string {
	if l, ok := planFeatureLabels[feat]; ok {
		return l
	}
	return feat
}

func writeFeatureOff(w http.ResponseWriter, feat string) {
	writeJSON(w, http.StatusForbidden, map[string]any{"code": "plan.feature_disabled", "message": "当前套餐不包含" + featureLabel(feat), "feature": feat})
}

func writeLimitReached(w http.ResponseWriter, key string, max int) {
	writeJSON(w, http.StatusForbidden, map[string]any{
		"code": "plan.limit_reached", "message": fmt.Sprintf("已达到当前套餐的%s上限（%d）", planLimitLabels[key], max), "limit": key, "max": max,
	})
}

// featureDenied 在套餐关闭了该功能时写 403 并返回 true。
func (s *Server) featureDenied(w http.ResponseWriter, ctx context.Context, userID, orgID, feat string) bool {
	g := s.planGate(ctx, userID, orgID)
	if g.feature(feat) {
		return false
	}
	if g.teamLocked() {
		errTeamPlanRequired().write(w)
		return true
	}
	if g.featureOffByTeam(feat) {
		writeJSON(w, http.StatusForbidden, map[string]any{"code": "plan.feature_disabled", "message": i18n.For(w, "团队管理员已关闭"+featureLabel(feat)), "feature": feat, "scope": "team"})
		return true
	}
	writeFeatureOff(w, feat)
	return true
}

// ---------- 并发（进程内）----------

type concGate struct {
	mu sync.Mutex
	m  map[string]int
}

// acquire 占一个名额；limit<=0 不限制（仍计数，供 /me/plan 显示）。
func (c *concGate) acquire(uid string, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]int{}
	}
	if limit > 0 && c.m[uid] >= limit {
		return false
	}
	c.m[uid]++
	return true
}

func (c *concGate) release(uid string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m[uid]--; c.m[uid] <= 0 {
		delete(c.m, uid)
	}
}

func (c *concGate) current(uid string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.m[uid]
}

// ---------- 用量 ----------

type planUsage struct {
	Projects       int     `json:"projects"`
	StorageMB      float64 `json:"storageMB"`
	ScheduledTasks int     `json:"scheduledTasks"`
	APIKeys        int     `json:"apiKeys"`
	Concurrent     int     `json:"concurrent"`
	// 图片 / 视频生成：今天提交的次数（不含失败与取消）、生成结果占用的容量
	GenerationsToday int     `json:"generationsToday"`
	MediaStorageMB   float64 `json:"mediaStorageMB"`
	// 今天（UTC）已用的联网搜索次数
	SearchesToday int `json:"searchesToday"`
	// 远程控制：已注册（未吊销）的设备数、今天（UTC）的远程工具调用次数
	Devices          int `json:"devices"`
	RemoteCallsToday int `json:"remoteCallsToday"`
}

func (s *Server) countProjects(ctx context.Context, uid, orgID string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM projects x WHERE owner_id=$1`+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}

func (s *Server) storageBytes(ctx context.Context, uid, orgID string) (n int64) {
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(size),0) FROM files x WHERE owner_id=$1`+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}

func (s *Server) countTasks(ctx context.Context, uid, orgID string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM scheduled_tasks x WHERE user_id=$1`+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}

func (s *Server) countAPIKeys(ctx context.Context, uid, orgID string) (n int) {
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM api_keys x WHERE user_id=$1 AND revoked_at IS NULL`+spaceSQL, uid, nullIfEmpty(orgID)).Scan(&n)
	return
}

// ---------- 用户端：GET /me/plan ----------

func (s *Server) myPlan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	uid, orgID := claimsOf(r).UserID, claimsOf(r).OrgID
	g := s.planGate(ctx, uid, orgID)
	res := map[string]any{
		"name": "", "endsAt": nil, "isDefault": false, "limits": planLimits{}, "features": g.featureMap(),
		"concurrency": 0, "rateLimitRpm": 0, "allowedModels": []string{},
		"usage": planUsage{
			Projects: s.countProjects(ctx, uid, orgID), StorageMB: float64(s.storageBytes(ctx, uid, orgID)>>10) / 1024, // 精度到 KB
			ScheduledTasks: s.countTasks(ctx, uid, orgID), APIKeys: s.countAPIKeys(ctx, uid, orgID), Concurrent: s.conc.current(g.spaceKey(uid)),
			GenerationsToday: s.countGenerationsToday(ctx, uid, orgID), MediaStorageMB: float64(s.mediaStorageBytes(ctx, uid, orgID)) / (1 << 20), SearchesToday: s.countSearchesToday(ctx, uid, orgID),
			Devices: s.countDevices(ctx, uid), RemoteCallsToday: s.countRemoteCallsToday(ctx, uid),
		},
	}
	res["currency"], res["balanceAmount"] = s.currencyOf(ctx), amtOf(s.balanceMicro(ctx, uid))
	res["quotaAmount"], res["creditsPerCycle"] = 0.0, 0
	if g.planRow != nil {
		res["quotaAmount"], res["creditsPerCycle"] = amtOf(g.QuotaMicro), g.CreditsPerCycle
		res["id"], res["name"], res["description"], res["isDefault"] = g.ID, g.Name, g.Description, g.IsDefault
		res["endsAt"], res["limits"], res["features"] = g.EndsAt, g.Limits, g.featureMap()
		res["concurrency"], res["rateLimitRpm"], res["allowedModels"] = g.Concurrency, g.RateLimitRpm, g.AllowedModels
	}
	// 滚动窗口限额、额外用量、图片额度、被档位挡住的模型
	cur := s.currencyOf(ctx)
	q := s.quotaOf(ctx, uid, g)
	bal, extraOn := s.balanceMicro(ctx, uid), s.extraUsageEnabled(ctx, uid)
	if g.Team != nil { // 团队空间：额外用量是团队额度，与个人积分无关
		bal, extraOn = s.teamCreditMicro(ctx, orgID), g.Team.ExtraOn
		res["balanceAmount"], res["team"] = amtOf(bal), s.teamPlanJSON(ctx, uid, g, q, cur)
	}
	res["tier"], res["slug"] = 0, ""
	res["limit5hAmount"], res["limit7dAmount"] = 0.0, 0.0
	if g.planRow != nil {
		res["tier"], res["slug"] = g.Tier, g.Slug
		res["limit5hAmount"], res["limit7dAmount"] = amtOf(g.Limit5hMicro), amtOf(g.Limit7dMicro)
	}
	res["limited"] = q.Limited
	res["windows"] = map[string]any{"fiveHour": q.W5.json(cur), "sevenDay": q.W7.json(cur)}
	res["limitsResetAt"] = s.limitsResetAt(ctx, uid)
	res["usageRegion"] = s.usageRegion(ctx)
	res["extraUsage"] = map[string]any{"enabled": extraOn, "creditsAmount": amtOf(bal), "currency": cur}
	res["extraCreditsAmount"] = amtOf(bal)
	imgs := map[string]any{}
	for _, tier := range []string{"basic", "advanced"} {
		day, week := s.imageQuotaState(ctx, uid, orgID, g, tier)
		imgs[tier] = map[string]any{"perDay": day.json(), "per7d": week.json()}
	}
	res["images"] = imgs
	res["lockedModels"] = s.lockedModels(ctx, uid, claimsOf(r).OrgID, g)
	writeJSON(w, http.StatusOK, res)
}

// lockedModels：对话模型里因套餐档位不够而用不了的（套餐白名单、组织 / 路由限制仍然先生效），给客户端显示“升级后可用”。
func (s *Server) lockedModels(ctx context.Context, uid, orgID string, g effPlan) []map[string]any {
	out := []map[string]any{}
	if g.planRow == nil {
		return out
	}
	rows, err := s.DB.Query(ctx,
		`SELECT `+modelCols+` FROM models m
		 WHERE m.enabled AND NOT (m.capabilities && `+nonChatCapsSQL+`) AND `+modelAllowedSQL+` AND `+routeUsableSQL+` ORDER BY m.display_name`,
		nullIfEmpty(g.ID), nullIfEmpty(orgID))
	if err != nil {
		return out
	}
	need := map[string]any{}
	for _, m := range scanModels(rows) {
		if g.tierOK(m.MinTier) || !g.modelListed(m.Slug) {
			continue
		}
		it := map[string]any{"id": m.Slug, "displayName": m.DisplayName, "minTier": m.MinTier, "locked": true, "needTier": m.MinTier}
		out = append(out, it)
		if _, ok := need[m.MinTier]; !ok {
			need[m.MinTier] = s.needPlanIn(ctx, g, m.MinTier)
		}
		it["needPlan"] = need[m.MinTier]
	}
	return out
}

// ---------- 管理端 ----------

type planIn struct {
	Name            *string   `json:"name"`
	Description     *string   `json:"description"`
	IsDefault       *bool     `json:"isDefault"`
	CreditsPerCycle *int64    `json:"creditsPerCycle"` // 旧字段：积分，按 creditValue 换算
	QuotaAmount     *float64  `json:"quotaAmount"`     // 每周期发放额度（币种单位）
	CycleDays       *int      `json:"cycleDays"`
	AllowedModels   *[]string `json:"allowedModels"`
	RateLimitRpm    *int      `json:"rateLimitRpm"`
	Concurrency     *int      `json:"concurrency"`
	Limits          *struct {
		MaxProjects          *int `json:"maxProjects"`
		MaxStorageMB         *int `json:"maxStorageMB"`
		MaxFileMB            *int `json:"maxFileMB"`
		MaxScheduledTasks    *int `json:"maxScheduledTasks"`
		MaxAPIKeys           *int `json:"maxApiKeys"`
		MaxGenerationsPerDay *int `json:"maxGenerationsPerDay"`
		MaxMediaStorageMB    *int `json:"maxMediaStorageMB"`
		MaxSearchesPerDay    *int `json:"maxSearchesPerDay"`
		MaxDevices           *int `json:"maxDevices"`
		RemoteCallsPerDay    *int `json:"remoteCallsPerDay"`
		MaxVideoMinutes      *int `json:"maxVideoMinutes"`
	} `json:"limits"`
	Features map[string]bool `json:"features"`
	Site     *planSiteIn     `json:"site"` // 官网展示（plan_site.go）

	Slug               *string  `json:"slug"` // 仅创建时可设；小写字母、数字、连字符
	Tier               *int     `json:"tier"`
	Limit5hAmount      *float64 `json:"limit5hAmount"`
	Limit7dAmount      *float64 `json:"limit7dAmount"`
	MonthlyPriceAmount *float64 `json:"monthlyPriceAmount"`
	MonthlyPriceCents  *int64   `json:"monthlyPriceCents"`
	planTeamIn                  // audience / seatMin / seatMax / seatPriceCents / billingPeriod
	ImageQuota    *struct {
		BasicPerDay    *int `json:"basicPerDay"`
		BasicPer7d     *int `json:"basicPer7d"`
		AdvancedPerDay *int `json:"advancedPerDay"`
		AdvancedPer7d  *int `json:"advancedPer7d"`
	} `json:"imageQuota"`
}

var planSlugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func inRange(v *int, lo, hi int, label string) string {
	if v != nil && (*v < lo || *v > hi) {
		return fmt.Sprintf("%s应在 %d 到 %d 之间", label, lo, hi)
	}
	return ""
}

// applyPlanIn 校验并把请求里出现的字段合并到 p；返回非空字符串表示校验失败。
func applyPlanIn(p *planRow, in *planIn, cfg billingCfg) string {
	if in.Name != nil {
		n := strings.TrimSpace(*in.Name)
		if n == "" || utf8.RuneCountInString(n) > 60 {
			return "套餐名称必填，且不超过 60 个字符"
		}
		p.Name = n
	}
	if in.Description != nil {
		if utf8.RuneCountInString(*in.Description) > 500 {
			return "描述不超过 500 个字符"
		}
		p.Description = *in.Description
	}
	if in.IsDefault != nil {
		p.IsDefault = *in.IsDefault
	}
	if in.QuotaAmount != nil {
		if math.IsNaN(*in.QuotaAmount) || *in.QuotaAmount < 0 || *in.QuotaAmount > 1e9 {
			return "每周期额度应在 0 到 1000000000 之间"
		}
		p.QuotaMicro = microOf(*in.QuotaAmount)
	} else if in.CreditsPerCycle != nil {
		if *in.CreditsPerCycle < 0 || *in.CreditsPerCycle > 1_000_000_000_000 {
			return "每周期积分应在 0 到 1000000000000 之间"
		}
		p.QuotaMicro = cfg.microFromCredits(*in.CreditsPerCycle)
	}
	if in.Tier != nil {
		if *in.Tier < 0 || *in.Tier > 100 {
			return "档位 tier 应在 0 到 100 之间"
		}
		p.Tier = *in.Tier
	}
	for _, c := range []struct {
		v    *float64
		name string
		dst  *int64
	}{{in.Limit5hAmount, "5 小时限额", &p.Limit5hMicro}, {in.Limit7dAmount, "7 天限额", &p.Limit7dMicro}} {
		if c.v == nil {
			continue
		}
		if math.IsNaN(*c.v) || *c.v < 0 || *c.v > 1e9 {
			return c.name + "应在 0 到 1000000000 之间（0 表示不限）"
		}
		*c.dst = microOf(*c.v)
	}
	if in.MonthlyPriceCents != nil {
		if *in.MonthlyPriceCents < 0 || *in.MonthlyPriceCents > 100_000_000 {
			return "套餐参考月价超出范围"
		}
		p.MonthlyPriceCents = *in.MonthlyPriceCents
	} else if in.MonthlyPriceAmount != nil {
		if math.IsNaN(*in.MonthlyPriceAmount) || *in.MonthlyPriceAmount < 0 || *in.MonthlyPriceAmount > 1_000_000 {
			return "套餐参考月价应在 0 到 1000000 之间"
		}
		p.MonthlyPriceCents = int64(math.Round(*in.MonthlyPriceAmount * 100))
	}
	if q := in.ImageQuota; q != nil {
		for _, c := range []struct {
			v     *int
			label string
			dst   *int
		}{{q.BasicPerDay, "基础图片每天张数", &p.ImageQuota.BasicPerDay}, {q.BasicPer7d, "基础图片每 7 天张数", &p.ImageQuota.BasicPer7d},
			{q.AdvancedPerDay, "高级图片每天张数", &p.ImageQuota.AdvancedPerDay}, {q.AdvancedPer7d, "高级图片每 7 天张数", &p.ImageQuota.AdvancedPer7d}} {
			if c.v == nil {
				continue
			}
			if *c.v < -1 || *c.v > 1_000_000 {
				return c.label + "应在 -1 到 1000000 之间（0 不限，-1 不可用）"
			}
			*c.dst = *c.v
		}
	}
	for _, c := range []struct {
		v      *int
		lo, hi int
		label  string
		dst    *int
	}{
		{in.CycleDays, 1, 3650, "周期天数", &p.CycleDays},
		{in.RateLimitRpm, 0, 100000, "每分钟请求数", &p.RateLimitRpm},
		{in.Concurrency, 0, 1000, "并发数", &p.Concurrency},
	} {
		if msg := inRange(c.v, c.lo, c.hi, c.label); msg != "" {
			return msg
		}
		if c.v != nil {
			*c.dst = *c.v
		}
	}
	if in.AllowedModels != nil {
		if len(*in.AllowedModels) > 500 {
			return "可用模型最多 500 个"
		}
		models := []string{}
		for _, m := range *in.AllowedModels {
			if m = strings.TrimSpace(m); m != "" && !slices.Contains(models, m) {
				models = append(models, m)
			}
		}
		p.AllowedModels = models
	}
	if l := in.Limits; l != nil {
		for _, c := range []struct {
			v      *int
			lo, hi int
			key    string
			dst    *int
		}{
			{l.MaxProjects, 0, 1_000_000, "maxProjects", &p.Limits.MaxProjects},
			{l.MaxStorageMB, 0, 100_000_000, "maxStorageMB", &p.Limits.MaxStorageMB},
			{l.MaxFileMB, 0, maxFileSize >> 20, "maxFileMB", &p.Limits.MaxFileMB}, // 服务端硬上限 20MB
			{l.MaxScheduledTasks, 0, 10_000, "maxScheduledTasks", &p.Limits.MaxScheduledTasks},
			{l.MaxAPIKeys, 0, 10_000, "maxApiKeys", &p.Limits.MaxAPIKeys},
			{l.MaxGenerationsPerDay, 0, 1_000_000, "maxGenerationsPerDay", &p.Limits.MaxGenerationsPerDay},
			{l.MaxMediaStorageMB, 0, 100_000_000, "maxMediaStorageMB", &p.Limits.MaxMediaStorageMB},
			{l.MaxSearchesPerDay, 0, 1_000_000, "maxSearchesPerDay", &p.Limits.MaxSearchesPerDay},
			{l.MaxDevices, 0, 100, "maxDevices", &p.Limits.MaxDevices},
			{l.RemoteCallsPerDay, 0, 10_000_000, "remoteCallsPerDay", &p.Limits.RemoteCallsPerDay},
			{l.MaxVideoMinutes, 0, 100_000, "maxVideoMinutes", &p.Limits.MaxVideoMinutes},
		} {
			if msg := inRange(c.v, c.lo, c.hi, planLimitLabels[c.key]); msg != "" {
				return msg
			}
			if c.v != nil {
				*c.dst = *c.v
			}
		}
	}
	for k, v := range in.Features {
		if _, ok := planFeatureLabels[k]; !ok {
			return "未知的功能开关：" + k
		}
		p.Features[k] = v
	}
	return p.Site.apply(in.Site)
}

// savePlan 在事务里写入（新建或更新）并维护“最多一个默认套餐”。
func (s *Server) savePlan(ctx context.Context, p *planRow, create bool) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	feats, _ := json.Marshal(p.featureMap())
	p.CreditsPerCycle = s.billingCfgOn(ctx, tx).credits(p.QuotaMicro)
	if create {
		err = tx.QueryRow(ctx,
			`INSERT INTO plans (name,description,credits_per_cycle,cycle_days,allowed_models,rate_limit_rpm,concurrency,max_projects,max_storage_mb,max_file_mb,max_scheduled_tasks,max_api_keys,max_generations_per_day,max_media_storage_mb,features,quota_micro,
			   tier,limit_5h_micro,limit_7d_micro,img_basic_day,img_basic_7d,img_adv_day,img_adv_7d,slug,max_searches_per_day,max_devices,remote_calls_per_day,max_video_minutes,monthly_price_cents)
			 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,NULLIF($24,''),$25,$26,$27,$28,$29) RETURNING id::text, created_at`,
			p.Name, p.Description, p.CreditsPerCycle, p.CycleDays, p.AllowedModels, p.RateLimitRpm, p.Concurrency,
			p.Limits.MaxProjects, p.Limits.MaxStorageMB, p.Limits.MaxFileMB, p.Limits.MaxScheduledTasks, p.Limits.MaxAPIKeys,
			p.Limits.MaxGenerationsPerDay, p.Limits.MaxMediaStorageMB, feats, p.QuotaMicro,
			p.Tier, p.Limit5hMicro, p.Limit7dMicro, p.ImageQuota.BasicPerDay, p.ImageQuota.BasicPer7d, p.ImageQuota.AdvancedPerDay, p.ImageQuota.AdvancedPer7d, p.Slug, p.Limits.MaxSearchesPerDay,
			p.Limits.MaxDevices, p.Limits.RemoteCallsPerDay, p.Limits.MaxVideoMinutes, p.MonthlyPriceCents).Scan(&p.ID, &p.CreatedAt)
	} else {
		_, err = tx.Exec(ctx,
			`UPDATE plans SET name=$2,description=$3,credits_per_cycle=$4,cycle_days=$5,allowed_models=$6,rate_limit_rpm=$7,concurrency=$8,
			   max_projects=$9,max_storage_mb=$10,max_file_mb=$11,max_scheduled_tasks=$12,max_api_keys=$13,max_generations_per_day=$14,max_media_storage_mb=$15,features=$16,quota_micro=$17,
			   tier=$18,limit_5h_micro=$19,limit_7d_micro=$20,img_basic_day=$21,img_basic_7d=$22,img_adv_day=$23,img_adv_7d=$24,max_searches_per_day=$25,
			   max_devices=$26,remote_calls_per_day=$27,max_video_minutes=$28,monthly_price_cents=$29 WHERE id=$1`,
			p.ID, p.Name, p.Description, p.CreditsPerCycle, p.CycleDays, p.AllowedModels, p.RateLimitRpm, p.Concurrency,
			p.Limits.MaxProjects, p.Limits.MaxStorageMB, p.Limits.MaxFileMB, p.Limits.MaxScheduledTasks, p.Limits.MaxAPIKeys,
			p.Limits.MaxGenerationsPerDay, p.Limits.MaxMediaStorageMB, feats, p.QuotaMicro,
			p.Tier, p.Limit5hMicro, p.Limit7dMicro, p.ImageQuota.BasicPerDay, p.ImageQuota.BasicPer7d, p.ImageQuota.AdvancedPerDay, p.ImageQuota.AdvancedPer7d, p.Limits.MaxSearchesPerDay,
			p.Limits.MaxDevices, p.Limits.RemoteCallsPerDay, p.Limits.MaxVideoMinutes, p.MonthlyPriceCents)
	}
	if err != nil {
		return err
	}
	if err := savePlanSite(ctx, tx, p, create); err != nil {
		return err
	}
	if err := savePlanTeam(ctx, tx, p); err != nil {
		return err
	}
	if p.IsDefault { // 先摘掉旧的默认，再设置当前的
		if _, err := tx.Exec(ctx, `UPDATE plans SET is_default=false WHERE is_default AND id<>$1`, p.ID); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE plans SET is_default=$2 WHERE id=$1`, p.ID, p.IsDefault); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *Server) loadPlan(ctx context.Context, id string) (*planRow, error) {
	return scanPlan(s.DB.QueryRow(ctx, `SELECT `+planCols+` FROM plans p WHERE p.id::text=$1 OR p.slug=$1`, id))
}

func (s *Server) listPlans(w http.ResponseWriter, r *http.Request) {
	rows, err := s.DB.Query(r.Context(),
		`SELECT `+planCols+`, (SELECT count(DISTINCT user_id) FROM subscriptions sub WHERE sub.plan_id=p.id AND sub.ends_at>now()),
		   (SELECT count(DISTINCT org_id) FROM org_subscriptions o WHERE o.plan_id=p.id AND o.canceled_at IS NULL AND o.starts_at<=now() AND o.ends_at>now())
		 FROM plans p ORDER BY p.created_at, p.name`)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var subs, teams int
		if p, err := scanPlan(rows, &subs, &teams); err == nil {
			j := p.json()
			j["subscribers"], j["teams"] = subs, teams
			out = append(out, j)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"data": out, "currency": s.currencyOf(r.Context())})
}

func (s *Server) createPlan(w http.ResponseWriter, r *http.Request) {
	var in planIn
	if !decode(w, r, &in) {
		return
	}
	if in.Name == nil {
		writeErr(w, http.StatusBadRequest, "plan.invalid", "套餐名称必填")
		return
	}
	p := &planRow{CycleDays: 30, Tier: 2, AllowedModels: []string{}, Features: map[string]bool{}, Team: planTeam{Audience: audiencePersonal, SeatMin: 1, SeatMax: 1, BillingPeriod: "month"}}
	if in.Slug != nil {
		if !planSlugRe.MatchString(*in.Slug) {
			writeErr(w, http.StatusBadRequest, "plan.invalid", "slug 只能含小写字母、数字和连字符，最长 32")
			return
		}
		p.Slug = *in.Slug
	}
	msg := applyPlanIn(p, &in, s.billingCfg(r.Context()))
	if msg == "" {
		msg = applyPlanTeamIn(p, &in.planTeamIn, true)
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "plan.invalid", msg)
		return
	}
	if err := s.savePlan(r.Context(), p, true); err != nil {
		if strings.Contains(err.Error(), "plans_slug_uq") {
			writeErr(w, http.StatusConflict, "plan.slug_exists", "slug 已被使用")
			return
		}
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plan.create", "plan", p.ID, in)
	writeJSON(w, http.StatusCreated, s.planJSON(r.Context(), p))
}

func (s *Server) patchPlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in planIn
	if !decode(w, r, &in) {
		return
	}
	p, err := s.loadPlan(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "plan.not_found", "套餐不存在")
		return
	}
	msg := applyPlanIn(p, &in, s.billingCfg(r.Context()))
	if msg == "" {
		msg = applyPlanTeamIn(p, &in.planTeamIn, false)
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "plan.invalid", msg)
		return
	}
	if err := s.savePlan(r.Context(), p, false); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plan.update", "plan", id, in)
	writeJSON(w, http.StatusOK, s.planJSON(r.Context(), p))
}

func (s *Server) duplicatePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	p, err := s.loadPlan(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "plan.not_found", "套餐不存在")
		return
	}
	p.Name = trimRunes(p.Name, 50) + "（副本）"
	p.IsDefault = false // 副本不会抢走默认套餐
	p.Slug = ""         // slug 唯一，副本不继承
	p.Site.Visible, p.Site.Highlight = false, false // 副本先不上官网
	if err := s.savePlan(r.Context(), p, true); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plan.duplicate", "plan", p.ID, map[string]any{"from": id})
	writeJSON(w, http.StatusCreated, s.planJSON(r.Context(), p))
}

func trimRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func (s *Server) deletePlan(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	ctx := r.Context()
	var exists, used bool
	_ = s.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM plans WHERE id::text=$1)`, id).Scan(&exists)
	if !exists {
		writeErr(w, http.StatusNotFound, "plan.not_found", "套餐不存在")
		return
	}
	_ = s.DB.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM subscriptions WHERE plan_id::text=$1) OR EXISTS(SELECT 1 FROM redeem_batches WHERE plan_id::text=$1)
		   OR EXISTS(SELECT 1 FROM org_subscriptions WHERE plan_id::text=$1)`, id).Scan(&used)
	if used {
		writeErr(w, http.StatusConflict, "plan.in_use", "套餐已被订阅或兑换码引用，无法删除")
		return
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer tx.Rollback(ctx)
	_, _ = tx.Exec(ctx, `DELETE FROM route_group_bindings WHERE subject_type='plan' AND subject_id::text=$1`, id)
	if _, err := tx.Exec(ctx, `DELETE FROM plans WHERE id::text=$1`, id); err != nil {
		writeErr(w, http.StatusConflict, "plan.in_use", "套餐已被订阅或兑换码引用，无法删除")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "plan.delete", "plan", id, nil)
	w.WriteHeader(http.StatusNoContent)
}
