package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

func (e *tEnv) buy(t *testing.T, f *fakeEpay, tok, item, money string) string {
	t.Helper()
	c, o := e.order(tok, item, "wxpay")
	if c != 201 {
		t.Fatalf("下单: %d %v", c, o)
	}
	f.markPaid(o["outTradeNo"].(string), money)
	if r := e.payNotifyCall(t, notifyParams(o["outTradeNo"].(string), money), fakeKey); r != "success" {
		t.Fatalf("回调: %s", r)
	}
	return o["id"].(string)
}

func (e *tEnv) refundOrder(id string, body map[string]any) (int, map[string]any) {
	c, b := e.call("POST", api5+"/platform/payments/orders/"+id+"/refund", e.admin, body)
	return c, jsonOf[map[string]any](b)
}

func TestRefundMath(t *testing.T) {
	// 分成任意多次退，收回的总数都正好等于发放的总数
	for _, c := range []struct{ granted, paid int64 }{{10_000_000, 500}, {1, 3}, {7, 1000}, {math.MaxInt64 / 4, 10_000_000}} {
		var refunded, done int64
		for refunded < c.paid {
			step := min(max(1, c.paid/7), c.paid-refunded)
			back, short := reclaimFor(c.granted, done, c.granted-done, c.paid, refunded, step)
			if back < 0 || short != 0 {
				t.Fatalf("%+v: back=%d short=%d", c, back, short)
			}
			done, refunded = done+back, refunded+step
		}
		if done != c.granted {
			t.Errorf("%+v: 共收回 %d", c, done)
		}
	}
	if back, short := reclaimFor(100, 0, 30, 10, 0, 10); back != 30 || short != 70 {
		t.Errorf("余额不足: %d %d", back, short)
	}
	if back, _ := reclaimFor(100, 0, -5, 10, 0, 10); back != 0 {
		t.Errorf("余额为负时不能再扣: %d", back)
	}
}

func TestRefundSeveralPartials(t *testing.T) {
	e, f, chID := paySetup(t)
	a5Plans(t, e)
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	u, uid := e.user(t, "sp@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 10, "price": "3.33"})
	id := e.buy(t, f, u, it, "3.33")
	seen := map[string]bool{}
	for i := 0; i < 3; i++ {
		c, m := e.refundOrder(id, map[string]any{"reason": "x", "amount": "1.11", "viaGateway": true})
		if c != 200 {
			t.Fatalf("第 %d 次: %d %v", i+1, c, m)
		}
		seen[f.refunds[i].Get("out_refund_no")] = true
		if want := []string{"paid", "paid", "refunded"}[i]; m["status"] != want {
			t.Fatalf("第 %d 次状态 %v", i+1, m["status"])
		}
	}
	if len(seen) != 3 || e.balanceOf(uid) != 0 {
		t.Fatalf("每次退款应有自己的单号并正好收完: %v %d", seen, e.balanceOf(uid))
	}
	if c, _ := e.refundOrder(id, map[string]any{"reason": "x", "amount": "0.01"}); c != 409 {
		t.Fatalf("退满后不能再退: %d", c)
	}
	// 并发部分退款：总额不能超过实付
	id = e.buy(t, f, u, it, "3.33")
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.refundOrder(id, map[string]any{"reason": "x", "amount": "2.00", "viaGateway": i%2 == 0})
		}()
	}
	wg.Wait()
	var cents, rows int64
	_ = e.s.DB.QueryRow(context.Background(), `SELECT refund_cents, (SELECT count(*) FROM payment_refunds WHERE order_id=o.id AND status='succeeded') FROM payment_orders o WHERE id=$1::uuid`, id).Scan(&cents, &rows)
	if cents != 200 || rows != 1 {
		t.Fatalf("并发退款超额: %d 分，%d 笔", cents, rows)
	}
}

