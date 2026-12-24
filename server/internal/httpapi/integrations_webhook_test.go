package httpapi

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// 外部收款 / 发卡回调的模拟测试：不连接任何真实平台，签名用测试密钥按官方文档的算法现算。
// 官方页面只给了签名头的样子，没有给出能对上的正文和密钥，所以这里没有官方向量可用。

const xSec = "test-webhook-secret"

type xEnv struct {
	*tEnv
	t    *testing.T
	mu   sync.Mutex
	api  map[string]string       // 模拟网关 API：路径（不含查询）→ 回复
	page func(url.Values) string // 非 nil 时由它回答所有查询
	hit  []string
}

// xSetup 默认开着邮件（假 SMTP），否则付款后会多一条没有发给买家的提醒。
func xSetup(t *testing.T) *xEnv {
	x := xSetupNoMail(t)
	xMailOn(t, x, newFakeSMTP(t))
	return x
}

func xSetupNoMail(t *testing.T) *xEnv {
	x := &xEnv{tEnv: tSetup(t), t: t, api: map[string]string{}}
	if _, err := x.s.DB.Exec(context.Background(), `TRUNCATE payment_integrations CASCADE`); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.hit = append(x.hit, r.URL.String())
		if r.Method != "GET" {
			t.Errorf("网关 API 只能读: %s", r.Method)
		}
		b, ok := x.api[r.URL.Path]
		if x.page != nil {
			b, ok = x.page(r.URL.Query()), true
		}
		switch {
		case r.Header.Get("Authorization") != "Bearer api-key":
			w.WriteHeader(401)
		case !ok:
			w.WriteHeader(500)
		default:
			_, _ = io.WriteString(w, b)
		}
	}))
	t.Cleanup(srv.Close)
	x.s.extAPI = map[string]string{"stripe": srv.URL, "lemonsqueezy": srv.URL, "paddle": srv.URL}
	return x
}

type m = map[string]any

func (x *xEnv) mk(kind string, extra m, skus ...m) string {
	x.t.Helper()
	body := m{"kind": kind, "enabled": true, "webhookSecret": xSec, "fulfillMode": "issue_code", "skuMap": skus}
	for k, v := range extra {
		body[k] = v
	}
	c, b := x.call("POST", api5+"/platform/integrations", x.admin, body)
	if c != 201 {
		x.t.Fatalf("创建对接 %s: %d %s", kind, c, b)
	}
	return jsonOf[m](b)["id"].(string)
}

