package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lunaris-ai/lunaris/server/internal/gateway"
	"github.com/lunaris-ai/lunaris/server/internal/netguard"
)

// operatorWebSearchHook 仅用于单元测试注入确定性搜索结果。
var operatorWebSearchHook func(ctx context.Context, query string) ([]searchResult, error)

// operatorChanModelsHook 仅用于单元测试注入渠道实时模型列表。
var operatorChanModelsHook func(ctx context.Context, cf *chanFull) ([]string, error)

var (
	opCooldownMu   sync.Mutex
	opSlugCooldown = map[string]time.Time{}
)

type opChanHealth struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	Provider   string  `json:"provider"`
	Priority   int     `json:"priority"`
	Reachable  bool    `json:"reachable"`
	LiveModels int     `json:"liveModels"`
	OK24h      int     `json:"ok24h"`
	Err24h     int     `json:"err24h"`
	AvgMs      int     `json:"avgMs"`
	ErrorRate  float64 `json:"errorRate"`
	Note       string  `json:"note,omitempty"`
}

type opIntelItem struct {
	Topic     string `json:"topic"`
	Summary   string `json:"summary"`
	PriceHint string `json:"priceHint,omitempty"`
	SourceURL string `json:"sourceUrl,omitempty"`
}

type researchedModelSpec struct {
	DisplayName     string   `json:"displayName"`
	ContextWindow   int      `json:"contextWindow"`
	MaxOutput       int      `json:"maxOutput"`
	Capabilities    []string `json:"capabilities"`
	PriceInputUSD   float64  `json:"priceInputUsd"`
	PriceOutputUSD  float64  `json:"priceOutputUsd"`
	PricePerCallUSD float64  `json:"pricePerCallUsd"`
	RecommendedTier string   `json:"recommendedTier"`
	Featured        bool     `json:"featured"`
	Summary         string   `json:"summary"`
}

type opScanState struct {
	Channels      []opChanHealth
	LiveByChan    map[string]map[string]bool // channelID -> set of live upstream names (仅成功拉取的渠道)
	LiveOrder     []*chanFull                // 按 priority DESC 排好序的活跃渠道
	LiveLists     map[string][]string        // channelID -> ordered live upstream names
	ChanPrio      map[string]int
	ChanWeight    map[string]int
	ResearchCache map[string]*researchedModelSpec
	SearchBudget  int
	Researched    int
	Intel         []opIntelItem
	LLMSource     string
}

// operatorWebSearch 优先使用平台配置的搜索引擎（Tavily/SearXNG/Brave），未配置或失败时自动回退到内置 DuckDuckGo HTML 公开检索。
func (s *Server) operatorWebSearch(ctx context.Context, query string) ([]searchResult, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("empty query")
	}
	if operatorWebSearchHook != nil {
		return operatorWebSearchHook(ctx, q)
	}
	if s.searchConfigured(ctx) {
		if res, err := s.search(ctx, q); err == nil && len(res) > 0 {
			return res, nil
		}
	}
	return s.duckduckgoHTMLSearch(ctx, q)
}

var (
	ddgAnchorRe  = regexp.MustCompile(`(?is)<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]+)"[^>]*>(.*?)</a>`)
	ddgSnippetRe = regexp.MustCompile(`(?is)<(?:a|div|span)[^>]*class="[^"]*result__snippet[^"]*"[^>]*>(.*?)</(?:a|div|span)>`)
	opHTMLTagRe  = regexp.MustCompile(`<[^>]+>`)
	wsCollapseRe = regexp.MustCompile(`\s+`)
)

func stripHTMLText(raw string) string {
	s := opHTMLTagRe.ReplaceAllString(raw, " ")
	s = html.UnescapeString(s)
	return strings.TrimSpace(wsCollapseRe.ReplaceAllString(s, " "))
}

