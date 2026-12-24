package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lunaris-ai/lunaris/server/internal/payment"
)

// 在线支付（易支付）的接口测试：只用假易支付网关（httptest），不联网，商户号 / 密钥都是测试构造的假值。
const fakePID, fakeKey = "1001", "TESTKEY-not-a-real-merchant-key-123456"

type fakeEpay struct {
	mu       sync.Mutex
	paid     map[string]string // out_trade_no → 网关上的已付金额（元）
	created  map[string]url.Values
	refunds  []url.Values
	onRefund func()           // 非 nil 时在返回退款结果前调用
	refund   http.HandlerFunc // 非 nil 时由它回答退款请求
	srv      *httptest.Server
}

func newFakeEpay(t *testing.T) *fakeEpay {
	f := &fakeEpay{paid: map[string]string{}, created: map[string]url.Values{}}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		f.mu.Lock()
		defer f.mu.Unlock()
		switch r.URL.Path {
		case "/mapi.php":
			p := map[string]string{}
			for k := range r.PostForm {
				p[k] = r.PostForm.Get(k)
			}
			if !payment.VerifySign(p, fakeKey) || p["pid"] != fakePID {
				_, _ = w.Write([]byte(`{"code":-1,"msg":"签名错误"}`))
				return
			}
			out := p["out_trade_no"]
			f.created[out] = r.PostForm
			_ = json.NewEncoder(w).Encode(map[string]any{"code": 1, "msg": "ok", "trade_no": "T" + out, "qrcode": "weixin://wxpay/bizpayurl?pr=" + out})
		case "/api.php":
			if r.Form.Get("key") != fakeKey || r.Form.Get("pid") != fakePID {
				_, _ = w.Write([]byte(`{"code":-3,"msg":"KEY校验失败"}`))
				return
			}
			out := r.Form.Get("out_trade_no")
			switch r.Form.Get("act") {
			case "order":
				c, ok := f.created[out]
				if !ok {
					_, _ = w.Write([]byte(`{"code":-1,"msg":"订单不存在"}`))
					return
				}
				money, st := c.Get("money"), 0
				if m, ok := f.paid[out]; ok {
					money, st = m, 1
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 1, "trade_no": "T" + out, "out_trade_no": out, "api_trade_no": "API" + out, "type": c.Get("type"), "money": money, "status": st})
			case "refund":
				f.refunds = append(f.refunds, r.PostForm)
				if f.onRefund != nil {
					f.onRefund()
				}
				if f.refund != nil {
					f.refund(w, r)
					return
				}
				_, _ = w.Write([]byte(`{"code":1,"msg":"退款成功"}`))
			case "query":
				_, _ = w.Write([]byte(`{"code":1,"pid":1001,"active":1,"money":"0.00","orders":0}`))
			}
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeEpay) markPaid(out, money string) {
	f.mu.Lock()
	f.paid[out] = money
	f.mu.Unlock()
}

// notify 模拟网关回调（POST 表单）；mutate 可在签名前改参数，resign=false 时签名后再改（制造验签失败）。
func (e *env) payNotifyCall(t *testing.T, params map[string]string, key string) string {
	t.Helper()
	p := map[string]string{}
	for k, v := range params {
		p[k] = v
	}
	p["sign"], p["sign_type"] = payment.Sign(p, key), "MD5"
	form := url.Values{}
	for k, v := range p {
		form.Set(k, v)
	}
	_, b := e.raw("POST", api5+"/payments/notify/epay", "", strings.NewReader(form.Encode()), "application/x-www-form-urlencoded")
	return string(b)
}

func notifyParams(out, money string) map[string]string {
	return map[string]string{"pid": fakePID, "trade_no": "T" + out, "out_trade_no": out, "type": "wxpay", "name": "x", "money": money, "trade_status": "TRADE_SUCCESS"}
}

