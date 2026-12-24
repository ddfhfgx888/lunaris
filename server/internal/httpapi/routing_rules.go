package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// 分流规则（平台设置 routing_rules）：按模型家族 / 类别，为“日常对话（含辅助）”与“Code 与长程任务”两个用途各选一个渠道，
// 预览后一键写成由规则管理的路由（managed = auto:chat / auto:code，与批量分流同一套标记，互相接管），不动手工路由。
//   - 规则从上到下匹配，同一用途先匹配先用；没有规则匹配的用途不动（prune=true 时删除该用途原有的自动路由）；
//   - 渠道可以写具体 id，也可以写占位符 $openrouter / $openlux，由请求或保存的映射给出，缺省时按渠道自动识别；
//   - 规则可带 providerPrefs（只对 OpenRouter 渠道生效，写到路由级 provider 偏好）；
//   - 规则可带 backupChannelId：在备用渠道上为该模型建一条低优先级、全部用途的备用路由（managed = auto:backup），
//     首选渠道全部失败后才会用到（用途分流里“全部用途”的路由排在明确用途之后，优先级也更低）；
//   - 首选渠道里找不到这个模型时，fallbackToOtherChannel（默认 true）改用另一个映射渠道里的同名模型，避免该用途没有路由。

const (
	managedBackup  = "auto:backup"
	backupPriority = -100 // 备用路由的优先级（低于任何常规配置）
	phOpenRouter   = "$openrouter"
	phOpenLux      = "$openlux"
	maxRules       = 100
)

type ruleMatch struct {
	Families        []string `json:"families,omitempty"`
	Classes         []string `json:"classes,omitempty"`
	ExcludeFamilies []string `json:"excludeFamilies,omitempty"`
	SlugRegex       string   `json:"slugRegex,omitempty"`
	re              *regexp.Regexp
}

type routingRule struct {
	Name            string      `json:"name"`
	Description     string      `json:"description,omitempty"`
	Enabled         *bool       `json:"enabled,omitempty"`
	Purpose         string      `json:"purpose"` // chat（同时覆盖 auxiliary）| code
	Match           ruleMatch   `json:"match"`
	ChannelID       string      `json:"channelId"`                 // 渠道 id 或 $openrouter / $openlux
	BackupChannelID string      `json:"backupChannelId,omitempty"` // 可选：备用渠道
	ProviderPrefs   *orProvider `json:"providerPrefs,omitempty"`
}

func (r *routingRule) on() bool { return r.Enabled == nil || *r.Enabled }

type ruleChannels struct {
	OpenRouter string `json:"openrouter,omitempty"`
	OpenLux    string `json:"openlux,omitempty"`
}

type rulesDoc struct {
	Rules    []routingRule `json:"rules"`
	Channels ruleChannels  `json:"channels"`
}

func ptrTrue() *bool { b := true; return &b }

// fp8 及以上：OpenRouter 量化枚举里位宽 ≥ 8 的浮点格式（fp8、mxfp8、fp16、bf16、fp32）；
// 不放行 int4 / int8 / fp4 / mxfp4 / nvfp4 / fp6，也不放行 unknown（上游没有声明量化的不能保证精度）。
var quantFP8Plus = []string{"fp8", "mxfp8", "fp16", "bf16", "fp32"}

func openCNProvider() *orProvider {
	return &orProvider{Quantizations: slices.Clone(quantFP8Plus), RequireParameters: ptrTrue(), AllowFallbacks: ptrTrue(), Sort: "price"}
}

