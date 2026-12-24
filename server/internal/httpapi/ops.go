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

	"github.com/go-chi/chi/v5"
)

// 客户运营（平台管理员，普通用户 403）：用户画像、邀请漏斗、留存、客户端 / 场景 / 模型 / 套餐拆分、任务质量、付费画像。
//   GET /platform/ops/overview          总览卡片 + 付费画像（ARPU / ARPPU / LTV / 毛利率 / 免费用户成本占比 / 套餐均值 / 成本最高的用户与模型）
//   GET /platform/ops/funnel            邀请 → 注册 → 首次使用 → 付费（按注册来源拆分，含转化率与中位耗时）
//   GET /platform/ops/retention         按注册日 / 周分组的次日、7 日、30 日留存
//   GET /platform/ops/breakdown         by=client|scene|model|plan，可选 split（二维，用于堆叠图），format=csv 导出
//   GET /platform/ops/quality           by=model|scene|client：完成 / 报错 / 取消 / 超限、成功率、时延 p50 / p95、工具调用成功率；format=csv
//   GET /platform/ops/users/{id}/profile 单个客户画像
//
// 口径（金额与第 61 / 64 节一致）：消耗 = Σcost_micro；成本 = 已匹配的真实成本 + 未匹配估算；收入 = 消耗 × 实收比例；利润 = 收入 − 成本。
// 用户范围：注册来源 source = all | organic（自然注册）| invited（凭邀请码）| personal（用户邀请）| admin（管理员邀请码），channel = 邀请码渠道标签；
// 漏斗、留存、总览里的“用户”不含平台管理员 / 运营账号。全部为聚合 SQL。
// 已使用 = 有过任意用量记录；已付费 = 兑换过额外用量积分码或套餐码，或有已支付的在线订单。

// opsCost：单条记录的成本（微单位）：已匹配用真实成本，未匹配（cost_micro>0）用估算，0 元记录为 0。需要 revFrom 的 cp 连接。
const opsCost = `COALESCE(x.upstream_cost_micro, CASE WHEN x.cost_micro > 0 THEN (` + revEstimate + `) ELSE 0 END)`

// 用户实付现金（微单位）：积分码实收（未填按面值）+ 套餐码填写的实收 + 在线订单实收（扣除退款）。{u} 为用户 id。
const sqlUserCash = `((SELECT COALESCE(sum(CASE WHEN rb.type='credits' THEN COALESCE(rb.paid_micro, rb.amount_micro) ELSE COALESCE(rb.paid_micro, 0) END),0)
  FROM redemptions rr JOIN redeem_codes rc ON rc.id=rr.code_id JOIN redeem_batches rb ON rb.id=rc.batch_id WHERE rr.user_id={u} AND rb.type IN ('credits','plan'))
  + (SELECT COALESCE(sum((COALESCE(po.paid_cents,0) - po.refund_cents) * 10000),0) FROM payment_orders po WHERE po.user_id={u} AND po.status IN ('paid','refunding','refunded','failed')))`

var clientLabels = map[string]string{"web": "网页端", "windows": "Windows 客户端", "android": "Android 客户端", "api": "开放 API", "agent": "编码代理", "unknown": "未知"}
var sceneLabels = map[string]string{"chat": "对话", "code": "Code 会话", "project_thread": "项目子线程", "research": "研究", "image": "图片 / 视频", "audio": "听写 / 朗读",
	"background": "后台任务", "title_summary": "标题 / 回顾", "api": "开放 API", "agent": "编码代理", "unknown": "未知"}

// 用户来源标签（u = users，ui = LEFT JOIN user_invites ON ui.id=u.invite_code_id）
const sqlSourceLabel = `CASE WHEN ui.id IS NULL THEN '自然注册' WHEN ui.kind='personal' THEN '用户邀请' WHEN ui.channel='' THEN '邀请码（未标注渠道）' ELSE ui.channel END`

type opsScope struct {
	Source, Channel string
}

func parseOpsScope(r *http.Request) (opsScope, string) {
	q := r.URL.Query()
	sc := opsScope{Source: q.Get("source"), Channel: strings.TrimSpace(q.Get("channel"))}
	if sc.Source == "" {
		sc.Source = "all"
	}
	switch sc.Source {
	case "all", "organic", "invited", "personal", "admin":
	default:
		return sc, "source 只能是 all、organic、invited、personal 或 admin"
	}
	return sc, ""
}

// where 返回用户范围条件（以 AND 开头），参数从 $n 起。
func (sc opsScope) where(n int) (string, []any) {
	w := ` AND u.platform_role = '' `
	switch sc.Source {
	case "organic":
		w += ` AND u.invite_code_id IS NULL `
	case "invited":
		w += ` AND u.invite_code_id IS NOT NULL `
	case "personal":
		w += ` AND ui.kind = 'personal' `
	case "admin":
		w += ` AND ui.kind = 'admin' `
	}
	if sc.Channel != "" {
		return w + fmt.Sprintf(` AND ui.channel = $%d `, n), []any{sc.Channel}
	}
	return w, nil
}

func median(v *float64) any {
	if v == nil {
		return nil
	}
	return math.Round(*v*100) / 100
}

