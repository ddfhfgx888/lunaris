package httpapi

import (
	"fmt"
	"testing"
)

func TestComputeCommonRules(t *testing.T) {
	cfg := defaultPickerCfg()
	avail := []pickEntry{
		{Slug: "claude-sonnet-4", Name: "Claude Sonnet 4", Vendor: "anthropic"},
		{Slug: "claude-sonnet-5", Name: "Claude Sonnet 5", Vendor: "anthropic"},
		{Slug: "claude-opus-5", Name: "Claude Opus 5", Vendor: "anthropic", Locked: true},
		{Slug: "gpt-4.1", Name: "GPT-4.1", Vendor: "openai"},
		{Slug: "gpt-5", Name: "GPT-5", Vendor: "openai"},
		{Slug: "deepseek-v4", Name: "DeepSeek V4", Vendor: "deepseek"},
	}
	slugs := func(rs []pickResult) string {
		var out []string
		for _, r := range rs {
			out = append(out, r.Slug+":"+r.Source)
		}
		return fmt.Sprint(out)
	}
	// 自动规则：3 个厂商 → 每个取最新 2 个，按厂商顺序；锁定的不进常用
	got, _ := computeCommon(cfg, nil, avail, nil)
	if s := slugs(got); s != "[claude-sonnet-5:auto claude-sonnet-4:auto gpt-5:auto gpt-4.1:auto deepseek-v4:auto]" {
		t.Fatalf("自动规则：%s", s)
	}
	cfg.PerVendorFallback = 1
	cfg.VendorOrder = []string{"deepseek", "openai"}
	got, _ = computeCommon(cfg, nil, avail, nil)
	if s := slugs(got); s != "[deepseek-v4:auto gpt-5:auto claude-sonnet-5:auto]" {
		t.Fatalf("每厂商 1 个 + 自定义顺序：%s", s)
	}
	// pinned：按顺序；锁定 / 不可用的跳过并用同厂商最新的未 pinned 模型替补；maxCommon 截断
	cfg = defaultPickerCfg()
	pinned := []string{"gpt-4.1", "claude-opus-5", "gone-model", "deepseek-v4"}
	got, skips := computeCommon(cfg, pinned, avail, map[string]string{"claude-opus-5": "anthropic", "gone-model": "openai"})
	if s := slugs(got); s != "[gpt-4.1:pinned claude-sonnet-5:substitute gpt-5:substitute deepseek-v4:pinned]" {
		t.Fatalf("pinned + 替补：%s", s)
	}
	if fmt.Sprint(skips) != "[{claude-opus-5 locked} {gone-model not_available}]" {
		t.Fatalf("跳过：%v", skips)
	}
	cfg.HideLocked = false
	got, _ = computeCommon(cfg, pinned, avail, nil)
	if got[1].Slug != "claude-opus-5" {
		t.Fatalf("hideLocked=false 时锁定的 pinned 也展示：%s", slugs(got))
	}
	cfg.MaxCommon = 1
	if got, _ = computeCommon(cfg, pinned, avail, nil); len(got) != 1 {
		t.Fatalf("maxCommon：%s", slugs(got))
	}
	bad := pickerCfg{Pinned: make([]string, 13)}
	for i := range bad.Pinned {
		bad.Pinned[i] = fmt.Sprint("m", i)
	}
	if bad.validate() == "" {
		t.Fatal("超过 12 个应报错")
	}
}

