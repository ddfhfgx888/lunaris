package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestRecurringPayments(t *testing.T) {
	e, admin, _ := authSetup(t)
	ctx := context.Background()
	code, data := e.call("POST", api5+"/platform/plans", admin, map[string]any{"slug": "renew-fixture", "name": "Monthly", "tier": 1})
	if code != 201 {
		t.Fatal(code)
	}
	plan := jsonOf[map[string]any](data)["id"]
	var uid string
	if err := e.s.DB.QueryRow(ctx, "SELECT id FROM users WHERE email='admin@x.com'").Scan(&uid); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.DB.Exec(ctx, "INSERT INTO recurring_accounts(user_id,plan_id,price,ref) VALUES($1,$2,'price_mock','test-ref')", uid, plan); err != nil {
		t.Fatal(err)
	}
	var sub stripeSubscription
	if err := json.Unmarshal([]byte(fmt.Sprintf(`{"id":"sub_mock","customer":"cus_mock","status":"active","metadata":{"lunaris_ref":"test-ref"},"items":{"data":[{"quantity":1,"price":{"id":"price_mock"}}]},"latest_invoice":{"id":"inv_one","currency":"usd","status":"paid","amount_paid":1200,"lines":{"data":[{"price":{"id":"price_mock"},"period":{"start":%d,"end":%d}}]}}}`, time.Now().Unix(), time.Now().Unix()+3600)), &sub); err != nil {
		t.Fatal(err)
	}
	sync := func() {
		t.Helper()
		if err := e.s.syncRecurring(ctx, sub); err != nil {
			t.Fatal(err)
		}
	}
	count := func(n int) {
		t.Helper()
		var receipts, plans int
		if err := e.s.DB.QueryRow(ctx, "SELECT (SELECT count(*) FROM recurring_receipts WHERE user_id=$1),(SELECT count(*) FROM subscriptions WHERE user_id=$1)", uid).Scan(&receipts, &plans); err != nil || receipts != n || plans != min(n, 1) {
			t.Fatal(err, receipts, plans)
		}
	}
	sub.Latest.Status = "open"
	sync()
	count(0)
	sub.Latest.Status = "paid"
	sync()
	sync()
	count(1)
	sub.Latest.ID = "inv_two"
	sub.Latest.Lines.Data[0].Period.End += 3600
	sync()
	count(2)
	sub.Items.Data[0].Price.ID = "price_unknown"
	if e.s.syncRecurring(ctx, sub) == nil {
		t.Fatal("unexpected price accepted")
	}
	sub.Items.Data[0].Price.ID = "price_mock"
	sub.Status = "canceled"
	sync()
	count(2)
	sub.Status = "active"
	sub.Latest.ID = "inv_old"
	sync()
	count(2)
	code, _ = e.call("POST", api5+"/webhooks/renewal/stripe", "", map[string]string{"type": "invoice.paid"})
	if code != 403 {
		t.Fatal(code)
	}
}
