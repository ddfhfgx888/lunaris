package httpapi

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

// 一批真实模型名的匹配与思考档位（含 厂商/ 前缀、:tag、大小写、日期后缀）。
func TestPresetMatchTable(t *testing.T) {
	cases := []struct {
		name   string
		rule   string // 期望命中的规则 id；空表示只检查其余字段
		kind   string
		rType  string   // reasoning.type，空表示没有 reasoning 配置
		levels []string // 期望的档位 id；nil 表示不检查
		caps   []string // 必须包含的能力
		minCtx int
	}{
		{name: "gpt-4o-2024-08-06", rule: "gpt-4o", rType: "", caps: []string{"vision", "tools"}, minCtx: 128000},
		{name: "OpenAI/GPT-4o-Mini", kind: "chat", caps: []string{"vision"}, minCtx: 128000},
		{name: "o3-mini-high", rule: "o3-mini", rType: "effort", levels: []string{"low", "medium", "high"}, caps: []string{"reasoning"}, minCtx: 200000},
		{name: "o1-preview", rType: "none", caps: []string{"reasoning"}},
		{name: "gpt-5", rType: "effort", caps: []string{"reasoning", "vision"}, minCtx: 400000},
		{name: "gpt-5-mini:free", rType: "effort", minCtx: 400000},
		{name: "claude-3-7-sonnet-20250219", rule: "claude-3-7-sonnet", rType: "budget", levels: []string{"low", "medium", "high"}, caps: []string{"vision", "reasoning"}, minCtx: 200000},
		{name: "anthropic/claude-sonnet-4-20250514", rType: "budget", minCtx: 200000},
		{name: "claude-fable-5.2", rule: "claude-fable-5-2", rType: "effort", levels: []string{"low", "medium", "high", "xhigh", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "claude-sonnet-5-5", rule: "claude-sonnet-5-5", rType: "effort", levels: []string{"low", "medium", "high", "xhigh", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "us.anthropic.claude-3-5-sonnet-20241022-v2:0", rType: "", caps: []string{"vision", "tools"}, minCtx: 200000},
		{name: "claude-3-5-haiku-latest", caps: []string{"tools"}, minCtx: 200000},
		{name: "gemini-2.5-pro-preview", rType: "effort", caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "gemini-4-carbon", rule: "gemini-4-carbon", rType: "effort", levels: []string{"low", "medium", "high"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "gemini-4-hydrogen", rule: "gemini-4-hydrogen", rType: "effort", levels: []string{"low", "medium", "high"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "gemini-4-neon", rule: "gemini-4-neon", rType: "effort", levels: []string{"low", "medium", "high"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "gpt-6.1-terra", rule: "gpt-6-1-terra", rType: "effort", levels: []string{"none", "low", "medium", "high", "xhigh", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "gpt-6.2-astra", rule: "gpt-6-2-astra", rType: "effort", levels: []string{"none", "low", "medium", "high", "xhigh", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "gpt-6.2-sol", rule: "gpt-6-2-sol", rType: "effort", levels: []string{"none", "low", "medium", "high", "xhigh", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "qwen4-max", rule: "qwen4-max", rType: "effort", levels: []string{"none", "low", "medium", "high", "xhigh"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "qwen4-35b-a3b", rule: "qwen4-35b-a3b", rType: "effort", levels: []string{"none", "low", "medium", "high", "xhigh"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "deepseek-v4.1-flash-1017", rule: "deepseek-v4-1-flash", rType: "effort", levels: []string{"none", "low", "medium", "high", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "deepseek-v4-pro-0813", rule: "deepseek-v4-pro", rType: "effort", levels: []string{"none", "low", "medium", "high", "max"}, caps: []string{"tools", "reasoning"}, minCtx: 1000000},
		{name: "kimi-k3.1-pro", rule: "kimi-k3-1-pro", rType: "effort", levels: []string{"low", "medium", "high", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "minimax-m4", rule: "minimax-m4", rType: "effort", levels: []string{"low", "medium", "high", "xhigh", "max"}, caps: []string{"vision", "reasoning"}, minCtx: 1000000},
		{name: "glm-5.4", rule: "glm-5-4", rType: "effort", levels: []string{"none", "low", "medium", "high", "max"}, caps: []string{"tools", "reasoning"}, minCtx: 1000000},
		{name: "hy4", rule: "hy4", rType: "effort", levels: []string{"none", "low", "medium", "high"}, caps: []string{"tools", "reasoning"}, minCtx: 200000},
		{name: "hy4-flash", rule: "hy4-flash", rType: "effort", levels: []string{"none", "low", "medium", "high"}, caps: []string{"tools", "reasoning"}, minCtx: 200000},
		{name: "step-5", rule: "step-4-plus-fallback", rType: "effort", levels: []string{"low", "medium", "high"}, caps: []string{"vision", "reasoning"}, minCtx: 200000},
		{name: "models/gemini-2.0-flash", caps: []string{"vision"}, minCtx: 1000000},
		{name: "deepseek-r1-distill-qwen-32b", rType: "none", caps: []string{"reasoning"}},
		{name: "deepseek-ai/DeepSeek-V3", rType: "", minCtx: 60000},
		{name: "deepseek-reasoner", rType: "none", caps: []string{"reasoning"}},
		{name: "qwen3-235b-a22b-thinking-2507", rule: "qwen3-thinking", rType: "none", caps: []string{"reasoning"}, minCtx: 200000},
		{name: "Qwen/Qwen3-32B", rType: "toggle", caps: []string{"reasoning"}},
		{name: "glm-4.5", rType: "toggle", levels: []string{"on", "off"}},
		{name: "THUDM/GLM-Z1-32B-0414", rType: "none", caps: []string{"reasoning"}},
		{name: "grok-3-mini", rType: "effort", caps: []string{"reasoning"}},
		{name: "grok-4", rType: "none", caps: []string{"reasoning", "vision"}, minCtx: 256000},
		{name: "kimi-k2-0905-preview", minCtx: 200000},
		{name: "meta-llama/Llama-3.3-70B-Instruct", minCtx: 128000},
		{name: "mistral-large-latest", minCtx: 128000},
		{name: "doubao-seed-1-6-250615", rType: "toggle", caps: []string{"reasoning"}},
		{name: "text-embedding-3-small", kind: "embedding", caps: []string{"embedding"}},
		{name: "BAAI/bge-m3", kind: "embedding"},
		{name: "dall-e-3", kind: "image_gen"},
		{name: "whisper-1", kind: "transcription"},
	}
	for _, c := range cases {
		p := matchPreset(c.name)
		if p == nil {
			t.Errorf("%s 没有匹配到预设", c.name)
			continue
		}
		if c.rule != "" && p.ID != c.rule {
			t.Errorf("%s: 命中规则 %s，期望 %s", c.name, p.ID, c.rule)
		}
		if c.kind != "" && p.kind() != c.kind {
			t.Errorf("%s: kind=%s，期望 %s", c.name, p.kind(), c.kind)
		}
		rt := ""
		var lv []string
		if p.Reasoning != nil {
			rt = p.Reasoning.Type
			for _, l := range p.Reasoning.Levels {
				lv = append(lv, l.ID)
			}
		}
		if rt != c.rType {
			t.Errorf("%s: reasoning.type=%q，期望 %q", c.name, rt, c.rType)
		}
		if c.levels != nil && !slices.Equal(lv, c.levels) {
			t.Errorf("%s: 档位 %v，期望 %v", c.name, lv, c.levels)
		}
		for _, cp := range c.caps {
			if !slices.Contains(p.Capabilities, cp) {
				t.Errorf("%s: 缺少能力 %s（有 %v）", c.name, cp, p.Capabilities)
			}
		}
		if p.ContextWindow < c.minCtx {
			t.Errorf("%s: 上下文 %d 小于期望 %d", c.name, p.ContextWindow, c.minCtx)
		}
		if len(p.Source) == 0 || p.UpdatedAt == "" {
			t.Errorf("%s: 缺少 source / updatedAt", c.name)
		}
	}
	for _, n := range []string{"totally-unknown-model", "", "acme/zzz-9000"} {
		if matchPreset(n) != nil {
			t.Errorf("%q 不应匹配", n)
		}
	}
	// 非聊天模型默认不启用
	if p := matchPreset("text-embedding-3-small"); p == nil || p.enabledByDefault() {
		t.Error("嵌入模型应默认不启用")
	}
	if p := matchPreset("gpt-4o"); p == nil || !p.enabledByDefault() {
		t.Error("聊天模型应默认启用")
	}
}

func TestNormalizeModelName(t *testing.T) {
	for in, want := range map[string]string{
		"deepseek-ai/DeepSeek-R1":       "deepseek-r1",
		"openai/gpt-4o:free":            "gpt-4o",
		"  Claude-3-Opus ":              "claude-3-opus",
		"us.anthropic.claude-3-haiku:0": "claude-3-haiku",
		"models/gemini-1.5-pro":         "gemini-1.5-pro",
	} {
		if got := normalizeModelName(in); got != want {
			t.Errorf("normalizeModelName(%q)=%q，期望 %q", in, got, want)
		}
	}
}

// 嵌入 JSON 的整体合法性：能加载（正则可编译、必填字段、档位合规、id 不重复），并且规模与覆盖面达标。
func TestEmbeddedPresetsValid(t *testing.T) {
	lib, err := loadPresetLibrary(presetFS, "presets")
	if err != nil {
		t.Fatal(err)
	}
	if len(lib.rules) < 300 {
		t.Fatalf("规则只有 %d 条，期望几百条", len(lib.rules))
	}
	if lib.meta.Version < 1 || len(lib.meta.Sources) == 0 {
		t.Fatalf("元数据不完整: %+v", lib.meta)
	}
	ids := map[string]bool{}
	for _, r := range lib.rules {
		if ids[r.ID] {
			t.Errorf("id 重复: %s", r.ID)
		}
		ids[r.ID] = true
		if r.Family == "" || len(r.Patterns) == 0 || len(r.Source) == 0 || r.UpdatedAt == "" {
			t.Errorf("%s: 缺少 family / patterns / source / updatedAt", r.ID)
		}
		if r.ContextWindow < 0 || r.MaxOutput < 0 || (r.ContextWindow > 0 && r.MaxOutput > r.ContextWindow) {
			t.Errorf("%s: contextWindow=%d maxOutput=%d 不合理", r.ID, r.ContextWindow, r.MaxOutput)
		}
		if r.TemperatureMin != nil && r.TemperatureMax != nil && *r.TemperatureMin > *r.TemperatureMax {
			t.Errorf("%s: temperature 范围颠倒", r.ID)
		}
		if r.kind() == "chat" && r.Reasoning != nil && r.Reasoning.Type != "none" {
			if !slices.Contains(r.Capabilities, "reasoning") {
				t.Errorf("%s: 有思考档位但能力里没有 reasoning", r.ID)
			}
			seen := map[string]bool{}
			for _, l := range r.Reasoning.Levels {
				if !levelIDRe.MatchString(l.ID) || seen[l.ID] {
					t.Errorf("%s: 档位 id %q 不合规或重复", r.ID, l.ID)
				}
				seen[l.ID] = true
			}
			if r.Reasoning.Default != "" && !seen[r.Reasoning.Default] {
				t.Errorf("%s: 默认档位 %q 不在档位列表中", r.ID, r.Reasoning.Default)
			}
		}
	}
	vendors := map[string]bool{}
	for _, v := range lib.vendors {
		vendors[v.Vendor] = true
	}
	for _, want := range []string{"openai", "anthropic", "google", "deepseek", "qwen", "zhipu", "moonshot", "xai", "meta", "mistral", "doubao", "minimax", "baidu", "tencent"} {
		if !vendors[want] {
			t.Errorf("缺少厂商 %s", want)
		}
	}
}

// ---------- 联网更新 ----------

const fakeLiteLLM = `{
 "sample_spec": {"max_tokens": "x"},
 "gpt-4o": {"max_input_tokens": 200000, "max_output_tokens": 20000, "mode": "chat", "supports_vision": true, "supports_function_calling": true},
 "openai/acme-newmodel-1": {"max_input_tokens": 50000, "max_output_tokens": 4000, "mode": "chat", "supports_vision": true, "supports_function_calling": true, "supports_reasoning": true},
 "acme-embed-1": {"max_input_tokens": 8192, "max_output_tokens": 1536, "mode": "embedding"}
}`

const fakeModelsDev = `{
 "openai": {"models": {"gpt-4o": {"limit": {"context": 200000, "output": 20000}, "modalities": {"input": ["text","image"], "output": ["text"]}, "tool_call": true}}},
 "acme": {"models": {"acme-newmodel-1": {"limit": {"context": 50000, "output": 4000}, "modalities": {"input": ["text","image"], "output": ["text"]}, "tool_call": true, "reasoning": true}}}
}`

func TestRefreshModelPresets(t *testing.T) {
	e := newREnv(t)
	t.Cleanup(func() {
		overlayMu.Lock()
		overlayPtr.Store(nil)
		overlayLoad, overlayStamp = false, overlayStamp.Truncate(0)
		overlayMu.Unlock()
	})
	mk := func(status int, body string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
		}))
	}
	lite, dev, or := mk(200, fakeLiteLLM), mk(200, fakeModelsDev), mk(500, "boom")
	defer lite.Close()
	defer dev.Close()
	defer or.Close()
	old := presetSourceURLs
	presetSourceURLs = map[string]string{"litellm": lite.URL, "models.dev": dev.URL, "openrouter": or.URL}
	defer func() { presetSourceURLs = old }()

	before := matchPreset("gpt-4o")
	if before == nil || before.ContextWindow == 200000 {
		t.Fatalf("前置条件不成立: %+v", before)
	}
	if matchPreset("acme-newmodel-1") != nil {
		t.Fatal("前置条件：acme-newmodel-1 不应在内置库里")
	}

	// 非管理员不能刷新（第二个注册的用户不是平台管理员）
	if code, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u2@x.com", "password": "password1"}); code == 201 {
		utok := jsonOf[tokenPair](b).AccessToken
		if c, _ := e.call("POST", api5+"/platform/model-presets/refresh", utok, nil); c != 403 {
			t.Fatalf("普通用户应 403: %d", c)
		}
	}

	code, b := e.call("POST", api5+"/platform/model-presets/refresh", e.tok, nil)
	if code != 200 {
		t.Fatalf("refresh: %d %s", code, b)
	}
	res := jsonOf[struct {
		Sources []struct {
			Name  string
			OK    bool
			Count int
			Error string
		}
		Updated   int
		Total     int
		UpdatedAt string
	}](b)
	if len(res.Sources) != 3 || !res.Sources[0].OK || !res.Sources[1].OK || res.Sources[2].OK || res.Sources[2].Error == "" {
		t.Fatalf("来源结果不对（openrouter 应失败被跳过）: %s", b)
	}
	if res.Sources[0].Count != 3 || res.Sources[1].Count != 2 {
		t.Fatalf("来源条数: %s", b)
	}
	if res.Updated < 2 || res.Total < 3 || res.UpdatedAt == "" {
		t.Fatalf("updated/total: %s", b)
	}

	// 内置规则：两个来源一致的上下文 / 输出覆盖内置值，reasoning 写法不动
	p := matchPreset("gpt-4o")
	if p == nil || p.ContextWindow != 200000 || p.MaxOutput != 20000 || !p.overlay || !slices.Contains(p.Source, "litellm") {
		t.Fatalf("覆盖层未生效: %+v", p)
	}
	if (p.Reasoning == nil) != (before.Reasoning == nil) || p.ID != before.ID {
		t.Fatalf("覆盖层不应改动规则与 reasoning: %+v", p)
	}
	// 内置库没有的新模型：按事实合成
	np := matchPreset("openai/acme-newmodel-1")
	if np == nil || np.ContextWindow != 50000 || np.MaxOutput != 4000 || !slices.Contains(np.Capabilities, "vision") || !slices.Contains(np.Capabilities, "reasoning") {
		t.Fatalf("合成预设: %+v", np)
	}
	// 接口返回里带 source 与 matchedRule
	pr := jsonOf[struct {
		Matched bool
		Preset  struct {
			MatchedRule   string
			Source        []string
			ContextWindow int
		}
	}](mustBody(e.call("GET", api5+"/platform/model-presets?name=gpt-4o", e.tok, nil)))
	if !pr.Matched || pr.Preset.MatchedRule == "" || len(pr.Preset.Source) == 0 || pr.Preset.ContextWindow != 200000 {
		t.Fatalf("预设接口: %+v", pr)
	}
	// 概要
	sum := string(mustBody(e.call("GET", api5+"/platform/model-presets", e.tok, nil)))
	for _, k := range []string{`"rules"`, `"sources"`, `"version"`, `"updatedAt"`, `"active":true`} {
		if !strings.Contains(sum, k) {
			t.Fatalf("概要缺少 %s: %s", k, sum)
		}
	}
	// 清除覆盖层后恢复内置值
	if c, _ := e.call("DELETE", api5+"/platform/model-presets/overlay", e.tok, nil); c != 204 {
		t.Fatalf("clear: %d", c)
	}
	if p := matchPreset("gpt-4o"); p == nil || p.ContextWindow != before.ContextWindow || p.overlay {
		t.Fatalf("清除后应恢复: %+v", p)
	}
	if matchPreset("acme-newmodel-1") != nil {
		t.Fatal("清除后合成的预设应消失")
	}

	// 所有来源都失败：502，库不变
	presetSourceURLs = map[string]string{"litellm": or.URL, "models.dev": or.URL, "openrouter": or.URL}
	if c, b := e.call("POST", api5+"/platform/model-presets/refresh", e.tok, nil); c != 502 || !strings.Contains(string(b), "presets.refresh_failed") {
		t.Fatalf("全部失败应 502: %d %s", c, b)
	}
	if matchPreset("acme-newmodel-1") != nil {
		t.Fatal("全部失败不应写入覆盖层")
	}
}

func TestConsensus(t *testing.T) {
	if v, ok := consensus([]int{0, 100, 200, 100}); v != 100 || !ok {
		t.Errorf("consensus=%d %v", v, ok)
	}
	if v, ok := consensus([]int{0, 300, 200}); v != 300 || ok {
		t.Errorf("无一致时取第一个: %d %v", v, ok)
	}
}
