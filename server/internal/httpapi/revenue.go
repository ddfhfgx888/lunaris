package httpapi

import (
	"context"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 收益统计（平台管理员）：GET /platform/revenue/summary | series | breakdown，参数 from / to（YYYY-MM-DD，按北京时间整天，含首尾）、
// granularity（day | month）、groupBy（channel | model | user | plan | line）、limit。全部用聚合 SQL，不逐行在内存里算。
//
// 口径：
//   - 消耗额度 consumed：用量记录 cost_micro 之和（按模型配置的单价 = 官方标价扣 / 记的额度；对话、/v1、标题、回顾、图片、听写、朗读都在 usage_records 里）。
//   - 真实上游成本 upstreamCost：已匹配记录的 upstream_cost_micro 之和（上游日志 / OpenRouter usage.cost 读回的实际花费，未乘 markup）。
//   - 未匹配：cost_micro > 0 且尚未读到实际花费的记录；估算成本 = 有该渠道参考成本价时按 tokens × 成本价，否则按本平台价（cost_micro，偏保守）。
//   - 匹配率 = 已匹配 ÷（已匹配 + 所在渠道支持读取实际花费的未匹配）；渠道不支持 / 没记渠道的未匹配单列 unsupportedRequests（见 cost_coverage.go）。
//   - 毛差（省下的钱）= 消耗额度 − （真实成本 + 未匹配估算）；另给只看已匹配记录的毛差。
//   - 在线支付订单（迁移 00042）：实收 = paid_cents − refund_cents（1 分 = 10000 微单位，按人民币计）；积分包订单的面值 = 面额 + 赠送（全额退款的订单额度已回收，不计面值）。
//   - 收入比例 ratio =（已兑换的额外用量积分码 + 已支付的积分包订单）的 Σ实收 ÷ Σ面值（截至统计结束，累计加权平均；没填实收的批次按面值，比例 1）；没有任何充值记录时按 1 并标注。
//   - 按实收折算的收入 revenue = 消耗额度 × ratio；利润 profit = revenue − （真实成本 + 未匹配估算）；另给 profitMatchedOnly = 已匹配记录的消耗 × ratio − 真实成本。
//   - 充值：期内兑换的 credits 码实收 / 面值合计；套餐码填了实收的计入实收，没填的只计次数。
//   - 已发放额度：期内余额流水里兑换充值、套餐发放、管理员加款的正数合计；未使用余额（负债）= 当前全部用户的正余额合计（另按 ratio 折成实收口径）。

const revenueMaxDays = 732

// orderMicroPerCent：订单金额（人民币分）折成平台币种微单位的系数（SQL 片段）。
const orderMicroPerCent = "10000"

type revRange struct {
	From, To   time.Time // [From, To)
	FromS, ToS string
}

func parseRevRange(r *http.Request) (revRange, string) {
	q := r.URL.Query()
	now := time.Now().In(cnZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, cnZone)
	from, to := today.AddDate(0, 0, -29), today
	if v := q.Get("from"); v != "" {
		t, err := time.ParseInLocation("2006-01-02", v, cnZone)
		if err != nil {
			return revRange{}, "from 应为 YYYY-MM-DD"
		}
		from = t
	}
	if v := q.Get("to"); v != "" {
		t, err := time.ParseInLocation("2006-01-02", v, cnZone)
		if err != nil {
			return revRange{}, "to 应为 YYYY-MM-DD"
		}
		to = t
	}
	if to.Before(from) {
		return revRange{}, "to 不能早于 from"
	}
	if to.Sub(from) > revenueMaxDays*24*time.Hour {
		return revRange{}, "统计区间最长 2 年"
	}
	return revRange{From: from, To: to.AddDate(0, 0, 1), FromS: from.Format("2006-01-02"), ToS: to.Format("2006-01-02")}, ""
}

// revenueRatio：截至 until 已兑换的 credits 码的 Σ实收 ÷ Σ面值。
type revRatio struct {
	Ratio                   float64
	Face, Paid              int64
	Redemptions, PaidSetRed int64
	Orders                  int64 // 其中积分包订单数（订单的实收总是已知）
	Default                 bool
}

func (s *Server) revenueRatio(ctx context.Context, until time.Time) revRatio {
	var x revRatio
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(b.amount_micro),0)::bigint, COALESCE(sum(COALESCE(b.paid_micro, b.amount_micro)),0)::bigint, count(*), count(*) FILTER (WHERE b.paid_micro IS NOT NULL)
		 FROM redemptions r JOIN redeem_codes c ON c.id=r.code_id JOIN redeem_batches b ON b.id=c.batch_id
		 WHERE b.type='credits' AND r.redeemed_at < $1`, until).Scan(&x.Face, &x.Paid, &x.Redemptions, &x.PaidSetRed)
	// 积分包订单：实收（扣除退款）与面值（面额 + 赠送）
	var oFace, oPaid, oN int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(round((o.face_micro + o.bonus_micro)::numeric * (COALESCE(o.paid_cents,0) - o.refund_cents) / NULLIF(o.paid_cents,0))),0)::bigint, COALESCE(sum((COALESCE(o.paid_cents,0) - o.refund_cents) * `+orderMicroPerCent+`),0)::bigint, count(*)
		FROM payment_orders o WHERE o.kind='credits_pack' AND o.status IN ('paid','refunding','refunded') AND o.paid_at < $1`, until).Scan(&oFace, &oPaid, &oN)
	x.Face, x.Paid, x.Orders = x.Face+oFace, x.Paid+oPaid, oN
	x.Redemptions += oN
	x.PaidSetRed += oN
	if x.Face <= 0 {
		x.Ratio, x.Default = 1, true
		return x
	}
	x.Ratio = float64(x.Paid) / float64(x.Face)
	return x
}

