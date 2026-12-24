package httpapi

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"

	"github.com/go-chi/chi/v5"
)

// 收益 · 用户 / 模型 / 渠道×模型 / 总览（平台管理员，口径同 revenue.go）：
//   GET /platform/revenue/users                    按用户汇总（搜索、排序、分页）
//   GET /platform/revenue/users/export.csv         同上，导出 CSV（不分页）
//   GET /platform/revenue/users/{id}/breakdown     某用户：渠道 × 上游模型 × 本平台模型明细、按天趋势、最近请求
//   GET /platform/revenue/models                   按模型：渠道分布
//   GET /platform/revenue/matrix                   渠道 × 模型矩阵
//   GET /platform/revenue/overview                 总览页：今日 / 7 天 / 30 天指标、趋势、Top、异常提示（30 秒缓存）
//
// 口径与 revenue.go 完全一致：消耗 = Σcost_micro；真实成本 = 已匹配的 upstream_cost_micro；未匹配单独给条数与估算成本；
// 收入 = 消耗 × 实收比例；利润 = 收入 − （真实成本 + 未匹配估算）；利润率 = 利润 ÷ 收入（收入为 0 时为 null）。
// tokens：inputTokens 为接口记录的总输入（含缓存读写），freshInputTokens = 总输入 − 缓存读 − 缓存写（按“输入”单价计的部分）。
// 渠道名与上游模型名只在这些管理端接口里出现。

// 在 revCols 之后追加 5 项 tokens：总输入、未缓存输入、输出、缓存读、缓存写。
const revColsT = revCols + `, COALESCE(sum(x.input_tokens),0)::bigint, COALESCE(sum(GREATEST(x.input_tokens-x.cached_input_tokens-x.cache_write_tokens,0)),0)::bigint,
  COALESCE(sum(x.output_tokens),0)::bigint, COALESCE(sum(x.cached_input_tokens),0)::bigint, COALESCE(sum(x.cache_write_tokens),0)::bigint`

type revAggT struct {
	revAgg
	In, Fresh, Out, CacheRead, CacheWrite int64
}

func (a *revAggT) scanArgs() []any {
	return append(a.revAgg.scanArgs(), &a.In, &a.Fresh, &a.Out, &a.CacheRead, &a.CacheWrite)
}

func (a *revAggT) add(b revAggT) {
	a.Requests += b.Requests
	a.Consumed += b.Consumed
	a.Charged += b.Charged
	a.Matched += b.Matched
	a.Upstream += b.Upstream
	a.ConsumedMatched += b.ConsumedMatched
	a.Unmatched += b.Unmatched
	a.Estimate += b.Estimate
	a.Unsupported += b.Unsupported
	a.In += b.In
	a.Fresh += b.Fresh
	a.Out += b.Out
	a.CacheRead += b.CacheRead
	a.CacheWrite += b.CacheWrite
}

func (a revAggT) metrics(ratio float64) map[string]any {
	m := a.revAgg.metrics(ratio)
	m["inputTokens"], m["freshInputTokens"], m["outputTokens"], m["cacheReadTokens"], m["cacheWriteTokens"] = a.In, a.Fresh, a.Out, a.CacheRead, a.CacheWrite
	return m
}

type revRow struct {
	Keys []string
	A    revAggT
}