// defaultRulesTemplate 是管理员的分流矩阵：
//   - 日常对话：GPT 系列走 New API；Kimi 走 OpenRouter（New API 只作备用）；其余模型走 OpenRouter；
//   - Code 与长程任务：Kimi 走 OpenRouter（New API 备用）；国产开源（不含 Kimi）走 OpenRouter，provider 偏好 fp8 及以上、require_parameters、
//     allow_fallbacks、按价格排序；闭源模型走 New API；其余模型走 New API。
func defaultRulesTemplate() []routingRule {
	return []routingRule{
		{Name: "日常 · GPT 系列走 New API", Description: "OpenAI 的 gpt-*、o 系列、chatgpt-*", Enabled: ptrTrue(), Purpose: purposeChat,
			Match: ruleMatch{Families: []string{"openai-gpt"}}, ChannelID: phOpenLux},
		{Name: "日常 · Kimi 走 OpenRouter（New API 备用）", Description: "日常对话首选 OpenRouter；OpenRouter 全部失败时才回落到 New API", Enabled: ptrTrue(), Purpose: purposeChat,
			Match: ruleMatch{Families: []string{"kimi"}}, ChannelID: phOpenRouter, BackupChannelID: phOpenLux},
		{Name: "日常 · 其余模型走 OpenRouter", Description: "日常对话看重速度", Enabled: ptrTrue(), Purpose: purposeChat, ChannelID: phOpenRouter},
		{Name: "长程 · Kimi 走 OpenRouter（New API 备用）", Description: "长程任务也首选 OpenRouter；OpenRouter 全部失败时才回落到 New API", Enabled: ptrTrue(), Purpose: purposeCode,
			Match: ruleMatch{Families: []string{"kimi"}}, ChannelID: phOpenRouter, BackupChannelID: phOpenLux, ProviderPrefs: openCNProvider()},
		{Name: "长程 · 国产开源走 OpenRouter（fp8 及以上）", Description: "DeepSeek、Qwen、GLM、MiniMax、MiMo、混元、Seed 等（不含 Kimi）；只选 fp8 及以上量化、支持全部请求参数（含工具调用）的上游，按价格排序",
			Enabled: ptrTrue(), Purpose: purposeCode, Match: ruleMatch{Classes: []string{classOpenCN}, ExcludeFamilies: []string{"kimi"}}, ChannelID: phOpenRouter, ProviderPrefs: openCNProvider()},
		{Name: "长程 · 闭源模型走 New API", Description: "Claude、GPT、Gemini、Grok 等", Enabled: ptrTrue(), Purpose: purposeCode,
			Match: ruleMatch{Classes: []string{classClosed}}, ChannelID: phOpenLux},
		{Name: "长程 · 其余模型走 New API", Description: "长程任务看重成本", Enabled: ptrTrue(), Purpose: purposeCode, ChannelID: phOpenLux},
	}
}

// validateRules 校验并规整规则（去空白、小写、编译正则）；返回中文错误。
func validateRules(rules []routingRule) string {
	if len(rules) > maxRules {
		return "规则最多 100 条"
	}
	chanOK := func(v string) bool { return v == phOpenRouter || v == phOpenLux || uuidRe.MatchString(v) }
	for i := range rules {
		r := &rules[i]
		at := "第 " + itoa(i+1) + " 条规则"
		r.Name = strings.TrimSpace(r.Name)
		if r.Name == "" || utf8.RuneCountInString(r.Name) > 60 {
			return at + "：名称必填，且不超过 60 个字"
		}
		if utf8.RuneCountInString(r.Description) > 300 {
			return at + "：说明不超过 300 个字"
		}
		if r.Purpose != purposeChat && r.Purpose != purposeCode {
			return at + "：purpose 只能是 chat 或 code"
		}
		r.ChannelID, r.BackupChannelID = strings.ToLower(strings.TrimSpace(r.ChannelID)), strings.ToLower(strings.TrimSpace(r.BackupChannelID))
		if !chanOK(r.ChannelID) {
			return at + "：channelId 应为渠道 id 或 $openrouter / $openlux"
		}
		if r.BackupChannelID != "" && (!chanOK(r.BackupChannelID) || r.BackupChannelID == r.ChannelID) {
			return at + "：backupChannelId 应为另一个渠道 id 或 $openrouter / $openlux"
		}
		for _, l := range []*[]string{&r.Match.Families, &r.Match.ExcludeFamilies} {
			out := []string{}
			for _, f := range *l {
				f = strings.ToLower(strings.TrimSpace(f))
				if !familyRe.MatchString(f) {
					return at + "：家族名只能含小写字母、数字和 _.-"
				}
				if !slices.Contains(out, f) {
					out = append(out, f)
				}
			}
			*l = out
		}
		for _, c := range r.Match.Classes {
			if !slices.Contains(modelClasses, c) {
				return at + "：类别只能是 closed、open-cn、open-other、unknown"
			}
		}
		if r.Match.SlugRegex != "" {
			if len(r.Match.SlugRegex) > 200 {
				return at + "：slugRegex 不超过 200 个字符"
			}
			re, err := regexp.Compile("(?i)" + r.Match.SlugRegex)
			if err != nil {
				return at + "：slugRegex 不是合法的正则表达式"
			}
			r.Match.re = re
		}
		if msg := r.ProviderPrefs.validate(at + " providerPrefs"); msg != "" {
			return msg
		}
		if r.ProviderPrefs.empty() {
			r.ProviderPrefs = nil
		}
	}
	return ""
}

