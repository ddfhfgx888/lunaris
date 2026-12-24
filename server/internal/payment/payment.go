// Package payment 是在线支付的网关适配层：Provider 接口 + 易支付（Epay V1 / MD5）实现。
//
// 这里只负责“和网关说话”（签名、下单、验签、查单、退款），不碰数据库；订单状态机、幂等与发放在 httpapi/payments*.go。
// 金额一律用整数“分”（人民币）。商户密钥只在内存里使用：不进日志、不进错误信息（net/url 的错误会带完整 URL，这里统一剥掉）。
package payment

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
)

// 支付方式
const (
	MethodAlipay = "alipay"
	MethodWxpay  = "wxpay"
)

var (
	// ErrUnsupported：该网关 / 配置不支持此操作（如未开启退款接口）。
	ErrUnsupported = errors.New("网关不支持此操作")
	// ErrBadSign：验签失败。
	ErrBadSign = errors.New("签名校验失败")
)

// CreateRequest 是下单参数。金额取自服务端价目表，Name 只用商品名。
type CreateRequest struct {
	OutTradeNo string
	Method     string // alipay | wxpay
	Name       string
	AmountCent int64
	NotifyURL  string
	ReturnURL  string
	ClientIP   string
	Device     string // pc | mobile（mapi 的 device 参数；空 = 不传）
}

// CreateResult：三选一或多个（二维码内容 / 跳转链接 / 唤起 App 的 scheme）。
type CreateResult struct {
	TradeNo   string // 网关单号（mapi 返回；submit 跳转模式下为空）
	PayURL    string
	QRCode    string
	URLScheme string
	Mode      string // mapi | submit
}

// Notify 是验签通过后的异步通知。
type Notify struct {
	PID         string
	TradeNo     string
	OutTradeNo  string
	Type        string
	TradeStatus string
	Money       string
	AmountCent  int64 // Money 解析为分；解析失败为 -1
	Param       string
	// Safe：去掉 sign / sign_type 后的全部参数（写事件表用）
	Safe map[string]string
}

// Success：trade_status = TRADE_SUCCESS。
func (n *Notify) Success() bool { return n.TradeStatus == "TRADE_SUCCESS" }

// QueryResult 是主动查单结果。
type QueryResult struct {
	Found      bool
	Paid       bool
	TradeNo    string
	ApiTradeNo string
	Type       string
	Money      string
	AmountCent int64
	// RefundCent：网关记录的累计退款金额（refundmoney）；网关没有返回这个字段时为 -1
	RefundCent int64
	Refunded   bool // 网关订单状态是“已退款”
	Msg        string
	Raw        map[string]string // 脱敏后的响应字段
}

// RefundRequest 是一次退款。RefundNo 每次退款不同，重新发送同一次退款时不变。
type RefundRequest struct {
	OutTradeNo string
	RefundNo   string
	AmountCent int64
	// BeforeCent：这次之前已经退成功的累计金额，用来从查单结果判断这次是否已退
	BeforeCent int64
}

// ErrRefundUnknown：退款请求可能已被网关处理，但没有得到明确结果。
var ErrRefundUnknown = errors.New("退款结果不明")

// ProbeResult 是“测试连通”的结果（不含密钥）。
type ProbeResult struct {
	OK     bool
	Msg    string
	Fields map[string]string // 网关返回的商户信息（已过滤掉 key 一类字段）
}

// Provider 是支付网关适配器。
type Provider interface {
	Name() string
	Methods() []string
	CreateOrder(ctx context.Context, req CreateRequest) (*CreateResult, error)
	// VerifyNotify 校验回调参数（GET query 与 POST form 合并后的值）。验签失败返回 ErrBadSign。
	VerifyNotify(params url.Values) (*Notify, error)
	QueryOrder(ctx context.Context, outTradeNo string) (*QueryResult, error)
	// Refund 可选：不支持返回 ErrUnsupported。请求可能已经到达网关、但结果不明（超时、断线、非 2xx、无法识别的响应）时返回
	// 包着 ErrRefundUnknown 的错误：调用方不得自动重发，要先到网关核对。其他错误表示网关没有收到请求或明确拒绝。
	// 易支付 V1 没有约定退款单号和退款查询：不能假设网关会去重。
	Refund(ctx context.Context, req RefundRequest) error
	Probe(ctx context.Context) (*ProbeResult, error)
	// NotifyAck 返回回调的响应体（epay：success / fail）。
	NotifyAck(ok bool) string
}

// FormatCents 把分格式化为“元”，固定两位小数（易支付 money 参数）。
func FormatCents(c int64) string {
	neg := c < 0
	if neg {
		c = -c
	}
	s := fmt.Sprintf("%d.%02d", c/100, c%100)
	if neg {
		s = "-" + s
	}
	return s
}

// ParseCents 把“元”字符串精确解析为分（十进制解析，不经过浮点）。超过两位小数且非 0 的视为非法。
func ParseCents(s string) (int64, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "+") {
		return 0, false
	}
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" {
		whole = "0"
	}
	for _, r := range whole + frac {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	if len(frac) > 2 {
		if strings.Trim(frac[2:], "0") != "" {
			return 0, false
		}
		frac = frac[:2]
	}
	for len(frac) < 2 {
		frac += "0"
	}
	if len(whole) > 12 {
		return 0, false
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, false
	}
	f, _ := strconv.ParseInt(frac, 10, 64)
	return w*100 + f, true
}

// cleanErr 去掉 *url.Error 里的完整 URL（查单 / 退款请求的 URL 里带商户密钥）。
func cleanErr(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return errors.New("连接网关超时")
		}
		return fmt.Errorf("连接网关失败：%v", ue.Err)
	}
	return err
}
