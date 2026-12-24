package httpapi

import (
	"context"
	"encoding/csv"
	"fmt"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 套餐与用户盈亏分析（平台管理员）：
// 对比「套餐实际收款 / 套餐定价折算 + 加量包实收」与「实际模型上游消耗金额」，
// 识别亏损用户、按套餐聚合真实毛利与消耗比，补齐传统“单次调用按比例折算”无法衡量包月订阅盈亏的缺口。

type planRefInfo struct {
	ID              string
	Slug            string
	Name            string
	Tier            int
	IsDefault       bool
	MonthlyRefMicro int64  // 30 天参考价（微单位），来自 plans.monthly_price_cents 或 price_items
	PriceSource     string // "plan" | "price_item" | "free"
}

type userProfitRow struct {
	UserID          string
	Email           string
	DisplayName     string
	PlanID          string
	PlanName        string
	PlanTier        int
	PlanMonthlyRef  int64
	SubOverlapDays  float64
	PaidPlanMicro   int64 // 期内按重叠天数分摊的真实套餐收款（在线订单 + 已填实收的套餐码）
	RefPlanMicro    int64 // 期内按套餐月价折算的参考套餐收入（当无实付记录时用于衡量套餐定价盈亏）
	TopupPaidMicro  int64 // 期内实付积分包 / 积分兑换码 / 重置卡
	EffectiveRev    int64 // 有效收入 = (PaidPlanMicro>0 ? PaidPlanMicro : RefPlanMicro) + TopupPaidMicro
	RevenueSource   string // "paid" | "plan_ref" | "mixed" | "none"
	Requests        int64
	ListConsumed    int64
	UpstreamCost    int64
	UnmatchedEst    int64
	ActualCost      int64
	Matched         int64
	Unmatched       int64
	Unsupported     int64
	NetProfit       int64 // EffectiveRev - ActualCost
	CostRatio       *float64
	ProfitMargin    *float64
	IsLoss          bool
	LossMicro       int64
}

type planProfitAgg struct {
	PlanID          string
	PlanSlug        string
	PlanName        string
	Tier            int
	MonthlyRefMicro int64
	PriceSource     string
	ActiveUsers     int64
	PayingUsers     int64
	LossUsers       int64
	PaidPlanMicro   int64
	RefPlanMicro    int64
	TopupPaidMicro  int64
	TotalRevMicro   int64
	ListConsumed    int64
	ActualCost      int64
	Requests        int64
	TotalLossMicro  int64
}

func overlapDays(aStart, aEnd, bStart, bEnd time.Time) float64 {
	s := aStart
	if bStart.After(s) {
		s = bStart
	}
	e := aEnd
	if bEnd.Before(e) {
		e = bEnd
	}
	if !e.After(s) {
		return 0
	}
	return e.Sub(s).Hours() / 24.0
}

// loadPlanRefPrices 读取所有套餐及其 30 天参考价（优先 plans.monthly_price_cents，其次 price_items 最低折算月价）。
func (s *Server) loadPlanRefPrices(ctx context.Context) (map[string]*planRefInfo, *planRefInfo) {
	plans := map[string]*planRefInfo{}
	var defPlan *planRefInfo
	rows, err := s.DB.Query(ctx, `SELECT id::text, COALESCE(slug,''), name, tier, is_default, monthly_price_cents FROM plans`)
	if err == nil {
		for rows.Next() {
			p := &planRefInfo{}
			var cents int64
			if rows.Scan(&p.ID, &p.Slug, &p.Name, &p.Tier, &p.IsDefault, &cents) == nil {
				if cents > 0 {
					p.MonthlyRefMicro = cents * 10000
					p.PriceSource = "plan"
				} else {
					p.PriceSource = "free"
				}
				plans[p.ID] = p
				if p.IsDefault {
					defPlan = p
				}
			}
		}
		rows.Close()
	}
	// 对 monthly_price_cents = 0 的套餐，尝试从 price_items 读取启用中的最低折算月价
	if rows, err := s.DB.Query(ctx, `
		SELECT plan_id::text, price_cents, plan_days
		FROM price_items
		WHERE kind='plan_subscription' AND plan_id IS NOT NULL AND plan_days > 0 AND enabled
		ORDER BY (price_cents::float8 / plan_days) ASC`); err == nil {
		for rows.Next() {
			var pid string
			var cents int64
			var days int
			if rows.Scan(&pid, &cents, &days) == nil {
				if p, ok := plans[pid]; ok && p.MonthlyRefMicro == 0 && cents > 0 && days > 0 {
					p.MonthlyRefMicro = int64(math.Round(float64(cents) * 10000.0 * 30.0 / float64(days)))
					p.PriceSource = "price_item"
				}
			}
		}
		rows.Close()
	}
	return plans, defPlan
}

type profitabilityResult struct {
	From, To string
	Currency string
	Summary  map[string]any
	Plans    []map[string]any
	Series   []map[string]any
	Users    []userProfitRow
}

func (s *Server) computeProfitability(ctx context.Context, rg revRange) (*profitabilityResult, error) {
	plansByID, defPlan := s.loadPlanRefPrices(ctx)
	users := map[string]*userProfitRow{}
	ensureUser := func(uid string) *userProfitRow {
		if u, ok := users[uid]; ok {
			return u
		}
		u := &userProfitRow{UserID: uid}
		if defPlan != nil {
			u.PlanID, u.PlanName, u.PlanTier, u.PlanMonthlyRef = defPlan.ID, defPlan.Name, defPlan.Tier, defPlan.MonthlyRefMicro
		} else {
			u.PlanName = "无套餐"
		}
		users[uid] = u
		return u
	}

	// 1. 期内模型调用消费与实际成本（按用户聚合）
	usageRows, err := s.DB.Query(ctx,
		`SELECT x.user_id::text, COALESCE(u.email,''), COALESCE(u.display_name,''), `+revCols+revFrom+
			`LEFT JOIN users u ON u.id=x.user_id WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY x.user_id, u.email, u.display_name`,
		rg.From, rg.To)
	if err != nil {
		return nil, err
	}
	for usageRows.Next() {
		var uid, email, name string
		var a revAgg
		if usageRows.Scan(append([]any{&uid, &email, &name}, a.scanArgs()...)...) == nil {
			u := ensureUser(uid)
			u.Email, u.DisplayName = email, name
			u.Requests = a.Requests
			u.ListConsumed = a.Consumed
			u.UpstreamCost = a.Upstream
			u.UnmatchedEst = a.Estimate
			u.ActualCost = a.Upstream + a.Estimate
			u.Matched = a.Matched
			u.Unmatched = a.Unmatched
			u.Unsupported = a.Unsupported
		}
	}
	usageRows.Close()

	// 2. 期内有效订阅（与 [From, To) 重叠的订阅）：归属最高档位套餐，并计算参考月价按重叠天数分摊
	type subSpan struct {
		uid, email, name, pid string
		starts, ends          time.Time
		orderID               string
		tier                  int
	}
	subMap := map[string][]subSpan{}
	if rows, err := s.DB.Query(ctx, `
		SELECT sb.user_id::text, COALESCE(u.email,''), COALESCE(u.display_name,''), sb.plan_id::text,
		       sb.starts_at, LEAST(sb.ends_at, COALESCE(sb.canceled_at, sb.ends_at)) AS eff_end,
		       COALESCE(sb.order_id::text,''), p.tier
		FROM subscriptions sb
		JOIN plans p ON p.id=sb.plan_id
		LEFT JOIN users u ON u.id=sb.user_id
		WHERE sb.starts_at < $2 AND LEAST(sb.ends_at, COALESCE(sb.canceled_at, sb.ends_at)) > $1
		ORDER BY p.tier DESC, sb.ends_at DESC`, rg.From, rg.To); err == nil {
		for rows.Next() {
			var sp subSpan
			if rows.Scan(&sp.uid, &sp.email, &sp.name, &sp.pid, &sp.starts, &sp.ends, &sp.orderID, &sp.tier) == nil {
				u := ensureUser(sp.uid)
				if u.Email == "" {
					u.Email, u.DisplayName = sp.email, sp.name
				}
				subMap[sp.uid] = append(subMap[sp.uid], sp)
				// 记录用户期内最高档位套餐
				if p := plansByID[sp.pid]; p != nil {
					if u.SubOverlapDays == 0 || p.Tier > u.PlanTier {
						u.PlanID, u.PlanName, u.PlanTier, u.PlanMonthlyRef = p.ID, p.Name, p.Tier, p.MonthlyRefMicro
					}
				}
			}
		}
		rows.Close()
	}

	// 计算每日分摊的套餐参考收入（按用户每日取重叠的最高档位套餐，避免同一用户多个重叠订阅重复计数）
	dailyRefRev := map[string]int64{}
	dailyPaidRev := map[string]int64{}
	for uid, spans := range subMap {
		u := ensureUser(uid)
		for day := rg.From; day.Before(rg.To); day = day.AddDate(0, 0, 1) {
			next := day.AddDate(0, 0, 1)
			var bestP *planRefInfo
			var bestOv float64
			for _, sp := range spans {
				ov := overlapDays(sp.starts, sp.ends, day, next)
				if ov <= 0 {
					continue
				}
				p := plansByID[sp.pid]
				if p == nil {
					continue
				}
				if bestP == nil || p.Tier > bestP.Tier {
					bestP = p
					bestOv = ov
				}
			}
			if bestP != nil && bestOv > 0 {
				u.SubOverlapDays += bestOv
				if bestP.MonthlyRefMicro > 0 {
					dayMicro := int64(math.Round(float64(bestP.MonthlyRefMicro) * bestOv / 30.0))
					u.RefPlanMicro += dayMicro
					dailyRefRev[day.Format("2006-01-02")] += dayMicro
				}
			}
		}
	}

	// 3. 在线支付订单实收（plan_subscription 按服务期与 [From, To) 重叠天数分摊；credits_pack / reset_card 按支付时间落入区间计）
	if rows, err := s.DB.Query(ctx, `
		SELECT o.user_id::text, COALESCE(u.email,''), COALESCE(u.display_name,''), o.kind,
		       COALESCE((o.item_snapshot->>'planDays')::int, 30),
		       (COALESCE(o.paid_cents,0) - o.refund_cents) * `+orderMicroPerCent+`,
		       o.paid_at
		FROM payment_orders o
		LEFT JOIN users u ON u.id=o.user_id
		WHERE o.user_id IS NOT NULL
		  AND o.status IN ('paid','refunding','refunded','failed') -- failed = 已收款、发放未完成
		  AND o.paid_at IS NOT NULL
		  AND (COALESCE(o.paid_cents,0) - o.refund_cents) > 0
		  AND (
		    (o.kind = 'plan_subscription' AND o.paid_at < $2 AND o.paid_at + make_interval(days => GREATEST(COALESCE((o.item_snapshot->>'planDays')::int, 30), 1)) > $1)
		    OR (o.kind <> 'plan_subscription' AND o.paid_at >= $1 AND o.paid_at < $2)
		  )`, rg.From, rg.To); err == nil {
		for rows.Next() {
			var uid, email, name, kind string
			var planDays int
			var netMicro int64
			var paidAt time.Time
			if rows.Scan(&uid, &email, &name, &kind, &planDays, &netMicro, &paidAt) == nil {
				u := ensureUser(uid)
				if u.Email == "" {
					u.Email, u.DisplayName = email, name
				}
				if kind == "plan_subscription" {
					if planDays <= 0 {
						planDays = 30
					}
					spanEnd := paidAt.Add(time.Duration(planDays) * 24 * time.Hour)
					ov := overlapDays(paidAt, spanEnd, rg.From, rg.To)
					if ov > 0 {
						share := int64(math.Round(float64(netMicro) * ov / float64(planDays)))
						u.PaidPlanMicro += share
						perDay := float64(netMicro) / float64(planDays)
						for day := rg.From; day.Before(rg.To); day = day.AddDate(0, 0, 1) {
							dov := overlapDays(paidAt, spanEnd, day, day.AddDate(0, 0, 1))
							if dov > 0 {
								dailyPaidRev[day.Format("2006-01-02")] += int64(math.Round(perDay * dov))
							}
						}
					}
				} else {
					u.TopupPaidMicro += netMicro
					dayKey := paidAt.In(cnZone).Format("2006-01-02")
					dailyPaidRev[dayKey] += netMicro
				}
			}
		}
		rows.Close()
	}

	// 4. 兑换码实收：套餐码（已填 paid_micro，按 plan_days 重叠分摊）；积分码（期内兑换，取 paid_micro 或 face）
	if rows, err := s.DB.Query(ctx, `
		SELECT r.user_id::text, COALESCE(u.email,''), COALESCE(u.display_name,''), b.type,
		       COALESCE(b.plan_days, 30),
		       COALESCE(b.paid_micro, CASE WHEN b.type='credits' THEN b.amount_micro ELSE 0 END)::bigint,
		       r.redeemed_at
		FROM redemptions r
		JOIN redeem_codes c ON c.id=r.code_id
		JOIN redeem_batches b ON b.id=c.batch_id
		LEFT JOIN users u ON u.id=r.user_id
		WHERE (
		  (b.type='plan' AND b.paid_micro IS NOT NULL AND b.paid_micro > 0 AND r.redeemed_at < $2 AND r.redeemed_at + make_interval(days => GREATEST(COALESCE(b.plan_days,30), 1)) > $1)
		  OR (b.type='credits' AND r.redeemed_at >= $1 AND r.redeemed_at < $2)
		)`, rg.From, rg.To); err == nil {
		for rows.Next() {
			var uid, email, name, btype string
			var planDays int
			var paidMicro int64
			var at time.Time
			if rows.Scan(&uid, &email, &name, &btype, &planDays, &paidMicro, &at) == nil {
				if paidMicro <= 0 {
					continue
				}
				u := ensureUser(uid)
				if u.Email == "" {
					u.Email, u.DisplayName = email, name
				}
				if btype == "plan" {
					if planDays <= 0 {
						planDays = 30
					}
					spanEnd := at.Add(time.Duration(planDays) * 24 * time.Hour)
					ov := overlapDays(at, spanEnd, rg.From, rg.To)
					if ov > 0 {
						share := int64(math.Round(float64(paidMicro) * ov / float64(planDays)))
						u.PaidPlanMicro += share
						perDay := float64(paidMicro) / float64(planDays)
						for day := rg.From; day.Before(rg.To); day = day.AddDate(0, 0, 1) {
							dov := overlapDays(at, spanEnd, day, day.AddDate(0, 0, 1))
							if dov > 0 {
								dailyPaidRev[day.Format("2006-01-02")] += int64(math.Round(perDay * dov))
							}
						}
					}
				} else {
					u.TopupPaidMicro += paidMicro
					dayKey := at.In(cnZone).Format("2006-01-02")
					dailyPaidRev[dayKey] += paidMicro
				}
			}
		}
		rows.Close()
	}

	// 5. 每日实际模型成本趋势
	dailyUsage := map[string]revAgg{}
	if rows, err := s.DB.Query(ctx,
		`SELECT to_char((x.created_at + interval '8 hours') AT TIME ZONE 'UTC', 'YYYY-MM-DD'), `+revCols+revFrom+
			`WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY 1`, rg.From, rg.To); err == nil {
		for rows.Next() {
			var k string
			var a revAgg
			if rows.Scan(append([]any{&k}, a.scanArgs()...)...) == nil {
				dailyUsage[k] = a
			}
		}
		rows.Close()
	}

	// 6. 汇总每个用户 & 每个套餐
	planAggs := map[string]*planProfitAgg{}
	for _, p := range plansByID {
		planAggs[p.ID] = &planProfitAgg{
			PlanID: p.ID, PlanSlug: p.Slug, PlanName: p.Name, Tier: p.Tier,
			MonthlyRefMicro: p.MonthlyRefMicro, PriceSource: p.PriceSource,
		}
	}

	var (
		totPaidPlan, totEstPlan, totTopup, totRev int64
		totListConsumed, totActualCost, totReqs   int64
		totLossMicro                              int64
		activeUsers, payingUsers, lossUsers       int64
		healthyUsers                              int64
	)

	userList := make([]userProfitRow, 0, len(users))
	for _, u := range users {
		// 有效套餐收入：优先实付，无实付时用套餐月价折算
		planRev := u.PaidPlanMicro
		if planRev > 0 {
			u.RevenueSource = "paid"
		} else if u.RefPlanMicro > 0 {
			planRev = u.RefPlanMicro
			u.RevenueSource = "plan_ref"
		} else if u.TopupPaidMicro > 0 {
			u.RevenueSource = "paid"
		} else {
			u.RevenueSource = "none"
		}
		if u.PaidPlanMicro == 0 && u.RefPlanMicro > 0 && u.TopupPaidMicro > 0 {
			u.RevenueSource = "mixed"
		}
		u.EffectiveRev = planRev + u.TopupPaidMicro
		u.NetProfit = u.EffectiveRev - u.ActualCost
		if u.EffectiveRev > 0 {
			cr := math.Round(float64(u.ActualCost)/float64(u.EffectiveRev)*1e4) / 1e4
			pm := math.Round(float64(u.NetProfit)/float64(u.EffectiveRev)*1e4) / 1e4
			u.CostRatio = &cr
			u.ProfitMargin = &pm
		}
		if u.ActualCost > u.EffectiveRev {
			u.IsLoss = true
			u.LossMicro = u.ActualCost - u.EffectiveRev
			lossUsers++
			totLossMicro += u.LossMicro
		} else if u.Requests > 0 || u.EffectiveRev > 0 {
			healthyUsers++
		}
		if u.Requests > 0 || u.SubOverlapDays > 0 || u.EffectiveRev > 0 {
			activeUsers++
		}
		if u.EffectiveRev > 0 {
			payingUsers++
		}
		if u.PaidPlanMicro > 0 {
			totPaidPlan += u.PaidPlanMicro
		} else {
			totEstPlan += u.RefPlanMicro
		}
		totTopup += u.TopupPaidMicro
		totRev += u.EffectiveRev
		totListConsumed += u.ListConsumed
		totActualCost += u.ActualCost
		totReqs += u.Requests

		// 写入套餐汇总
		pid := u.PlanID
		if pid == "" {
			pid = "_none"
		}
		pa, ok := planAggs[pid]
		if !ok {
			pa = &planProfitAgg{PlanID: u.PlanID, PlanName: u.PlanName, Tier: u.PlanTier, MonthlyRefMicro: u.PlanMonthlyRef, PriceSource: "free"}
			planAggs[pid] = pa
		}
		if u.Requests > 0 || u.SubOverlapDays > 0 || u.EffectiveRev > 0 {
			pa.ActiveUsers++
		}
		if u.EffectiveRev > 0 {
			pa.PayingUsers++
		}
		if u.IsLoss {
			pa.LossUsers++
			pa.TotalLossMicro += u.LossMicro
		}
		if u.PaidPlanMicro > 0 {
			pa.PaidPlanMicro += u.PaidPlanMicro
		} else {
			pa.RefPlanMicro += u.RefPlanMicro
		}
		pa.TopupPaidMicro += u.TopupPaidMicro
		pa.TotalRevMicro += u.EffectiveRev
		pa.ListConsumed += u.ListConsumed
		pa.ActualCost += u.ActualCost
		pa.Requests += u.Requests

		userList = append(userList, *u)
	}

	// 组装套餐列表（按档位升序）
	planSlice := make([]*planProfitAgg, 0, len(planAggs))
	for _, pa := range planAggs {
		if pa.ActiveUsers == 0 && pa.MonthlyRefMicro == 0 && pa.PlanID == "" {
			continue
		}
		planSlice = append(planSlice, pa)
	}
	sort.Slice(planSlice, func(i, j int) bool {
		if planSlice[i].Tier != planSlice[j].Tier {
			return planSlice[i].Tier < planSlice[j].Tier
		}
		return planSlice[i].PlanName < planSlice[j].PlanName
	})
	plansOut := make([]map[string]any, 0, len(planSlice))
	for _, pa := range planSlice {
		net := pa.TotalRevMicro - pa.ActualCost
		var margin, costRatio any
		if pa.TotalRevMicro > 0 {
			margin = math.Round(float64(net)/float64(pa.TotalRevMicro)*1e4) / 1e4
			costRatio = math.Round(float64(pa.ActualCost)/float64(pa.TotalRevMicro)*1e4) / 1e4
		}
		avgCost, avgRev := 0.0, 0.0
		if pa.ActiveUsers > 0 {
			avgCost = amtOf(pa.ActualCost) / float64(pa.ActiveUsers)
			avgRev = amtOf(pa.TotalRevMicro) / float64(pa.ActiveUsers)
		}
		plansOut = append(plansOut, map[string]any{
			"planId":               pa.PlanID,
			"slug":                 pa.PlanSlug,
			"name":                 pa.PlanName,
			"tier":                 pa.Tier,
			"monthlyPriceAmount":   amtOf(pa.MonthlyRefMicro),
			"priceSource":          pa.PriceSource,
			"activeUsers":          pa.ActiveUsers,
			"payingUsers":          pa.PayingUsers,
			"lossUsers":            pa.LossUsers,
			"paidPlanAmount":       amtOf(pa.PaidPlanMicro),
			"estimatedPlanAmount":  amtOf(pa.RefPlanMicro),
			"topupAmount":          amtOf(pa.TopupPaidMicro),
			"totalRevenueAmount":   amtOf(pa.TotalRevMicro),
			"listConsumedAmount":   amtOf(pa.ListConsumed),
			"actualCostAmount":     amtOf(pa.ActualCost),
			"netProfitAmount":      amtOf(net),
			"profitMargin":         margin,
			"costRatio":            costRatio,
			"avgCostPerUserAmount": math.Round(avgCost*1e4) / 1e4,
			"avgRevPerUserAmount":  math.Round(avgRev*1e4) / 1e4,
			"totalLossAmount":      amtOf(pa.TotalLossMicro),
			"requests":             pa.Requests,
		})
	}

	// 组装每日趋势（收入优先用实付，无实付的订阅用参考折算）
	seriesOut := []map[string]any{}
	eachDay(rg, func(day string) {
		a := dailyUsage[day]
		cost := a.Upstream + a.Estimate
		rev := dailyPaidRev[day]
		if rev == 0 {
			rev = dailyRefRev[day]
		} else if dailyRefRev[day] > rev {
			// 若只有部分用户有实付记录，保证趋势反映总体参考规模
			rev = dailyPaidRev[day] + (dailyRefRev[day]-dailyPaidRev[day])/2
		}
		seriesOut = append(seriesOut, map[string]any{
			"date":               day,
			"requests":           a.Requests,
			"listConsumedAmount": amtOf(a.Consumed),
			"actualCostAmount":   amtOf(cost),
			"revenueAmount":      amtOf(rev),
			"netProfitAmount":    amtOf(rev - cost),
		})
	})

	totNet := totRev - totActualCost
	var totMargin, totCostRatio any
	if totRev > 0 {
		totMargin = math.Round(float64(totNet)/float64(totRev)*1e4) / 1e4
		totCostRatio = math.Round(float64(totActualCost)/float64(totRev)*1e4) / 1e4
	}
	summary := map[string]any{
		"paidPlanRevenueAmount":      amtOf(totPaidPlan),
		"estimatedPlanRevenueAmount": amtOf(totEstPlan),
		"topupRevenueAmount":         amtOf(totTopup),
		"totalRevenueAmount":         amtOf(totRev),
		"listConsumedAmount":         amtOf(totListConsumed),
		"actualModelCostAmount":      amtOf(totActualCost),
		"netProfitAmount":            amtOf(totNet),
		"profitMargin":               totMargin,
		"costRatio":                  totCostRatio,
		"activeUsers":                activeUsers,
		"payingUsers":                payingUsers,
		"lossUsers":                  lossUsers,
		"healthyUsers":               healthyUsers,
		"totalLossAmount":            amtOf(totLossMicro),
		"requests":                   totReqs,
	}

	return &profitabilityResult{
		From:     rg.FromS,
		To:       rg.ToS,
		Currency: s.currencyOf(ctx),
		Summary:  summary,
		Plans:    plansOut,
		Series:   seriesOut,
		Users:    userList,
	}, nil
}

func filterSortProfitUsers(list []userProfitRow, q, planID string, onlyLoss bool, sortBy, order string) []userProfitRow {
	ql := strings.ToLower(strings.TrimSpace(q))
	out := make([]userProfitRow, 0, len(list))
	for _, u := range list {
		if onlyLoss && !u.IsLoss {
			continue
		}
		if planID != "" && u.PlanID != planID {
			continue
		}
		if ql != "" && !strings.Contains(strings.ToLower(u.Email), ql) && !strings.Contains(strings.ToLower(u.DisplayName), ql) && !strings.Contains(strings.ToLower(u.PlanName), ql) {
			continue
		}
		out = append(out, u)
	}
	desc := order != "asc"
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		var cmp int
		switch sortBy {
		case "loss":
			// 默认最大亏损排在最前（netProfit 最小 / lossMicro 最大）
			if a.NetProfit < b.NetProfit {
				cmp = 1
			} else if a.NetProfit > b.NetProfit {
				cmp = -1
			}
		case "profit":
			cmp = cmpInt64(a.NetProfit, b.NetProfit)
		case "cost":
			cmp = cmpInt64(a.ActualCost, b.ActualCost)
		case "revenue":
			cmp = cmpInt64(a.EffectiveRev, b.EffectiveRev)
		case "consumed":
			cmp = cmpInt64(a.ListConsumed, b.ListConsumed)
		case "requests":
			cmp = cmpInt64(a.Requests, b.Requests)
		case "costRatio":
			ra, rb := -1.0, -1.0
			if a.CostRatio != nil {
				ra = *a.CostRatio
			} else if a.ActualCost > 0 {
				ra = 9999
			}
			if b.CostRatio != nil {
				rb = *b.CostRatio
			} else if b.ActualCost > 0 {
				rb = 9999
			}
			if ra < rb {
				cmp = -1
			} else if ra > rb {
				cmp = 1
			}
		default:
			cmp = cmpInt64(a.ActualCost, b.ActualCost)
		}
		if cmp == 0 {
			return a.Email < b.Email
		}
		if desc {
			return cmp > 0
		}
		return cmp < 0
	})
	return out
}

