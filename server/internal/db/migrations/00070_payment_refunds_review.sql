-- +goose Up
-- 支付审计修复：订单的冻结报价、待人工处理原因、逐笔退款记录。
-- 金额仍是人民币“分”，额度是平台币种微单位。

ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS target_type text NOT NULL DEFAULT 'user' CHECK (target_type IN ('user','team'));
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS target_id uuid;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS action text NOT NULL DEFAULT '' CHECK (action IN ('','new','renew','add_seats'));
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS seats int;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS unit_price_cents bigint;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS period_start timestamptz;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS period_end timestamptz;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS quote jsonb;                -- 下单时冻结的完整报价（其它模块处理的订单类型）
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS review_reason text;         -- 需要管理员处理的原因；处理后清空
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS review_at timestamptz;
CREATE INDEX IF NOT EXISTS payment_orders_review ON payment_orders (review_at) WHERE review_reason IS NOT NULL;
CREATE INDEX IF NOT EXISTS payment_orders_item_pending ON payment_orders (item_id, expires_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS subscriptions_order ON subscriptions (order_id) WHERE order_id IS NOT NULL;

-- 每次退款一行，各有自己的退款单号；只有重新发送同一次退款时才沿用原单号。
CREATE TABLE IF NOT EXISTS payment_refunds (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  order_id        uuid NOT NULL REFERENCES payment_orders(id) ON DELETE CASCADE,
  seq             int NOT NULL CHECK (seq > 0),
  refund_no       text NOT NULL UNIQUE,
  amount_cents    bigint NOT NULL CHECK (amount_cents > 0),
  reason          text NOT NULL DEFAULT '',
  via             text NOT NULL CHECK (via IN ('gateway','manual')),
  status          text NOT NULL CHECK (status IN ('pending','unconfirmed','succeeded','failed')),
  prev_status     text NOT NULL DEFAULT 'paid',       -- 网关拒绝时订单回到的状态
  end_plan        boolean NOT NULL DEFAULT false,     -- 部分退款时是否同时结束套餐
  reclaimed_micro bigint NOT NULL DEFAULT 0,          -- 实际收回的额度
  shortfall_micro bigint NOT NULL DEFAULT 0,          -- 应收回但已被用掉的额度
  error           text NOT NULL DEFAULT '',
  actor_id        uuid,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now(),
  UNIQUE (order_id, seq)
);
-- 同一订单同一时刻只能有一笔没有结果的退款
CREATE UNIQUE INDEX IF NOT EXISTS payment_refunds_open ON payment_refunds (order_id) WHERE status IN ('pending','unconfirmed');

-- 旧数据：以前每单最多退一次，单号都是 R + 订单号
INSERT INTO payment_refunds (order_id, seq, refund_no, amount_cents, reason, via, status, created_at, updated_at)
SELECT id, 1, 'R' || out_trade_no, refund_cents, COALESCE(refund_reason,''), 'manual', 'succeeded', COALESCE(refunded_at, updated_at), COALESCE(refunded_at, updated_at)
FROM payment_orders WHERE refund_cents > 0 AND status = 'refunded';
INSERT INTO payment_refunds (order_id, seq, refund_no, amount_cents, reason, via, status, prev_status, created_at, updated_at)
SELECT id, 1, 'R' || out_trade_no, COALESCE(refund_try_cents, paid_cents - refund_cents), COALESCE(refund_try_reason,''), 'gateway', 'unconfirmed',
       CASE WHEN fulfilled_at IS NULL THEN 'failed' ELSE 'paid' END, updated_at, updated_at
FROM payment_orders WHERE status = 'refunding' AND COALESCE(refund_try_cents, paid_cents - refund_cents) > 0;
UPDATE payment_orders SET refund_unconfirmed_at = COALESCE(refund_unconfirmed_at, updated_at) WHERE status = 'refunding';
-- 以前部分退款也会记成“已退款”，剩余金额无法再退：改回可继续退款的状态
UPDATE payment_orders SET status = CASE WHEN fulfilled_at IS NULL THEN 'failed' ELSE 'paid' END
WHERE status = 'refunded' AND refund_cents < COALESCE(paid_cents, 0);

-- +goose Down
UPDATE payment_orders SET status = 'refunded' WHERE refund_cents > 0 AND status IN ('paid','failed');
DROP TABLE IF EXISTS payment_refunds;
DROP INDEX IF EXISTS subscriptions_order;
DROP INDEX IF EXISTS payment_orders_item_pending;
DROP INDEX IF EXISTS payment_orders_review;
ALTER TABLE payment_orders DROP COLUMN IF EXISTS review_at, DROP COLUMN IF EXISTS review_reason, DROP COLUMN IF EXISTS quote,
  DROP COLUMN IF EXISTS period_end, DROP COLUMN IF EXISTS period_start, DROP COLUMN IF EXISTS unit_price_cents, DROP COLUMN IF EXISTS seats,
  DROP COLUMN IF EXISTS action, DROP COLUMN IF EXISTS target_id, DROP COLUMN IF EXISTS target_type;