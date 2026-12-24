package payment

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 测试只用假网关（httptest）与自行构造的商户信息，不联网。
const testKey = "89unJUB8HZ54Hj7x4nUj56HN4nUzUJ8i" // 公开示例格式的假密钥

func TestSignVector(t *testing.T) {
	p := map[string]string{
		"pid": "1001", "type": "alipay", "out_trade_no": "20160806151343349", "notify_url": "http://www.pay.com/notify_url.php",
		"return_url": "http://www.pay.com/return_url.php", "name": "VIP会员", "money": "1.00",
		"sign": "ignored", "sign_type": "MD5", "param": "", // sign / sign_type / 空值不参与
	}
	// 期望值由独立实现（Python hashlib）对
	// "money=1.00&name=VIP会员&notify_url=...&out_trade_no=...&pid=1001&return_url=...&type=alipay" + key 计算
	if got := Sign(p, testKey); got != "427724b6656aa612cfdbe7a2262036a3" {
		t.Fatalf("签名不符: %s", got)
	}
	p["sign"] = "427724B6656AA612CFDBE7A2262036A3"
	if !VerifySign(p, testKey) {
		t.Fatal("大写签名也应通过")
	}
	p["money"] = "1.01"
	if VerifySign(p, testKey) {
		t.Fatal("篡改金额应验签失败")
	}
	if VerifySign(map[string]string{"a": "1"}, testKey) || VerifySign(map[string]string{"a": "1", "sign": Sign(map[string]string{"a": "1"}, "")}, "") {
		t.Fatal("没有签名 / 没有密钥都应失败")
	}
}

func TestCents(t *testing.T) {
	for in, want := range map[string]int64{"1": 100, "1.0": 100, "1.00": 100, "0.01": 1, "12.3": 1230, "12.340": 1234, ".5": 50, "1000000": 100000000} {
		if c, ok := ParseCents(in); !ok || c != want {
			t.Errorf("%q → %d %v，期望 %d", in, c, ok, want)
		}
	}
	for _, bad := range []string{"", "-1", "1.001", "abc", "1e2", "1.2.3", "+1", " 1 2"} {
		if _, ok := ParseCents(bad); ok {
			t.Errorf("%q 应非法", bad)
		}
	}
	if FormatCents(1) != "0.01" || FormatCents(12345) != "123.45" || FormatCents(100) != "1.00" {
		t.Fatal("FormatCents")
	}
	if NormalizeGateway(" https://pay.x.com/submit.php ") != "https://pay.x.com" || NormalizeGateway("https://pay.x.com/") != "https://pay.x.com" {
		t.Fatal("NormalizeGateway")
	}
}

func fakeGW(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) (*Epay, *httptest.Server) {
	srv := httptest.NewServer(http.HandlerFunc(h))
	t.Cleanup(srv.Close)
	return &Epay{Gateway: srv.URL + "/", PID: "1001", Key: testKey, MethodList: []string{MethodAlipay, MethodWxpay}}, srv
}

