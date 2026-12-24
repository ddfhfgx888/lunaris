package httpapi

// 支付审计（2026-12-23）P1–P13 的复现测试：修复前失败，修复后通过。
import (
	"context"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"github.com/jackc/pgx/v5/pgxpool"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func a5Plans(t *testing.T, e *tEnv) {
	e.plan(t, map[string]any{"name": "F", "isDefault": true, "tier": 0, "slug": "pay-free"})
	e.plan(t, map[string]any{"name": "Plus", "tier": 1, "slug": "pay-plus", "limit5hAmount": 5})
}

// 取消后再付款，绕过限购与首单价
func TestPayAuditLimitBypass(t *testing.T) {
	e, f, _ := paySetup(t)
	a5Plans(t, e)
	u, uid := e.user(t, "lim5@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "首单限购包", "faceAmount": 10, "price": "5.00", "firstPrice": "0.50", "perUserLimit": 1})
	var outs, ids []string
	for i := 0; i < 3; i++ {
		c, o := e.order(u, it, "wxpay")
		t.Logf("第 %d 次下单 → %d amountCents=%v", i+1, c, o["amountCents"])
		if c != 201 {
			t.Fatalf("%v", o)
		}
		id := o["id"].(string)
		cc, _ := e.call("POST", api5+"/payments/orders/"+id+"/cancel", u, nil)
		t.Logf("  取消 → %d", cc)
		ids, outs = append(ids, id), append(outs, o["outTradeNo"].(string))
	}
	for i, out := range outs {
		f.markPaid(out, "0.50")
		r := e.payNotifyCall(t, notifyParams(out, "0.50"), fakeKey)
		st, late, ful := e.orderStatus(ids[i])
		t.Logf("回调 %d → %s；status=%s late=%v 已发放=%v", i+1, r, st, late, ful)
	}
	t.Logf("限购 1 次、首单价 0.50、原价 5.00：实付 1.50，余额 %v 微单位", e.balanceOf(uid))
	if e.balanceOf(uid) > 10*microPerUnit {
		t.Error("限购与首单价被绕过")
	}
}

// 库存 1，两人都能下单付款并拿到
func TestPayAuditOversell(t *testing.T) {
	e, f, _ := paySetup(t)
	a5Plans(t, e)
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "限量包", "faceAmount": 10, "price": "5.00", "stock": 1})
	n := 0
	var os []map[string]any
	for i := 0; i < 2; i++ {
		u, _ := e.user(t, fmt.Sprintf("s%d@x.com", i))
		c, o := e.order(u, it, "wxpay")
		t.Logf("用户 %d 下单 → %d", i, c)
		if c == 201 { // 第二份没有库存，下单时就应被拒绝
			os = append(os, o)
		}
	}
	for _, o := range os {
		f.markPaid(o["outTradeNo"].(string), "5.00")
		e.payNotifyCall(t, notifyParams(o["outTradeNo"].(string), "5.00"), fakeKey)
		if _, _, ful := e.orderStatus(o["id"].(string)); ful {
			n++
		}
	}
	t.Logf("库存 1，发放 %d 份", n)
	if n > 1 {
		t.Error("超卖")
	}
}

// 部分退款回收全部额度；退掉先买的套餐后，后买的套餐不提前
func TestPayAuditRefund(t *testing.T) {
	e, f, _ := paySetup(t)
	a5Plans(t, e)
	u, uid := e.user(t, "r@x.com")
	it := e.item(t, map[string]any{"kind": "credits_pack", "name": "积分包", "faceAmount": 10, "price": "5.00"})
	_, o := e.order(u, it, "wxpay")
	f.markPaid(o["outTradeNo"].(string), "5.00")
	e.payNotifyCall(t, notifyParams(o["outTradeNo"].(string), "5.00"), fakeKey)
	before := e.balanceOf(uid)
	c, b := e.call("POST", api5+"/platform/payments/orders/"+o["id"].(string)+"/refund", e.admin, map[string]any{"amount": "0.50", "reason": "部分退款"})
	m := jsonOf[map[string]any](b)
	if got := e.balanceOf(uid); got != before*9/10 {
		t.Errorf("退 1/10 应只收回 1/10：%d → %d", before, got)
	}
	t.Logf("退 0.50 / 实付 5.00 → %d status=%v reclaimed=%v；余额 %d → %d", c, m["status"], m["reclaimed"], before, e.balanceOf(uid))
	c, b = e.call("POST", api5+"/platform/payments/orders/"+o["id"].(string)+"/refund", e.admin, map[string]any{"reason": "退剩余"})
	t.Logf("再退剩余 4.50 → %d %s", c, b)
	if c != 200 || e.balanceOf(uid) != 0 {
		t.Errorf("剩余部分应能退完并收回剩余额度：%d %d", c, e.balanceOf(uid))
	}

	pl := e.item(t, map[string]any{"kind": "plan_subscription", "name": "月卡", "planId": "pay-plus", "planDays": 30, "price": "20"})
	var ids []string
	for i := 0; i < 2; i++ {
		_, o := e.order(u, pl, "wxpay")
		f.markPaid(o["outTradeNo"].(string), "20.00")
		e.payNotifyCall(t, notifyParams(o["outTradeNo"].(string), "20.00"), fakeKey)
		ids = append(ids, o["id"].(string))
	}
	show := func(s string) (active bool) {
		rows, err := e.s.DB.Query(context.Background(), `SELECT starts_at, ends_at FROM subscriptions WHERE user_id=$1 ORDER BY starts_at`, uid)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var a, z time.Time
			_ = rows.Scan(&a, &z)
			t.Logf("  %s：%s → %s", s, a.Format("01-02 15:04"), z.Format("01-02 15:04"))
			if now := time.Now(); !a.After(now) && z.After(now) {
				active = true
			}
		}
		return
	}
	show("退款前")
	c, _ = e.call("POST", api5+"/platform/payments/orders/"+ids[0]+"/refund", e.admin, map[string]any{"reason": "退第一张"})
	t.Logf("退第一张月卡 → %d", c)
	if !show("退款后") {
		t.Error("第二张月卡已付款，但当前没有生效的套餐")
	}
}

