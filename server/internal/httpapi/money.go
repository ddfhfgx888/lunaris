package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"regexp"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// 金额口径：内部一律用“微单位”整数（1e-6 个币种单位）；对外 JSON 用币种单位的数字（最多 6 位小数）。
// 旧的“积分”由金额按 creditValue 派生（四舍五入），只为兼容旧客户端而保留。

const microPerUnit = 1_000_000

// msgInsufficient 是余额不足的统一中文提示。
const msgInsufficient = "余额不足，请使用兑换码充值"

// billingCfg 是 settings.billing：币种、符号、旧积分的面值、美元汇率。
type billingCfg struct {
	Currency    string  `json:"currency"`
	Symbol      string  `json:"symbol"`
	CreditValue float64 `json:"creditValue"` // 1 个旧“积分”值多少币种单位
	UsdRate     float64 `json:"usdRate"`     // 1 美元兑多少币种单位
	// CostBasis：计费口径。list = 按本平台配置的单价（默认）；upstream = 请求时先按公示价记账，
	// 上游实际花费（× 渠道 markup）到账后做差额补正。
	CostBasis string `json:"costBasis"`
	// UsdRateMode：auto（默认）= 每天从公开汇率接口取一次 USD→CNY，取不到或值异常时回退到配置的 usdRate；
	// fixed = 只用管理员配置的 usdRate（默认 7）。billingCfg() 返回的 UsdRate 是“生效汇率”，UsdRateFixed 是配置值。
	UsdRateMode  string  `json:"usdRateMode"`
	UsdRateFixed float64 `json:"-"`
	// Disabled：开放模式，不做套餐限额与余额检查，也不扣费（用量照常记录）
	Disabled bool `json:"disabled,omitempty"`
}

const (
	usdRateFixed   = "fixed"
	usdRateAuto    = "auto"
	defaultUsdRate = 7.0
)

const (
	costBasisList     = "list"
	costBasisUpstream = "upstream"
)

func defaultBilling() billingCfg {
	return billingCfg{Currency: "CNY", Symbol: "¥", CreditValue: 0.01, UsdRate: defaultUsdRate, CostBasis: costBasisList, UsdRateMode: usdRateAuto, UsdRateFixed: defaultUsdRate}
}

var currencyRe = regexp.MustCompile(`^[A-Z]{3,6}$`)

// validateBilling 校验 PUT /platform/settings/billing 的请求体，缺省项沿用默认值；返回规范化后的 JSON。
func validateBilling(v json.RawMessage) (json.RawMessage, string) {
	return validateBillingKeep(v, costBasisList, usdRateAuto)
}

// validateBillingKeep 同 validateBilling；请求里没给 costBasis / usdRateMode 时沿用之前的值（旧客户端保存币种时不会把计费口径、汇率模式重置）。
func validateBillingKeep(v json.RawMessage, prevBasis, prevMode string) (json.RawMessage, string) {
	in := defaultBilling()
	if prevBasis == costBasisUpstream {
		in.CostBasis = prevBasis
	}
	if prevMode == usdRateFixed {
		in.UsdRateMode = usdRateFixed
	}
	var raw struct {
		Disabled    *bool    `json:"disabled"`
		CostBasis   *string  `json:"costBasis"`
		Currency    *string  `json:"currency"`
		Symbol      *string  `json:"symbol"`
		CreditValue *float64 `json:"creditValue"`
		UsdRate     *float64 `json:"usdRate"`
		UsdRateMode *string  `json:"usdRateMode"`
	}
	if json.Unmarshal(v, &raw) != nil {
		return nil, `billing 应形如 {"currency":"CNY","symbol":"¥","creditValue":0.01,"usdRate":7.2}`
	}
	if raw.Disabled != nil {
		in.Disabled = *raw.Disabled
	}
	if raw.CostBasis != nil {
		if *raw.CostBasis != costBasisList && *raw.CostBasis != costBasisUpstream {
			return nil, "costBasis 只能是 list（按本平台单价）或 upstream（以上游实际花费为准）"
		}
		in.CostBasis = *raw.CostBasis
	}
	if raw.UsdRateMode != nil {
		if *raw.UsdRateMode != usdRateFixed && *raw.UsdRateMode != usdRateAuto {
			return nil, "usdRateMode 只能是 fixed（固定汇率）或 auto（实时汇率，取不到时用固定值）"
		}
		in.UsdRateMode = *raw.UsdRateMode
	}
	if raw.Currency != nil {
		in.Currency = *raw.Currency
		if !currencyRe.MatchString(in.Currency) {
			return nil, "currency 应为 3 到 6 位大写字母，如 CNY、USD"
		}
		if raw.Symbol == nil { // 换币种时符号没给就按常见符号补
			in.Symbol = map[string]string{"CNY": "¥", "USD": "$", "EUR": "€", "JPY": "¥", "GBP": "£"}[in.Currency]
			if in.Symbol == "" {
				in.Symbol = in.Currency
			}
		}
	}
	if raw.Symbol != nil {
		in.Symbol = *raw.Symbol
		if n := len([]rune(in.Symbol)); n < 1 || n > 4 {
			return nil, "symbol 应为 1 到 4 个字符"
		}
	}
	if raw.CreditValue != nil {
		in.CreditValue = *raw.CreditValue
		if math.IsNaN(in.CreditValue) || in.CreditValue < 0.000001 || in.CreditValue > 1000 {
			return nil, "creditValue 应在 0.000001 到 1000 之间"
		}
	}
	if raw.UsdRate != nil {
		in.UsdRate = *raw.UsdRate
		if math.IsNaN(in.UsdRate) || in.UsdRate < 0.0001 || in.UsdRate > 1_000_000 {
			return nil, "usdRate 应在 0.0001 到 1000000 之间"
		}
	}
	b, _ := json.Marshal(in)
	return b, ""
}