func (x *xEnv) send(method, path, body string, hdr m) (int, string) {
	req, _ := http.NewRequest(method, x.srv.URL+api5+path, strings.NewReader(body))
	for k, v := range hdr {
		req.Header.Set(k, fmt.Sprint(v))
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		x.t.Error(err)
		return 0, ""
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func xSign(kind, sec, body string, at time.Time) m {
	ts := fmt.Sprint(at.Unix())
	switch kind {
	case "stripe":
		return m{"Stripe-Signature": "t=" + ts + ",v1=" + hmacHex(sec, []byte(ts+"."+body)) + ",v0=abc"}
	case "paddle":
		return m{"Paddle-Signature": "ts=" + ts + ";h1=" + hmacHex(sec, []byte(ts+":"+body))}
	case "lemonsqueezy":
		return m{"X-Signature": hmacHex(sec, []byte(body))}
	}
	return m{"X-Lunaris-Signature": "sha256=" + hmacHex(sec, []byte(body))}
}

func (x *xEnv) hook(kind, id, body string) (int, m) {
	x.t.Helper()
	path := "/webhooks/payment/" + kind + "/" + id
	if strings.HasPrefix(kind, "card_") {
		path = "/webhooks/card-platform/" + id
	}
	c, b := x.send("POST", path, body, xSign(kind, xSec, body, time.Now()))
	out := m{}
	_ = json.Unmarshal([]byte(b), &out)
	return c, out
}

func (x *xEnv) ord(ext string) (o struct {
	id, state, review string
	qty, refunded     int64
	paid              *int64
}) {
	_ = x.s.DB.QueryRow(context.Background(), `SELECT id::text, state, review_reason, quantity::bigint, refunded_minor, paid_micro FROM integration_orders WHERE external_order_id=$1`, ext).
		Scan(&o.id, &o.state, &o.review, &o.qty, &o.refunded, &o.paid)
	return
}

func (x *xEnv) want(ext, state, review string, codes int) {
	x.t.Helper()
	o := x.ord(ext)
	if o.state != state || (review == "") != (o.review == "") || !strings.Contains(o.review, review) {
		x.t.Errorf("%s: 状态 %q 原因 %q，应为 %q %q", ext, o.state, o.review, state, review)
	}
	if n := x.codeCount(); n != codes {
		x.t.Errorf("%s: 共签发 %d 张，应为 %d", ext, n, codes)
	}
}

func (x *xEnv) q(sql string, args ...any) (n int64) {
	x.t.Helper()
	if err := x.s.DB.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		x.t.Fatal(err)
	}
	return
}

func (x *xEnv) act(id string, body m) (int, string) {
	c, b := x.call("POST", api5+"/platform/integrations/orders/"+id+"/action", x.admin, body)
	return c, string(b)
}

func skuOf(sku, prod, cur, price string, amount float64) m {
	return m{"sku": sku, "productId": prod, "currency": cur, "price": price, "kind": "credits", "amount": amount}
}

func lsOrder(ev, id, variant string, over m) string {
	a := m{"store_id": 7, "status": "paid", "currency": "USD", "subtotal": 100, "discount_total": 0, "tax": 0, "total": 100, "test_mode": false, "user_email": "buyer@x.com",
		"first_order_item": m{"variant_id": json.Number(variant), "price": 100}}
	for k, v := range over {
		a[k] = v
	}
	b, _ := json.Marshal(m{"meta": m{"event_name": ev, "custom_data": m{"sku": "big"}}, "data": m{"type": "orders", "id": id, "attributes": a}})
	return string(b)
}

func padTxn(id, price string, qty, unit int64, over m) string {
	sub := fmt.Sprint(qty * unit)
	d := m{"id": id, "status": "completed", "currency_code": "USD", "origin": "web", "custom_data": m{"sku": "big", "email": "buyer@x.com"},
		"details": m{"totals": m{"total": sub, "currency_code": "USD"}, "line_items": []any{m{"price_id": price, "quantity": qty, "totals": m{"subtotal": sub, "discount": "0", "tax": "0", "total": sub}}}}}
	for k, v := range over {
		d[k] = v
	}
	b, _ := json.Marshal(m{"event_type": "transaction.completed", "event_id": "evt_1", "data": d})
	return string(b)
}

func stSession(id string, over m) m {
	o := m{"id": id, "object": "checkout.session", "mode": "payment", "payment_status": "paid", "livemode": true, "currency": "usd", "amount_subtotal": 100, "amount_total": 100,
		"payment_intent": "pi_" + id, "customer_details": m{"email": "buyer@x.com"}, "metadata": m{"sku": "big"}, "total_details": m{"amount_discount": 0}}
	for k, v := range over {
		o[k] = v
	}
	return o
}

func stEvent(typ string, obj m) string {
	b, _ := json.Marshal(m{"id": "evt_" + typ, "object": "event", "type": typ, "data": m{"object": obj}})
	return string(b)
}

// 已报告的问题：付 1 却拿到 1000 面额的码。买家能改的 custom_data 写着 big，实际买的是 small。
func TestIntegrationProductFromGateway(t *testing.T) {
	x := xSetup(t)
	small, big := func(p string) m { return skuOf("small", p, "USD", "1.00", 1) }, func(p string) m { return skuOf("big", p, "USD", "1000", 1000) }
	ls := x.mk("lemonsqueezy", m{"merchantId": "7"}, small("111"), big("222"))
	pd := x.mk("paddle", nil, small("pri_small"), big("pri_big"))
	st := x.mk("stripe", m{"secret": "api-key"}, small("price_small"), big("price_big"))
	x.api["/v1/checkout/sessions/cs_1"] = string(xJSON(stSession("cs_1", m{"line_items": m{"data": []any{m{"price": m{"id": "price_small"}, "quantity": 1, "amount_subtotal": 100, "amount_total": 100, "currency": "usd"}}}})))
	for i, v := range [][3]string{{"lemonsqueezy", ls, lsOrder("order_created", "5001", "111", nil)}, {"paddle", pd, padTxn("txn_1", "pri_small", 1, 100, nil)}, {"stripe", st, stEvent("checkout.session.completed", stSession("cs_1", nil))}} {
		for j := 0; j < 2; j++ { // 重放不重复发
			c, r := x.hook(v[0], v[1], v[2])
			if c != 200 || r["fulfilled"] != true || r["codes"] != nil {
				t.Fatalf("%s: %d %v", v[0], c, r)
			}
			if n := x.codeCount(); n != i+1 {
				t.Fatalf("%s 第 %d 次: %d 张", v[0], j+1, n)
			}
		}
	}
	if n := x.q(`SELECT max(amount_micro) FROM redeem_batches`); n != 1_000_000 {
		t.Fatalf("面额应为 1: %d", n)
	}
}

func xJSON(v any) []byte { b, _ := json.Marshal(v); return b }

// 与配置对不上的付款一律转人工，不发放。
func TestIntegrationMismatchHeld(t *testing.T) {
	x := xSetup(t)
	ls := x.mk("lemonsqueezy", m{"merchantId": "7"}, skuOf("small", "111", "USD", "1.00", 1), skuOf("bare", "333", "", "", 5))
	for i, v := range []struct {
		variant string
		over    m
		why     string
	}{
		{"111", m{"subtotal": 1, "total": 1}, "金额不符"},
		{"111", m{"subtotal": 0, "total": 0}, "金额不符"},
		{"111", m{"subtotal": -100, "total": -100}, "金额不符"},
		{"111", m{"currency": "IDR"}, "币种不符"},
		{"111", m{"store_id": 8}, "店铺编号不符"},
		{"111", m{"test_mode": true}, "测试付款"},
		{"111", m{"discount_total": 99, "total": 1}, "折扣"},
		{"999", nil, "没有配置这个商品"},
		{"333", nil, "没有填写价格或币种"},
		{"111", m{"subtotal": 10100, "total": 10100}, "数量 101 超过上限"},
		{"111", m{"status": "fraudulent"}, "订单状态不是 paid"},
	} {
		id := fmt.Sprint(6000 + i)
		if c, r := x.hook("lemonsqueezy", ls, lsOrder("order_created", id, v.variant, v.over)); c != 200 || r["fulfilled"] != false {
			t.Errorf("%s: %d %v", v.why, c, r)
		}
		x.want(id, "pending_review", v.why, 0)
	}
	// 税另加、含税、买多份都不算不符
	for i, over := range []m{{"tax": 20, "total": 120}, {"subtotal": 83, "tax": 17, "total": 100}, {"subtotal": 300, "total": 300}} {
		id := fmt.Sprint(7000 + i)
		x.hook("lemonsqueezy", ls, lsOrder("order_created", id, "111", over))
		x.want(id, "fulfilled", "", []int{1, 2, 5}[i])
	}

	pd := x.mk("paddle", nil, skuOf("a", "pri_a", "USD", "1.00", 1), skuOf("jp", "pri_jp", "JPY", "500", 1))
	for i, v := range []struct{ body, why string }{
		{padTxn("txn_p0", "pri_a", 1, 1, nil), "金额不符"},
		{padTxn("txn_p1", "pri_a", 1, 100, m{"currency_code": "INR"}), "币种不符"},
		{padTxn("txn_p2", "pri_a", 1, 100, m{"subscription_id": "sub_1"}), "自动续费"},
		{padTxn("txn_p3", "pri_a", 1, 100, m{"details": m{"line_items": []any{m{"price_id": "pri_a"}, m{"price_id": "pri_b"}}}}), "2 种商品"},
	} {
		x.hook("paddle", pd, v.body)
		x.want(fmt.Sprintf("txn_p%d", i), "pending_review", v.why, 5)
	}
	x.hook("paddle", pd, padTxn("txn_jp", "pri_jp", 1, 500, m{"currency_code": "JPY"})) // 日元没有小数
	x.want("txn_jp", "fulfilled", "", 6)
	x.hook("paddle", pd, padTxn("txn_q", "pri_a", 100, 100, nil))
	x.want("txn_q", "fulfilled", "", 106)
	x.hook("paddle", pd, padTxn("txn_q2", "pri_a", 101, 100, nil)) // 超过上限不能悄悄少发
	x.want("txn_q2", "pending_review", "超过上限", 106)
}

func TestIntegrationStripe(t *testing.T) {
	x := xSetup(t)
	st := x.mk("stripe", nil, skuOf("s", "plink_1", "USD", "1.00", 1))
	do := func(typ string, obj m) (int, m) { return x.hook("stripe", st, stEvent(typ, obj)) }
	// 没有 API 密钥：付款链接能核对，其它转人工
	do("checkout.session.completed", stSession("cs_1", nil))
	x.want("cs_1", "pending_review", "API 密钥", 0)
	do("checkout.session.completed", stSession("cs_2", m{"payment_link": "plink_1", "payment_status": "unpaid"}))
	if x.ord("cs_2").state != "" {
		t.Fatal("还没付款不应建单")
	}
	do("checkout.session.async_payment_succeeded", stSession("cs_2", m{"payment_link": "plink_1"}))
	x.want("cs_2", "fulfilled", "", 1)
	do("checkout.session.completed", stSession("cs_2", m{"payment_link": "plink_1"})) // 换了事件编号的同一会话
	x.want("cs_2", "fulfilled", "", 1)
	do("checkout.session.completed", stSession("cs_3", m{"payment_link": "plink_1", "payment_status": "no_payment_required", "amount_subtotal": 0, "amount_total": 0}))
	x.want("cs_3", "pending_review", "付款状态", 1)
	do("checkout.session.completed", stSession("cs_4", m{"payment_link": "plink_1", "mode": "subscription"}))
	x.want("cs_4", "pending_review", "自动续费", 1)
	do("checkout.session.completed", stSession("cs_5", m{"payment_link": "plink_1", "livemode": false}))
	x.want("cs_5", "pending_review", "测试付款", 1)
	if c, r := do("payment_intent.succeeded", m{"id": "pi_x"}); c != 200 || r["fulfilled"] != false {
		t.Fatalf("其它事件应忽略: %d %v", c, r)
	}
	if c, r := x.hook("stripe", st, `{"id":"evt_t","object":"v2.core.event","type":"v1.checkout.session.completed"}`); c != 400 || !strings.Contains(fmt.Sprint(r["message"]), "Snapshot") {
		t.Fatalf("精简事件要给出说明: %d %v", c, r)
	}
	// API 暂时不通：要让 Stripe 重发，不能记成已处理
	k := x.mk("stripe", m{"secret": "api-key"}, skuOf("s", "price_1", "USD", "1.00", 1))
	body := stEvent("checkout.session.completed", stSession("cs_9", nil))
	if c, _ := x.hook("stripe", k, body); c != 500 || x.ord("cs_9").state != "" {
		t.Fatalf("API 失败应回 500: %d", c)
	}
	x.api["/v1/checkout/sessions/cs_9"] = string(xJSON(stSession("cs_9", m{"line_items": m{"data": []any{m{"price": m{"id": "price_1"}, "quantity": 2, "amount_subtotal": 200, "amount_total": 200, "currency": "usd"}}}})))
	if c, _ := x.hook("stripe", k, body); c != 200 {
		t.Fatal(c)
	}
	x.want("cs_9", "fulfilled", "", 3)
}

func TestIntegrationSignatures(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	body := `{"a":1}`
	check := func(kind, sec string, plain bool, h m, b string) string {
		r := httptest.NewRequest("POST", "/x", nil)
		for k, v := range h {
			r.Header.Set(k, fmt.Sprint(v))
		}
		return verifyExtSignature(kind, sec, plain, r, []byte(b), now)
	}
	for _, kind := range []string{"stripe", "paddle", "lemonsqueezy", "card_dujiaoka", "card_acg", "card_generic", "custom_webhook"} {
		good := xSign(kind, xSec, body, now)
		if why := check(kind, xSec, false, good, body); why != "" {
			t.Errorf("%s: 正确签名被拒绝: %s", kind, why)
		}
		if check(kind, xSec, false, good, body+" ") == "" || check(kind, "other", false, good, body) == "" || check(kind, "", false, xSign(kind, "", body, now), body) == "" || check(kind, xSec, false, nil, body) == "" {
			t.Errorf("%s: 改动内容、错误密钥、空密钥或没有签名都应拒绝", kind)
		}
		// 不能用别的类型的签名方式
		for _, h := range []m{{"X-Webhook-Secret": xSec}, {"Authorization": "Bearer " + xSec}} {
			if check(kind, xSec, false, h, body) == "" {
				t.Errorf("%s: 默认不接受明文密钥", kind)
			}
			if ok := check(kind, xSec, true, h, body) == ""; ok != !strictKinds[kind] {
				t.Errorf("%s: 开启明文密钥后 = %v", kind, ok)
			}
		}
		if strictKinds[kind] && check(kind, xSec, true, xSign("custom_webhook", xSec, body, now), body) == "" {
			t.Errorf("%s: 接受了 X-Lunaris-Signature", kind)
		}
	}
	for _, kind := range []string{"stripe", "paddle"} {
		for d, ok := range map[time.Duration]bool{-4 * time.Minute: true, 4 * time.Minute: true, -6 * time.Minute: false, 6 * time.Minute: false} {
			if (check(kind, xSec, false, xSign(kind, xSec, body, now.Add(d)), body) == "") != ok {
				t.Errorf("%s 时间差 %v 应为 %v", kind, d, ok)
			}
		}
	}
	// 换密钥期间有多个签名：任意一个对得上即可；v0 不算
	ts := fmt.Sprint(now.Unix())
	g := hmacHex(xSec, []byte(ts+"."+body))
	bad := strings.Repeat("0", 64)
	for h, ok := range map[string]bool{"t=" + ts + ",v1=" + g + ",v1=" + bad: true, "t=" + ts + ",v1=" + bad + ",v1=" + g: true, "t=" + ts + ",v0=" + g: false, "t=" + ts + ",v1=" + bad + ",v0=" + g: false, "t=1,t=" + ts + ",v1=" + g: false} {
		if (check("stripe", xSec, false, m{"Stripe-Signature": h}, body) == "") != ok {
			t.Errorf("%s 应为 %v", h, ok)
		}
	}
	p := hmacHex(xSec, []byte(ts+":"+body))
	if check("paddle", xSec, false, m{"Paddle-Signature": "ts=" + ts + ";h1=" + bad + ";h1=" + p}, body) != "" {
		t.Error("Paddle 第二个 h1 应能通过")
	}
}

func vmq(id, param, typ, price, really string) string {
	sum := md5.Sum([]byte(id + param + typ + price + really + xSec))
	return "?" + url.Values{"payId": {id}, "param": {param}, "type": {typ}, "price": {price}, "reallyPrice": {really}, "sign": {hex.EncodeToString(sum[:])}}.Encode()
}

func TestIntegrationCodepay(t *testing.T) {
	x := xSetup(t)
	id := x.mk("codepay", nil, skuOf("small", "", "", "10.00", 1), skuOf("big", "", "", "1000", 1000))
	p := "/webhooks/payment/codepay/" + id
	for i := 0; i < 2; i++ { // 请求体里的内容没有签名，不能生效；重放不重复发；回复必须正好是 success
		if c, b := x.send("POST", p+vmq("P1", "small", "1", "10.00", "10.03"), `{"param":"big"}`, nil); c != 200 || b != "success" {
			t.Fatalf("%d %q", c, b)
		}
		x.want("P1", "fulfilled", "买家邮箱", 1)
	}
	if n := x.q(`SELECT max(amount_micro) FROM redeem_batches`); n != 1_000_000 {
		t.Fatal(n)
	}
	for i, v := range []struct{ param, price, really, why string }{{"big", "0.01", "0.01", "金额不符"}, {"small", "10.00", "9.80", "相差过大"}, {"Small", "10.00", "10.00", "没有配置这个商品"}} {
		ext := fmt.Sprintf("H%d", i)
		if c, b := x.send("GET", p+vmq(ext, v.param, "2", v.price, v.really), "", nil); c != 200 || b != "success" {
			t.Fatalf("%d %q", c, b)
		}
		x.want(ext, "pending_review", v.why, 1)
	}
	if c, b := x.send("GET", strings.Replace(p+vmq("P2", "small", "1", "10.00", "10.00"), "P2", "P3", 1), "", nil); c != 401 || b == "success" {
		t.Fatalf("改了参数应拒绝: %d", c)
	}
	// 一个签名换一种切法：P4+1small 与 P41+small
	q := vmq("P4", "1small", "1", "10.00", "10.00")
	x.send("GET", p+q, "", nil)
	x.send("GET", p+strings.Replace(strings.Replace(q, "payId=P4", "payId=P41", 1), "param=1small", "param=small", 1), "", nil)
	if x.ord("P41").state != "" || x.codeCount() != 1 {
		t.Fatal("同一个签名只能用一次")
	}
}

// 同一订单 20 个并发通知只发一次；记录写不进去时不发放。
func TestIntegrationConcurrentAndAtomic(t *testing.T) {
	x := xSetup(t)
	id := x.mk("paddle", nil, skuOf("a", "pri_a", "USD", "1.00", 1))
	undo := failTrigger(t, x.env, "integration_events", "INSERT", "NEW.status='fulfilled'")
	body := padTxn("txn_c", "pri_a", 1, 100, nil)
	if c, _ := x.hook("paddle", id, body); c != 500 || x.codeCount() != 0 || x.ord("txn_c").state != "" {
		t.Fatalf("写不进记录时应整体回滚并回 500: %d", c)
	}
	undo()
	id2 := x.mk("paddle", nil, skuOf("a", "pri_a", "USD", "1.00", 1)) // 两个对接指向同一账号
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); x.hook("paddle", []string{id, id2}[i%2], body) }()
	}
	wg.Wait()
	if n := x.codeCount(); n != 1 {
		t.Fatalf("并发通知发了 %d 张", n)
	}
}

