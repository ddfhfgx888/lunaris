package httpapi

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestModelFamily(t *testing.T) {
	cases := []struct{ name, family, class string }{
		{"gpt-6.1", "openai-gpt", classClosed},
		{"openai/gpt-5.4-mini", "openai-gpt", classClosed},
		{"o3-mini", "openai-gpt", classClosed},
		{"o4", "openai-gpt", classClosed},
		{"chatgpt-4o-latest", "openai-gpt", classClosed},
		{"openai/gpt-oss-120b", "openai-gpt", classOpenOther},
		{"claude-sonnet-5.5", "claude", classClosed},
		{"anthropic/claude-opus-4.1", "claude", classClosed},
		{"gemini-3.5-flash", "gemini", classClosed},
		{"google/gemma-3-27b-it", "gemma", classOpenOther},
		{"x-ai/grok-4.7", "grok", classClosed},
		{"grok-code-fast", "grok", classClosed},
		{"moonshotai/kimi-k3.1", "kimi", classOpenOther}, // Kimi 单独成族，不算国产开源
		{"kimi-k2-thinking", "kimi", classOpenOther},
		{"deepseek-v4-flash", "deepseek", classOpenCN},
		{"deepseek-r1-distill-qwen-32b", "deepseek", classOpenCN},
		{"qwen3.8-max", "qwen", classOpenCN},
		{"qwq-32b", "qwen", classOpenCN},
		{"z-ai/glm-5", "glm", classOpenCN},
		{"chatglm3-6b", "glm", classOpenCN},
		{"minimax/minimax-m3", "minimax", classOpenCN},
		{"xiaomi/mimo-v2-flash", "mimo", classOpenCN},
		{"tencent/hunyuan-a13b-instruct", "hunyuan", classOpenCN},
		{"bytedance-seed/seed-oss-36b-instruct", "seed", classOpenCN},
		{"doubao-seed-1.6", "doubao", classClosed},
		{"meta-llama/llama-4-maverick", "llama", classOpenOther},
		{"mistral-large-3", "mistral", classOpenOther},
		{"my-random-model", "other", classUnknown},
	}
	for _, c := range cases {
		if f, cl := modelFamily("", c.name); f != c.family || cl != c.class {
			t.Errorf("%s：得到 %s/%s，期望 %s/%s", c.name, f, cl, c.family, c.class)
		}
	}
	// 自定义 slug 推断不出时看上游名
	if f, _ := modelFamily("", "fast-chat", "deepseek-v4"); f != "deepseek" {
		t.Fatalf("上游名：%s", f)
	}
	// 预设 vendor 兜底
	if f, c := modelFamily("moonshot", "abc"); f != "kimi" || c != classOpenOther {
		t.Fatalf("vendor 兜底：%s %s", f, c)
	}
	// 管理员覆盖
	fo, co := "kimi", classOpenCN
	if f, c, ov := effectiveFamily(&fo, &co, "deepseek-v4"); f != "kimi" || c != classOpenCN || !ov {
		t.Fatalf("覆盖：%s %s %v", f, c, ov)
	}
	empty := ""
	if f, _, ov := effectiveFamily(&empty, nil, "deepseek-v4"); f != "deepseek" || ov {
		t.Fatalf("空覆盖：%s %v", f, ov)
	}
}