func paySetup(t *testing.T) (*tEnv, *fakeEpay, string) {
	e := tSetup(t)
	_, _ = e.s.DB.Exec(context.Background(), `TRUNCATE payment_channels, payment_events, payment_orders, price_items CASCADE`)
	f := newFakeEpay(t)
	c, b := e.call("POST", api5+"/platform/payments/channels", e.admin, map[string]any{"name": "测试易支付", "gatewayUrl": f.srv.URL + "/submit.php", "pid": fakePID,
		"key": fakeKey, "methods": []string{"alipay", "wxpay"}, "enabled": true})
	if c != 201 {
		t.Fatalf("建渠道: %d %s", c, b)
	}
	ch := jsonOf[map[string]any](b)
	if strings.Contains(string(b), fakeKey) || ch["keySet"] != true || ch["gatewayUrl"] != f.srv.URL {
		t.Fatalf("渠道响应不应含密钥，且网关地址应规范化: %s", b)
	}
	return e, f, ch["id"].(string)
}

func (e *tEnv) item(t *testing.T, body map[string]any) string {
	t.Helper()
	c, b := e.call("POST", api5+"/platform/payments/items", e.admin, body)
	if c != 201 {
		t.Fatalf("建商品 %v: %d %s", body, c, b)
	}
	return jsonOf[map[string]any](b)["id"].(string)
}

func (e *tEnv) order(tok, item, method string) (int, map[string]any) {
	c, b := e.call("POST", api5+"/payments/orders", tok, map[string]any{"itemId": item, "method": method, "returnTo": "/app/settings/billing"})
	return c, jsonOf[map[string]any](b)
}

func (e *tEnv) balanceOf(uid string) int64 {
	var b int64
	_ = e.s.DB.QueryRow(context.Background(), `SELECT COALESCE((SELECT balance_micro FROM credit_accounts WHERE user_id=$1),0)`, uid).Scan(&b)
	return b
}

func (e *tEnv) orderStatus(id string) (st string, late bool, fulfilled bool) {
	_ = e.s.DB.QueryRow(context.Background(), `SELECT status, late, fulfilled_at IS NOT NULL FROM payment_orders WHERE id=$1::uuid`, id).Scan(&st, &late, &fulfilled)
	return
}