func adj(id, txn, action, status, typ, total string) string {
	return string(xJSON(m{"event_type": "adjustment.updated", "data": m{"id": id, "transaction_id": txn, "action": action, "status": status, "type": typ, "currency_code": "USD", "totals": m{"total": total}}}))
}

func TestIntegrationRefunds(t *testing.T) {
	x := xSetup(t)
	id := x.mk("paddle", nil, skuOf("a", "pri_a", "USD", "1.00", 1))
	free := func(txn string) int64 {
		return x.q(`SELECT count(*) FROM redeem_codes c JOIN integration_orders o ON o.batch_id=c.batch_id WHERE o.external_order_id=$1 AND NOT c.disabled`, txn)
	}
	x.hook("paddle", id, padTxn("txn_1", "pri_a", 4, 100, nil))
	x.hook("paddle", id, adj("adj_0", "txn_1", "refund", "pending_approval", "partial", "100"))
	if free("txn_1") != 4 {
		t.Fatal("还没批准的退款不能作废兑换码")
	}
	for i := 0; i < 2; i++ {
		x.hook("paddle", id, adj("adj_1", "txn_1", "refund", "approved", "partial", "100"))
	}
	if free("txn_1") != 3 {
		t.Fatalf("退 1/4 应作废 1 张: 剩 %d", free("txn_1"))
	}
	x.want("txn_1", "fulfilled", "", 4)
	// 用掉一张，再全退：另两张作废，用掉的提醒
	tok, uid := x.user(t, "used@x.com")
	var enc []byte
	_ = x.s.DB.QueryRow(context.Background(), `SELECT codes_enc FROM integration_orders WHERE external_order_id='txn_1'`).Scan(&enc)
	plain, _ := x.s.Vault.Open(enc)
	for _, code := range strings.Split(plain, "\n") {
		if c, _ := x.call("POST", api5+"/redeem", tok, m{"code": code}); c == 200 {
			break
		}
	}
	if x.balanceOf(uid) != 1_000_000 {
		t.Fatal("兑换失败")
	}
	x.hook("paddle", id, adj("adj_2", "txn_1", "chargeback", "approved", "partial", "300"))
	x.want("txn_1", "refunded", "1 张兑换码已经被兑换", 4)
	if free("txn_1") != 1 || !strings.Contains(x.ord("txn_1").review, "拒付") {
		t.Fatalf("剩 %d，%s", free("txn_1"), x.ord("txn_1").review)
	}
	if n := x.q(`SELECT b.paid_micro FROM redeem_batches b JOIN integration_orders o ON o.batch_id=b.id WHERE o.external_order_id='txn_1'`); n != 0 {
		t.Fatalf("全退后实收应为 0: %d", n)
	}
	// 退款先到
	x.hook("paddle", id, adj("adj_3", "txn_2", "refund", "approved", "full", "100"))
	x.hook("paddle", id, padTxn("txn_2", "pri_a", 1, 100, nil))
	x.want("txn_2", "pending_review", "已经收到退款", 4)
	if c, b := x.act(x.ord("txn_2").id, m{"action": "approve"}); c != 409 {
		t.Fatalf("已全退不能发放: %d %s", c, b)
	}

	// 直充：按比例收回，余额不会变负
	_, u2 := x.user(t, "direct@x.com")
	st := x.mk("stripe", m{"fulfillMode": "credit_user"}, skuOf("s", "plink_1", "USD", "10", 9))
	x.hook("stripe", st, stEvent("checkout.session.completed", stSession("cs_d", m{"payment_link": "plink_1", "amount_subtotal": 1000, "amount_total": 1000, "customer_details": m{"email": "Direct@x.com"}})))
	if x.balanceOf(u2) != 9_000_000 {
		t.Fatalf("直充 %d", x.balanceOf(u2))
	}
	ch := func(n int, full bool) {
		x.hook("stripe", st, stEvent("charge.refunded", m{"id": "ch_1", "livemode": true, "payment_intent": "pi_cs_d", "amount_refunded": n, "refunded": full, "currency": "usd"}))
	}
	ch(333, false)
	if x.balanceOf(u2) != 9_000_000-2_997_000 {
		t.Fatalf("部分收回 %d", x.balanceOf(u2))
	}
	ch(100, false) // 倒序到达的旧通知
	if x.balanceOf(u2) != 9_000_000-2_997_000 {
		t.Fatal("旧通知不应再收")
	}
	_, _ = x.s.DB.Exec(context.Background(), `UPDATE credit_accounts SET balance_micro=1000000 WHERE user_id=$1::uuid`, u2)
	ch(1000, true)
	if x.balanceOf(u2) != 0 {
		t.Fatalf("全退后 %d", x.balanceOf(u2))
	}
	x.want("cs_d", "refunded", "用掉其中 5.00", x.codeCount())

	// Lemon Squeezy 的累计退款
	ls := x.mk("lemonsqueezy", m{"merchantId": "7"}, skuOf("small", "111", "USD", "1.00", 1))
	x.hook("lemonsqueezy", ls, lsOrder("order_created", "9001", "111", m{"subtotal": 200, "total": 200}))
	x.hook("lemonsqueezy", ls, lsOrder("order_refunded", "9001", "111", m{"subtotal": 200, "total": 200, "refunded_amount": 100, "status": "partial_refund"}))
	if free("9001") != 1 || x.ord("9001").state != "fulfilled" {
		t.Fatal("退一半应作废 1 张")
	}
	x.hook("lemonsqueezy", ls, lsOrder("order_refunded", "9001", "111", m{"subtotal": 200, "total": 200, "refunded_amount": 200, "status": "refunded"}))
	if free("9001") != 0 || x.ord("9001").state != "refunded" {
		t.Fatal("全退应全部作废")
	}
}