func (m *ruleMatch) matches(slug, family, class string) bool {
	if len(m.Families) > 0 && !slices.Contains(m.Families, family) {
		return false
	}
	if len(m.Classes) > 0 && !slices.Contains(m.Classes, class) {
		return false
	}
	if slices.Contains(m.ExcludeFamilies, family) {
		return false
	}
	if m.re != nil && !m.re.MatchString(slug) {
		return false
	}
	return true
}

// pickRule：该用途第一条启用且匹配的规则（没有则 nil）。
func pickRule(rules []routingRule, purpose, slug, family, class string) *routingRule {
	for i := range rules {
		if r := &rules[i]; r.on() && r.Purpose == purpose && r.Match.matches(slug, family, class) {
			return r
		}
	}
	return nil
}

// ---------- 设置读写 ----------

func (s *Server) loadRulesDoc(ctx context.Context) (rulesDoc, bool) {
	var raw json.RawMessage
	var d rulesDoc
	if s.DB.QueryRow(ctx, `SELECT value FROM settings WHERE key='routing_rules'`).Scan(&raw) != nil || json.Unmarshal(raw, &d) != nil {
		return rulesDoc{}, false
	}
	_ = validateRules(d.Rules) // 编译正则
	return d, true
}

type ruleChan struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Type   string `json:"upstreamType"`
	Status string `json:"status"`
}

// detectRuleChannels 自动识别：上游类型 openrouter 的记为 OpenRouter；名称含 OpenLux 或上游类型 newapi（且不是 openrouter）的记为 New API。
func (s *Server) detectRuleChannels(ctx context.Context) (or, lux []ruleChan, all map[string]ruleChan) {
	all = map[string]ruleChan{}
	rows, err := s.DB.Query(ctx, `SELECT id::text, name, upstream_type, status FROM channels ORDER BY created_at`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var c ruleChan
		if rows.Scan(&c.ID, &c.Name, &c.Type, &c.Status) != nil {
			continue
		}
		all[c.ID] = c
		switch {
		case c.Type == upOpenRouter:
			or = append(or, c)
		case strings.Contains(strings.ToLower(c.Name), "openlux") || c.Type == "newapi":
			lux = append(lux, c)
		}
	}
	return
}

func (s *Server) rulesState(ctx context.Context) map[string]any {
	d, saved := s.loadRulesDoc(ctx)
	or, lux, _ := s.detectRuleChannels(ctx)
	rules := d.Rules
	if !saved {
		rules = defaultRulesTemplate()
	}
	return map[string]any{"rules": nonNilSlice(rules), "saved": saved, "channels": d.Channels, "template": defaultRulesTemplate(),
		"detected": map[string]any{"openrouter": nonNilSlice(or), "openlux": nonNilSlice(lux)},
		"classes": modelClasses, "families": knownFamilies(),
		// 每个对话模型当前路由的用途分布：部署后核对分流规则是否已应用（rulesApplied / splitReady 为 0 = 所有用途仍走同一批路由）
		"purposeStatus": s.purposeStatus(ctx)}
}

func knownFamilies() []string {
	out := []string{}
	for _, r := range familyRules {
		if !slices.Contains(out, r.family) {
			out = append(out, r.family)
		}
	}
	return append(out, "other")
}

// GET /platform/routing/rules
func (s *Server) getRoutingRules(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.rulesState(r.Context()))
}