// revGroup：在 [From, To) 内按若干 key 表达式分组（key 一律转成 text）。where 里的占位符从 $3 起，args 对应。
func (s *Server) revGroup(ctx context.Context, rg revRange, keyExprs []string, join, where string, limit int, args ...any) ([]revRow, error) {
	n := len(keyExprs)
	pos := make([]string, n)
	for i := range pos {
		pos[i] = strconv.Itoa(i + 1)
	}
	q := `SELECT ` + strings.Join(keyExprs, ", ") + `, ` + revColsT + revFrom + join + ` WHERE x.created_at >= $1 AND x.created_at < $2 ` + where +
		` GROUP BY ` + strings.Join(pos, ", ") + ` ORDER BY ` + strconv.Itoa(n+2) + ` DESC, ` + strconv.Itoa(n+1) + ` DESC, ` + strings.Join(pos, ", ")
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := s.DB.Query(ctx, q, append([]any{rg.From, rg.To}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []revRow
	for rows.Next() {
		r := revRow{Keys: make([]string, n)}
		dst := make([]any, 0, n+13)
		for i := range r.Keys {
			dst = append(dst, &r.Keys[i])
		}
		if rows.Scan(append(dst, r.A.scanArgs()...)...) != nil {
			continue
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Server) revTotalT(ctx context.Context, rg revRange, join, where string, args ...any) (revAggT, error) {
	var a revAggT
	err := s.DB.QueryRow(ctx, `SELECT `+revColsT+revFrom+join+` WHERE x.created_at >= $1 AND x.created_at < $2 `+where, append([]any{rg.From, rg.To}, args...)...).Scan(a.scanArgs()...)
	return a, err
}

// revDailyAggs：按北京时间的天聚合。
func (s *Server) revDailyAggs(ctx context.Context, rg revRange, where string, args ...any) (map[string]revAggT, error) {
	rows, err := s.revGroup(ctx, rg, []string{`to_char((x.created_at + interval '8 hours') AT TIME ZONE 'UTC', 'YYYY-MM-DD')`}, "", where, 0, args...)
	if err != nil {
		return nil, err
	}
	got := map[string]revAggT{}
	for _, r := range rows {
		got[r.Keys[0]] = r.A
	}
	return got, nil
}

func eachDay(rg revRange, fn func(day string)) {
	for t := rg.From; t.Before(rg.To); t = t.AddDate(0, 0, 1) {
		fn(t.Format("2006-01-02"))
	}
}

func shareOf(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return math.Round(float64(part)/float64(total)*1e4) / 1e4
}

// ---------- 按用户 ----------

var userSortCols = map[string]string{
	"email": "email", "requests": "requests", "input": "fresh_tokens", "output": "out_tokens", "cacheRead": "cr_tokens", "cacheWrite": "cw_tokens",
	"consumed": "consumed", "cost": "cost", "revenue": "rev", "profit": "profit", "margin": "margin", "matchRate": "match_rate",
}

type userQuery struct {
	rg          revRange
	q           string
	sort, order string
	page, size  int
}

func parseUserQuery(r *http.Request, forExport bool) (userQuery, string) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		return userQuery{}, msg
	}
	v := r.URL.Query()
	u := userQuery{rg: rg, q: strings.TrimSpace(v.Get("q")), sort: v.Get("sort"), order: strings.ToLower(v.Get("order")), page: 1, size: 50}
	if u.sort == "" {
		u.sort = "consumed"
	}
	if _, ok := userSortCols[u.sort]; !ok {
		return u, "sort 只能是 email、requests、input、output、cacheRead、cacheWrite、consumed、cost、revenue、profit、margin 或 matchRate"
	}
	if u.order == "" {
		u.order = "desc"
		if u.sort == "email" {
			u.order = "asc"
		}
	}
	if u.order != "asc" && u.order != "desc" {
		return u, "order 只能是 asc 或 desc"
	}
	if len([]rune(u.q)) > 100 {
		return u, "搜索词过长"
	}
	if s := v.Get("page"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 100000 {
			return u, "page 需 ≥ 1"
		}
		u.page = n
	}
	if s := v.Get("pageSize"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > 200 {
			return u, "pageSize 需在 1 到 200 之间"
		}
		u.size = n
	}
	return u, ""
}

type userRow struct {
	ID, Email, Name string
	A               revAggT
	Total           int64
}

// usersQuery 按用户聚合并排序分页（size<=0 表示不分页，导出用，上限 20 万行）。
func (s *Server) usersQuery(ctx context.Context, u userQuery, ratio float64, size, offset int) ([]userRow, int64, error) {
	order := userSortCols[u.sort]
	dir := "DESC NULLS LAST"
	if u.order == "asc" {
		dir = "ASC NULLS LAST"
	}
	limit := ""
	if size > 0 {
		limit = fmt.Sprintf(" LIMIT %d OFFSET %d", size, offset)
	} else {
		limit = " LIMIT 200000"
	}
	q := `SELECT b.user_id, b.email, b.name, b.requests, b.consumed, b.charged, b.matched, b.upstream, b.consumed_matched, b.unmatched, b.estimate, b.unsupported,
	        b.in_tokens, b.fresh_tokens, b.out_tokens, b.cr_tokens, b.cw_tokens, count(*) OVER()
	      FROM (
	        SELECT a.*, round(a.consumed * $4::float8)::bigint AS rev, a.upstream + a.estimate AS cost,
	               round(a.consumed * $4::float8)::bigint - (a.upstream + a.estimate) AS profit,
	               CASE WHEN round(a.consumed * $4::float8) <> 0 THEN (round(a.consumed * $4::float8) - (a.upstream + a.estimate))::float8 / round(a.consumed * $4::float8) END AS margin,
	               CASE WHEN a.matched + a.unmatched - a.unsupported > 0 THEN a.matched::float8 / (a.matched + a.unmatched - a.unsupported) END AS match_rate
	        FROM (
	          SELECT x.user_id::text AS user_id, u.email AS email, COALESCE(u.display_name,'') AS name, ` + revColsT + revFrom + `JOIN users u ON u.id=x.user_id
	          WHERE x.created_at >= $1 AND x.created_at < $2 AND ($3 = '' OR strpos(lower(u.email), lower($3)) > 0 OR strpos(lower(COALESCE(u.display_name,'')), lower($3)) > 0)
	          GROUP BY x.user_id, u.email, u.display_name
	        ) AS a(user_id, email, name, requests, consumed, charged, matched, upstream, consumed_matched, unmatched, estimate, unsupported, in_tokens, fresh_tokens, out_tokens, cr_tokens, cw_tokens)
	      ) b ORDER BY b.` + order + ` ` + dir + `, b.email ASC` + limit
	rows, err := s.DB.Query(ctx, q, u.rg.From, u.rg.To, u.q, ratio)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []userRow
	var total int64
	for rows.Next() {
		var x userRow
		if rows.Scan(append([]any{&x.ID, &x.Email, &x.Name, &x.A.Requests, &x.A.Consumed, &x.A.Charged, &x.A.Matched, &x.A.Upstream, &x.A.ConsumedMatched,
			&x.A.Unmatched, &x.A.Estimate, &x.A.Unsupported, &x.A.In, &x.A.Fresh, &x.A.Out, &x.A.CacheRead, &x.A.CacheWrite}, &x.Total)...) != nil {
			continue
		}
		total = x.Total
		out = append(out, x)
	}
	return out, total, rows.Err()
}

// userPlans：这些用户当前生效的套餐名（没有订阅 = 默认套餐 / 无套餐）。
func (s *Server) userPlans(ctx context.Context, ids []string) map[string]string {
	out := map[string]string{}
	if len(ids) == 0 {
		return out
	}
	var def string
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE((SELECT name FROM plans WHERE is_default LIMIT 1), '无套餐')`).Scan(&def)
	for _, id := range ids {
		out[id] = def
	}
	rows, err := s.DB.Query(ctx, `SELECT DISTINCT ON (sb.user_id) sb.user_id::text, p.name FROM subscriptions sb JOIN plans p ON p.id=sb.plan_id
	  WHERE sb.user_id = ANY($1::uuid[]) AND sb.starts_at <= now() AND sb.ends_at > now() ORDER BY sb.user_id, p.tier DESC, sb.ends_at DESC`, ids)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if rows.Scan(&id, &name) == nil {
			out[id] = name
		}
	}
	return out
}

func (s *Server) revenueUsers(w http.ResponseWriter, r *http.Request) {
	uq, msg := parseUserQuery(r, false)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, uq.rg.To)
	list, total, err := s.usersQuery(ctx, uq, ratio.Ratio, uq.size, (uq.page-1)*uq.size)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.ID
	}
	plans := s.userPlans(ctx, ids)
	sum, _ := s.revTotalT(ctx, uq.rg, "JOIN users u ON u.id=x.user_id", `AND ($3 = '' OR strpos(lower(u.email), lower($3)) > 0 OR strpos(lower(COALESCE(u.display_name,'')), lower($3)) > 0)`, uq.q)
	data := make([]map[string]any, 0, len(list))
	for i, x := range list {
		m := x.A.metrics(ratio.Ratio)
		m["userId"], m["email"], m["displayName"], m["plan"], m["rank"] = x.ID, x.Email, x.Name, plans[x.ID], (uq.page-1)*uq.size+i+1
		m["share"] = shareOf(x.A.Consumed, sum.Consumed)
		data = append(data, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": uq.rg.FromS, "to": uq.rg.ToS, "currency": s.currencyOf(ctx), "ratio": ratio.json(w),
		"page": uq.page, "pageSize": uq.size, "total": total, "sort": uq.sort, "order": uq.order, "q": uq.q, "totals": sum.metrics(ratio.Ratio), "data": data})
}

func csvSafe(s string) string {
	if s != "" && strings.ContainsAny(s[:1], "=+-@\t\r") {
		return "'" + s
	}
	return s
}

func amt6(micro int64) string { return strconv.FormatFloat(amtOf(micro), 'f', 6, 64) }

func (s *Server) revenueUsersCSV(w http.ResponseWriter, r *http.Request) {
	uq, msg := parseUserQuery(r, true)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, uq.rg.To)
	list, _, err := s.usersQuery(ctx, uq, ratio.Ratio, 0, 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	ids := make([]string, len(list))
	for i, x := range list {
		ids[i] = x.ID
	}
	plans := map[string]string{}
	for i := 0; i < len(ids); i += 5000 {
		end := min(i+5000, len(ids))
		for k, v := range s.userPlans(ctx, ids[i:end]) {
			plans[k] = v
		}
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="lunaris-users-%s_%s.csv"`, uq.rg.FromS, uq.rg.ToS))
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{"用户", "昵称", "套餐", "请求数", "输入tokens(未缓存)", "输出tokens", "缓存读tokens", "缓存写tokens", "消耗额度(官方价)", "已匹配成本", "未匹配条数", "未匹配估算成本", "总成本",
		"收入(按实收折算)", "利润", "利润率", "匹配率"})
	for _, x := range list {
		revenue := int64(math.Round(float64(x.A.Consumed) * ratio.Ratio))
		cost := x.A.Upstream + x.A.Estimate
		margin, mr := "", ""
		if revenue != 0 {
			margin = strconv.FormatFloat(float64(revenue-cost)/float64(revenue)*100, 'f', 2, 64) + "%"
		}
		if d := x.A.Matched + x.A.Unmatched - x.A.Unsupported; d > 0 {
			mr = strconv.FormatFloat(float64(x.A.Matched)/float64(d)*100, 'f', 2, 64) + "%"
		}
		_ = cw.Write([]string{csvSafe(x.Email), csvSafe(x.Name), csvSafe(plans[x.ID]), strconv.FormatInt(x.A.Requests, 10), strconv.FormatInt(x.A.Fresh, 10), strconv.FormatInt(x.A.Out, 10),
			strconv.FormatInt(x.A.CacheRead, 10), strconv.FormatInt(x.A.CacheWrite, 10), amt6(x.A.Consumed), amt6(x.A.Upstream), strconv.FormatInt(x.A.Unmatched, 10), amt6(x.A.Estimate), amt6(cost),
			amt6(revenue), amt6(revenue - cost), margin, mr})
	}
	cw.Flush()
}