func TestRefundNotRefunded(t *testing.T) {
	e, f, chID := paySetup(t)
	a5Plans(t, e)
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	u, uid := e.user(t, "nr@x.com")
	id := e.buy(t, f, u, e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 10, "price": "5"}), "5.00")
	set := func(s string) {
		f.mu.Lock()
		f.refund = func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(s)) }
		f.mu.Unlock()
	}
	set(`{"code":0}`) // code=0 且没有说明：不能当成失败
	if c, m := e.refundOrder(id, map[string]any{"reason": "x", "viaGateway": true}); c != 502 || m["code"] != "pay.refund_unconfirmed" {
		t.Fatalf("%d %v", c, m)
	}
	if n := rnum(jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders?review=true", e.admin, nil))), "total"); n != 1 {
		t.Fatalf("待处理筛选: %v", n)
	}
	if c, m := e.refundOrder(id, map[string]any{"resolution": "not_refunded"}); c != 200 || m["status"] != "paid" || rnum(m, "refundCents") != 0 || e.balanceOf(uid) != 10_000_000 {
		t.Fatalf("取消退款: %d %v", c, m)
	}
	set(`{"code":0,"msg":"退款成功！退款金额￥5.00"}`) // 用 0 表示成功的站点
	if c, m := e.refundOrder(id, map[string]any{"reason": "x", "viaGateway": true}); c != 200 || m["status"] != "refunded" {
		t.Fatalf("code 0: %d %v", c, m)
	}
}

func TestRefundPlanRenewalFirstPriceReset(t *testing.T) {
	e, f, _ := paySetup(t)
	a5Plans(t, e)
	u, uid := e.user(t, "pl@x.com")
	plan := e.item(t, map[string]any{"kind": "plan_subscription", "name": "月卡", "planId": "pay-plus", "planDays": 30, "bonusAmount": 3, "price": "20", "firstPrice": "9.90"})
	days := func() (d float64) {
		_ = e.s.DB.QueryRow(context.Background(), `SELECT COALESCE(EXTRACT(epoch FROM max(ends_at)-now())/86400,0)::float8 FROM subscriptions WHERE user_id=$1 AND ends_at>now()`, uid).Scan(&d)
		return
	}
	first := e.buy(t, f, u, plan, "9.90")
	second := e.buy(t, f, u, plan, "20.00")
	if d := days(); d < 59 {
		t.Fatalf("续期: %v", d)
	}
	// 部分退款：套餐和日期不变
	if c, m := e.refundOrder(second, map[string]any{"reason": "x", "amount": "5"}); c != 200 || days() < 59 || m["status"] != "paid" {
		t.Fatalf("部分退款不应动套餐: %d %v", c, days())
	}
	// 首单价订单按实付 9.90 退，不能按原价
	if c, _ := e.refundOrder(first, map[string]any{"reason": "x", "amount": "20"}); c != 400 {
		t.Fatalf("首单价订单超额退款: %d", c)
	}
	if c, m := e.refundOrder(first, map[string]any{"reason": "x"}); c != 200 || rnum(m, "refundCents") != 990 {
		t.Fatalf("首单价退款: %d %v", c, m)
	}
	if d := days(); d < 28.9 || d > 31.1 || e.mePlan(u)["name"] != "Plus" {
		t.Fatalf("退掉第一单后，第二单的 30 天应马上生效且不缩短: %v %v", d, e.mePlan(u)["name"])
	}
	// 选择同时结束套餐
	if c, m := e.refundOrder(second, map[string]any{"reason": "x", "amount": "5", "endPlan": true}); c != 200 || days() != 0 || m["status"] != "paid" {
		t.Fatalf("同时结束套餐: %d %v", c, days())
	}
	card := e.buy(t, f, u, e.item(t, map[string]any{"kind": "reset_card", "name": "重置卡", "price": "1"}), "1.00")
	d := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders/"+card, e.admin, nil)))
	if d["refundPreview"].(map[string]any)["suggested"] != "0.00" {
		t.Fatalf("重置卡建议金额: %v", d["refundPreview"])
	}
	if c, m := e.refundOrder(card, map[string]any{"reason": "x"}); c != 200 || m["status"] != "refunded" {
		t.Fatalf("重置卡退款: %d", c)
	}
}

// 其它模块处理的订单：报价冻结、发放一次、部分退款不撤销、退满撤销一次、不能自动处理时转人工
type fakeHandler struct{ applied, reversed, hold *int }