// div 是 1 个旧积分对应的微单位数。
func (c billingCfg) div() float64 { return c.CreditValue * microPerUnit }

// credits 把金额（微单位）换算成旧积分（四舍五入）。
func (c billingCfg) credits(micro int64) int64 { return int64(math.Round(float64(micro) / c.div())) }

// microFromCredits 把旧积分换算成金额（微单位）。
func (c billingCfg) microFromCredits(cr int64) int64 { return int64(math.Round(float64(cr) * c.div())) }

// microOf 把币种单位的数字换成微单位；amtOf 反过来。
func microOf(f float64) int64 { return int64(math.Round(f * microPerUnit)) }
func amtOf(micro int64) float64 {
	return float64(micro) / microPerUnit
}

// round6 把价格规整到 6 位小数。
func round6(f float64) float64 { return math.Round(f*1e6) / 1e6 }

// billingCache：settings.billing 的短时缓存（改设置时主动失效）。
type billingCache struct {
	mu  sync.Mutex
	cfg billingCfg
	at  time.Time
	gen int // 每次失效加一：失效前就开始的读取不写回缓存
}

// rowQuerier 是连接池与事务共有的单行查询。已经占着连接（事务里、查询结果还没关闭）时必须用同一条连接继续查，
// 不能再向连接池要第二条：并发达到连接池上限时会互相等待，整个服务卡死。
type rowQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type billingCtxKey struct{}

// withBillingCfg 把已读出的计费设置带进一个事务：事务里再读设置会向连接池要第二条连接，连接用完时互相等待。
// 必须在 Begin 之前取 cfg；返回的 ctx 只传给这个事务里的调用，不要保存或用在事务之后。
func withBillingCfg(ctx context.Context, cfg billingCfg) context.Context {
	return context.WithValue(ctx, billingCtxKey{}, cfg)
}

func (s *Server) billingCfg(ctx context.Context) billingCfg {
	if s.DB == nil {
		return s.billingCfgOn(ctx, nil)
	}
	return s.billingCfgOn(ctx, s.DB)
}

