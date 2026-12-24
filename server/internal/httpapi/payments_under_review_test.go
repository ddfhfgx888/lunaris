package httpapi

import (
	"context"
	"strings"
	"testing"
)

// 可能已收到钱但要管理员核对时，买家看到 underReview，不再拿到付款链接，也看不到内部原因
func TestPayUnderReview(t *testing.T) {
	e, f, _ := paySetup(t)
	a5Plans(t, e)
	hold := 13
	var applied, reversed int
	registerOrderHandler("test_review", func(*Server) OrderHandler { return fakeHandler{&applied, &reversed, &hold} })
	defer delete(orderHandlerMakers, "test_review")
	u, _ := e.user(t, "rv@x.com")
	it := e.item(t, m{"kind": "credits_pack", "name": "包", "faceAmount": 10, "price": "5.00"})
	mine := func(id string) (m, string) {
		c, b := e.call("GET", api5+"/payments/orders/"+id, u, nil)
		if c != 200 {
			t.Fatalf("查订单: %d %s", c, b)
		}
		return jsonOf[m](b), string(b)
	}
	check := func(name, id, status string, want bool) {
		t.Helper()
		o, raw := mine(id)
		if o["status"] != status || o["underReview"] != want {
			t.Errorf("%s: status=%v underReview=%v，应为 %s %v", name, o["status"], o["underReview"], status, want)
		}
		if want && (o["payUrl"] != nil || o["qrcode"] != nil || o["urlscheme"] != nil) {
			t.Errorf("%s: 核对中还给了付款链接", name)
		}
		for _, k := range []string{"reviewReason", "failReason", "不一致", "人工处理", "refundUnconfirmed"} {
			if strings.Contains(raw, k) {
				t.Errorf("%s: 买家看到了内部信息 %s", name, k)
			}
		}
	}

	// 金额不符：订单仍是待支付
	_, o := e.order(u, it, "wxpay")
	id, out := o["id"].(string), o["outTradeNo"].(string)
	check("付款前", id, "pending", false)
	f.markPaid(out, "4.00")
	e.payNotifyCall(t, notifyParams(out, "4.00"), fakeKey)
	check("金额不符", id, "pending", true)
	if c, b := e.call("POST", api5+"/payments/orders/"+id+"/cancel", u, nil); c != 409 || !strings.Contains(string(b), "pay.under_review") {
		t.Errorf("核对中不能取消: %d %s", c, b)
	}
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE payment_orders SET status='closed', closed_at=now() WHERE id=$1::uuid`, id)
	check("过期后仍在核对", id, "closed", true)
	if c, _ := e.call("POST", api5+"/platform/payments/orders/"+id+"/review", e.admin, m{"note": "已处理"}); c != 200 {
		t.Fatalf("标记处理完: %d", c)
	}
	check("处理完", id, "closed", false)

	// 模块要求人工处理（OrderHold）与发放失败
	c, b := e.call("POST", api5+"/payments/orders", u, m{"kind": "test_review", "teamId": "00000000-0000-4000-8000-000000000001", "action": "new", "seats": 13, "method": "alipay"})
	if c != 201 {
		t.Fatalf("下单: %d %s", c, b)
	}
	o = jsonOf[m](b)
	id, out = o["id"].(string), o["outTradeNo"].(string)
	f.markPaid(out, "130.00")
	e.payNotifyCall(t, notifyParams(out, "130.00"), fakeKey)
	check("转人工", id, "failed", true)
	hold = 0
	if c, b := e.call("POST", api5+"/platform/payments/orders/"+id+"/fulfill", e.admin, m{"reason": "已处理"}); c != 200 {
		t.Fatalf("补单: %d %s", c, b)
	}
	check("补单后", id, "paid", false)

	// 已发放的订单带着待处理提醒（疑似重复付款）时，买家仍是支付成功
	e.s.flagOrder(context.Background(), dbExec{e.s}, id, "收到另一笔网关交易")
	check("已发放", id, "paid", false)
	if _, b := e.call("GET", api5+"/payments/orders", u, nil); strings.Contains(string(b), "reviewReason") || !strings.Contains(string(b), "underReview") {
		t.Errorf("订单列表: %s", b)
	}
}
