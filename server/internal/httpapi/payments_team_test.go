package httpapi

// 团队套餐走完整的收款流程：下单接口 → 模拟易支付网关 → 回调 → 发放 → 退款。
import (
	"fmt"
	"sync"
	"testing"
	"time"
)

type teamPay struct {
	*tEnv
	t    *testing.T
	f    *fakeEpay
	boss *teamUser
	org  string
	plan string
}

func newTeamPay(t *testing.T, email string) *teamPay {
	e, f, _ := paySetup(t)
	tok, _ := e.user(t, email)
	x := &teamPay{tEnv: e, t: t, f: f, boss: &teamUser{t: t, e: e.env, email: email, tok: tok}}
	e.sql(t, `INSERT INTO settings (key, value) VALUES ($1,'{"maxPending":10,"perMinute":100,"perDay":100}') ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, keyPayments)
	x.plan = e.teamPlan(t, "seat_min=2, seat_max=10, seat_price=3000")
	x.org = jsonOf[idOnly](x.boss.must(201, "POST", "/orgs", map[string]string{"name": "研发"})).ID
	return x
}

func (x *teamPay) create(action string, seats int) (int, map[string]any) {
	c, b := x.call("POST", api5+"/payments/orders", x.boss.tok, map[string]any{"kind": "team_plan", "planId": x.plan, "teamId": x.org, "action": action, "seats": seats, "method": "alipay"})
	return c, jsonOf[map[string]any](b)
}

func (x *teamPay) mk(action string, seats int) map[string]any {
	x.t.Helper()
	c, o := x.create(action, seats)
	if c != 201 {
		x.t.Fatalf("下单 %s %d: %d %v", action, seats, c, o)
	}
	return o
}

// pay 付款并让网关重复、并发地通知 n 次。
func (x *teamPay) pay(n int, orders ...map[string]any) {
	x.t.Helper()
	var wg sync.WaitGroup
	for _, o := range orders {
		out, money := o["outTradeNo"].(string), o["amount"].(string)
		x.f.markPaid(out, money)
		for range n {
			wg.Go(func() {
				if b := x.payNotifyCall(x.t, notifyParams(out, money), fakeKey); b != "success" {
					x.t.Errorf("回调应答: %s", b)
				}
			})
		}
	}
	wg.Wait()
}

func (x *teamPay) want(what string, seats, days int) {
	x.t.Helper()
	p, err := x.s.teamPeriod(x.t.Context(), x.s.DB, x.org)
	if err != nil {
		x.t.Fatal(err)
	}
	gs, gd := 0, 0
	if p != nil {
		gs, gd = p.Seats, int(time.Until(p.ChainEnd).Hours()/24+0.5)
	}
	if gs != seats || gd != days {
		x.t.Fatalf("%s: %d 席 %d 天，应为 %d 席 %d 天", what, gs, gd, seats, days)
	}
}

func (x *teamPay) status(what string, o map[string]any, status string, fulfilled bool) {
	x.t.Helper()
	if st, _, ful := x.orderStatus(o["id"].(string)); st != status || ful != fulfilled {
		x.t.Fatalf("%s: %s %v", what, st, ful)
	}
}

func TestTeamCheckout(t *testing.T) {
	x := newTeamPay(t, "teampay@x.com")

	// 报价被拒时给出团队模块的状态码和原因
	for _, c := range []struct {
		action string
		seats  int
		status int
		code   string
	}{{"new", 1, 400, "team.seats_range"}, {"new", 11, 400, "team.seats_range"}, {"add_seats", 1, 403, codeTeamPlanRequired}} {
		if s, m := x.create(c.action, c.seats); s != c.status || m["code"] != c.code {
			t.Fatalf("%s %d: %d %v", c.action, c.seats, s, m)
		}
	}
	other, _ := x.user(t, "outsider@x.com")
	c, b := x.call("POST", api5+"/payments/orders", other, map[string]any{"kind": "team_plan", "planId": x.plan, "teamId": x.org, "action": "new", "seats": 3, "method": "alipay"})
	wantErr(t, "外人给别人的团队下单", c, b, 403, "org.not_member")
	x.sql(t, `UPDATE plans SET seat_price=0 WHERE id=$1`, x.plan)
	if s, m := x.create("new", 3); s != 409 || m["code"] != "team.price_unset" {
		t.Fatalf("没设价格: %d %v", s, m)
	}
	x.sql(t, `UPDATE plans SET seat_price=3000 WHERE id=$1`, x.plan)

	// 开通：重复且并发的通知只发放一次；下单后改价不影响已下的单
	first := x.mk("new", 3)
	x.sql(t, `UPDATE plans SET seat_price=9900 WHERE id=$1`, x.plan)
	if first["amount"] != "90.00" || rnum(first, "seats") != 3 {
		t.Fatalf("金额: %v", first)
	}
	if got := x.payNotifyCall(t, notifyParams(first["outTradeNo"].(string), "0.01"), fakeKey); got == "success" {
		x.status("金额不符", first, "pending", false)
	}
	x.want("金额不符不能开通", 0, 0)
	x.pay(8, first)
	x.sql(t, `UPDATE plans SET seat_price=3000 WHERE id=$1`, x.plan)
	x.status("开通", first, "paid", true)
	x.want("开通", 3, 30)
	eq(t, "发放记录", x.num(t, `SELECT count(*) FROM org_order_grants WHERE order_id=$1::uuid`, first["id"]), 1)

	// 加席位：按剩余时间收费；续费接在后面
	add := x.mk("add_seats", 2)
	if n := rnum(add, "amountCents"); n < 5990 || n > 6000 {
		t.Fatalf("加席位金额: %v", n)
	}
	x.pay(6, add)
	x.want("加席位", 5, 30)
	renew := x.mk("renew", 4)
	x.pay(6, renew)
	x.want("续费", 5, 60)

	// 部分退款不动席位和日期；退满才撤销，且只撤销这一单
	id := add["id"].(string)
	if c, m := x.refundOrder(id, map[string]any{"reason": "部分", "amount": "10"}); c != 200 || m["refundState"] != "partial" || m["status"] != "paid" {
		t.Fatalf("部分退款: %d %v", c, m)
	}
	x.want("部分退款后", 5, 60)
	if c, m := x.refundOrder(id, map[string]any{"reason": "退满", "viaGateway": false}); c != 200 || m["refundState"] != "full" || m["status"] != "refunded" {
		t.Fatalf("退满: %d %v", c, m)
	}
	x.want("加席位退满后", 3, 60)
	x.pay(3, add) // 退款后网关又重发
	x.want("退款后重发通知", 3, 60)
	if c, _ := x.refundOrder(id, map[string]any{"reason": "再退"}); c != 409 {
		t.Fatalf("重复退款: %d", c)
	}

	// 退掉第一单，续费的 30 天立即开始；成员多于席位时不移除，只是不能再加人
	x.sql(t, `INSERT INTO users (email, password_hash) SELECT 'tp'||g||'@x.com','x' FROM generate_series(1,5) g ON CONFLICT DO NOTHING`)
	x.sql(t, `INSERT INTO org_members (org_id, user_id, role_id, status) SELECT $1::uuid, id, $2::uuid, 'active' FROM users WHERE email LIKE 'tp_@x.com'`, x.org, roleMember)
	members := func() int {
		return x.num(t, `SELECT count(*) FROM org_members WHERE org_id=$1 AND status='active'`, x.org)
	}
	eq(t, "成员", members(), 6)
	if c, _ := x.refundOrder(first["id"].(string), map[string]any{"reason": "退第一单"}); c != 200 {
		t.Fatalf("退第一单: %d", c)
	}
	x.want("退第一单后", 4, 30)
	eq(t, "不移除成员", members(), 6)
	if s, m := x.create("renew", 5); s != 409 || m["code"] != "team.seats_below_members" {
		t.Fatalf("续费席位少于成员: %d %v", s, m)
	}
	if c, _ := x.refundOrder(renew["id"].(string), map[string]any{"reason": "全退"}); c != 200 {
		t.Fatalf("全退: %d", c)
	}
	x.want("全退后没有套餐", 0, 0)
	eq(t, "全退后成员仍在", members(), 6)
}

// 加席位的订单在套餐到期后才付款：钱记下，不发放，转人工；补单仍然发放不了，可以退款。
func TestTeamCheckoutLateAddSeats(t *testing.T) {
	x := newTeamPay(t, "teamlate@x.com")
	x.pay(1, x.mk("new", 3))
	add := x.mk("add_seats", 2)
	x.sql(t, `UPDATE org_subscriptions SET starts_at=starts_at-interval '40 days', ends_at=ends_at-interval '40 days' WHERE org_id=$1`, x.org)
	x.sql(t, `UPDATE payment_orders SET period_end=now()-interval '10 days', quote=jsonb_set(quote,'{PeriodEnd}',to_jsonb(now()-interval '10 days')) WHERE id=$1::uuid`, add["id"])
	x.pay(5, add)
	x.status("到期后付款", add, "failed", false)
	path := api5 + "/platform/payments/orders/" + add["id"].(string)
	m := jsonOf[map[string]any](mustBody(x.call("GET", path, x.admin, nil)))
	if m["reviewReason"] == "" || rnum(m, "paidCents") != rnum(add, "amountCents") {
		t.Fatalf("应记下收款并提醒管理员: %v", m)
	}
	if c, b := x.call("POST", path+"/fulfill", x.admin, map[string]any{"reason": "试补单"}); c == 200 {
		t.Fatalf("到期的加席位不应补发成功: %s", b)
	}
	x.status("补单失败后", add, "failed", false)
	x.want("没有开通", 0, 0)
	if c, m := x.refundOrder(add["id"].(string), map[string]any{"reason": "到期未发放"}); c != 200 || m["status"] != "refunded" {
		t.Fatalf("退款: %d %v", c, m)
	}
	// 套餐到期后可以重新开通
	x.pay(1, x.mk("new", 2))
	x.want("重新开通", 2, 30)
}

// 不同订单的通知同时到达，和退款交错：天数不丢、不重复。
func TestTeamCheckoutConcurrent(t *testing.T) {
	x := newTeamPay(t, "teamconc@x.com")
	first := x.mk("new", 3)
	x.pay(1, first)
	a, b := x.mk("renew", 3), x.mk("renew", 3)
	x.pay(6, a, b)
	x.want("两笔续费同时到账", 3, 90)
	add := x.mk("add_seats", 1)
	c := x.mk("renew", 3)
	codes := make([]int, 4)
	var wg sync.WaitGroup
	wg.Go(func() { x.pay(4, add, c) })
	for i := range codes {
		wg.Go(func() { codes[i], _ = x.refundOrder(a["id"].(string), map[string]any{"reason": "并发退款"}) })
	}
	wg.Wait()
	if n := fmt.Sprint(codes); x.num(t, `SELECT count(*) FROM payment_refunds WHERE order_id=$1::uuid AND status='succeeded'`, a["id"]) != 1 {
		t.Fatalf("并发退款应只成功一次: %s", n)
	}
	x.want("付款与退款交错", 4, 90)
}

// 团队套餐不能做成个人的套餐订阅商品，已有的也不能再卖。
func TestTeamPlanNotSoldAsPersonal(t *testing.T) {
	x := newTeamPay(t, "teamitem@x.com")
	a5Plans(t, x.tEnv)
	body := map[string]any{"kind": "plan_subscription", "name": "月卡", "planId": x.plan, "planDays": 30, "price": "20"}
	for _, ref := range []string{x.plan, "team"} {
		body["planId"] = ref
		c, b := x.call("POST", api5+"/platform/payments/items", x.admin, body)
		wantErr(t, "新建", c, b, 400, "payment.item_invalid")
	}
	body["planId"] = "pay-plus"
	item := x.item(t, body)
	c, b := x.call("PATCH", api5+"/platform/payments/items/"+item, x.admin, map[string]any{"planId": x.plan})
	wantErr(t, "修改", c, b, 400, "payment.item_invalid")
	_, o := x.order(x.boss.tok, item, "alipay")
	x.sql(t, `UPDATE price_items SET plan_id=$2::uuid WHERE id=$1::uuid`, item, x.plan) // 升级前就存在的商品
	c, b = x.call("PATCH", api5+"/platform/payments/items/"+item, x.admin, map[string]any{"price": "21"})
	wantErr(t, "改价", c, b, 400, "payment.item_invalid")
	if c, m := x.order(x.boss.tok, item, "alipay"); c != 400 || m["code"] != "pay.item_unavailable" {
		t.Fatalf("下单: %d %v", c, m)
	}
	if _, b := x.call("GET", api5+"/payments/store", x.boss.tok, nil); len(jsonOf[struct{ Items []any }](b).Items) != 0 {
		t.Fatalf("商店不应列出: %s", b)
	}
	// 下单时是个人套餐、付款前改成了团队套餐：不发放，转人工
	x.sql(t, `UPDATE payment_orders SET item_snapshot=jsonb_set(item_snapshot,'{planId}',to_jsonb($2::text)) WHERE id=$1::uuid`, o["id"], x.plan)
	x.pay(2, o)
	x.status("付款", o, "failed", false)
	eq(t, "个人订阅", x.num(t, `SELECT count(*) FROM subscriptions WHERE plan_id=$1::uuid`, x.plan), 0)
}