// billingCfgOn 同 billingCfg，缓存过期时用给定的连接读取；事务里请传 tx。
func (s *Server) billingCfgOn(ctx context.Context, q rowQuerier) billingCfg {
	if cfg, ok := ctx.Value(billingCtxKey{}).(billingCfg); ok {
		return cfg
	}
	s.bill.mu.Lock()
	if !s.bill.at.IsZero() && time.Since(s.bill.at) < 5*time.Second {
		defer s.bill.mu.Unlock()
		return s.bill.cfg
	}
	gen := s.bill.gen
	s.bill.mu.Unlock() // 查询期间不占锁：否则占着事务连接的请求会在这里等一个正在等连接的请求
	cfg := defaultBilling()
	var v json.RawMessage
	if q != nil && q.QueryRow(ctx, `SELECT value FROM settings WHERE key='billing'`).Scan(&v) == nil {
		var in billingCfg
		if json.Unmarshal(v, &in) == nil {
			if currencyRe.MatchString(in.Currency) {
				cfg.Currency = in.Currency
			}
			if in.Symbol != "" {
				cfg.Symbol = in.Symbol
			}
			if in.CreditValue > 0 {
				cfg.CreditValue = in.CreditValue
			}
			if in.UsdRate > 0 {
				cfg.UsdRate = in.UsdRate
			}
			cfg.Disabled = in.Disabled
			if in.CostBasis == costBasisUpstream {
				cfg.CostBasis = costBasisUpstream
			}
			if in.UsdRateMode == usdRateFixed { // 旧设置里没有 usdRateMode：按默认 auto
				cfg.UsdRateMode = usdRateFixed
			}
		}
	}
	cfg.UsdRateFixed = cfg.UsdRate
	if cfg.UsdRateMode == usdRateAuto && cfg.Currency == "CNY" && q != nil { // 实时汇率：用最近一次成功取到的值；没有就用配置的固定值
		if fx := loadFxOn(ctx, q); fx != nil && fx.OK && fxRateOK(fx.Rate) {
			cfg.UsdRate = fx.Rate
		}
	}
	if ctx.Err() == nil { // 请求中途取消时读到的可能是缺省值，不写进缓存
		s.bill.mu.Lock()
		if s.bill.gen == gen {
			s.bill.cfg, s.bill.at = cfg, time.Now()
		}
		s.bill.mu.Unlock()
	}
	return cfg
}

func (s *Server) invalidateBilling() {
	s.bill.mu.Lock()
	s.bill.at = time.Time{}
	s.bill.gen++
	s.bill.mu.Unlock()
}

// ---------- 单价与费用 ----------

// modelPrice 是模型的 token 单价（币种单位 / 每百万 tokens）；缓存价为空表示按输入价计。
type modelPrice struct {
	In, Out    float64
	CacheRead  *float64
	CacheWrite *float64
}

func (p modelPrice) free() bool {
	return p.In <= 0 && p.Out <= 0 && (p.CacheRead == nil || *p.CacheRead <= 0) && (p.CacheWrite == nil || *p.CacheWrite <= 0)
}

func (p modelPrice) cacheRead() float64 {
	if p.CacheRead != nil {
		return *p.CacheRead
	}
	return p.In
}

func (p modelPrice) cacheWrite() float64 {
	if p.CacheWrite != nil {
		return *p.CacheWrite
	}
	return p.In
}

// usageCounts：In 是全部输入 tokens（含缓存读写），Cached / CacheWrite 是其中的缓存读 / 写部分。
type usageCounts struct{ In, Out, Cached, CacheWrite int }

// uncached 是按普通输入价计费的输入 tokens。
func (u usageCounts) uncached() int {
	n := u.In - u.Cached - u.CacheWrite
	if n < 0 {
		return 0
	}
	return n
}

// costMicro：费用 = (非缓存输入×输入价 + 缓存读×缓存读价 + 缓存写×缓存写价 + 输出×输出价) / 1e6 个币种单位。
// 换成微单位正好是 tokens × 单价；四舍五入，只要有消耗至少 1 微单位，价格全 0 的模型不扣费。
func costMicro(u usageCounts, p modelPrice) int64 {
	if p.free() {
		return 0
	}
	raw := float64(u.uncached())*p.In + float64(u.Cached)*p.cacheRead() + float64(u.CacheWrite)*p.cacheWrite() + float64(u.Out)*p.Out
	if raw <= 0 {
		return 0
	}
	return max(1, int64(math.Round(raw)))
}

// ---------- 余额 ----------

// adjustBalance 在事务内改余额（微单位）并写流水，返回新余额（微单位）。旧积分列由金额派生。
func (s *Server) adjustBalance(ctx context.Context, tx pgx.Tx, userID string, deltaMicro int64, reason, refType, refID string) (int64, error) {
	return s.adjustBalanceBatch(ctx, tx, userID, deltaMicro, reason, refType, refID, "")
}

