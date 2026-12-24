package httpapi

import (
	"encoding/json"
	"testing"
)

func hm(slug string, ctx int, vision bool) *modelInfo {
	m := &modelInfo{Slug: slug, DisplayName: slug, ContextWindow: ctx}
	if vision {
		m.Caps = []string{"vision"}
	}
	return m
}

func hybridTestCfg() hybridCfg {
	c := defaultHybrid()
	c.Enabled = true
	c.Slots = map[string][]string{
		slotFast: {"flash-lite"}, slotStandard: {"flash", "sonnet"}, slotStrong: {"opus", "sonnet"},
		slotCode: {"codex", "sonnet"}, slotVision: {"gemini-vision"},
	}
	return c
}

func loadFrom(avail map[string]*modelInfo) func(string) *modelInfo {
	return func(s string) *modelInfo { return avail[s] }
}

func TestClassifyHybrid(t *testing.T) {
	cases := []struct {
		name string
		sg   hybridSignal
		want string
	}{
		{"greeting", hybridSignal{Text: "你好"}, slotFast},
		{"daily", hybridSignal{Text: "帮我把这段话润色一下，让它更自然一点，谢谢你。"}, slotStandard},
		{"research", hybridSignal{Text: "调研一下", Research: true}, slotStrong},
		{"code mode", hybridSignal{Text: "修复它", CodeMode: true}, slotCode},
		{"code block", hybridSignal{Text: "请重构并优化下面的函数，分析复杂度：\n```go\nfunc a() {}\n```"}, slotCode},
		{"hard", hybridSignal{Text: "请严谨地推导并证明这个算法的复杂度，一步一步分析并对比方案。"}, slotStrong},
	}
	for _, c := range cases {
		if got := classifyHybrid(c.sg, "balanced").Slot; got != c.want {
			t.Errorf("%s: got %s want %s", c.name, got, c.want)
		}
	}
}

func TestPickHybridPlanTier(t *testing.T) {
	cfg := hybridTestCfg()
	sg := hybridSignal{Text: "请严谨地推导并证明这个算法的复杂度，一步一步分析并对比方案。"}
	pro := loadFrom(map[string]*modelInfo{"opus": hm("opus", 0, false), "sonnet": hm("sonnet", 0, false)})
	if p := pickHybrid(cfg, sg, pro); p == nil || p.Model.Slug != "opus" {
		t.Fatalf("pro should get opus: %+v", p)
	}
	plus := loadFrom(map[string]*modelInfo{"sonnet": hm("sonnet", 0, false)}) // opus 对该用户不可用
	if p := pickHybrid(cfg, sg, plus); p == nil || p.Model.Slug != "sonnet" {
		t.Fatalf("plus should fall to sonnet: %+v", p)
	}
}

func TestPickHybridFallbackSlotAndNone(t *testing.T) {
	cfg := hybridTestCfg()
	only := loadFrom(map[string]*modelInfo{"flash": hm("flash", 0, false)})
	p := pickHybrid(cfg, hybridSignal{Text: "你好"}, only) // fast 无可用 → standard
	if p == nil || p.Model.Slug != "flash" || p.Slot != slotStandard || p.Want != slotFast {
		t.Fatalf("fallback wrong: %+v", p)
	}
	if pickHybrid(cfg, hybridSignal{Text: "你好"}, loadFrom(nil)) != nil {
		t.Fatal("expected nil when nothing usable")
	}
}

func TestPickHybridVision(t *testing.T) {
	cfg := hybridTestCfg()
	avail := loadFrom(map[string]*modelInfo{"flash": hm("flash", 0, false), "gemini-vision": hm("gemini-vision", 0, true)})
	p := pickHybrid(cfg, hybridSignal{Text: "这张图里是什么", Images: true}, avail)
	if p == nil || p.Model.Slug != "gemini-vision" {
		t.Fatalf("image should go to vision model: %+v", p)
	}
	avail2 := loadFrom(map[string]*modelInfo{"flash": hm("flash", 0, true)})
	if p := pickHybrid(cfg, hybridSignal{Text: "这张图里是什么", Images: true}, avail2); p == nil || p.Model.Slug != "flash" {
		t.Fatalf("vision-capable standard model should be used: %+v", p)
	}
}

func TestPickHybridContextWindow(t *testing.T) {
	cfg := hybridTestCfg()
	long := make([]rune, 20000)
	for i := range long {
		long[i] = '字'
	}
	avail := loadFrom(map[string]*modelInfo{"flash": hm("flash", 4000, false), "sonnet": hm("sonnet", 200000, false)})
	p := pickHybrid(cfg, hybridSignal{Text: string(long)}, avail)
	if p == nil || p.Model.Slug != "sonnet" {
		t.Fatalf("small-context model must be skipped: %+v", p)
	}
}

func TestValidateHybridRouting(t *testing.T) {
	ok := `{"enabled":true,"slots":{"standard":["a","a"," b "],"fast":["c"]}}`
	out, msg := validateHybridRouting(json.RawMessage(ok))
	if msg != "" {
		t.Fatal(msg)
	}
	var c hybridCfg
	_ = json.Unmarshal(out, &c)
	if len(c.Slots["standard"]) != 2 || c.Slots["standard"][1] != "b" || c.DisplayName != "混合模式" {
		t.Fatalf("not normalized: %+v", c)
	}
	for _, bad := range []string{
		`{"enabled":true,"slots":{"fast":["a"]}}`, // 缺 standard
		`{"slots":{"weird":["a"]}}`,               // 未知槽位
		`{"slots":{"standard":["auto"]}}`,         // 自引用
		`{"sensitivity":"x"}`,                     // 非法灵敏度
		`{"unknown":1}`,                           // 未知字段
	} {
		if _, msg := validateHybridRouting(json.RawMessage(bad)); msg == "" {
			t.Errorf("should reject %s", bad)
		}
	}
}