func TestCreateMapiAndSubmit(t *testing.T) {
	var got url.Values
	e, _ := fakeGW(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mapi.php" || r.Method != http.MethodPost {
			http.Error(w, "bad", 404)
			return
		}
		_ = r.ParseForm()
		got = r.PostForm
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 1, "msg": "ok", "trade_no": "T1", "qrcode": "weixin://wxpay/bizpayurl?pr=abc"})
	})
	res, err := e.CreateOrder(context.Background(), CreateRequest{OutTradeNo: "LX1", Method: "wxpay", Name: "积分包", AmountCent: 1234,
		NotifyURL: "https://a.example/n", ReturnURL: "https://a.example/r", ClientIP: "1.2.3.4", Device: "pc"})
	if err != nil || res.TradeNo != "T1" || res.QRCode == "" || res.Mode != "mapi" {
		t.Fatalf("mapi 下单: %v %+v", err, res)
	}
	if got.Get("money") != "12.34" || got.Get("pid") != "1001" || got.Get("type") != "wxpay" || got.Get("clientip") != "1.2.3.4" || got.Get("sign_type") != "MD5" || got.Get("key") != "" {
		t.Fatalf("下单参数: %v", got)
	}
	p := map[string]string{}
	for k := range got {
		p[k] = got.Get(k)
	}
	if !VerifySign(p, testKey) {
		t.Fatal("下单参数的签名应能用同一密钥验证")
	}

	// 网关返回失败
	e2, _ := fakeGW(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"code":-1,"msg":"支付方式未开启"}`))
	})
	if _, err := e2.CreateOrder(context.Background(), CreateRequest{OutTradeNo: "LX2", Method: "alipay", Name: "x", AmountCent: 1}); err == nil || !strings.Contains(err.Error(), "支付方式未开启") {
		t.Fatalf("应返回网关错误: %v", err)
	}

	// submit 跳转：不请求网关，只生成链接
	e.PayMode = "submit"
	res, err = e.CreateOrder(context.Background(), CreateRequest{OutTradeNo: "LX3", Method: "alipay", Name: "x", AmountCent: 500, NotifyURL: "https://a.example/n"})
	if err != nil || !strings.Contains(res.PayURL, "/submit.php?") || strings.Contains(res.PayURL, testKey) {
		t.Fatalf("submit: %v %+v", err, res)
	}
	u, _ := url.Parse(res.PayURL)
	q := map[string]string{}
	for k := range u.Query() {
		q[k] = u.Query().Get(k)
	}
	if q["money"] != "5.00" || !VerifySign(q, testKey) {
		t.Fatalf("submit 链接参数: %v", q)
	}
}

func TestVerifyNotify(t *testing.T) {
	e := &Epay{PID: "1001", Key: testKey}
	p := map[string]string{"pid": "1001", "trade_no": "T9", "out_trade_no": "LX9", "type": "alipay", "name": "x", "money": "9.90", "trade_status": "TRADE_SUCCESS"}
	p["sign"], p["sign_type"] = Sign(p, testKey), "MD5"
	v := url.Values{}
	for k, x := range p {
		v.Set(k, x)
	}
	n, err := e.VerifyNotify(v)
	if err != nil || !n.Success() || n.AmountCent != 990 || n.OutTradeNo != "LX9" || n.Safe["sign"] != "" {
		t.Fatalf("回调: %v %+v", err, n)
	}
	v.Set("money", "0.01")
	if _, err := e.VerifyNotify(v); err != ErrBadSign {
		t.Fatalf("篡改后应验签失败: %v", err)
	}
}

func TestQueryRefundProbeNoKeyLeak(t *testing.T) {
	e, srv := fakeGW(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("key") != testKey || r.Form.Get("pid") != "1001" {
			_, _ = w.Write([]byte(`{"code":-3,"msg":"KEY校验失败"}`))
			return
		}
		switch r.Form.Get("act") {
		case "order":
			_, _ = w.Write([]byte(`{"code":1,"msg":"succ","trade_no":"T1","out_trade_no":"LX1","api_trade_no":"2026x","type":"alipay","money":"12.34","status":"1"}`))
		case "refund":
			_, _ = w.Write([]byte(`{"code":1,"msg":"退款成功"}`))
		case "query":
			_, _ = w.Write([]byte(`{"code":1,"pid":1001,"key":"` + testKey + `","active":1,"money":"0.00","orders":3}`))
		}
	})
	q, err := e.QueryOrder(context.Background(), "LX1")
	if err != nil || !q.Found || !q.Paid || q.AmountCent != 1234 || q.ApiTradeNo != "2026x" {
		t.Fatalf("查单: %v %+v", err, q)
	}
	if err := e.Refund(context.Background(), RefundRequest{OutTradeNo: "LX1", RefundNo: "RLX101", AmountCent: 100}); err != ErrUnsupported {
		t.Fatalf("未开启退款接口应 ErrUnsupported: %v", err)
	}
	e.RefundAPI = true
	if err := e.Refund(context.Background(), RefundRequest{OutTradeNo: "LX1", RefundNo: "RLX101", AmountCent: 100}); err != nil {
		t.Fatalf("退款: %v", err)
	}
	pr, err := e.Probe(context.Background())
	if err != nil || !pr.OK || pr.Fields["orders"] != "3" {
		t.Fatalf("测试连通: %v %+v", err, pr)
	}
	for _, v := range pr.Fields {
		if strings.Contains(v, testKey) {
			t.Fatal("测试连通结果不应含密钥")
		}
	}
	// 网关不可达：错误信息不含 URL（URL 里有 key）
	srv.Close()
	_, err = e.QueryOrder(context.Background(), "LX1")
	if err == nil || strings.Contains(err.Error(), testKey) || strings.Contains(err.Error(), "api.php") {
		t.Fatalf("错误信息泄露了 URL / 密钥: %v", err)
	}
}