func (x revRatio) json(w http.ResponseWriter) map[string]any {
	note := "按已兑换的额外用量积分码与积分包订单的 实收 ÷ 面值 加权平均（截至统计结束）"
	if x.Default {
		note = "尚无充值记录，收入比例按 1 计（不虚构收入）"
	} else if x.PaidSetRed == 0 {
		note = "已兑换的批次都没有填写实收金额，按面值计（比例 1）；可在兑换码页编辑批次的实收金额"
	}
	return map[string]any{"ratio": math.Round(x.Ratio*1e6) / 1e6, "faceAmount": amtOf(x.Face), "paidAmount": amtOf(x.Paid), "redemptions": x.Redemptions,
		"redemptionsWithPaid": x.PaidSetRed, "orders": x.Orders, "isDefault": x.Default, "note": i18n.For(w, note)}
}

// usage 聚合的公共片段：x = usage_records，cp = 渠道参考成本价。
const revFrom = ` FROM usage_records x LEFT JOIN channel_cost_prices cp ON cp.channel_id=x.channel_id AND cp.upstream_name=lower(x.upstream_model) LEFT JOIN channels xch ON xch.id=x.channel_id `

// 未匹配记录的估算成本（微单位）：有参考成本价且按 token 计价时 tokens × 成本价，否则用本平台记的金额。
const revEstimate = `CASE WHEN cp.channel_id IS NOT NULL AND cp.unit_price IS NULL AND (x.input_tokens > 0 OR x.output_tokens > 0)
  THEN round(GREATEST(x.input_tokens - x.cached_input_tokens - x.cache_write_tokens, 0) * cp.input_per_m
           + x.cached_input_tokens * COALESCE(cp.cache_read_per_m, cp.input_per_m)
           + x.cache_write_tokens * COALESCE(cp.cache_write_per_m, cp.input_per_m)
           + x.output_tokens * cp.output_per_m)::bigint
  ELSE x.cost_micro END`

// 聚合列：请求数、消耗、从余额扣的、已匹配数、真实成本、已匹配记录的消耗、未匹配数、未匹配估算、其中“不计入匹配率”的未匹配数（渠道不支持读取实际花费 / 没记渠道 / 本机处理 / 渠道已删除）
const revCols = `count(*), COALESCE(sum(x.cost_micro),0)::bigint, COALESCE(sum(x.charged_micro),0)::bigint,
  count(*) FILTER (WHERE x.upstream_cost_micro IS NOT NULL), COALESCE(sum(x.upstream_cost_micro),0)::bigint,
  COALESCE(sum(x.cost_micro) FILTER (WHERE x.upstream_cost_micro IS NOT NULL),0)::bigint,
  count(*) FILTER (WHERE x.upstream_cost_micro IS NULL AND x.cost_micro > 0),
  COALESCE(sum(` + revEstimate + `) FILTER (WHERE x.upstream_cost_micro IS NULL AND x.cost_micro > 0),0)::bigint,
  count(*) FILTER (WHERE x.upstream_cost_micro IS NULL AND x.cost_micro > 0 AND ` + covUnsupportedSQL + `)`

