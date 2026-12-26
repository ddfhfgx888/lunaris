package httpapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOperatorDaily(t *testing.T) {
	e, admin, _ := authSetup(t)
	ctx := context.Background()
	user := pwRegister(t, e, "gift@example.test", "newpass112").AccessToken
	_, err := e.s.DB.Exec(ctx, "UPDATE users SET email_verified_at=now() WHERE email='gift@example.test'")
	if err != nil {
		t.Fatal(err)
	}
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.Contains(string(b), "example.test") || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("provider boundary")
		}
		io.WriteString(w, `{"choices":[{"message":{"content":"{\"select\":[-1,0,0,1000]}"}}]}`)
	}))
	defer mock.Close()
	t.Setenv("LUNARIS_OPS_AI_URL", mock.URL)
	t.Setenv("LUNARIS_OPS_AI_KEY", "test")
	t.Setenv("LUNARIS_OPS_AI_MODEL", "fixture")
	p := operatorPolicy{true, map[string]bool{"credits": true}, "welcome", 5, 2, 20, 12, 5, 10}
	path := api5 + "/platform/operator"
	if code, _ := e.call("PUT", path, user, p); code == 200 {
		t.Fatal("unauthorized")
	}
	if code, data := e.call("PUT", path, admin, p); code != 200 {
		t.Fatal(code, string(data))
	}
	run := func(preview bool) {
		code, data := e.call("POST", path, admin, map[string]bool{"preview": preview})
		if code != 200 || !strings.Contains(string(data), `"choices":[{`) {
			t.Fatal(code, string(data))
		}
	}
	gifts := func() []struct{ Code string } {
		code, data := e.call("GET", api5+"/me/gifts", user, nil)
		if code != 200 {
			t.Fatal(code)
		}
		var body struct{ Gifts []struct{ Code string } }
		json.Unmarshal(data, &body)
		return body.Gifts
	}
	run(true)
	if len(gifts()) > 0 {
		t.Fatal("preview wrote")
	}
	run(false)
	g := gifts()
	if len(g) != 1 {
		var report string
		e.s.DB.QueryRow(ctx, "SELECT report::text FROM operator_runs ORDER BY id DESC LIMIT 1").Scan(&report)
		t.Fatal(report)
	}
	if e.s.runOperator(ctx, false, false) != 0 {
		t.Fatal("daily duplicate")
	}
	body := map[string]string{"code": g[0].Code}
	if code, _ := e.call("POST", api5+"/redeem", admin, body); code == 200 {
		t.Fatal("transfer")
	}
	if code, data := e.call("POST", api5+"/redeem", user, body); code != 200 || len(gifts()) != 0 {
		t.Fatal(code, string(data))
	}
}

func TestOperatorSale(t *testing.T) {
	e, _, _ := paySetup(t)
	ctx := context.Background()
	e.plan(t, map[string]any{"name": "F", "isDefault": true, "tier": 0, "slug": "pay-free"})
	e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "pay-plus", "limit5hAmount": 5})
	user, _ := e.user(t, "buyer@x.com")
	item := e.item(t, map[string]any{"kind": "plan_subscription", "name": "Plus", "planId": "pay-plus", "planDays": 30, "price": "20"})
	p := operatorPolicy{true, map[string]bool{"sale": true, "plan": true}, "", 5, 2, 20, 12, 5, 10}
	if err := e.s.saveSetting(ctx, operatorKey, p); err != nil {
		t.Fatal(err)
	}
	var run int64
	if err := e.s.DB.QueryRow(ctx, "INSERT INTO operator_runs(preview) VALUES(false) RETURNING id").Scan(&run); err != nil {
		t.Fatal(err)
	}
	b := e.s.billingCfg(ctx)
	choices, err := e.s.operatorChoices(ctx, p, nil, b)
	if err != nil || len(choices) != 3 || choices[0].Target != item {
		t.Fatal(err, choices)
	}
	if !e.s.applyOperator(ctx, run, p, choices[0], b) || e.s.applyOperator(ctx, run, p, choices[1], b) {
		t.Fatal("sale conflict")
	}
	check := func(want float64) {
		st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/store", user, nil)))
		if st["items"].([]any)[0].(map[string]any)["payCents"] != want {
			t.Fatal(st)
		}
	}
	check(1600)
	if code, o := e.order(user, item, "wxpay"); code != 201 || o["amountCents"] != 1600.0 {
		t.Fatal(code, o)
	}
	if code, data := e.call("DELETE", api5+"/platform/operator", e.admin, map[string]any{"run": run, "target": item}); code != 200 {
		t.Fatal(code, string(data))
	}
	check(2000)
	_, _ = e.s.DB.Exec(ctx, "UPDATE operator_actions SET created=now()-interval '8 days' WHERE run_id=$1", run)
	if !e.s.applyOperator(ctx, run, p, choices[1], b) {
		t.Fatal("plan")
	}
	check(1800)
	p.Grants = map[string]bool{"price": true, "restrict": true, "approve": true}
	if err = e.s.saveSetting(ctx, operatorKey, p); err != nil {
		t.Fatal(err)
	}
	_, err = e.s.DB.Exec(ctx, "INSERT INTO models (slug,display_name,channel_id,upstream_name,price_input_per_m,price_output_per_m) VALUES ('ops-model','test',$1,'ops-model',10,20)", e.ch)
	if err != nil {
		t.Fatal(err)
	}
	b.UsdRate = 1
	table := &priceTable{Prices: map[string]priceTableEntry{"ops-model": {priceUSD: priceUSD{In: 10, Out: 20}}}}
	_, err = e.s.DB.Exec(ctx, "INSERT INTO audit_logs(actor_id,action,target_type) SELECT id,'risk.trigger','chat' FROM users CROSS JOIN generate_series(1,3) WHERE email='buyer@x.com'")
	if err != nil {
		t.Fatal(err)
	}
	_, uid := e.user(t, "waiting@x.com")
	_, err = e.s.DB.Exec(ctx, "UPDATE users SET status='pending' WHERE id=$1", uid)
	if err != nil {
		t.Fatal(err)
	}
	options, err := e.s.operatorChoices(ctx, p, table, b)
	if err != nil || len(options) != 3 {
		t.Fatal(options, err)
	}
	for _, choice := range options {
		if !e.s.applyOperator(ctx, run, p, choice, b) {
			t.Fatal(choice)
		}
	}
	if code, _ := e.order(user, item, "wxpay"); code != 403 {
		t.Fatal("restriction", code)
	}
	var total float64
	if err = e.s.DB.QueryRow(ctx, "SELECT (price_input_per_m+price_output_per_m)::float8 FROM models WHERE slug='ops-model'").Scan(&total); err != nil || total != 31.5 {
		t.Fatal(total, err)
	}
}