func (h fakeHandler) Quote(_ context.Context, in OrderQuoteIn) (*OrderQuote, error) {
	if in.Seats > 50 {
		return nil, errors.New("席位过多")
	}
	return &OrderQuote{AmountCents: int64(in.Seats) * 1000, UnitPriceCents: 1000, Title: "测试", TeamID: in.TeamID, Action: in.Action, Seats: in.Seats}, nil
}
func (h fakeHandler) Apply(_ context.Context, _ pgx.Tx, o FrozenOrder) (*OrderEffect, error) {
	if o.Seats == *h.hold {
		return nil, OrderHold("团队已到期，需要人工处理")
	}
	*h.applied += o.Seats
	return &OrderEffect{Text: fmt.Sprintf("%d 席", o.Seats)}, nil
}
func (h fakeHandler) Reverse(_ context.Context, _ pgx.Tx, o FrozenOrder, reason string) (*OrderEffect, error) {
	*h.reversed += o.Seats
	return nil, OrderHold("席位已分配：" + reason)
}

func TestOrderHandlerFlow(t *testing.T) {
	var applied, reversed int
	hold := 13
	registerOrderHandler("test_team", func(*Server) OrderHandler { return fakeHandler{&applied, &reversed, &hold} })
	defer delete(orderHandlerMakers, "test_team")
	e, f, _ := paySetup(t)
	a5Plans(t, e)
	u, _ := e.user(t, "th@x.com")
	team := "00000000-0000-4000-8000-000000000001"
	mk := func(seats int) (int, map[string]any) {
		c, b := e.call("POST", api5+"/payments/orders", u, map[string]any{"kind": "test_team", "teamId": team, "action": "new", "seats": seats, "method": "alipay"})
		return c, jsonOf[map[string]any](b)
	}
	if c, _ := mk(51); c != 400 {
		t.Fatalf("报价失败: %d", c)
	}
	pay := func(o map[string]any, money string) {
		f.markPaid(o["outTradeNo"].(string), money)
		for i := 0; i < 2; i++ {
			e.payNotifyCall(t, notifyParams(o["outTradeNo"].(string), money), fakeKey)
		}
	}
	c, o := mk(3)
	if c != 201 || rnum(o, "amountCents") != 3000 || rnum(o, "seats") != 3 {
		t.Fatalf("下单: %d %v", c, o)
	}
	pay(o, "30.00")
	id := o["id"].(string)
	if applied != 3 {
		t.Fatalf("应发放一次: %d", applied)
	}
	if c, _ := e.refundOrder(id, map[string]any{"reason": "a", "amount": "10"}); c != 200 || reversed != 0 {
		t.Fatalf("部分退款不撤销: %d %d", c, reversed)
	}
	c, m := e.refundOrder(id, map[string]any{"reason": "b"})
	if c != 200 || reversed != 3 || m["status"] != "refunded" || m["reviewReason"] != "席位已分配：b" {
		t.Fatalf("退满: %d %v %v", c, reversed, m["reviewReason"])
	}
	if c, _ := e.call("POST", api5+"/platform/payments/orders/"+id+"/review", e.admin, map[string]any{"note": "已处理"}); c != 200 {
		t.Fatalf("清除待处理: %d", c)
	}
	_, o = mk(13)
	pay(o, "130.00")
	if st, _, ful := e.orderStatus(o["id"].(string)); st != "failed" || ful || applied != 3 {
		t.Fatalf("转人工: %s %v", st, ful)
	}
	// 管理员处理完原因后手动补单：同一个模块再发放一次，之后重复点不再发放
	hold = 0
	for i, want := range []int{200, 409} {
		if c, b := e.call("POST", api5+"/platform/payments/orders/"+o["id"].(string)+"/fulfill", e.admin, map[string]any{"reason": "已处理"}); c != want {
			t.Fatalf("第 %d 次补单: %d %s", i+1, c, b)
		}
	}
	if st, _, ful := e.orderStatus(o["id"].(string)); st != "paid" || !ful || applied != 16 {
		t.Fatalf("补单: %s %v %d", st, ful, applied)
	}
	var q json.RawMessage
	_ = e.s.DB.QueryRow(context.Background(), `SELECT quote FROM payment_orders WHERE id=$1::uuid`, o["id"]).Scan(&q)
	if len(q) == 0 {
		t.Fatal("报价没有冻结")
	}
}