type revAgg struct {
	Requests, Consumed, Charged, Matched, Upstream, ConsumedMatched, Unmatched, Estimate int64
	Unsupported                                                                          int64 // 未匹配里“不计入匹配率”的（渠道不支持 / 没记渠道等）
}

func (a *revAgg) scanArgs() []any {
	return []any{&a.Requests, &a.Consumed, &a.Charged, &a.Matched, &a.Upstream, &a.ConsumedMatched, &a.Unmatched, &a.Estimate, &a.Unsupported}
}

// metrics 按口径算出各项（金额为币种单位）。
func (a revAgg) metrics(ratio float64) map[string]any {
	totalCost := a.Upstream + a.Estimate
	revenue := int64(math.Round(float64(a.Consumed) * ratio))
	// 匹配率的分母只算“所在渠道支持读取实际花费”的记录；不支持的单列 unsupportedRequests
	matchRate := any(nil)
	if d := a.Matched + a.Unmatched - a.Unsupported; d > 0 {
		matchRate = math.Round(float64(a.Matched)/float64(d)*1e4) / 1e4
	}
	var margin any // 利润率 = 利润 ÷ 收入；收入为 0 时为 null（界面显示“—”）
	if revenue != 0 {
		margin = math.Round(float64(revenue-totalCost)/float64(revenue)*1e4) / 1e4
	}
	return map[string]any{
		"profitMargin": margin, "requests": a.Requests, "consumedAmount": amtOf(a.Consumed), "chargedFromBalanceAmount": amtOf(a.Charged),
		"matchedRequests": a.Matched, "unmatchedRequests": a.Unmatched, "matchRate": matchRate,
		"unsupportedRequests": a.Unsupported, "supportedUnmatchedRequests": a.Unmatched - a.Unsupported,
		"upstreamCostAmount": amtOf(a.Upstream), "unmatchedEstimateAmount": amtOf(a.Estimate), "totalCostAmount": amtOf(totalCost),
		"grossMarginAmount": amtOf(a.Consumed - totalCost), "matchedConsumedAmount": amtOf(a.ConsumedMatched), "matchedGrossMarginAmount": amtOf(a.ConsumedMatched - a.Upstream),
		"revenueAmount": amtOf(revenue), "profitAmount": amtOf(revenue - totalCost),
		"profitMatchedOnlyAmount": amtOf(int64(math.Round(float64(a.ConsumedMatched)*ratio)) - a.Upstream),
	}
}

func (s *Server) revenueAgg(ctx context.Context, rg revRange) (revAgg, error) {
	var a revAgg
	err := s.DB.QueryRow(ctx, `SELECT `+revCols+revFrom+`WHERE x.created_at >= $1 AND x.created_at < $2`, rg.From, rg.To).Scan(a.scanArgs()...)
	return a, err
}

