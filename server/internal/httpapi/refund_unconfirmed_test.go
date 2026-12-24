package httpapi

import (
	"context"
	"net/http"
	"sync"
	"testing"
)

// 退款请求结果不明时，不能再次请求网关，除非管理员核对后明确要求重发。
func TestUnconfirmedRefund(t *testing.T) {
	e, f, chID := paySetup(t)
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 1, "price": "2"})
	paidOrder := func(mail string) (id, uid string) {
		user, uid := e.user(t, mail)
		_, o := e.order(user, it, "alipay")
		out := o["outTradeNo"].(string)
		f.markPaid(out, "2.00")
		e.payNotifyCall(t, notifyParams(out, "2.00"), fakeKey)
		return o["id"].(string), uid
	}
	refund := func(id string, body map[string]any) (int, string) {
		c, b := e.call("POST", api5+"/platform/payments/orders/"+id+"/refund", e.admin, body)
		return c, string(b)
	}
	gateway := func(h http.HandlerFunc) { f.mu.Lock(); f.refund, f.refunds = h, nil; f.mu.Unlock() }
	sent := func() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.refunds) }
	reply := func(s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(s)) }
	}
	dropped := func(w http.ResponseWriter, _ *http.Request) { panic(http.ErrAbortHandler) } // 收到请求后断线
	plain := map[string]any{"reason": "申请", "viaGateway": true, "amount": "1.50"}
	unconfirmed := func(id string) {
		t.Helper()
		d := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders/"+id, e.admin, nil)))
		if d["status"] != "refunding" || d["refundUnconfirmed"] != true || d["refundTry"] != "1.50" || rnum(d, "refundCents") != 0 {
			t.Fatalf("应为未确认的退款: %v %v %v %v", d["status"], d["refundUnconfirmed"], d["refundTry"], d["refundCents"])
		}
	}

	// 网关明确拒绝：回到已支付，可以再试
	id, uid := paidOrder("rf1@x.com")
	gateway(reply(`{"code":-1,"msg":"余额不足"}`))
	if c, _ := refund(id, plain); c != 502 {
		t.Fatalf("拒绝: %d", c)
	}
	if st, _, _ := e.orderStatus(id); st != "paid" {
		t.Fatalf("明确拒绝后应回到 paid: %s", st)
	}

	// 断线：结果不明。普通重试、仅标记、只填原因都被拒绝，不再请求网关
	gateway(dropped)
	if c, b := refund(id, plain); c != 502 || errCode([]byte(b)) != "pay.refund_unconfirmed" {
		t.Fatalf("断线: %d %s", c, b)
	}
	unconfirmed(id)
	gateway(nil)
	for _, body := range []map[string]any{plain, {"reason": "再试"}} {
		if c, b := refund(id, body); c != 409 || errCode([]byte(b)) != "pay.refund_unconfirmed" {
			t.Fatalf("普通重试应被拒绝: %d %s", c, b)
		}
	}
	if c, _ := refund(id, map[string]any{"resolution": "maybe"}); c != 400 {
		t.Fatalf("resolution 校验: %d", c)
	}
	if sent() != 0 || e.balanceOf(uid) == 0 {
		t.Fatalf("不应请求网关或回收额度: %d", sent())
	}

	// 重发被拒绝（可能正是因为第一次已退款）：仍是未确认，不能回到已支付
	gateway(reply(`{"code":-1,"msg":"订单已退款"}`))
	if c, _ := refund(id, map[string]any{"resolution": "resend"}); c != 502 {
		t.Fatalf("重发被拒绝: %d", c)
	}
	unconfirmed(id)

	// 核对后标记完成：沿用原金额与原因，不请求网关；完成后不能再退
	gateway(nil)
	if c, b := refund(id, map[string]any{"resolution": "done", "amount": "2.00"}); c != 200 || sent() != 0 {
		t.Fatalf("标记完成: %d %s", c, b)
	}
	d := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders/"+id, e.admin, nil)))
	if d["status"] != "paid" || d["refundState"] != "partial" || rnum(d, "refundCents") != 150 || d["refundReason"] != "申请" || e.balanceOf(uid) != 250_000 { // 退 3/4，收回 3/4
		t.Fatalf("完成后: %v %v %v", d["status"], d["refundCents"], d["refundReason"])
	}
	if c, _ := refund(id, map[string]any{"resolution": "resend"}); c != 409 || sent() != 0 {
		t.Fatalf("已退款的订单不能重发: %d", c)
	}

	// 网关 500 也是结果不明；核对后两人同时重发，只发出一次，退款单号与第一次相同
	id, _ = paidOrder("rf2@x.com")
	var first string
	gateway(func(w http.ResponseWriter, r *http.Request) {
		first = r.PostForm.Get("out_refund_no")
		w.WriteHeader(500)
	})
	if c, _ := refund(id, plain); c != 502 {
		t.Fatalf("500: %d", c)
	}
	unconfirmed(id)
	gateway(nil)
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i := range codes {
		wg.Add(1)
		go func() { defer wg.Done(); codes[i], _ = refund(id, map[string]any{"resolution": "resend"}) }()
	}
	wg.Wait()
	ok := 0
	for _, c := range codes {
		if c == 200 {
			ok++
		} else if c != 409 {
			t.Fatalf("并发重发: %v", codes)
		}
	}
	if ok != 1 || sent() != 1 || first == "" || f.refunds[0].Get("out_refund_no") != first || f.refunds[0].Get("money") != "1.50" {
		t.Fatalf("应只重发一次、单号与金额不变: %v %v %q", codes, f.refunds, first)
	}

	// 正常的已支付订单不能用 resolution 绕过
	id, _ = paidOrder("rf3@x.com")
	if c, _ := refund(id, map[string]any{"resolution": "done"}); c != 409 {
		t.Fatalf("没有未确认的退款: %d", c)
	}
	// 连不上网关：请求没有发出，回到已支付
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE payment_channels SET gateway_url='http://127.0.0.1:1' WHERE id::text=$1`, chID)
	if c, b := refund(id, plain); c != 502 || errCode([]byte(b)) != "pay.refund_failed" {
		t.Fatalf("连不上: %d %s", c, b)
	}
	if st, _, _ := e.orderStatus(id); st != "paid" {
		t.Fatalf("没有发出的退款应回到 paid: %s", st)
	}
}