// 套餐直充：全退只撤销这一单的天数。
func TestIntegrationPlanRefund(t *testing.T) {
	x := xSetup(t)
	a5Plans(t, x.tEnv)
	_, uid := x.user(t, "plan@x.com")
	id := x.mk("stripe", m{"fulfillMode": "credit_user"}, m{"sku": "p", "productId": "plink_p", "currency": "USD", "price": "5", "kind": "plan", "planId": "pay-plus", "planDays": 30},
		m{"sku": "gone", "productId": "plink_g", "currency": "USD", "price": "5", "kind": "plan", "planId": "nope", "planDays": 30})
	buy := func(cs, link string) {
		x.hook("stripe", id, stEvent("checkout.session.completed", stSession(cs, m{"payment_link": link, "amount_subtotal": 500, "amount_total": 500, "customer_details": m{"email": "plan@x.com"}})))
	}
	days := func() int64 {
		return x.q(`SELECT COALESCE(round(sum(EXTRACT(epoch FROM ends_at-GREATEST(starts_at,now())))/86400),0)::bigint FROM subscriptions WHERE user_id=$1::uuid AND ends_at>now()`, uid)
	}
	buy("cs_a", "plink_p")
	buy("cs_b", "plink_p")
	if days() != 60 {
		t.Fatal(days())
	}
	x.hook("stripe", id, stEvent("charge.dispute.created", m{"id": "dp_1", "payment_intent": "pi_cs_a", "amount": 500, "status": "needs_response", "livemode": true}))
	if days() != 30 || x.ord("cs_a").state != "refunded" || !strings.Contains(x.ord("cs_a").review, "拒付") {
		t.Fatalf("剩 %d 天 %+v", days(), x.ord("cs_a"))
	}
	x.hook("stripe", id, stEvent("charge.dispute.closed", m{"id": "dp_1", "payment_intent": "pi_cs_a", "amount": 500, "status": "won", "livemode": true}))
	if !strings.Contains(x.ord("cs_a").review, "补发") {
		t.Fatal("争议赢了要提醒")
	}
	buy("cs_g", "plink_g")
	x.want("cs_g", "pending_review", "套餐不存在", x.codeCount())
}

