package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/i18n"
)

// 上游真实耗费的覆盖率（见 api/CHANGES.md “上游真实耗费覆盖率”一节）。
//
// 每条用量记录要么已经拿到上游实际花费（upstream_cost_micro 非空），要么有一个“为什么还没拿到”的原因。原因分两组：
//   - 不计入覆盖率（excluded）：渠道本身不支持读取实际花费（普通 OpenAI 兼容）、没记渠道（旧记录 / 本机处理）、渠道已删除、0 元记录；
//   - 计入覆盖率（supported）：渠道支持读取（New API / One API 读日志，OpenRouter 读 usage.cost 或查 /generation），但这条暂时没拿到。
// 覆盖率 = 已拿到 ÷ 计入覆盖率的记录（只看 cost_micro > 0 的记录，与收益页的匹配率一致）。

// 原因代码（usage_records.upstream_miss 与覆盖率统计共用）。
const (
	missNoChannel      = "no_channel"          // 写入时没有渠道（旧记录，或该路径没记渠道）
	missLocal          = "local"               // 本机处理，没有上游调用（如视频预处理费）
	missMixed          = "mixed_channels"      // 多轮工具循环跨了渠道，各轮花费分在不同上游
	missLogFetchFailed = "log_fetch_failed"    // 读取上游日志失败（令牌 / 用户 ID / Key / 网络）
	missNoLogs         = "no_logs"             // 上游没返回任何消费日志
	missIDNotFound     = "id_not_found"        // 有请求 ID，但日志里找不到
	missMultiRound     = "multi_round"         // 多轮调用里有一轮在日志里找不到
	missAmbiguous      = "ambiguous"           // 没有请求 ID，按模型 + 时间有多个候选
	missNoRequestID    = "no_request_id"       // 没有请求 ID，按模型 + tokens + 时间也找不到
	missPageLimit      = "page_limit"          // 日志超出单次读取上限，较早的没读到
	missORNoID         = "or_no_id"            // OpenRouter 没返回 usage.cost，也没记到 generation id
	missORLookupFailed = "or_lookup_failed"    // OpenRouter /generation 查询失败或统计还没生成（会重试）
	missORNotFound     = "or_not_found"        // OpenRouter /generation 超过 1 小时仍查不到
	reasonMatched      = "matched"             // 已拿到
	reasonFree         = "free"                // 0 元记录
	reasonDeleted      = "channel_deleted"     // 渠道已删除
	reasonUnsupported  = "channel_unsupported" // 渠道类型不支持读取实际花费
	reasonPending      = "pending"             // 30 分钟内的新记录，等待上游写入日志 / 后台重试
	reasonFailed       = "failed_request"      // 失败 / 中断的请求
	reasonExpired      = "expired"             // 超过 7 天、从没尝试过
	reasonNotSynced    = "not_synced"          // 还没同步过（渠道停用，或刚改成支持的类型）
)

type missInfo struct {
	Label, Group, Suggestion string
	Fixable                  bool // 重新对账可能补回
}