// revenueUserBreakdown：GET /platform/revenue/users/{id}/breakdown?from=&to=&recent=20
func (s *Server) revenueUserBreakdown(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	id := chi.URLParam(r, "id")
	recent := 20
	if v := r.URL.Query().Get("recent"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 100 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "recent 需在 0 到 100 之间")
			return
		}
		recent = n
	}
	ctx := r.Context()
	var email, name, status string
	if !uuidRe.MatchString(id) || s.DB.QueryRow(ctx, `SELECT email, COALESCE(display_name,''), status FROM users WHERE id=$1::uuid`, id).Scan(&email, &name, &status) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	ratio := s.revenueRatio(ctx, rg.To)
	where := `AND x.user_id=$3::uuid`
	total, err := s.revTotalT(ctx, rg, "", where, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	rows, err := s.revGroup(ctx, rg, []string{
		"COALESCE(x.channel_id::text,'')", "CASE WHEN x.channel_id IS NULL THEN '未记录渠道' ELSE COALESCE(ch.name, '已删除的渠道') END", "x.upstream_model", "x.model_slug",
	}, "LEFT JOIN channels ch ON ch.id=x.channel_id", where, 0, id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	items := make([]map[string]any, 0, len(rows))
	for _, x := range rows {
		m := x.A.metrics(ratio.Ratio)
		m["channelId"], m["channelName"], m["upstreamModel"], m["model"] = x.Keys[0], x.Keys[1], x.Keys[2], x.Keys[3]
		m["share"] = shareOf(x.A.Consumed, total.Consumed)
		items = append(items, m)
	}
	daily, _ := s.revDailyAggs(ctx, rg, where, id)
	series := []map[string]any{}
	eachDay(rg, func(d string) {
		m := daily[d].metrics(ratio.Ratio)
		m["period"] = d
		series = append(series, m)
	})
	recents := []map[string]any{}
	if recent > 0 {
		rr, err := s.DB.Query(ctx, `SELECT x.id, x.created_at, x.model_slug, COALESCE(ch.name, CASE WHEN x.channel_id IS NULL THEN '' ELSE '已删除的渠道' END), x.upstream_model, x.input_tokens, x.output_tokens,
		    x.cached_input_tokens, x.cache_write_tokens, x.cost_micro, x.upstream_cost_micro, x.status, COALESCE(x.source,'')
		  FROM usage_records x LEFT JOIN channels ch ON ch.id=x.channel_id
		  WHERE x.user_id=$1::uuid AND x.created_at >= $2 AND x.created_at < $3 ORDER BY x.created_at DESC, x.id DESC LIMIT $4`, id, rg.From, rg.To, recent)
		if err == nil {
			for rr.Next() {
				var rid int64
				var at time.Time
				var model, chName, up, st, src string
				var in, out, cr, cw int
				var cost int64
				var upc *int64
				if rr.Scan(&rid, &at, &model, &chName, &up, &in, &out, &cr, &cw, &cost, &upc, &st, &src) != nil {
					continue
				}
				row := map[string]any{"id": rid, "createdAt": at, "model": model, "channelName": chName, "upstreamModel": up, "inputTokens": in, "outputTokens": out,
					"cacheReadTokens": cr, "cacheWriteTokens": cw, "costAmount": amtOf(cost), "upstreamCostAmount": nil, "status": st, "source": src}
				if upc != nil {
					row["upstreamCostAmount"] = amtOf(*upc)
				}
				recents = append(recents, row)
			}
			rr.Close()
		}
	}
	plan := s.userPlans(ctx, []string{id})[id]
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "currency": s.currencyOf(ctx), "ratio": ratio.json(w),
		"user":  map[string]any{"id": id, "email": email, "displayName": name, "status": status, "plan": plan},
		"total": total.metrics(ratio.Ratio), "items": items, "series": series, "recent": recents})
}