// revenueSummary：GET /platform/revenue/summary?from=&to=
func (s *Server) revenueSummary(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	a, err := s.revenueAgg(ctx, rg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	ratio := s.revenueRatio(ctx, rg.To)
	out := a.metrics(ratio.Ratio)

	// 充值（期内）：credits 码实收 / 面值；套餐码填了实收的计入
	var crN, crFace, crPaid, plN, plPaidN, plPaid int64
	_ = s.DB.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE b.type='credits'), COALESCE(sum(b.amount_micro) FILTER (WHERE b.type='credits'),0)::bigint,
		        COALESCE(sum(COALESCE(b.paid_micro,b.amount_micro)) FILTER (WHERE b.type='credits'),0)::bigint,
		        count(*) FILTER (WHERE b.type='plan'), count(*) FILTER (WHERE b.type='plan' AND b.paid_micro IS NOT NULL),
		        COALESCE(sum(b.paid_micro) FILTER (WHERE b.type='plan'),0)::bigint
		 FROM redemptions rd JOIN redeem_codes c ON c.id=rd.code_id JOIN redeem_batches b ON b.id=c.batch_id
		 WHERE rd.redeemed_at >= $1 AND rd.redeemed_at < $2`, rg.From, rg.To).Scan(&crN, &crFace, &crPaid, &plN, &plPaidN, &plPaid)
	// 在线支付订单（期内按支付时间）：积分包 / 套餐订阅 / 重置卡的实收（扣除退款）与面值
	var oCrN, oCrPaid, oCrFace, oPlN, oPlPaid, oRsN, oRsPaid, oRefund int64
	_ = s.DB.QueryRow(ctx,
		`SELECT count(*) FILTER (WHERE kind='credits_pack'), COALESCE(sum(net) FILTER (WHERE kind='credits_pack'),0)::bigint, COALESCE(sum(face_left) FILTER (WHERE kind='credits_pack'),0)::bigint,
		        count(*) FILTER (WHERE kind='plan_subscription'), COALESCE(sum(net) FILTER (WHERE kind='plan_subscription'),0)::bigint,
		        count(*) FILTER (WHERE kind='reset_card'), COALESCE(sum(net) FILTER (WHERE kind='reset_card'),0)::bigint, COALESCE(sum(refund_cents * `+orderMicroPerCent+`),0)::bigint
		 FROM (SELECT kind, face_micro, bonus_micro, refund_cents, round((face_micro + bonus_micro)::numeric * (COALESCE(paid_cents,0) - refund_cents) / NULLIF(paid_cents,0)) AS face_left, (COALESCE(paid_cents,0) - refund_cents) * `+orderMicroPerCent+` AS net FROM payment_orders
		       WHERE status IN ('paid','refunding','refunded','failed') AND paid_at >= $1 AND paid_at < $2) o`, rg.From, rg.To).
		Scan(&oCrN, &oCrPaid, &oCrFace, &oPlN, &oPlPaid, &oRsN, &oRsPaid, &oRefund)
	// 已发放额度（期内，余额流水正数）
	var issRedeem, issPlan, issAdmin int64
	_ = s.DB.QueryRow(ctx,
		`SELECT COALESCE(sum(delta_micro) FILTER (WHERE reason IN ('redeem','purchase')),0)::bigint, COALESCE(sum(delta_micro) FILTER (WHERE reason='plan_grant'),0)::bigint,
		        COALESCE(sum(delta_micro) FILTER (WHERE reason='admin_adjust' AND delta_micro > 0),0)::bigint
		 FROM credit_ledger WHERE created_at >= $1 AND created_at < $2 AND delta_micro > 0`, rg.From, rg.To).Scan(&issRedeem, &issPlan, &issAdmin)
	var liability int64
	var holders int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(balance_micro) FILTER (WHERE balance_micro > 0),0)::bigint, count(*) FILTER (WHERE balance_micro > 0) FROM credit_accounts`).Scan(&liability, &holders)

	out["recharge"] = map[string]any{
		"paidAmount": amtOf(crPaid + plPaid + oCrPaid + oPlPaid + oRsPaid), "creditsRedemptions": crN, "creditsFaceAmount": amtOf(crFace), "creditsPaidAmount": amtOf(crPaid),
		"planRedemptions": plN, "planRedemptionsWithPaid": plPaidN, "planPaidAmount": amtOf(plPaid),
		"redeemPaidAmount": amtOf(crPaid + plPaid),
		"orders": map[string]any{"count": oCrN + oPlN + oRsN, "paidAmount": amtOf(oCrPaid + oPlPaid + oRsPaid), "creditsCount": oCrN, "creditsPaidAmount": amtOf(oCrPaid),
			"creditsFaceAmount": amtOf(oCrFace), "planCount": oPlN, "planPaidAmount": amtOf(oPlPaid), "resetCount": oRsN, "resetPaidAmount": amtOf(oRsPaid),
			"refundAmount": amtOf(oRefund), "note": "在线支付订单按支付时间统计，已扣除退款；人民币按 1 元 = 1 个平台币种单位折算"},
	}
	out["issued"] = map[string]any{"totalAmount": amtOf(issRedeem + issPlan + issAdmin), "redeemAmount": amtOf(issRedeem), "planGrantAmount": amtOf(issPlan), "adminAdjustAmount": amtOf(issAdmin)}
	out["liability"] = map[string]any{"unusedBalanceAmount": amtOf(liability), "unusedBalancePaidAmount": amtOf(int64(math.Round(float64(liability) * ratio.Ratio))), "users": holders}
	out["ratio"] = ratio.json(w)
	out["from"], out["to"], out["currency"], out["costBasis"] = rg.FromS, rg.ToS, s.currencyOf(ctx), s.billingCfg(ctx).CostBasis
	writeJSON(w, http.StatusOK, out)
}

