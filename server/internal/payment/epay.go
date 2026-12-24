package payment

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// 易支付（彩虹易支付及兼容站）V1 协议，MD5 签名。
//
// 签名：取全部参数，去掉 sign、sign_type 和空值；按参数名 ASCII 升序排列，拼成 a=b&c=d（值不做 URL 编码）；
// 末尾直接拼接商户密钥（无连接符）后取 MD5，32 位小写十六进制。
//
// 下单：mapi.php（服务端 POST，返回 JSON：code=1 成功，payurl / qrcode / urlscheme 之一）或 submit.php（浏览器跳转）。
// 回调：notify_url 收到 pid、trade_no、out_trade_no、type、name、money、trade_status、param、sign、sign_type；处理完输出纯文本 success。
// 查单 / 退款 / 商户信息：api.php?act=order | refund | query，参数里直接带 key（必须服务端调用、HTTPS；URL 不得记日志）。
//
// 各站点差异（资料与读取日期见 docs/payments-verification.md）：回调用 GET 还是 POST（两者都接）；act=refund 要商户自己开通，
// 有的通道只能全额退；退款成功的 code 有的是 0、有的是 1；查单返回的 status / money 可能是数字或字符串。
// 只支持 V1（MD5）。V2（RSA）与 act=refund_create / refund_query 的变体不支持。

// Epay 是易支付适配器。
type Epay struct {
	Gateway string // 根地址，如 https://pay.example.com（不含 /submit.php）
	PID     string
	Key     string
	// PayMode：mapi（默认，服务端下单拿二维码 / 链接）| submit（生成 submit.php 跳转链接，不请求网关）
	PayMode    string
	MethodList []string
	RefundAPI  bool // 是否允许调用 act=refund
	// RefundOK：act=refund 表示成功的 code。各站不同：有的用 0，有的用 1；空 / auto = 自动判断，拿不准时按“结果不明”处理
	RefundOK string
	HTTP     *http.Client
}

func (e *Epay) Name() string { return "epay" }

func (e *Epay) Methods() []string { return e.MethodList }

func (e *Epay) NotifyAck(ok bool) string {
	if ok {
		return "success"
	}
	return "fail"
}

// NormalizeGateway 去掉末尾的 /、以及误填的 submit.php / mapi.php / api.php。
func NormalizeGateway(u string) string {
	u = strings.TrimSpace(u)
	for _, suf := range []string{"/submit.php", "/mapi.php", "/api.php"} {
		u = strings.TrimSuffix(u, suf)
	}
	return strings.TrimRight(u, "/")
}

// Sign 计算易支付 MD5 签名。
func Sign(params map[string]string, key string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if k == "sign" || k == "sign_type" || v == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(params[k])
	}
	b.WriteString(key)
	sum := md5.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// VerifySign 常量时间比较签名（大小写不敏感）。
