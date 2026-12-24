package httpapi

import (
	"context"
	"errors"
	"log"
	"math/rand/v2"
	"sort"
	"sync"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/gateway"
)

// 精细路由：一个模型可以有多条路由（渠道 + 上游名 + 优先级 + 权重 + 套餐 / 组织限制）。
// 不同优先级先高后低；同一优先级内按权重加权随机；失败（网络错误、5xx、429）自动换下一条，
// 失败渠道在内存里短时熔断。

const maxRouteAttempts = 3

// routeCand 是一条可用的路由候选。
type routeCand struct {
	RouteID, ChannelID, ChannelName string
	BaseURL                         string
	Keys                            [][]byte
	Upstream                        string
	Priority, Weight                int
	InGroup                         bool // 命中路由分组且渠道属于该组（调试接口用）
	// 用途维度（见 routing_purpose.go）：Purposes 为空 = 全部用途；Managed 非空 = 由批量分流管理
	Purposes []string
	Managed  string
	// CrossPurpose：按用途筛选后，这条是“其它用途”的跨用途回退候选（用途匹配的路由全部失败后才会用到）
	CrossPurpose bool
	// UpstreamType / Extra：渠道上游类型（openai | newapi | oneapi | openrouter）与附加配置（OpenRouter 请求头、provider 偏好）
	UpstreamType string
	// Provider：渠道的上游协议（"" / openai | gemini | anthropic | vertex | azure | bedrock），见 providers.go
	Provider string
	Extra    chanExtra
	// RouteProvider：路由级 OpenRouter provider 偏好（覆盖渠道级 Extra.Provider）
	RouteProvider *orProvider
}

// ---------- 熔断 ----------

type breakerState struct {
	fails     int
	openUntil time.Time
}

// breaker：渠道连续失败 threshold 次后熔断 cooldown；熔断期间候选被排到最后（全部熔断时仍会尝试）。
type breaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	now       func() time.Time
	m         map[string]*breakerState
}

func newBreaker(threshold int, cooldown time.Duration) *breaker {
	return &breaker{threshold: threshold, cooldown: cooldown, now: time.Now, m: map[string]*breakerState{}}
}

// routeBreaker 是进程内共享的渠道熔断器：连续 3 次失败熔断 30 秒。
var routeBreaker = newBreaker(3, 30*time.Second)

func (b *breaker) open(channelID string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.m[channelID]
	return st != nil && b.now().Before(st.openUntil)
}

func (b *breaker) fail(channelID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := b.m[channelID]
	if st == nil {
		st = &breakerState{}
		b.m[channelID] = st
	}
	// 熔断期满后的第一次失败从“半开”状态重新计数到阈值
	if !st.openUntil.IsZero() && !b.now().Before(st.openUntil) {
		st.fails, st.openUntil = b.threshold-1, time.Time{}
	}
	st.fails++
	if st.fails >= b.threshold {
		st.openUntil = b.now().Add(b.cooldown)
	}
}

func (b *breaker) success(channelID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.m, channelID)
}

func (b *breaker) reset() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.m = map[string]*breakerState{}
}

// ---------- 排序 ----------

// orderRoutes：先按优先级从高到低分组；同组内按权重做不放回的加权随机；熔断中的渠道稳定地排到最后。
func orderRoutes(in []routeCand, b *breaker, rnd func() float64) []routeCand {
	groups := map[int][]routeCand{}
	var prios []int
	for _, c := range in {
		if _, ok := groups[c.Priority]; !ok {
			prios = append(prios, c.Priority)
		}
		groups[c.Priority] = append(groups[c.Priority], c)
	}
	sort.Sort(sort.Reverse(sort.IntSlice(prios)))
	var ordered []routeCand
	for _, p := range prios {
		g := groups[p]
		for len(g) > 0 {
			total := 0
			for _, c := range g {
				total += max(c.Weight, 1)
			}
			x := rnd() * float64(total)
			pick := len(g) - 1
			for i, c := range g {
				x -= float64(max(c.Weight, 1))
				if x < 0 {
					pick = i
					break
				}
			}
			ordered = append(ordered, g[pick])
			g = append(g[:pick:pick], g[pick+1:]...)
		}
	}
	if b == nil {
		return ordered
	}
	healthy, tripped := ordered[:0:0], []routeCand(nil)
	for _, c := range ordered {
		if b.open(c.ChannelID) {
			tripped = append(tripped, c)
		} else {
			healthy = append(healthy, c)
		}
	}
	return append(healthy, tripped...)
}

// resolveRoutes 返回模型对该用户 / 组织可用的路由，已按优先级与权重排好序（含熔断降级）。
// 套餐按用户当前生效的订阅（其次默认套餐）判断；之后再按路由分组过滤、覆盖优先级 / 权重（见 routegroups.go）。
func (s *Server) resolveRoutes(ctx context.Context, slug, userID, orgID string) ([]routeCand, error) {
	cands, _, err := s.resolveRoutesInfo(ctx, slug, userID, orgID)
	return cands, err
}

// resolveRoutesInfo 同 resolveRoutes，另外返回命中的路由分组（没有则 nil）。
func (s *Server) resolveRoutesInfo(ctx context.Context, slug, userID, orgID string) ([]routeCand, *groupHit, error) {
	planID := s.planIDFor(ctx, userID, orgID)
	cands, err := s.routeCandsFor(ctx, slug, planID, orgID)
	if err != nil {
		return nil, nil, err
	}
	grp := s.groupFor(ctx, userID, orgID, planID)
	return applyGroup(cands, grp, routeBreaker, rand.Float64), grp, nil
}