// revenueSeries：GET /platform/revenue/series?from=&to=&granularity=day|month —— 趋势（北京时间，补齐空档）。
func (s *Server) revenueSeries(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	gran := r.URL.Query().Get("granularity")
	if gran == "" {
		gran = "day"
	}
	if gran != "day" && gran != "month" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "granularity 只能是 day 或 month")
		return
	}
	format := "YYYY-MM-DD"
	if gran == "month" {
		format = "YYYY-MM"
	}
	ctx := r.Context()
	rows, err := s.DB.Query(ctx, `SELECT to_char((x.created_at + interval '8 hours') AT TIME ZONE 'UTC', '`+format+`'), `+revCols+revFrom+
		`WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY 1`, rg.From, rg.To)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	got := map[string]revAgg{}
	for rows.Next() {
		var k string
		var a revAgg
		if rows.Scan(append([]any{&k}, a.scanArgs()...)...) == nil {
			got[k] = a
		}
	}
	rows.Close()
	ratio := s.revenueRatio(ctx, rg.To)
	data := []map[string]any{}
	for t := rg.From; t.Before(rg.To); {
		k := t.Format("2006-01-02")
		next := t.AddDate(0, 0, 1)
		if gran == "month" {
			k = t.Format("2006-01")
			next = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, cnZone)
		}
		m := got[k].metrics(ratio.Ratio)
		m["period"] = k
		data = append(data, m)
		t = next
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "granularity": gran, "currency": s.currencyOf(ctx), "ratio": ratio.json(w), "data": data})
}

// revenueBreakdown：GET /platform/revenue/breakdown?from=&to=&groupBy=channel|model|user|plan|line&limit=20 —— 按维度排行（按消耗额度降序）。
func (s *Server) revenueBreakdown(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	q := r.URL.Query()
	by := q.Get("groupBy")
	if by == "" {
		by = "channel"
	}
	limit := 20
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 200 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "limit 需在 1 到 200 之间")
			return
		}
		limit = n
	}
	var keyExpr, labelExpr, join string
	switch by {
	case "channel":
		keyExpr, labelExpr = "COALESCE(x.channel_id::text,'')", "CASE WHEN x.channel_id IS NULL THEN '未记录渠道' ELSE COALESCE(ch.name, '已删除的渠道') END"
		join = "LEFT JOIN channels ch ON ch.id=x.channel_id"
	case "model":
		keyExpr, labelExpr = "x.model_slug", "x.model_slug"
	case "user":
		keyExpr, labelExpr = "x.user_id::text", "COALESCE(u.email, '已删除的用户')"
		join = "LEFT JOIN users u ON u.id=x.user_id"
	case "line":
		keyExpr = "COALESCE(x.route_group_id::text,'auto')"
		labelExpr = "CASE WHEN x.route_group_id IS NULL THEN '自动' ELSE COALESCE(NULLIF(g.label,''), g.name, '已删除的线路') END"
		join = "LEFT JOIN route_groups g ON g.id=x.route_group_id"
	case "plan": // 记录发生时该用户生效的套餐（有效订阅取 tier 最高），没有订阅记为默认套餐
		keyExpr = "COALESCE(sp.id::text, dp.id::text, '')"
		labelExpr = "COALESCE(sp.name, dp.name, '无套餐')"
		join = planJoin // 团队空间的用量算到团队当时的套餐
	default:
		writeErr(w, http.StatusBadRequest, "request.invalid", "groupBy 只能是 channel、model、user、plan 或 line")
		return
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, rg.To)
	total, _ := s.revenueAgg(ctx, rg)
	rows, err := s.DB.Query(ctx, `SELECT `+keyExpr+`, `+labelExpr+`, `+revCols+revFrom+join+
		` WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY 1, 2 ORDER BY 4 DESC, 3 DESC LIMIT $3`, rg.From, rg.To, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	data := []map[string]any{}
	for rows.Next() {
		var key, label string
		var a revAgg
		if rows.Scan(append([]any{&key, &label}, a.scanArgs()...)...) != nil {
			continue
		}
		m := a.metrics(ratio.Ratio)
		m["key"], m["label"], m["rank"] = key, label, len(data)+1
		share := 0.0
		if total.Consumed > 0 {
			share = math.Round(float64(a.Consumed)/float64(total.Consumed)*1e4) / 1e4
		}
		m["share"] = share
		data = append(data, m)
	}
	rows.Close()
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "groupBy": by, "currency": s.currencyOf(ctx), "ratio": ratio.json(w),
		"total": total.metrics(ratio.Ratio), "data": data})
}