// adjustBalanceBatch 同 adjustBalance，并在流水上记下来源兑换码批次（兑换充值 / 套餐发放），便于按批次折算实收。
func (s *Server) adjustBalanceBatch(ctx context.Context, tx pgx.Tx, userID string, deltaMicro int64, reason, refType, refID, batchID string) (int64, error) {
	return s.adjustBalanceRef(ctx, tx, userID, deltaMicro, reason, refType, refID, batchID, "")
}

// adjustBalanceRef 同 adjustBalanceBatch，另记来源支付订单（credit_ledger.order_id，迁移 00042）。
func (s *Server) adjustBalanceRef(ctx context.Context, tx pgx.Tx, userID string, deltaMicro int64, reason, refType, refID, batchID, orderID string) (int64, error) {
	div := s.billingCfgOn(ctx, tx).div()
	var bal int64
	err := tx.QueryRow(ctx,
		`INSERT INTO credit_accounts (user_id, balance, balance_micro) VALUES ($1, round($2::bigint::numeric/$3::float8::numeric)::bigint, $2::bigint)
		 ON CONFLICT (user_id) DO UPDATE SET balance_micro = credit_accounts.balance_micro + $2::bigint,
		   balance = round((credit_accounts.balance_micro + $2::bigint)::numeric/$3::float8::numeric)::bigint
		 RETURNING balance_micro`, userID, deltaMicro, div).Scan(&bal)
	if err != nil {
		return 0, err
	}
	_, err = tx.Exec(ctx,
		`INSERT INTO credit_ledger (user_id, delta, balance_after, delta_micro, balance_after_micro, reason, ref_type, ref_id, batch_id, order_id)
		 VALUES ($1, round($2::bigint::numeric/$4::float8::numeric)::bigint, round($3::bigint::numeric/$4::float8::numeric)::bigint, $2::bigint, $3::bigint, $5, $6, $7, $8::uuid, $9::uuid)`,
		userID, deltaMicro, bal, div, reason, nullIfEmpty(refType), nullIfEmpty(refID), nullIfEmpty(batchID), nullIfEmpty(orderID))
	return bal, err
}

// balanceMicro 返回余额（微单位）。
func (s *Server) balanceMicro(ctx context.Context, userID string) int64 {
	var b int64
	_ = s.DB.QueryRow(ctx, `SELECT balance_micro FROM credit_accounts WHERE user_id=$1`, userID).Scan(&b)
	return b
}

// balance 返回旧口径的积分余额（由金额派生并随金额同步写入）。
func (s *Server) balance(ctx context.Context, userID string) int64 {
	var b int64
	_ = s.DB.QueryRow(ctx, `SELECT balance FROM credit_accounts WHERE user_id=$1`, userID).Scan(&b)
	return b
}

// upRef 是这次用量对应的上游调用信息，用来之后到上游日志里找实际花费。全部可为空。
type upRef struct {
	ChannelID  string
	Model      string // 上游模型名
	RequestIDs string // 见迁移 00019：多轮用 , 分隔，同一轮的多个候选 ID 用 | 分隔
	// CostUSD：上游在 usage 里直接给出的本次实际花费合计（OpenRouter usage.cost，美元）；只有每一轮都给了且都走同一渠道时才非 nil
	CostUSD *float64
	// RouteGroupID：本次使用的线路（自动 = 空），见 routing_lines.go
	RouteGroupID string
	// Source：调用来源（迁移 00034）：空 = 应用内对话；api = 开放 API（API Key）；agent = 编码代理（代理令牌或 X-Lunaris-Source: agent）
	Source string
	// AgentTokenID：经代理令牌调用时的令牌 id（迁移 00034），用于按令牌统计累计金额与额度上限
	AgentTokenID string
	// Purpose / PurposeReason：本次调用判定的用途（chat | code | auxiliary）与原因（default、local_tools_used、long_input……），迁移 00036；
	// 用途分流关闭时 Purpose 为空、原因为 disabled
	Purpose, PurposeReason string
	// Client / Scene：客户端来源与场景（迁移 00037，见 client_scene.go）；Client 为空时按 Source 与请求上下文推断，Scene 为空时按 Source 推断（否则 chat）
	Client, Scene string
	// ToolCalls / ToolErrors：本次回复里模型发起的工具调用数与出错数（迁移 00037）
	ToolCalls, ToolErrors int
	// Miss：写入时就已知拿不到实际花费的原因（迁移 00045，见 cost_coverage.go）：local（本机处理，无上游调用）、mixed_channels……
	// 为空且没有渠道时记为 no_channel
	Miss string
}

