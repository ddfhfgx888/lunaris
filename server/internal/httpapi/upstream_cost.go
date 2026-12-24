package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 上游实际花费（New API / One API 的调用日志）。
//
// 上游会智能路由，同一个模型每次的实际扣费 = 模型倍率 × 实际命中的分组倍率，不能只按公示价估算。
// 这里从上游日志里把每次调用的实际花费读回来，记在 usage_records.upstream_cost_micro：
//   - 配置了管理令牌（系统访问令牌）时优先用 GET {origin}/api/log/self（Authorization: Bearer 令牌 + New-Api-User，账户级日志，带 request_id 与每次调用的 quota）；
//   - 不可用时回退到 GET {origin}/api/log/token?key=渠道Key（New API 公开接口，凭令牌本身查本令牌的调用日志）。
//
// 日志里 quota 是整数，500000 = 1 美元；很便宜的调用会被取整成 0，所以 quota 很小时用日志里的倍率重算小数额度。

const (
	costLookback     = 72 * time.Hour     // 每 10 分钟的自动同步：给最近 3 天的记录找实际花费
	costLookbackLong = 7 * 24 * time.Hour // 每小时一次的补漏同步：最近 7 天（日志延迟、上游临时不可用、拉取上限时补回）
	costManualMax    = 30                 // 手动“重新对账最近 N 天”的上限
	costMatchWindow  = 3 * time.Minute    // 近似匹配：日志时间与用量记录时间相差不超过
	costTightWindow  = 10 * time.Second   // 近似匹配有歧义时，再看这个更紧的窗口内是否两边唯一
	logPageSize      = 100
	logMaxPages      = 100 // log/self 最多 100 页 × 100 条
	logTokenPage     = 1000
	logTokenMaxPages = 20
	smallQuota       = 50 // quota 小于它时才用倍率重算小数额度
	minActualSample  = 3  // “用实际折算价覆盖”至少要这么多条已匹配记录
)

// ---------- 请求 ID 的收集（settle 时记下）----------

// upCollector 把一次生成里各轮上游调用的元信息（渠道、请求 ID、上游直接给出的花费）收集起来。
type upCollector struct {
	channel, model string
	ids            []string
	mixed          bool    // 各轮走了不同的渠道（如按用途从日常渠道升级到长程渠道）
	usageRounds    int     // 带 usage 的事件数（约等于上游调用轮数）
	costRounds     int     // 其中带 usage.cost 的
	costUSD        float64 // usage.cost 合计（美元）
}

func (c *upCollector) add(e gateway.Event) {
	if e.ChannelID != "" {
		if c.channel == "" {
			c.channel, c.model = e.ChannelID, e.UpstreamModel
		} else if e.ChannelID != c.channel {
			c.mixed = true
		}
	}
	if e.Usage != nil {
		c.usageRounds++
		if e.Usage.Cost != nil {
			c.costRounds++
			c.costUSD += *e.Usage.Cost
		}
	}
	if !e.IsMeta() {
		return
	}
	if len(c.ids) < 8 {
		c.ids = append(c.ids, strings.Join(e.RequestIDs, "|"))
	}
}

func (c *upCollector) ref() upRef {
	r := upRef{ChannelID: c.channel, Model: c.model, RequestIDs: strings.Join(c.ids, ",")}
	// 轮数取“带 usage 的事件数”与“元信息事件数（每轮一次）”中较大的：某一轮被取消、没收到最后的 usage 块时，
	// 不能只把其它轮的 usage.cost 当成全部花费（之后凭 generation id 补查）
	rounds := max(c.usageRounds, len(c.ids))
	switch {
	case c.mixed:
		r.Miss = missMixed // 多轮工具循环跨了渠道：各轮的花费分在不同上游，不记精确花费
	case rounds > 0 && c.costRounds == rounds:
		v := c.costUSD
		r.CostUSD = &v
	}
	return r
}

// ---------- 日志解析 ----------

type upLog struct {
	ID         int64
	CreatedAt  int64
	Model      string
	Quota      float64 // 有效额度（可能是重算的小数）
	Prompt     int
	Completion int
	RequestID  string
	GroupRatio float64 // 0 = 未知 / 按次计价
}

func fnum(m map[string]any, k string) float64 {
	f, _ := numOf(m[k])
	return f
}

// parseLogItems 解析日志条目，只保留消费记录（type=2）。
func parseLogItems(items []map[string]any) []upLog {
	var out []upLog
	for _, it := range items {
		if t := fnum(it, "type"); t != 2 {
			continue
		}
		l := upLog{ID: int64(fnum(it, "id")), CreatedAt: int64(fnum(it, "created_at")), Prompt: int(fnum(it, "prompt_tokens")), Completion: int(fnum(it, "completion_tokens"))}
		l.Model, _ = it["model_name"].(string)
		quota := fnum(it, "quota")
		l.Quota = quota
		var o map[string]any
		if s, _ := it["other"].(string); s != "" {
			_ = json.Unmarshal([]byte(s), &o)
		}
		if o != nil {
			l.RequestID, _ = o["request_id"].(string)
			gr := fnum(o, "group_ratio")
			if u := fnum(o, "user_group_ratio"); u > 0 { // -1 = 没有用户专属倍率
				gr = u
			}
			price := fnum(o, "model_price")
			mr := fnum(o, "model_ratio")
			var exact float64
			switch {
			case price > 0 && gr > 0: // 按次计价
				exact = price * newAPIQuotaUnit * gr
			case mr > 0 && gr > 0:
				cache := fnum(o, "cache_tokens")
				cr := fnum(o, "completion_ratio")
				if cr <= 0 {
					cr = 1
				}
				exact = (float64(l.Prompt) - cache + cache*fnum(o, "cache_ratio") + float64(l.Completion)*cr) * mr * gr
				if price <= 0 {
					l.GroupRatio = gr
				}
			}
			// 只有额度很小（取整误差占比大）、且重算结果和日志里的整数基本吻合时，才采用重算的小数额度
			if quota < smallQuota && exact > 0 && math.Abs(exact-quota) <= 1 {
				l.Quota = exact
			}
		}
		out = append(out, l)
	}
	return out
}

