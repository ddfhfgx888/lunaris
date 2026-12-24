package httpapi

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAutoTier(t *testing.T) {
	long := strings.Repeat("这是一段很长的背景材料。", 130)
	for _, c := range []struct {
		name     string
		text     string
		files    bool
		research bool
		min, max int
	}{
		{"寒暄", "你好", false, false, 0, 0},
		{"英文寒暄", "hello!", false, false, 0, 0},
		{"简单问答", "北京是哪个国家的首都？", false, false, 0, 1},
		{"代码", "帮我调试这段代码：\n```go\nfunc main() {}\n```\n报错 panic，分析并发死锁原因", false, false, 3, 4},
		{"数学", "求解方程 3x + 5 = 20，并一步一步推导", false, false, 3, 4},
		{"长材料", long, false, false, 3, 4},
		{"研究模式", "猫为什么爱睡觉", false, true, 3, 4},
		{"带文件", "总结一下这份文件的要点", true, false, 1, 2},
	} {
		if got := autoTier(c.text, c.files, c.research, false); got < c.min || got > c.max {
			t.Errorf("%s: 等级 %d 不在 [%d,%d]", c.name, got, c.min, c.max)
		}
	}
}

func TestPickAutoLevel(t *testing.T) {
	// DeepSeek：关闭 / 低 / 高 / 最大
	ds := []reasoningLevel{{ID: "none", Value: "none"}, {ID: "low", Value: "low"}, {ID: "high", Value: "high"}, {ID: "max", Value: "max"}}
	for tier, want := range map[int]string{0: "none", 1: "low", 2: "low", 3: "high", 4: "max"} {
		if got := pickAutoLevel(ds, tier, "balanced"); got != want {
			t.Errorf("DeepSeek 等级 %d：得到 %s 想要 %s", tier, got, want)
		}
	}
	// 三档、没有关闭档：寒暄用最低档，最难用最高档
	three := []reasoningLevel{{ID: "low", Value: "low"}, {ID: "medium", Value: "medium"}, {ID: "high", Value: "high"}}
	if got := pickAutoLevel(three, 0, "balanced"); got != "low" {
		t.Errorf("三档寒暄应选 low，得到 %s", got)
	}
	if got := pickAutoLevel(three, 4, "balanced"); got != "high" {
		t.Errorf("三档最难应选 high，得到 %s", got)
	}
	// 开关式：开 / 关
	tg := []reasoningLevel{{ID: "off", Value: false}, {ID: "on", Value: true}}
	if got := pickAutoLevel(tg, 0, "balanced"); got != "off" {
		t.Errorf("开关式寒暄应关闭，得到 %s", got)
	}
	if got := pickAutoLevel(tg, 3, "balanced"); got != "on" {
		t.Errorf("开关式难题应开启，得到 %s", got)
	}
	// 灵敏度
	if got := pickAutoLevel(ds, 1, "high"); got != "low" && got != "high" {
		t.Errorf("灵敏度 high：%s", got)
	}
	if got := pickAutoLevel(ds, 1, "low"); got != "none" {
		t.Errorf("灵敏度 low 应更省（关闭），得到 %s", got)
	}
	if pickAutoLevel(nil, 3, "balanced") != "" {
		t.Error("没有档位应返回空")
	}
}

// 发送 effort=auto：服务端按问题挑一档，reasoning.info 里带上实际用的档位和 auto 标记；寒暄和难题选到不同的档位。
func TestSendEffortAuto(t *testing.T) {
	e, _, tok := m5Setup(t)
	send := func(text string) string {
		chat := newChat5(e, tok)
		return e.streamChat(tok, chat, map[string]any{"text": text, "model": "think", "effort": "auto"}, nil)
	}
	easy := send("你好")
	hard := send("求解方程 3x + 5 = 20，并一步一步推导，再证明解唯一；然后分析算法复杂度和并发死锁风险")
	pick := func(out string) string {
		i := strings.Index(out, `"effort":"`)
		if i < 0 {
			return ""
		}
		rest := out[i+len(`"effort":"`):]
		return rest[:strings.Index(rest, `"`)]
	}
	if !strings.Contains(easy, `"auto":true`) || !strings.Contains(hard, `"auto":true`) {
		t.Fatalf("应带 auto 标记:\n%s\n%s", easy, hard)
	}
	if pick(easy) == "" || pick(hard) == "" || pick(easy) == pick(hard) {
		t.Fatalf("寒暄和难题应选到不同档位: easy=%q hard=%q", pick(easy), pick(hard))
	}
	// 管理员关闭自动判断：按“未指定”处理，不报错，也没有 auto 标记
	if c, b := e.call("PUT", api5+"/platform/settings/auto_effort", tok, map[string]any{"enabled": false}); c != 204 {
		t.Fatalf("设置: %d %s", c, b)
	}
	if out := send("你好"); strings.Contains(out, `"auto":true`) || strings.Contains(out, "event: error") {
		t.Fatalf("关闭后不应自动选档:\n%s", out)
	}
	if c, _ := e.call("PUT", api5+"/platform/settings/auto_effort", tok, map[string]any{"sensitivity": "nope"}); c != 400 {
		t.Fatalf("非法灵敏度应 400，得到 %d", c)
	}
}