func TestPaymentsEndToEnd(t *testing.T) {
	e, f, chID := paySetup(t)
	ctx := context.Background()
	e.plan(t, map[string]any{"name": "F", "isDefault": true, "tier": 0, "slug": "pay-free"})
	e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "pay-plus", "limit5hAmount": 5})
	user, uid := e.user(t, "buyer@x.com")
	other, _ := e.user(t, "other@x.com")

	// 权限：普通用户不能访问管理接口
	for _, p := range []string{"/platform/payments/channels", "/platform/payments/items", "/platform/payments/orders", "/platform/payments/settings"} {
		if c, _ := e.call("GET", api5+p, user, nil); c != 403 {
			t.Fatalf("%s 普通用户应 403，得到 %d", p, c)
		}
	}
	// 测试连通
	tc := jsonOf[map[string]any](mustBody(e.call("POST", api5+"/platform/payments/channels/"+chID+"/test", e.admin, nil)))
	if tc["ok"] != true || strings.Contains(fmt.Sprint(tc), fakeKey) {
		t.Fatalf("测试连通: %v", tc)
	}
	// 渠道校验：启用时缺密钥、非法方式
	if c, _ := e.call("POST", api5+"/platform/payments/channels", e.admin, map[string]any{"name": "x", "gatewayUrl": f.srv.URL, "pid": "1", "enabled": true}); c != 400 {
		t.Fatalf("缺密钥启用应 400: %d", c)
	}
	if c, _ := e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"methods": []string{"paypal"}}); c != 400 {
		t.Fatalf("非法支付方式应 400: %d", c)
	}

	// 价目表初始为空：商店不可用
	st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/store", user, nil)))
	if st["available"] != false || len(st["methods"].([]any)) != 2 || !strings.Contains(st["notice"].(string), "7 天") {
		t.Fatalf("空价目表的商店: %v", st)
	}
	// 示例价目：禁用、不能直接启用、改价后可启用
	c, b := e.call("POST", api5+"/platform/payments/items/samples", e.admin, nil)
	if c != 201 {
		t.Fatalf("示例价目: %d %s", c, b)
	}
	samples := jsonOf[map[string]any](b)["data"].([]any)
	s0 := samples[0].(map[string]any)
	if s0["enabled"] != false || s0["isSample"] != true {
		t.Fatalf("示例应禁用: %v", s0)
	}
	if c, _ := e.call("PATCH", api5+"/platform/payments/items/"+s0["id"].(string), e.admin, map[string]any{"enabled": true}); c != 400 {
		t.Fatalf("示例未改价不能启用: %d", c)
	}
	if c, _ := e.call("POST", api5+"/platform/payments/items/samples", e.admin, nil); c != 409 {
		t.Fatalf("重复创建示例应 409: %d", c)
	}
	for _, it := range samples {
		e.call("DELETE", api5+"/platform/payments/items/"+it.(map[string]any)["id"].(string), e.admin, nil)
	}
	// 商品校验
	for _, bad := range []map[string]any{{"kind": "x", "name": "a", "price": "1"}, {"kind": "credits_pack", "name": "a", "price": "1"},
		{"kind": "credits_pack", "name": "a", "faceAmount": 1, "price": "1.001"}, {"kind": "plan_subscription", "name": "a", "planId": "pay-plus", "price": "1"}} {
		if c, _ := e.call("POST", api5+"/platform/payments/items", e.admin, bad); c != 400 {
			t.Errorf("%v 应 400，得到 %d", bad, c)
		}
	}
	credits := e.item(t, map[string]any{"kind": "credits_pack", "name": "积分包", "faceAmount": 10, "bonusAmount": 2, "price": "5.00", "sort": 1})
	plan := e.item(t, map[string]any{"kind": "plan_subscription", "name": "Plus 月卡", "planId": "pay-plus", "planDays": 30, "price": "20"})
	reset := e.item(t, map[string]any{"kind": "reset_card", "name": "重置卡", "price": "1", "resetMaxPer7d": 1})
	limited := e.item(t, map[string]any{"kind": "credits_pack", "name": "限购包", "faceAmount": 1, "price": "0.5", "perUserLimit": 1})
	st = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/store", user, nil)))
	if st["available"] != true || len(st["items"].([]any)) != 4 {
		t.Fatalf("商店: %v", st)
	}

	// ① 积分包：下单（金额取自价目表）→ 回调各种异常 → 正常回调发放 → 重复回调幂等
	c, o := e.order(user, credits, "wxpay")
	if c != 201 || o["amountCents"] != 500.0 || o["status"] != "pending" || !strings.HasPrefix(fmt.Sprint(o["qrcode"]), "weixin://") {
		t.Fatalf("下单: %d %v", c, o)
	}
	oid, out := o["id"].(string), o["outTradeNo"].(string)
	gw := f.created[out]
	if gw.Get("money") != "5.00" || gw.Get("type") != "wxpay" || gw.Get("name") != "积分包" || !strings.HasSuffix(gw.Get("notify_url"), "/api/v1/payments/notify/epay") || gw.Get("key") != "" {
		t.Fatalf("网关下单参数: %v", gw)
	}
	if c, _ := e.call("GET", api5+"/payments/orders/"+oid, other, nil); c != 404 {
		t.Fatalf("别人的订单应 404: %d", c)
	}
	if c, _ := e.call("POST", api5+"/payments/orders", user, map[string]any{"itemId": credits, "method": "paypal"}); c != 400 {
		t.Fatalf("非法支付方式: %d", c)
	}
	if r := e.payNotifyCall(t, notifyParams(out, "5.00"), "wrong-key"); r != "fail" {
		t.Fatalf("验签失败应 fail: %s", r)
	}
	bad := notifyParams(out, "5.00")
	bad["pid"] = "9999"
	if r := e.payNotifyCall(t, bad, fakeKey); r != "fail" {
		t.Fatalf("pid 不符应 fail: %s", r)
	}
	if r := e.payNotifyCall(t, notifyParams(out, "4.99"), fakeKey); r != "success" {
		t.Fatalf("金额不符：记录后 success: %s", r)
	}
	if s, _, _ := e.orderStatus(oid); s != "pending" || e.balanceOf(uid) != 0 {
		t.Fatalf("金额不符不应发放: %s", s)
	}
	// 网关查单还没确认已付（verifyByQuery 默认开）：不发放，返回 fail 让网关重试
	if r := e.payNotifyCall(t, notifyParams(out, "5.00"), fakeKey); r != "fail" {
		t.Fatalf("查单未确认应 fail: %s", r)
	}
	f.markPaid(out, "5.00")
	if r := e.payNotifyCall(t, notifyParams(out, "5"), fakeKey); r != "success" {
		t.Fatalf("正常回调: %s", r)
	}
	if s, _, ful := e.orderStatus(oid); s != "paid" || !ful || e.balanceOf(uid) != 12_000_000 {
		t.Fatalf("发放: %s %v bal=%d", s, ful, e.balanceOf(uid))
	}
	for i := 0; i < 3; i++ {
		if r := e.payNotifyCall(t, notifyParams(out, "5.00"), fakeKey); r != "success" {
			t.Fatalf("重复回调应 success: %s", r)
		}
	}
	var ledN int
	var reason, refType, refID string
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*), min(reason), min(ref_type), min(ref_id) FROM credit_ledger WHERE order_id=$1::uuid`, oid).Scan(&ledN, &reason, &refType, &refID)
	if e.balanceOf(uid) != 12_000_000 || ledN != 1 || reason != "purchase" || refType != "order" || refID != out {
		t.Fatalf("重复回调不应重复发放: bal=%d n=%d %s %s %s", e.balanceOf(uid), ledN, reason, refType, refID)
	}
	mine := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/orders/"+oid, user, nil)))
	if mine["status"] != "paid" || mine["effect"] == nil || mine["qrcode"] != nil {
		t.Fatalf("我的订单: %v", mine)
	}

	// ② 并发回调只发放一次
	c, o = e.order(user, credits, "alipay")
	if c != 201 {
		t.Fatalf("下单2: %d %v", c, o)
	}
	oid2, out2 := o["id"].(string), o["outTradeNo"].(string)
	f.markPaid(out2, "5.00")
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.payNotifyCall(t, notifyParams(out2, "5.00"), fakeKey)
		}()
	}
	wg.Wait()
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM credit_ledger WHERE order_id=$1::uuid`, oid2).Scan(&ledN)
	var applied int
	_ = e.s.DB.QueryRow(ctx, `SELECT count(*) FROM payment_events WHERE order_id=$1::uuid AND result='applied'`, oid2).Scan(&applied)
	if ledN != 1 || applied != 1 || e.balanceOf(uid) != 24_000_000 {
		t.Fatalf("并发回调: ledger=%d applied=%d bal=%d", ledN, applied, e.balanceOf(uid))
	}

	// ③ 套餐订阅：用户轮询时主动查单（未回调也能到账）
	c, o = e.order(user, plan, "alipay")
	if c != 201 || o["amountCents"] != 2000.0 {
		t.Fatalf("套餐下单: %d %v", c, o)
	}
	oid3, out3 := o["id"].(string), o["outTradeNo"].(string)
	f.markPaid(out3, "20.00")
	_, _ = e.s.DB.Exec(ctx, `UPDATE payment_orders SET created_at=now()-interval '10 seconds' WHERE id=$1::uuid`, oid3)
	mine = jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/orders/"+oid3, user, nil)))
	if mine["status"] != "paid" {
		t.Fatalf("轮询主动查单应到账: %v", mine)
	}
	var subSrc string
	_ = e.s.DB.QueryRow(ctx, `SELECT source FROM subscriptions WHERE order_id=$1::uuid`, oid3).Scan(&subSrc)
	if subSrc != "order" || e.mePlan(user)["name"] != "Plus" {
		t.Fatalf("套餐订阅: source=%s plan=%v", subSrc, e.mePlan(user))
	}

	// ④ 重置卡：发放 + 每 7 天限购
	c, o = e.order(user, reset, "wxpay")
	if c != 201 {
		t.Fatalf("重置卡下单: %d %v", c, o)
	}
	f.markPaid(o["outTradeNo"].(string), "1.00")
	if r := e.payNotifyCall(t, notifyParams(o["outTradeNo"].(string), "1.00"), fakeKey); r != "success" {
		t.Fatalf("重置卡回调: %s", r)
	}
	var resetAt *time.Time
	_ = e.s.DB.QueryRow(ctx, `SELECT limits_reset_at FROM users WHERE id=$1`, uid).Scan(&resetAt)
	if resetAt == nil || time.Since(*resetAt) > time.Minute {
		t.Fatalf("重置卡应重置窗口: %v", resetAt)
	}
	if c, o := e.order(user, reset, "wxpay"); c != 429 || o["code"] != "pay.reset_limit" {
		t.Fatalf("重置卡 7 天限购: %d %v", c, o)
	}

	// ⑤ 每人限购：待支付订单也占名额；取消后可再买
	c, o = e.order(other, limited, "alipay")
	if c != 201 {
		t.Fatalf("限购下单: %d %v", c, o)
	}
	if c, o2 := e.order(other, limited, "alipay"); c != 409 || o2["code"] != "pay.limit_reached" {
		t.Fatalf("限购: %d %v", c, o2)
	}
	if c, _ := e.call("POST", api5+"/payments/orders/"+o["id"].(string)+"/cancel", other, nil); c != 204 {
		t.Fatalf("取消: %d", c)
	}
	if c, _ := e.order(other, limited, "alipay"); c != 201 {
		t.Fatalf("取消后可再买: %d", c)
	}

	// ⑥ 过期关闭后的迟到回调：照常发放并标注迟到
	lateUser, lateUID := e.user(t, "late@x.com")
	c, o = e.order(lateUser, credits, "wxpay")
	oidL, outL := o["id"].(string), o["outTradeNo"].(string)
	_, _ = e.s.DB.Exec(ctx, `UPDATE payment_orders SET expires_at=now()-interval '1 minute', created_at=now()-interval '31 minutes', last_query_at=NULL WHERE id=$1::uuid`, oidL)
	e.s.reconcilePayments(ctx) // 查单未付 → 关闭
	if s, _, _ := e.orderStatus(oidL); s != "closed" {
		t.Fatalf("过期应关闭: %s", s)
	}
	f.markPaid(outL, "5.00")
	if r := e.payNotifyCall(t, notifyParams(outL, "5.00"), fakeKey); r != "success" {
		t.Fatalf("迟到回调: %s", r)
	}
	if s, late, ful := e.orderStatus(oidL); s != "paid" || !late || !ful || e.balanceOf(lateUID) != 12_000_000 {
		t.Fatalf("迟到支付应发放并标注: %s late=%v ful=%v", s, late, ful)
	}

	// ⑦ 对账：网关已付但没有回调的订单由后台任务补上
	recUser, recUID := e.user(t, "rec@x.com")
	c, o = e.order(recUser, credits, "alipay")
	f.markPaid(o["outTradeNo"].(string), "5.00")
	e.s.reconcilePayments(ctx)
	if s, _, _ := e.orderStatus(o["id"].(string)); s != "paid" || e.balanceOf(recUID) != 12_000_000 {
		t.Fatalf("对账补单: %s", s)
	}

	// ⑧ 退款：网关退款接口未开启 → 502；只标记 → 回收未使用积分
	if c, _ := e.call("POST", api5+"/platform/payments/orders/"+oid+"/refund", user, map[string]any{"reason": "x"}); c != 403 {
		t.Fatalf("普通用户不能退款: %d", c)
	}
	if c, b := e.call("POST", api5+"/platform/payments/orders/"+oid+"/refund", e.admin, map[string]any{"reason": "用户申请", "viaGateway": true}); c != 502 {
		t.Fatalf("未开启退款接口应 502: %d %s", c, b)
	}
	if s, _, _ := e.orderStatus(oid); s != "paid" {
		t.Fatalf("退款失败应回到 paid: %s", s)
	}
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"refundApi": true})
	_, _ = e.s.DB.Exec(ctx, `UPDATE credit_accounts SET balance_micro=balance_micro-15000000 WHERE user_id=$1`, uid) // 模拟已用掉一部分：余额 24 → 9
	// 这一单发了 12，余额只剩 9：先提示已用掉的部分，确认后才退
	c, b = e.call("POST", api5+"/platform/payments/orders/"+oid+"/refund", e.admin, map[string]any{"reason": "用户申请", "viaGateway": true, "amount": "5"})
	if pv := jsonOf[map[string]any](b); c != 409 || pv["code"] != "pay.refund_used_credits" || pv["preview"].(map[string]any)["suggested"] != "3.75" || len(f.refunds) != 0 {
		t.Fatalf("已用掉额度应先确认: %d %s", c, b)
	}
	c, b = e.call("POST", api5+"/platform/payments/orders/"+oid+"/refund", e.admin, map[string]any{"reason": "用户申请", "viaGateway": true, "amount": "5", "acceptShortfall": true})
	if c != 200 || len(f.refunds) != 1 || f.refunds[0].Get("money") != "5.00" {
		t.Fatalf("网关退款: %d %s %v", c, b, f.refunds)
	}
	rf := jsonOf[map[string]any](b)
	if rf["status"] != "refunded" || rnum(rf["reclaimed"].(map[string]any), "creditsAmount") != 9 || e.balanceOf(uid) != 0 {
		t.Fatalf("退款回收（不超过余额）: %v bal=%d", rf, e.balanceOf(uid))
	}
	if c, _ := e.call("POST", api5+"/platform/payments/orders/"+oid+"/refund", e.admin, map[string]any{"reason": "again"}); c != 409 {
		t.Fatalf("已退款不能再退: %d", c)
	}
	c, b = e.call("POST", api5+"/platform/payments/orders/"+oid3+"/refund", e.admin, map[string]any{"reason": "套餐退款测试"})
	if c != 200 {
		t.Fatalf("套餐标记退款: %d %s", c, b)
	}
	var ended bool
	_ = e.s.DB.QueryRow(ctx, `SELECT ends_at <= now() FROM subscriptions WHERE order_id=$1::uuid`, oid3).Scan(&ended)
	if !ended {
		t.Fatal("套餐退款应提前结束订阅")
	}

	// ⑨ 管理端订单列表 / 详情 / 补单规则
	lst := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders?status=refunded", e.admin, nil)))
	if rnum(lst, "total") != 2 {
		t.Fatalf("按状态筛选: %v", lst)
	}
	q := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders?q=late@", e.admin, nil)))
	if rnum(q, "total") != 1 {
		t.Fatalf("按邮箱搜索: %v", q)
	}
	det := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/payments/orders/"+oid, e.admin, nil)))
	if len(det["events"].([]any)) < 5 || det["userEmail"] != "buyer@x.com" {
		t.Fatalf("详情事件时间线: %v", det)
	}
	c, o = e.order(lateUser, credits, "alipay")
	if c, b := e.call("POST", api5+"/platform/payments/orders/"+o["id"].(string)+"/fulfill", e.admin, nil); c != 409 {
		t.Fatalf("网关未确认已付不能补单: %d %s", c, b)
	}
	f.markPaid(o["outTradeNo"].(string), "5.00")
	if c, b := e.call("POST", api5+"/platform/payments/orders/"+o["id"].(string)+"/fulfill", e.admin, nil); c != 200 || jsonOf[map[string]any](b)["status"] != "paid" {
		t.Fatalf("网关确认后补单: %d %s", c, b)
	}

	// ⑩ 收益页：订单实收并入
	today := time.Now().In(cnZone).Format("2006-01-02")
	sum := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/revenue/summary?from="+today+"&to="+today, e.admin, nil)))
	ord := sum["recharge"].(map[string]any)["orders"].(map[string]any)
	// 已支付：积分包 5 笔（其中 1 笔退 5 元）+ 套餐 1 笔（标记退款 20）+ 重置卡 1 笔
	if rnum(ord, "count") != 7 || rnum(ord, "creditsPaidAmount") != 20 || rnum(ord, "planPaidAmount") != 0 || rnum(ord, "resetPaidAmount") != 1 || rnum(ord, "refundAmount") != 25 {
		t.Fatalf("收益页订单实收: %v", ord)
	}
	if rnum(sum["recharge"].(map[string]any), "paidAmount") != 21 || rnum(sum["ratio"].(map[string]any), "orders") != 5 {
		t.Fatalf("收益页合计: %v %v", sum["recharge"], sum["ratio"])
	}
	fun := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/platform/ops/funnel", e.admin, nil)))
	if !strings.Contains(fmt.Sprint(fun), "paid") {
		t.Fatalf("漏斗: %v", fun)
	}

	// ⑪ 密钥不进审计、事件、订单
	var leaks int
	_ = e.s.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%'||$1||'%') + (SELECT count(*) FROM payment_events WHERE payload::text LIKE '%'||$1||'%')
		+ (SELECT count(*) FROM payment_orders WHERE item_snapshot::text LIKE '%'||$1||'%' OR COALESCE(pay_url,'') LIKE '%'||$1||'%') + (SELECT count(*) FROM payment_channels WHERE key_enc LIKE '%'||$1||'%')`, fakeKey).Scan(&leaks)
	if leaks != 0 {
		t.Fatalf("密钥出现在库里明文处 %d 次", leaks)
	}
	for _, p := range []string{"/platform/payments/channels", "/platform/payments/orders", "/platform/audit?limit=500"} {
		if _, b := e.call("GET", api5+p, e.admin, nil); strings.Contains(string(b), fakeKey) {
			t.Fatalf("%s 响应含密钥", p)
		}
	}
}

func TestPaymentsRiskControls(t *testing.T) {
	e, _, chID := paySetup(t)
	user, _ := e.user(t, "risk@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 1, "price": "1"})
	// 未支付订单上限（默认 3）
	for i := 0; i < 3; i++ {
		if c, o := e.order(user, it, "alipay"); c != 201 {
			t.Fatalf("下单 %d: %d %v", i, c, o)
		}
	}
	if c, o := e.order(user, it, "alipay"); c != 409 || o["code"] != "pay.too_many_pending" {
		t.Fatalf("未支付上限: %d %v", c, o)
	}
	// 每分钟 5 单
	if c, _ := e.call("PUT", api5+"/platform/payments/settings", e.admin, map[string]any{"maxPending": 20, "notice": "自定义须知"}); c != 200 {
		t.Fatalf("改设置: %d", c)
	}
	e.order(user, it, "alipay")
	e.order(user, it, "alipay")
	if c, o := e.order(user, it, "alipay"); c != 429 || o["code"] != "pay.too_many" {
		t.Fatalf("每分钟 5 单: %d %v", c, o)
	}
	if st := jsonOf[map[string]any](mustBody(e.call("GET", api5+"/payments/store", user, nil))); st["notice"] != "自定义须知" {
		t.Fatalf("购买须知: %v", st["notice"])
	}
	// 回调来源 IP 白名单：不在白名单 → fail
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"notifyIpAllow": []string{"203.0.113.9"}})
	var out string
	_ = e.s.DB.QueryRow(context.Background(), `SELECT out_trade_no FROM payment_orders LIMIT 1`).Scan(&out)
	if r := e.payNotifyCall(t, notifyParams(out, "1.00"), fakeKey); r != "fail" {
		t.Fatalf("IP 白名单外应 fail: %s", r)
	}
	// 停用渠道 → 下单 503
	e.call("PATCH", api5+"/platform/payments/channels/"+chID, e.admin, map[string]any{"enabled": false})
	user2, _ := e.user(t, "risk2@x.com")
	if c, o := e.order(user2, it, "alipay"); c != 503 {
		t.Fatalf("无可用渠道应 503: %d %v", c, o)
	}
	// 有订单的渠道不能删除
	if c, _ := e.call("DELETE", api5+"/platform/payments/channels/"+chID, e.admin, nil); c != 409 {
		t.Fatalf("有订单的渠道删除应 409: %d", c)
	}
}