func unwrapDDGURL(raw string) string {
	raw = html.UnescapeString(strings.TrimSpace(raw))
	if u, err := url.Parse(raw); err == nil {
		if target := u.Query().Get("uddg"); target != "" {
			return target
		}
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	return raw
}

func (s *Server) duckduckgoHTMLSearch(ctx context.Context, query string) ([]searchResult, error) {
	callCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	endpoint := "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(query)
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; LunarisOperator/2.0)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml")
	resp, err := netguard.Client(12*time.Second, s.AllowPrivateNet).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("duckduckgo status %d", resp.StatusCode)
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	body := string(raw)
	anchors := ddgAnchorRe.FindAllStringSubmatch(body, 8)
	snippets := ddgSnippetRe.FindAllStringSubmatch(body, 8)
	out := make([]searchResult, 0, len(anchors))
	for i, m := range anchors {
		title := stripHTMLText(m[2])
		link := unwrapDDGURL(m[1])
		snip := ""
		if i < len(snippets) {
			snip = stripHTMLText(snippets[i][1])
		}
		if title == "" || link == "" {
			continue
		}
		out = append(out, searchResult{
			Title:   trunc(title, 140),
			URL:     link,
			Snippet: trunc(snip, 420),
		})
		if len(out) >= 5 {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("no web search results")
	}
	return out, nil
}

// operatorCallLLM 统一执行运营 AI 推理：
//   - internal://platform 模式：优先走配置的 LUNARIS_OPS_AI_MODEL（如 gemini-4-helium），临时限流自动退避重试；
//     若主运营模型仍受上游突发限流（如 Vertex 429），自动无感降级到平台健康聊天模型，保证每日巡检与调研不中断。
//   - 外部 HTTP 模式：保持与原有协议 100% 一致。
func (s *Server) operatorCallLLM(ctx context.Context, systemPrompt, userPrompt string, maxTokens int) (string, string, error) {
	if maxTokens <= 0 {
		maxTokens = 1024
	}
	rawURL := strings.TrimSpace(os.Getenv("LUNARIS_OPS_AI_URL"))
	model := strings.TrimSpace(os.Getenv("LUNARIS_OPS_AI_MODEL"))
	if model == "" || rawURL == "" {
		return "", "", errors.New("operator model not configured")
	}
	if !strings.HasPrefix(rawURL, "internal://") {
		body, _ := json.Marshal(map[string]any{"model": model, "messages": []map[string]string{
			{"role": "system", "content": systemPrompt},
			{"role": "user", "content": userPrompt},
		}})
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(callCtx, "POST", rawURL, bytes.NewReader(body))
		if err != nil {
			return "", "", err
		}
		req.Header.Set("Content-Type", "application/json")
		if key := os.Getenv("LUNARIS_OPS_AI_KEY"); key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		cl := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		resp, err := cl.Do(req)
		if err != nil {
			return "", "", err
		}
		defer resp.Body.Close()
		var answer struct {
			Choices []struct{ Message struct{ Content string } }
		}
		if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&answer) != nil || len(answer.Choices) == 0 {
			return "", "", errors.New("invalid decision")
		}
		return answer.Choices[0].Message.Content, model, nil
	}

	trySlugs := []string{model}
	if s.DB != nil {
		// 仅当主运营模型临时失败时，才依次尝试平台内健康的默认聊天/轻量模型作为容灾
		var defRaw []byte
		if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='defaults'`).Scan(&defRaw) == nil {
			var dm map[string]string
			if json.Unmarshal(defRaw, &dm) == nil {
				for _, k := range []string{"summary", "chat", "title"} {
					if sl := strings.TrimSpace(dm[k]); sl != "" && !slices.Contains(trySlugs, sl) {
						trySlugs = append(trySlugs, sl)
					}
				}
			}
		}
		for _, extra := range []string{"gpt-6.2-sol", "gpt-4.1-mini", "deepseek-v4-pro-0813"} {
			if !slices.Contains(trySlugs, extra) {
				trySlugs = append(trySlugs, extra)
			}
		}
	}
	// 按单模型冷却表把近期失败/限流/超时的模型排到末尾，确保同轮及近期调用直接命中健康高速模型
	now := time.Now()
	opCooldownMu.Lock()
	var fresh, cooled []string
	for _, sl := range trySlugs {
		if until, ok := opSlugCooldown[sl]; ok && now.Before(until) {
			cooled = append(cooled, sl)
		} else {
			fresh = append(fresh, sl)
		}
	}
	opCooldownMu.Unlock()
	ordered := append(fresh, cooled...)
	var lastErr error
	for _, slug := range ordered {
		cands, err := s.routeCandsFor(ctx, slug, "", "")
		if err != nil || len(cands) == 0 {
			continue
		}
		cands = orderRoutes(cands, routeBreaker, rand.Float64)
		callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		outCh := make(chan gateway.Event, 32)
		var buf strings.Builder
		var streamErr error
		go s.streamRouted(callCtx, cands, func(c routeCand, apiKey string) gateway.Request {
			return gateway.Request{
				BaseURL:   c.BaseURL,
				APIKey:    apiKey,
				Model:     c.Upstream,
				MaxTokens: maxTokens,
				Messages: []gateway.Message{
					{Role: "system", Content: systemPrompt},
					{Role: "user", Content: userPrompt},
				},
			}
		}, outCh)
		for ev := range outCh {
			if ev.Text != "" {
				buf.WriteString(ev.Text)
			}
			if ev.Err != nil {
				streamErr = ev.Err
			}
		}
		cancel()
		if streamErr == nil && strings.TrimSpace(buf.String()) != "" {
			src := slug
			if slug != model {
				src = "fallback:" + slug
			}
			return buf.String(), src, nil
		}
		slog.Warn("operator.llm_attempt_failed", "slug", slug, "err", streamErr, "outLen", buf.Len())
		lastErr = streamErr
		opCooldownMu.Lock()
		opSlugCooldown[slug] = time.Now().Add(5 * time.Minute)
		opCooldownMu.Unlock()
	}
	if lastErr == nil {
		lastErr = errors.New("operator model failed")
	}
	return "", "", lastErr
}

func clampResearchedSpec(modelID string, sp *researchedModelSpec) *researchedModelSpec {
	if sp == nil {
		return nil
	}
	sp.DisplayName = strings.TrimSpace(sp.DisplayName)
	if sp.DisplayName == "" || len([]rune(sp.DisplayName)) > 80 {
		sp.DisplayName = prettifyModelDisplayName(modelID)
	}
	if sp.ContextWindow < 4096 || sp.ContextWindow > 2000000 {
		sp.ContextWindow = 128000
	}
	if sp.MaxOutput < 1024 || sp.MaxOutput > 200000 {
		sp.MaxOutput = 16384
	}
	if sp.PriceInputUSD < 0 || sp.PriceInputUSD > 500 || math.IsNaN(sp.PriceInputUSD) {
		sp.PriceInputUSD = 0
	}
	if sp.PriceOutputUSD < 0 || sp.PriceOutputUSD > 1000 || math.IsNaN(sp.PriceOutputUSD) {
		sp.PriceOutputUSD = 0
	}
	if sp.PricePerCallUSD < 0 || sp.PricePerCallUSD > 50 || math.IsNaN(sp.PricePerCallUSD) {
		sp.PricePerCallUSD = 0
	}
	validCaps := map[string]bool{
		"chat": true, "vision": true, "tools": true, "reasoning": true,
		"image_gen": true, "audio_in": true, "audio_out": true, "embeddings": true,
	}
	cleanCaps := []string{}
	for _, c := range sp.Capabilities {
		c = strings.ToLower(strings.TrimSpace(c))
		if validCaps[c] && !slices.Contains(cleanCaps, c) {
			cleanCaps = append(cleanCaps, c)
		}
	}
	if len(cleanCaps) == 0 {
		cleanCaps = []string{"chat", "tools"}
	}
	sp.Capabilities = cleanCaps
	switch strings.ToLower(strings.TrimSpace(sp.RecommendedTier)) {
	case "free", "plus", "pro", "max":
		sp.RecommendedTier = strings.ToLower(strings.TrimSpace(sp.RecommendedTier))
	default:
		sp.RecommendedTier = recommendModelTier(modelID, cleanCaps, sp.PriceInputUSD, sp.PriceOutputUSD)
	}
	sp.Summary = trunc(sp.Summary, 240)
	return sp
}

func prettifyModelDisplayName(slug string) string {
	s := strings.TrimSpace(slug)
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	parts := strings.Split(s, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		lo := strings.ToLower(p)
		switch lo {
		case "gpt", "glm", "ai", "asr", "tts", "vl", "hd", "xl":
			parts[i] = strings.ToUpper(lo)
		default:
			if lo[0] >= 'a' && lo[0] <= 'z' {
				parts[i] = strings.ToUpper(lo[:1]) + lo[1:]
			}
		}
	}
	return strings.Join(parts, " ")
}

func recommendModelTier(slug string, caps []string, priceInUSD, priceOutUSD float64) string {
	if slices.ContainsFunc(caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) }) {
		return inferMinTier(slug, caps)
	}
	if priceInUSD > 0 || priceOutUSD > 0 {
		switch {
		case priceInUSD <= 0.6 && priceOutUSD <= 2.5:
			return "free"
		case priceInUSD <= 3.5 && priceOutUSD <= 16:
			return "plus"
		case priceInUSD <= 18 && priceOutUSD <= 80:
			return "pro"
		default:
			return "max"
		}
	}
	return inferMinTier(slug, caps)
}

const operatorResearchPrompt = `You are a technical pricing & model catalog analyst for an AI SaaS platform.
Given a model identifier and live web search snippets, extract verified facts and return ONLY one JSON object:
{
  "displayName": "Official human-readable name",
  "contextWindow": 128000,
  "maxOutput": 16384,
  "capabilities": ["chat","tools","vision","reasoning"],
  "priceInputUsd": 0,
  "priceOutputUsd": 0,
  "pricePerCallUsd": 0,
  "recommendedTier": "free|plus|pro|max",
  "featured": false,
  "summary": "Brief Chinese summary (<= 80 chars) of release & positioning"
}
Rules:
- priceInputUsd / priceOutputUsd are official API USD per 1 million tokens. Set 0 if genuinely unknown.
- For image generation models include "image_gen" in capabilities and put per-image USD cost in pricePerCallUsd.
- recommendedTier: free (budget/mini/flash <=$0.6/M), plus (mid <=$3.5/M), pro (flagship <=$18/M), max (ultra >$18/M).
- Output strictly valid JSON, no markdown prose.`

func (s *Server) researchModelSpec(ctx context.Context, query string) (*researchedModelSpec, []searchResult, string, error) {
	results, err := s.operatorWebSearch(ctx, query+" AI model API pricing context window")
	if err != nil {
		return nil, nil, "", err
	}
	var sb strings.Builder
	for i, r := range results {
		fmt.Fprintf(&sb, "[%d] %s\nURL: %s\n%s\n\n", i+1, r.Title, r.URL, r.Snippet)
	}
	prompt := fmt.Sprintf("Model / Query: %s\n\nLive Web Search Results:\n%s", query, sb.String())
	raw, src, err := s.operatorCallLLM(ctx, operatorResearchPrompt, prompt, 700)
	if err != nil {
		return nil, results, src, err
	}
	var spec researchedModelSpec
	if json.Unmarshal(extractOperatorJSON(raw), &spec) != nil {
		return nil, results, src, errors.New("research json parse failed")
	}
	return clampResearchedSpec(query, &spec), results, src, nil
}

const operatorIntelPrompt = `You summarize live AI model release & API pricing news for a platform administrator.
Return ONLY JSON: {"items":[{"topic":"Vendor / Model","summary":"中文简报(<=60字)","priceHint":"如 $2.5/$15 per 1M","sourceUrl":"https://..."}]}
Return at most 3 high-signal items from the snippets. No fabrication.`

func (s *Server) researchMarketIntel(ctx context.Context, brief string) ([]opIntelItem, string) {
	q := "new AI LLM model release official API pricing OpenAI Anthropic Gemini DeepSeek 2026"
	if b := strings.TrimSpace(brief); b != "" && strings.Contains(strings.ToLower(b), "关注") {
		q = "latest AI LLM model release API pricing 2026"
	}
	results, err := s.operatorWebSearch(ctx, q)
	if err != nil || len(results) == 0 {
		return nil, ""
	}
	var sb strings.Builder
	for i, r := range results {
		fmt.Fprintf(&sb, "[%d] %s\nURL: %s\n%s\n\n", i+1, r.Title, r.URL, r.Snippet)
	}
	raw, src, err := s.operatorCallLLM(ctx, operatorIntelPrompt, sb.String(), 600)
	if err != nil {
		return nil, src
	}
	var wrap struct {
		Items []opIntelItem `json:"items"`
	}
	if json.Unmarshal(extractOperatorJSON(raw), &wrap) != nil {
		return nil, src
	}
	if len(wrap.Items) > 3 {
		wrap.Items = wrap.Items[:3]
	}
	for i := range wrap.Items {
		wrap.Items[i].Topic = trunc(wrap.Items[i].Topic, 60)
		wrap.Items[i].Summary = trunc(wrap.Items[i].Summary, 140)
		wrap.Items[i].PriceHint = trunc(wrap.Items[i].PriceHint, 40)
	}
	return wrap.Items, src
}

// scanActiveChannels 并发扫描全部活跃渠道的实时模型列表与过去 24h 健康统计。
func (s *Server) scanActiveChannels(ctx context.Context, needLiveFetch bool) *opScanState {
	st := &opScanState{
		LiveByChan:    map[string]map[string]bool{},
		LiveLists:     map[string][]string{},
		ChanPrio:      map[string]int{},
		ChanWeight:    map[string]int{},
		ResearchCache: map[string]*researchedModelSpec{},
		SearchBudget:  3,
	}
	if s.DB == nil {
		return st
	}
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, base_url, provider, upstream_type, keys_enc, extra, priority, weight
		FROM channels WHERE status='active' ORDER BY priority DESC, created_at ASC`)
	if err != nil {
		return st
	}
	type chanRec struct {
		cf     chanFull
		prio   int
		weight int
	}
	var chans []chanRec
	for rows.Next() {
		var rec chanRec
		var extra []byte
		if rows.Scan(&rec.cf.ID, &rec.cf.Name, &rec.cf.Base, &rec.cf.Provider, &rec.cf.UpType, &rec.cf.Keys, &extra, &rec.prio, &rec.weight) == nil {
			rec.cf.Extra = parseChanExtra(extra)
			st.ChanPrio[rec.cf.ID] = rec.prio
			st.ChanWeight[rec.cf.ID] = max(1, rec.weight)
			chans = append(chans, rec)
		}
	}
	rows.Close()

	// 24h 渠道成功率 & 延迟统计
	type stats24 struct{ ok, errCnt, avgMs int }
	statMap := map[string]stats24{}
	if srows, err := s.DB.Query(ctx, `SELECT channel_id::text,
		count(*) FILTER (WHERE status='done'),
		count(*) FILTER (WHERE status<>'done'),
		coalesce(avg(latency_ms)::int, 0)
		FROM usage_records WHERE channel_id IS NOT NULL AND created_at > now() - interval '24 hours'
		GROUP BY channel_id`); err == nil {
		for srows.Next() {
			var cid string
			var st24 stats24
			if srows.Scan(&cid, &st24.ok, &st24.errCnt, &st24.avgMs) == nil {
				statMap[cid] = st24
			}
		}
		srows.Close()
	}

	results := make([]opChanHealth, len(chans))
	liveLists := make([][]string, len(chans))
	var wg sync.WaitGroup
	for i := range chans {
		rec := chans[i]
		st.LiveOrder = append(st.LiveOrder, &chans[i].cf)
		wg.Add(1)
		go func(idx int, r chanRec) {
			defer wg.Done()
			h := opChanHealth{
				ID:       r.cf.ID,
				Name:     r.cf.Name,
				Provider: r.cf.Provider,
				Priority: r.prio,
			}
			if s24, ok := statMap[r.cf.ID]; ok {
				h.OK24h, h.Err24h, h.AvgMs = s24.ok, s24.errCnt, s24.avgMs
				if tot := s24.ok + s24.errCnt; tot > 0 {
					h.ErrorRate = math.Round(float64(s24.errCnt)/float64(tot)*1000) / 10
				}
			}
			if !needLiveFetch {
				h.Reachable = len(r.cf.Keys) > 0
				results[idx] = h
				return
			}
			var names []string
			var ferr error
			if operatorChanModelsHook != nil {
				names, ferr = operatorChanModelsHook(ctx, &r.cf)
			} else {
				key, kerr := s.firstKey(&r.cf)
				if kerr != nil {
					ferr = errors.New("无可用密钥")
				} else {
					fctx, cancel := context.WithTimeout(ctx, 12*time.Second)
					names, ferr = s.listProviderModels(fctx, &r.cf, key)
					cancel()
				}
			}
			if ferr != nil {
				// Vertex AI 等按固定端点提供模型的渠道不支持 OpenAI /models 列表，不视为宕机
				if strings.Contains(strings.ToLower(r.cf.Base), "aiplatform.googleapis.com") || r.cf.Provider == "google" {
					h.Reachable = true
					h.Note = "静态端点渠道"
				} else {
					h.Reachable = false
					h.Note = trunc(ferr.Error(), 80)
				}
			} else {
				h.Reachable = true
				h.LiveModels = len(names)
				liveLists[idx] = names
			}
			if h.ErrorRate >= 35 && (h.OK24h+h.Err24h) >= 5 {
				if h.Note != "" {
					h.Note += " · "
				}
				h.Note += fmt.Sprintf("24h 异常率 %.1f%%", h.ErrorRate)
			}
			results[idx] = h
		}(i, rec)
	}
	wg.Wait()

	st.Channels = results
	for i, names := range liveLists {
		if len(names) > 0 {
			cid := chans[i].cf.ID
			st.LiveLists[cid] = names
			set := make(map[string]bool, len(names))
			for _, n := range names {
				set[n] = true
			}
			st.LiveByChan[cid] = set
		}
	}
	return st
}

func normModelKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if idx := strings.LastIndex(s, "/"); idx >= 0 {
		s = s[idx+1:]
	}
	s = strings.TrimPrefix(s, "models/")
	return s
}

func isValidDiscoveredModelName(name string) bool {
	n := strings.TrimSpace(name)
	if n == "" || len([]rune(n)) > 100 || strings.ContainsAny(n, " \t\r\n") {
		return false
	}
	lo := strings.ToLower(n)
	for _, skip := range []string{"moderation", "babbage", "davinci-002", "curie", "ada-002"} {
		if strings.Contains(lo, skip) {
			return false
		}
	}
	return true
}

// buildAutonomyChoices 为 discover / scope / picker / research 生成安全候选动作。
func (s *Server) buildAutonomyChoices(ctx context.Context, p operatorPolicy, t *priceTable, b billingCfg, scan *opScanState) ([]opChoice, error) {
	var all []opChoice
	add := func(c opChoice) {
		all = append(all, c)
	}

	// 读取现有模型与路由快照
	type dbModel struct {
		ID           string
		Slug         string
		DisplayName  string
		Upstream     string
		Enabled      bool
		MinTier      string
		PriceIn      float64
		PriceOut     float64
		PricePerCall float64
		Caps         []string
		Featured     bool
	}
	models := []dbModel{}
	bySlug := map[string]*dbModel{}
	byNorm := map[string]*dbModel{}
	byID := map[string]*dbModel{}
	if rows, err := s.DB.Query(ctx, `SELECT id::text, slug, display_name, upstream_name, enabled, min_tier,
		price_input_per_m::float8, price_output_per_m::float8, price_per_call::float8, capabilities, featured
		FROM models ORDER BY slug`); err == nil {
		for rows.Next() {
			var m dbModel
			if rows.Scan(&m.ID, &m.Slug, &m.DisplayName, &m.Upstream, &m.Enabled, &m.MinTier,
				&m.PriceIn, &m.PriceOut, &m.PricePerCall, &m.Caps, &m.Featured) == nil {
				models = append(models, m)
			}
		}
		rows.Close()
	}
	for i := range models {
		m := &models[i]
		bySlug[m.Slug] = m
		byNorm[normModelKey(m.Slug)] = m
		byID[m.ID] = m
	}

	// 模型已有的活跃路由：modelID -> channelID -> upstreamName
	modelRoutes := map[string]map[string]string{}
	activeRouted := map[string]bool{}
	if rows, err := s.DB.Query(ctx, `SELECT r.model_id::text, r.channel_id::text, r.upstream_name, (r.enabled AND c.status='active' AND cardinality(c.keys_enc)>0)
		FROM model_routes r JOIN channels c ON c.id=r.channel_id`); err == nil {
		for rows.Next() {
			var mid, cid, up string
			var usable bool
			if rows.Scan(&mid, &cid, &up, &usable) == nil {
				if modelRoutes[mid] == nil {
					modelRoutes[mid] = map[string]string{}
				}
				modelRoutes[mid][cid] = up
				if usable {
					activeRouted[mid] = true
				}
			}
		}
		rows.Close()
	}

	// 近期已操作目标去重集合（24h 内不重复提交同一目标）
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

	mul := b.UsdRate * (1 + float64(p.Markup)/100)
	if mul <= 0 {
		mul = 1
	}

	// --- 1. discover: 渠道主备路由补齐 + 新模型发现（必要时联网研究参数与定价）---
	if p.Grants["discover"] && scan != nil {
		videoOK := s.videoEnabled(ctx)
		// 1a) 为已有启用模型补齐其他活跃渠道的主备故障转移路由
		routeAdded := 0
		for _, cf := range scan.LiveOrder {
			live := scan.LiveLists[cf.ID]
			for _, up := range live {
				nk := normModelKey(up)
				existing := bySlug[up]
				if existing == nil {
					existing = byNorm[nk]
				}
				if existing == nil {
					continue
				}
				if modelRoutes[existing.ID] != nil && modelRoutes[existing.ID][cf.ID] != "" {
					continue
				}
				tgt := "route:" + existing.ID + ":" + cf.ID
				if recentTargets[tgt] {
					continue
				}
				add(opChoice{
					Kind:   "route_add",
					Target: tgt,
					Label:  fmt.Sprintf("%s ← %s (%s)", existing.Slug, cf.Name, up),
					Meta: map[string]any{
						"modelId":      existing.ID,
						"slug":         existing.Slug,
						"channelId":    cf.ID,
						"channelName":  cf.Name,
						"upstreamName": up,
						"priority":     scan.ChanPrio[cf.ID],
						"weight":       scan.ChanWeight[cf.ID],
					},
				})
				routeAdded++
				if routeAdded >= 12 {
					break
				}
			}
			if routeAdded >= 12 {
				break
			}
		}

		// 1b) 汇总所有活跃渠道中尚未入库的新模型（跨渠道合并，自动按渠道优先级生成主备链）
		type candNew struct {
			Slug     string
			Channels []map[string]any
		}
		newOrder := []string{}
		newMap := map[string]*candNew{}
		for _, cf := range scan.LiveOrder {
			for _, up := range scan.LiveLists[cf.ID] {
				if !isValidDiscoveredModelName(up) {
					continue
				}
				nk := normModelKey(up)
				if bySlug[up] != nil || byNorm[nk] != nil {
					continue
				}
				if pr := matchPreset(up); pr != nil && pr.kind() == "video_gen" && !videoOK {
					continue
				}
				cn := newMap[nk]
				if cn == nil {
					cn = &candNew{Slug: nk}
					newMap[nk] = cn
					newOrder = append(newOrder, nk)
				}
				cn.Channels = append(cn.Channels, map[string]any{
					"channelId":    cf.ID,
					"channelName":  cf.Name,
					"upstreamName": up,
					"priority":     scan.ChanPrio[cf.ID],
					"weight":       scan.ChanWeight[cf.ID],
				})
			}
		}
		// 优先挑选多渠道支持或最新版本号的新模型，单轮最多评估 10 个候选
		sort.SliceStable(newOrder, func(i, j int) bool {
			ci, cj := newMap[newOrder[i]], newMap[newOrder[j]]
			if len(ci.Channels) != len(cj.Channels) {
				return len(ci.Channels) > len(cj.Channels)
			}
			return pickerNewer(ci.Slug, ci.Slug, cj.Slug, cj.Slug)
		})
		if len(newOrder) > 10 {
			newOrder = newOrder[:10]
		}

		for _, nk := range newOrder {
			cn := newMap[nk]
			tgt := "new:" + cn.Slug
			if recentTargets[tgt] {
				continue
			}
			firstUp, _ := cn.Channels[0]["upstreamName"].(string)
			pr := matchPreset(firstUp)
			disp := prettifyModelDisplayName(cn.Slug)
			ctxWin, maxOut := 128000, 16384
			caps := []string{"chat", "tools"}
			var inUSD, outUSD, callUSD float64
			var tier string
			summary := ""
			source := "preset"
			if pr != nil {
				if pr.ContextWindow > 0 {
					ctxWin = pr.ContextWindow
				}
				if pr.MaxOutput > 0 {
					maxOut = pr.MaxOutput
				}
				if len(pr.Capabilities) > 0 {
					caps = slices.Clone(pr.Capabilities)
				}
			}
			if t != nil {
				if rate, ok := t.Prices[cn.Slug]; ok && (rate.In > 0 || rate.Out > 0) {
					inUSD, outUSD = rate.In, rate.Out
					source = "official_table"
				} else if rate, ok := t.Prices[firstUp]; ok && (rate.In > 0 || rate.Out > 0) {
					inUSD, outUSD = rate.In, rate.Out
					source = "official_table"
				}
			}
			// 若预设或官方价缺失，且开启了联网调研权限，立即执行实时联网搜索补全规格与定价！
			if (inUSD == 0 && outUSD == 0 && callUSD == 0) && p.Grants["research"] && scan.SearchBudget > 0 && operatorReady() {
				scan.SearchBudget--
				if sp, _, llmSrc, rerr := s.researchModelSpec(ctx, cn.Slug); rerr == nil && sp != nil {
					scan.ResearchCache[cn.Slug] = sp
					scan.Researched++
					if llmSrc != "" && scan.LLMSource == "" {
						scan.LLMSource = llmSrc
					}
					disp = sp.DisplayName
					ctxWin = sp.ContextWindow
					maxOut = sp.MaxOutput
					caps = sp.Capabilities
					inUSD, outUSD, callUSD = sp.PriceInputUSD, sp.PriceOutputUSD, sp.PricePerCallUSD
					tier = sp.RecommendedTier
					summary = sp.Summary
					source = "web_research"
				}
			}
			if tier == "" {
				tier = recommendModelTier(cn.Slug, caps, inUSD, outUSD)
			}
			inPrice := round6(inUSD * mul)
			outPrice := round6(outUSD * mul)
			callPrice := round6(callUSD * mul)
			isNonChat := slices.ContainsFunc(caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) })
			autoEnable := !isNonChat && (b.Disabled || inPrice > 0 || outPrice > 0 || callPrice > 0)
			add(opChoice{
				Kind:      "discover",
				Target:    tgt,
				Label:     fmt.Sprintf("%s (%s)", disp, cn.Slug),
				After:     inPrice,
				NewOutput: outPrice,
				Meta: map[string]any{
					"slug":          cn.Slug,
					"displayName":   disp,
					"contextWindow": ctxWin,
					"maxOutput":     maxOut,
					"capabilities":  caps,
					"minTier":       tier,
					"pricePerCall":  callPrice,
					"enabled":       autoEnable,
					"channels":      cn.Channels,
					"source":        source,
					"summary":       summary,
				},
			})
		}
	}

	// --- 2. scope: 首次定价 + 适用套餐档位对齐 + 无可用路由/已下线模型治理 ---
	if p.Grants["scope"] {
		tierCount, scopeCount := 0, 0
		for i := range models {
			m := &models[i]
			isNonChat := slices.ContainsFunc(m.Caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) })
			// 2a) 零定价聊天模型自动补齐首次定价（先查官方价表，缺失则联网搜索）
			if !isNonChat && m.PricePerCall == 0 && m.PriceIn == 0 && m.PriceOut == 0 && !recentTargets["init:"+m.ID] {
				var inUSD, outUSD float64
				src := "official_table"
				if t != nil {
					if rate, ok := t.Prices[m.Slug]; ok && rate.In > 0 && rate.Out > 0 {
						inUSD, outUSD = rate.In, rate.Out
					}
				}
				if (inUSD == 0 || outUSD == 0) && p.Grants["research"] && scan != nil && scan.SearchBudget > 0 && operatorReady() {
					scan.SearchBudget--
					if sp, _, llmSrc, rerr := s.researchModelSpec(ctx, m.Slug); rerr == nil && sp != nil && sp.PriceInputUSD > 0 && sp.PriceOutputUSD > 0 {
						scan.Researched++
						if llmSrc != "" && scan.LLMSource == "" {
							scan.LLMSource = llmSrc
						}
						inUSD, outUSD = sp.PriceInputUSD, sp.PriceOutputUSD
						src = "web_research"
					}
				}
				if inUSD > 0 && outUSD > 0 {
					add(opChoice{
						Kind:      "init_price",
						Target:    "init:" + m.ID,
						Label:     m.Slug,
						Before:    0,
						After:     round6(inUSD * mul),
						Output:    0,
						NewOutput: round6(outUSD * mul),
						Meta:      map[string]any{"modelId": m.ID, "slug": m.Slug, "source": src},
					})
				}
			}

			// 2b) 生命周期治理：已启用但完全无活跃可用路由 → 提议下线；若已停用但重新拥有可用路由且已定价（且不在非聊天预设中）→ 提议恢复
			if m.Enabled && !activeRouted[m.ID] && !recentTargets["retire:"+m.ID] && scopeCount < 8 {
				add(opChoice{
					Kind:   "retire",
					Target: "retire:" + m.ID,
					Label:  m.Slug + "（无可用活跃路由）",
					Meta:   map[string]any{"modelId": m.ID, "slug": m.Slug, "reason": "no_active_route"},
				})
				scopeCount++
				continue
			}
			if !m.Enabled && !isNonChat && activeRouted[m.ID] && (b.Disabled || m.PriceIn > 0 || m.PriceOut > 0) && !recentTargets["revive:"+m.ID] && scopeCount < 8 {
				// 若进行了实时上游扫描，确认至少一条活跃渠道确实提供该模型才提议恢复
				liveOK := scan == nil || len(scan.LiveByChan) == 0
				if !liveOK {
					for cid, up := range modelRoutes[m.ID] {
						if set := scan.LiveByChan[cid]; set == nil || set[up] {
							liveOK = true
							break
						}
					}
				}
				if liveOK {
					add(opChoice{
						Kind:   "revive",
						Target: "revive:" + m.ID,
						Label:  m.Slug + "（上游路由已恢复且已定价）",
						Meta:   map[string]any{"modelId": m.ID, "slug": m.Slug, "reason": "route_recovered"},
					})
					scopeCount++
					continue
				}
			}

			// 2c) 适用套餐档位（min_tier）对齐：仅对活跃已定价聊天模型检查明显错配
			if m.Enabled && !isNonChat && activeRouted[m.ID] && (m.PriceIn > 0 || m.PriceOut > 0) && tierCount < 6 && !recentTargets["tier:"+m.ID] {
				inUSD := m.PriceIn / mul
				outUSD := m.PriceOut / mul
				wantTier := recommendModelTier(m.Slug, m.Caps, inUSD, outUSD)
				if wantTier != "" && wantTier != m.MinTier {
					add(opChoice{
						Kind:   "tier",
						Target: "tier:" + m.ID,
						Label:  fmt.Sprintf("%s (%s → %s)", m.Slug, m.MinTier, wantTier),
						Meta:   map[string]any{"modelId": m.ID, "slug": m.Slug, "fromTier": m.MinTier, "toTier": wantTier},
					})
					tierCount++
				}
			}
		}
	}

	// --- 3. picker: 模型选择器精选列表维护 + 失效默认模型修复 ---
	if p.Grants["picker"] {
		// 3a) 检查 settings.defaults 是否有失效/已停用/无路由模型
		var defRaw []byte
		if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='defaults'`).Scan(&defRaw) == nil {
			var dm map[string]string
			if json.Unmarshal(defRaw, &dm) == nil {
				for _, slot := range []string{"chat", "title", "summary", "image", "transcribe", "speech"} {
					cur := strings.TrimSpace(dm[slot])
					if cur == "" {
						continue
					}
					cm := bySlug[cur]
					if cm != nil && cm.Enabled && activeRouted[cm.ID] {
						continue
					}
					tgt := "default:" + slot
					if recentTargets[tgt] {
						continue
					}
					rep := pickHealthyDefaultForSlot(slot, models, activeRouted)
					if rep != "" && rep != cur {
						add(opChoice{
							Kind:   "default_fix",
							Target: tgt,
							Label:  fmt.Sprintf("默认 %s：%s → %s", slot, cur, rep),
							Meta:   map[string]any{"slot": slot, "from": cur, "to": rep},
						})
					}
				}
			}
		}

		// 3b) 维护 model_picker.pinned（最多 12 个健康在线聊天模型，均衡各厂商旗舰与高性价比型号）
		if !recentTargets["setting:model_picker"] {
			cfg := s.pickerConfig(ctx)
			proposed, reason := s.proposePickerPinned(ctx, p, cfg, models, activeRouted, scan)
			if len(proposed) > 0 && !slices.Equal(cfg.Pinned, proposed) {
				add(opChoice{
					Kind:   "picker",
					Target: "setting:model_picker",
					Label:  fmt.Sprintf("模型选择器精选（%d 个，%s）", len(proposed), reason),
					Meta: map[string]any{
						"before": cfg.Pinned,
						"after":  proposed,
						"reason": reason,
					},
				})
			}
		}
	}

	return all, nil
}

func pickHealthyDefaultForSlot[T interface {
	~struct {
		ID           string
		Slug         string
		DisplayName  string
		Upstream     string
		Enabled      bool
		MinTier      string
		PriceIn      float64
		PriceOut     float64
		PricePerCall float64
		Caps         []string
		Featured     bool
	}
}](slot string, models []T, activeRouted map[string]bool) string {
	type cand struct {
		slug     string
		priceIn  float64
		featured bool
	}
	var pool []cand
	for _, raw := range models {
		m := struct {
			ID           string
			Slug         string
			DisplayName  string
			Upstream     string
			Enabled      bool
			MinTier      string
			PriceIn      float64
			PriceOut     float64
			PricePerCall float64
			Caps         []string
			Featured     bool
		}(raw)
		if !m.Enabled || !activeRouted[m.ID] {
			continue
		}
		isNonChat := slices.ContainsFunc(m.Caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) })
		switch slot {
		case "chat":
			if !isNonChat {
				pool = append(pool, cand{m.Slug, m.PriceIn, m.Featured})
			}
		case "title", "summary":
			if !isNonChat && (m.MinTier == "free" || m.MinTier == "plus" || strings.Contains(m.Slug, "flash") || strings.Contains(m.Slug, "mini") || strings.Contains(m.Slug, "lite")) {
				pool = append(pool, cand{m.Slug, m.PriceIn, m.Featured})
			}
		case "image":
			if slices.Contains(m.Caps, "image_gen") {
				pool = append(pool, cand{m.Slug, m.PriceIn, m.Featured})
			}
		case "transcribe":
			if slices.Contains(m.Caps, "audio_in") || strings.Contains(strings.ToLower(m.Slug), "asr") || strings.Contains(strings.ToLower(m.Slug), "whisper") {
				pool = append(pool, cand{m.Slug, m.PriceIn, m.Featured})
			}
		case "speech":
			if slices.Contains(m.Caps, "audio_out") || strings.Contains(strings.ToLower(m.Slug), "tts") {
				pool = append(pool, cand{m.Slug, m.PriceIn, m.Featured})
			}
		}
	}
	if len(pool) == 0 {
		return ""
	}
	sort.SliceStable(pool, func(i, j int) bool {
		if slot == "title" || slot == "summary" {
			if pool[i].priceIn != pool[j].priceIn {
				return pool[i].priceIn < pool[j].priceIn
			}
		} else if pool[i].featured != pool[j].featured {
			return pool[i].featured
		}
		return pickerNewer(pool[i].slug, pool[i].slug, pool[j].slug, pool[j].slug)
	})
	return pool[0].slug
}

func (s *Server) proposePickerPinned[T interface {
	~struct {
		ID           string
		Slug         string
		DisplayName  string
		Upstream     string
		Enabled      bool
		MinTier      string
		PriceIn      float64
		PriceOut     float64
		PricePerCall float64
		Caps         []string
		Featured     bool
	}
}](ctx context.Context, p operatorPolicy, cfg pickerCfg, models []T, activeRouted map[string]bool, scan *opScanState) ([]string, string) {
	type chatInfo struct {
		Slug     string
		Name     string
		Vendor   string
		Tier     string
		PriceIn  float64
		PriceOut float64
	}
	activeChat := map[string]chatInfo{}
	var slugs []string
	for _, raw := range models {
		m := struct {
			ID           string
			Slug         string
			DisplayName  string
			Upstream     string
			Enabled      bool
			MinTier      string
			PriceIn      float64
			PriceOut     float64
			PricePerCall float64
			Caps         []string
			Featured     bool
		}(raw)
		isNonChat := slices.ContainsFunc(m.Caps, func(c string) bool { return slices.Contains(nonChatCapabilities, c) })
		if !m.Enabled || isNonChat || !activeRouted[m.ID] {
			continue
		}
		activeChat[m.Slug] = chatInfo{Slug: m.Slug, Name: m.DisplayName, Tier: m.MinTier, PriceIn: m.PriceIn, PriceOut: m.PriceOut}
		slugs = append(slugs, m.Slug)
	}
	if len(slugs) == 0 {
		return nil, ""
	}
	vendMap := s.vendorsOf(ctx, slugs)
	for sl, info := range activeChat {
		info.Vendor = vendMap[sl]
		activeChat[sl] = info
	}

	// 检测当前 pinned 是否存在失效模型、或者空位过多
	broken := 0
	for _, sl := range cfg.Pinned {
		if _, ok := activeChat[sl]; !ok {
			broken++
		}
	}
	// 如果没有失效且已经满 12 个精选，仅在管理员指令明确提到“选择器/精选”时才由 AI 重新编排
	needAI := broken > 0 || len(cfg.Pinned) < min(pickerMaxPinned, len(activeChat)) ||
		strings.Contains(p.Brief, "选择器") || strings.Contains(p.Brief, "精选") || strings.Contains(strings.ToLower(p.Brief), "picker")
	if !needAI {
		return nil, ""
	}

	// 构造确定性兜底编排：按 vendorOrder 轮询取每个厂商最新的 1~2 个在线模型
	byVendor := map[string][]chatInfo{}
	for _, info := range activeChat {
		byVendor[info.Vendor] = append(byVendor[info.Vendor], info)
	}
	for v := range byVendor {
		sort.Slice(byVendor[v], func(i, j int) bool {
			return pickerNewer(byVendor[v][i].Slug, byVendor[v][i].Name, byVendor[v][j].Slug, byVendor[v][j].Name)
		})
	}
	vendors := make([]string, 0, len(byVendor))
	for v := range byVendor {
		vendors = append(vendors, v)
	}
	sort.Slice(vendors, func(i, j int) bool {
		ri, rj := cfg.vendorRank(vendors[i]), cfg.vendorRank(vendors[j])
		if ri != rj {
			return ri < rj
		}
		return vendors[i] < vendors[j]
	})
	deterministic := []string{}
	// 第一轮保留原有仍健康的 pinned
	for _, sl := range cfg.Pinned {
		if _, ok := activeChat[sl]; ok && !slices.Contains(deterministic, sl) {
			deterministic = append(deterministic, sl)
		}
		if len(deterministic) >= pickerMaxPinned {
			break
		}
	}
	// 第二轮按厂商轮询补齐空位（最多 12 个）
	for round := 0; round < 3 && len(deterministic) < pickerMaxPinned; round++ {
		for _, v := range vendors {
			list := byVendor[v]
			if round < len(list) && !slices.Contains(deterministic, list[round].Slug) {
				deterministic = append(deterministic, list[round].Slug)
				if len(deterministic) >= pickerMaxPinned {
					break
				}
			}
		}
	}

	// 若运营 AI 就绪，让 AI 在健康模型集合内做更贴合产品定位的精选排序
	if operatorReady() {
		type slim struct {
			Slug   string `json:"slug"`
			Vendor string `json:"vendor"`
			Tier   string `json:"tier"`
		}
		catalog := make([]slim, 0, min(len(slugs), 60))
		for _, v := range vendors {
			for i, info := range byVendor[v] {
				if i >= 6 {
					break
				}
				catalog = append(catalog, slim{Slug: info.Slug, Vendor: info.Vendor, Tier: info.Tier})
			}
		}
		reqPayload, _ := json.Marshal(map[string]any{
			"brief":         p.Brief,
			"currentPinned": cfg.Pinned,
			"vendorOrder":   cfg.VendorOrder,
			"maxPinned":     pickerMaxPinned,
			"activeModels":  catalog,
		})
		sys := `You curate the pinned featured model selector (at most 12 slugs) for an AI platform.
Return ONLY JSON: {"pinned":["slug1","slug2"],"reason":"简短中文理由(<=20字)"}
Rules:
- Every slug MUST exist in activeModels.
- Cover top flagship + fast/value models across major active vendors following vendorOrder and admin brief.
- Replace disabled/broken models and outdated versions with newer active ones.`
		if raw, llmSrc, err := s.operatorCallLLM(ctx, sys, string(reqPayload), 500); err == nil {
			if scan != nil && llmSrc != "" && scan.LLMSource == "" {
				scan.LLMSource = llmSrc
			}
			var ans struct {
				Pinned []string `json:"pinned"`
				Reason string   `json:"reason"`
			}
			if json.Unmarshal(extractOperatorJSON(raw), &ans) == nil && len(ans.Pinned) > 0 {
				clean := []string{}
				for _, sl := range ans.Pinned {
					sl = strings.TrimSpace(sl)
					if _, ok := activeChat[sl]; ok && !slices.Contains(clean, sl) {
						clean = append(clean, sl)
						if len(clean) >= pickerMaxPinned {
							break
						}
					}
				}
				if len(clean) > 0 {
					reason := trunc(ans.Reason, 28)
					if reason == "" {
						reason = "AI 智能精选更新"
					}
					return clean, reason
				}
			}
		}
	}

	reason := "补齐精选列表"
	if broken > 0 {
		reason = fmt.Sprintf("清理 %d 个失效项并补位", broken)
	}
	return deterministic, reason
}

// applyAutonomyChoice 在事务内安全执行扩展运营动作（discover / route_add / init_price / tier / retire / revive / picker / default_fix）。
func (s *Server) applyAutonomyChoice(ctx context.Context, tx pgx.Tx, c opChoice, b billingCfg) bool {
	one := func(q string, args ...any) bool {
		tag, e := tx.Exec(ctx, q, args...)
		return e == nil && tag.RowsAffected() >= 1
	}
	switch c.Kind {
	case "route_add":
		mid, _ := c.Meta["modelId"].(string)
		cid, _ := c.Meta["channelId"].(string)
		up, _ := c.Meta["upstreamName"].(string)
		prio := metaInt(c.Meta, "priority", 0)
		weight := max(1, metaInt(c.Meta, "weight", 1))
		if mid == "" || cid == "" || up == "" {
			return false
		}
		var exists int
		if tx.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1 AND channel_id=$2`, mid, cid).Scan(&exists) != nil || exists > 0 {
			return false
		}
		return one(`INSERT INTO model_routes (model_id, channel_id, upstream_name, priority, weight, enabled) VALUES ($1,$2,$3,$4,$5,true)`,
			mid, cid, up, prio, weight)

	case "discover":
		slug, _ := c.Meta["slug"].(string)
		disp, _ := c.Meta["displayName"].(string)
		tier, _ := c.Meta["minTier"].(string)
		ctxWin := metaInt(c.Meta, "contextWindow", 128000)
		maxOut := metaInt(c.Meta, "maxOutput", 16384)
		caps := metaStrings(c.Meta, "capabilities")
		if len(caps) == 0 {
			caps = []string{"chat", "tools"}
		}
		enabled, _ := c.Meta["enabled"].(bool)
		callPrice := metaFloat(c.Meta, "pricePerCall", 0)
		chList := metaChanList(c.Meta, "channels")
		if slug == "" || len(chList) == 0 {
			return false
		}
		var exists int
		if tx.QueryRow(ctx, `SELECT count(*) FROM models WHERE slug=$1`, slug).Scan(&exists) != nil || exists > 0 {
			return false
		}
		if disp == "" {
			disp = prettifyModelDisplayName(slug)
		}
		if tier == "" {
			tier = inferMinTier(slug, caps)
		}
		primary := chList[0]
		var mid string
		if err := tx.QueryRow(ctx, `INSERT INTO models (slug, display_name, channel_id, upstream_name, capabilities, context_window, max_output, enabled, min_tier, price_input_per_m, price_output_per_m, price_per_call)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id::text`,
			slug, disp, primary.ChannelID, primary.Upstream, caps, ctxWin, maxOut, enabled, tier, c.After, c.NewOutput, callPrice).Scan(&mid); err != nil {
			return false
		}
		for _, ch := range chList {
			if _, err := tx.Exec(ctx, `INSERT INTO model_routes (model_id, channel_id, upstream_name, priority, weight, enabled)
				VALUES ($1,$2,$3,$4,$5,true)`, mid, ch.ChannelID, ch.Upstream, ch.Priority, max(1, ch.Weight)); err != nil {
				return false
			}
		}
		return true

	case "init_price":
		mid, _ := c.Meta["modelId"].(string)
		if mid == "" || c.After <= 0 || c.NewOutput <= 0 {
			return false
		}
		return one(`UPDATE models SET price_input_per_m=$2, price_output_per_m=$3 WHERE id=$1 AND price_per_call=0 AND price_input_per_m=0 AND price_output_per_m=0`,
			mid, c.After, c.NewOutput)

	case "tier":
		mid, _ := c.Meta["modelId"].(string)
		toTier, _ := c.Meta["toTier"].(string)
		if mid == "" || !slices.Contains([]string{"free", "plus", "pro", "max"}, toTier) {
			return false
		}
		return one(`UPDATE models SET min_tier=$2 WHERE id=$1 AND min_tier<>$2`, mid, toTier)

	case "retire":
		mid, _ := c.Meta["modelId"].(string)
		if mid == "" {
			return false
		}
		return one(`UPDATE models SET enabled=false WHERE id=$1 AND enabled=true`, mid)

	case "revive":
		mid, _ := c.Meta["modelId"].(string)
		if mid == "" {
			return false
		}
		return one(`UPDATE models SET enabled=true WHERE id=$1 AND enabled=false`, mid)

	case "default_fix":
		slot, _ := c.Meta["slot"].(string)
		toSlug, _ := c.Meta["to"].(string)
		if slot == "" || toSlug == "" {
			return false
		}
		var raw []byte
		if tx.QueryRow(ctx, `SELECT value FROM settings WHERE key='defaults' FOR UPDATE`).Scan(&raw) != nil {
			return false
		}
		dm := map[string]any{}
		if json.Unmarshal(raw, &dm) != nil {
			return false
		}
		dm[slot] = toSlug
		nb, _ := json.Marshal(dm)
		return one(`UPDATE settings SET value=$1::jsonb WHERE key='defaults'`, nb)

	case "picker":
		after := metaStrings(c.Meta, "after")
		if len(after) == 0 || len(after) > pickerMaxPinned {
			return false
		}
		cfg := s.pickerConfig(ctx)
		cfg.Pinned = after
		if cfg.validate() != "" {
			return false
		}
		nb, _ := json.Marshal(cfg)
		if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1, $2::jsonb) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, settingKeyPicker, nb); err != nil {
			return false
		}
		_, err := tx.Exec(ctx, `UPDATE models SET featured = (slug = ANY($1)) WHERE featured <> (slug = ANY($1))`, cfg.Pinned)
		return err == nil
	}
	return false
}