// 同一用户同时兑换两张同套餐码，天数重叠
func TestPayAuditRedeemOverlap(t *testing.T) {
	e := tSetup(t)
	a5Plans(t, e)
	c, b := e.call("POST", api5+"/platform/redeem-batches", e.admin, map[string]any{"name": "t", "kind": "plan", "planId": "pay-plus", "planDays": 30, "count": 40})
	if c != 201 {
		t.Fatalf("%d %s", c, b)
	}
	codes := jsonOf[struct{ Codes []string }](b).Codes
	bad := 0
	for i := 0; i < 20; i++ {
		tok, uid := e.user(t, fmt.Sprintf("o%d@x.com", i))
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
		var days float64
		_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*), EXTRACT(epoch FROM max(ends_at)-now())/86400 FROM subscriptions WHERE user_id=$1`, uid).Scan(&n, &days)
		if n == 2 && days < 45 {
			bad++
		}
	}
	t.Logf("20 个用户各同时兑换两张 30 天码：%d 人只得到约 30 天", bad)
	if bad > 0 {
		t.Error("天数丢失")
	}
}

// 回调：数量超过 20 被静默截断；验签失败的大包照样入库；Stripe 旧时间戳照收
func TestPayAuditWebhook(t *testing.T) {
	e, _ := newEnv(t)
	auAdmin(t, e)
	const sec = "whsec-audit"
	mk := func(kind string) (id string) {
		if err := e.s.DB.QueryRow(context.Background(), `INSERT INTO payment_integrations(kind,category,name,enabled,webhook_secret_enc,sku_map) VALUES($1,'payment_aggregator',$1,true,$2,'[{"sku":"p","kind":"credits","amount":1}]'::jsonb) RETURNING id::text`, kind, e.s.Vault.Seal(sec)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return
	}
	post := func(kind, id, body string, h map[string]string) int {
		req, _ := http.NewRequest("POST", e.srv.URL+aapi+"/webhooks/payment/"+kind+"/"+id, strings.NewReader(body))
		for k, v := range h {
			req.Header.Set(k, v)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	sig := func(s string) string {
		m := hmac.New(sha256.New, []byte(sec))
		m.Write([]byte(s))
		return hex.EncodeToString(m.Sum(nil))
	}
	cw := mk("custom_webhook")
	body := `{"externalOrderId":"Q30","sku":"p","quantity":30,"paidAmount":30}`
	c := post("custom_webhook", cw, body, map[string]string{"X-Lunaris-Signature": sig(body)})
	var n int
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM redeem_codes`).Scan(&n)
	t.Logf("quantity=30、实付 30 → %d，签发 %d 张", c, n)
	if n < 30 {
		t.Error("数量被静默截断")
	}

	st := mk("stripe")
	body = `{"id":"evt_old","type":"checkout.session.completed","data":{"object":{"id":"cs_1","payment_status":"paid","amount_total":100,"metadata":{"sku":"p"}}}}`
	c = post("stripe", st, body, map[string]string{"Stripe-Signature": "t=1577836800,v1=" + sig("1577836800."+body)})
	t.Logf("Stripe 时间戳为 2020-01-01 → %d", c)
	if c == 200 {
		t.Error("过旧的 Stripe 时间戳应拒绝")
	}

	junk := `{"x":"` + strings.Repeat("0123456789abcdef", 60000) + `"}`
	codes := map[int]int{}
	for i := 0; i < 50; i++ {
		codes[post("custom_webhook", cw, junk, nil)]++
	}
	var rows, size int64
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*), COALESCE(sum(octet_length(payload::text)),0)::bigint FROM integration_events WHERE NOT verified`).Scan(&rows, &size)
	t.Logf("50 个无签名 0.96 MB 请求 → 状态码 %v；写入 %d 行，原文共 %d 字节", codes, rows, size)
	if rows == 50 {
		t.Error("无签名请求全部入库，没有限速")
	}
}

const aapi = "/api/v1"

func auAdmin(t *testing.T, e *env) tokenPair {
	c, b := e.call("POST", aapi+"/auth/register", "", map[string]string{"email": "admin@x.com", "password": "password1"})
	if c != 201 {
		t.Fatalf("admin register %d %s", c, b)
	}
	tp := jsonOf[tokenPair](b)
	e.call("PUT", aapi+"/platform/settings/registration", tp.AccessToken, "open")
	return tp
}
func TestPayAuditWebhookSKU(t *testing.T) {
	e, _ := newEnv(t)
	auAdmin(t, e)
	const sec = "whsec-audit"
	sku := `[{"sku":"cheap","kind":"credits","amount":1,"paidAmount":1},{"sku":"expensive","kind":"credits","amount":1000,"paidAmount":1000}]`
	var id string
	if err := e.s.DB.QueryRow(context.Background(), `INSERT INTO payment_integrations(kind,category,name,enabled,webhook_secret_enc,sku_map) VALUES('lemonsqueezy','payment_aggregator','ls',true,$1,$2::jsonb) RETURNING id::text`, e.s.Vault.Seal(sec), sku).Scan(&id); err != nil {
		t.Fatal(err)
	}
	// 官方回调结构：custom_data 来自结账链接参数 checkout[custom][sku]，由买家的浏览器提交；实付 1.00
	body := `{"meta":{"event_name":"order_created","custom_data":{"sku":"expensive"}},"data":{"type":"orders","id":"5001","attributes":{"total":100,"user_email":"admin@x.com","first_order_item":{"variant_id":111,"product_name":"cheap"}}}}`
	mac := hmac.New(sha256.New, []byte(sec))
	mac.Write([]byte(body))
	req, _ := http.NewRequest("POST", e.srv.URL+aapi+"/webhooks/payment/lemonsqueezy/"+id, strings.NewReader(body))
	req.Header.Set("X-Signature", hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	var amt, paid int64
	_ = e.s.DB.QueryRow(context.Background(), `SELECT amount_micro, COALESCE(paid_micro,0) FROM redeem_batches`).Scan(&amt, &paid)
	t.Logf("%d %s；签发面额 %d 微单位，实付 %d 微单位", resp.StatusCode, b, amt, paid)
	if amt == 1000*microPerUnit {
		t.Error("付 1 元拿到 1000 元面额的兑换码")
	}

	// 码支付：同一签名重新切分
	if err := e.s.DB.QueryRow(context.Background(), `INSERT INTO payment_integrations(kind,category,name,enabled,webhook_secret_enc,sku_map) VALUES('codepay','payment_aggregator','cp',true,$1,$2::jsonb) RETURNING id::text`, e.s.Vault.Seal(sec), `[{"sku":"10","kind":"credits","amount":10},{"sku":"110","kind":"credits","amount":110}]`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum([]byte("A1" + "10" + "1" + "5.00" + "5.00" + sec))
	sg := hex.EncodeToString(sum[:])
	got := 0
	for _, v := range [][5]string{{"A1", "10", "1", "5.00", "5.00"}, {"A", "110", "1", "5.00", "5.00"}} {
		q := url.Values{"payId": {v[0]}, "param": {v[1]}, "type": {v[2]}, "price": {v[3]}, "reallyPrice": {v[4]}, "sign": {sg}}
		c, b := e.call("GET", aapi+"/webhooks/payment/codepay/"+id+"?"+q.Encode(), "", nil)
		t.Logf("码支付 payId=%s param=%s → %d %s", v[0], v[1], c, b)
	}
	_ = e.s.DB.QueryRow(context.Background(), `SELECT count(*) FROM redeem_codes c JOIN redeem_batches b ON b.id=c.batch_id WHERE b.amount_micro IN (10000000,110000000)`).Scan(&got)
	if got > 1 {
		t.Errorf("同一个签名重新切分后发了 %d 次货", got)
	}
}

// 连接池只有 1 条连接时，支付相关的读接口都要能返回（不能占着一条再要第二条）
func TestPayAuditOneConn(t *testing.T) {
	e, _, _ := paySetup(t)
	a5Plans(t, e)
	u, _ := e.user(t, "one@x.com")
	e.item(t, map[string]any{"kind": "credits_pack", "name": "包", "faceAmount": 10, "price": "5.00"})
	cfg, err := pgxpool.ParseConfig(os.Getenv("LUNARIS_TEST_DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	p, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	old := e.s.DB
	e.s.DB = p
	defer func() { e.s.DB = old; p.Close() }()
	for _, x := range [][2]string{{e.admin, "/platform/payments/channels"}, {e.admin, "/platform/payments/items"}, {e.admin, "/platform/payments/orders"},
		{e.admin, "/platform/payments/settings"}, {e.admin, "/platform/integrations"}, {u, "/payments/store"}, {u, "/payments/orders"}} {
		e.s.invalidateBilling()
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		req, _ := http.NewRequestWithContext(ctx, "GET", e.srv.URL+api5+x[1], nil)
		req.Header.Set("Authorization", "Bearer "+x[0])
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Errorf("卡住：%s", x[1])
		} else {
			resp.Body.Close()
		}
		cancel()
		time.Sleep(20 * time.Millisecond)
	}
}