func TestRulesTemplateMatrix(t *testing.T) {
	rules := defaultRulesTemplate()
	if msg := validateRules(rules); msg != "" {
		t.Fatal(msg)
	}
	ch := func(purpose, slug string) (*routingRule, string) {
		f, c := modelFamily("", slug)
		r := pickRule(rules, purpose, slug, f, c)
		if r == nil {
			t.Fatalf("%s %s 没有命中规则", purpose, slug)
		}
		return r, r.ChannelID
	}
	for _, x := range []struct{ purpose, slug, want string }{
		{"chat", "gpt-6.1", phOpenLux}, {"chat", "o3", phOpenLux}, {"chat", "claude-sonnet-5.5", phOpenRouter}, {"chat", "deepseek-v4", phOpenRouter},
		{"chat", "kimi-k3.1", phOpenRouter}, {"chat", "gemini-3.5-pro", phOpenRouter}, {"chat", "grok-4.7", phOpenRouter},
		{"code", "deepseek-v4", phOpenRouter}, {"code", "qwen3.8-max", phOpenRouter}, {"code", "glm-5", phOpenRouter}, {"code", "minimax-m3", phOpenRouter},
		{"code", "mimo-v2", phOpenRouter}, {"code", "hunyuan-t2", phOpenRouter}, {"code", "seed-oss-36b", phOpenRouter},
		{"code", "kimi-k3.1", phOpenRouter}, {"code", "claude-sonnet-5.5", phOpenLux}, {"code", "gemini-3.5-pro", phOpenLux}, {"code", "gpt-6.1", phOpenLux},
		{"code", "grok-4.7", phOpenLux}, {"code", "llama-4", phOpenLux},
	} {
		if _, got := ch(x.purpose, x.slug); got != x.want {
			t.Errorf("%s %s → %s，期望 %s", x.purpose, x.slug, got, x.want)
		}
	}
	// Kimi 两个用途都首选 OpenRouter，New API 备用
	for _, p := range []string{"chat", "code"} {
		if r, _ := ch(p, "kimi-k3.1"); r.BackupChannelID != phOpenLux {
			t.Fatalf("kimi %s 应有 New API 备用：%+v", p, r)
		}
	}
	// 国产开源长程：provider 偏好 fp8 及以上、require_parameters、allow_fallbacks、按价格
	r, _ := ch("code", "deepseek-v4")
	p := r.ProviderPrefs
	if p == nil || strings.Join(p.Quantizations, ",") != "fp8,mxfp8,fp16,bf16,fp32" || p.RequireParameters == nil || !*p.RequireParameters ||
		p.AllowFallbacks == nil || !*p.AllowFallbacks || p.Sort != "price" || slices.Contains(p.Quantizations, "unknown") {
		t.Fatalf("国产开源 provider：%+v", p)
	}
	// 规则顺序：同一用途先匹配先用；禁用的跳过
	rs := []routingRule{
		{Name: "a", Purpose: "chat", ChannelID: phOpenLux, Match: ruleMatch{SlugRegex: "^gpt"}},
		{Name: "b", Purpose: "chat", ChannelID: phOpenRouter},
		{Name: "c", Purpose: "code", ChannelID: phOpenLux},
	}
	if validateRules(rs) != "" {
		t.Fatal("规则校验")
	}
	if pickRule(rs, "chat", "GPT-6", "openai-gpt", classClosed).Name != "a" || pickRule(rs, "chat", "claude", "claude", classClosed).Name != "b" || pickRule(rs, "code", "gpt", "", "").Name != "c" {
		t.Fatal("顺序 / 用途")
	}
	off := false
	rs[0].Enabled = &off
	if pickRule(rs, "chat", "gpt-6", "openai-gpt", classClosed).Name != "b" {
		t.Fatal("禁用的规则应跳过")
	}
	for _, bad := range [][]routingRule{
		{{Name: "", Purpose: "chat", ChannelID: phOpenLux}},
		{{Name: "x", Purpose: "media", ChannelID: phOpenLux}},
		{{Name: "x", Purpose: "chat", ChannelID: "$other"}},
		{{Name: "x", Purpose: "chat", ChannelID: phOpenLux, BackupChannelID: phOpenLux}},
		{{Name: "x", Purpose: "chat", ChannelID: phOpenLux, Match: ruleMatch{Classes: []string{"proprietary"}}}},
		{{Name: "x", Purpose: "chat", ChannelID: phOpenLux, Match: ruleMatch{SlugRegex: "("}}},
		{{Name: "x", Purpose: "chat", ChannelID: phOpenRouter, ProviderPrefs: &orProvider{Quantizations: []string{"fp7"}}}},
	} {
		if validateRules(bad) == "" {
			t.Errorf("应拒绝 %+v", bad)
		}
	}
}