// routeCandsFor 读取模型对该套餐 / 组织可用的全部路由（未排序、未按分组过滤）。
func (s *Server) routeCandsFor(ctx context.Context, slug, planID, orgID string) ([]routeCand, error) {
	rows, err := s.DB.Query(ctx,
		`SELECT r.id::text, c.id::text, c.name, c.base_url, c.keys_enc, r.upstream_name, r.priority, r.weight, r.purposes, r.managed, c.upstream_type, c.extra, r.extra, c.provider
		 FROM models m JOIN model_routes r ON r.model_id=m.id JOIN channels c ON c.id=r.channel_id
		 WHERE m.slug=$3 AND m.enabled AND r.enabled AND c.status='active' AND cardinality(c.keys_enc)>0
		   AND (cardinality(r.plan_ids)=0 OR $1::uuid = ANY(r.plan_ids)) AND (cardinality(r.org_ids)=0 OR $2::uuid = ANY(r.org_ids))`,
		nullIfEmpty(planID), nullIfEmpty(orgID), slug)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var cands []routeCand
	for rows.Next() {
		var c routeCand
		var extra, rextra []byte
		if err := rows.Scan(&c.RouteID, &c.ChannelID, &c.ChannelName, &c.BaseURL, &c.Keys, &c.Upstream, &c.Priority, &c.Weight, &c.Purposes, &c.Managed, &c.UpstreamType, &extra, &rextra, &c.Provider); err != nil {
			return nil, err
		}
		c.Extra, c.RouteProvider = parseChanExtra(extra), parseRouteExtra(rextra).Provider
		cands = append(cands, c)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.fillOpenRouterDefaults(ctx, cands)
	return cands, nil
}

// openKey 从渠道的多个 Key 里随机取一个并解密。
func (s *Server) openKey(c routeCand) (string, error) {
	if len(c.Keys) == 0 {
		return "", errors.New("渠道没有可用的 Key")
	}
	return s.Vault.Open(c.Keys[rand.IntN(len(c.Keys))])
}

// ---------- 带故障转移的调用 ----------

// streamRouted 按候选顺序调用 gateway.Stream：
// 在还没有向调用方送出任何内容之前，遇到可重试的失败（网络错误、5xx、429）就换下一条，最多 maxRouteAttempts 次；
// 一旦已经开始输出，就不再切换，错误原样交给调用方。结束时关闭 out。
func (s *Server) streamRouted(ctx context.Context, cands []routeCand, mk func(c routeCand, apiKey string) gateway.Request, out chan<- gateway.Event) {
	defer close(out)
	cands = attemptPlan(cands)
	n := len(cands)
	if n == 0 {
		out <- gateway.Event{Err: errors.New("没有可用的渠道")}
		return
	}
	for i := 0; i < n; i++ {
		c := cands[i]
		if c.CrossPurpose {
			log.Printf("路由：用途匹配的路由都失败了，跨用途回退到渠道 %s（上游 %s）", c.ChannelName, c.Upstream)
		}
		key, err := s.openKey(c)
		if err != nil {
			if i == n-1 {
				out <- gateway.Event{Err: errors.New("渠道密钥无法解密")}
				return
			}
			continue
		}
		inner := make(chan gateway.Event, 16)
		go gateway.Stream(ctx, decorateRequest(mk(c, key), c), inner)
		started := false
		var failure error
		var pendingMeta *gateway.Event // 请求 ID 先扣着，这条路由真正开始输出后才交给调用方（失败换路由时丢弃）
		for e := range inner {
			e.ChannelID, e.UpstreamModel = c.ChannelID, c.Upstream // 每个事件都带上实际所用的渠道（记账与上游花费用）
			if e.IsMeta() {
				if started {
					out <- e
				} else {
					pendingMeta = &e
				}
				continue
			}
			if e.Err != nil {
				if !started {
					failure = e.Err
					continue
				}
				if gateway.CanTryNext(e.Err) && ctx.Err() == nil {
					routeBreaker.fail(c.ChannelID)
				}
				out <- e
				continue
			}
			started = true
			if pendingMeta != nil {
				out <- *pendingMeta
				pendingMeta = nil
			}
			out <- e
		}
		if pendingMeta != nil && failure == nil { // 只有请求 ID、没有任何内容的成功响应
			out <- *pendingMeta
		}
		switch {
		case failure == nil:
			if started || ctx.Err() == nil {
				routeBreaker.success(c.ChannelID)
			}
			return
		case ctx.Err() != nil || !gateway.CanTryNext(failure):
			out <- gateway.Event{Err: failure}
			return
		}
		routeBreaker.fail(c.ChannelID)
		if i == n-1 {
			out <- gateway.Event{Err: failure}
			return
		}
	}
}

// tryRoutes 对一次性请求（听写、朗读）做同样的故障转移。fn 返回的错误用 gateway.CanTryNext 判断能否换路由。
func (s *Server) tryRoutes(ctx context.Context, cands []routeCand, fn func(c routeCand, apiKey string) error) error {
	cands = attemptPlan(cands)
	n := len(cands)
	if n == 0 {
		return errors.New("没有可用的渠道")
	}
	var last error
	for i := 0; i < n; i++ {
		c := cands[i]
		key, err := s.openKey(c)
		if err != nil {
			last = errors.New("渠道密钥无法解密")
			continue
		}
		err = fn(c, key)
		if err == nil {
			routeBreaker.success(c.ChannelID)
			return nil
		}
		last = err
		if ctx.Err() != nil || !gateway.CanTryNext(err) {
			return err
		}
		routeBreaker.fail(c.ChannelID)
	}
	return last
}
