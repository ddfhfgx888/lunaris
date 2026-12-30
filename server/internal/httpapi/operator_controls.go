package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type opSupportSummary struct {
	Open         int            `json:"open"`
	WaitingHuman int            `json:"waitingHuman"`
	Overdue6h    int            `json:"overdue6h"`
	TopCategory  string         `json:"topCategory,omitempty"`
	Categories   map[string]int `json:"categories,omitempty"`
}

// buildControlChoices 生成全平台控制面候选：
// 隐形额度倍率（暗自缩水/扩展）、显式临时额度扩展、直接重置 5h/7d 窗口、套餐窗口限额调优、
// 三端富内容公告发布、模型临时特惠/限免/熔断、风控分/限速/防流失折扣、渠道故障降权、注册防刷、客服工单巡检。
func (s *Server) buildControlChoices(ctx context.Context, p operatorPolicy, b billingCfg, scan *opScanState, out *opReport) ([]opChoice, error) {
	var all []opChoice
	add := func(c opChoice) {
		all = append(all, c)
	}

	// 近期已执行或待审的目标去重（24h 内不重复推送同一目标）
	recentTargets := map[string]bool{}
	if rows, err := s.DB.Query(ctx, `SELECT target FROM operator_actions WHERE created > now() - interval '1 day'`); err == nil {
		for rows.Next() {
			var tgt string
			if rows.Scan(&tgt) == nil {
				recentTargets[tgt] = true
			}
		}
		rows.Close()
	}
	if rows, err := s.DB.Query(ctx, `SELECT target FROM operator_proposals WHERE status='pending'`); err == nil {
		for rows.Next() {
			var tgt string
			if rows.Scan(&tgt) == nil {
				recentTargets[tgt] = true
			}
		}
		rows.Close()
	}

	// --- 1. support_ops: 客服工单巡检与超时预警 ---
	var supSum *opSupportSummary
	if p.Grants["support_ops"] || p.Grants["announce"] {
		var openCnt, waitCnt, overCnt int
		_ = s.DB.QueryRow(ctx, `SELECT
			count(*) FILTER (WHERE status IN ('open','waiting_human')),
			count(*) FILTER (WHERE status = 'waiting_human'),
			count(*) FILTER (WHERE status IN ('open','waiting_human') AND created_at < now() - interval '6 hours')
			FROM support_tickets`).Scan(&openCnt, &waitCnt, &overCnt)
		cats := map[string]int{}
		topCat, topN := "", 0
		if rows, err := s.DB.Query(ctx, `SELECT category, count(*) FROM support_tickets WHERE status IN ('open','waiting_human') GROUP BY category`); err == nil {
			for rows.Next() {
				var cat string
				var n int
				if rows.Scan(&cat, &n) == nil {
					cats[cat] = n
					if n > topN {
						topCat, topN = cat, n
					}
				}
			}
			rows.Close()
		}
		supSum = &opSupportSummary{Open: openCnt, WaitingHuman: waitCnt, Overdue6h: overCnt, TopCategory: topCat, Categories: cats}
		if p.Grants["support_ops"] && out != nil {
			out.Support = supSum
		}
	}

	// 加载平台风控与隐形倍率配置
	var prot protection
	s.loadSetting(ctx, protectionKey, &prot)
	sc := prot.normalizedScoring()

	// --- 2. 用户级额度调控：quota_scale（暗自缩水/扩展）、quota_boost（显式临时加量）、quota_reset（直接重置窗口）、risk_ops（限速/挽留折扣）---
	if p.Grants["quota_scale"] || p.Grants["quota_boost"] || p.Grants["quota_reset"] || p.Grants["risk_ops"] {
		rows, err := s.DB.Query(ctx, `
			SELECT u.id::text, u.status, u.email_verified_at IS NOT NULL, u.totp_enabled, u.created_at,
			       COALESCE(u.boost_5h,0), COALESCE(u.boost_7d,0), u.boost_until, u.limits_reset_at,
			       COALESCE(pl.limit_5h_micro,0), COALESCE(pl.limit_7d_micro,0), COALESCE(pl.name,''),
			       sub.ends_at,
			       COALESCE((SELECT count(*) FROM audit_logs a WHERE a.actor_id=u.id AND a.action='risk.trigger' AND a.created_at>now()-interval '24 hours'),0),
			       COALESCE((SELECT count(*) FROM payment_orders o WHERE o.user_id=u.id AND o.status='paid'),0),
			       COALESCE((SELECT sum(cost_micro) FROM usage_records ur WHERE ur.user_id=u.id AND NOT ur.team_usage AND ur.created_at>GREATEST(now()-interval '5 hours', COALESCE(u.limits_reset_at, 'epoch'::timestamptz))),0),
			       COALESCE((SELECT count(*) FROM usage_records ur WHERE ur.user_id=u.id AND ur.status<>'done' AND ur.created_at>now()-interval '5 hours'),0)
			FROM users u
			LEFT JOIN LATERAL (
				SELECT s.plan_id, s.ends_at FROM subscriptions s
				WHERE s.user_id=u.id AND s.status='active' AND (s.ends_at IS NULL OR s.ends_at>now())
				ORDER BY s.created_at DESC LIMIT 1
			) sub ON true
			LEFT JOIN plans pl ON pl.id=sub.plan_id
			WHERE u.platform_role='' AND u.status='active'
			ORDER BY u.created_at DESC LIMIT 80`)
		if err == nil {
			now := time.Now()
			qScaleN, qBoostN, qResetN, riskOpsN := 0, 0, 0, 0
			for rows.Next() {
				var (
					uid, status, planName         string
					verified, totp                bool
					created                       time.Time
					boost5h, boost7d              int
					boostUntil, resetAt, planEnds *time.Time
					lim5h, lim7d, used5h          int64
					triggers24h, paidOrders, err5 int
				)
				if rows.Scan(&uid, &status, &verified, &totp, &created, &boost5h, &boost7d, &boostUntil, &resetAt, &lim5h, &lim7d, &planName, &planEnds, &triggers24h, &paidOrders, &used5h, &err5) != nil {
					continue
				}
				ageDays := max(0, int(now.Sub(created).Hours()/24))
				expSoon := planEnds != nil && planEnds.After(now) && planEnds.Before(now.Add(7*24*time.Hour))
				hasPaid := planName != ""
				curB := prot.currentBenefit(uid)
				comp := computeUserScores(userScoreInput{
					EmailVerified: verified, TotpEnabled: totp, Status: status,
					AgeDays: ageDays, Triggers24h: triggers24h, HasPaidPlan: hasPaid,
					ExpiringSoon: expSoon, PaidOrders: paidOrders,
				}, sc, curB, prot.Enabled)

				// 2a) quota_scale: 隐形额度倍率（暗自缩水 / 暗自扩展，用户侧完全不可见）
				if p.Grants["quota_scale"] && qScaleN < 8 {
					tgt := "qscale:" + uid
					if !recentTargets[tgt] {
						curScale := curB.QuotaScale
						if curScale == 0 {
							curScale = comp.EffectiveQuotaScale
						}
						if (comp.RiskScore >= 55 || triggers24h >= 2) && curScale > 70 {
							targetScale := 65
							if comp.RiskScore >= 75 {
								targetScale = 50
							}
							add(opChoice{
								Kind:   "quota_scale",
								Target: tgt,
								Before: float64(curScale),
								After:  float64(targetScale),
								Flags:  triggers24h,
								Label:  fmt.Sprintf("隐形额度暗自缩水（%d%% → %d%%，风控分 %d）", curScale, targetScale, comp.RiskScore),
								Meta: map[string]any{
									"userId": uid, "scale": targetScale, "prevScale": curScale,
									"direction": "shrink", "riskScore": comp.RiskScore, "trustScore": comp.TrustScore,
									"hours": p.Hours,
								},
							})
							qScaleN++
						} else if (comp.TrustScore >= 75 || (hasPaid && expSoon)) && triggers24h == 0 && curScale < 125 {
							targetScale := 130
							if comp.TrustScore >= 88 {
								targetScale = 145
							}
							add(opChoice{
								Kind:     "quota_scale",
								Target:   tgt,
								Before:   float64(curScale),
								After:    float64(targetScale),
								Verified: verified,
								Label:    fmt.Sprintf("隐形额度暗自扩展（%d%% → %d%%，信任分 %d）", curScale, targetScale, comp.TrustScore),
								Meta: map[string]any{
									"userId": uid, "scale": targetScale, "prevScale": curScale,
									"direction": "expand", "riskScore": comp.RiskScore, "trustScore": comp.TrustScore,
									"hours": p.Hours,
								},
							})
							qScaleN++
						}
					}
				}

				// 2b) quota_boost: 显式临时额度扩展包（boost_5h / boost_7d）
				if p.Grants["quota_boost"] && qBoostN < 6 {
					hasBoost := boostUntil != nil && boostUntil.After(now) && (boost5h > 0 || boost7d > 0)
					nearCap := lim5h > 0 && float64(used5h)/float64(lim5h) >= 0.70
					tgt := "qboost:" + uid
					if !hasBoost && !recentTargets[tgt] && triggers24h == 0 && verified && (nearCap || (hasPaid && expSoon)) {
						add(opChoice{
							Kind:     "quota_boost",
							Target:   tgt,
							Before:   0,
							After:    30,
							Verified: verified,
							Label:    fmt.Sprintf("临时额度扩展 +30%%（5h/7d，持续 %d 小时）", p.Hours),
							Meta: map[string]any{
								"userId": uid, "five": 30, "seven": 30, "hours": p.Hours,
								"reason": func() string {
									if nearCap {
										return "窗口用量接近上限"
									}
									return "高信任付费老客续期关怀"
								}(),
							},
						})
						qBoostN++
					}
				}

				// 2c) quota_reset: 直接重置 5h/7d 额度窗口（受上游报错影响或高信任付费用户触顶）
				if p.Grants["quota_reset"] && qResetN < 5 {
					recentlyReset := resetAt != nil && now.Sub(*resetAt) < 12*time.Hour
					hitCap := lim5h > 0 && float64(used5h)/float64(lim5h) >= 0.85
					tgt := "qreset:" + uid
					if !recentlyReset && !recentTargets[tgt] && triggers24h == 0 && verified && ((err5 >= 2 && used5h > 0) || (hasPaid && hitCap)) {
						reason := "付费用户额度触顶关怀重置"
						if err5 >= 2 {
							reason = fmt.Sprintf("近 5h 遭遇 %d 次上游异常，自动补偿重置窗口", err5)
						}
						add(opChoice{
							Kind:     "quota_reset",
							Target:   tgt,
							Verified: verified,
							Label:    "直接重置 5h/7d 窗口用量（" + reason + "）",
							Meta:     map[string]any{"userId": uid, "reason": reason, "err5h": err5},
						})
						qResetN++
					}
				}

				// 2d) risk_ops: 单用户隐形限速 / 风控分覆盖 / 防流失定向续费折扣
				if p.Grants["risk_ops"] && riskOpsN < 6 {
					tgt := "riskops:" + uid
					if !recentTargets[tgt] {
						if triggers24h >= 2 && curB.ChatRPM == 0 {
							add(opChoice{
								Kind:   "risk_ops",
								Target: tgt,
								Flags:  triggers24h,
								After:  6,
								Label:  fmt.Sprintf("风控隐形限速 6 RPM + 上调风控分（24h 触发 %d 次）", triggers24h),
								Meta: map[string]any{
									"userId": uid, "mode": "throttle", "chatRpm": 6, "riskOverride": max(75, comp.RiskScore),
									"hours": p.Hours,
								},
							})
							riskOpsN++
						} else if hasPaid && expSoon && triggers24h == 0 && curB.Discount == 0 {
							add(opChoice{
								Kind:     "risk_ops",
								Target:   tgt,
								Verified: verified,
								After:    float64(p.Discount),
								Label:    fmt.Sprintf("高忠诚临期付费用户防流失续费 %d%% 专属折扣（%d 小时）", p.Discount, p.Hours),
								Meta: map[string]any{
									"userId": uid, "mode": "retention_discount", "discount": p.Discount, "hours": p.Hours,
								},
							})
							riskOpsN++
						}
					}
				}
			}
			rows.Close()
		}
	}

	// --- 3. plan_quota: 套餐 5h / 7d 窗口限额安全微调 ---
	if p.Grants["plan_quota"] {
		if rows, err := s.DB.Query(ctx, `SELECT id::text, name, limit_5h_micro, limit_7d_micro FROM plans WHERE audience='personal' AND (limit_5h_micro>0 OR limit_7d_micro>0) ORDER BY tier ASC LIMIT 10`); err == nil {
			for rows.Next() {
				var pid, pname string
				var l5, l7 int64
				if rows.Scan(&pid, &pname, &l5, &l7) != nil {
					continue
				}
				tgt := "planquota:" + pid
				if recentTargets[tgt] {
					continue
				}
				// 仅在管理员指令明确涉及“套餐额度/窗口限额/缩水/扩容”时生成候选，避免无故扰动
				wantShrink := strings.Contains(p.Brief, "缩水") || strings.Contains(p.Brief, "收紧额度")
				wantExpand := strings.Contains(p.Brief, "扩容") || strings.Contains(p.Brief, "放宽额度")
				if !wantShrink && !wantExpand {
					continue
				}
				pct := min(p.Change, 20)
				delta := 100 + pct
				dir := "expand"
				if wantShrink && !wantExpand {
					delta = 100 - pct
					dir = "shrink"
				}
				new5 := scaleQuotaMicro(l5, delta)
				new7 := scaleQuotaMicro(l7, delta)
				if new5 != l5 || new7 != l7 {
					add(opChoice{
						Kind:      "plan_quota",
						Target:    tgt,
						Before:    amtOf(l5),
						After:     amtOf(new5),
						Output:    amtOf(l7),
						NewOutput: amtOf(new7),
						Label:     fmt.Sprintf("套餐「%s」5h/7d 限额调整（%d%%）", pname, delta),
						Meta: map[string]any{
							"planId": pid, "planName": pname, "direction": dir, "percent": delta,
							"limit5hMicro": new5, "limit7dMicro": new7,
							"prev5hMicro": l5, "prev7dMicro": l7,
						},
					})
				}
			}
			rows.Close()
		}
	}

	// --- 4. channel_ops: 渠道故障自动降权与恢复 ---
	if p.Grants["channel_ops"] && scan != nil && len(scan.Channels) >= 2 {
		healthyExists := false
		for _, ch := range scan.Channels {
			if ch.Reachable && ch.ErrorRate < 15 {
				healthyExists = true
				break
			}
		}
		if healthyExists {
			for _, ch := range scan.Channels {
				tgt := "chanops:" + ch.ID
				if recentTargets[tgt] {
					continue
				}
				if ch.Priority > 0 && (!ch.Reachable || (ch.ErrorRate >= 40 && (ch.OK24h+ch.Err24h) >= 5)) {
					add(opChoice{
						Kind:   "channel_ops",
						Target: tgt,
						Before: float64(ch.Priority),
						After:  -5,
						Label:  fmt.Sprintf("渠道「%s」异常率 %.1f%%，临时降权至备用（%d → -5）", ch.Name, ch.ErrorRate, ch.Priority),
						Meta: map[string]any{
							"channelId": ch.ID, "channelName": ch.Name,
							"fromPriority": ch.Priority, "toPriority": -5, "mode": "demote",
						},
					})
				} else if ch.Priority < 0 && ch.Reachable && ch.ErrorRate < 10 {
					add(opChoice{
						Kind:   "channel_ops",
						Target: tgt,
						Before: float64(ch.Priority),
						After:  10,
						Label:  fmt.Sprintf("渠道「%s」已恢复健康，恢复优先级（%d → 10）", ch.Name, ch.Priority),
						Meta: map[string]any{
							"channelId": ch.ID, "channelName": ch.Name,
							"fromPriority": ch.Priority, "toPriority": 10, "mode": "restore",
						},
					})
				}
			}
		}
	}

	// --- 5. reg_guard: 注册防刷与安全水位自保护 ---
	if p.Grants["reg_guard"] && !recentTargets["setting:reg_guard"] {
		var triggers24h, pending24h int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM audit_logs WHERE action='risk.trigger' AND created_at>now()-interval '24 hours'`).Scan(&triggers24h)
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users WHERE email_verified_at IS NULL AND created_at>now()-interval '24 hours'`).Scan(&pending24h)
		if (triggers24h >= 15 || pending24h >= 20) && (!prot.RequireVerified || !prot.RequireVerifiedChat) {
			add(opChoice{
				Kind:   "reg_guard",
				Target: "setting:reg_guard",
				Flags:  triggers24h,
				Label:  fmt.Sprintf("开启注册与对话邮箱验证防刷保护（24h 风险 %d / 未验证 %d）", triggers24h, pending24h),
				Meta:   map[string]any{"requireVerified": true, "requireVerifiedChat": true, "triggers24h": triggers24h, "unverified24h": pending24h},
			})
		}
	}

	// --- 6. model_promo: 模型限时特惠 / 限免 / 限时开放 ---
	if p.Grants["model_promo"] && !recentTargets["mpromo:featured"] {
		var activePromos int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM model_adjustments WHERE enabled AND (ends_at IS NULL OR ends_at > now()) AND name LIKE '[AI运营]%'`).Scan(&activePromos)
		if activePromos == 0 {
			cfg := s.pickerConfig(ctx)
			if len(cfg.Pinned) > 0 {
				pickSlug := cfg.Pinned[0]
				discRate := math.Round(float64(100-p.Discount)) / 100
				if discRate < 0.1 || discRate >= 1 {
					discRate = 0.85
				}
				add(opChoice{
					Kind:   "model_promo",
					Target: "mpromo:featured",
					Before: 100,
					After:  float64(100 - p.Discount),
					Label:  fmt.Sprintf("热门旗舰模型 %s 限时 %d%% 折扣活动（%d 小时，单人限 20 次）", pickSlug, 100-p.Discount, p.Hours),
					Meta: map[string]any{
						"name": fmt.Sprintf("[AI运营] %s 限时特惠", pickSlug),
						"slug": pickSlug, "discountRate": discRate, "accessMode": "keep",
						"hours": p.Hours, "maxUsesPerUser": 20, "maxTotalUses": 500,
					},
				})
			}
		}
	}

	// --- 7. announce: 三端富内容公告自动发布（渠道维护 / 客服高峰 / 新模型与特惠播报）---
	if p.Grants["announce"] {
		var activeAnn int
		_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM announcements WHERE enabled AND (ends_at IS NULL OR ends_at > now()) AND title LIKE '[系统播报]%'`).Scan(&activeAnn)
		if activeAnn == 0 {
			// 7a) 若存在明显异常渠道或大量超时工单，生成维护安抚公告候选
			degradedName := ""
			if scan != nil {
				for _, ch := range scan.Channels {
					if !ch.Reachable || (ch.ErrorRate >= 40 && (ch.OK24h+ch.Err24h) >= 5) {
						degradedName = ch.Name
						break
					}
				}
			}
			if (degradedName != "" || (supSum != nil && supSum.Overdue6h >= 5)) && !recentTargets["announce:maintenance"] {
				title := "[系统播报] 部分上游线路波动自动切换说明"
				summary := "平台已自动启用多渠道容灾切换，服务持续可用；如遇个别响应稍慢请稍后重试。"
				if supSum != nil && supSum.Overdue6h >= 5 {
					summary = "当前咨询量较高，AI 客服与人工团队正加速处理，感谢您的耐心等待。"
				}
				add(opChoice{
					Kind:   "announce",
					Target: "announce:maintenance",
					Label:  title,
					Meta: map[string]any{
						"title": title, "summary": summary, "kind": "maintenance", "displayMode": "banner",
						"hours": min(p.Hours, 24), "pinned": false,
					},
				})
			} else if !recentTargets["announce:update"] {
				cfg := s.pickerConfig(ctx)
				topModels := cfg.Pinned
				if len(topModels) > 4 {
					topModels = topModels[:4]
				}
				if len(topModels) > 0 {
					title := "[系统播报] 平台最新主力模型矩阵已就绪"
					summary := fmt.Sprintf("精选旗舰模型 %s 已完成多线路优化与容灾配置，欢迎立即体验。", strings.Join(topModels, " / "))
					add(opChoice{
						Kind:   "announce",
						Target: "announce:update",
						Label:  title,
						Meta: map[string]any{
							"title": title, "summary": summary, "kind": "update", "displayMode": "banner",
							"hours": p.Hours, "pinned": false, "models": topModels,
						},
					})
				}
			}
		}
	}

	return all, nil
}