func opsWriteCSV(w http.ResponseWriter, name string, header []string, rows [][]string) {
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	_, _ = w.Write([]byte("\xEF\xBB\xBF"))
	cw := csv.NewWriter(w)
	_ = cw.Write(header)
	for _, r := range rows {
		for i := range r {
			r[i] = csvSafe(r[i])
		}
		_ = cw.Write(r)
	}
	cw.Flush()
}

func f4(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case int64:
		return strconv.FormatInt(x, 10)
	case int:
		return strconv.Itoa(x)
	}
	return fmt.Sprint(v)
}

// ---------- 漏斗 ----------

func (s *Server) opsFunnel(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	sc, msg2 := parseOpsScope(r)
	if msg == "" {
		msg = msg2
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	cond, extra := sc.where(3)
	q := `SELECT src, count(*), count(fu), count(fp),
	    percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM fu - created_at) / 3600) FILTER (WHERE fu IS NOT NULL),
	    percentile_cont(0.5) WITHIN GROUP (ORDER BY extract(epoch FROM fp - created_at) / 86400) FILTER (WHERE fp IS NOT NULL),
	    count(*) FILTER (WHERE fu IS NOT NULL AND fu < created_at + interval '1 day')
	  FROM (SELECT u.created_at, ` + sqlSourceLabel + ` AS src, ` + sqlU(sqlFirstUse, "u.id") + ` AS fu, ` + sqlU(sqlFirstPaid, "u.id") + ` AS fp
	        FROM users u LEFT JOIN user_invites ui ON ui.id=u.invite_code_id WHERE u.created_at >= $1 AND u.created_at < $2 ` + cond + `) c
	  GROUP BY ROLLUP (src) ORDER BY src NULLS FIRST`
	rows, err := s.DB.Query(ctx, q, append([]any{rg.From, rg.To}, extra...)...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type fr struct {
		src                  *string
		reg, act, paid, act1 int64
		mh, md               *float64
	}
	var total fr
	var by []fr
	for rows.Next() {
		var x fr
		if rows.Scan(&x.src, &x.reg, &x.act, &x.paid, &x.mh, &x.md, &x.act1) != nil {
			continue
		}
		if x.src == nil {
			total = x
		} else {
			by = append(by, x)
		}
	}
	rows.Close()
	// 打开邀请链接次数（自然注册没有这一步）
	var visits int64
	if sc.Source != "organic" {
		vc := ` WHERE v.day >= $1::date AND v.day <= $2::date `
		args := []any{rg.FromS, rg.ToS}
		switch sc.Source {
		case "personal":
			vc += ` AND ui.kind='personal' `
		case "admin":
			vc += ` AND ui.kind='admin' `
		}
		if sc.Channel != "" {
			vc += ` AND ui.channel=$3 `
			args = append(args, sc.Channel)
		}
		_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(v.views),0)::bigint FROM invite_visits v JOIN user_invites ui ON ui.id=v.code_id`+vc, args...).Scan(&visits)
	}
	var invited int64
	icond, iextra := sc.where(3)
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM users u LEFT JOIN user_invites ui ON ui.id=u.invite_code_id WHERE u.created_at >= $1 AND u.created_at < $2 AND u.invite_code_id IS NOT NULL`+icond,
		append([]any{rg.From, rg.To}, iextra...)...).Scan(&invited)
	stages := []map[string]any{
		{"key": "visits", "label": "打开邀请链接", "count": visits, "rate": nil},
		{"key": "registered", "label": "注册", "count": total.reg, "rate": nil, "invitedCount": invited, "inviteRate": rateOf(invited, visits)},
		{"key": "activated", "label": "首次使用", "count": total.act, "rate": rateOf(total.act, total.reg), "medianHours": median(total.mh), "within24h": total.act1},
		{"key": "paid", "label": "付费", "count": total.paid, "rate": rateOf(total.paid, total.act), "overallRate": rateOf(total.paid, total.reg), "medianDays": median(total.md)},
	}
	bySrc := []map[string]any{}
	for _, x := range by {
		bySrc = append(bySrc, map[string]any{"source": *x.src, "registered": x.reg, "activated": x.act, "paid": x.paid, "activationRate": rateOf(x.act, x.reg),
			"paidRate": rateOf(x.paid, x.reg), "medianHoursToFirstUse": median(x.mh), "medianDaysToPay": median(x.md)})
	}
	sort.SliceStable(bySrc, func(i, j int) bool { return bySrc[i]["registered"].(int64) > bySrc[j]["registered"].(int64) })
	if r.URL.Query().Get("format") == "csv" {
		var out [][]string
		for _, b := range bySrc {
			out = append(out, []string{b["source"].(string), f4(b["registered"]), f4(b["activated"]), f4(b["paid"]), f4(b["activationRate"]), f4(b["paidRate"]),
				f4(b["medianHoursToFirstUse"]), f4(b["medianDaysToPay"])})
		}
		opsWriteCSV(w, "ops-funnel.csv", []string{"来源", "注册", "首次使用", "付费", "激活率", "付费率", "首次使用中位小时", "付费中位天数"}, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "source": sc.Source, "channel": sc.Channel, "stages": stages, "bySource": bySrc})
}

// ---------- 留存 ----------

func (s *Server) opsRetention(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	sc, msg2 := parseOpsScope(r)
	if msg == "" {
		msg = msg2
	}
	gran := r.URL.Query().Get("granularity")
	if gran == "" {
		gran = "day"
	}
	if msg == "" && gran != "day" && gran != "week" {
		msg = "granularity 只能是 day 或 week"
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	now := time.Now().In(cnZone)
	today := now.Format("2006-01-02")
	cond, extra := sc.where(4)
	q := `WITH c AS (SELECT u.id, (u.created_at AT TIME ZONE 'Asia/Shanghai')::date AS d0 FROM users u LEFT JOIN user_invites ui ON ui.id=u.invite_code_id
	                 WHERE u.created_at >= $1 AND u.created_at < $2 ` + cond + `),
	  a AS (SELECT DISTINCT x.user_id, (x.created_at AT TIME ZONE 'Asia/Shanghai')::date AS d FROM usage_records x JOIN c ON c.id=x.user_id
	        WHERE x.created_at >= $1 AND x.created_at < $2::timestamptz + interval '32 days')
	  SELECT to_char(date_trunc('` + gran + `', c.d0), 'YYYY-MM-DD') AS k, count(DISTINCT c.id),
	    count(DISTINCT a.user_id) FILTER (WHERE a.d = c.d0),
	    count(DISTINCT c.id) FILTER (WHERE c.d0 + 1 <= $3::date), count(DISTINCT a.user_id) FILTER (WHERE a.d = c.d0 + 1),
	    count(DISTINCT c.id) FILTER (WHERE c.d0 + 7 <= $3::date), count(DISTINCT a.user_id) FILTER (WHERE a.d = c.d0 + 7),
	    count(DISTINCT c.id) FILTER (WHERE c.d0 + 30 <= $3::date), count(DISTINCT a.user_id) FILTER (WHERE a.d = c.d0 + 30)
	  FROM c LEFT JOIN a ON a.user_id = c.id GROUP BY ROLLUP (to_char(date_trunc('` + gran + `', c.d0), 'YYYY-MM-DD')) ORDER BY 1 NULLS FIRST`
	rows, err := s.DB.Query(ctx, q, append([]any{rg.From, rg.To, today}, extra...)...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	defer rows.Close()
	cohorts := []map[string]any{}
	var total map[string]any
	for rows.Next() {
		var k *string
		var size, d0, e1, r1, e7, r7, e30, r30 int64
		if rows.Scan(&k, &size, &d0, &e1, &r1, &e7, &r7, &e30, &r30) != nil {
			continue
		}
		m := map[string]any{"users": size, "activeDay0": d0, "d1": rateOf(r1, e1), "d7": rateOf(r7, e7), "d30": rateOf(r30, e30),
			"d1Users": r1, "d7Users": r7, "d30Users": r30, "d1Eligible": e1, "d7Eligible": e7, "d30Eligible": e30}
		if k == nil {
			total = m
			continue
		}
		m["cohort"] = *k
		cohorts = append(cohorts, m)
	}
	if total == nil {
		total = map[string]any{"users": 0, "d1": nil, "d7": nil, "d30": nil}
	}
	if r.URL.Query().Get("format") == "csv" {
		var out [][]string
		for _, c := range cohorts {
			out = append(out, []string{c["cohort"].(string), f4(c["users"]), f4(c["activeDay0"]), f4(c["d1"]), f4(c["d7"]), f4(c["d30"])})
		}
		opsWriteCSV(w, "ops-retention.csv", []string{"注册批次", "注册人数", "当天使用", "次日留存", "7 日留存", "30 日留存"}, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "granularity": gran, "today": today, "cohorts": cohorts, "total": total,
		"note": "N 日留存 = 注册后第 N 个北京时间自然日有用量的人数 ÷ 已满 N 天的注册人数；未满 N 天的批次为 null"})
}

// ---------- 拆分 ----------

type opsDim struct {
	expr, join string
	label      func(string) string
}

var planJoin = `LEFT JOIN LATERAL (SELECT q.id, q.name FROM (
	  SELECT p.id, p.name, p.tier, sb.ends_at FROM subscriptions sb JOIN plans p ON p.id=sb.plan_id
	    WHERE NOT x.team_usage AND sb.user_id=x.user_id AND sb.starts_at <= x.created_at AND sb.ends_at > x.created_at
	  UNION ALL
	  SELECT p.id, p.name, p.tier, ob.ends_at FROM org_subscriptions ob JOIN plans p ON p.id=ob.plan_id
	    WHERE x.team_usage AND ob.org_id=x.org_id AND ob.starts_at <= x.created_at AND ob.ends_at > x.created_at
	) q ORDER BY q.tier DESC, q.ends_at DESC LIMIT 1) sp ON true
	LEFT JOIN plans dp ON dp.is_default AND NOT x.team_usage`

func opsDims(name string) (opsDim, bool) {
	ident := func(s string) string { return s }
	switch name {
	case "client":
		return opsDim{expr: "COALESCE(x.client,'unknown')", label: func(s string) string { return labelOr(clientLabels, s) }}, true
	case "scene":
		return opsDim{expr: "COALESCE(x.scene,'unknown')", label: func(s string) string { return labelOr(sceneLabels, s) }}, true
	case "model":
		return opsDim{expr: "x.model_slug", label: ident}, true
	case "plan":
		return opsDim{expr: "COALESCE(sp.name, dp.name, '无套餐')", join: planJoin, label: ident}, true
	}
	return opsDim{}, false
}

func labelOr(m map[string]string, k string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return k
}

type opsRow struct {
	Keys                 []string
	A                    revAggT
	Users                int64
	Done, Error, Stopped int64
}

// opsGroup：[From, To) 内按若干维度分组，返回金额 / tokens 指标、去重用户数与状态计数。where 占位符从 $3 起。
func (s *Server) opsGroup(ctx context.Context, rg revRange, dims []opsDim, where string, limit int, args ...any) ([]opsRow, error) {
	keys := make([]string, len(dims))
	pos := make([]string, len(dims))
	joins := map[string]bool{}
	join := ""
	for i, d := range dims {
		keys[i] = d.expr
		pos[i] = strconv.Itoa(i + 1)
		if d.join != "" && !joins[d.join] {
			joins[d.join] = true
			join += " " + d.join
		}
	}
	sel := strings.Join(keys, ", ") + ", "
	grp := ` GROUP BY ` + strings.Join(pos, ", ")
	if len(dims) == 0 {
		sel, grp = "", ""
	}
	q := `SELECT ` + sel + revColsT + `, count(DISTINCT x.user_id), count(*) FILTER (WHERE x.status='done'), count(*) FILTER (WHERE x.status='error'),
	  count(*) FILTER (WHERE x.status='stopped')` + revFrom + join + ` WHERE x.created_at >= $1 AND x.created_at < $2 ` + where + grp +
		` ORDER BY ` + strconv.Itoa(len(dims)+2) + ` DESC, ` + strconv.Itoa(len(dims)+1) + ` DESC`
	if limit > 0 {
		q += ` LIMIT ` + strconv.Itoa(limit)
	}
	rows, err := s.DB.Query(ctx, q, append([]any{rg.From, rg.To}, args...)...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []opsRow
	for rows.Next() {
		x := opsRow{Keys: make([]string, len(dims))}
		dst := []any{}
		for i := range x.Keys {
			dst = append(dst, &x.Keys[i])
		}
		dst = append(dst, x.A.scanArgs()...)
		dst = append(dst, &x.Users, &x.Done, &x.Error, &x.Stopped)
		if err := rows.Scan(dst...); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (x opsRow) metrics(ratio float64) map[string]any {
	m := x.A.metrics(ratio)
	m["users"] = x.Users
	m["done"], m["error"], m["stopped"] = x.Done, x.Error, x.Stopped
	m["successRate"] = rateOf(x.Done, x.Done+x.Error+x.Stopped)
	m["perUserConsumedAmount"] = nil
	if x.Users > 0 {
		m["perUserConsumedAmount"] = amtOf(x.A.Consumed / x.Users)
	}
	return m
}

func (s *Server) opsBreakdown(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	q := r.URL.Query()
	by, split := q.Get("by"), q.Get("split")
	if by == "" {
		by = "client"
	}
	d1, ok := opsDims(by)
	if msg == "" && !ok {
		msg = "by 只能是 client、scene、model 或 plan"
	}
	dims := []opsDim{d1}
	if split != "" {
		d2, ok2 := opsDims(split)
		if msg == "" && (!ok2 || split == by) {
			msg = "split 只能是 client、scene、model 或 plan，且不能与 by 相同"
		}
		dims = append(dims, d2)
	}
	limit := 50
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 500 {
			if msg == "" {
				msg = "limit 需在 1 到 500 之间"
			}
		}
		limit = n
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, rg.To)
	rows, err := s.opsGroup(ctx, rg, dims, "", limit)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	tot, err := s.opsGroup(ctx, rg, nil, "", 0)
	if err != nil || len(tot) == 0 {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	total := tot[0]
	data := []map[string]any{}
	for _, x := range rows {
		m := x.metrics(ratio.Ratio)
		m["key"], m["label"] = x.Keys[0], dims[0].label(x.Keys[0])
		if len(dims) > 1 {
			m["splitKey"], m["splitLabel"] = x.Keys[1], dims[1].label(x.Keys[1])
		}
		m["share"] = shareOf(x.A.Consumed, total.A.Consumed)
		m["tokenShare"] = shareOf(x.A.In+x.A.Out, total.A.In+total.A.Out)
		data = append(data, m)
	}
	if q.Get("format") == "csv" {
		head := []string{"维度"}
		if len(dims) > 1 {
			head = append(head, "拆分")
		}
		head = append(head, "用户数", "请求数", "成功率", "输入 tokens", "输出 tokens", "缓存读 tokens", "消耗额度", "总成本", "收入", "利润", "利润率", "消耗占比")
		var out [][]string
		for _, m := range data {
			row := []string{m["label"].(string)}
			if len(dims) > 1 {
				row = append(row, m["splitLabel"].(string))
			}
			row = append(row, f4(m["users"]), f4(m["requests"]), f4(m["successRate"]), f4(m["inputTokens"]), f4(m["outputTokens"]), f4(m["cacheReadTokens"]),
				f4(m["consumedAmount"]), f4(m["totalCostAmount"]), f4(m["revenueAmount"]), f4(m["profitAmount"]), f4(m["profitMargin"]), f4(m["share"]))
			out = append(out, row)
		}
		opsWriteCSV(w, "ops-breakdown-"+by+".csv", head, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "by": by, "split": split, "currency": s.currencyOf(ctx), "ratio": ratio.json(w),
		"total": total.metrics(ratio.Ratio), "data": data})
}

// ---------- 任务质量 ----------

func (s *Server) opsQuality(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	q := r.URL.Query()
	by := q.Get("by")
	if by == "" {
		by = "model"
	}
	var key, rkey string
	var label func(string) string
	switch by {
	case "model":
		key, rkey, label = "x.model_slug", "j.model_slug", func(s string) string { return s }
	case "scene":
		key, rkey, label = "COALESCE(x.scene,'unknown')", "COALESCE(j.scene,'chat')", func(s string) string { return labelOr(sceneLabels, s) }
	case "client":
		key, rkey, label = "COALESCE(x.client,'unknown')", "COALESCE(j.client,'unknown')", func(s string) string { return labelOr(clientLabels, s) }
	default:
		if msg == "" {
			msg = "by 只能是 model、scene 或 client"
		}
	}
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	type qr struct {
		total, done, errs, stopped, limited, calls, toolErr int64
		p50, p95, avg                                       *float64
	}
	got := map[string]*qr{}
	rows, err := s.DB.Query(ctx, `SELECT `+key+`, count(*), count(*) FILTER (WHERE x.status='done'), count(*) FILTER (WHERE x.status='error'),
	    count(*) FILTER (WHERE x.status='stopped'),
	    percentile_cont(0.5) WITHIN GROUP (ORDER BY x.latency_ms) FILTER (WHERE x.status='done' AND x.latency_ms > 0),
	    percentile_cont(0.95) WITHIN GROUP (ORDER BY x.latency_ms) FILTER (WHERE x.status='done' AND x.latency_ms > 0),
	    avg(x.latency_ms) FILTER (WHERE x.status='done' AND x.latency_ms > 0),
	    COALESCE(sum(x.tool_calls),0)::bigint, COALESCE(sum(x.tool_errors),0)::bigint
	  FROM usage_records x WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY 1`, rg.From, rg.To)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	for rows.Next() {
		var k string
		x := &qr{}
		if rows.Scan(&k, &x.total, &x.done, &x.errs, &x.stopped, &x.p50, &x.p95, &x.avg, &x.calls, &x.toolErr) == nil {
			got[k] = x
		}
	}
	rows.Close()
	rj, err := s.DB.Query(ctx, `SELECT `+rkey+`, count(*) FROM ops_rejections j WHERE j.created_at >= $1 AND j.created_at < $2 GROUP BY 1`, rg.From, rg.To)
	if err == nil {
		for rj.Next() {
			var k string
			var n int64
			if rj.Scan(&k, &n) == nil {
				if got[k] == nil {
					got[k] = &qr{}
				}
				got[k].limited += n
			}
		}
		rj.Close()
	}
	toMap := func(k string, x *qr) map[string]any {
		attempts := x.done + x.errs + x.stopped + x.limited
		return map[string]any{"key": k, "label": label(k), "requests": x.total, "done": x.done, "error": x.errs, "stopped": x.stopped, "limited": x.limited,
			"successRate": rateOf(x.done, attempts), "errorRate": rateOf(x.errs, attempts), "stoppedRate": rateOf(x.stopped, attempts), "limitedRate": rateOf(x.limited, attempts),
			"latencyP50Ms": median(x.p50), "latencyP95Ms": median(x.p95), "latencyAvgMs": median(x.avg),
			"toolCalls": x.calls, "toolErrors": x.toolErr, "toolSuccessRate": rateOf(x.calls-x.toolErr, x.calls)}
	}
	data := []map[string]any{}
	var sum qr
	for k, x := range got {
		data = append(data, toMap(k, x))
		sum.total += x.total
		sum.done += x.done
		sum.errs += x.errs
		sum.stopped += x.stopped
		sum.limited += x.limited
		sum.calls += x.calls
		sum.toolErr += x.toolErr
	}
	sort.SliceStable(data, func(i, j int) bool {
		a, b := data[i]["requests"].(int64)+data[i]["limited"].(int64), data[j]["requests"].(int64)+data[j]["limited"].(int64)
		if a != b {
			return a > b
		}
		return data[i]["key"].(string) < data[j]["key"].(string)
	})
	// 全局时延分位
	_ = s.DB.QueryRow(ctx, `SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE status='done' AND latency_ms > 0),
	    percentile_cont(0.95) WITHIN GROUP (ORDER BY latency_ms) FILTER (WHERE status='done' AND latency_ms > 0),
	    avg(latency_ms) FILTER (WHERE status='done' AND latency_ms > 0) FROM usage_records WHERE created_at >= $1 AND created_at < $2`, rg.From, rg.To).Scan(&sum.p50, &sum.p95, &sum.avg)
	total := toMap("all", &sum)
	total["label"] = "全部"
	// Code 会话：每条回复视为一次任务（完成 / 失败 / 中断）
	var cd, ce, cs int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status='done'), count(*) FILTER (WHERE status='error'), count(*) FILTER (WHERE status='stopped')
	  FROM usage_records WHERE scene='code' AND created_at >= $1 AND created_at < $2`, rg.From, rg.To).Scan(&cd, &ce, &cs)
	// 项目子线程：区间内创建的子线程当前状态
	threads := map[string]int64{}
	if tr, err := s.DB.Query(ctx, `SELECT COALESCE(thread_status,'unknown'), count(*) FROM chats WHERE kind='thread' AND created_at >= $1 AND created_at < $2 GROUP BY 1`, rg.From, rg.To); err == nil {
		for tr.Next() {
			var k string
			var n int64
			if tr.Scan(&k, &n) == nil {
				threads[k] = n
			}
		}
		tr.Close()
	}
	if q.Get("format") == "csv" {
		var out [][]string
		for _, m := range append([]map[string]any{total}, data...) {
			out = append(out, []string{m["label"].(string), f4(m["requests"]), f4(m["done"]), f4(m["error"]), f4(m["stopped"]), f4(m["limited"]), f4(m["successRate"]),
				f4(m["latencyP50Ms"]), f4(m["latencyP95Ms"]), f4(m["toolCalls"]), f4(m["toolErrors"]), f4(m["toolSuccessRate"])})
		}
		opsWriteCSV(w, "ops-quality-"+by+".csv", []string{"维度", "请求", "完成", "报错", "取消", "超限", "成功率", "时延 p50 ms", "时延 p95 ms", "工具调用", "工具出错", "工具成功率"}, out)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "by": by, "data": data, "total": total,
		"code":    map[string]any{"done": cd, "failed": ce, "interrupted": cs, "completionRate": rateOf(cd, cd+ce+cs)},
		"threads": threads,
		"note":    "成功率 = 完成 ÷（完成 + 报错 + 取消 + 超限）；超限 = 因套餐限额 / 余额不足在开始生成前被拒绝的请求；时延只统计完成的请求；工具成功率只计模型发起的工具调用"})
}

// ---------- 总览与付费画像 ----------

func (s *Server) opsOverview(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	ratio := s.revenueRatio(ctx, rg.To)
	staff := ` AND u.platform_role = '' `
	var totalUsers, newUsers, newInvited, newActivated, paidUsersEver, payingInRange int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE u.created_at >= $1 AND u.created_at < $2),
	    count(*) FILTER (WHERE u.created_at >= $1 AND u.created_at < $2 AND u.invite_code_id IS NOT NULL),
	    count(*) FILTER (WHERE u.created_at >= $1 AND u.created_at < $2 AND `+sqlU(sqlUserUsed, "u.id")+`),
	    count(*) FILTER (WHERE `+sqlU(sqlUserPaid, "u.id")+`)
	  FROM users u WHERE true`+staff, rg.From, rg.To).Scan(&totalUsers, &newUsers, &newInvited, &newActivated, &paidUsersEver)
	_ = s.DB.QueryRow(ctx, `SELECT count(DISTINCT rr.user_id) FROM redemptions rr JOIN redeem_codes rc ON rc.id=rr.code_id JOIN redeem_batches rb ON rb.id=rc.batch_id
	  WHERE rb.type IN ('credits','plan') AND rr.redeemed_at >= $1 AND rr.redeemed_at < $2`, rg.From, rg.To).Scan(&payingInRange)
	// 区间内：按“是否付费过（截至现在）”拆分用量
	paidFlag := opsDim{expr: `CASE WHEN ` + sqlU(sqlUserPaid, "x.user_id") + ` THEN 'paid' ELSE 'free' END`, label: func(s string) string { return s }}
	split, err := s.opsGroup(ctx, rg, []opsDim{paidFlag}, "", 0)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	var paidA, freeA opsRow
	for _, x := range split {
		if x.Keys[0] == "paid" {
			paidA = x
		} else {
			freeA = x
		}
	}
	all := paidA
	all.A.add(freeA.A)
	all.Users = paidA.Users + freeA.Users
	cost := func(a revAggT) int64 { return a.Upstream + a.Estimate }
	rev := func(a revAggT) int64 { return int64(math.Round(float64(a.Consumed) * ratio.Ratio)) }
	per := func(v int64, n int64) any {
		if n <= 0 {
			return nil
		}
		return amtOf(v / n)
	}
	// LTV：全部（非员工）用户的累计实付 ÷ 用户数；付费用户 LTV ÷ 付费人数
	var cash int64
	_ = s.DB.QueryRow(ctx, `SELECT COALESCE(sum(`+sqlU(sqlUserCash, "u.id")+`),0)::bigint FROM users u WHERE true`+staff).Scan(&cash)
	var grossRate any
	if rv := rev(all.A); rv != 0 {
		grossRate = math.Round(float64(rv-cost(all.A))/float64(rv)*1e4) / 1e4
	}
	cards := map[string]any{
		"totalUsers": totalUsers, "newUsers": newUsers, "newInvitedUsers": newInvited, "inviteShare": rateOf(newInvited, newUsers),
		"newActivatedUsers": newActivated, "activationRate": rateOf(newActivated, newUsers),
		"activeUsers": all.Users, "paidUsersEver": paidUsersEver, "payingUsersInRange": payingInRange, "paidRate": rateOf(paidUsersEver, totalUsers),
		"consumedAmount": amtOf(all.A.Consumed), "totalCostAmount": amtOf(cost(all.A)), "revenueAmount": amtOf(rev(all.A)), "profitAmount": amtOf(rev(all.A) - cost(all.A)),
		"grossMarginRate": grossRate, "inputTokens": all.A.In, "outputTokens": all.A.Out,
		"arpuAmount": per(rev(all.A), all.Users), "arppuAmount": per(rev(paidA.A), paidA.Users),
		"ltvAmount": per(cash, totalUsers), "payingLtvAmount": per(cash, paidUsersEver), "cashAmount": amtOf(cash),
		"freeUsers": freeA.Users, "freeCostAmount": amtOf(cost(freeA.A)), "freeCostShare": rateOf(cost(freeA.A), cost(all.A)),
		"freeConsumedShare": rateOf(freeA.A.Consumed, all.A.Consumed),
	}
	// 套餐：区间内按记录发生时的套餐
	pd, _ := opsDims("plan")
	planRows, _ := s.opsGroup(ctx, rg, []opsDim{pd}, "", 50)
	plans := []map[string]any{}
	for _, x := range planRows {
		plans = append(plans, map[string]any{"plan": x.Keys[0], "users": x.Users, "requests": x.A.Requests, "consumedAmount": amtOf(x.A.Consumed),
			"costAmount": amtOf(cost(x.A)), "revenueAmount": amtOf(rev(x.A)), "avgConsumedAmount": per(x.A.Consumed, x.Users), "avgCostAmount": per(cost(x.A), x.Users),
			"avgTokens": func() any {
				if x.Users == 0 {
					return nil
				}
				return (x.A.In + x.A.Out) / x.Users
			}()})
	}
	// 成本最高的用户与模型
	topUsers := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT x.user_id::text, COALESCE(u.email,'已删除的用户'), count(*), COALESCE(sum(x.cost_micro),0)::bigint, COALESCE(sum(`+opsCost+`),0)::bigint,
	    `+sqlU(sqlUserPaid, "x.user_id")+`
	  `+revFrom+` LEFT JOIN users u ON u.id=x.user_id WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY x.user_id, u.email ORDER BY 5 DESC, 4 DESC LIMIT 10`, rg.From, rg.To); err == nil {
		for rows.Next() {
			var id, email string
			var n, cons, cst int64
			var paid bool
			if rows.Scan(&id, &email, &n, &cons, &cst, &paid) == nil {
				rv := int64(math.Round(float64(cons) * ratio.Ratio))
				topUsers = append(topUsers, map[string]any{"userId": id, "email": email, "requests": n, "consumedAmount": amtOf(cons), "costAmount": amtOf(cst),
					"revenueAmount": amtOf(rv), "profitAmount": amtOf(rv - cst), "paid": paid})
			}
		}
		rows.Close()
	}
	topModels := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT x.model_slug, count(*), count(DISTINCT x.user_id), COALESCE(sum(x.cost_micro),0)::bigint, COALESCE(sum(`+opsCost+`),0)::bigint
	  `+revFrom+` WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY 1 ORDER BY 5 DESC, 4 DESC LIMIT 10`, rg.From, rg.To); err == nil {
		for rows.Next() {
			var m string
			var n, u, cons, cst int64
			if rows.Scan(&m, &n, &u, &cons, &cst) == nil {
				rv := int64(math.Round(float64(cons) * ratio.Ratio))
				topModels = append(topModels, map[string]any{"model": m, "requests": n, "users": u, "consumedAmount": amtOf(cons), "costAmount": amtOf(cst),
					"revenueAmount": amtOf(rv), "profitAmount": amtOf(rv - cst)})
			}
		}
		rows.Close()
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "currency": s.currencyOf(ctx), "ratio": ratio.json(w), "cards": cards,
		"paid": paidA.metrics(ratio.Ratio), "free": freeA.metrics(ratio.Ratio), "plans": plans, "topCostUsers": topUsers, "topCostModels": topModels,
		"note": "付费 = 兑换过额外用量积分码或套餐码、或在线支付过订单（截至现在）；ARPU = 收入 ÷ 区间内活跃用户；ARPPU = 付费用户收入 ÷ 区间内活跃的付费用户；LTV = 累计实付 ÷ 用户数（不含管理员 / 运营账号）"})
}

// ---------- 单个客户画像 ----------

func (s *Server) opsUserProfile(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	uid := chi.URLParam(r, "id")
	var email, name, status, role string
	var created time.Time
	var inviter, inviterEmail, code, codeKind, channel, note *string
	if !uuidRe.MatchString(uid) || s.DB.QueryRow(ctx, `SELECT u.email, COALESCE(u.display_name,''), u.status, u.platform_role, u.created_at,
	    u.invited_by::text, iv.email, ui.code, ui.kind, ui.channel, ui.note
	  FROM users u LEFT JOIN users iv ON iv.id=u.invited_by LEFT JOIN user_invites ui ON ui.id=u.invite_code_id WHERE u.id=$1`, uid).
		Scan(&email, &name, &status, &role, &created, &inviter, &inviterEmail, &code, &codeKind, &channel, &note) != nil {
		writeErr(w, http.StatusNotFound, "user.not_found", "用户不存在")
		return
	}
	ratio := s.revenueRatio(ctx, rg.To)
	source := "自然注册"
	if codeKind != nil {
		switch {
		case *codeKind == "personal":
			source = "用户邀请"
		case channel != nil && *channel != "":
			source = *channel
		default:
			source = "邀请码（未标注渠道）"
		}
	}
	var firstUse, firstPaid, lastActive *time.Time
	var activeDays, invitees, inviteesPaid int64
	var cash int64
	_ = s.DB.QueryRow(ctx, `SELECT `+sqlU(sqlFirstUse, "$1::uuid")+`, `+sqlU(sqlFirstPaid, "$1::uuid")+`, (SELECT max(created_at) FROM usage_records WHERE user_id=$1),
	    (SELECT count(DISTINCT (created_at AT TIME ZONE 'Asia/Shanghai')::date) FROM usage_records WHERE user_id=$1),
	    (SELECT count(*) FROM users WHERE invited_by=$1), (SELECT count(*) FROM users iu WHERE iu.invited_by=$1 AND `+sqlU(sqlUserPaid, "iu.id")+`),
	    `+sqlU(sqlUserCash, "$1::uuid"), uid).Scan(&firstUse, &firstPaid, &lastActive, &activeDays, &invitees, &inviteesPaid, &cash)
	where := ` AND x.user_id=$3 `
	tot, err := s.opsGroup(ctx, rg, nil, where, 0, uid)
	if err != nil || len(tot) == 0 {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	dist := func(dim string) []map[string]any {
		d, _ := opsDims(dim)
		rows, _ := s.opsGroup(ctx, rg, []opsDim{d}, where, 30, uid)
		out := []map[string]any{}
		for _, x := range rows {
			m := x.metrics(ratio.Ratio)
			m["key"], m["label"], m["share"] = x.Keys[0], d.label(x.Keys[0]), shareOf(x.A.Consumed, tot[0].A.Consumed)
			out = append(out, m)
		}
		return out
	}
	payments := []map[string]any{}
	if rows, err := s.DB.Query(ctx, `SELECT rr.redeemed_at, rb.type, rb.name, rb.amount_micro, rb.paid_micro, COALESCE(p.name,'')
	  FROM redemptions rr JOIN redeem_codes rc ON rc.id=rr.code_id JOIN redeem_batches rb ON rb.id=rc.batch_id LEFT JOIN plans p ON p.id=rb.plan_id
	  WHERE rr.user_id=$1 ORDER BY rr.redeemed_at DESC LIMIT 50`, uid); err == nil {
		for rows.Next() {
			var at time.Time
			var typ, bname, plan string
			var face int64
			var paid *int64
			if rows.Scan(&at, &typ, &bname, &face, &paid, &plan) == nil {
				var pa any
				if paid != nil {
					pa = amtOf(*paid)
				} else if typ == "credits" {
					pa = amtOf(face)
				}
				payments = append(payments, map[string]any{"at": at, "type": typ, "batch": bname, "faceAmount": amtOf(face), "paidAmount": pa, "plan": plan})
			}
		}
		rows.Close()
	}
	// 在线支付订单（type = order:<商品类型>，paidAmount 已扣除退款）
	if rows, err := s.DB.Query(ctx, `SELECT paid_at, kind, item_snapshot->>'name', face_micro + bonus_micro, (COALESCE(paid_cents,0) - refund_cents) * 10000, COALESCE(item_snapshot->>'planName',''), COALESCE(item_snapshot->>'itemId','')
	  FROM payment_orders WHERE user_id=$1 AND status IN ('paid','refunding','refunded','failed') AND paid_at IS NOT NULL ORDER BY paid_at DESC LIMIT 50`, uid); err == nil {
		for rows.Next() {
			var at time.Time
			var kind, name, plan, itemID string
			var face, paid int64
			if rows.Scan(&at, &kind, &name, &face, &paid, &plan, &itemID) == nil {
				payments = append(payments, map[string]any{"at": at, "type": "order:" + kind, "batch": trOrderName(w, itemID, name), "faceAmount": amtOf(face), "paidAmount": amtOf(paid), "plan": plan})
			}
		}
		rows.Close()
		sort.SliceStable(payments, func(i, j int) bool { return payments[i]["at"].(time.Time).After(payments[j]["at"].(time.Time)) })
	}
	var rejected int64
	_ = s.DB.QueryRow(ctx, `SELECT count(*) FROM ops_rejections WHERE user_id=$1 AND created_at >= $2 AND created_at < $3`, uid, rg.From, rg.To).Scan(&rejected)
	t := tot[0]
	sum := t.metrics(ratio.Ratio)
	sum["limited"] = rejected
	sum["successRate"] = rateOf(t.Done, t.Done+t.Error+t.Stopped+rejected)
	plan := s.userPlans(ctx, []string{uid})[uid]
	str := func(p *string) any {
		if p == nil {
			return nil
		}
		return *p
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "currency": s.currencyOf(ctx), "ratio": ratio.json(w),
		"user": map[string]any{"id": uid, "email": email, "displayName": name, "status": status, "platformRole": role, "createdAt": created, "plan": plan},
		"source": map[string]any{"label": source, "inviteCode": str(code), "codeKind": str(codeKind), "channel": str(channel), "note": str(note),
			"inviterId": str(inviter), "inviterEmail": str(inviterEmail)},
		"lifecycle": map[string]any{"firstUseAt": firstUse, "firstPaidAt": firstPaid, "lastActiveAt": lastActive, "activeDays": activeDays,
			"paid": firstPaid != nil, "cashAmount": amtOf(cash), "invitees": invitees, "inviteesPaid": inviteesPaid},
		"summary": sum, "clients": dist("client"), "scenes": dist("scene"), "models": dist("model"), "payments": payments})
}
