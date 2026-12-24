package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"
)

// ---------- GET /pricing：当前用户可用模型的价目表 ----------

// pricing 返回当前币种和用户（套餐 / 组织 / 路由）可用的模型价格；不返回渠道信息。视频总开关关闭时不含视频。
func (s *Server) pricing(w http.ResponseWriter, r *http.Request) {
	c := claimsOf(r)
	ctx := r.Context()
	gate := s.planGate(ctx, c.UserID, c.OrgID)
	rows, err := s.DB.Query(ctx,
		`SELECT `+modelCols+`, m.upstream_name FROM models m WHERE m.enabled AND `+modelAllowedSQL+` AND `+routeUsableSQL+` ORDER BY m.display_name, m.slug`,
		nullIfEmpty(s.planIDFor(ctx, c.UserID, c.OrgID)), nullIfEmpty(c.OrgID))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	models := scanUpModels(rows)
	videoOn := s.videoEnabled(ctx)
	includeLocked := r.URL.Query().Get("includeLocked") == "1" // 带上档位不够的模型（locked:true），与 /models 一致
	needPlans := map[string]any{}
	out := []map[string]any{}
	for _, um := range models {
		m, upstream := um.modelInfo, um.Upstream
		if !gate.modelListed(m.Slug) {
			continue
		}
		locked := !gate.tierOK(m.MinTier)
		if locked && !includeLocked {
			continue
		}
		item := map[string]any{"id": m.Slug, "displayName": m.DisplayName, "minTier": m.MinTier, "locked": locked}
		if locked {
			item["needTier"] = m.MinTier
			if _, ok := needPlans[m.MinTier]; !ok {
				needPlans[m.MinTier] = s.needPlanIn(ctx, gate, m.MinTier)
			}
			item["needPlan"] = needPlans[m.MinTier]
		}
		switch {
		case slices.Contains(m.Caps, "image_gen"):
			cfg := m.effectiveMedia(mediaKindImage, upstream)
			if cfg == nil || !gate.feature(kindFeature(mediaKindImage)) {
				continue
			}
			item["kind"], item["unitPrice"], item["unit"] = "image", cfg.UnitPrice, "张"
			item["imageTier"] = effImageTier(cfg, m.Slug, upstream)
		case slices.Contains(m.Caps, "video_gen"):
			cfg := m.effectiveMedia(mediaKindVideo, upstream)
			if !videoOn || cfg == nil || !gate.feature(kindFeature(mediaKindVideo)) {
				continue
			}
			item["kind"], item["unitPrice"], item["unit"] = "video", cfg.UnitPrice, "秒"
		case slices.Contains(m.Caps, "transcription"):
			if !gate.feature("transcribe") {
				continue
			}
			item["kind"], item["unitPrice"], item["unit"] = "transcribe", m.PerCall, "次"
		case slices.Contains(m.Caps, "tts"):
			if !gate.feature("speech") {
				continue
			}
			item["kind"], item["unitPrice"], item["unit"] = "speech", m.PerCall, "次"
		case slices.ContainsFunc(m.Caps, func(x string) bool { return slices.Contains(nonChatCapabilities, x) }):
			continue // 嵌入、重排、实时语音、审核：用户端不可用
		default:
			item["kind"], item["unit"] = "chat", "百万 tokens"
			item["priceInputPerM"], item["priceOutputPerM"] = m.Price.In, m.Price.Out
			item["priceCacheReadPerM"], item["priceCacheWritePerM"] = m.Price.cacheRead(), m.Price.cacheWrite()
		}
		out = append(out, item)
	}
	cfg := s.billingCfg(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"currency": cfg.Currency, "symbol": cfg.Symbol, "data": out})
}

// ---------- 平台统计 ----------

