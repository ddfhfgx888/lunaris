package httpapi

import (
	"context"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"
)

// 重置卡“每 7 天最多 N 张”：同时提交两张时也只能用一张
func TestPayAuditResetCardConcurrent(t *testing.T) {
	e := tSetup(t)
	a5Plans(t, e)
	c, b := e.call("POST", api5+"/platform/redeem-batches", e.admin, map[string]any{"name": "r", "kind": "reset", "count": 40, "resetMaxPer7d": 1})
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	codes := jsonOf[struct{ Codes []string }](b).Codes
	over := 0
	for i := 0; i < 20; i++ {
		tok, uid := e.user(t, fmt.Sprintf("rc%d@x.com", i))
		var wg sync.WaitGroup
		start := make(chan struct{})
		for j := 0; j < 2; j++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				e.call("POST", api5+"/redeem", tok, map[string]any{"code": codes[i*2+j]})
			}()
		}
		close(start)
		wg.Wait()
		var n int
		_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM redemptions WHERE user_id=$1`, uid).Scan(&n)
		if n != 1 {
			over++
		}
	}
	if over > 0 {
		t.Errorf("20 个用户里有 %d 个没有恰好用掉 1 张", over)
	}
}

// 套餐订单通过网关退款：部分退款保留套餐，退满后套餐结束，网关收到两笔不同的退款
func TestRefundPlanViaGateway(t *testing.T) {
	e, f, chID := paySetup(t)
	a5Plans(t, e)
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	u, uid := e.user(t, "pg@x.com")
	it := e.item(t, map[string]any{"kind": "plan_subscription", "name": "月卡", "planId": "pay-plus", "planDays": 30, "bonusAmount": 3, "price": "20"})
	id := e.buy(t, f, u, it, "20.00")
	if c, m := e.refundOrder(id, map[string]any{"reason": "x", "amount": "5", "viaGateway": true}); c != 200 || m["refundState"] != "partial" || e.mePlan(u)["slug"] != "pay-plus" {
		t.Fatalf("部分退款: %d %v", c, m)
	}
	if c, m := e.refundOrder(id, map[string]any{"reason": "x", "viaGateway": true}); c != 200 || m["status"] != "refunded" || e.mePlan(u)["slug"] != "pay-free" || e.balanceOf(uid) != 0 {
		t.Fatalf("退完: %d %v 套餐=%v 余额=%d", c, m, e.mePlan(u)["slug"], e.balanceOf(uid))
	}
	if len(f.refunds) != 2 || f.refunds[0].Get("money") != "5.00" || f.refunds[1].Get("money") != "15.00" || f.refunds[0].Get("out_refund_no") == f.refunds[1].Get("out_refund_no") {
		t.Fatalf("网关收到的退款: %v", f.refunds)
	}
}

// 后台与客服扣额度都不能扣成负数；非数字、0 要报错
func TestAdjustCreditsNotNegative(t *testing.T) {
	e, _, _ := paySetup(t)
	_, uid := e.user(t, "ac@x.com")
	admin := func(v any) int {
		c, _ := e.call("PATCH", api5+"/platform/users/"+uid, e.admin, map[string]any{"amountDelta": v})
		return c
	}
	desk := func(v string) int {
		r := httptest.NewRequest("POST", "/", strings.NewReader(`{"amountDelta":`+v+`,"reason":"x"}`))
		rc := chi.NewRouteContext()
		rc.URLParams.Add("userId", uid)
		r = r.WithContext(context.WithValue(context.WithValue(r.Context(), chi.RouteCtxKey, rc), supportAgentCtxKey{}, &supportAgentInfo{DisplayName: "a"}))
		w := httptest.NewRecorder()
		e.s.supportDeskAdjustCredits(w, r)
		return w.Code
	}
	if c := admin(5); c != 204 {
		t.Fatalf("加额度: %d", c)
	}
	for name, c := range map[string]int{"后台扣多": admin(-6), "后台非数字": admin("abc"), "客服扣多": desk("-6"), "客服 0": desk("0"), "客服空": desk("null"), "客服非数字": desk(`"abc"`)} {
		if c != 400 {
			t.Errorf("%s: %d", name, c)
		}
	}
	if b := e.balanceOf(uid); b != 5_000_000 {
		t.Fatalf("被拒绝的调整不能改余额: %d", b)
	}
	if c := desk("-5"); c != 200 || e.balanceOf(uid) != 0 {
		t.Fatalf("正好扣到 0: %d %d", c, e.balanceOf(uid))
	}
}