// fakeModelsUp：/models 返回给定的模型列表；/chat/completions 按 fail 决定 500 或流式返回 text。
func fakeModelsUp(t *testing.T, ids []string, text string, fail bool) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/models"):
			var parts []string
			for _, id := range ids {
				parts = append(parts, fmt.Sprintf(`{"id":%q}`, id))
			}
			fmt.Fprintf(w, `{"data":[%s]}`, strings.Join(parts, ","))
		case strings.HasSuffix(r.URL.Path, "/chat/completions"):
			if fail {
				http.Error(w, "boom", 500)
				return
			}
			sseChunks(w, fmt.Sprintf(`{"choices":[{"delta":{"content":%q}}]}`, text), `{"choices":[],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestRoutingRulesE2E(t *testing.T) {
	e := newREnv(t)
	ctx := context.Background()
	or := fakeModelsUp(t, []string{"openai/gpt-6.1", "anthropic/claude-sonnet-5.5", "deepseek/deepseek-v4", "moonshotai/kimi-k3.1", "google/gemini-3.5-pro"}, "from-or", true)
	lux := fakeModelsUp(t, []string{"gpt-6.1", "claude-sonnet-5-5", "kimi-k3.1", "gemini-3.5-pro", "glm-5"}, "from-lux", false)
	c, b := e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "OpenRouter", "baseUrl": or.URL + "/api/v1", "keys": []string{"k1"}, "upstreamType": "openrouter"})
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	chOR := jsonOf[struct{ ID string }](b).ID
	chLux := e.channel(t, "OpenLux", lux.URL+"/v1")
	slugs := []string{"gpt-6.1", "claude-sonnet-5.5", "deepseek-v4", "kimi-k3.1", "gemini-3.5-pro", "glm-5", "grok-9"}
	ids := map[string]string{}
	for _, s := range slugs {
		ids[s] = e.model(t, s, chLux, nil)
	}
	_, _ = e.s.DB.Exec(ctx, `DELETE FROM model_routes WHERE upstream_name LIKE 'up-%'`) // 去掉创建模型时的占位路由
	// 手工路由：claude 在 New API 上（全部用途），规则不能动它
	e.routes(t, ids["claude-sonnet-5.5"], map[string]any{"channelId": chLux, "upstreamName": "claude-sonnet-5-5", "priority": 3})

	type side struct {
		Action, UpstreamName, ChannelID, ChannelName, Rule, Reason string
		FallbackToOtherChannel                                    bool
		Purposes                                                  []string
		Provider                                                  *orProvider
		Priority                                                  *int
	}
	type item struct {
		Slug, Family, Class string
		Chat, Code          side
		Backup              *side
	}
	type resp struct {
		DryRun   bool
		Items    []item
		Summary  map[string]int
		Missing  []map[string]any
		Channels map[string]map[string]any
	}
	run := func(path string, body map[string]any) resp {
		t.Helper()
		c, b := e.call("POST", api5+"/platform/routing/rules/"+path, e.tok, body)
		if c != 200 {
			t.Fatalf("%s：%d %s", path, c, b)
		}
		return jsonOf[resp](b)
	}
	byslug := func(r resp) map[string]item {
		m := map[string]item{}
		for _, it := range r.Items {
			m[it.Slug] = it
		}
		return m
	}
	countRoutes := func() int {
		var n int
		_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes`).Scan(&n)
		return n
	}

	// 默认模板（没保存过）+ 自动识别渠道（OpenRouter 按类型，OpenLux 按名称）
	before := countRoutes()
	pv := run("preview", map[string]any{})
	if !pv.DryRun || countRoutes() != before || pv.Channels["openrouter"]["id"] != chOR || pv.Channels["openlux"]["id"] != chLux {
		t.Fatalf("预览：%+v", pv)
	}
	m := byslug(pv)
	cell := func(slug, purpose, wantCh, wantAction string) side {
		t.Helper()
		sd := m[slug].Chat
		if purpose == "code" {
			sd = m[slug].Code
		}
		if sd.ChannelID != wantCh || sd.Action != wantAction {
			t.Fatalf("%s %s：得到 %s(%s) %s，期望 %s %s；%+v", slug, purpose, sd.ChannelName, sd.ChannelID, sd.Action, wantCh, wantAction, sd)
		}
		return sd
	}
	cell("gpt-6.1", "chat", chLux, "create")
	cell("gpt-6.1", "code", chLux, "create")
	cell("claude-sonnet-5.5", "chat", chOR, "create")
	cell("claude-sonnet-5.5", "code", chLux, "kept_manual") // 手工路由保留
	cell("deepseek-v4", "chat", chOR, "create")
	ds := cell("deepseek-v4", "code", chOR, "create")
	if ds.Provider == nil || strings.Join(ds.Provider.Quantizations, ",") != "fp8,mxfp8,fp16,bf16,fp32" || ds.Provider.RequireParameters == nil || !*ds.Provider.RequireParameters || ds.UpstreamName != "deepseek/deepseek-v4" {
		t.Fatalf("deepseek code provider：%+v", ds)
	}
	if m["deepseek-v4"].Family != "deepseek" || m["deepseek-v4"].Class != classOpenCN || !strings.Contains(ds.Rule, "国产开源") {
		t.Fatalf("家族 / 规则：%+v", m["deepseek-v4"])
	}
	cell("kimi-k3.1", "chat", chOR, "create")
	cell("kimi-k3.1", "code", chOR, "create")
	if bk := m["kimi-k3.1"].Backup; bk == nil || bk.ChannelID != chLux || bk.Action != "create" || bk.UpstreamName != "kimi-k3.1" || bk.Priority == nil || *bk.Priority != backupPriority || len(bk.Purposes) != 0 {
		t.Fatalf("kimi 备用：%+v", m["kimi-k3.1"].Backup)
	}
	if m["deepseek-v4"].Backup != nil || m["gpt-6.1"].Backup != nil {
		t.Fatal("非 Kimi 不应有备用路由")
	}
	cell("gemini-3.5-pro", "chat", chOR, "create")
	cell("gemini-3.5-pro", "code", chLux, "create")
	if gc := m["gemini-3.5-pro"].Code; gc.Provider != nil {
		t.Fatalf("New API 路由不应带 provider：%+v", gc)
	}
	// 找不到：glm-5 只在 New API → 两个用途都回退到 New API；grok-9 哪里都没有
	if g := cell("glm-5", "code", chLux, "create"); !g.FallbackToOtherChannel || g.Provider != nil {
		t.Fatalf("glm 回退：%+v", g)
	}
	cell("glm-5", "chat", chLux, "create")
	if g := m["grok-9"]; g.Chat.Action != "missing" || g.Code.Action != "missing" {
		t.Fatalf("grok-9：%+v", g)
	}
	if len(pv.Missing) != 2 {
		t.Fatalf("missing 列表：%+v", pv.Missing)
	}
	// 关闭 fallbackToOtherChannel：glm-5 的两个用途都“找不到”
	nf := byslug(run("preview", map[string]any{"fallbackToOtherChannel": false}))
	if nf["glm-5"].Chat.Action != "missing" || nf["glm-5"].Code.Action != "missing" {
		t.Fatalf("关闭回退：%+v", nf["glm-5"])
	}

	// 应用；幂等
	ap := run("apply", map[string]any{})
	if ap.DryRun || ap.Summary["create"] != 11 || ap.Summary["kept_manual"] != 1 {
		t.Fatalf("应用：%+v", ap.Summary)
	}
	afterApply := countRoutes()
	if afterApply != before+12 { // 11 条用途路由 + 1 条 Kimi 备用
		t.Fatalf("路由数：%d → %d", before, afterApply)
	}
	var prov []byte
	_ = e.s.DB.QueryRow(ctx, `SELECT extra FROM model_routes WHERE model_id=$1 AND managed='auto:code'`, ids["deepseek-v4"]).Scan(&prov)
	if ps := strings.ReplaceAll(string(prov), " ", ""); !strings.Contains(ps, `"require_parameters":true`) || !strings.Contains(ps, `"fp8"`) {
		t.Fatalf("写入的 provider：%s", prov)
	}
	var kimiOR, kimiBackup int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1 AND channel_id=$2 AND managed IN ('auto:chat','auto:code')`, ids["kimi-k3.1"], chOR).Scan(&kimiOR)
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1 AND channel_id=$2 AND managed='auto:backup' AND priority=$3 AND cardinality(purposes)=0`, ids["kimi-k3.1"], chLux, backupPriority).Scan(&kimiBackup)
	if kimiOR != 2 || kimiBackup != 1 {
		t.Fatalf("kimi 路由：OpenRouter %d，备用 %d", kimiOR, kimiBackup)
	}
	again := run("apply", map[string]any{})
	if again.Summary["create"] != 0 || again.Summary["update"] != 0 || countRoutes() != afterApply || byslug(again)["kimi-k3.1"].Backup.Action != "unchanged" {
		t.Fatalf("幂等：%+v", again.Summary)
	}
	var mp int
	_ = e.s.DB.QueryRow(ctx, `SELECT priority FROM model_routes WHERE model_id=$1 AND managed=''`, ids["claude-sonnet-5.5"]).Scan(&mp)
	if mp != 3 {
		t.Fatalf("手工路由被改动：%d", mp)
	}
	// 管理端保存路由时回传 auto:backup 也被接受
	if c, b := e.call("GET", api5+"/platform/models/"+ids["kimi-k3.1"]+"/routes", e.tok, nil); c != 200 || !strings.Contains(string(b), managedBackup) {
		t.Fatalf("路由回显：%d %s", c, b)
	}

	// OpenRouter 全部失败时 Kimi 回落到 New API 的备用路由
	redeemAmount(t, e.env, e.tok, e.tok, map[string]any{"amount": 50})
	routeBreaker.reset()
	if c, b := e.send("kimi-k3.1", nil); c != 200 || !strings.Contains(b, "from-lux") {
		t.Fatalf("Kimi 备用：%d %s", c, b)
	}

	// 改规则：只保留日常规则 → code 用途 no_rule；不 prune 时保留，prune 时删除自动路由与不再需要的备用路由
	chatOnly := []map[string]any{{"name": "日常全部走 OpenRouter", "purpose": "chat", "channelId": "$openrouter"}}
	np := run("apply", map[string]any{"rules": chatOnly})
	if npi := byslug(np)["deepseek-v4"]; npi.Code.Action != "no_rule" || byslug(np)["kimi-k3.1"].Backup.Action != "stale" {
		t.Fatalf("no_rule：%+v", np.Summary)
	}
	var nCode int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE managed='auto:code'`).Scan(&nCode)
	if nCode == 0 {
		t.Fatal("不 prune 时不应删除 code 自动路由")
	}
	pr := run("apply", map[string]any{"rules": chatOnly, "prune": true})
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE managed IN ('auto:code','auto:backup')`).Scan(&nCode)
	if nCode != 0 || pr.Summary["delete"] == 0 {
		t.Fatalf("prune 后仍有 %d 条：%+v", nCode, pr.Summary)
	}
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM model_routes WHERE model_id=$1 AND managed=''`, ids["claude-sonnet-5.5"]).Scan(&nCode)
	if nCode != 1 {
		t.Fatal("prune 不应删除手工路由")
	}

	// 保存规则：校验、回显
	if c, _ := e.call("PUT", api5+"/platform/routing/rules", e.tok, map[string]any{"rules": []map[string]any{{"name": "x", "purpose": "media", "channelId": "$openlux"}}}); c != 400 {
		t.Fatalf("非法规则应 400：%d", c)
	}
	if c, _ := e.call("PUT", api5+"/platform/routing/rules", e.tok, map[string]any{"rules": []map[string]any{}, "channels": map[string]any{"openlux": "00000000-0000-4000-8000-000000000000"}}); c != 400 {
		t.Fatalf("不存在的渠道应 400：%d", c)
	}
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/routing/rules", e.tok, nil)))
	if st["saved"] != false || len(st["template"].([]any)) != 7 {
		t.Fatalf("GET 规则：%v", st)
	}
	c, b = e.call("PUT", api5+"/platform/routing/rules", e.tok, map[string]any{"rules": defaultRulesTemplate(), "channels": map[string]any{"openrouter": chOR, "openlux": chLux}})
	if c != 200 || jsonOf[map[string]any](b)["saved"] != true {
		t.Fatalf("保存规则：%d %s", c, b)
	}

	// 渠道识别歧义：再来一个名称含 OpenLux 的渠道 → 未映射时 409，映射后可用
	e.channel(t, "OpenLux-备用", lux.URL+"/v1")
	_, _ = e.call("PUT", api5+"/platform/routing/rules", e.tok, map[string]any{"rules": defaultRulesTemplate()})
	c, b = e.call("POST", api5+"/platform/routing/rules/preview", e.tok, map[string]any{})
	if c != 409 || errCode(b) != "rules.channel_ambiguous" || !strings.Contains(string(b), "candidates") {
		t.Fatalf("歧义：%d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/platform/routing/rules/preview", e.tok, map[string]any{"channels": map[string]any{"openlux": chLux}}); c != 200 {
		t.Fatalf("映射后：%d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/platform/routing/rules/preview", e.tok, map[string]any{"codeChannelId": chLux}); c != 200 {
		t.Fatalf("codeChannelId 别名：%d %s", c, b)
	}

	// 家族覆盖：把 deepseek 标成闭源 → 长程走 New API
	if c, b := e.call("PATCH", api5+"/platform/models/"+ids["deepseek-v4"], e.tok, map[string]any{"classOverride": "closed"}); c != 204 {
		t.Fatalf("覆盖：%d %s", c, b)
	}
	if c, _ := e.call("PATCH", api5+"/platform/models/"+ids["deepseek-v4"], e.tok, map[string]any{"classOverride": "x"}); c != 400 {
		t.Fatal("非法类别应 400")
	}
	ov := byslug(run("preview", map[string]any{"channels": map[string]any{"openlux": chLux}}))
	// New API 上没有 deepseek：命中“闭源走 New API”后回退到 OpenRouter 上的同名模型
	if d := ov["deepseek-v4"]; d.Class != classClosed || !strings.Contains(d.Code.Rule, "闭源") || !d.Code.FallbackToOtherChannel || d.Code.ChannelID != chOR {
		t.Fatalf("覆盖后：%+v", ov["deepseek-v4"])
	}

	// 权限
	user := extUser(t, e.env, e.tok, "u3@x.com")
	for _, x := range []struct{ m, p string }{{"GET", "/platform/routing/rules"}, {"PUT", "/platform/routing/rules"}, {"POST", "/platform/routing/rules/preview"}, {"POST", "/platform/routing/rules/apply"}} {
		if c, _ := e.call(x.m, api5+x.p, user, map[string]any{}); c != 403 {
			t.Fatalf("普通用户 %s %s 应 403：%d", x.m, x.p, c)
		}
	}
}