// missReasons：原因代码 → 说明、分组、建议。
var missReasons = map[string]missInfo{
	reasonFree:         {"0 元记录", "excluded", "本平台按 0 计价（模型未定价或免费模型），不计入覆盖率；如需统计成本，请给模型定价。", false},
	missLocal:          {"本机处理（无上游调用）", "excluded", "如视频预处理费，没有上游花费，不需要处理。", false},
	missNoChannel:      {"未记录渠道", "excluded", "旧版本写入的记录或当时该路径没有记录渠道，无法追溯；新记录已在对话、/v1、标题、回顾、图片、视频生成、听写、朗读里记录渠道。", false},
	reasonDeleted:      {"渠道已删除", "excluded", "记录所在的渠道已被删除，无法再读取日志。", false},
	reasonUnsupported:  {"该渠道不支持读取实际花费", "excluded", "渠道类型是普通 OpenAI 兼容：没有调用日志接口，响应里也不带花费。若上游其实是 New API / One API，请把上游类型改为 newapi 并填管理令牌与用户 ID；若是 OpenRouter，请改为 openrouter。", false},
	missMixed:          {"多轮工具调用跨渠道", "supported", "一次回复的多轮调用走了不同渠道（如按用途从日常渠道升级到长程渠道），花费分在不同上游，不记精确花费，成本按估算。可在分流规则里让同一模型的长程 / 日常走同一渠道以避免。", false},
	reasonPending:      {"等待上游写入日志", "supported", "30 分钟内的新记录；上游日志通常晚几秒到几十秒写入，后台每 2 分钟会重试，无需处理。", true},
	missLogFetchFailed: {"读取上游日志失败", "supported", "检查渠道的管理令牌、用户 ID 与 Key 是否有效、上游是否可达；修好后点“重新对账”。", true},
	missNoLogs:         {"上游没有返回消费日志", "supported", "令牌 / 用户 ID 可能不对应调用所用的账户；只有渠道 Key 时只能读该 Key 自己的日志（/api/log/token）。建议在渠道里填管理令牌（系统访问令牌）与用户 ID。", true},
	missIDNotFound:     {"日志里找不到请求 ID", "supported", "上游内部重试会让日志里的请求 ID 与响应头不同，或日志写入较晚；稍后点“重新对账”。长期如此请确认上游会在响应头返回 X-Oneapi-Request-Id / X-Api-Request-Id。", true},
	missMultiRound:     {"多轮调用有一轮没找到", "supported", "工具多轮调用要求每一轮都在日志里找到才记精确花费；稍后点“重新对账”。", true},
	missAmbiguous:      {"近似匹配有歧义", "supported", "没有请求 ID，同模型同时段有多条候选日志，为避免记错不匹配。让上游在响应头返回请求 ID 可根治。", false},
	missNoRequestID:    {"没有请求 ID 且近似匹配失败", "supported", "上游没返回请求 ID，按“模型 + tokens + 3 分钟内”也找不到对应日志（tokens 计法不同或时间差大）。让上游在响应头返回请求 ID 可根治。", false},
	missPageLimit:      {"日志超出单次读取上限", "supported", "该时段日志太多，较早的没读到；用较小的天数分批“重新对账”。", true},
	missORNoID:         {"OpenRouter 未返回花费且无 generation id", "supported", "响应里没有 usage.cost（流被中断、没收到最后的 usage 块），也没记到 generation id（升级前的记录），无法补查。新记录会记 generation id 并自动补查。", false},
	missORLookupFailed: {"OpenRouter 补查失败", "supported", "按 generation id 查询 /generation 失败或统计还没生成，后台会重试；持续失败请检查渠道 Key 是否有效。", true},
	missORNotFound:     {"OpenRouter 查不到该 generation", "supported", "超过 1 小时 /generation 仍返回 404：可能用的是另一个账户的 Key，或请求在上游被拒绝未计费。", false},
	reasonFailed:       {"失败 / 中断的请求", "supported", "请求失败或被用户停止，上游可能没有扣费、也可能没写日志；这类记录拿不到花费属正常，成本按估算。", false},
	reasonExpired:      {"超过 7 天未尝试", "supported", "超出自动回填窗口；可点“重新对账”并把天数调到 30。", true},
	reasonNotSynced:    {"还没同步过", "supported", "渠道停用或刚改为支持的上游类型，自动同步还没处理；点“重新对账”。", true},
}

func missLabel(code string) missInfo {
	if m, ok := missReasons[code]; ok {
		return m
	}
	return missInfo{Label: code, Group: "supported", Suggestion: "稍后点“重新对账”。", Fixable: true}
}

// costSupportedType：该上游类型能否读取实际花费（New API / One API 读日志，OpenRouter 读 usage.cost / 查 generation）。
func costSupportedType(t string) bool { return t == "newapi" || t == "oneapi" || t == upOpenRouter }