// PUT /platform/routing/rules {rules, channels}
func (s *Server) putRoutingRules(w http.ResponseWriter, r *http.Request) {
	var in rulesDoc
	if !decode(w, r, &in) {
		return
	}
	if in.Rules == nil {
		in.Rules = []routingRule{}
	}
	if msg := validateRules(in.Rules); msg != "" {
		writeErr(w, http.StatusBadRequest, "rules.invalid", msg)
		return
	}
	_, _, all := s.detectRuleChannels(r.Context())
	for _, id := range []string{in.Channels.OpenRouter, in.Channels.OpenLux} {
		if _, ok := all[strings.ToLower(id)]; id != "" && !ok {
			writeErr(w, http.StatusBadRequest, "rules.invalid", "渠道不存在："+id)
			return
		}
	}
	for _, x := range in.Rules {
		for _, id := range []string{x.ChannelID, x.BackupChannelID} {
			if _, ok := all[id]; uuidRe.MatchString(id) && !ok {
				writeErr(w, http.StatusBadRequest, "rules.invalid", "规则「"+x.Name+"」的渠道不存在："+id)
				return
			}
		}
	}
	in.Channels.OpenRouter, in.Channels.OpenLux = strings.ToLower(in.Channels.OpenRouter), strings.ToLower(in.Channels.OpenLux)
	b, _ := json.Marshal(in)
	if _, err := s.DB.Exec(r.Context(), `INSERT INTO settings (key,value) VALUES ('routing_rules',$1) ON CONFLICT (key) DO UPDATE SET value=$1, updated_at=now()`, b); err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	s.audit(r, "routing.rules", "setting", "routing_rules", map[string]any{"rules": len(in.Rules)})
	writeJSON(w, http.StatusOK, s.rulesState(r.Context()))
}

// ---------- 预览与应用 ----------

type rulesRunIn struct {
	Rules    *[]routingRule `json:"rules"` // 不给 = 用已保存的规则，没保存过就用默认模板
	Channels ruleChannels   `json:"channels"`
	// 兼容批量分流的写法：chatChannelId = OpenRouter，codeChannelId = New API
	ChatChannelID          string   `json:"chatChannelId"`
	CodeChannelID          string   `json:"codeChannelId"`
	Models                 []string `json:"models"`
	Prune                  bool     `json:"prune"`
	FallbackToOtherChannel *bool    `json:"fallbackToOtherChannel"`
}

type ruleSide struct {
	Action      string      `json:"action"` // create | update | unchanged | kept_manual | missing | no_rule | delete | stale
	Upstream    string      `json:"upstreamName,omitempty"`
	RouteID     string      `json:"routeId,omitempty"`
	Purposes    []string    `json:"purposes"`
	Reason      string      `json:"reason,omitempty"`
	Rule        string      `json:"rule,omitempty"`
	ChannelID   string      `json:"channelId,omitempty"`
	ChannelName string      `json:"channelName,omitempty"`
	Fallback    bool        `json:"fallbackToOtherChannel,omitempty"`
	Provider    *orProvider `json:"provider,omitempty"`
	Priority    *int        `json:"priority,omitempty"`
	managed     string
}

type ruleItem struct {
	ModelID          string    `json:"modelId"`
	Slug             string    `json:"slug"`
	Family           string    `json:"family"`
	Class            string    `json:"class"`
	FamilyOverridden bool      `json:"familyOverridden,omitempty"`
	Chat             ruleSide  `json:"chat"`
	Code             ruleSide  `json:"code"`
	Backup           *ruleSide `json:"backup,omitempty"` // 备用路由（全部用途、低优先级），单独标示
}

type ruleRoute struct {
	splitRoute
	Priority int
	Provider *orProvider
}

