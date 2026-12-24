package httpapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// AI 客服调用的是平台付费的模型，访客又不需要登录，所以每次回复都要先占名额再调用上游：
//   - 每人（登录用户按账号，访客按 IP）24 小时内的回复次数；
//   - 访客与登录用户各自的 24 小时总次数与总花费（分开算，访客刷满不影响登录用户）。
// 名额用完后不报错，转人工客服。

const (
	supportAIPerVisitorDefault = 40
	supportAIPerDayDefault     = 500
	supportAIBudgetDefault     = 10.0 // 计费币种单位

	supportMsgPerMin = 20 // 每人每分钟的客服消息数
)

// supportVisitor 是客服限额的计数对象。
type supportVisitor struct {
	Key   string
	Guest bool
}

func supportUserVisitor(userID string) supportVisitor { return supportVisitor{Key: userID} }

// supportGuestVisitor 按 IP 识别访客；IPv6 用户通常拿到整个 /64，按网段算。只存哈希。
func supportGuestVisitor(r *http.Request) supportVisitor {
	ip := clientIP(r)
	if a, err := netip.ParseAddr(ip); err == nil {
		if a = a.Unmap().WithZone(""); a.Is6() {
			if p, err := a.Prefix(64); err == nil {
				ip = p.String()
			}
		} else {
			ip = a.String()
		}
	}
	sum := sha256.Sum256([]byte("lxip:" + ip))
	return supportVisitor{Key: hex.EncodeToString(sum[:16]), Guest: true}
}

// allowSupportMessage 限制客服消息的频率；被拒绝时已写好响应。
func (s *Server) allowSupportMessage(w http.ResponseWriter, v supportVisitor) bool {
	ok, retry := s.limiter.allow("support_msg:"+v.Key, supportMsgPerMin)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(retry))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "请求过于频繁，请稍后再试")
	}
	return ok
}

// aiFor 报告是否由 AI 接待这类咨询者。
func (c supportSettings) aiFor(guest bool) bool {
	return c.AIEnabled && (!guest || c.GuestAIEnabled == nil || *c.GuestAIEnabled)
}

// reserveSupportAI 在调用上游之前占一个名额，返回用量记录的 id；ok=false 表示限额已用完。
// 检查与占用在同一个事务锁内完成，并发请求不会一起越过上限。
func (s *Server) reserveSupportAI(ctx context.Context, cfg supportSettings, ticketID string, v supportVisitor) (id int64, ok bool, err error) {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('support_ai_usage'))`); err != nil {
		return 0, false, err
	}
	var mine, all int
	var spent int64
	if err = tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE visitor=$1), count(*), COALESCE(sum(cost_micro),0)::bigint
		FROM support_ai_usage WHERE guest=$2 AND created_at > now() - interval '24 hours'`, v.Key, v.Guest).Scan(&mine, &all, &spent); err != nil {
		return 0, false, err
	}
	if mine >= cfg.AIDailyPerVisitor || all >= cfg.AIDailyTotal || spent >= microOf(cfg.AIDailyBudget) {
		return 0, false, nil
	}
	if err = tx.QueryRow(ctx, `INSERT INTO support_ai_usage (ticket_id, guest, visitor) VALUES ($1::uuid,$2,$3) RETURNING id`, ticketID, v.Guest, v.Key).Scan(&id); err != nil {
		return 0, false, err
	}
	return id, true, tx.Commit(ctx)
}

// supportAIRun 累计一次回复里各轮上游调用的用量。
type supportAIRun struct {
	id     int64
	slug   string
	price  modelPrice
	upc    upCollector
	used   usageCounts
	rounds int
}

// addRound 记一轮调用。上游没给用量（断开、超时）但已经有输出时按字数估算，不能当成没有花费。
func (u *supportAIRun) addRound(seen usageCounts, usageSeen bool, sent []gateway.Message, output string) {
	u.rounds++
	if !usageSeen && output != "" {
		seen = usageCounts{In: estimateTokens(sent), Out: estimateTextTokens(output)}
	}
	u.used.In += seen.In
	u.used.Out += seen.Out
	u.used.Cached += seen.Cached
	u.used.CacheWrite += seen.CacheWrite
}

func (s *Server) finishSupportAI(ctx context.Context, u *supportAIRun, status string) {
	ref := u.upc.ref()
	if _, err := s.DB.Exec(ctx, `UPDATE support_ai_usage SET model_slug=$2, channel_id=$3::uuid, upstream_model=$4, rounds=$5,
		input_tokens=$6, output_tokens=$7, cached_input_tokens=$8, cache_write_tokens=$9, cost_micro=$10, status=$11 WHERE id=$1`,
		u.id, u.slug, nullIfEmpty(ref.ChannelID), ref.Model, u.rounds,
		u.used.In, u.used.Out, u.used.Cached, u.used.CacheWrite, costMicro(u.used, u.price), status); err != nil {
		slog.Error("AI 客服用量入账失败", "id", u.id, "err", err)
	}
}