// covReasonSQL：一条记录（x = usage_records，xch = channels）的覆盖率原因。
const covReasonSQL = `CASE
  WHEN x.cost_micro <= 0 THEN 'free'
  WHEN x.upstream_cost_micro IS NOT NULL THEN 'matched'
  WHEN x.upstream_miss = 'local' THEN 'local'
  WHEN x.channel_id IS NULL THEN 'no_channel'
  WHEN xch.id IS NULL THEN 'channel_deleted'
  WHEN xch.upstream_type NOT IN ('newapi','oneapi','openrouter') THEN 'channel_unsupported'
  WHEN x.upstream_miss = 'mixed_channels' THEN 'mixed_channels'
  WHEN x.created_at > now() - interval '30 minutes' THEN 'pending'
  WHEN x.status <> 'done' AND x.upstream_miss IN ('','no_request_id','id_not_found','ambiguous','multi_round','or_no_id','or_lookup_failed','or_not_found') THEN 'failed_request'
  WHEN xch.upstream_type = 'openrouter' AND x.upstream_request_id = '' THEN 'or_no_id'
  WHEN x.upstream_miss <> '' THEN x.upstream_miss
  WHEN x.created_at < now() - interval '7 days' THEN 'expired'
  ELSE 'not_synced' END`

// covUnsupportedSQL：收益口径里“不计入匹配率”的未匹配记录（渠道不支持 / 没记渠道 / 本机处理 / 渠道已删除）。需要 revFrom 的 xch 连接。
const covUnsupportedSQL = `(x.upstream_miss = 'local' OR x.channel_id IS NULL OR xch.id IS NULL OR xch.upstream_type NOT IN ('newapi','oneapi','openrouter'))`

type covCell struct {
	ChannelID, ChannelName, Type, Model, Reason string
	Count, Consumed, Estimate, Upstream         int64
}

func (s *Server) costCoverageCells(ctx context.Context, rg revRange) ([]covCell, error) {
	rows, err := s.DB.Query(ctx, `SELECT COALESCE(x.channel_id::text,''), COALESCE(xch.name,''), COALESCE(xch.upstream_type,''), x.model_slug, `+covReasonSQL+`,
	    count(*), COALESCE(sum(x.cost_micro),0)::bigint, COALESCE(sum(`+revEstimate+`) FILTER (WHERE x.upstream_cost_micro IS NULL),0)::bigint, COALESCE(sum(x.upstream_cost_micro),0)::bigint
	  `+revFrom+` WHERE x.created_at >= $1 AND x.created_at < $2 GROUP BY 1,2,3,4,5`, rg.From, rg.To)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []covCell
	for rows.Next() {
		var c covCell
		if rows.Scan(&c.ChannelID, &c.ChannelName, &c.Type, &c.Model, &c.Reason, &c.Count, &c.Consumed, &c.Estimate, &c.Upstream) == nil {
			out = append(out, c)
		}
	}
	return out, rows.Err()
}

type covSummary struct {
	Total, Supported, Matched, Unmatched, Excluded, Unsupported, Free, Pending, Estimate int64
	Reasons                                                                              map[string]int64
}

func (x *covSummary) add(c covCell) {
	x.Total += c.Count
	if x.Reasons == nil {
		x.Reasons = map[string]int64{}
	}
	switch {
	case c.Reason == reasonMatched:
		x.Supported += c.Count
		x.Matched += c.Count
		return
	case c.Reason == reasonFree:
		x.Free += c.Count
		x.Excluded += c.Count
	case missLabel(c.Reason).Group == "excluded":
		x.Excluded += c.Count
		x.Unsupported += c.Count
		x.Estimate += c.Estimate
	default:
		x.Supported += c.Count
		x.Unmatched += c.Count
		x.Estimate += c.Estimate
		if c.Reason == reasonPending {
			x.Pending += c.Count
		}
	}
	x.Reasons[c.Reason] += c.Count
}

func (x covSummary) coverage() any {
	if x.Supported == 0 {
		return nil
	}
	return math.Round(float64(x.Matched)/float64(x.Supported)*1e4) / 1e4
}