func sameProvider(a, b *orProvider) bool {
	if a.empty() && b.empty() {
		return true
	}
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

type rulesFail struct {
	status     int
	code, msg  string
	candidates map[string]any
}

// resolvePlaceholders 决定 $openrouter / $openlux 对应的渠道：请求 > 保存的映射 > 自动识别（唯一时）。只校验启用规则用到的占位符。
func (s *Server) resolvePlaceholders(ctx context.Context, in rulesRunIn, saved ruleChannels, rules []routingRule) (map[string]string, map[string]ruleChan, *rulesFail) {
	or, lux, all := s.detectRuleChannels(ctx)
	need := map[string]bool{}
	for _, r := range rules {
		if r.on() {
			need[r.ChannelID], need[r.BackupChannelID] = true, true
		}
	}
	out := map[string]string{}
	for _, x := range []struct {
		ph, label  string
		req, alias string
		saved      string
		det        []ruleChan
	}{{phOpenRouter, "OpenRouter", in.Channels.OpenRouter, in.ChatChannelID, saved.OpenRouter, or}, {phOpenLux, "New API", in.Channels.OpenLux, in.CodeChannelID, saved.OpenLux, lux}} {
		id := strings.ToLower(strings.TrimSpace(x.req))
		if id == "" {
			id = strings.ToLower(strings.TrimSpace(x.alias))
		}
		if id == "" {
			id = x.saved
		}
		if id != "" {
			if _, ok := all[id]; !ok {
				return nil, nil, &rulesFail{status: http.StatusBadRequest, code: "rules.invalid", msg: x.label + " 渠道不存在：" + id}
			}
			out[x.ph] = id
			continue
		}
		if len(x.det) == 1 {
			out[x.ph] = x.det[0].ID
			continue
		}
		if !need[x.ph] {
			continue
		}
		if len(x.det) == 0 {
			return nil, nil, &rulesFail{status: http.StatusBadRequest, code: "rules.channel_missing", msg: "没有找到 " + x.label + " 渠道，请先建好渠道，或在界面里手动选择"}
		}
		return nil, nil, &rulesFail{status: http.StatusConflict, code: "rules.channel_ambiguous", msg: "识别到多个可能的 " + x.label + " 渠道，请在界面里选择一个",
			candidates: map[string]any{"placeholder": x.ph, "candidates": x.det}}
	}
	if out[phOpenRouter] != "" && out[phOpenRouter] == out[phOpenLux] {
		return nil, nil, &rulesFail{status: http.StatusBadRequest, code: "rules.invalid", msg: "OpenRouter 与 New API 不能是同一个渠道"}
	}
	return out, all, nil
}

func (s *Server) routingRulesPreview(w http.ResponseWriter, r *http.Request) { s.runRoutingRules(w, r, true) }
func (s *Server) routingRulesApply(w http.ResponseWriter, r *http.Request)   { s.runRoutingRules(w, r, false) }

func (s *Server) runRoutingRules(w http.ResponseWriter, r *http.Request, dry bool) {
	var in rulesRunIn
	if !decode(w, r, &in) {
		return
	}
	ctx := r.Context()
	doc, saved := s.loadRulesDoc(ctx)
	rules := doc.Rules
	switch {
	case in.Rules != nil:
		rules = *in.Rules
	case !saved:
		rules = defaultRulesTemplate()
	}
	if msg := validateRules(rules); msg != "" {
		writeErr(w, http.StatusBadRequest, "rules.invalid", msg)
		return
	}
	if len(in.Models) > 500 {
		writeErr(w, http.StatusBadRequest, "rules.invalid", "一次最多 500 个模型")
		return
	}
	phs, chans, f := s.resolvePlaceholders(ctx, in, doc.Channels, rules)
	if f != nil {
		body := map[string]any{"code": f.code, "message": f.msg}
		for k, v := range f.candidates {
			body[k] = v
		}
		writeJSON(w, f.status, body)
		return
	}
	resolve := func(v string) string {
		if strings.HasPrefix(v, "$") {
			return phs[v]
		}
		return v
	}
	for _, x := range rules {
		if x.on() {
			if id := resolve(x.ChannelID); id != "" {
				if _, ok := chans[id]; !ok {
					writeErr(w, http.StatusBadRequest, "rules.invalid", "规则「"+x.Name+"」的渠道不存在："+id)
					return
				}
			}
		}
	}
	fallbackOther := in.FallbackToOtherChannel == nil || *in.FallbackToOtherChannel
	other := func(id string) string {
		switch id {
		case phs[phOpenRouter]:
			return phs[phOpenLux]
		case phs[phOpenLux]:
			return phs[phOpenRouter]
		}
		return ""
	}

	// 渠道上的上游模型名（缓存）
	type chanNames struct {
		names []string
		warn  string
	}
	nameCache := map[string]*chanNames{}
	namesOf := func(id string) *chanNames {
		if c := nameCache[id]; c != nil {
			return c
		}
		_, ns, warn, _ := s.channelNames(ctx, id)
		c := &chanNames{ns, warn}
		nameCache[id] = c
		return c
	}

	// 模型
	q := `SELECT m.id::text, m.slug, m.family_override, m.class_override FROM models m WHERE NOT (m.capabilities && ` + nonChatCapsSQL + `)`
	args := []any{}
	if len(in.Models) > 0 {
		q += ` AND (m.slug = ANY($1) OR m.id::text = ANY($1))`
		args = append(args, in.Models)
	}
	rows, err := s.DB.Query(ctx, q+` ORDER BY m.created_at, m.slug`, args...)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "internal", "服务器错误")
		return
	}
	type mrow struct {
		id, slug string
		fo, co   *string
	}
	var models []mrow
	for rows.Next() {
		var m mrow
		if rows.Scan(&m.id, &m.slug, &m.fo, &m.co) == nil {
			models = append(models, m)
		}
	}
	rows.Close()
	found := map[string]bool{}
	for _, m := range models {
		found[m.id], found[m.slug] = true, true
	}
	notFound := []string{}
	for _, x := range in.Models {
		if !found[x] {
			notFound = append(notFound, x)
		}
	}
	routesOf := func(mid string) []ruleRoute {
		var out []ruleRoute
		rr, err := s.DB.Query(ctx, `SELECT id::text, channel_id::text, upstream_name, managed, purposes, priority, extra FROM model_routes WHERE model_id=$1 ORDER BY created_at, id`, mid)
		if err != nil {
			return nil
		}
		defer rr.Close()
		for rr.Next() {
			var x ruleRoute
			var extra []byte
			if rr.Scan(&x.ID, &x.ChannelID, &x.Upstream, &x.Managed, &x.Purposes, &x.Priority, &extra) == nil {
				x.Provider = parseRouteExtra(extra).Provider
				out = append(out, x)
			}
		}
		return out
	}
	chanName := func(id string) string { return chans[id].Name }

	items := []ruleItem{}
	sum := map[string]int{"create": 0, "update": 0, "unchanged": 0, "kept_manual": 0, "missing": 0, "no_rule": 0, "delete": 0, "stale": 0, "fallback": 0, "backup": 0}
	missing := []map[string]any{}
	for _, m := range models {
		routes := routesOf(m.id)
		names := []string{m.slug}
		keys := []string{variantKey(m.slug)}
		for _, rt := range routes {
			names = append(names, rt.Upstream)
			if k := variantKey(rt.Upstream); !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		fam, cls, ov := effectiveFamily(m.fo, m.co, names...)
		it := ruleItem{ModelID: m.id, Slug: m.slug, Family: fam, Class: cls, FamilyOverridden: ov}
		splits := make([]splitRoute, len(routes))
		for i := range routes {
			splits[i] = routes[i].splitRoute
		}
		preferOn := func(ch string) []string {
			var p []string
			for _, rt := range routes {
				if rt.ChannelID == ch {
					p = append(p, rt.Upstream)
				}
			}
			return p
		}
		find := func(ch string) string { return matchUpstream(keys, namesOf(ch).names, preferOn(ch), m.slug) }
		backups := []string{} // 备用渠道（去重）
		var backupRule string
		var primaryChans []string
		for _, role := range []string{purposeChat, purposeCode} {
			purposes := autoChatPurposes
			if role == purposeCode {
				purposes = autoCodePurposes
			}
			var sd ruleSide
			rule := pickRule(rules, role, m.slug, fam, cls)
			if rule == nil {
				sd = ruleSide{Action: "no_rule", Purposes: purposes, Reason: "没有规则匹配这个用途，保持不动"}
				for _, rt := range routes {
					if rt.Managed == "auto:"+role {
						sd.RouteID, sd.ChannelID, sd.Upstream = rt.ID, rt.ChannelID, rt.Upstream
						sd.ChannelName = chanName(rt.ChannelID)
						if in.Prune {
							sd.Action, sd.Reason = "delete", "没有规则匹配，删除原有的自动路由（prune）"
						} else {
							sd.Reason = "没有规则匹配；原有的自动路由保留（prune=true 时删除）"
						}
					}
				}
			} else {
				ch := resolve(rule.ChannelID)
				up := find(ch)
				fb := false
				if up == "" && fallbackOther {
					if o := other(ch); o != "" {
						if u := find(o); u != "" {
							up, ch, fb = u, o, true
						}
					}
				}
				ps := planSide(role, ch, purposes, up, splits)
				sd = ruleSide{Action: ps.Action, Upstream: up, RouteID: ps.RouteID, Purposes: purposes, Reason: ps.Reason, Rule: rule.Name, ChannelID: ch, ChannelName: chanName(ch), Fallback: fb}
				if chans[ch].Type == upOpenRouter {
					sd.Provider = rule.ProviderPrefs
				}
				if sd.Action == "unchanged" {
					for _, rt := range routes {
						if rt.ID == sd.RouteID && !sameProvider(rt.Provider, sd.Provider) {
							sd.Action = "update"
						}
					}
				}
				if fb {
					sd.Reason = strings.TrimSpace("首选渠道「" + chanName(resolve(rule.ChannelID)) + "」里没有这个模型，改用「" + chanName(ch) + "」里的同名模型。" + sd.Reason)
					sum["fallback"]++
				}
				if sd.Action == "missing" {
					missing = append(missing, map[string]any{"slug": m.slug, "side": role, "channelName": chanName(resolve(rule.ChannelID)), "rule": rule.Name})
				}
				if sd.Action != "missing" {
					primaryChans = append(primaryChans, ch)
				}
				if b := resolve(rule.BackupChannelID); b != "" && !slices.Contains(backups, b) {
					backups = append(backups, b)
					backupRule = rule.Name
				}
			}
			sd.managed = "auto:" + role
			sum[sd.Action]++
			if role == purposeChat {
				it.Chat = sd
			} else {
				it.Code = sd
			}
		}
		// 备用路由：每个模型最多一条（取第一个备用渠道）；与首选渠道相同时不建
		var existing *ruleRoute
		for i := range routes {
			if routes[i].Managed == managedBackup {
				existing = &routes[i]
				break
			}
		}
		bk := (*ruleSide)(nil)
		for _, b := range backups {
			if slices.Contains(primaryChans, b) && len(primaryChans) > 0 && !slices.ContainsFunc(primaryChans, func(c string) bool { return c != b }) {
				continue // 首选已经都在这个渠道上
			}
			pr := backupPriority
			x := &ruleSide{Purposes: []string{}, Rule: backupRule, ChannelID: b, ChannelName: chanName(b), Priority: &pr, Upstream: find(b), managed: managedBackup}
			switch {
			case x.Upstream == "":
				x.Action, x.Reason = "missing", "备用渠道里没有这个模型，不建备用路由"
				if existing != nil {
					x.RouteID, x.Reason = existing.ID, "备用渠道里没有这个模型，保留原有的备用路由"
				}
			case existing != nil:
				x.RouteID = existing.ID
				if existing.ChannelID == b && existing.Upstream == x.Upstream && existing.Priority == pr && len(existing.Purposes) == 0 {
					x.Action = "unchanged"
				} else {
					x.Action = "update"
				}
			default:
				x.Action = "create"
				for _, rt := range routes {
					if rt.Managed == "" && rt.ChannelID == b && strings.EqualFold(rt.Upstream, x.Upstream) {
						x.Action, x.RouteID, x.Reason = "kept_manual", rt.ID, "备用渠道已有这个模型的手工路由，保持不动（它本身就能作为备用）"
					}
				}
			}
			if x.Reason == "" {
				x.Reason = "低优先级、全部用途的备用路由：首选渠道全部失败后才使用"
			}
			bk = x
			break
		}
		if bk == nil && existing != nil {
			bk = &ruleSide{Action: "stale", RouteID: existing.ID, ChannelID: existing.ChannelID, ChannelName: chanName(existing.ChannelID), Upstream: existing.Upstream,
				Purposes: []string{}, Reason: "规则已不再要求备用路由；保留（prune=true 时删除）", managed: managedBackup}
			if in.Prune {
				bk.Action, bk.Reason = "delete", "规则已不再要求备用路由，删除（prune）"
			}
		}
		if bk != nil {
			it.Backup = bk
			sum["backup"]++
		}
		items = append(items, it)
	}

	if !dry {
		for i := range items {
			if err := s.applyRuleItem(ctx, &items[i]); err != nil {
				writeErr(w, http.StatusInternalServerError, "internal", "写入路由失败："+items[i].Slug)
				return
			}
		}
		s.audit(r, "routing.rules_apply", "setting", "routing_rules", map[string]any{"models": len(items), "summary": sum, "prune": in.Prune})
	}
	chOut := map[string]any{}
	for ph, id := range phs {
		chOut[strings.TrimPrefix(ph, "$")] = map[string]any{"id": id, "name": chanName(id), "upstreamType": chans[id].Type}
	}
	warnings := []string{}
	for id, c := range nameCache {
		if c.warn != "" {
			warnings = append(warnings, chanName(id)+"："+c.warn)
		}
	}
	slices.Sort(warnings)
	writeJSON(w, http.StatusOK, map[string]any{"dryRun": dry, "items": items, "summary": sum, "missing": missing, "notFound": notFound,
		"channels": chOut, "warnings": warnings, "rulesSource": map[bool]string{true: "request", false: map[bool]string{true: "saved", false: "template"}[saved]}[in.Rules != nil]})
}