// ---------- 按模型、渠道 × 模型 ----------

// revenueModels：GET /platform/revenue/models?from=&to=&q=&limit=200 —— 每个本平台模型的合计 + 各渠道（上游模型名）分布，按消耗降序。
func (s *Server) revenueModels(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	limit := 200
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "limit 需在 1 到 500 之间")
			return
		}
		limit = n
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, rg.To)
	where := `AND ($3 = '' OR strpos(lower(x.model_slug), lower($3)) > 0)`
	total, err := s.revTotalT(ctx, rg, "", where, q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	models, err := s.revGroup(ctx, rg, []string{"x.model_slug"}, "", where, limit, q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	// 渠道分布：对出现在前 limit 个模型里的记录，按 模型 × 渠道 × 上游模型名 再聚合一次
	cells, err := s.revGroup(ctx, rg, []string{"x.model_slug", "COALESCE(x.channel_id::text,'')", "CASE WHEN x.channel_id IS NULL THEN '未记录渠道' ELSE COALESCE(ch.name, '已删除的渠道') END", "x.upstream_model"},
		"LEFT JOIN channels ch ON ch.id=x.channel_id", where, 0, q)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	byModel := map[string][]revRow{}
	for _, c := range cells {
		byModel[c.Keys[0]] = append(byModel[c.Keys[0]], c)
	}
	data := make([]map[string]any, 0, len(models))
	for i, x := range models {
		m := x.A.metrics(ratio.Ratio)
		m["model"], m["rank"], m["share"] = x.Keys[0], i+1, shareOf(x.A.Consumed, total.Consumed)
		chs := []map[string]any{}
		for _, c := range byModel[x.Keys[0]] {
			cm := c.A.metrics(ratio.Ratio)
			cm["channelId"], cm["channelName"], cm["upstreamModel"] = c.Keys[1], c.Keys[2], c.Keys[3]
			cm["share"] = shareOf(c.A.Consumed, x.A.Consumed)
			chs = append(chs, cm)
		}
		m["channels"] = chs
		data = append(data, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "currency": s.currencyOf(ctx), "ratio": ratio.json(w), "total": total.metrics(ratio.Ratio), "data": data})
}

// revenueMatrix：GET /platform/revenue/matrix?from=&to=&limit=30 —— 渠道（行）× 本平台模型（列，取消耗最高的 limit 个）的单元格，其余模型并入 other。
func (s *Server) revenueMatrix(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	limit := 30
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 100 {
			writeErr(w, http.StatusBadRequest, "request.invalid", "limit 需在 1 到 100 之间")
			return
		}
		limit = n
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, rg.To)
	total, err := s.revTotalT(ctx, rg, "", "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	cells, err := s.revGroup(ctx, rg, []string{"COALESCE(x.channel_id::text,'')", "CASE WHEN x.channel_id IS NULL THEN '未记录渠道' ELSE COALESCE(ch.name, '已删除的渠道') END", "x.model_slug"},
		"LEFT JOIN channels ch ON ch.id=x.channel_id", "", 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	modelTot := map[string]int64{}
	chTot := map[string]*revAggT{}
	chName := map[string]string{}
	var chOrder []string
	for _, c := range cells {
		modelTot[c.Keys[2]] += c.A.Consumed
		if chTot[c.Keys[0]] == nil {
			chTot[c.Keys[0]] = &revAggT{}
			chName[c.Keys[0]] = c.Keys[1]
			chOrder = append(chOrder, c.Keys[0])
		}
		chTot[c.Keys[0]].add(c.A)
	}
	var models []string
	for m := range modelTot {
		models = append(models, m)
	}
	sortStrings(models, func(a, b string) bool {
		if modelTot[a] != modelTot[b] {
			return modelTot[a] > modelTot[b]
		}
		return a < b
	})
	top := map[string]bool{}
	for i, m := range models {
		if i < limit {
			top[m] = true
		}
	}
	if len(models) > limit {
		models = models[:limit]
	}
	sortStrings(chOrder, func(a, b string) bool {
		if chTot[a].Consumed != chTot[b].Consumed {
			return chTot[a].Consumed > chTot[b].Consumed
		}
		return chName[a] < chName[b]
	})
	other := map[string]*revAggT{}
	out := []map[string]any{}
	for _, c := range cells {
		if !top[c.Keys[2]] {
			if other[c.Keys[0]] == nil {
				other[c.Keys[0]] = &revAggT{}
			}
			other[c.Keys[0]].add(c.A)
			continue
		}
		m := c.A.metrics(ratio.Ratio)
		m["channelId"], m["model"] = c.Keys[0], c.Keys[2]
		out = append(out, m)
	}
	chans := []map[string]any{}
	for _, id := range chOrder {
		m := chTot[id].metrics(ratio.Ratio)
		m["channelId"], m["channelName"] = id, chName[id]
		if o := other[id]; o != nil {
			om := o.metrics(ratio.Ratio)
			m["otherModels"] = om
		}
		chans = append(chans, m)
	}
	mods := []map[string]any{}
	for _, m := range models {
		mods = append(mods, map[string]any{"model": m, "consumedAmount": amtOf(modelTot[m]), "share": shareOf(modelTot[m], total.Consumed)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "currency": s.currencyOf(ctx), "ratio": ratio.json(w), "total": total.metrics(ratio.Ratio),
		"channels": chans, "models": mods, "cells": out})
}

func sortStrings(a []string, less func(x, y string) bool) {
	for i := 1; i < len(a); i++ {
		for j := i; j > 0 && less(a[j], a[j-1]); j-- {
			a[j], a[j-1] = a[j-1], a[j]
		}
	}
}

// ---------- 总览 ----------

type ovCacheKey struct {
	s *Server
	k string
}
type ovCacheVal struct {
	at   time.Time
	body []byte
}

var ovCache sync.Map

const ovCacheTTL = 30 * time.Second

func overviewAlert(level, code, title, detail, link string) map[string]any {
	return map[string]any{"level": level, "code": code, "title": title, "detail": detail, "link": link}
}

// revenueOverview：GET /platform/revenue/overview?top=today|7d|30d&fresh=1
func (s *Server) revenueOverview(w http.ResponseWriter, r *http.Request) {
	topP := r.URL.Query().Get("top")
	if topP == "" {
		topP = "7d"
	}
	if topP != "today" && topP != "7d" && topP != "30d" {
		writeErr(w, http.StatusBadRequest, "request.invalid", "top 只能是 today、7d 或 30d")
		return
	}
	now := time.Now().In(cnZone)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, cnZone)
	key := ovCacheKey{s, topP + "|" + today.Format("2006-01-02") + "|" + strconv.FormatBool(i18n.English(w))} // 缓存的是翻译后的正文
	fresh := r.URL.Query().Get("fresh") == "1"
	if v, ok := ovCache.Load(key); ok && !fresh {
		if c := v.(ovCacheVal); time.Since(c.at) < ovCacheTTL {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Cache", "hit")
			_, _ = w.Write(c.body)
			return
		}
	}
	ctx := r.Context()
	mk := func(back int) revRange {
		f := today.AddDate(0, 0, -back)
		return revRange{From: f, To: today.AddDate(0, 0, 1), FromS: f.Format("2006-01-02"), ToS: today.Format("2006-01-02")}
	}
	rgs := map[string]revRange{"today": mk(0), "7d": mk(6), "30d": mk(29)}
	ratio := s.revenueRatio(ctx, rgs["30d"].To)

	daily, err := s.revDailyAggs(ctx, rgs["30d"], "")
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	sums := map[string]*revAggT{"today": {}, "7d": {}, "30d": {}}
	series := []map[string]any{}
	eachDay(rgs["30d"], func(d string) {
		a := daily[d]
		sums["30d"].add(a)
		if d >= rgs["7d"].FromS {
			sums["7d"].add(a)
		}
		if d >= rgs["today"].FromS {
			sums["today"].add(a)
		}
		cost := a.Upstream + a.Estimate
		rev := int64(math.Round(float64(a.Consumed) * ratio.Ratio))
		series = append(series, map[string]any{"date": d, "requests": a.Requests, "consumedAmount": amtOf(a.Consumed), "totalCostAmount": amtOf(cost), "revenueAmount": amtOf(rev), "profitAmount": amtOf(rev - cost)})
	})
	var au7, au30, au1 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(DISTINCT user_id) FILTER (WHERE created_at >= $1), count(DISTINCT user_id) FILTER (WHERE created_at >= $2), count(DISTINCT user_id) FROM usage_records WHERE created_at >= $3 AND created_at < $4`,
		rgs["today"].From, rgs["7d"].From, rgs["30d"].From, rgs["30d"].To).Scan(&au1, &au7, &au30)
	var activeAll = map[string]int64{"today": au1, "7d": au7, "30d": au30}
	periods := map[string]any{}
	for _, k := range []string{"today", "7d", "30d"} {
		m := sums[k].metrics(ratio.Ratio)
		m["from"], m["to"], m["activeUsers"] = rgs[k].FromS, rgs[k].ToS, activeAll[k]
		periods[k] = m
	}

	// Top 排行（用户 / 模型 / 渠道）
	trg := rgs[topP]
	tot := sums[topP]
	topOf := func(keys []string, join string, fields func(m map[string]any, k []string)) []map[string]any {
		rows, err := s.revGroup(ctx, trg, keys, join, "", 5)
		out := []map[string]any{}
		if err != nil {
			return out
		}
		for i, x := range rows {
			m := x.A.metrics(ratio.Ratio)
			fields(m, x.Keys)
			m["rank"], m["share"] = i+1, shareOf(x.A.Consumed, tot.Consumed)
			out = append(out, m)
		}
		return out
	}
	top := map[string]any{"period": topP, "from": trg.FromS, "to": trg.ToS,
		"users":  topOf([]string{"x.user_id::text", "u.email"}, "JOIN users u ON u.id=x.user_id", func(m map[string]any, k []string) { m["userId"], m["email"] = k[0], k[1] }),
		"models": topOf([]string{"x.model_slug"}, "", func(m map[string]any, k []string) { m["model"] = k[0] }),
		"channels": topOf([]string{"COALESCE(x.channel_id::text,'')", "CASE WHEN x.channel_id IS NULL THEN '未记录渠道' ELSE COALESCE(ch.name, '已删除的渠道') END"}, "LEFT JOIN channels ch ON ch.id=x.channel_id",
			func(m map[string]any, k []string) { m["channelId"], m["channelName"] = k[0], k[1] })}

	// 异常提示
	alerts := []map[string]any{}
	d7 := sums["7d"]
	// 真实耗费覆盖率：分母只算所在渠道支持读取实际花费的记录；不支持的单独提示。按原因列出前几项，点开看明细（cost-coverage）。
	if cov, err := s.costCoverageSummary(ctx, rgs["7d"]); err == nil {
		reasonText := func(group string) string {
			var parts []string
			for _, k := range cov.topReasons(3, group) {
				parts = append(parts, fmt.Sprintf("%s × %d", i18n.For(w, missLabel(k).Label), cov.Reasons[k]))
			}
			return strings.Join(parts, " / ")
		}
		if cov.Supported >= 10 && cov.Unmatched > 0 {
			rate := float64(cov.Matched) / float64(cov.Supported)
			if rate < 0.8 {
				lv := "warn"
				if rate < 0.5 {
					lv = "danger"
				}
				a := overviewAlert(lv, "unmatched_high", "部分上游真实耗费没有获取到",
					fmt.Sprintf("近 7 天覆盖率 %.1f%%：支持读取实际花费的 %d 条记录中 %d 条暂未拿到（%s），成本按估算，利润仅供参考。点开查看渠道 / 模型明细与建议。",
						rate*100, cov.Supported, cov.Unmatched, reasonText("supported")), "revenue")
				a["action"], a["reasons"] = "cost-coverage", cov.topReasons(5, "supported")
				alerts = append(alerts, a)
			}
		}
		if cov.Unsupported >= 10 {
			a := overviewAlert("info", "cost_unsupported", "部分记录的渠道不支持读取实际花费",
				fmt.Sprintf("近 7 天 %d 条记录无法读取上游实际花费（%s），不计入覆盖率，成本按估算。", cov.Unsupported, reasonText("excluded")), "revenue")
			a["action"], a["reasons"] = "cost-coverage", cov.topReasons(5, "excluded")
			alerts = append(alerts, a)
		}
	}
	if d7.Consumed > 0 && int64(math.Round(float64(d7.Consumed)*ratio.Ratio))-(d7.Upstream+d7.Estimate) < 0 {
		alerts = append(alerts, overviewAlert("warn", "profit_negative", "近 7 天利润为负", "按实收折算的收入低于真实成本（含估算）。可查看收益页的渠道 / 模型排行找出亏损来源。", "revenue"))
	}
	billing := !s.billingCfg(ctx).Disabled // 计费关闭：不提示积分码与定价
	if ratio.Default && billing {
		alerts = append(alerts, overviewAlert("info", "ratio_default", "尚无充值记录，收入按 1 折算", "没有已兑换的额外用量积分码，收入与利润按面值估算；在兑换码页给批次填写实收后才准确。", "codes"))
	}
	alerts = append(alerts, s.lowBalanceAlerts(ctx, rgs["7d"])...)
	var unpriced int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM models WHERE enabled AND NOT (capabilities && `+nonChatCapsSQL+`) AND price_input_per_m <= 0 AND price_output_per_m <= 0
	  AND COALESCE(price_cache_read_per_m,0) <= 0 AND COALESCE(price_cache_write_per_m,0) <= 0`).Scan(&unpriced)
	if unpriced > 0 && billing {
		alerts = append(alerts, overviewAlert("warn", "unpriced_models", "有已启用的模型还没定价", fmt.Sprintf("%d 个已启用的聊天模型单价为 0，用户使用不会扣费。", unpriced), "models"))
	}
	var req24, fail24 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status<>'done') FROM usage_records WHERE created_at > now() - interval '24 hours'`).Scan(&req24, &fail24)
	if req24 >= 20 && float64(fail24)/float64(req24) >= 0.1 {
		lv := "warn"
		if float64(fail24)/float64(req24) >= 0.3 {
			lv = "danger"
		}
		alerts = append(alerts, overviewAlert(lv, "failure_rate_high", "近 24 小时失败率偏高", fmt.Sprintf("%d / %d 次请求未成功完成（%.1f%%）。", fail24, req24, float64(fail24)/float64(req24)*100), "system"))
	}

	for _, a := range alerts {
		a["title"], a["detail"] = i18n.For(w, a["title"].(string)), i18n.For(w, a["detail"].(string))
	}

	var users, pending, new7 int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE status='pending'), count(*) FILTER (WHERE created_at >= $1) FROM users`, rgs["7d"].From).Scan(&users, &pending, &new7)

	body, _ := json.Marshal(map[string]any{"asOf": time.Now().UTC(), "currency": s.currencyOf(ctx), "ratio": ratio.json(w), "periods": periods, "series": series, "top": top, "alerts": alerts,
		"users": map[string]any{"total": users, "pending": pending, "new7d": new7}, "failures24h": map[string]any{"requests": req24, "failed": fail24}})
	ovCache.Store(key, ovCacheVal{at: time.Now(), body: body})
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Cache", "miss")
	_, _ = w.Write(body)
}