func (x covSummary) json() map[string]any {
	return map[string]any{"total": x.Total, "supported": x.Supported, "matched": x.Matched, "unmatched": x.Unmatched, "coverage": x.coverage(),
		"excluded": x.Excluded, "unsupported": x.Unsupported, "free": x.Free, "pending": x.Pending, "unmatchedEstimateAmount": amtOf(x.Estimate)}
}

// topReasons：按条数降序的原因（不含已匹配、0 元），最多 n 个。
func (x covSummary) topReasons(n int, group string) []string {
	var keys []string
	for k := range x.Reasons {
		if k == reasonMatched || k == reasonFree || (group != "" && missLabel(k).Group != group) {
			continue
		}
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if x.Reasons[keys[i]] != x.Reasons[keys[j]] {
			return x.Reasons[keys[i]] > x.Reasons[keys[j]]
		}
		return keys[i] < keys[j]
	})
	if len(keys) > n {
		keys = keys[:n]
	}
	return keys
}

type covChan struct {
	HasToken, HasUser bool
	Last              map[string]any
	Status            string
}

func (s *Server) covChannels(ctx context.Context) map[string]covChan {
	out := map[string]covChan{}
	rows, err := s.DB.Query(ctx, `SELECT id::text, upstream_token_enc IS NOT NULL AND length(upstream_token_enc) > 0, upstream_user_id <> '', COALESCE(sync_settings->'lastCostResult','null'::jsonb), status FROM channels`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id, st string
		var c covChan
		var raw []byte
		if rows.Scan(&id, &c.HasToken, &c.HasUser, &raw, &st) == nil {
			c.Status = st
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil && m != nil {
				c.Last = map[string]any{}
				for _, k := range []string{"at", "source", "error", "note", "matched", "unmatched", "logs", "days", "reasons"} {
					if v, ok := m[k]; ok {
						c.Last[k] = v
					}
				}
			}
			out[id] = c
		}
	}
	return out
}

// suggestionFor：针对渠道配置细化建议（New API 渠道没有管理令牌 / 用户 ID 时，日志只能用渠道 Key 读）。
func suggestionFor(reason, typ string, ch covChan) string {
	sug := missLabel(reason).Suggestion
	if (typ == "newapi" || typ == "oneapi") && (!ch.HasToken || !ch.HasUser) {
		switch reason {
		case missNoLogs, missIDNotFound, missMultiRound, missLogFetchFailed, missNoRequestID, missAmbiguous:
			sug += "（该渠道没有配置管理令牌或用户 ID，目前只能用渠道 Key 读 /api/log/token：只含该 Key 自己的调用，且部分上游不开放这个接口。）"
		}
	}
	if ch.Status == "disabled" && missLabel(reason).Fixable {
		sug += "（渠道已停用，自动同步不处理停用的渠道，需手动“重新对账”。）"
	}
	return sug
}