// 未传 effort 的前台对话视为 auto；GET /models 返回 defaultEffort；创建渠道不需要模型名，接口类型按枚举校验。
func TestDefaultEffortAndChannelCreate(t *testing.T) {
	e, _, tok := m5Setup(t)
	chat := newChat5(e, tok)
	out := e.streamChat(tok, chat, map[string]any{"text": "你好", "model": "think"}, nil)
	if !strings.Contains(out, `"auto":true`) {
		t.Fatalf("未传 effort 应按 auto 选档:\n%s", out)
	}
	_, b := e.call("GET", api5+"/models", tok, nil)
	if !strings.Contains(string(b), `"defaultEffort":"auto"`) {
		t.Fatalf("/models 应返回 defaultEffort=auto: %s", b)
	}
	e.call("PUT", api5+"/platform/settings/auto_effort", tok, map[string]any{"enabled": false})
	_, b = e.call("GET", api5+"/models", tok, nil)
	if strings.Contains(string(b), `"defaultEffort":"auto"`) {
		t.Fatalf("关闭自动后不应再返回 auto: %s", b)
	}
	// 只填名称、类型、Base URL、Key 即可创建
	for _, typ := range []string{"openai", "newapi", "oneapi", "openrouter"} {
		if c, b := e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": "c-" + typ, "baseUrl": "https://example.com/v1", "keys": []string{"sk-x"}, "upstreamType": typ}); c != 201 {
			t.Fatalf("%s 创建渠道: %d %s", typ, c, b)
		}
	}
	if c, _ := e.call("POST", api5+"/platform/channels", tok, map[string]any{"name": "bad", "baseUrl": "https://example.com/v1", "keys": []string{"sk-x"}, "upstreamType": "anthropic"}); c != 400 {
		t.Fatalf("不支持的类型应 400，得到 %d", c)
	}
}

// /models 返回 vendor / vendorLabel / featured；管理员可用 featured 标记推荐。
func TestModelsVendorAndFeatured(t *testing.T) {
	e, chID, tok := m5Setup(t)
	mk := jsonOf[struct{ ID string }](mustBody(e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "claude-sonnet-9", "channelId": chID, "upstreamName": "claude-sonnet-9"})))
	e.call("POST", api5+"/platform/models", tok, map[string]any{"slug": "kimi-k9", "channelId": chID, "upstreamName": "kimi-k9"})
	if c, b := e.call("PATCH", api5+"/platform/models/"+mk.ID, tok, map[string]any{"featured": true}); c >= 300 {
		t.Fatalf("设置推荐: %d %s", c, b)
	}
	_, b := e.call("GET", api5+"/models", tok, nil)
	var res struct {
		Data []struct {
			ID, Vendor, VendorLabel string
			Featured                bool
		}
	}
	if err := json.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	got := map[string][3]any{}
	for _, m := range res.Data {
		got[m.ID] = [3]any{m.Vendor, m.VendorLabel, m.Featured}
	}
	if got["claude-sonnet-9"] != [3]any{"anthropic", "Anthropic", true} || got["kimi-k9"] != [3]any{"moonshot", "Kimi / Moonshot", false} || got["demo"][0] != "other" {
		t.Fatalf("vendor / featured 不对: %v", got)
	}
	_, b = e.call("GET", api5+"/platform/models", tok, nil)
	if !strings.Contains(string(b), `"featured":true`) {
		t.Fatalf("管理端应回显 featured: %s", b)
	}
}