// applyRuleItem 在一个事务里写入一个模型的规则路由（两个用途 + 备用），并让默认路由镜像跟随。
func (s *Server) applyRuleItem(ctx context.Context, it *ruleItem) error {
	sides := []*ruleSide{&it.Chat, &it.Code}
	if it.Backup != nil {
		sides = append(sides, it.Backup)
	}
	touch := false
	for _, sd := range sides {
		touch = touch || sd.Action == "create" || sd.Action == "update" || sd.Action == "delete"
	}
	if !touch {
		return nil
	}
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	for _, sd := range sides {
		extra, _ := json.Marshal(routeExtra{Provider: sd.Provider})
		switch sd.Action {
		case "create":
			if sd.Priority != nil {
				err = tx.QueryRow(ctx,
					`INSERT INTO model_routes (model_id,channel_id,upstream_name,priority,weight,purposes,managed,extra)
					 SELECT $1, c.id, $3, $6, c.weight, $4, $5, $7 FROM channels c WHERE c.id=$2 RETURNING id::text`,
					it.ModelID, sd.ChannelID, sd.Upstream, sd.Purposes, sd.managed, *sd.Priority, extra).Scan(&sd.RouteID)
			} else {
				err = tx.QueryRow(ctx,
					`INSERT INTO model_routes (model_id,channel_id,upstream_name,priority,weight,purposes,managed,extra)
					 SELECT $1, c.id, $3, c.priority, c.weight, $4, $5, $6 FROM channels c WHERE c.id=$2 RETURNING id::text`,
					it.ModelID, sd.ChannelID, sd.Upstream, sd.Purposes, sd.managed, extra).Scan(&sd.RouteID)
			}
		case "update":
			if sd.Priority != nil {
				_, err = tx.Exec(ctx, `UPDATE model_routes SET channel_id=$2, upstream_name=$3, purposes=$4, priority=$6, extra=$7 WHERE id=$1 AND managed=$5`,
					sd.RouteID, sd.ChannelID, sd.Upstream, sd.Purposes, sd.managed, *sd.Priority, extra)
			} else {
				_, err = tx.Exec(ctx, `UPDATE model_routes SET channel_id=$2, upstream_name=$3, purposes=$4, extra=$6 WHERE id=$1 AND managed=$5`,
					sd.RouteID, sd.ChannelID, sd.Upstream, sd.Purposes, sd.managed, extra)
			}
		case "delete":
			_, err = tx.Exec(ctx, `DELETE FROM model_routes WHERE id=$1 AND managed=$2`, sd.RouteID, sd.managed)
		}
		if err != nil {
			return err
		}
	}
	syncDefaultRoute(ctx, tx, it.ModelID)
	return tx.Commit(ctx)
}
