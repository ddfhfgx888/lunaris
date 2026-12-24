package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/lunaris-ai/lunaris/server/internal/auth"
)

func setupEnv(t *testing.T) *env {
	base, _ := newEnv(t)
	vault, _ := auth.NewVault(strings.Repeat("ab", 32))
	s, h, _ := buildServer(Deps{Version: "t", DB: base.s.DB, Signer: auth.NewSigner([]byte(strings.Repeat("s", 32))), Vault: vault,
		RequireSetup: true, SetupToken: "tok-123"})
	e := &env{t: t, s: s, srv: httptest.NewServer(h)}
	t.Cleanup(e.srv.Close)
	return e
}

func setupBody(token string) map[string]any {
	return map[string]any{"token": token, "admin": map[string]any{"email": "root@x.com", "password": "password1"},
		"brand": map[string]any{"name": "Acme AI", "siteUrl": "https://chat.example.com/", "accent": "#336699"}, "registration": "closed"}
}

func TestSetupWizard(t *testing.T) {
	e := setupEnv(t)
	boot := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))
	if boot["setupWizard"] != true || boot["needsSetup"] != true {
		t.Fatalf("空实例应进入向导: %v", boot)
	}
	// 不能靠注册抢占管理员
	if c, b := e.call("POST", api5+"/auth/register", "", map[string]any{"email": "evil@x.com", "password": "password1"}); c != http.StatusForbidden || !strings.Contains(string(b), "setup.required") {
		t.Fatalf("初始化前注册应拒绝: %d %s", c, b)
	}
	if c, b := e.call("POST", api5+"/setup/complete", "", setupBody("wrong")); c != http.StatusForbidden || !strings.Contains(string(b), "setup.token") {
		t.Fatalf("错误令牌应拒绝: %d %s", c, b)
	}
	bad := setupBody("tok-123")
	bad["billing"] = map[string]any{"enabled": true, "defaultPlan": "nope"}
	if c, b := e.call("POST", api5+"/setup/complete", "", bad); c != http.StatusBadRequest {
		t.Fatalf("不存在的套餐应 400: %d %s", c, b)
	}
	c, b := e.call("POST", api5+"/setup/complete", "", setupBody("tok-123"))
	if c != http.StatusCreated {
		t.Fatalf("初始化: %d %s", c, b)
	}
	admin := jsonOf[tokenPair](b).AccessToken
	me := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me", admin, nil)))
	if me["platformRole"] != "admin" {
		t.Fatalf("应是平台管理员: %v", me)
	}
	brand := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/branding", "", nil)))
	if brand["name"] != "Acme AI" || brand["siteUrl"] != "https://chat.example.com" || brand["accent"] != "#336699" {
		t.Fatalf("品牌: %v", brand)
	}
	// 跳过计费 = 开放模式：没有余额也能过闸门
	uid := me["id"].(string)
	if ge := e.s.billGate(t.Context(), uid, "", 1_000_000); ge != nil || e.s.shouldCharge(t.Context(), uid, "").On {
		t.Fatalf("开放模式不应限制或扣费: %+v", ge)
	}
	// 客户端据此隐藏套餐 / 购买 / 配额入口：即使预置了默认套餐或有旧订阅，也不能出现套餐名、限额或锁定模型
	for _, q := range []string{`INSERT INTO plans (slug,name,is_default,tier,limit_5h_micro) VALUES ('free','Free',true,0,1)`,
		`INSERT INTO subscriptions (user_id,plan_id,ends_at) SELECT u.id,p.id,now()+interval '1 day' FROM users u, plans p`} {
		if _, err := e.s.DB.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	if b := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))["billing"].(map[string]any); b["enabled"] != false {
		t.Fatalf("bootstrap.billing: %v", b)
	}
	if w := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))["support"].(map[string]any)["welcomeMessage"].(string); w == "" || strings.Contains(w, "套餐") {
		t.Fatalf("客服欢迎语不应提套餐: %q", w)
	}
	for _, p := range []string{"/me", "/usage"} {
		if m := jsonOf[map[string]any](mustBody(e.call("GET", api5+p, admin, nil))); m["plan"] != nil || m["planEndsAt"] != nil {
			t.Fatalf("%s 不应带套餐: %v", p, m)
		}
	}
	mp := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/me/plan", admin, nil)))
	if mp["name"] != "" || mp["limited"] != false || len(mp["lockedModels"].([]any)) != 0 {
		t.Fatalf("/me/plan: %v", mp)
	}
	if st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/store", admin, nil))); st["available"] != false {
		t.Fatalf("商店应关闭: %v", st)
	}
	// 完成后锁定
	if c, b := e.call("POST", api5+"/setup/complete", "", setupBody("tok-123")); c != http.StatusConflict {
		t.Fatalf("重复初始化应 409: %d %s", c, b)
	}
	boot = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))
	if boot["setupWizard"] != false || boot["needsSetup"] != false || boot["registration"] != "closed" {
		t.Fatalf("完成后的 bootstrap: %v", boot)
	}
}

func TestSetupWizardBillingPlan(t *testing.T) {
	e := setupEnv(t)
	// newEnv 清空了套餐：放两个模板，原默认是 free
	for _, q := range []string{`INSERT INTO plans (slug,name,is_default) VALUES ('free','Free',true)`, `INSERT INTO plans (slug,name) VALUES ('pro','Pro')`} {
		if _, err := e.s.DB.Exec(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	body := setupBody("tok-123")
	body["billing"] = map[string]any{"enabled": true, "currency": "USD", "defaultPlan": "pro"}
	if c, b := e.call("POST", api5+"/setup/complete", "", body); c != http.StatusCreated {
		t.Fatalf("初始化: %d %s", c, b)
	}
	cfg := e.s.billingCfg(t.Context())
	if cfg.Disabled || cfg.Currency != "USD" || cfg.Symbol != "$" {
		t.Fatalf("计费设置: %+v", cfg)
	}
	if b := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/bootstrap", "", nil)))["billing"].(map[string]any); b["enabled"] != true {
		t.Fatalf("bootstrap.billing: %v", b)
	}
	var slug string
	if err := e.s.DB.QueryRow(t.Context(), `SELECT slug FROM plans WHERE is_default`).Scan(&slug); err != nil || slug != "pro" {
		t.Fatalf("默认套餐: %q %v", slug, err)
	}
}