func metaInt(m map[string]any, key string, def int) int {
	if m == nil {
		return def
	}
	switch v := m[key].(type) {
	case int:
		return v
	case float64:
		return int(v)
	}
	return def
}

func metaFloat(m map[string]any, key string, def float64) float64 {
	if m == nil {
		return def
	}
	if v, ok := m[key].(float64); ok {
		return v
	}
	return def
}

func metaStrings(m map[string]any, key string) []string {
	if m == nil {
		return nil
	}
	switch v := m[key].(type) {
	case []string:
		return v
	case []any:
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok && s != "" {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

type chanRouteSpec struct {
	ChannelID string
	Upstream  string
	Priority  int
	Weight    int
}

func metaChanList(m map[string]any, key string) []chanRouteSpec {
	if m == nil {
		return nil
	}
	var rawList []map[string]any
	switch v := m[key].(type) {
	case []map[string]any:
		rawList = v
	case []any:
		for _, it := range v {
			if mp, ok := it.(map[string]any); ok {
				rawList = append(rawList, mp)
			}
		}
	}
	out := make([]chanRouteSpec, 0, len(rawList))
	for _, mp := range rawList {
		cid, _ := mp["channelId"].(string)
		up, _ := mp["upstreamName"].(string)
		if cid == "" || up == "" {
			continue
		}
		out = append(out, chanRouteSpec{
			ChannelID: cid,
			Upstream:  up,
			Priority:  metaInt(mp, "priority", 0),
			Weight:    max(1, metaInt(mp, "weight", 1)),
		})
	}
	return out
}

// operatorResearch：POST /api/v1/platform/operator/research —— 管理员随时一键联网调研新模型规格与定价，并可选直接应用到已有模型。
func (s *Server) operatorResearch(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	var in struct {
		Query string `json:"query"`
		Apply bool   `json:"apply"`
		Slug  string `json:"slug"`
	}
	if !decode(w, r, &in) {
		return
	}
	q := strings.TrimSpace(in.Query)
	if q == "" || len([]rune(q)) > 120 {
		writeErr(w, 400, "request.invalid", "请输入 1 到 120 字的模型名称或调研关键词")
		return
	}
	if !operatorReady() {
		writeErr(w, 503, "operator.offline", "未配置运营 AI 模型")
		return
	}
	spec, sources, llmSrc, err := s.researchModelSpec(ctx, q)
	if err != nil {
		writeErr(w, 502, "operator.research_failed", "联网调研失败："+trunc(err.Error(), 120))
		return
	}
	var p operatorPolicy
	if !s.loadSetting(ctx, operatorKey, &p) {
		p = operatorPolicy{Markup: 20}
	}
	bill := s.billingCfg(ctx)
	mul := bill.UsdRate * (1 + float64(p.Markup)/100)
	if mul <= 0 {
		mul = 1
	}
	platformIn := round6(spec.PriceInputUSD * mul)
	platformOut := round6(spec.PriceOutputUSD * mul)
	platformCall := round6(spec.PricePerCallUSD * mul)

	targetSlug := strings.TrimSpace(in.Slug)
	if targetSlug == "" {
		targetSlug = normModelKey(q)
	}
	var existingID, existingSlug string
	_ = s.DB.QueryRow(ctx, `SELECT id::text, slug FROM models WHERE lower(slug)=lower($1) OR lower(upstream_name)=lower($1) LIMIT 1`, targetSlug).Scan(&existingID, &existingSlug)

	applied := false
	if in.Apply && existingID != "" {
		if _, err := s.DB.Exec(ctx, `UPDATE models SET
			display_name=COALESCE(NULLIF($2,''), display_name),
			context_window=CASE WHEN $3>0 THEN $3 ELSE context_window END,
			max_output=CASE WHEN $4>0 THEN $4 ELSE max_output END,
			min_tier=$5,
			price_input_per_m=CASE WHEN $6>0 THEN $6 ELSE price_input_per_m END,
			price_output_per_m=CASE WHEN $7>0 THEN $7 ELSE price_output_per_m END,
			price_per_call=CASE WHEN $8>0 THEN $8 ELSE price_per_call END
			WHERE id=$1`,
			existingID, spec.DisplayName, spec.ContextWindow, spec.MaxOutput, spec.RecommendedTier, platformIn, platformOut, platformCall); err == nil {
			applied = true
			s.audit(r, "operator.research_apply", "model", existingID, map[string]any{
				"slug": existingSlug, "spec": spec, "platformIn": platformIn, "platformOut": platformOut, "platformCall": platformCall,
			})
		}
	}

	writeJSON(w, 200, map[string]any{
		"query":        q,
		"spec":         spec,
		"currency":     bill.Currency,
		"markup":       p.Markup,
		"platformIn":   platformIn,
		"platformOut":  platformOut,
		"platformCall": platformCall,
		"sources":      sources,
		"llmSource":    llmSrc,
		"existingId":   existingID,
		"existingSlug": existingSlug,
		"applied":      applied,
	})
}
