package payment

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"
)

func TestRefundOutcome(t *testing.T) {
	var h http.HandlerFunc
	var no []string
	e, srv := fakeGW(t, func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		if r.Form.Get("act") == "order" { // 结果不明时会查一次单：这里没有退款金额，不能当成证据
			_, _ = w.Write([]byte(`{"code":1,"out_trade_no":"LX1","money":"1.00","status":1}`))
			return
		}
		no = append(no, r.Form.Get("out_refund_no"))
		h(w, r)
	})
	e.RefundAPI = true
	body := func(code int, s string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code); _, _ = w.Write([]byte(s)) }
	}
	for _, c := range []struct {
		name          string
		h             http.HandlerFunc
		fail, unknown bool
	}{
		{"成功", body(200, `{"code":1}`), false, false},
		{"明确拒绝", body(200, `{"code":-1,"msg":"x"}`), true, false},
		{"0 表示成功的站点", body(200, `{"code":0,"msg":"退款成功！退款金额￥1.00"}`), false, false},
		{"0 加失败说明", body(200, `{"code":0,"msg":"退款失败，余额不足"}`), true, true},
		{"0 没有说明", body(200, `{"code":0}`), true, true},
		{"其它 code", body(200, `{"code":200,"msg":"成功"}`), true, true},
		{"HTTP 500", body(500, ""), true, true},
		{"不是 JSON", body(200, "<html>"), true, true},
		{"没有 code", body(200, "{}"), true, true},
		{"超时", func(_ http.ResponseWriter, r *http.Request) { time.Sleep(600 * time.Millisecond) }, true, true},
		{"断线", func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }, true, true},
	} {
		h = c.h
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		err := e.Refund(ctx, RefundRequest{OutTradeNo: "LX1", RefundNo: "RLX101", AmountCent: 100})
		cancel()
		if (err != nil) != c.fail || errors.Is(err, ErrRefundUnknown) != c.unknown {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	for _, n := range no {
		if n != "RLX101" {
			t.Fatalf("退款单号应保持不变: %v", no)
		}
	}
	if len(no) != 11 {
		t.Fatalf("每次调用只能发一个请求: %d", len(no))
	}
	srv.Close()
	if err := e.Refund(context.Background(), RefundRequest{OutTradeNo: "LX1", RefundNo: "RLX101", AmountCent: 100}); err == nil || errors.Is(err, ErrRefundUnknown) {
		t.Fatalf("没连上网关不算结果不明: %v", err)
	}
}

// 结果不明时，只有网关记录的累计退款金额正好对得上才认定成功
func TestRefundEvidence(t *testing.T) {
	for _, c := range []struct {
		order  string
		before int64
		ok     bool
	}{
		{`{"code":1,"out_trade_no":"LX1","money":"5.00","status":1,"refundmoney":"1.00"}`, 0, true},
		{`{"code":1,"out_trade_no":"LX1","money":"5.00","status":1,"refundmoney":"3.00"}`, 200, true},
		{`{"code":1,"out_trade_no":"LX1","money":"5.00","status":1,"refundmoney":"2.00"}`, 200, false},
		{`{"code":1,"out_trade_no":"OTHER","money":"5.00","status":1,"refundmoney":"1.00"}`, 0, false},
		{`{"code":1,"out_trade_no":"LX1","money":"1.00","status":2}`, 0, true},
		{`{"code":1,"out_trade_no":"LX1","money":"5.00","status":2}`, 0, false},
	} {
		e, _ := fakeGW(t, func(w http.ResponseWriter, r *http.Request) {
			_ = r.ParseForm()
			if r.Form.Get("act") == "order" {
				_, _ = w.Write([]byte(c.order))
				return
			}
			w.WriteHeader(502)
		})
		e.RefundAPI = true
		err := e.Refund(context.Background(), RefundRequest{OutTradeNo: "LX1", RefundNo: "RLX102", AmountCent: 100, BeforeCent: c.before})
		if (err == nil) != c.ok || err != nil && !errors.Is(err, ErrRefundUnknown) {
			t.Errorf("%s before=%d: %v", c.order, c.before, err)
		}
	}
	for _, c := range []struct {
		set, code, msg string
		want           refundReply
	}{{"0", "0", "", refundDone}, {"0", "1", "成功", refundUnclear}, {"1", "0", "成功", refundUnclear}, {"auto", "0", "token", refundUnclear}, {"auto", "-1", "", refundUnclear}, {"auto", "-1", "余额不足", refundRejected}} {
		if got := readRefundReply(c.set, c.code, c.msg); got != c.want {
			t.Errorf("%+v → %d", c, got)
		}
	}
}

func TestLinksAndNames(t *testing.T) {
	for raw, app := range map[string]bool{"javascript:alert(1)": true, "data:text/html,x": true, "weixin://a": false, "//x.com": false, "file:///c": true} {
		if got := webLink(raw, app); got != "" {
			t.Errorf("%q → %q", raw, got)
		}
	}
	if webLink("https://p.example/x?a=1", false) == "" || webLink("weixin://wxpay/x", true) == "" {
		t.Error("正常链接被丢弃")
	}
	if n := clipName("套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐套餐"); len(n) > 127 || len(n) < 120 {
		t.Errorf("名称长度 %d", len(n))
	}
}