// revenueCostCoverage：GET /platform/revenue/cost-coverage?from=&to= —— 真实耗费覆盖率：按渠道 / 模型 / 原因。
func (s *Server) revenueCostCoverage(w http.ResponseWriter, r *http.Request) {
	rg, msg := parseRevRange(r)
	if msg != "" {
		writeErr(w, http.StatusBadRequest, "request.invalid", msg)
		return
	}
	ctx := r.Context()
	cells, err := s.costCoverageCells(ctx, rg)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	chInfo := s.covChannels(ctx)
	var total covSummary
	type chAgg struct {
		id, name, typ string
		sum           covSummary
	}
	chans := map[string]*chAgg{}
	type reasonAgg struct{ count, consumed, estimate int64 }
	reasons := map[string]*reasonAgg{}
	type itemKey struct{ ch, model, reason string }
	items := map[itemKey]*covCell{}
	for _, c := range cells {
		total.add(c)
		ca := chans[c.ChannelID]
		if ca == nil {
			ca = &chAgg{id: c.ChannelID, name: c.ChannelName, typ: c.Type}
			chans[c.ChannelID] = ca
		}
		ca.sum.add(c)
		if c.Reason == reasonMatched {
			continue
		}
		ra := reasons[c.Reason]
		if ra == nil {
			ra = &reasonAgg{}
			reasons[c.Reason] = ra
		}
		ra.count += c.Count
		ra.consumed += c.Consumed
		ra.estimate += c.Estimate
		k := itemKey{c.ChannelID, c.Model, c.Reason}
		if it := items[k]; it != nil {
			it.Count += c.Count
			it.Estimate += c.Estimate
			it.Consumed += c.Consumed
		} else {
			cc := c
			items[k] = &cc
		}
	}
	rl := []map[string]any{}
	for code, a := range reasons {
		mi := missLabel(code)
		rl = append(rl, map[string]any{"reason": code, "label": i18n.For(w, mi.Label), "group": mi.Group, "count": a.count, "consumedAmount": amtOf(a.consumed),
			"estimateAmount": amtOf(a.estimate), "suggestion": mi.Suggestion, "fixable": mi.Fixable})
	}
	sort.Slice(rl, func(i, j int) bool {
		gi, gj := rl[i]["group"].(string), rl[j]["group"].(string)
		if gi != gj {
			return gi == "supported"
		}
		return rl[i]["count"].(int64) > rl[j]["count"].(int64)
	})
	cl := []map[string]any{}
	for _, a := range chans {
		info := chInfo[a.id]
		name, typ := a.name, a.typ
		if a.id == "" {
			name = "未记录渠道"
		} else if name == "" {
			name = "已删除的渠道"
		}
		rs := []map[string]any{}
		for _, code := range a.sum.topReasons(20, "") {
			rs = append(rs, map[string]any{"reason": code, "label": i18n.For(w, missLabel(code).Label), "group": missLabel(code).Group, "count": a.sum.Reasons[code]})
		}
		m := map[string]any{"channelId": a.id, "channelName": name, "upstreamType": typ, "costSupported": costSupportedType(typ),
			"canResync": a.id != "" && a.name != "", "hasAdminToken": info.HasToken, "hasUserId": info.HasUser, "status": info.Status, "lastCostResult": info.Last, "reasons": rs}
		for k, v := range a.sum.json() {
			m[k] = v
		}
		cl = append(cl, m)
	}
	sort.Slice(cl, func(i, j int) bool {
		ui, uj := cl[i]["unmatched"].(int64)+cl[i]["unsupported"].(int64), cl[j]["unmatched"].(int64)+cl[j]["unsupported"].(int64)
		if ui != uj {
			return ui > uj
		}
		return cl[i]["channelName"].(string) < cl[j]["channelName"].(string)
	})
	il := []map[string]any{}
	for _, it := range items {
		mi := missLabel(it.Reason)
		name := it.ChannelName
		if it.ChannelID == "" {
			name = "未记录渠道"
		} else if name == "" {
			name = "已删除的渠道"
		}
		il = append(il, map[string]any{"channelId": it.ChannelID, "channelName": name, "upstreamType": it.Type, "model": it.Model, "reason": it.Reason,
			"label": i18n.For(w, mi.Label), "group": mi.Group, "count": it.Count, "consumedAmount": amtOf(it.Consumed), "estimateAmount": amtOf(it.Estimate),
			"suggestion": suggestionFor(it.Reason, it.Type, chInfo[it.ChannelID]), "fixable": mi.Fixable})
	}
	sort.Slice(il, func(i, j int) bool {
		gi, gj := il[i]["group"].(string), il[j]["group"].(string)
		if gi != gj {
			return gi == "supported"
		}
		if il[i]["count"].(int64) != il[j]["count"].(int64) {
			return il[i]["count"].(int64) > il[j]["count"].(int64)
		}
		return fmt.Sprint(il[i]["channelName"], il[i]["model"]) < fmt.Sprint(il[j]["channelName"], il[j]["model"])
	})
	if len(il) > 200 {
		il = il[:200]
	}
	writeJSON(w, http.StatusOK, map[string]any{"from": rg.FromS, "to": rg.ToS, "currency": s.currencyOf(ctx), "summary": total.json(),
		"reasons": rl, "channels": cl, "items": il,
		"note": "覆盖率 = 已拿到上游实际花费的记录 ÷ 所在渠道支持读取实际花费的记录（只看本平台计费大于 0 的记录）。渠道不支持、未记录渠道、本机处理与 0 元记录单列，不计入分母。"})
}