func VerifySign(params map[string]string, key string) bool {
	got := strings.ToLower(strings.TrimSpace(params["sign"]))
	if got == "" || key == "" {
		return false
	}
	want := Sign(params, key)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

func (e *Epay) client() *http.Client {
	if e.HTTP != nil {
		return e.HTTP
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (e *Epay) signed(p map[string]string) url.Values {
	p["sign"] = Sign(p, e.Key)
	p["sign_type"] = "MD5"
	v := url.Values{}
	for k, x := range p {
		if x != "" || k == "sign" {
			v.Set(k, x)
		}
	}
	return v
}

func (e *Epay) payParams(req CreateRequest) map[string]string {
	return map[string]string{
		"pid": e.PID, "type": req.Method, "out_trade_no": req.OutTradeNo, "notify_url": req.NotifyURL, "return_url": req.ReturnURL,
		"name": clipName(req.Name), "money": FormatCents(req.AmountCent),
	}
}

// clipName 把商品名限制在 100 字以内、127 字节以内（部分站点会截断更长的名称），不切断汉字。
func clipName(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 100 {
		r = r[:100]
	}
	for len(string(r)) > 127 {
		r = r[:len(r)-1]
	}
	return string(r)
}

// webLink：网关返回的付款链接只接受 http(s)；scheme 链接只接受支付 App 的协议。其它内容（如 javascript:）一律丢弃。
func webLink(raw string, app bool) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https":
		if u.Host != "" {
			return u.String()
		}
	case "alipay", "alipays", "alipayqr", "weixin", "wxp", "mqqapi":
		if app {
			return strings.TrimSpace(raw)
		}
	}
	return ""
}

// CreateOrder 下单。
func (e *Epay) CreateOrder(ctx context.Context, req CreateRequest) (*CreateResult, error) {
	if e.PayMode == "submit" {
		v := e.signed(e.payParams(req))
		return &CreateResult{PayURL: NormalizeGateway(e.Gateway) + "/submit.php?" + v.Encode(), Mode: "submit"}, nil
	}
	p := e.payParams(req)
	p["clientip"] = req.ClientIP
	if p["clientip"] == "" {
		p["clientip"] = "127.0.0.1"
	}
	p["device"] = req.Device
	body := e.signed(p).Encode()
	hreq, err := http.NewRequestWithContext(ctx, http.MethodPost, NormalizeGateway(e.Gateway)+"/mapi.php", strings.NewReader(body))
	if err != nil {
		return nil, errors.New("网关地址不正确")
	}
	hreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	m, err := e.doJSON(hreq)
	if err != nil {
		return nil, err
	}
	if str(m["code"]) != "1" {
		return nil, fmt.Errorf("网关下单失败：%s", trunc(str(m["msg"]), 120))
	}
	r := &CreateResult{TradeNo: str(m["trade_no"]), PayURL: webLink(str(m["payurl"]), false), QRCode: str(m["qrcode"]), URLScheme: webLink(str(m["urlscheme"]), true), Mode: "mapi"}
	if r.PayURL == "" && r.QRCode == "" && r.URLScheme == "" {
		return nil, errors.New("网关没有返回支付链接或二维码")
	}
	return r, nil
}

// VerifyNotify 校验回调签名与基本字段。
func (e *Epay) VerifyNotify(params url.Values) (*Notify, error) {
	p := map[string]string{}
	for k, v := range params {
		if len(v) > 0 {
			p[k] = v[0]
		}
	}
	if !VerifySign(p, e.Key) {
		return nil, ErrBadSign
	}
	n := &Notify{PID: p["pid"], TradeNo: p["trade_no"], OutTradeNo: p["out_trade_no"], Type: p["type"], TradeStatus: p["trade_status"],
		Money: p["money"], Param: p["param"], AmountCent: -1, Safe: SafeParams(p)}
	if c, ok := ParseCents(p["money"]); ok {
		n.AmountCent = c
	}
	return n, nil
}

// SafeParams 去掉 sign / sign_type / key 一类字段（写事件表、审计用）。
func SafeParams(p map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range p {
		lk := strings.ToLower(k)
		if lk == "sign" || lk == "sign_type" || lk == "key" || strings.Contains(lk, "secret") {
			continue
		}
		out[k] = trunc(v, 300)
	}
	return out
}

func (e *Epay) apiURL(q url.Values) string {
	return NormalizeGateway(e.Gateway) + "/api.php?" + q.Encode()
}

// QueryOrder：api.php?act=order。
func (e *Epay) QueryOrder(ctx context.Context, outTradeNo string) (*QueryResult, error) {
	q := url.Values{"act": {"order"}, "pid": {e.PID}, "key": {e.Key}, "out_trade_no": {outTradeNo}}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, e.apiURL(q), nil)
	if err != nil {
		return nil, errors.New("网关地址不正确")
	}
	m, err := e.doJSON(hreq)
	if err != nil {
		return nil, err
	}
	raw := map[string]string{}
	for k, v := range m {
		raw[k] = str(v)
	}
	raw = SafeParams(raw)
	r := &QueryResult{Msg: trunc(str(m["msg"]), 120), Raw: raw, AmountCent: -1, RefundCent: -1}
	if str(m["code"]) != "1" {
		return r, nil // 订单不存在等：Found=false
	}
	if got := str(m["out_trade_no"]); got != "" && got != outTradeNo {
		return nil, errors.New("网关返回的是另一笔订单")
	}
	if got := str(m["pid"]); got != "" && got != e.PID {
		return nil, errors.New("网关返回的是另一个商户的订单")
	}
	r.Found = true
	r.Paid = str(m["status"]) == "1"
	r.Refunded = str(m["status"]) == "2"
	for _, k := range []string{"refundmoney", "refund_money"} {
		if c, ok := ParseCents(str(m[k])); ok {
			r.RefundCent = c
			break
		}
	}
	r.TradeNo, r.ApiTradeNo, r.Type, r.Money = str(m["trade_no"]), str(m["api_trade_no"]), str(m["type"]), str(m["money"])
	if c, ok := ParseCents(r.Money); ok {
		r.AmountCent = c
	}
	return r, nil
}

// RefundNo 是第 seq 次退款的单号（订单号 24 位，总长 ≤ 32）。
func RefundNo(outTradeNo string, seq int) string { return fmt.Sprintf("R%s%02d", outTradeNo, seq) }

type refundReply int

const (
	refundUnclear refundReply = iota
	refundDone
	refundRejected
)

var (
	refundBadWords  = []string{"失败", "错误", "不足", "不支持", "不存在", "未", "无法", "不能", "拒绝", "关闭", "异常", "fail", "error", "denied", "invalid", "not "}
	refundGoodWords = []string{"成功", "succ"}
)