func money6(s *Server, ctx context.Context, micro int64) string {
	return fmt.Sprintf("%s %.2f", s.currencyOf(ctx), amtOf(micro))
}

// lowBalanceAlerts：渠道上游余额快照 ≤ 0，或按近 7 天日均成本只够用不到 3 天。
func (s *Server) lowBalanceAlerts(ctx context.Context, rg7 revRange) []map[string]any {
	out := []map[string]any{}
	spend := map[string]int64{}
	if rows, err := s.DB.Query(ctx, `SELECT channel_id::text, COALESCE(sum(COALESCE(upstream_cost_micro, cost_micro)),0)::bigint FROM usage_records
	  WHERE channel_id IS NOT NULL AND created_at >= $1 AND created_at < $2 GROUP BY 1`, rg7.From, rg7.To); err == nil {
		for rows.Next() {
			var id string
			var v int64
			if rows.Scan(&id, &v) == nil {
				spend[id] = v
			}
		}
		rows.Close()
	}
	cur := s.currencyOf(ctx)
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, upstream_balance FROM channels WHERE status='active' AND upstream_balance IS NOT NULL ORDER BY priority DESC, created_at`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() && len(out) < 5 {
		var id, name string
		var raw []byte
		if rows.Scan(&id, &name, &raw) != nil {
			continue
		}
		var snap struct {
			Balance   float64 `json:"balance"`
			Currency  string  `json:"currency"`
			FetchedAt string  `json:"fetchedAt"`
		}
		if json.Unmarshal(raw, &snap) != nil {
			continue
		}
		daily := amtOf(spend[id]) / 7
		switch {
		case snap.Balance <= 0:
			out = append(out, overviewAlert("danger", "channel_balance_low", fmt.Sprintf("渠道「%s」上游余额已用完", name), fmt.Sprintf("余额快照 %s %.2f（%s）。", cur, snap.Balance, snap.FetchedAt), "models"))
		case daily > 0 && snap.Balance/daily < 3:
			out = append(out, overviewAlert("warn", "channel_balance_low", fmt.Sprintf("渠道「%s」上游余额不足", name),
				fmt.Sprintf("余额快照 %s %.2f，按近 7 天日均消耗 %.2f 只够用约 %.1f 天。", cur, snap.Balance, daily, snap.Balance/daily), "models"))
		}
	}
	return out
}