func queryDays(r *http.Request, def int) (int, bool) {
	v := r.URL.Query().Get("days")
	if v == "" {
		return def, true
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n >= 1 && n <= 365
}

// usageRanking：GET /platform/usage/ranking?days=30&by=user|model&limit=50 —— 金额排行。
func (s *Server) usageRanking(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	days, ok := queryDays(r, 30)
	if !ok {
		writeErr(w, http.StatusBadRequest, "request.invalid", "days 需在 1 到 365 之间")
		return
	}
	by := r.URL.Query().Get("by")
	if by == "" {
		by = "user"
	}
	if by != "user" && by != "model" && by != "line" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "by 只能是 user、model 或 line")
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "limit 需在 1 到 500 之间")
			return
		}
		limit = n
	}
	keyExpr, idExpr, join := "x.model_slug", "''::text", ""
	switch by {
	case "user":
		keyExpr, idExpr, join = "u.email", "x.user_id::text", "JOIN users u ON u.id=x.user_id"
	case "line": // 按线路（见 routing_lines.go）：自动 / 未指定线路的记为“自动”；已删除的线路显示“已删除的线路”
		keyExpr = "CASE WHEN x.route_group_id IS NULL THEN '自动' ELSE COALESCE(NULLIF(g.label,''), g.name, '已删除的线路') END"
		idExpr, join = "COALESCE(x.route_group_id::text,'auto')", "LEFT JOIN route_groups g ON g.id=x.route_group_id"
	}
	rows, err := s.DB.Query(ctx,
		`SELECT `+keyExpr+`, `+idExpr+`, count(*), COALESCE(sum(x.input_tokens),0), COALESCE(sum(x.output_tokens),0),
		        COALESCE(sum(x.cached_input_tokens),0), COALESCE(sum(x.cost_micro),0)
		 FROM usage_records x `+join+` WHERE x.created_at > now() - make_interval(days => $1)
		 GROUP BY 1, 2 ORDER BY 7 DESC, 3 DESC LIMIT $2`, days, limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	type rk struct {
		key, id                       string
		n, in, out, cached, costMicro int64
	}
	var list []rk
	for rows.Next() {
		var x rk
		if rows.Scan(&x.key, &x.id, &x.n, &x.in, &x.out, &x.cached, &x.costMicro) == nil {
			list = append(list, x)
		}
	}
	rows.Close()
	var total, totalReq int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(cost_micro),0), count(*) FROM usage_records WHERE created_at > now() - make_interval(days => $1)`, days).Scan(&total, &totalReq)
	data := make([]map[string]any, 0, len(list))
	for i, x := range list {
		hit, share := 0.0, 0.0
		if x.in > 0 {
			hit = float64(x.cached) / float64(x.in)
		}
		if total > 0 {
			share = float64(x.costMicro) / float64(total)
		}
		row := map[string]any{"rank": i + 1, "requests": x.n, "inputTokens": x.in, "outputTokens": x.out, "cachedInputTokens": x.cached,
			"cacheHitRate": hit, "costAmount": amtOf(x.costMicro), "share": share}
		switch by {
		case "user":
			row["userId"], row["email"] = x.id, x.key
		case "line":
			row["routeGroupId"], row["line"] = x.id, x.key
		default:
			row["model"] = x.key
		}
		data = append(data, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"by": by, "days": days, "currency": s.currencyOf(ctx), "totalAmount": amtOf(total), "totalRequests": totalReq, "data": data})
}

// billingOverview：GET /platform/billing/overview?days=30 —— 总金额、按天金额、按渠道金额、上游余额快照对比。
// 按渠道金额按模型当前的默认路由渠道归属（用量记录本身不记渠道）。
func (s *Server) billingOverview(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	days, ok := queryDays(r, 30)
	if !ok {
		writeErr(w, http.StatusBadRequest, "request.invalid", "days 需在 1 到 365 之间")
		return
	}
	var total, reqs int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(cost_micro),0), count(*) FROM usage_records WHERE created_at > now() - make_interval(days => $1)`, days).Scan(&total, &reqs)

	byDay := map[string][2]int64{}
	if rows, err := s.DB.Query(ctx,
		`SELECT to_char(created_at AT TIME ZONE 'UTC','YYYY-MM-DD'), COALESCE(sum(cost_micro),0), count(*) FROM usage_records
		 WHERE created_at >= date_trunc('day', now() AT TIME ZONE 'UTC') AT TIME ZONE 'UTC' - ($1::int - 1) * interval '1 day' GROUP BY 1`, days); err == nil {
		for rows.Next() {
			var d string
			var a, n int64
			if rows.Scan(&d, &a, &n) == nil {
				byDay[d] = [2]int64{a, n}
			}
		}
		rows.Close()
	}
	today := time.Now().UTC()
	daily := make([]map[string]any, 0, days)
	for i := days - 1; i >= 0; i-- {
		d := today.AddDate(0, 0, -i).Format("2006-01-02")
		daily = append(daily, map[string]any{"date": d, "amount": amtOf(byDay[d][0]), "requests": byDay[d][1]})
	}

	type chInfo struct {
		id, name, typ string
		cost, n       int64
		snap          json.RawMessage
	}
	chans := []*chInfo{}
	idx := map[string]*chInfo{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, name, upstream_type, upstream_balance FROM channels ORDER BY priority DESC, created_at`); err == nil {
		for rows.Next() {
			x := &chInfo{}
			var snap []byte
			if rows.Scan(&x.id, &x.name, &x.typ, &snap) == nil {
				x.snap = snap
				chans = append(chans, x)
				idx[x.id] = x
			}
		}
		rows.Close()
	}
	var unassigned, unassignedN int64
	if rows, err := s.DB.Query(ctx,
		`SELECT COALESCE(m.channel_id::text,''), COALESCE(sum(x.cost_micro),0), count(*) FROM usage_records x LEFT JOIN models m ON m.slug=x.model_slug
		 WHERE x.created_at > now() - make_interval(days => $1) GROUP BY 1`, days); err == nil {
		for rows.Next() {
			var ch string
			var a, n int64
			if rows.Scan(&ch, &a, &n) != nil {
				continue
			}
			if x := idx[ch]; x != nil {
				x.cost, x.n = a, n
			} else {
				unassigned, unassignedN = unassigned+a, unassignedN+n
			}
		}
		rows.Close()
	}
	byChannel := []map[string]any{}
	upstream := []map[string]any{}
	rec := s.reconcileByChannel(ctx, days) // 与上游对账：用上游日志里的实际花费，而不是公示价估算
	cur := s.currencyOf(ctx)
	for _, x := range chans {
		byChannel = append(byChannel, map[string]any{"channelId": x.id, "name": x.name, "amount": amtOf(x.cost), "requests": x.n})
		rc := rec[x.id]
		if len(x.snap) > 0 || rc != nil {
			var snap map[string]any
			if len(x.snap) > 0 {
				_ = json.Unmarshal(x.snap, &snap)
			}
			row := map[string]any{"channelId": x.id, "name": x.name, "upstreamType": x.typ, "snapshot": snap, "localCostAmount": amtOf(x.cost), "reconcile": nil}
			if rc != nil {
				row["reconcile"] = rc.json(cur)
			}
			upstream = append(upstream, row)
		}
	}
	if unassignedN > 0 {
		byChannel = append(byChannel, map[string]any{"channelId": nil, "name": "未归属渠道", "amount": amtOf(unassigned), "requests": unassignedN})
	}
	var owed int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(balance_micro),0) FROM credit_accounts`).Scan(&owed)
	writeJSON(w, http.StatusOK, map[string]any{"days": days, "currency": s.currencyOf(ctx), "totalAmount": amtOf(total), "totalRequests": reqs,
		"daily": daily, "byChannel": byChannel, "upstreamBalances": upstream, "costBasis": s.billingCfg(ctx).CostBasis, "userBalanceAmount": amtOf(owed)})
}
