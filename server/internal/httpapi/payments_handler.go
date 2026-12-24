package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// 订单类型的扩展点：某一类商品（按 payment_orders.kind）由独立模块报价、发放和撤销，支付模块只负责收款、状态机、幂等和退款。
//
// 约定：
//   - Quote 在下单时调用，结果冻结在订单上；之后的收款、发放都只看冻结的内容，不再重新报价。
//   - Apply / Reverse 在支付模块的数据库事务里调用，只能使用传入的 tx，不得再向连接池要连接，也不得自行提交或回滚。
//   - 两者都以 OrderID 为准，重复调用必须得到同样的结果（不重复发放、不重复撤销）。
//   - 部分退款不调用 Reverse；累计退满时才调用一次。
//   - 支付模块在同一事务里先锁订单行，再锁用户；实现方随后才锁自己的表（如团队行），顺序不要反过来。

// 订单动作（payment_orders.action）。
const (
	orderActionNew      = "new"
	orderActionRenew    = "renew"
	orderActionAddSeats = "add_seats"
)

// orderCurrency：站内收款目前只有人民币。
const orderCurrency = "CNY"

// OrderQuoteIn 是报价请求。BuyerID 是登录用户，其余字段来自客户端，实现方必须自行校验归属与取值。
type OrderQuoteIn struct {
	BuyerID string
	PlanID  string
	TeamID  string
	Action  string // new | renew | add_seats
	Seats   int
	Input   json.RawMessage // 该类商品自己的附加参数
}

// OrderQuote 是冻结在订单上的报价。金额只能由服务端计算。
type OrderQuote struct {
	Currency       string // 空 = CNY；目前只接受 CNY
	AmountCents    int64
	UnitPriceCents int64
	Title          string
	PlanID         string
	TeamID         string // 必填：开通前团队已经存在，action=new 也要有
	Action         string
	Seats          int
	PeriodStart    *time.Time
	PeriodEnd      *time.Time
	Data           json.RawMessage // 实现方自用，原样存回
}

// FrozenOrder 是 Apply / Reverse 收到的订单：编号、实付与下单时冻结的报价。
type FrozenOrder struct {
	OrderID    string
	OutTradeNo string
	BuyerID    string
	PaidAt     time.Time
	PaidCents  int64
	OrderQuote
}

// OrderEffect 是发放 / 撤销的结果：Text 展示给用户和管理员，Ref 写入订单的 fulfill_ref。
type OrderEffect struct {
	Text     string
	TargetID string
	Ref      map[string]any
}

// OrderHold 是“不能自动处理、转人工”的原因（Apply 与 Reverse 都可以返回）。
// Apply 返回时：款已收到，订单记为 failed 并写明原因；Reverse 返回时：退款照常记账，订单标记为待人工处理。
// 其它错误按瞬时故障处理：事务回滚，由网关重试或对账任务再来一次。
type OrderHold string

func (h OrderHold) Error() string { return string(h) }

// OrderHandler 处理一类订单。
type OrderHandler interface {
	Quote(ctx context.Context, in OrderQuoteIn) (*OrderQuote, error)
	Apply(ctx context.Context, tx pgx.Tx, o FrozenOrder) (*OrderEffect, error)
	// Reverse 的 reason 是撤销原因（管理员填写的退款原因等），用于审计与展示。
	Reverse(ctx context.Context, tx pgx.Tx, o FrozenOrder, reason string) (*OrderEffect, error)
}

var orderHandlerMakers = map[string]func(*Server) OrderHandler{}

// registerOrderHandler 登记一类订单的处理模块，只应在 init 里调用；重复登记属于编程错误。
func registerOrderHandler(kind string, mk func(*Server) OrderHandler) {
	if _, dup := orderHandlerMakers[kind]; dup || kind == "" || mk == nil {
		panic("httpapi: 订单类型登记无效或重复：" + kind)
	}
	orderHandlerMakers[kind] = mk
}

func (s *Server) orderHandler(kind string) (OrderHandler, bool) {
	mk, ok := orderHandlerMakers[kind]
	if !ok {
		return nil, false
	}
	return mk(s), true
}

// check 校验报价能否冻结到订单上，并补上默认币种。
func (q *OrderQuote) check() error {
	if q.Currency == "" {
		q.Currency = orderCurrency
	}
	q.Currency = strings.ToUpper(q.Currency)
	switch {
	case q.Currency != orderCurrency:
		return fmt.Errorf("站内收款只支持 %s，不支持 %s", orderCurrency, q.Currency)
	case q.AmountCents <= 0 || q.AmountCents > maxPriceCents:
		return fmt.Errorf("报价金额超出范围：%d 分", q.AmountCents)
	case q.TeamID == "":
		return fmt.Errorf("报价缺少团队")
	case q.Action != orderActionNew && q.Action != orderActionRenew && q.Action != orderActionAddSeats:
		return fmt.Errorf("报价的动作无效：%s", q.Action)
	case q.Seats <= 0 || q.UnitPriceCents < 0:
		return fmt.Errorf("报价的席位数或单价无效")
	case q.Action == orderActionAddSeats && q.PeriodEnd == nil:
		return fmt.Errorf("增加席位的报价缺少到期时间")
	}
	return nil
}