func cmpInt64(a, b int64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func profitUserJSON(u userProfitRow) map[string]any {
	var matchRate any
	denom := u.Matched + u.Unmatched - u.Unsupported
	if denom > 0 {
		matchRate = math.Round(float64(u.Matched)/float64(denom)*1e4) / 1e4
	}
	return map[string]any{
		"userId":                 u.UserID,
		"email":                  u.Email,
		"displayName":            u.DisplayName,
		"planId":                 u.PlanID,
		"planName":               u.PlanName,
		"planTier":               u.PlanTier,
		"planMonthlyPriceAmount": amtOf(u.PlanMonthlyRef),
		"overlapDays":            math.Round(u.SubOverlapDays*10) / 10,
		"paidPlanAmount":         amtOf(u.PaidPlanMicro),
		"estimatedPlanAmount":    amtOf(u.RefPlanMicro),
		"topupAmount":            amtOf(u.TopupPaidMicro),
		"effectiveRevenueAmount": amtOf(u.EffectiveRev),
		"revenueSource":          u.RevenueSource,
		"requests":               u.Requests,
		"listConsumedAmount":     amtOf(u.ListConsumed),
		"actualCostAmount":       amtOf(u.ActualCost),
		"upstreamCostAmount":     amtOf(u.UpstreamCost),
		"unmatchedEstAmount":     amtOf(u.UnmatchedEst),
		"matchRate":              matchRate,
		"netProfitAmount":        amtOf(u.NetProfit),
		"costRatio":              u.CostRatio,
		"profitMargin":           u.ProfitMargin,
		"isLoss":                 u.IsLoss,
		"lossAmount":             amtOf(u.LossMicro),
	}
}

// revenueProfitability：GET /platform/revenue/profitability?from=&to=&planId=&q=&sort=loss|profit|cost|revenue|costRatio|consumed&order=desc|asc&onlyLoss=1&page=1&pageSize=50
func (s *Server) revenueProfitability(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	res, err := s.computeProfitability(r.Context(), rg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "统计盈亏数据失败")
		return
	}
	qs := r.URL.Query()
	sortBy := qs.Get("sort")
	if sortBy == "" {
		sortBy = "loss"
	}
	order := strings.ToLower(qs.Get("order"))
	if order != "asc" && order != "desc" {
		order = "desc"
	}
	onlyLoss := qs.Get("onlyLoss") == "1" || qs.Get("onlyLoss") == "true"
	filtered := filterSortProfitUsers(res.Users, qs.Get("q"), qs.Get("planId"), onlyLoss, sortBy, order)

	page, _ := strconv.Atoi(qs.Get("page"))
	if page < 1 {
		page = 1
	}
	pageSize, _ := strconv.Atoi(qs.Get("pageSize"))
	if pageSize < 1 || pageSize > 200 {
		pageSize = 50
	}
	total := len(filtered)
	start := (page - 1) * pageSize
	if start > total {
		start = total
	}
	end := min(start+pageSize, total)
	userRows := make([]map[string]any, 0, end-start)
	for _, u := range filtered[start:end] {
		userRows = append(userRows, profitUserJSON(u))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"from":     res.From,
		"to":       res.To,
		"currency": res.Currency,
		"summary":  res.Summary,
		"plans":    res.Plans,
		"series":   res.Series,
		"users": map[string]any{
			"total":    total,
			"page":     page,
			"pageSize": pageSize,
			"data":     userRows,
		},
	})
}

