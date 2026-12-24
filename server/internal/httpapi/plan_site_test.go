package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

type sitePlansT struct {
	Brand          string
	BillingEnabled bool
	Registration   string
	ContactURL     string
	Plans          []sitePlan
}

func (e *rEnv) sitePlans(t *testing.T) (sitePlansT, string) {
	t.Helper()
	code, b := e.call("GET", api5+"/site/plans", "", nil)
	if code != 200 {
		t.Fatalf("/site/plans: %d %s", code, b)
	}
	return jsonOf[sitePlansT](b), string(b)
}

func (e *rEnv) put(t *testing.T, path string, body any) {
	t.Helper()
	if code, b := e.call("PUT", api5+path, e.tok, body); code != 204 && code != 200 {
		t.Fatalf("PUT %s: %d %s", path, code, b)
	}
}

func keysOf(v any) []string {
	out := []string{}
	for k := range v.(map[string]any) {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// 公开接口只出现白名单里的字段，隐藏套餐、限额、成本、模型名与内部 id 都不能泄漏。
func TestSitePlansNoLeak(t *testing.T) {
	e := newREnv(t)
	hidden := e.mkPlan(t, map[string]any{"name": "内部员工套餐", "description": "SECRET-DESC", "monthlyPriceAmount": 7.77})
	shown := e.mkPlan(t, map[string]any{"name": "公开套餐", "slug": "open", "monthlyPriceAmount": 29.9, "limit5hAmount": 123.25, "limit7dAmount": 654.5, "rateLimitRpm": 4321, "concurrency": 87,
		"quotaAmount": 98.5, "allowedModels": []string{"secret-model-x"}, "limits": map[string]any{"maxProjects": 5555, "maxSearchesPerDay": 6666},
		"imageQuota": map[string]any{"basicPerDay": 7777}, "site": map[string]any{"visible": true}})
	_, _ = e.call("POST", api5+"/platform/channels", e.tok, map[string]any{"name": "上游甲", "baseUrl": "https://upstream.example.com", "keys": []string{"sk-leak"}})

	_, raw := e.sitePlans(t)
	for _, bad := range []string{hidden, shown, "内部员工套餐", "SECRET-DESC", "7.77", "123.25", "654.5", "4321", "87", "98.5", "secret-model-x", "5555", "6666", "7777", "上游甲", "upstream.example.com", "sk-leak", "remoteWrite", "codeAgent"} {
		if strings.Contains(raw, bad) {
			t.Errorf("公开接口泄漏了 %q", bad)
		}
	}
	var m map[string]any
	_ = json.Unmarshal([]byte(raw), &m)
	if got := keysOf(m); !slices.Equal(got, []string{"billingEnabled", "brand", "contactUrl", "plans", "registration"}) {
		t.Errorf("顶层字段: %v", got)
	}
	plans := m["plans"].([]any)
	if len(plans) != 1 {
		t.Fatalf("应只有 1 个公开套餐: %d", len(plans))
	}
	p := plans[0].(map[string]any)
	if got := keysOf(p); !slices.Equal(got, []string{"audience", "badge", "cta", "features", "highlight", "images", "includes", "models", "name", "priceKind", "prices", "slug", "tagline"}) {
		t.Errorf("套餐字段: %v", got)
	}
	if got := keysOf(p["prices"].([]any)[0]); !slices.Equal(got, []string{"amount", "currency", "period", "symbol"}) {
		t.Errorf("价格字段: %v", got)
	}
	for k := range p["includes"].(map[string]any) {
		if !slices.Contains(siteFeatureKeys, k) {
			t.Errorf("多出的功能开关 %q", k)
		}
	}
	if p["models"] != "selected" {
		t.Errorf("限定模型的套餐只说明“指定模型”: %v", p["models"])
	}
}

func TestSitePlansFollowAdmin(t *testing.T) {
	e := newREnv(t)
	free := e.mkPlan(t, map[string]any{"name": "Free", "slug": "free", "tier": 0, "isDefault": true, "imageQuota": map[string]any{"advancedPerDay": -1, "advancedPer7d": -1}, "site": map[string]any{"visible": true}})
	pro := e.mkPlan(t, map[string]any{"name": "Pro", "slug": "pro", "tier": 2, "description": "说明", "monthlyPriceAmount": 30, "features": map[string]any{"research": false},
		"site": map[string]any{"visible": true, "highlight": true, "text": map[string]any{"zh": map[string]any{"tagline": "中文简介", "features": []string{" 第一行 ", "", "第二行"}}, "en": map[string]any{"name": "Pro EN", "badge": "Best"}}}})
	big := e.mkPlan(t, map[string]any{"name": "Big", "tier": 1, "site": map[string]any{"visible": true}})

	d, _ := e.sitePlans(t)
	if len(d.Plans) != 3 || d.Plans[0].Slug != "free" || d.Plans[1].Slug != "pro" || !d.BillingEnabled || d.Brand != "Lunaris" {
		t.Fatalf("初始: %+v", d)
	}
	f, p, b := d.Plans[0], d.Plans[1], d.Plans[2]
	if f.PriceKind != "free" || f.CTA.Action != "start" || f.CTA.URL != "/app/" || f.Models != "basic" || f.Images != "basic" || f.Audience != "personal" {
		t.Errorf("免费: %+v", f)
	}
	if p.PriceKind != "amount" || len(p.Prices) != 1 || p.Prices[0].Amount != 30 || p.Prices[0].Period != "month" || p.CTA.Action != "redeem" || !p.Highlight || p.Models != "all" || p.Images != "all" || p.Includes["research"] || !p.Includes["webSearch"] {
		t.Errorf("付费: %+v", p)
	}
	if p.Name["zh"] != "Pro" || p.Name["en"] != "Pro EN" || p.Tagline["zh"] != "中文简介" || p.Tagline["en"] != "中文简介" || p.Badge["en"] != "Best" || !slices.Equal(p.Features["zh"], []string{"第一行", "第二行"}) || !slices.Equal(p.Features["en"], p.Features["zh"]) {
		t.Errorf("文案与回退: %+v", p)
	}
	if b.PriceKind != "contact" || b.CTA.Action != "contact" || b.CTA.URL != "" || len(b.Prices) != 0 || b.Models != "standard" {
		t.Errorf("没有价格时不能编造: %+v", b)
	}

	// 改名、改价、排序、隐藏：下一次请求就生效
	if c, r := e.patchPlan(t, pro, map[string]any{"name": "Pro 2", "monthlyPriceAmount": 45.5}); c != 200 {
		t.Fatalf("%d %s", c, r)
	}
	e.put(t, "/platform/plans/site-order", map[string]any{"ids": []string{big, pro, free}})
	d, _ = e.sitePlans(t)
	if d.Plans[0].Name["zh"] != "Big" || d.Plans[1].Name["zh"] != "Pro 2" || d.Plans[1].Prices[0].Amount != 45.5 || d.Plans[1].Tagline["zh"] != "中文简介" {
		t.Fatalf("修改后: %+v", d.Plans)
	}
	e.patchPlan(t, big, map[string]any{"site": map[string]any{"visible": false}})
	e.patchPlan(t, pro, map[string]any{"site": map[string]any{"price": "contact", "ctaUrl": "https://shop.example.com/pro"}})
	e.put(t, "/platform/settings/brand", map[string]any{"name": "Acme", "supportUrl": "mailto:hi@example.com"})
	d, _ = e.sitePlans(t)
	if len(d.Plans) != 2 || d.Brand != "Acme" || d.ContactURL != "mailto:hi@example.com" || d.Plans[0].PriceKind != "contact" || len(d.Plans[0].Prices) != 0 || d.Plans[0].CTA.URL != "https://shop.example.com/pro" {
		t.Fatalf("隐藏 / 联系我们: %+v", d)
	}

	// 副本不会自动公开
	if c, r := e.call("POST", api5+"/platform/plans/"+pro+"/duplicate", e.tok, nil); c != 201 {
		t.Fatalf("%d %s", c, r)
	}
	if d, _ = e.sitePlans(t); len(d.Plans) != 2 {
		t.Fatalf("副本不应公开: %d", len(d.Plans))
	}

	// 危险链接与未知取值被拒绝；没有登录不能排序
	for _, bad := range []map[string]any{{"ctaUrl": "javascript:alert(1)"}, {"ctaUrl": "//evil.example.com"}, {"price": "cheap"}, {"text": map[string]any{"fr": map[string]any{}}}} {
		c, r := e.patchPlan(t, pro, map[string]any{"site": bad})
		wantErr(t, "校验", c, r, 400, "plan.invalid")
	}
	if c, _ := e.call("PUT", api5+"/platform/plans/site-order", "", map[string]any{"ids": []string{pro}}); c != 401 {
		t.Fatalf("排序需要管理员: %d", c)
	}

	// 计费关闭：没有可买的套餐
	e.put(t, "/platform/settings/billing", map[string]any{"disabled": true})
	if d, _ = e.sitePlans(t); d.BillingEnabled || len(d.Plans) != 0 {
		t.Fatalf("开放模式: %+v", d)
	}
}

// 能在线支付时按钮才是“购买”；示例价目与没有渠道时都走兑换码。
func TestSitePlansBuyable(t *testing.T) {
	e := newREnv(t)
	id := e.mkPlan(t, map[string]any{"name": "Pro", "monthlyPriceAmount": 30, "site": map[string]any{"visible": true}})
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE payment_channels SET enabled=false`) // 别的测试留下的渠道
	action := func() string { d, _ := e.sitePlans(t); return d.Plans[0].CTA.Action }
	if _, err := e.s.DB.Exec(t.Context(), `INSERT INTO price_items (kind,name,plan_id,plan_days,price_cents) VALUES ('plan_subscription','x',$1,30,3000)`, id); err != nil {
		t.Fatal(err)
	}
	if a := action(); a != "redeem" {
		t.Fatalf("没有支付渠道: %s", a)
	}
	var chID string
	if err := e.s.DB.QueryRow(t.Context(), `INSERT INTO payment_channels (name,gateway_url,pid,key_enc,enabled) VALUES ('t','https://pay.example.com/','1','x',true) RETURNING id::text`).Scan(&chID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM payment_channels WHERE id::text=$1`, chID)
	})
	if a := action(); a != "buy" {
		t.Fatalf("可在线购买: %s", a)
	}
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE price_items SET is_sample=true`)
	if a := action(); a != "redeem" {
		t.Fatalf("示例价目不能买: %s", a)
	}
}

func TestSitePages(t *testing.T) {
	e := newREnv(t)
	dir := t.TempDir()
	for f, body := range map[string]string{"site/index.html": "<title>Lunaris</title>", "site/plans/index.html": "PLANS", "site/site-assets/a.css": "CSS", "index.html": "APP"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(dir, f)), 0o755)
		_ = os.WriteFile(filepath.Join(dir, f), []byte(body), 0o600)
	}
	d := e.s.Deps
	h := WithSite(d, dir, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "NEXT") }))
	get := func(p string) (int, string, string) {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", p, nil))
		return w.Code, w.Header().Get("Location"), w.Body.String()
	}
	e.put(t, "/platform/settings/brand", map[string]any{"name": "A<b>"})
	for _, c := range []struct {
		path string
		code int
		loc  string
		body string
	}{
		{"/", 200, "", "<title>A&lt;b&gt;</title>"}, {"/?utm_source=x", 200, "", "<title>A&lt;b&gt;</title>"},
		{"/?invite=tok", 302, "/app/?invite=tok", ""}, {"/?ref=AB", 302, "/app/?ref=AB", ""}, {"/?view=team-plan&team=t1", 302, "/app/?view=team-plan&team=t1", ""}, // 手机端购买席位打开的地址
		{"/plans/", 200, "", "PLANS"}, {"/plans", 302, "/plans/", ""}, {"/site-assets/a.css", 200, "", "CSS"},
		{"/nope/", 200, "", "NEXT"}, {"/api/v1/health", 200, "", "NEXT"}, {"/site-assets/../../index.html", 200, "", "NEXT"}, {"/site-assets/", 200, "", "NEXT"}, {"/site-assets/none.css", 404, "", ""},
	} {
		code, loc, body := get(c.path)
		if code != c.code || loc != c.loc || c.body != "" && body != c.body {
			t.Errorf("%s → %d %q %q，期望 %+v", c.path, code, loc, body, c)
		}
	}
	e.put(t, "/platform/settings/website", map[string]any{"enabled": false})
	for _, p := range []string{"/", "/plans/"} {
		if code, loc, _ := get(p); code != 302 || loc != "/app/" {
			t.Errorf("关闭官网后 %s → %d %q", p, code, loc)
		}
	}
	e.put(t, "/platform/settings/website", map[string]any{"enabled": true})
	_ = os.RemoveAll(filepath.Join(dir, "site"))
	if code, loc, _ := get("/"); code != 302 || loc != "/app/" {
		t.Errorf("没有构建官网时 / → %d %q", code, loc)
	}
}

// 团队套餐：席位、每席位价格与周期来自套餐本身；没有价格时只能联系我们；不泄漏内部字段。
func TestSitePlansTeam(t *testing.T) {
	e := newREnv(t)
	_, _ = e.s.DB.Exec(t.Context(), `UPDATE payment_channels SET enabled=false`) // 别的测试留下的渠道
	id := e.mkPlan(t, map[string]any{"name": "Team", "slug": "team", "audience": "team", "seatMin": 3, "seatMax": 40, "monthlyPriceAmount": 7.77, "limit5hAmount": 123.25, "limit7dAmount": 654.5, "rateLimitRpm": 4321,
		"site": map[string]any{"visible": true}})
	one := func() sitePlan {
		t.Helper()
		d, raw := e.sitePlans(t)
		if len(d.Plans) != 1 {
			t.Fatalf("应有 1 个套餐: %s", raw)
		}
		for _, bad := range []string{id, "7.77", "123.25", "654.5", "4321", "seatPriceCents", "periodDays", "site_text"} {
			if strings.Contains(raw, bad) {
				t.Errorf("公开接口泄漏了 %q", bad)
			}
		}
		return d.Plans[0]
	}
	patch := func(body map[string]any) {
		t.Helper()
		if c, r := e.patchPlan(t, id, body); c != 200 {
			t.Fatalf("%d %s", c, r)
		}
	}
	noPrice := func(p sitePlan) {
		t.Helper()
		if p.PriceKind != "contact" || len(p.Prices) != 0 || p.CTA.Action != "contact" || p.Audience != "team" || !p.PerSeat || p.SeatMin != 3 || p.SeatMax != 40 {
			t.Errorf("没有席位价格: %+v", p)
		}
	}
	noPrice(one()) // 参考月价不是席位价，不能拿来显示
	patch(map[string]any{"site": map[string]any{"price": "free"}})
	noPrice(one())
	patch(map[string]any{"site": map[string]any{"price": "auto"}, "seatPriceCents": 8850})
	p := one()
	if p.PriceKind != "amount" || !slices.Equal(p.Prices, []sitePrice{{Period: "month", Amount: 88.5, Currency: "CNY", Symbol: "¥"}}) || p.CTA.Action != "team" || p.CTA.URL != "/app/?view=team-plan" {
		t.Errorf("按月: %+v", p)
	}
	patch(map[string]any{"seatPriceCents": 90000, "billingPeriod": "year"})
	e.put(t, "/platform/settings/billing", map[string]any{"currency": "USD"}) // 团队订单只收人民币，不能换成站点币种
	if p = one(); !slices.Equal(p.Prices, []sitePrice{{Period: "year", Amount: 900, Currency: "CNY", Symbol: "¥"}}) {
		t.Errorf("按年: %+v", p.Prices)
	}
	patch(map[string]any{"site": map[string]any{"price": "contact"}})
	noPrice(one())

	// 有支付渠道、团队在线购买也接通后才写“购买”
	patch(map[string]any{"site": map[string]any{"price": "auto"}})
	var chID string
	if err := e.s.DB.QueryRow(t.Context(), `INSERT INTO payment_channels (name,gateway_url,pid,key_enc,enabled) VALUES ('t','https://pay.example.com/','1','x',true) RETURNING id::text`).Scan(&chID); err != nil {
		t.Fatal(err)
	}
	old := teamCheckoutReady
	t.Cleanup(func() {
		teamCheckoutReady = old
		_, _ = e.s.DB.Exec(context.Background(), `DELETE FROM payment_channels WHERE id::text=$1`, chID)
	})
	for ready, want := range map[bool]string{false: "team", true: "buy"} {
		teamCheckoutReady = ready
		if a := one().CTA.Action; a != want {
			t.Errorf("在线购买=%v: %s", ready, a)
		}
	}

	e.put(t, "/platform/settings/billing", map[string]any{"disabled": true})
	if d, _ := e.sitePlans(t); d.BillingEnabled || len(d.Plans) != 0 {
		t.Fatalf("计费关闭时不出售团队套餐: %+v", d)
	}
}

// 迁移 00100：预置团队套餐上官网并排到最后；改过的文案不覆盖；没有团队套餐或 slug 被个人套餐占用时不动。
func TestTeamPlanSiteMigration(t *testing.T) {
	e := newREnv(t)
	sql, err := os.ReadFile("../db/migrations/00100_team_plan_site.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, _, _ := strings.Cut(string(sql), "-- +goose Down")
	ctx := t.Context()
	for _, c := range []struct{ insert, want string }{
		{"", "Pro:false:50:"},
		{`('Team','team','team','{}')`, "Pro:false:50: Team:true:60:给团队的套餐，按席位计费"},
		{`('Team','team','team','{"zh":{"tagline":"自己写的"}}')`, "Team:false:0:自己写的 Pro:false:50:"},
		{`('Mine','team','personal','{}')`, "Mine:false:0: Pro:false:50:"},
	} {
		tx, err := e.s.DB.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		qs := []string{`DELETE FROM plans WHERE slug IN ('team','pro')`, `INSERT INTO plans (name,slug,site_sort) VALUES ('Pro','pro',50)`}
		if c.insert != "" {
			qs = append(qs, `INSERT INTO plans (name,slug,audience,site_text) VALUES `+c.insert)
		}
		var got string
		for _, q := range append(qs, up, up) { // 重复执行结果不变
			if _, err := tx.Exec(ctx, q, pgx.QueryExecModeSimpleProtocol); err != nil {
				t.Fatal(err)
			}
		}
		if err := tx.QueryRow(ctx, `SELECT string_agg(name||':'||site_visible||':'||site_sort||':'||COALESCE(site_text#>>'{zh,tagline}',''), ' ' ORDER BY site_sort) FROM plans WHERE slug IN ('team','pro')`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		_ = tx.Rollback(ctx)
		if got != c.want {
			t.Errorf("得到 %q，期望 %q", got, c.want)
		}
	}
}

// 迁移 00057：重新执行一次，预置六档公开、其余保持隐藏。
func TestPlanSiteMigration(t *testing.T) {
	e := newREnv(t)
	sql, err := os.ReadFile("../db/migrations/00057_plan_site.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, _ := strings.Cut(string(sql), "-- +goose Down")
	ctx := t.Context()
	tx, err := e.s.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, q := range []string{down, `INSERT INTO plans (name,slug,tier) VALUES ('Pro','pro',2),('Free','free',0),('员工',NULL,9)`, up} {
		if _, err := tx.Exec(ctx, q, pgx.QueryExecModeSimpleProtocol); err != nil {
			t.Fatal(err)
		}
	}
	var got string
	if err := tx.QueryRow(ctx, `SELECT string_agg(name||':'||site_visible||':'||site_highlight||':'||(site_text ? 'en'), ' ' ORDER BY site_sort) FROM plans`).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want := "Free:true:false:true Pro:true:true:true 员工:false:false:false"; got != want {
		t.Fatalf("得到 %q，期望 %q", got, want)
	}
}