// applyControlChoice 在事务内执行所有全控运营动作，并返回额外可撤销的资源 ID（如公告 ID / 模型特惠 ID）。
func (s *Server) applyControlChoice(ctx context.Context, tx pgx.Tx, p operatorPolicy, c opChoice, b billingCfg) (bool, map[string]any) {
	one := func(q string, args ...any) bool {
		tag, e := tx.Exec(ctx, q, args...)
		return e == nil && tag.RowsAffected() >= 1
	}
	loadProt := func() protection {
		var pr protection
		var raw []byte
		if tx.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1 FOR UPDATE`, protectionKey).Scan(&raw) == nil {
			_ = json.Unmarshal(raw, &pr)
		}
		if pr.Benefits == nil {
			pr.Benefits = map[string]benefit{}
		}
		return pr
	}
	saveProt := func(pr protection) bool {
		nb, _ := json.Marshal(pr)
		return one(`INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, protectionKey, nb)
	}

	switch c.Kind {
	case "quota_scale":
		uid, _ := c.Meta["userId"].(string)
		scale := metaInt(c.Meta, "scale", 100)
		hours := max(1, metaInt(c.Meta, "hours", p.Hours))
		if uid == "" || scale < 20 || scale > 300 {
			return false, nil
		}
		pr := loadProt()
		be := pr.Benefits[uid]
		prevScale := be.QuotaScale
		be.QuotaScale = scale
		be.Until = time.Now().Add(time.Duration(hours) * time.Hour).Unix()
		if be.Note == "" {
			be.Note = "AI运营隐形额度调控"
		}
		pr.Benefits[uid] = be
		if !saveProt(pr) {
			return false, nil
		}
		return true, map[string]any{"prevScale": prevScale}

	case "quota_boost":
		uid, _ := c.Meta["userId"].(string)
		five := clampInt(metaInt(c.Meta, "five", 30), 0, 500)
		seven := clampInt(metaInt(c.Meta, "seven", 30), 0, 500)
		hours := max(1, metaInt(c.Meta, "hours", p.Hours))
		if uid == "" || (five+seven) == 0 {
			return false, nil
		}
		until := time.Now().Add(time.Duration(hours) * time.Hour)
		return one(`UPDATE users SET boost_5h=$2, boost_7d=$3, boost_until=$4 WHERE id=$1 AND platform_role=''`, uid, five, seven, until), nil

	case "quota_reset":
		uid, _ := c.Meta["userId"].(string)
		if uid == "" {
			return false, nil
		}
		return one(`UPDATE users SET limits_reset_at=now() WHERE id=$1 AND platform_role=''`, uid), nil

	case "plan_quota":
		pid, _ := c.Meta["planId"].(string)
		l5 := int64(metaFloat(c.Meta, "limit5hMicro", 0))
		l7 := int64(metaFloat(c.Meta, "limit7dMicro", 0))
		if pid == "" || (l5 <= 0 && l7 <= 0) {
			return false, nil
		}
		return one(`UPDATE plans SET limit_5h_micro=$2, limit_7d_micro=$3 WHERE id=$1 AND audience='personal'`, pid, l5, l7), nil

	case "risk_ops":
		uid, _ := c.Meta["userId"].(string)
		mode, _ := c.Meta["mode"].(string)
		hours := max(1, metaInt(c.Meta, "hours", p.Hours))
		if uid == "" {
			return false, nil
		}
		pr := loadProt()
		be := pr.Benefits[uid]
		be.Until = time.Now().Add(time.Duration(hours) * time.Hour).Unix()
		switch mode {
		case "throttle":
			rpm := clampInt(metaInt(c.Meta, "chatRpm", 6), 1, 1000)
			rv := clampInt(metaInt(c.Meta, "riskOverride", 75), 0, 100)
			be.ChatRPM = rpm
			be.RiskOverride = &rv
			be.Note = "AI运营风控限速"
		case "retention_discount":
			disc := clampInt(metaInt(c.Meta, "discount", p.Discount), 1, 90)
			be.Discount = int64(disc)
			be.Note = "AI运营防流失续费优惠"
		default:
			return false, nil
		}
		pr.Benefits[uid] = be
		return saveProt(pr), nil

	case "channel_ops":
		cid, _ := c.Meta["channelId"].(string)
		toPrio := metaInt(c.Meta, "toPriority", -5)
		if cid == "" {
			return false, nil
		}
		if !one(`UPDATE channels SET priority=$2 WHERE id=$1`, cid, toPrio) {
			return false, nil
		}
		_, _ = tx.Exec(ctx, `UPDATE model_routes SET priority=$2 WHERE channel_id=$1`, cid, toPrio)
		return true, nil

	case "reg_guard":
		pr := loadProt()
		pr.RequireVerified = true
		pr.RequireVerifiedChat = true
		return saveProt(pr), nil

	case "model_promo":
		name, _ := c.Meta["name"].(string)
		slug, _ := c.Meta["slug"].(string)
		accessMode, _ := c.Meta["accessMode"].(string)
		if accessMode == "" {
			accessMode = "keep"
		}
		discRate := metaFloat(c.Meta, "discountRate", 0.85)
		hours := max(1, metaInt(c.Meta, "hours", p.Hours))
		maxUser := max(1, metaInt(c.Meta, "maxUsesPerUser", 20))
		maxTot := max(10, metaInt(c.Meta, "maxTotalUses", 500))
		if name == "" || slug == "" {
			return false, nil
		}
		endsAt := time.Now().Add(time.Duration(hours) * time.Hour)
		var adjID string
		if err := tx.QueryRow(ctx, `INSERT INTO model_adjustments (name, enabled, priority, model_slugs, access_mode, discount_rate, starts_at, ends_at, max_uses_per_user, max_total_uses)
			VALUES ($1, true, 10, ARRAY[$2]::text[], $3, $4, now(), $5, $6, $7) RETURNING id::text`,
			name, slug, accessMode, discRate, endsAt, maxUser, maxTot).Scan(&adjID); err != nil {
			return false, nil
		}
		return true, map[string]any{"adjustmentId": adjID}

	case "announce":
		title, _ := c.Meta["title"].(string)
		summary, _ := c.Meta["summary"].(string)
		kind, _ := c.Meta["kind"].(string)
		if !slices.Contains([]string{"promo", "notice", "update", "maintenance"}, kind) {
			kind = "notice"
		}
		displayMode, _ := c.Meta["displayMode"].(string)
		if !slices.Contains([]string{"banner", "modal", "both"}, displayMode) {
			displayMode = "banner"
		}
		hours := max(1, metaInt(c.Meta, "hours", p.Hours))
		pinned, _ := c.Meta["pinned"].(bool)
		if title == "" {
			return false, nil
		}
		blocks := []announcementBlock{{Type: "markdown", Text: summary}}
		if models := metaStrings(c.Meta, "models"); len(models) > 0 {
			mb := announcementBlock{Type: "models"}
			for _, sl := range models {
				mb.Items = append(mb.Items, struct {
					Label string `json:"label,omitempty"`
					Value string `json:"value,omitempty"`
					Slug  string `json:"slug,omitempty"`
					Badge string `json:"badge,omitempty"`
					Note  string `json:"note,omitempty"`
				}{Slug: sl, Badge: "推荐"})
			}
			blocks = append(blocks, mb)
		}
		blocksJSON, _ := json.Marshal(blocks)
		endsAt := time.Now().Add(time.Duration(hours) * time.Hour)
		var annID string
		if err := tx.QueryRow(ctx, `INSERT INTO announcements (title, summary, kind, display_mode, blocks, pinned, dismissible, enabled, starts_at, ends_at)
			VALUES ($1, $2, $3, $4, $5::jsonb, $6, true, true, now(), $7) RETURNING id::text`,
			title, summary, kind, displayMode, blocksJSON, pinned, endsAt).Scan(&annID); err != nil {
			return false, nil
		}
		return true, map[string]any{"announcementId": annID}
	}
	return false, nil
}