// revenueProfitabilityCSV：GET /platform/revenue/profitability/export.csv
func (s *Server) revenueProfitabilityCSV(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	res, err := s.computeProfitability(r.Context(), rg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "导出盈亏数据失败")
		return
	}
	qs := r.URL.Query()
	sortBy := qs.Get("sort")
	if sortBy == "" {
		sortBy = "loss"
	}
	onlyLoss := qs.Get("onlyLoss") == "1" || qs.Get("onlyLoss") == "true"
	filtered := filterSortProfitUsers(res.Users, qs.Get("q"), qs.Get("planId"), onlyLoss, sortBy, qs.Get("order"))

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="profitability-%s_%s.csv"`, res.From, res.To))
	_, _ = w.Write([]byte{0xef, 0xbb, 0xbf})
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"邮箱", "昵称", "当前套餐", "套餐参考月价", "收入来源", "有效收入", "实付套餐", "加量包实付", "官方消耗额度", "实际模型成本", "净盈亏", "成本占比", "请求数", "是否亏损"})
	for _, u := range filtered {
		cr := ""
		if u.CostRatio != nil {
			cr = fmt.Sprintf("%.1f%%", *u.CostRatio*100)
		}
		lossTag := "健康"
		if u.IsLoss {
			lossTag = "亏损"
		}
		_ = cw.Write([]string{
			csvSafe(u.Email), csvSafe(u.DisplayName), csvSafe(u.PlanName),
			fmt.Sprintf("%.2f", amtOf(u.PlanMonthlyRef)),
			u.RevenueSource,
			fmt.Sprintf("%.4f", amtOf(u.EffectiveRev)),
			fmt.Sprintf("%.4f", amtOf(u.PaidPlanMicro)),
			fmt.Sprintf("%.4f", amtOf(u.TopupPaidMicro)),
			fmt.Sprintf("%.4f", amtOf(u.ListConsumed)),
			fmt.Sprintf("%.4f", amtOf(u.ActualCost)),
			fmt.Sprintf("%.4f", amtOf(u.NetProfit)),
			cr,
			strconv.FormatInt(u.Requests, 10),
			lossTag,
		})
	}
	cw.Flush()
}