// 发卡平台与自定义回调：由管理员自己的服务器签名。
func TestIntegrationOperatorHook(t *testing.T) {
	x := xSetup(t)
	id := x.mk("card_generic", nil, m{"sku": "a", "kind": "credits", "amount": 1}, m{"sku": "b", "kind": "credits", "amount": 1, "price": "10.00", "currency": "CNY"}, m{"sku": "r", "kind": "reset"})
	hook := func(b string) (int, m) { return x.hook("card_generic", id, b) }
	c, r := hook(`{"externalOrderId":"A1","sku":"a","quantity":30}`)
	if l, _ := r["codes"].([]any); c != 200 || len(l) != 30 || !strings.Contains(fmt.Sprint(r["cardText"]), "\n") {
		t.Fatalf("30 张: %d %v", c, r)
	}
	if c, r2 := hook(`{"externalOrderId":"A1","sku":"a","quantity":30}`); c != 200 || fmt.Sprint(r2["codes"]) != fmt.Sprint(r["codes"]) || x.codeCount() != 30 {
		t.Fatal("重发应返回同样的码")
	}
	for _, b := range []string{`{"sku":"a"}`, `{"externalOrderId":"A2","sku":"a","quantity":101}`, `{"externalOrderId":"A2","sku":"a","quantity":1.5}`, `{"externalOrderId":"A2","sku":"a","quantity":-1}`, `[]`, `x`} {
		if c, _ := hook(b); c != 400 || x.codeCount() != 30 {
			t.Errorf("%s 应 400: %d", b, c)
		}
	}
	if _, r := hook(`{"externalOrderId":"A3","sku":"b","paidAmount":9.99}`); r["pendingReview"] != true {
		t.Errorf("少付应待处理: %v", r)
	}
	if _, r := hook(`{"externalOrderId":"A4","sku":"b","paidAmount":10}`); r["fulfilled"] != true {
		t.Errorf("%v", r)
	}
	// 三张重置卡直充只算一次会让买家吃亏：改发三张码
	_, _ = x.user(t, "reset@x.com")
	if _, r := hook(`{"externalOrderId":"A5","sku":"r","quantity":3,"email":"reset@x.com","action":"credit_user"}`); len(r["codes"].([]any)) != 3 {
		t.Errorf("%v", r)
	}
	if _, r := hook(`{"event":"refund","externalOrderId":"A1"}`); r["fulfilled"] != false || x.ord("A1").state != "refunded" {
		t.Errorf("%v", r)
	}
	if n := x.q(`SELECT count(*) FROM redeem_codes c JOIN integration_orders o ON o.batch_id=c.batch_id WHERE o.external_order_id='A1' AND NOT c.disabled`); n != 0 {
		t.Errorf("退款后还有 %d 张可用", n)
	}
	// 日志里没有兑换码
	if n := x.q(`SELECT count(*) FROM integration_events WHERE (payload::text||response::text||result) LIKE '%EXT-%'`); n != 0 {
		t.Error("日志里有兑换码")
	}
	// 升级前开着明文密钥的对接继续可用
	_, _ = x.s.DB.Exec(context.Background(), `UPDATE payment_integrations SET config='{"allowPlainSecret":true}' WHERE id=$1::uuid`, id)
	if c, _ := x.send("POST", "/webhooks/card-platform/"+id, `{"externalOrderId":"A6","sku":"a"}`, m{"X-Webhook-Secret": xSec}); c != 200 {
		t.Error(c)
	}
}