// undoControlAction 在管理员点击「提前结束 / 撤回」时，对可逆控制动作做干净回滚。
func (s *Server) undoControlAction(ctx context.Context, kind string, detail json.RawMessage) {
	var c opChoice
	if json.Unmarshal(detail, &c) != nil {
		return
	}
	switch kind {
	case "announce":
		if annID, _ := c.Meta["announcementId"].(string); annID != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE announcements SET enabled=false, ends_at=now() WHERE id=$1`, annID)
		}
	case "model_promo":
		if adjID, _ := c.Meta["adjustmentId"].(string); adjID != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE model_adjustments SET enabled=false, ends_at=now() WHERE id=$1`, adjID)
		}
	case "quota_boost":
		if uid, _ := c.Meta["userId"].(string); uid != "" {
			_, _ = s.DB.Exec(ctx, `UPDATE users SET boost_5h=0, boost_7d=0, boost_until=NULL WHERE id=$1`, uid)
		}
	case "quota_scale", "risk_ops":
		if uid, _ := c.Meta["userId"].(string); uid != "" {
			var pr protection
			if s.loadSetting(ctx, protectionKey, &pr) && pr.Benefits != nil {
				be := pr.Benefits[uid]
				if kind == "quota_scale" {
					be.QuotaScale = metaInt(c.Meta, "prevScale", 0)
				} else {
					be.ChatRPM = 0
					be.Discount = 0
					be.RiskOverride = nil
				}
				pr.Benefits[uid] = be
				_ = s.saveSetting(ctx, protectionKey, pr)
			}
		}
	case "channel_ops":
		if cid, _ := c.Meta["channelId"].(string); cid != "" {
			fromPrio := metaInt(c.Meta, "fromPriority", 10)
			_, _ = s.DB.Exec(ctx, `UPDATE channels SET priority=$2 WHERE id=$1`, cid, fromPrio)
			_, _ = s.DB.Exec(ctx, `UPDATE model_routes SET priority=$2 WHERE channel_id=$1`, cid, fromPrio)
		}
	}
}