// missOf：写入用量记录时的 upstream_miss 初值。
func (r upRef) missOf() string {
	if r.Miss != "" {
		return r.Miss
	}
	if r.ChannelID == "" {
		return missNoChannel
	}
	return ""
}

// settle 记录用量并按金额扣费（价格为 0 的模型只记用量）。
func (s *Server) settle(ctx context.Context, orgID, userID, chatID, slug string, u usageCounts, costM int64, latency time.Duration, status string) {
	s.settleUp(ctx, orgID, userID, chatID, slug, u, costM, latency, status, upRef{})
}

const settleTimeout = 30 * time.Second

// settleUp 同 settle，并记下渠道与上游请求 ID（用于之后匹配上游实际花费）。
// 用量已经发生，客户端断开也要入账；但不能无限等数据库。
func (s *Server) settleUp(ctx context.Context, orgID, userID, chatID, slug string, u usageCounts, costM int64, latency time.Duration, status string, ref upRef) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), settleTimeout)
	defer cancel()
	recID, err := s.writeSettlement(ctx, orgID, userID, chatID, slug, u, costM, latency, status, ref)
	if err != nil {
		slog.Error("用量入账失败", "user", userID, "chat", chatID, "model", slug, "costMicro", costM, "err", err)
		return
	}
	// OpenRouter：响应里带了实际花费，直接记为上游实际花费（精确），不用等日志同步
	s.recordExactCost(ctx, recID, ref)
}

func (s *Server) writeSettlement(ctx context.Context, orgID, userID, chatID, slug string, u usageCounts, costM int64, latency time.Duration, status string, ref upRef) (recID int64, err error) {
	// 是否扣余额要查套餐与窗口用量，必须在开事务之前算好（见 rowQuerier）
	var pay payer // 套餐窗口内只记用量不扣余额；超限（额外用量）或旧的余额计费才扣
	if costM > 0 {
		pay = s.shouldCharge(ctx, userID, orgID)
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	var charged, missed int64
	if pay.On {
		if charged, err = s.chargeUsage(ctx, tx, pay, userID, costM, "usage", refTypeOf(chatID), chatID); err != nil {
			return 0, err
		}
		missed = costM - charged
	}
	err = tx.QueryRow(ctx,
		`INSERT INTO usage_records (org_id,user_id,chat_id,model_slug,input_tokens,output_tokens,cached_input_tokens,cache_write_tokens,credits,cost_micro,latency_ms,status,
		                            channel_id,upstream_model,upstream_request_id,list_cost_micro,charged_micro,route_group_id,source,agent_token_id,purpose,purpose_reason,
		                            client,scene,tool_calls,tool_errors,upstream_miss,team_usage,team_charged,uncollected_micro)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,round($9::bigint::numeric/$10::float8::numeric)::bigint,$9::bigint,$11,$12,$13,$14,$15,$9::bigint,$16,$17::uuid,$18,$19::uuid,$20,$21,
		         COALESCE($22::text, (SELECT client FROM chats WHERE id=$3::uuid), 'unknown'),$23,$24,$25,$26,
		         EXISTS(SELECT 1 FROM organizations WHERE id=$1 AND type='team'),$27,$28) RETURNING id`,
		orgID, userID, nullIfEmpty(chatID), slug, u.In, u.Out, u.Cached, u.CacheWrite, costM, s.billingCfgOn(ctx, tx).div(), int(latency.Milliseconds()), status,
		nullIfEmpty(ref.ChannelID), ref.Model, ref.RequestIDs, charged, nullIfEmpty(ref.RouteGroupID), nullIfEmpty(ref.Source), nullIfEmpty(ref.AgentTokenID),
		nullIfEmpty(ref.Purpose), nullIfEmpty(ref.PurposeReason), nullIfEmpty(usageClient(ctx, ref)), usageScene(ref), ref.ToolCalls, ref.ToolErrors, ref.missOf(), pay.OrgID != "", missed).Scan(&recID)
	if err != nil {
		return 0, err
	}
	return recID, tx.Commit(ctx)
}

// amountFields 给响应 map 补上币种。
func (s *Server) currencyOf(ctx context.Context) string { return s.billingCfg(ctx).Currency }