func TestModelPickerEndToEnd(t *testing.T) {
	e := newREnv(t)
	up := okUp(t, "ok")
	ch := e.channel(t, "c", up.srv.URL)
	ids := map[string]string{}
	for _, s := range []string{"claude-sonnet-5", "claude-sonnet-4", "gpt-5", "gpt-4.1", "deepseek-v4"} {
		ids[s] = e.model(t, s, ch, nil)
	}
	type listT struct {
		Data []struct {
			ID         string
			Featured   bool
			PickerRank *int
		}
		Picker map[string]any
	}
	ranks := func() (map[string]int, map[string]bool, map[string]any) {
		l := jsonOf[listT](mustBody(e.call("GET", api5+"/models", e.tok, nil)))
		r, f := map[string]int{}, map[string]bool{}
		for _, d := range l.Data {
			if d.PickerRank != nil {
				r[d.ID] = *d.PickerRank
			}
			f[d.ID] = d.Featured
		}
		return r, f, l.Picker
	}
	r, _, p := ranks()
	if p["mode"] != "auto" || p["maxCommon"].(float64) != 12 || p["showRecent"] != true || r["claude-sonnet-5"] != 1 || r["deepseek-v4"] != 5 {
		t.Fatalf("自动规则：%v %v", r, p)
	}
	// 非法：不存在的模型 / 超过上限
	if c, _ := e.call("PUT", api5+"/platform/model-picker", e.tok, map[string]any{"pinned": []string{"nope"}}); c != 400 {
		t.Fatal("不存在的模型应 400")
	}
	if c, _ := e.call("PUT", api5+"/platform/model-picker", e.tok, map[string]any{"pinned": []string{"gpt-5"}, "maxCommon": 99}); c != 400 {
		t.Fatal("maxCommon 超范围应 400")
	}
	if c, b := e.call("PUT", api5+"/platform/model-picker", e.tok, map[string]any{"pinned": []string{"gpt-4.1", "deepseek-v4"}, "maxCommon": 6, "showRecent": false, "hideLocked": true,
		"vendorOrder": []string{"deepseek"}, "groupLabels": map[string]string{"more": "全部模型"}}); c != 200 {
		t.Fatalf("保存：%d %s", c, b)
	}
	r, f, p := ranks()
	if p["mode"] != "pinned" || p["showRecent"] != false || r["gpt-4.1"] != 1 || r["deepseek-v4"] != 2 || len(r) != 2 || !f["gpt-4.1"] || f["gpt-5"] {
		t.Fatalf("pinned：%v %v %v", r, f, p)
	}
	// “设为推荐”= 加到 pinned 末尾；取消 = 移除
	if c, b := e.call("PATCH", api5+"/platform/models/"+ids["claude-sonnet-4"], e.tok, map[string]any{"featured": true}); c != 204 {
		t.Fatalf("featured：%d %s", c, b)
	}
	if r, _, _ := ranks(); r["claude-sonnet-4"] != 3 {
		t.Fatalf("推荐应排在 pinned 末尾：%v", r)
	}
	e.call("PATCH", api5+"/platform/models/"+ids["gpt-4.1"], e.tok, map[string]any{"featured": false})
	cfg := jsonOf[struct {
		Config pickerCfg
	}](mustBody(e.call("GET", api5+"/platform/model-picker", e.tok, nil)))
	if fmt.Sprint(cfg.Config.Pinned) != "[deepseek-v4 claude-sonnet-4]" {
		t.Fatalf("取消推荐应从 pinned 移除：%v", cfg.Config.Pinned)
	}
	// 按套餐预览：套餐不含 claude-sonnet-4 → 同厂商最新的未 pinned 模型替补
	plan := e.mkPlan(t, map[string]any{"name": "限", "allowedModels": []string{"deepseek-v4", "claude-sonnet-5", "gpt-5"}})
	pv := jsonOf[struct {
		Common  []map[string]any
		Skipped []map[string]any
	}](mustBody(e.call("GET", api5+"/platform/model-picker/preview?plan="+plan, e.tok, nil)))
	if len(pv.Common) != 2 || pv.Common[0]["id"] != "deepseek-v4" || pv.Common[1]["id"] != "claude-sonnet-5" || pv.Common[1]["source"] != "substitute" ||
		len(pv.Skipped) != 1 || pv.Skipped[0]["id"] != "claude-sonnet-4" {
		t.Fatalf("预览：%v %v", pv.Common, pv.Skipped)
	}
	if c, _ := e.call("GET", api5+"/platform/model-picker/preview?plan=00000000-0000-0000-0000-000000000000", e.tok, nil); c != 404 {
		t.Fatal("套餐不存在应 404")
	}
	// 恢复自动规则：pinned 清空，featured 同步清空
	if c, _ := e.call("PUT", api5+"/platform/model-picker", e.tok, map[string]any{"pinned": []string{}}); c != 200 {
		t.Fatal("恢复自动")
	}
	if _, f, p := ranks(); p["mode"] != "auto" || f["deepseek-v4"] || f["claude-sonnet-4"] {
		t.Fatalf("恢复自动后：%v %v", f, p)
	}
	// 普通用户 403
	_, b := e.call("POST", api5+"/auth/register", "", map[string]string{"email": "u2@x.com", "password": "password1"})
	if c, _ := e.call("GET", api5+"/platform/model-picker", jsonOf[tokenPair](b).AccessToken, nil); c != 403 {
		t.Fatal("普通用户应 403")
	}
}
