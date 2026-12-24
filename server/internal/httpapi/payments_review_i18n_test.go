package httpapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"
)

// 发放结果、商品说明、退款失败原因在英文界面里不能剩中文；中文界面保持原文
func TestPayTextsEnglish(t *testing.T) {
	texts := []string{
		"已充值 ¥10 额外用量积分（套餐用量用完后，开启“额外用量”才会使用）",
		"已充值 ¥12 额外用量积分（套餐用量用完后，开启“额外用量”才会使用）（含赠送 ¥2）",
		"已开通 Plus，有效期至 2027-01-23，到期后回到默认套餐",
		"已重置你的 5 小时与 7 天用量窗口，可以立即继续使用",
		"开通 Plus 30 天（已有同套餐则顺延）", "开通 Plus 30 天（已有同套餐则顺延），另赠 ¥2 额外用量积分",
		"充值 ¥10 额外用量积分", "充值 ¥10 额外用量积分，另赠 ¥2", "立即重置 5 小时与 7 天用量窗口",
		"管理员核对：网关没有退款", "退款结果不明：网关返回 HTTP 502",
		"已收到付款，但发放未完成，管理员会尽快处理", "下单失败，请稍后重试",
	}
	for _, msg := range texts {
		w := httptest.NewRecorder()
		if got := trFields(w, m{"effect": msg}, "effect")["effect"]; got != msg {
			t.Errorf("中文被改动: %q → %q", msg, got)
		}
		w.Header().Set("Content-Language", "en")
		got := trFields(w, m{"effect": msg}, "effect")["effect"].(string)
		for _, r := range got {
			if unicode.Is(unicode.Han, r) {
				t.Errorf("没有翻译完: %q → %q", msg, got)
				break
			}
		}
	}
}

// 商品名：管理员起的一律不改（哪怕和代码里的文案一模一样）；只翻译模块报价生成的标题，标题里的套餐名也不改
func TestOrderNamesEnglish(t *testing.T) {
	e, _, _ := paySetup(t)
	a5Plans(t, e)
	u, uid := e.user(t, "names@x.com")
	get := func(tok, path, lang string) string {
		req, _ := http.NewRequest("GET", e.srv.URL+api5+path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Accept-Language", lang)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != 200 {
			t.Fatalf("%s: %d %s", path, resp.StatusCode, b)
		}
		return string(b)
	}
	const typed = "立即重置 5 小时与 7 天用量窗口" // 与代码里的文案相同
	it := e.item(t, m{"kind": "credits_pack", "name": typed, "faceAmount": 10, "price": "5.00"})
	_, o := e.order(u, it, "wxpay")
	shop := o["id"].(string)
	// 模块生成的标题；中间填的是管理员起的名字，恰好也能在翻译表里找到
	const title, titleEN = "已开通 网关返回的是另一笔订单，有效期至 2027-01-23，到期后回到默认套餐", "网关返回的是另一笔订单 is active until 2027-01-23, then you return to the default plan"
	_, o = e.order(u, it, "wxpay")
	made := o["id"].(string)
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE payment_orders SET item_id=NULL, status='paid', paid_at=now(), paid_cents=500, item_snapshot=jsonb_set(item_snapshot - 'itemId','{name}',to_jsonb($2::text)) WHERE id=$1::uuid`, made, title); err != nil {
		t.Fatal(err)
	}
	// 商品删除后 item_id 变空，但快照里还有编号：仍然不改
	if _, err := e.s.DB.Exec(context.Background(), `UPDATE payment_orders SET item_id=NULL WHERE id=$1::uuid`, shop); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, tok, path string }{
		{"我的订单", u, "/payments/orders"}, {"后台订单", e.admin, "/platform/payments/orders"},
	} {
		en, zh := get(c.tok, c.path, "en-US"), get(c.tok, c.path, "zh-CN")
		if !strings.Contains(en, `"itemName":"`+typed+`"`) || !strings.Contains(en, `"itemName":"`+titleEN+`"`) {
			t.Errorf("%s 英文: %s", c.name, en)
		}
		if !strings.Contains(zh, `"itemName":"`+typed+`"`) || !strings.Contains(zh, `"itemName":"`+title+`"`) {
			t.Errorf("%s 中文: %s", c.name, zh)
		}
	}
	for _, c := range []struct{ name, tok, path string }{{"单笔", u, "/payments/orders/" + made}, {"后台单笔", e.admin, "/platform/payments/orders/" + made}, {"用户画像", e.admin, "/platform/ops/users/" + uid + "/profile"}} {
		if b := get(c.tok, c.path, "en"); !strings.Contains(b, titleEN) {
			t.Errorf("%s: %s", c.name, b)
		}
	}
	// 示例商品按创建时的界面语言生成名字，之后就是管理员的商品名
	req, _ := http.NewRequest("POST", e.srv.URL+api5+"/platform/payments/items/samples", nil)
	req.Header.Set("Authorization", "Bearer "+e.admin)
	req.Header.Set("Accept-Language", "en")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 201 || strings.ContainsFunc(string(b), func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
		t.Errorf("示例商品: %d %s", resp.StatusCode, b)
	}
}