// readRefundReply 判断退款接口的回答。只有明确的成功和明确的拒绝才下结论，其它都算结果不明：
// 把成功误判为失败会导致重复退款，宁可让管理员核对一次。
func readRefundReply(okCode, code, msg string) refundReply {
	low := strings.ToLower(msg)
	has := func(words []string) bool {
		for _, w := range words {
			if strings.Contains(low, w) {
				return true
			}
		}
		return false
	}
	bad, good := has(refundBadWords), has(refundGoodWords) || strings.TrimSpace(low) == "ok"
	switch {
	case code == "":
		return refundUnclear
	case strings.HasPrefix(code, "-"):
		if strings.TrimSpace(msg) != "" && !(good && !bad) {
			return refundRejected
		}
		return refundUnclear
	case bad:
		return refundUnclear
	case okCode == "0" || okCode == "1":
		if code == okCode {
			return refundDone
		}
		return refundUnclear
	case code == "1", code == "0" && good:
		return refundDone
	}
	return refundUnclear
}

// Refund：api.php?act=refund（POST）。需要商户在网关后台开通退款权限。
// out_refund_no 不在 V1 的约定里，多数站点会忽略它，不能靠它防止重复退款；所以这里只发一次，绝不重试。
func (e *Epay) Refund(ctx context.Context, req RefundRequest) error {
	if !e.RefundAPI {
		return ErrUnsupported
	}
	form := url.Values{"pid": {e.PID}, "key": {e.Key}, "out_trade_no": {req.OutTradeNo}, "money": {FormatCents(req.AmountCent)}, "out_refund_no": {req.RefundNo}}
	var connected atomic.Bool // 连上网关之后的任何失败都可能发生在网关处理退款之后
	tctx := httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }})
	hreq, err := http.NewRequestWithContext(tctx, http.MethodPost, NormalizeGateway(e.Gateway)+"/api.php?act=refund", strings.NewReader(form.Encode()))
	if err != nil {
		return errors.New("网关地址不正确")
	}
	hreq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	m, err := e.doJSON(hreq)
	why := ""
	if err != nil {
		if !connected.Load() {
			return err
		}
		why = err.Error()
	} else {
		code, msg := str(m["code"]), trunc(str(m["msg"]), 120)
		switch readRefundReply(e.RefundOK, code, msg) {
		case refundDone:
			return nil
		case refundRejected:
			return fmt.Errorf("网关拒绝退款：%s", msg)
		}
		why = fmt.Sprintf("网关的回答无法判断（code=%s，msg=%s）", trunc(code, 20), msg)
	}
	// 结果不明：查一次订单，只在网关记录的退款金额正好对得上时才认定成功
	if q, qerr := e.QueryOrder(ctx, req.OutTradeNo); qerr == nil && q.Found {
		if q.RefundCent >= 0 && q.RefundCent == req.BeforeCent+req.AmountCent {
			return nil
		}
		if q.RefundCent < 0 && q.Refunded && req.BeforeCent == 0 && q.AmountCent == req.AmountCent {
			return nil
		}
	}
	return fmt.Errorf("%w：%s", ErrRefundUnknown, why)
}

// Probe：api.php?act=query（商户信息）用于后台“测试连通”。
func (e *Epay) Probe(ctx context.Context) (*ProbeResult, error) {
	q := url.Values{"act": {"query"}, "pid": {e.PID}, "key": {e.Key}}
	hreq, err := http.NewRequestWithContext(ctx, http.MethodGet, e.apiURL(q), nil)
	if err != nil {
		return nil, errors.New("网关地址不正确")
	}
	m, err := e.doJSON(hreq)
	if err != nil {
		return nil, err
	}
	fields := map[string]string{}
	for _, k := range []string{"pid", "active", "money", "type", "orders", "order_today", "order_lastday", "settle_money"} {
		if v, ok := m[k]; ok {
			fields[k] = trunc(str(v), 60)
		}
	}
	return &ProbeResult{OK: str(m["code"]) == "1", Msg: trunc(str(m["msg"]), 120), Fields: fields}, nil
}

// doJSON 发请求并解析 JSON 对象；错误信息不含 URL。
func (e *Epay) doJSON(req *http.Request) (map[string]any, error) {
	c := *e.client()
	next := c.CheckRedirect
	c.CheckRedirect = func(r *http.Request, via []*http.Request) error {
		// 请求里有商户密钥：307 / 308 会把表单原样发给新地址，GET 跳转时 Referer 会带上含密钥的完整地址，所以换了主机一律不跟随
		if !strings.EqualFold(r.URL.Hostname(), via[0].URL.Hostname()) {
			return http.ErrUseLastResponse
		}
		if next != nil {
			return next(r, via)
		}
		return nil
	}
	resp, err := c.Do(req)
	if err != nil {
		return nil, cleanErr(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("网关返回 HTTP %d", resp.StatusCode)
	}
	b = bytes.TrimPrefix(bytes.TrimSpace(b), []byte{0xEF, 0xBB, 0xBF}) // 去掉 UTF-8 BOM
	var m map[string]any
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	if dec.Decode(&m) != nil {
		return nil, errors.New("网关返回的不是 JSON（请检查网关地址与协议版本）")
	}
	return m, nil
}

func str(v any) string {
	switch x := v.(type) {
	case nil:
		return ""
	case string:
		return x
	case json.Number:
		return x.String()
	case bool:
		if x {
			return "1"
		}
		return "0"
	default:
		return fmt.Sprint(x)
	}
}

func trunc(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}