// ---------- 拉日志 ----------

type logPage struct {
	Items []map[string]any
	Total int
}

// parseLogPage 兼容 New API（data = {items,total,page,page_size}）与 One API（data = 数组）。
func parseLogPage(body []byte) (*logPage, string) {
	var d struct {
		Success *bool           `json:"success"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil {
		return nil, "上游返回的日志无法解析"
	}
	if d.Success != nil && !*d.Success {
		return nil, d.Message
	}
	var obj struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}
	if json.Unmarshal(d.Data, &obj) == nil && obj.Items != nil {
		return &logPage{obj.Items, obj.Total}, ""
	}
	var arr []map[string]any
	if json.Unmarshal(d.Data, &arr) == nil {
		return &logPage{arr, len(arr)}, ""
	}
	return nil, "上游返回的日志格式不认识"
}

func scrub(msg string, secrets ...string) string {
	for _, s := range secrets {
		if s != "" {
			msg = strings.ReplaceAll(msg, s, "***")
			msg = strings.ReplaceAll(msg, url.QueryEscape(s), "***")
		}
	}
	return msg
}

// fetchUpstreamLogs 读取渠道在 sinceUnix 之后的消费日志。返回日志与读取方式（token_key | log_self）。
func (s *Server) fetchUpstreamLogs(ctx context.Context, c *chanUp, sinceUnix int64) ([]upLog, string, *apiFail) {
	logs, src, _, f := s.fetchUpstreamLogsX(ctx, c, sinceUnix)
	return logs, src, f
}

// fetchUpstreamLogsX 同 fetchUpstreamLogs，另外报告是否因为页数上限没读完（truncated：更早的日志没拿到）。
func (s *Server) fetchUpstreamLogsX(ctx context.Context, c *chanUp, sinceUnix int64) ([]upLog, string, bool, *apiFail) {
	origin := originOf(c.Base)
	key, tok := s.chanKey(c), s.chanToken(c)
	var firstErr *apiFail
	note := func(f *apiFail) {
		if firstErr == nil {
			f.Msg = scrub(f.Msg, key, tok)
			firstErr = f
		}
	}
	if tok != "" && (c.Type == "newapi" || c.Type == "oneapi") {
		h := map[string]string{"Authorization": "Bearer " + tok}
		if c.UserID != "" {
			h["New-Api-User"] = c.UserID
		}
		var all []map[string]any
		ok, truncated := true, false
		seen := map[int64]bool{}
		for p := 0; p < logMaxPages; p++ { // New API 页码从 1 起（0 当 1），One API 从 0 起；按日志 ID 去重
			q := url.Values{"p": {strconv.Itoa(p)}, "page_size": {strconv.Itoa(logPageSize)}, "type": {"2"}, "start_timestamp": {strconv.FormatInt(sinceUnix, 10)}}
			st, body, f := s.upstreamGET(ctx, origin+"/api/log/self?"+q.Encode(), h)
			if f != nil {
				note(f)
				ok = false
				break
			}
			if st != http.StatusOK {
				note(statusFail("管理令牌", st, body))
				ok = false
				break
			}
			pg, msg := parseLogPage(body)
			if pg == nil {
				note(fail(http.StatusBadGateway, "upstream.failed", "读取调用日志失败："+trunc(scrub(msg, key, tok), 120)))
				ok = false
				break
			}
			for _, it := range pg.Items {
				id := int64(fnum(it, "id"))
				if !seen[id] {
					seen[id] = true
					all = append(all, it)
				}
			}
			if len(pg.Items) < logPageSize {
				break
			}
			if p == logMaxPages-1 {
				truncated = true
			}
		}
		if ok {
			return parseLogItems(all), "log_self", truncated, nil
		}
	}
	if key != "" {
		var all []map[string]any
		ok, truncated := true, false
		for p := 1; p <= logTokenMaxPages; p++ {
			q := url.Values{"key": {key}, "p": {strconv.Itoa(p)}, "page_size": {strconv.Itoa(logTokenPage)}, "start_timestamp": {strconv.FormatInt(sinceUnix, 10)}}
			st, body, f := s.upstreamGET(ctx, origin+"/api/log/token?"+q.Encode(), nil)
			if f != nil {
				note(f)
				ok = false
				break
			}
			if st != http.StatusOK {
				note(statusFail("渠道的 Key", st, body))
				ok = false
				break
			}
			pg, msg := parseLogPage(body)
			if pg == nil {
				note(fail(http.StatusBadGateway, "upstream.failed", "读取调用日志失败："+trunc(scrub(msg, key, tok), 120)))
				ok = false
				break
			}
			all = append(all, pg.Items...)
			if len(pg.Items) < logTokenPage {
				break
			}
			if p == logTokenMaxPages {
				truncated = true
			}
		}
		if ok {
			return parseLogItems(all), "token_key", truncated, nil
		}
	}
	if firstErr == nil {
		firstErr = fail(http.StatusBadRequest, "channel.no_key", "渠道没有可用的 Key，也没有管理令牌，无法读取调用日志")
	}
	return nil, "", false, firstErr
}

// ---------- 匹配 ----------

type pendingRec struct {
	ID        int64
	CreatedAt time.Time
	Model     string
	In, Out   int
	ReqIDs    string
}

type costMatch struct {
	RecID      int64
	Kind       string // exact | approx
	Quota      float64
	GroupRatio float64 // 0 = 未知
	ReqIDs     string  // 实际匹配到的日志请求 ID
}

// matchLogs 把待匹配的用量记录和上游日志配对：先按请求 ID 精确匹配；
// 没有请求 ID（或找不到）的单次调用，再按“同一个上游模型 + 同样的输入输出 tokens + 时间相差不超过窗口”近似匹配。
// used 里是已经被别的记录占用的请求 ID。每条日志最多配一条记录。
func matchLogs(recs []pendingRec, logs []upLog, used map[string]bool, window time.Duration) []costMatch {
	m, _ := matchLogsWhy(recs, logs, used, window)
	return m
}

// matchLogsWhy 同 matchLogs，另外给出每条没匹配上的记录的原因：multi_round（多轮里有一轮在日志里找不到）、
// id_not_found（有请求 ID 但日志里没有）、ambiguous（按模型 + 时间有多个候选）、no_request_id（没有请求 ID，按模型 + tokens + 时间也找不到）。
func matchLogsWhy(recs []pendingRec, logs []upLog, used map[string]bool, window time.Duration) ([]costMatch, map[int64]string) {
	byRID := map[string]*upLog{}
	for i := range logs {
		if logs[i].RequestID != "" {
			byRID[logs[i].RequestID] = &logs[i]
		}
	}
	taken := map[int64]bool{}
	for rid := range used {
		if l := byRID[rid]; l != nil {
			taken[l.ID] = true
		}
	}
	sorted := slices.Clone(recs)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].CreatedAt.Before(sorted[j].CreatedAt) })

	var out []costMatch
	done := map[int64]bool{}
	// 第一轮：精确
	for _, r := range sorted {
		if r.ReqIDs == "" {
			continue
		}
		groups := strings.Split(r.ReqIDs, ",")
		var picked []*upLog
		for _, g := range groups {
			var hit *upLog
			for _, cand := range strings.Split(g, "|") {
				if l := byRID[cand]; l != nil && !taken[l.ID] && !slices.Contains(picked, l) {
					hit = l
					break
				}
			}
			if hit == nil {
				picked = nil
				break
			}
			picked = append(picked, hit)
		}
		if len(picked) == 0 {
			continue
		}
		m := costMatch{RecID: r.ID, Kind: "exact"}
		var rids []string
		var wsum, wr float64
		for _, l := range picked {
			taken[l.ID] = true
			m.Quota += l.Quota
			rids = append(rids, l.RequestID)
			if l.GroupRatio > 0 {
				wsum += l.Quota
				wr += l.Quota * l.GroupRatio
			}
		}
		if len(picked) == 1 {
			m.GroupRatio = picked[0].GroupRatio
		} else if wsum > 0 {
			m.GroupRatio = wr / wsum
		}
		m.ReqIDs = strings.Join(rids, ",")
		out = append(out, m)
		done[r.ID] = true
	}
	// 第二轮：近似（只处理单次调用的记录）。有 tokens 的先要求输入输出 tokens 一致；
	// 图片 / 听写 / 朗读这类按次或按图计费的请求（输出 tokens 为 0），日志里的 tokens 不可信，
	// 退一步用“同上游模型 + 窗口内 + 尚未匹配 + 唯一候选”，有歧义就不匹配。
	claimed := map[string]bool{} // 其他待匹配记录已经持有请求 ID 的日志，不能被近似匹配抢走
	for _, r := range sorted {
		for _, x := range strings.FieldsFunc(r.ReqIDs, func(c rune) bool { return c == ',' || c == '|' }) {
			claimed[x] = true
		}
	}
	for _, r := range sorted {
		if done[r.ID] || strings.Contains(r.ReqIDs, ",") || r.Model == "" {
			continue
		}
		if r.In+r.Out == 0 {
			continue // 交给下面的按次匹配
		}
		var best *upLog
		var bestD time.Duration
		for i := range logs {
			l := &logs[i]
			if taken[l.ID] || (l.RequestID != "" && claimed[l.RequestID]) || !strings.EqualFold(l.Model, r.Model) || l.Prompt != r.In || l.Completion != r.Out {
				continue
			}
			d := r.CreatedAt.Sub(time.Unix(l.CreatedAt, 0))
			if d < 0 {
				d = -d
			}
			if d > window {
				continue
			}
			if best == nil || d < bestD {
				best, bestD = l, d
			}
		}
		if best == nil {
			continue
		}
		taken[best.ID] = true
		done[r.ID] = true
		out = append(out, costMatch{RecID: r.ID, Kind: "approx", Quota: best.Quota, GroupRatio: best.GroupRatio, ReqIDs: best.RequestID})
	}
	why := map[int64]string{}
	// uniquePairs：按 ok 选出候选，记录与日志两边都唯一才配对；若在 window 内有歧义，再看 costTightWindow 内是否两边唯一（同时段只有一对贴得很近）。
	uniquePairs := func(eligible func(r pendingRec) bool, ok func(r pendingRec, l *upLog) bool) {
		for _, w := range []time.Duration{window, min(window, costTightWindow)} {
			cands := map[int64][]int{} // 记录 ID -> 候选日志下标
			owners := map[int][]int64{}
			for _, r := range sorted {
				if done[r.ID] || strings.Contains(r.ReqIDs, ",") || r.Model == "" || !eligible(r) {
					continue
				}
				for i := range logs {
					l := &logs[i]
					if taken[l.ID] || (l.RequestID != "" && claimed[l.RequestID]) || !strings.EqualFold(l.Model, r.Model) || !ok(r, l) {
						continue
					}
					d := r.CreatedAt.Sub(time.Unix(l.CreatedAt, 0))
					if d < 0 {
						d = -d
					}
					if d > w {
						continue
					}
					cands[r.ID] = append(cands[r.ID], i)
					owners[i] = append(owners[i], r.ID)
				}
			}
			for _, r := range sorted {
				c := cands[r.ID]
				if done[r.ID] || len(c) == 0 {
					continue
				}
				if len(c) != 1 || len(owners[c[0]]) != 1 {
					why[r.ID] = missAmbiguous
					continue
				}
				l := &logs[c[0]]
				taken[l.ID] = true
				done[r.ID] = true
				delete(why, r.ID)
				out = append(out, costMatch{RecID: r.ID, Kind: "approx", Quota: l.Quota, GroupRatio: l.GroupRatio, ReqIDs: l.RequestID})
			}
		}
	}
	// 第三轮：没有请求 ID 的记录，tokens 有小差异（上游与本平台对缓存 / 系统提示的计数差几个 token）：输入输出各差不超过 1%（至少容忍 2 个），两边唯一才配对。
	// 有请求 ID 却在日志里找不到的记录不放宽（日志里别的请求 ID 多半是别的调用）。
	near := func(a, b int) bool {
		d := a - b
		if d < 0 {
			d = -d
		}
		return d <= max(2, b/100)
	}
	uniquePairs(func(r pendingRec) bool { return r.In+r.Out > 0 && r.ReqIDs == "" }, func(r pendingRec, l *upLog) bool { return near(l.Prompt, r.In) && near(l.Completion, r.Out) })
	// 第四轮：按次计费的请求（输出 tokens 为 0），唯一候选才匹配（记录和日志两边都必须唯一）
	uniquePairs(func(r pendingRec) bool { return r.Out == 0 }, func(pendingRec, *upLog) bool { return true })
	for _, r := range sorted {
		if done[r.ID] || why[r.ID] != "" {
			continue
		}
		switch {
		case strings.Contains(r.ReqIDs, ","):
			why[r.ID] = missMultiRound
		case r.ReqIDs != "":
			why[r.ID] = missIDNotFound
		default:
			why[r.ID] = missNoRequestID
		}
	}
	return out, why
}

// upstreamMicro 把日志额度折成本币种微单位（500000 额度 = 1 美元）。
func upstreamMicro(quota, usdRate float64) int64 {
	return int64(math.Round(quota / newAPIQuotaUnit * usdRate * microPerUnit))
}

// trueUpTarget：upstream 口径下一条记录补正后的金额 = 上游实际花费 × markup（至少 1 微单位）。
// 本平台按 0 计价的（免费）模型不补正。
func trueUpTarget(listCost, upstreamCost int64, markup float64) int64 {
	if listCost <= 0 {
		return listCost
	}
	return max(1, int64(math.Round(float64(upstreamCost)*markup)))
}

// ---------- 同步 ----------

type costSyncResult struct {
	At         string  `json:"at"`
	Source     string  `json:"source,omitempty"`
	Pending    int     `json:"pending"`   // 本次参与匹配的记录数
	Matched    int     `json:"matched"`   // 本次匹配上的
	Exact      int     `json:"exact"`     // 其中按请求 ID 精确匹配
	Approx     int     `json:"approx"`    // 其中近似匹配
	Unmatched  int     `json:"unmatched"` // 仍未匹配
	Logs       int     `json:"logs"`      // 读到的消费日志条数
	TrueUps    int     `json:"trueUps"`
	Basis      string  `json:"costBasis"`
	UpstreamAm float64 `json:"upstreamAmount"` // 本次匹配到的上游实际花费合计
	ListAm     float64 `json:"listAmount"`     // 对应记录按公示价的估算合计
	DeltaAm    float64 `json:"trueUpAmount"`   // 补正差额合计（正 = 补收）
	Note       string  `json:"note,omitempty"` // 提示：为什么没有匹配（没有待匹配记录 / 上游暂时没有日志等）
	Error      string  `json:"error,omitempty"`
	Days       int     `json:"days,omitempty"`      // 本次回看的天数
	Truncated  bool    `json:"truncated,omitempty"` // 日志超出单次读取上限，更早的没读到
	// Reasons：本次仍未匹配的记录按原因计数（原因代码见 cost_coverage.go 的 missReasons）
	Reasons map[string]int `json:"reasons,omitempty"`
}

func (r *costSyncResult) addReason(why string) {
	if r.Reasons == nil {
		r.Reasons = map[string]int{}
	}
	r.Reasons[why]++
}

// syncChannelCosts 为一个渠道拉取上游日志，给待匹配的用量记录回填实际花费；upstream 口径下做差额补正。只看最近 3 天。
func (s *Server) syncChannelCosts(ctx context.Context, c *chanUp) (*costSyncResult, *apiFail) {
	return s.syncChannelCostsWithin(ctx, c, costLookback)
}

// syncChannelCostsWithin 同上，回看 lookback 内的记录。OpenRouter 渠道改为凭 generation id 查 /generation（见 cost_coverage.go）。
// 没匹配上的记录写下原因（upstream_miss）与尝试时间，供覆盖率统计与管理端提示。
func (s *Server) syncChannelCostsWithin(ctx context.Context, c *chanUp, lookback time.Duration) (*costSyncResult, *apiFail) {
	if c.Type == upOpenRouter {
		return s.syncOpenRouterCosts(ctx, c, lookback, orLookupBatch*4)
	}
	cfg := s.billingCfg(ctx)
	res := &costSyncResult{At: time.Now().UTC().Format(time.RFC3339), Basis: cfg.CostBasis, Days: lookbackDays(lookback)}
	rows, err := s.DB.Query(ctx,
		`SELECT id, created_at, COALESCE(NULLIF(upstream_model,''), model_slug), input_tokens, output_tokens, upstream_request_id
		 FROM usage_records WHERE channel_id=$1 AND upstream_cost_micro IS NULL AND upstream_miss<>$3 AND created_at > $2 AND created_at < now() - interval '3 seconds'
		 ORDER BY id DESC LIMIT 5000`, c.ID, time.Now().Add(-lookback), missMixed)
	if err != nil {
		return nil, fail(http.StatusInternalServerError, "internal", "服务器错误")
	}
	var recs []pendingRec
	for rows.Next() {
		var r pendingRec
		if rows.Scan(&r.ID, &r.CreatedAt, &r.Model, &r.In, &r.Out, &r.ReqIDs) == nil {
			recs = append(recs, r)
		}
	}
	rows.Close()
	res.Pending = len(recs)
	if len(recs) == 0 {
		res.Note = fmt.Sprintf("没有待匹配的记录（该渠道最近 %d 天的用量记录都已匹配，或没有记录渠道 ID）", res.Days)
		s.saveCostResult(ctx, c.ID, res)
		return res, nil
	}
	oldest := recs[0].CreatedAt
	for _, r := range recs {
		if r.CreatedAt.Before(oldest) {
			oldest = r.CreatedAt
		}
	}
	ids := make([]int64, len(recs))
	for i, r := range recs {
		ids[i] = r.ID
	}
	logs, src, truncated, f := s.fetchUpstreamLogsX(ctx, c, oldest.Add(-10*time.Minute).Unix())
	if f != nil {
		res.Error = f.Msg
		s.markMiss(ctx, ids, missLogFetchFailed)
		s.saveCostResult(ctx, c.ID, res)
		return res, f
	}
	res.Source, res.Logs, res.Truncated = src, len(logs), truncated
	if len(logs) == 0 {
		res.Note = "上游没有返回消费日志（日志可能还没写入，数秒到数十秒后会重试；也可能是令牌 / 用户 ID 不对应调用所用的账户）"
	}

	used := map[string]bool{}
	if ur, err := s.DB.Query(ctx, `SELECT upstream_request_id FROM usage_records WHERE channel_id=$1 AND upstream_cost_micro IS NOT NULL AND created_at > $2 AND upstream_request_id<>''`,
		c.ID, oldest.Add(-time.Hour)); err == nil {
		for ur.Next() {
			var v string
			if ur.Scan(&v) == nil {
				for _, x := range strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == '|' }) {
					used[x] = true
				}
			}
		}
		ur.Close()
	}

	markup := c.Sync.Markup
	if markup <= 0 {
		markup = 1
	}
	matches, why := matchLogsWhy(recs, logs, used, costMatchWindow)
	var trueUpDelta int64
	for _, m := range matches {
		um := upstreamMicro(m.Quota, cfg.UsdRate)
		ok, listM, delta, tu, err := s.applyCostMatch(ctx, cfg, m, um, markup)
		if err != nil || !ok {
			continue
		}
		res.Matched++
		if m.Kind == "exact" {
			res.Exact++
		} else {
			res.Approx++
		}
		if tu {
			res.TrueUps++
			trueUpDelta += delta
		}
		res.UpstreamAm += amtOf(um)
		res.ListAm += amtOf(listM)
	}
	// 没匹配上的记录按原因归类写回（同一原因一次 UPDATE）
	var earliestLog int64
	for _, l := range logs {
		if earliestLog == 0 || l.CreatedAt < earliestLog {
			earliestLog = l.CreatedAt
		}
	}
	byWhy := map[string][]int64{}
	for _, r := range recs {
		w, miss := why[r.ID]
		if !miss {
			continue
		}
		switch {
		case len(logs) == 0:
			w = missNoLogs
		case truncated && earliestLog > 0 && r.CreatedAt.Unix() < earliestLog+int64(costMatchWindow.Seconds()):
			w = missPageLimit
		}
		byWhy[w] = append(byWhy[w], r.ID)
		res.addReason(w)
	}
	for w, ids := range byWhy {
		s.markMiss(ctx, ids, w)
	}
	res.Unmatched = res.Pending - res.Matched
	if res.Note == "" && res.Unmatched > 0 {
		res.Note = "部分记录暂未匹配：上游日志可能还没写入，后续同步会继续重试"
		if truncated {
			res.Note = "上游日志超出单次读取上限，较早的记录可能没读到；可缩小“重新对账”的天数分批执行"
		}
	}
	res.UpstreamAm, res.ListAm, res.DeltaAm = round6(res.UpstreamAm), round6(res.ListAm), amtOf(trueUpDelta)
	if res.Matched > 0 {
		s.auditSystem(ctx, "channel.upstream_cost_sync", "channel", c.ID, res)
	}
	s.saveCostResult(ctx, c.ID, res)
	return res, nil
}

// saveCostResult 把最近一次同步结果存进渠道的 syncSettings.lastCostResult（管理端展示用）。
func (s *Server) saveCostResult(ctx context.Context, channelID string, res *costSyncResult) {
	b, _ := json.Marshal(res)
	_, _ = s.DB.Exec(ctx, `UPDATE channels SET sync_settings = sync_settings || jsonb_build_object('lastCostResult', $2::jsonb) WHERE id=$1`, channelID, b)
}

// markMiss 记下这些（仍未匹配的）记录拿不到实际花费的原因与尝试时间。
func (s *Server) markMiss(ctx context.Context, ids []int64, why string) {
	if len(ids) == 0 {
		return
	}
	_, _ = s.DB.Exec(ctx, `UPDATE usage_records SET upstream_miss=$2, upstream_checked_at=now() WHERE id = ANY($1) AND upstream_cost_micro IS NULL`, ids, why)
}

func lookbackDays(d time.Duration) int { return max(1, int(math.Round(d.Hours()/24))) }

// applyCostMatch 在一个事务里写入一条记录的实际花费；upstream 口径下同时做差额补正（用量记录金额、余额与流水）。
// 只会处理 upstream_cost_micro 还是 NULL 的记录，因此重复执行是幂等的。
func (s *Server) applyCostMatch(ctx context.Context, cfg billingCfg, m costMatch, upMicro int64, markup float64) (applied bool, listMicro, delta int64, trued bool, err error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return false, 0, 0, false, err
	}
	defer tx.Rollback(ctx)
	var gr any
	if m.GroupRatio > 0 {
		gr = m.GroupRatio
	}
	var cost, charged, missed int64
	var userID, teamID string
	err = tx.QueryRow(ctx,
		`UPDATE usage_records SET upstream_cost_micro=$2, upstream_match=$3, upstream_group_ratio=$4, upstream_request_id=$5, upstream_matched_at=now(), upstream_miss='', upstream_checked_at=now(),
		        list_cost_micro=COALESCE(list_cost_micro, cost_micro)
		 WHERE id=$1 AND upstream_cost_micro IS NULL RETURNING cost_micro, charged_micro, uncollected_micro, user_id::text,
		   CASE WHEN team_charged THEN COALESCE((SELECT o.id::text FROM organizations o WHERE o.id=usage_records.org_id),'gone') ELSE '' END`,
		m.RecID, upMicro, m.Kind, gr, m.ReqIDs).Scan(&cost, &charged, &missed, &userID, &teamID)
	if err != nil {
		return false, 0, 0, false, nil // 已被别处处理（或不存在）
	}
	listMicro = cost
	if cfg.CostBasis == costBasisUpstream {
		target := trueUpTarget(cost, upMicro, markup)
		if d := target - cost; d != 0 {
			// 当初要从余额里扣的（哪怕没扣到）才补收或退还差额，并写一条补正流水；补收同样最多扣到 0，差额记为未收到
			newCharged, newMissed := charged, int64(0)
			if charged > 0 || missed > 0 {
				ref := "usage:" + strconv.FormatInt(m.RecID, 10)
				switch {
				case target > charged && teamID != "gone": // 团队已解散时没有额度可扣
					var got int64
					if got, err = s.chargeUsage(ctx, tx, payer{On: true, OrgID: teamID}, userID, target-charged, "usage_trueup", "usage", ref); err != nil {
						return false, 0, 0, false, err
					}
					newCharged += got
				case target < charged:
					newCharged = target
					switch teamID {
					case "":
						_, err = s.adjustBalance(ctx, tx, userID, charged-target, "usage_trueup", "usage", ref)
					case "gone":
					default:
						_, err = s.adjustTeamCredit(ctx, tx, teamID, userID, charged-target, "usage_trueup", "usage", ref, "")
					}
					if err != nil {
						return false, 0, 0, false, err
					}
				}
				newMissed = target - newCharged
			}
			if _, err = tx.Exec(ctx,
				`UPDATE usage_records SET cost_micro=$2, credits=round($2::bigint::numeric/$3::float8::numeric)::bigint, charged_micro=$4, true_up_micro=$5, uncollected_micro=$6, true_up_at=now() WHERE id=$1`,
				m.RecID, target, cfg.div(), newCharged, d, newMissed); err != nil {
				return false, 0, 0, false, err
			}
			// 生成记录上显示的费用随补正更新
			if _, err = tx.Exec(ctx,
				`UPDATE generations SET cost_micro=$2, credits=round($2::bigint::numeric/$3::float8::numeric)::bigint WHERE id=(SELECT generation_id FROM usage_records WHERE id=$1)`,
				m.RecID, target, cfg.div()); err != nil {
				return false, 0, 0, false, err
			}
			delta, trued = d, true
		}
	}
	if err = tx.Commit(ctx); err != nil {
		return false, 0, 0, false, err
	}
	return true, listMicro, delta, trued, nil
}

// upstreamCostsSync：POST /platform/channels/{id}/upstream/costs/sync?days=N —— 立即重新对账一次（拉上游日志 / 查 OpenRouter generation），
// 回看最近 N 天（1–30，默认 3）。普通 OpenAI 兼容渠道不支持读取实际花费，返回 400 channel.cost_unsupported。
func (s *Server) upstreamCostsSync(w http.ResponseWriter, r *http.Request) {
	c, err := s.loadChanUp(r.Context(), chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, http.StatusNotFound, "channel.not_found", "渠道不存在")
		return
	}
	days := 3
	if v := r.URL.Query().Get("days"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > costManualMax {
			writeErr(w, http.StatusBadRequest, "request.invalid", fmt.Sprintf("days 需在 1 到 %d 之间", costManualMax))
			return
		}
		days = n
	}
	var res *costSyncResult
	var f *apiFail
	if c.Type == upOpenRouter {
		res, f = s.syncOpenRouterCosts(r.Context(), c, time.Duration(days)*24*time.Hour, orManualMax)
	} else {
		res, f = s.syncChannelCostsWithin(r.Context(), c, time.Duration(days)*24*time.Hour)
	}
	if f != nil {
		writeErr(w, f.Status, f.Code, f.Msg)
		return
	}
	s.audit(r, "channel.upstream_cost_sync_manual", "channel", c.ID, map[string]any{"matched": res.Matched, "trueUps": res.TrueUps, "days": days})
	writeJSON(w, http.StatusOK, res)
}

// runCostSyncs 给所有支持读取实际花费（newapi / oneapi / openrouter）、且有待匹配记录的启用渠道同步一次实际花费（随 10 分钟的上游同步一起跑）。
func (s *Server) runCostSyncs(ctx context.Context) int {
	return s.runCostSyncsWithin(ctx, costLookback)
}

// runCostSyncsWithin 只给最近 within 内有待匹配记录的渠道同步。上游日志入库可能延迟数秒到数十秒，
// 所以后台每隔一两分钟对“最近几分钟内还没匹配上的记录”再试一次，而不是只在 10 分钟的同步里看一次；每小时再补一次最近 7 天。
func (s *Server) runCostSyncsWithin(ctx context.Context, within time.Duration) int {
	rows, err := s.DB.Query(ctx,
		`SELECT c.id::text FROM channels c WHERE c.status='active' AND c.upstream_type IN ('newapi','oneapi','openrouter')
		   AND EXISTS (SELECT 1 FROM usage_records u WHERE u.channel_id=c.id AND u.upstream_cost_micro IS NULL AND u.upstream_miss<>$2 AND u.created_at > $1)`, time.Now().Add(-within), missMixed)
	if err != nil {
		return 0
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	n := 0
	for _, id := range ids {
		if ctx.Err() != nil {
			break
		}
		c, err := s.loadChanUp(ctx, id)
		if err != nil {
			continue
		}
		var f *apiFail
		if c.Type == upOpenRouter {
			_, f = s.syncOpenRouterCosts(ctx, c, within, orLookupBatch)
		} else {
			_, f = s.syncChannelCostsWithin(ctx, c, within)
		}
		if f == nil {
			n++
		}
	}
	return n
}

// ---------- 实际折算价 ----------

type actualAgg struct {
	Samples                     int
	In, Out, Cached, CacheWrite int64
	UpMicro, ListMicro          int64
	RatioN                      int
	RatioUpMicro                int64
	BaseMicro                   float64 // Σ(上游花费 / 分组倍率)：假如倍率都是 1 时的花费
}

// actualByModel 汇总渠道最近 days 天已匹配记录，按上游模型名（小写）分组。
func (s *Server) actualByModel(ctx context.Context, channelID string, days int) map[string]*actualAgg {
	out := map[string]*actualAgg{}
	rows, err := s.DB.Query(ctx,
		`SELECT lower(COALESCE(NULLIF(upstream_model,''), model_slug)), count(*), sum(input_tokens)::bigint, sum(output_tokens)::bigint, sum(cached_input_tokens)::bigint, sum(cache_write_tokens)::bigint,
		        sum(upstream_cost_micro)::bigint, sum(COALESCE(list_cost_micro,cost_micro))::bigint,
		        count(*) FILTER (WHERE upstream_group_ratio>0), COALESCE(sum(upstream_cost_micro) FILTER (WHERE upstream_group_ratio>0),0)::bigint,
		        COALESCE(sum(upstream_cost_micro/upstream_group_ratio) FILTER (WHERE upstream_group_ratio>0),0)::float8
		 FROM usage_records WHERE channel_id=$1 AND upstream_cost_micro IS NOT NULL AND created_at > now() - make_interval(days => $2) GROUP BY 1`, channelID, days)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		a := &actualAgg{}
		var name string
		if rows.Scan(&name, &a.Samples, &a.In, &a.Out, &a.Cached, &a.CacheWrite, &a.UpMicro, &a.ListMicro, &a.RatioN, &a.RatioUpMicro, &a.BaseMicro) == nil {
			out[name] = a
		}
	}
	return out
}

type actualOpts struct {
	Days      int     // > 0 才计算实际折算价
	Threshold float64 // 与公示价差异超过它标红（0.1 = 10%）
	Markup    float64
	Use       bool // 预览 / 应用时以实际折算价代替公示价
}

// actualPrice 是一个模型的“实际折算价”（币种单位 / 每百万 tokens，已乘 markup）。
type actualPrice struct {
	Samples        int      `json:"samples"`
	Days           int      `json:"days"`
	Tokens         int64    `json:"tokens"`
	Basis          string   `json:"basis"` // ratio：用上游日志里的分组倍率拆出输入 / 输出 / 缓存单价；blended：只能给综合单价
	EffectiveRatio *float64 `json:"effectiveRatio"`
	InputPerM      *float64 `json:"inputPerM"`
	OutputPerM     *float64 `json:"outputPerM"`
	CacheReadPerM  *float64 `json:"cacheReadPerM"`
	CacheWritePerM *float64 `json:"cacheWritePerM"`
	BlendedPerM    float64  `json:"blendedPerM"`          // 实际花费 × markup ÷ 总 tokens
	PublishedBlend float64  `json:"publishedBlendedPerM"` // 同样的 token 构成按上游公示价算的综合单价
	CurrentBlend   float64  `json:"currentBlendedPerM"`   // 同样的 token 构成按本平台当前单价算的综合单价
	DiffPublished  float64  `json:"diffPublishedPct"`     // 实际 ÷ 公示 − 1
	DiffCurrent    float64  `json:"diffCurrentPct"`       // 实际 ÷ 本平台当前价 − 1
	Flagged        bool     `json:"flagged"`
	Usable         bool     `json:"usable"` // 样本够多且能拆出分项单价，可用于“用实际折算价覆盖”
	Note           string   `json:"note,omitempty"`

	item *upItem // 换算后的价格（Usable 时）
}

func ptr6(v float64) *float64 { x := round6(v); return &x }

// computeActual 由已匹配记录的汇总、公示价（up，含分组倍率 R）和本平台当前价算出实际折算价。
func computeActual(a *actualAgg, up *upItem, groupRatio float64, cur curPrice, o actualOpts) *actualPrice {
	if a == nil || a.Samples == 0 {
		return nil
	}
	if groupRatio <= 0 {
		groupRatio = 1
	}
	tokens := a.In + a.Out
	ap := &actualPrice{Samples: a.Samples, Days: o.Days, Tokens: tokens, Basis: "blended"}
	actualCost := float64(a.UpMicro) * o.Markup
	counts := usageCounts{In: int(a.In), Out: int(a.Out), Cached: int(a.Cached), CacheWrite: int(a.CacheWrite)}
	pub := modelPrice{In: up.In, Out: up.Out, CacheRead: up.CacheRead, CacheWrite: up.CacheWrite}
	curP := modelPrice{In: cur.InputPerM, Out: cur.OutputPerM, CacheRead: cur.CacheReadPerM, CacheWrite: cur.CacheWritePerM}
	pubCost := float64(costMicro(counts, pub))
	curCost := float64(costMicro(counts, curP))
	if tokens > 0 {
		ap.BlendedPerM = round6(actualCost / float64(tokens))
		ap.PublishedBlend = round6(pubCost / float64(tokens))
		ap.CurrentBlend = round6(curCost / float64(tokens))
	}
	if pubCost > 0 {
		ap.DiffPublished = actualCost/pubCost - 1
	}
	if curCost > 0 {
		ap.DiffCurrent = actualCost/curCost - 1
	}
	// 有分组倍率时，实际单价 = 公示价 ÷ 公示所用倍率 × 实际有效倍率
	if a.RatioN > 0 && a.BaseMicro > 0 {
		m := float64(a.RatioUpMicro) / a.BaseMicro
		ap.Basis = "ratio"
		ap.EffectiveRatio = ptr6(m)
		f := m / groupRatio
		it := &upItem{Name: up.Name, Kind: up.Kind, HasPrice: true, In: round6(up.In * f), Out: round6(up.Out * f)}
		ap.InputPerM, ap.OutputPerM = ptr6(it.In), ptr6(it.Out)
		if up.CacheRead != nil {
			v := round6(*up.CacheRead * f)
			it.CacheRead, ap.CacheReadPerM = &v, &v
		}
		if up.CacheWrite != nil {
			v := round6(*up.CacheWrite * f)
			it.CacheWrite, ap.CacheWritePerM = &v, &v
		}
		ap.item = it
		ap.Usable = a.Samples >= minActualSample && a.RatioN >= minActualSample
		if !ap.Usable {
			ap.Note = fmt.Sprintf("样本太少（%d 条，至少 %d 条）", a.RatioN, minActualSample)
		}
	} else {
		ap.Note = "上游日志没有给出分组倍率，无法拆分输入 / 输出单价，只提供综合单价"
	}
	ap.Flagged = math.Abs(ap.DiffPublished) > o.Threshold
	return ap
}

func parseActualOpts(r *http.Request, markup float64) (actualOpts, bool) {
	o := actualOpts{Days: 7, Threshold: 0.1, Markup: markup}
	if v := r.URL.Query().Get("actualDays"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > 90 {
			return o, false
		}
		o.Days = n
	}
	o.Use = r.URL.Query().Get("useActual") == "1"
	if v := r.URL.Query().Get("threshold"); v != "" {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil || math.IsNaN(f) || f < 0 || f > 100 {
			return o, false
		}
		o.Threshold = f
	}
	return o, true
}

// ---------- 对账 ----------

type reconcileRow struct {
	Total, Matched, Exact int64
	Billed, List, Up, TU  int64
}

// reconcileByChannel 汇总最近 days 天每个渠道的用量记录：已匹配数、上游实际花费、我们记的金额、公示价估算。只统计记了渠道的记录。
func (s *Server) reconcileByChannel(ctx context.Context, days int) map[string]*reconcileRow {
	out := map[string]*reconcileRow{}
	rows, err := s.DB.Query(ctx,
		`SELECT channel_id::text, count(*), count(upstream_cost_micro), count(*) FILTER (WHERE upstream_match='exact'),
		        COALESCE(sum(cost_micro) FILTER (WHERE upstream_cost_micro IS NOT NULL),0)::bigint,
		        COALESCE(sum(COALESCE(list_cost_micro,cost_micro)) FILTER (WHERE upstream_cost_micro IS NOT NULL),0)::bigint,
		        COALESCE(sum(upstream_cost_micro),0)::bigint, COALESCE(sum(true_up_micro),0)::bigint
		 FROM usage_records WHERE channel_id IS NOT NULL AND created_at > now() - make_interval(days => $1) GROUP BY 1`, days)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		x := &reconcileRow{}
		if rows.Scan(&id, &x.Total, &x.Matched, &x.Exact, &x.Billed, &x.List, &x.Up, &x.TU) == nil {
			out[id] = x
		}
	}
	return out
}

func (x *reconcileRow) json(currency string) map[string]any {
	rate, errPct := 0.0, 0.0
	if x.Total > 0 {
		rate = float64(x.Matched) / float64(x.Total)
	}
	if x.Up > 0 {
		errPct = float64(x.List)/float64(x.Up) - 1
	}
	return map[string]any{"totalRequests": x.Total, "matchedRequests": x.Matched, "exactRequests": x.Exact, "approxRequests": x.Matched - x.Exact,
		"matchRate": rate, "upstreamCostAmount": amtOf(x.Up), "billedAmount": amtOf(x.Billed), "listEstimateAmount": amtOf(x.List),
		"diffAmount": amtOf(x.Billed - x.Up), "estimateErrorPct": errPct, "trueUpAmount": amtOf(x.TU), "currency": currency}
}