// costCoverageSummary：总览页异常提示用的汇总。
func (s *Server) costCoverageSummary(ctx context.Context, rg revRange) (covSummary, error) {
	var x covSummary
	cells, err := s.costCoverageCells(ctx, rg)
	if err != nil {
		return x, err
	}
	for _, c := range cells {
		x.add(c)
	}
	return x, nil
}

// ---------- OpenRouter：凭 generation id 补查实际花费 ----------

const (
	orLookupBatch   = 40                     // 后台每次每个渠道最多查这么多条
	orManualMax     = 400                    // 手动“重新对账”每次最多查这么多条
	orLookupGap     = 150 * time.Millisecond // 两次查询之间的间隔（限速）
	orLookupMinAge  = 15 * time.Second       // 生成统计在请求结束后几秒才可查
	orRetryAfter    = 90 * time.Second       // 同一条记录两次查询的最小间隔
	orNotFoundAfter = time.Hour              // 超过它仍 404 记为 or_not_found
)

// orGeneration 查询 OpenRouter GET {base}/generation?id=… 的实际花费（美元）。BYOK 时加上供应商推理费。
// 返回 status：200 成功；404 统计还没生成或不属于该 Key 的账户；其它为失败。
func (s *Server) orGeneration(ctx context.Context, base, key, id string) (float64, int) {
	st, body, f := s.upstreamGET(ctx, strings.TrimRight(base, "/")+"/generation?id="+url.QueryEscape(id), map[string]string{"Authorization": "Bearer " + key})
	if f != nil {
		return 0, 0
	}
	if st != http.StatusOK {
		return 0, st
	}
	var d struct {
		Data struct {
			TotalCost             *float64 `json:"total_cost"`
			IsBYOK                bool     `json:"is_byok"`
			UpstreamInferenceCost *float64 `json:"upstream_inference_cost"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &d) != nil || d.Data.TotalCost == nil {
		return 0, http.StatusNotFound // 有响应但还没有花费字段：当作统计未生成
	}
	v := *d.Data.TotalCost
	if d.Data.IsBYOK && d.Data.UpstreamInferenceCost != nil {
		v += *d.Data.UpstreamInferenceCost
	}
	return v, http.StatusOK
}

// syncOpenRouterCosts：OpenRouter 渠道上没拿到 usage.cost 的记录（流被中断、没收到最后的 usage 块、多轮里某轮缺 cost），
// 凭记下的 generation id 逐个查 /generation，所有轮都查到才记为精确花费（与 usage.cost 同口径，costBasis=upstream 时补正）。限速、每次限量。
func (s *Server) syncOpenRouterCosts(ctx context.Context, c *chanUp, lookback time.Duration, limit int) (*costSyncResult, *apiFail) {
	cfg := s.billingCfg(ctx)
	res := &costSyncResult{At: time.Now().UTC().Format(time.RFC3339), Basis: cfg.CostBasis, Source: "openrouter_generation", Days: lookbackDays(lookback)}
	key := s.chanKey(c)
	if key == "" {
		f := fail(http.StatusBadRequest, "channel.no_key", "渠道没有可用的 Key，无法查询 OpenRouter 的 generation 花费")
		res.Error = f.Msg
		s.saveCostResult(ctx, c.ID, res)
		return res, f
	}
	rows, err := s.DB.Query(ctx,
		`SELECT id, created_at, upstream_request_id FROM usage_records
		 WHERE channel_id=$1 AND upstream_cost_micro IS NULL AND upstream_miss<>$4 AND created_at > $2 AND created_at < now() - $5::interval
		   AND (upstream_checked_at IS NULL OR upstream_checked_at < now() - $6::interval)
		 ORDER BY id DESC LIMIT $3`, c.ID, time.Now().Add(-lookback), limit, missMixed,
		fmt.Sprintf("%d seconds", int(orLookupMinAge.Seconds())), fmt.Sprintf("%d seconds", int(orRetryAfter.Seconds())))
	if err != nil {
		return nil, fail(http.StatusInternalServerError, "internal", "服务器错误")
	}
	type rec struct {
		id  int64
		at  time.Time
		ids string
	}
	var recs []rec
	for rows.Next() {
		var x rec
		if rows.Scan(&x.id, &x.at, &x.ids) == nil {
			recs = append(recs, x)
		}
	}
	rows.Close()
	res.Pending = len(recs)
	if len(recs) == 0 {
		res.Note = "没有待补查的记录（usage.cost 都已记下，或最近刚查过）"
		s.saveCostResult(ctx, c.ID, res)
		return res, nil
	}
	markup := c.Sync.Markup
	if markup <= 0 {
		markup = 1
	}
	byWhy := map[string][]int64{}
	var trueUpDelta int64
	authFailed := false
	for i, r := range recs {
		if ctx.Err() != nil {
			break
		}
		if strings.TrimSpace(r.ids) == "" {
			byWhy[missORNoID] = append(byWhy[missORNoID], r.id)
			res.addReason(missORNoID)
			continue
		}
		if authFailed {
			byWhy[missORLookupFailed] = append(byWhy[missORLookupFailed], r.id)
			res.addReason(missORLookupFailed)
			continue
		}
		total, ok, why := 0.0, true, ""
		for _, g := range strings.Split(r.ids, ",") {
			found := false
			for _, cand := range strings.Split(g, "|") {
				if cand == "" {
					continue
				}
				if i > 0 || found {
					select {
					case <-ctx.Done():
					case <-time.After(orLookupGap):
					}
				}
				v, st := s.orGeneration(ctx, c.Base, key, cand)
				if st == http.StatusOK {
					total += v
					found = true
					break
				}
				switch {
				case st == http.StatusUnauthorized || st == http.StatusForbidden:
					authFailed = true
					why = missORLookupFailed
					res.Error = fmt.Sprintf("OpenRouter 拒绝了 generation 查询（HTTP %d），请检查渠道 Key", st)
				case st == http.StatusNotFound && time.Since(r.at) > orNotFoundAfter:
					why = missORNotFound
				default:
					why = missORLookupFailed
				}
			}
			if !found {
				ok = false
				break
			}
		}
		if !ok {
			if why == "" {
				why = missORLookupFailed
			}
			byWhy[why] = append(byWhy[why], r.id)
			res.addReason(why)
			continue
		}
		um := int64(math.Round(total * cfg.UsdRate * microPerUnit))
		applied, listM, delta, tu, err := s.applyCostMatch(ctx, cfg, costMatch{RecID: r.id, Kind: "exact", ReqIDs: r.ids}, um, markup)
		if err != nil || !applied {
			continue
		}
		res.Matched++
		res.Exact++
		if tu {
			res.TrueUps++
			trueUpDelta += delta
		}
		res.UpstreamAm += amtOf(um)
		res.ListAm += amtOf(listM)
	}
	for w, ids := range byWhy {
		s.markMiss(ctx, ids, w)
	}
	res.Unmatched = res.Pending - res.Matched
	if res.Unmatched > 0 && res.Note == "" {
		res.Note = "部分记录暂未查到：OpenRouter 的生成统计可能还没生成，后台会继续重试"
	}
	res.UpstreamAm, res.ListAm, res.DeltaAm = round6(res.UpstreamAm), round6(res.ListAm), amtOf(trueUpDelta)
	if res.Matched > 0 {
		s.auditSystem(ctx, "channel.upstream_cost_sync", "channel", c.ID, res)
	}
	s.saveCostResult(ctx, c.ID, res)
	return res, nil
}
