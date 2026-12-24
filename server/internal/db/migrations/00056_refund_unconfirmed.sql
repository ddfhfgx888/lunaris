-- +goose Up
-- 退款请求结果不明（超时、断线、进程中途退出）时，订单停在 refunding 并记下那次请求的金额与原因；
-- 管理员到网关核对后，才能标记完成或明确重发。
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS refund_try_cents bigint;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS refund_try_reason text;
ALTER TABLE payment_orders ADD COLUMN IF NOT EXISTS refund_unconfirmed_at timestamptz;

-- +goose Down
ALTER TABLE payment_orders DROP COLUMN IF EXISTS refund_unconfirmed_at;
ALTER TABLE payment_orders DROP COLUMN IF EXISTS refund_try_reason;
ALTER TABLE payment_orders DROP COLUMN IF EXISTS refund_try_cents;