func TestIntegrationAdminAndPull(t *testing.T) {
	x := xSetup(t)
	id := x.mk("lemonsqueezy", m{"merchantId": "7", "secret": "api-key"}, skuOf("small", "111", "USD", "1.00", 1))
	x.hook("lemonsqueezy", id, lsOrder("order_created", "1", "111", m{"currency": "EUR"}))
	x.hook("lemonsqueezy", id, lsOrder("order_created", "2", "999", nil))
	tok, _ := x.user(t, "nobody@x.com")
	if c, _ := x.call("GET", api5+"/platform/integrations/orders", tok, nil); c != 403 {
		t.Fatalf("普通用户: %d", c)
	}
	c, b := x.call("GET", api5+"/platform/integrations/orders?review=true", x.admin, nil)
	if r := jsonOf[m](b); c != 200 || r["total"] != 2.0 || strings.Contains(string(b), "EXT-") {
		t.Fatalf("%d %s", c, b)
	}
	o1, o2 := x.ord("1").id, x.ord("2").id
	if c, _ := x.act(o2, m{"action": "approve"}); c != 400 {
		t.Fatalf("没选商品: %d", c)
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ { // 管理员连点 + 网关重发
		wg.Add(2)
		go func() { defer wg.Done(); x.act(o1, m{"action": "approve"}) }()
		go func() {
			defer wg.Done()
			x.hook("lemonsqueezy", id, lsOrder("order_created", "1", "111", m{"currency": "EUR"}))
		}()
	}
	wg.Wait()
	if x.codeCount() != 1 || x.ord("1").state != "fulfilled" {
		t.Fatalf("批准应只发一次: %d %+v", x.codeCount(), x.ord("1"))
	}
	if c, _ := x.act(o2, m{"action": "dismiss"}); c != 400 {
		t.Fatal("关闭要填说明")
	}
	if c, _ := x.act(o2, m{"action": "dismiss", "note": "已退款"}); c != 200 || x.ord("2").state != "dismissed" {
		t.Fatal(c)
	}
	if c, b := x.call("POST", api5+"/platform/integrations/orders/"+o1+"/codes", x.admin, nil); c != 200 || len(jsonOf[m](b)["codes"].([]any)) != 1 {
		t.Fatalf("%d %s", c, b)
	}
	if c, _ := x.act(o1, m{"action": "revoke", "note": "误发"}); c != 200 || x.q(`SELECT count(*) FROM redeem_codes WHERE NOT disabled`) != 0 {
		t.Fatal("收回应作废兑换码")
	}

	// 补查：漏掉的通知补发一次；建立对接之前的、没配置的商品、测试订单不处理；退款也能补到
	at := func(d time.Duration) string { return time.Now().Add(d).UTC().Format(time.RFC3339) }
	raw := func(id, variant string, over m) any {
		return jsonOf[m]([]byte(lsOrder("order_created", id, variant, over)))["data"]
	}
	x.api["/v1/orders"] = string(xJSON(m{"data": []any{raw("10", "111", m{"created_at": at(time.Second)}), raw("11", "111", m{"created_at": at(-24 * time.Hour)}),
		raw("12", "999", m{"created_at": at(time.Second)}), raw("13", "111", m{"created_at": at(time.Second), "test_mode": true})}}))
	pull := func() {
		_, _ = x.s.DB.Exec(context.Background(), `UPDATE payment_integrations SET last_pull_at=NULL`)
		x.s.sweepIntegrations(context.Background())
	}
	pull()
	pull()
	x.want("10", "fulfilled", x.ord("10").review, 2)
	if x.ord("11").state+x.ord("12").state+x.ord("13").state != "" {
		t.Fatal("不该处理的订单被补查了")
	}
	x.api["/v1/orders"] = string(xJSON(m{"data": []any{raw("10", "111", m{"created_at": at(time.Second), "refunded_amount": 100, "status": "refunded"})}}))
	pull()
	if x.ord("10").state != "refunded" {
		t.Fatalf("%+v", x.ord("10"))
	}

	// 检查配置：只读，指出问题
	c, b = x.call("POST", api5+"/platform/integrations/"+id+"/test", x.admin, nil)
	if c != 200 || !strings.Contains(string(b), "API 密钥可用") || strings.Contains(string(b), xSec) || strings.Contains(string(b), "api-key") {
		t.Fatalf("%d %s", c, b)
	}
	bad := x.mk("stripe", m{"secret": "wrong"}, skuOf("a", "", "", "", 1))
	_, b = x.call("POST", api5+"/platform/integrations/"+bad+"/test", x.admin, nil)
	if r := jsonOf[m](b); r["ok"] != false || !strings.Contains(string(b), "API 密钥检查失败") || !strings.Contains(string(b), "商品编号") {
		t.Fatalf("%s", b)
	}
	if c, _ := x.call("DELETE", api5+"/platform/integrations/"+id, x.admin, nil); c != 409 {
		t.Fatal("有订单的对接不能删除")
	}
	if c, _ := x.call("DELETE", api5+"/platform/integrations/"+bad, x.admin, nil); c != 200 {
		t.Fatal(c)
	}
	// 保存时的检查
	for _, v := range []m{{"kind": "epay"}, {"kind": "paddle", "skuMap": []m{skuOf("a", "pri_a", "USD", "1.234", 1)}}, {"kind": "paddle", "skuMap": []m{skuOf("a", "pri_a", "KWD", "1", 1)}},
		{"kind": "paddle", "skuMap": []m{skuOf("a", "pri_a", "USD", "1", 1), skuOf("b", "pri_a", "USD", "2", 1)}}, {"kind": "lemonsqueezy", "merchantId": "abc"}, {"kind": "card_acg", "endpointUrl": "javascript:alert(1)"}} {
		if c, b := x.call("POST", api5+"/platform/integrations", x.admin, v); c != 400 {
			t.Errorf("%v 应 400: %d %s", v, c, b)
		}
	}
}

// 补查要翻完 3 天内的所有订单：漏掉的那笔在最后一页也要补上；翻完、遇到更早的订单、翻到上限时停止。
func TestIntegrationPullPages(t *testing.T) {
	x := xSetup(t)
	now := time.Now()
	obj := func(s string) any { return jsonOf[m]([]byte(s))["data"] }
	kinds := []struct {
		kind, sku string
		per       int
		row       func(i int, at time.Time) any
	}{
		{"stripe", "price_a", 100, func(i int, at time.Time) any {
			return stSession(fmt.Sprintf("cs_%d", i), m{"created": at.Unix(), "line_items": m{"data": []any{m{"price": m{"id": map[bool]string{true: "price_a", false: "price_other"}[i%240 == 239]}, "quantity": 1, "amount_subtotal": 100, "amount_total": 100, "currency": "usd"}}}})
		}},
		{"lemonsqueezy", "111", 100, func(i int, at time.Time) any {
			return obj(lsOrder("order_created", fmt.Sprint(i), map[bool]string{true: "111", false: "999"}[i%240 == 239], m{"created_at": at.UTC().Format(time.RFC3339)}))
		}},
		{"paddle", "pri_a", 30, func(i int, at time.Time) any {
			return obj(padTxn(fmt.Sprintf("txn_%d", i), map[bool]string{true: "pri_a", false: "pri_other"}[i%240 == 239], 1, 100, m{"created_at": at.UTC().Format(time.RFC3339), "customer": m{"email": "b@x.com"}}))
		}},
	}
	for _, k := range kinds {
		t.Run(k.kind, func(t *testing.T) {
			id := x.mk(k.kind, m{"merchantId": "7", "secret": "api-key"}, skuOf("a", k.sku, "USD", "1.00", 1))
			_, _ = x.s.DB.Exec(context.Background(), `UPDATE payment_integrations SET pull_from=now()-interval '10 days' WHERE id=$1::uuid`, id)
			// 共 480 笔：第 239 笔在 3 天内，第 479 笔是 5 天前的
			total, calls, seen := 480, 0, map[string]bool{}
			x.page = func(q url.Values) string {
				calls++
				if k.kind == "stripe" && q.Get("expand[]") != "data.line_items" {
					t.Errorf("列表要带上商品明细: %v", q)
				}
				start := 0
				for _, p := range []string{"starting_after", "after"} {
					if v := q.Get(p); v != "" {
						_, _ = fmt.Sscanf(v[strings.LastIndex(v, "_")+1:], "%d", &start)
						start++
					}
				}
				if n := atoiOr(q.Get("page[number]"), 1); n > 1 {
					start = (n - 1) * k.per
				}
				if c := fmt.Sprint(start); seen[c] {
					t.Errorf("重复读同一页 %s", c)
				} else {
					seen[c] = true
				}
				data := []any{}
				for i := start; i < min(start+k.per, total); i++ {
					at := now.Add(-time.Duration(i) * time.Minute)
					if i >= 240 {
						at = now.Add(-5 * 24 * time.Hour)
						if k.kind != "lemonsqueezy" { // 另外两家按时间筛选
							break
						}
					}
					data = append(data, k.row(i, at))
				}
				end := total
				if k.kind != "lemonsqueezy" {
					end = 240
				}
				more := start+k.per < end
				return string(xJSON(m{"data": data, "has_more": more, "meta": m{"pagination": m{"has_more": more, "next": "https://evil.example/x"}, "page": m{"lastPage": (total + k.per - 1) / k.per}}}))
			}
			x.s.sweepIntegrations(context.Background())
			x.page = nil
			ext := map[string]string{"stripe": "cs_239", "lemonsqueezy": "239", "paddle": "txn_239"}[k.kind]
			if o := x.ord(ext); o.state != "fulfilled" {
				t.Fatalf("最后一页漏掉的订单没有补上: %+v", o)
			}
			if want := (240 + k.per - 1) / k.per; calls != want {
				t.Fatalf("读了 %d 页，应为 %d", calls, want)
			}
			// 同一账号里没有配置过的商品不能进待处理列表
			if n := x.q(`SELECT count(*) FROM integration_orders WHERE integration_id=$1::uuid`, id); n != 1 {
				t.Fatalf("应只补一笔: %d", n)
			}
			// 一直有下一页时在上限处停下
			n := 0
			x.page = func(q url.Values) string {
				n++
				return string(xJSON(m{"data": []any{k.row(1000+n, now)}, "has_more": true, "meta": m{"pagination": m{"has_more": true}, "page": m{"lastPage": 99999}}}))
			}
			row, err := scanIntegration(x.s.DB.QueryRow(context.Background(), `SELECT `+integrationCols+` FROM payment_integrations WHERE id=$1::uuid`, id).Scan)
			if err != nil {
				t.Fatal(err)
			}
			capped, err := x.s.extRecent(context.Background(), row, "api-key", now.Add(-time.Hour), 100, 5, func([]*extEvent) error { return nil })
			if !capped || err != nil || n != 5 {
				t.Fatalf("上限: %v %v %d", capped, err, n)
			}
			x.page = nil
			_, _ = x.s.DB.Exec(context.Background(), `UPDATE payment_integrations SET enabled=false WHERE id=$1::uuid`, id)
		})
	}
}

// Paddle 通知里没有邮箱：用 API 密钥查；暂时查不到就不处理、等网关重发，密钥无效则照常发放并提醒转交。
func TestIntegrationPaddleEmail(t *testing.T) {
	x := xSetup(t)
	id := x.mk("paddle", m{"secret": "api-key"}, skuOf("a", "pri_a", "USD", "1.00", 1))
	none := m{"custom_data": nil}
	if c, _ := x.hook("paddle", id, padTxn("txn_1", "pri_a", 1, 100, none)); c < 500 || x.ord("txn_1").state != "" {
		t.Fatalf("查不到时应等重发: %d", c)
	}
	x.api["/transactions/txn_1"] = `{"data":{"id":"txn_1","customer":{"email":"Real@x.com"}}}`
	x.hook("paddle", id, padTxn("txn_1", "pri_a", 1, 100, none))
	x.want("txn_1", "fulfilled", "", 1)
	if n := x.q(`SELECT count(*) FROM integration_orders WHERE email='real@x.com'`); n != 1 {
		t.Fatal("没有记下买家邮箱")
	}
	bad := x.mk("paddle", m{"secret": "wrong"}, skuOf("b", "pri_b", "USD", "1.00", 1))
	x.hook("paddle", bad, padTxn("txn_2", "pri_b", 1, 100, none))
	x.want("txn_2", "fulfilled", "网关没有给出买家邮箱", 2)
}

// 兑换码发到买家邮箱；邮件没配置时提醒管理员转交。
func TestIntegrationCodeMail(t *testing.T) {
	x := xSetupNoMail(t)
	id := x.mk("paddle", nil, skuOf("a", "pri_a", "USD", "1.00", 1))
	wait := func(ext string, ok func() bool) {
		for i := 0; i < 50 && !ok(); i++ {
			time.Sleep(50 * time.Millisecond)
		}
		if !ok() {
			t.Fatalf("%s: %+v", ext, x.ord(ext))
		}
	}
	x.hook("paddle", id, padTxn("txn_1", "pri_a", 1, 100, nil))
	wait("txn_1", func() bool { return strings.Contains(x.ord("txn_1").review, "没有发给买家") })
	smtp := newFakeSMTP(t)
	xMailOn(t, x, smtp)
	if c, b := x.act(x.ord("txn_1").id, m{"action": "resend"}); c != 200 || x.ord("txn_1").review != "" {
		t.Fatalf("%d %s", c, b)
	}
	x.hook("paddle", id, padTxn("txn_2", "pri_a", 1, 100, nil))
	if mail := smtp.wait(t, 2); mail.To != "buyer@x.com" {
		t.Fatalf("%+v", mail)
	}
	wait("txn_2", func() bool { return x.q(`SELECT count(*) FROM integration_orders WHERE mailed_at IS NOT NULL`) == 2 })
}
func xMailOn(t *testing.T, x *xEnv, f *fakeSMTP) {
	t.Helper()
	host, port, _ := net.SplitHostPort(f.addr)
	if c, b := x.call("PUT", api5+"/platform/auth-settings/email", x.admin, m{"enabled": true, "host": host, "port": atoiT(port), "encryption": "none", "username": "mailer",
		"password": smtpSecret, "fromName": "Lunaris", "fromAddress": "noreply@example.com"}); c != 200 {
		t.Fatalf("保存邮件设置: %d %s", c, b)
	}
}
