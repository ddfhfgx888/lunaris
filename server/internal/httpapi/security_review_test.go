package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

// 发布前安全检查里确认过的缺陷的回归测试（支付、第三方回调、/v1 错误信息）。

// failTrigger 让满足条件的写入在数据库层失败，模拟瞬时数据库错误；返回撤销函数。
func failTrigger(t *testing.T, e *env, table, op, cond string) func() {
	t.Helper()
	ctx := context.Background()
	drop := func() {
		_, _ = e.s.DB.Exec(ctx, `DROP TRIGGER IF EXISTS test_fail ON `+table)
		_, _ = e.s.DB.Exec(ctx, `DROP FUNCTION IF EXISTS test_fail_fn()`)
	}
	drop()
	for _, q := range []string{`CREATE FUNCTION test_fail_fn() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'simulated'; END $$`,
		`CREATE TRIGGER test_fail BEFORE ` + op + ` ON ` + table + ` FOR EACH ROW WHEN (` + cond + `) EXECUTE FUNCTION test_fail_fn()`} {
		if _, err := e.s.DB.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(drop)
	return drop
}

func TestPayOrderRefusedWhenBillingDisabled(t *testing.T) {
	e, f, _ := paySetup(t)
	user, uid := e.user(t, "nobill@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 1, "price": "1"})
	c, before := e.order(user, it, "alipay")
	if c != 201 {
		t.Fatalf("计费开启时应能下单: %d %v", c, before)
	}
	if _, err := e.s.DB.Exec(context.Background(), `INSERT INTO settings (key,value) VALUES ('billing','{"disabled":true}') ON CONFLICT (key) DO UPDATE SET value=settings.value||'{"disabled":true}'`); err != nil {
		t.Fatal(err)
	}
	e.s.bill.mu.Lock()
	e.s.bill.at = time.Time{} // 清掉 5 秒缓存
	e.s.bill.mu.Unlock()
	if !e.s.billingCfg(context.Background()).Disabled {
		t.Fatal("测试前提：计费应已关闭")
	}
	if c, o := e.order(user, it, "alipay"); c != 503 || o["code"] != "pay.unavailable" {
		t.Fatalf("计费关闭后不应能下单: %d %v", c, o)
	}
	// 关闭之前创建的订单已付款：照常入账，不能吞掉用户的钱
	out := before["outTradeNo"].(string)
	f.markPaid(out, "1.00")
	if r := e.payNotifyCall(t, notifyParams(out, "1.00"), fakeKey); r != "success" || e.balanceOf(uid) != 1_000_000 {
		t.Fatalf("旧订单应照常入账: %s bal=%d", r, e.balanceOf(uid))
	}
}

func TestPayFirstPriceOnlyOnce(t *testing.T) {
	e, _, _ := paySetup(t)
	user, _ := e.user(t, "first@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "首单包", "faceAmount": 10, "price": "10", "firstPrice": "1"})
	c, o1 := e.order(user, it, "alipay")
	if c != 201 || o1["amountCents"] != 100.0 {
		t.Fatalf("首单应是首单价: %d %v", c, o1)
	}
	c, o2 := e.order(user, it, "alipay")
	if c != 201 || o2["amountCents"] != 1000.0 {
		t.Fatalf("已有首单价的待支付订单时，第二单应按原价: %d %v", c, o2)
	}
	for _, o := range []map[string]any{o1, o2} {
		e.call("POST", api5+"/payments/orders/"+o["id"].(string)+"/cancel", user, nil)
	}
	if c, o := e.order(user, it, "alipay"); c != 201 || o["amountCents"] != 100.0 {
		t.Fatalf("取消后仍可享受首单价: %d %v", c, o)
	}
}

func TestPayNotifyRetriesOnDatabaseError(t *testing.T) {
	e, f, _ := paySetup(t)
	user, uid := e.user(t, "dberr@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 1, "price": "1"})
	for _, tc := range []struct{ table, op, cond string }{{"payment_orders", "UPDATE", "NEW.status='paid'"}, {"payment_events", "INSERT", "NEW.dedup_key IS NOT NULL"}} {
		had := e.balanceOf(uid)
		_, o := e.order(user, it, "alipay")
		out := o["outTradeNo"].(string)
		f.markPaid(out, "1.00")
		undo := failTrigger(t, e.env, tc.table, tc.op, tc.cond)
		if r := e.payNotifyCall(t, notifyParams(out, "1.00"), fakeKey); r != "fail" {
			t.Fatalf("%s 写入失败时必须回 fail 让网关重试: %s", tc.table, r)
		}
		undo()
		if r := e.payNotifyCall(t, notifyParams(out, "1.00"), fakeKey); r != "success" || e.balanceOf(uid) != had+1_000_000 {
			t.Fatalf("恢复后重试应入账: %s bal=%d", r, e.balanceOf(uid))
		}
	}
}

func TestRefundSurvivesClientDisconnect(t *testing.T) {
	e, f, chID := paySetup(t)
	user, uid := e.user(t, "refund@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 1, "price": "1"})
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	_, o := e.order(user, it, "alipay")
	id, out := o["id"].(string), o["outTradeNo"].(string)
	f.markPaid(out, "1.00")
	e.payNotifyCall(t, notifyParams(out, "1.00"), fakeKey)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.mu.Lock()
	f.onRefund = func() { cancel(); time.Sleep(300 * time.Millisecond) } // 网关处理退款期间，管理员的浏览器断开
	f.mu.Unlock()
	req, _ := http.NewRequestWithContext(ctx, "POST", e.srv.URL+api5+"/platform/payments/orders/"+id+"/refund", strings.NewReader(`{"reason":"x","viaGateway":true}`))
	req.Header.Set("Authorization", "Bearer "+e.admin)
	req.Header.Set("Content-Type", "application/json")
	if resp, err := http.DefaultClient.Do(req); err == nil {
		resp.Body.Close()
		t.Fatal("测试前提：客户端应已断开")
	}
	st := ""
	for i := 0; i < 50; i++ {
		if st, _, _ = e.orderStatus(id); st == "refunded" {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if st != "refunded" || e.balanceOf(uid) != 0 {
		t.Fatalf("网关已退款，订单应完成退款并回收积分: %s bal=%d", st, e.balanceOf(uid))
	}
}

// 进程在退款途中退出会留下 refunding：过一段时间后允许“仅标记退款”收尾，但不能再次调用网关。
func TestStuckRefundCanBeMarked(t *testing.T) {
	e, f, chID := paySetup(t)
	user, uid := e.user(t, "stuck@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 1, "price": "1"})
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	_, o := e.order(user, it, "alipay")
	id, out := o["id"].(string), o["outTradeNo"].(string)
	f.markPaid(out, "1.00")
	e.payNotifyCall(t, notifyParams(out, "1.00"), fakeKey)
	refund := func(gw bool) int {
		c, _ := e.call("POST", api5+"/platform/payments/orders/"+id+"/refund", e.admin, map[string]any{"reason": "x", "viaGateway": gw})
		return c
	}
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE payment_orders SET status='refunding', updated_at=now() WHERE id=$1::uuid`, id)
	if c := refund(false); c != 409 {
		t.Fatalf("刚开始的退款不能被标记: %d", c)
	}
	_, _ = e.s.DB.Exec(context.Background(), `UPDATE payment_orders SET updated_at=now()-interval '1 hour' WHERE id=$1::uuid`, id)
	if c := refund(true); c != 409 || len(f.refunds) != 0 {
		t.Fatalf("卡住的退款不能再走网关: %d %v", c, f.refunds)
	}
	if c := refund(false); c != 409 {
		t.Fatalf("没有核对就不能收尾: %d", c)
	}
	if c, b := e.call("POST", api5+"/platform/payments/orders/"+id+"/refund", e.admin, map[string]any{"resolution": "done"}); c != 200 || len(f.refunds) != 0 {
		t.Fatalf("核对后应能标记完成: %d %s", c, b)
	}
	if st, _, _ := e.orderStatus(id); st != "refunded" || e.balanceOf(uid) != 0 {
		t.Fatalf("状态: %s bal=%d", st, e.balanceOf(uid))
	}
}

// integrationHook 创建一个已启用的第三方对接，返回带验签头的回调函数。
func integrationHook(t *testing.T, e *tEnv, kind string) func(body string) (int, map[string]any) {
	t.Helper()
	c, b := e.call("POST", api5+"/platform/integrations", e.admin, map[string]any{"kind": kind, "enabled": true, "webhookSecret": "test-webhook-secret", "fulfillMode": "issue_code",
		"skuMap": []any{map[string]any{"sku": "small", "kind": "credits", "amount": 1}}})
	if c != 201 {
		t.Fatalf("创建对接: %d %s", c, b)
	}
	path := api5 + "/webhooks/payment/" + kind + "/" + jsonOf[map[string]any](b)["id"].(string)
	return func(body string) (int, map[string]any) {
		req, _ := http.NewRequest("POST", e.srv.URL+path, strings.NewReader(body))
		req.Header.Set("X-Lunaris-Signature", hmacHex("test-webhook-secret", []byte(body)))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		rb, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, jsonOf[map[string]any](rb)
	}
}

func (e *tEnv) codeCount() (n int) {
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM redeem_codes`).Scan(&n)
	return
}

// 发货与“已履约”记录必须同时成功：记录写不进去时不能发货，否则网关重试会重复发货。
func TestIntegrationFulfillAtomic(t *testing.T) {
	e := tSetup(t)
	hook := integrationHook(t, e, "custom_webhook")
	body := `{"externalOrderId":"A1","sku":"small"}`
	undo := failTrigger(t, e.env, "integration_events", "INSERT", "NEW.status='fulfilled'")
	if c, m := hook(body); c == 200 || e.codeCount() != 0 {
		t.Fatalf("记录失败时不应发货: %d %v 卡密 %d", c, m, e.codeCount())
	}
	undo()
	for i := 0; i < 2; i++ {
		if c, m := hook(body); c != 200 || e.codeCount() != 1 {
			t.Fatalf("重试应只发一次: %d %v 卡密 %d", c, m, e.codeCount())
		}
	}
	// 载荷含 \u0000（jsonb 不接受）时同样只发一次
	for i := 0; i < 2; i++ {
		if c, m := hook(`{"externalOrderId":"A2","sku":"small","note":"a\u0000b\\u0000"}`); c != 200 || e.codeCount() != 2 {
			t.Fatalf("含 NUL 的载荷: %d %v 卡密 %d", c, m, e.codeCount())
		}
	}
}

// 上游的认证 / 额度错误原文可能带渠道 Key 片段与账号信息，不能转给 /v1 用户。
func TestV1UpstreamErrorHidesChannelSecrets(t *testing.T) {
	e, _, _, key := v1Env(t)
	const leak = "sk-chan1234567890abcdef"
	old := e.hook
	e.mu.Lock()
	e.hook = func(w http.ResponseWriter, r *http.Request, body map[string]any) bool {
		msg, _ := json.Marshal(map[string]any{"error": map[string]any{"message": "Incorrect API key provided: " + leak + " org-acct42", "metadata": map[string]any{"raw": leak}}})
		switch lastUserText(body) {
		case "e401":
			w.WriteHeader(401)
			_, _ = w.Write(msg)
		case "e400":
			w.WriteHeader(400)
			_, _ = w.Write(msg)
		case "e200":
			_, _ = w.Write(msg)
		case "stream":
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"a\"}}]}\n\ndata: %s\n\ndata: [DONE]\n\n", bytes.TrimSpace(msg))
		default:
			return old(w, r, body)
		}
		return true
	}
	e.mu.Unlock()
	for _, k := range []string{"e401", "e400", "e200", "stream"} {
		_, b := e.v1Do("/v1/chat/completions", key, map[string]any{"model": "gp", "stream": k == "stream", "messages": userMsg(k)}, nil)
		if strings.Contains(b, leak) || strings.Contains(b, "acct42") || !strings.Contains(b, `"error"`) {
			t.Errorf("%s: 应是不含上游密钥与账号信息的错误: %s", k, b)
		}
	}
}