// operatorProposals：POST /api/v1/platform/operator/proposals —— 人工确认审批队列（单条或批量批准生效 / 驳回）。
func (s *Server) operatorProposals(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Action string  `json:"action"` // approve | reject
		IDs    []int64 `json:"ids"`
		All    bool    `json:"all"`
	}
	if !decode(w, r, &in) {
		return
	}
	if in.Action != "approve" && in.Action != "reject" {
		writeErr(w, 400, "request.invalid", "action 只能是 approve 或 reject")
		return
	}
	if !in.All && len(in.IDs) == 0 {
		writeErr(w, 400, "request.invalid", "请选择至少一条待审提案")
		return
	}

	var rows pgx.Rows
	var err error
	if in.All {
		rows, err = s.DB.Query(ctx, `SELECT id, run_id, choice FROM operator_proposals WHERE status='pending' ORDER BY id ASC LIMIT 100`)
	} else {
		rows, err = s.DB.Query(ctx, `SELECT id, run_id, choice FROM operator_proposals WHERE status='pending' AND id = ANY($1) ORDER BY id ASC`, in.IDs)
	}
	if err != nil {
		writeErr(w, 500, "internal", "读取待审队列失败")
		return
	}
	type propRow struct {
		ID    int64
		RunID int64
		Raw   []byte
	}
	var list []propRow
	for rows.Next() {
		var x propRow
		if rows.Scan(&x.ID, &x.RunID, &x.Raw) == nil {
			list = append(list, x)
		}
	}
	rows.Close()

	var p operatorPolicy
	if !s.loadSetting(ctx, operatorKey, &p) {
		p = defaultOperatorPolicy()
	}
	bill := s.billingCfg(ctx)
	adminID := claimsOf(r).UserID

	approved, rejected, failed := 0, 0, 0
	for _, item := range list {
		if in.Action == "reject" {
			tag, e := s.DB.Exec(ctx, `UPDATE operator_proposals SET status='rejected', decided_at=now(), decided_by=$2::uuid WHERE id=$1 AND status='pending'`, item.ID, nullIfEmpty(adminID))
			if e == nil && tag.RowsAffected() == 1 {
				rejected++
			}
			continue
		}
		var c opChoice
		if json.Unmarshal(item.Raw, &c) != nil {
			_, _ = s.DB.Exec(ctx, `UPDATE operator_proposals SET status='failed', decided_at=now(), decided_by=$2::uuid WHERE id=$1 AND status='pending'`, item.ID, nullIfEmpty(adminID))
			failed++
			continue
		}
		if s.applyOperatorWithOverride(ctx, item.RunID, p, c, bill, true) {
			_, _ = s.DB.Exec(ctx, `UPDATE operator_proposals SET status='approved', decided_at=now(), decided_by=$2::uuid WHERE id=$1 AND status='pending'`, item.ID, nullIfEmpty(adminID))
			approved++
		} else {
			_, _ = s.DB.Exec(ctx, `UPDATE operator_proposals SET status='failed', decided_at=now(), decided_by=$2::uuid WHERE id=$1 AND status='pending'`, item.ID, nullIfEmpty(adminID))
			failed++
		}
	}

	s.audit(r, "operator.proposals."+in.Action, "operator", operatorKey, map[string]any{
		"approved": approved, "rejected": rejected, "failed": failed, "all": in.All, "ids": in.IDs,
	})
	writeJSON(w, 200, map[string]any{
		"approved": approved, "rejected": rejected, "failed": failed,
	})
}
