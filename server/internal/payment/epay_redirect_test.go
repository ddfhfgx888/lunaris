package payment

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// 退款表单带商户密钥：网关用 307 重定向到别的主机时不能把表单发过去。
func TestRefundDoesNotForwardKeyToOtherHost(t *testing.T) {
	hit := false
	dst := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit = true
		_, _ = w.Write([]byte(`{"code":1}`))
	}))
	defer dst.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, strings.Replace(dst.URL, "127.0.0.1", "localhost", 1)+"/api.php", http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	e := &Epay{PID: "1", Key: "test-key", Gateway: src.URL, RefundAPI: true, HTTP: &http.Client{}}
	if err := e.Refund(context.Background(), RefundRequest{OutTradeNo: "T1", RefundNo: "RT101", AmountCent: 100}); err == nil || hit {
		t.Fatalf("不应跟随到其它主机: err=%v hit=%v", err, hit)
	}
}
