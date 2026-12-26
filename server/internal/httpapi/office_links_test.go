package httpapi

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOfficeLinks(t *testing.T) {
	e, admin, _ := authSetup(t)
	t.Setenv("LUNARIS_DINGTALK_APP_SECRET", "fixture")
	t.Setenv("LUNARIS_DINGTALK_CORP_ID", "corp")
	ctx := context.Background()
	var uid string
	if err := e.s.DB.QueryRow(ctx, "SELECT id FROM users WHERE email='admin@x.com'").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DB.Exec(ctx, "INSERT INTO users(email,password_hash,status) VALUES ('pending@example.test','x','pending')"); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/office", nil)
	w := httptest.NewRecorder()
	e.s.dingInbound(w, r)
	if w.Code != 403 {
		t.Fatal(w.Code)
	}
	code, data := e.call("POST", api5+"/me/office", admin, nil)
	if code != 200 {
		t.Fatalf("%d %s", code, data)
	}
	pin := jsonOf[map[string]any](data)["code"].(string)
	cmd := func(text string) string { return e.s.officeCommand(r, "dingtalk", "corp/user", text) }
	if !strings.Contains(cmd("绑定 "+pin), "已绑定") || strings.Contains(cmd("绑定 "+pin), "已绑定") {
		t.Fatal("binding")
	}
	if !strings.Contains(cmd("待办"), "pending@example.test") {
		t.Fatal("queue")
	}
	if !strings.Contains(cmd("额度"), "5 小时") {
		t.Fatal("quota")
	}
	_, data = e.call("GET", api5+"/me/reviews", admin, nil)
	items := jsonOf[[]officeReview](data)
	if len(items) != 1 {
		t.Fatalf("%s", data)
	}
	v := items[0].Code
	if _, err := e.s.DB.Exec(ctx, "UPDATE users SET platform_role='ops' WHERE id=$1", uid); err != nil {
		t.Fatal(err)
	}
	if cmd("通过 "+v) == "审核完成。" {
		t.Fatal("overreach")
	}
	if err := e.s.saveSetting(ctx, protectionKey, protection{Grants: map[string][]string{uid: {"review"}}}); err != nil {
		t.Fatal(err)
	}
	if cmd("通过 "+v) != "审核完成。" || cmd("拒绝 "+v) == "审核完成。" {
		t.Fatal("decision")
	}
	if code, _ := e.call("DELETE", api5+"/me/office", admin, nil); code != 204 || strings.Contains(cmd("额度"), "5 小时") {
		t.Fatal("unlink")
	}
	message := officeCode(12)
	if !e.s.firstOfficeMessage(ctx, "dingtalk", message) || e.s.firstOfficeMessage(ctx, "dingtalk", message) {
		t.Fatal("duplicate")
	}
}

func TestPersonalPricing(t *testing.T) {
	first := int64(850)
	item := &priceItem{Kind: kindPlanSub, PriceCents: 1000, FirstPriceCents: &first}
	p := protection{Benefits: map[string]benefit{"u": {Discount: 20}}}
	if p.price("u", item, true) != 800 || p.price("u", item, false) != 800 || p.price("wrong", item, false) != 1000 {
		t.Fatal("personal discount")
	}
	first = 700
	if p.price("u", item, true) != 700 {
		t.Fatal("lower price")
	}
	p.Benefits["u"] = benefit{Discount: 50, Until: 1}
	if p.price("u", item, false) != 1000 {
		t.Fatal("expired")
	}
	p.Benefits["u"] = benefit{Discount: 50}
	item.Kind = kindCredits
	if p.price("u", item, false) != 1000 {
		t.Fatal("ineligible")
	}
}
