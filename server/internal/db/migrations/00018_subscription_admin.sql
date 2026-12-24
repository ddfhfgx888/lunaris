-- +goose Up
-- 管理员手动指定 / 取消订阅：备注与取消时间（取消 / 被更换的订阅会把 ends_at 提前到当时，并记下 canceled_at，便于区分“到期”和“取消”）。
ALTER TABLE subscriptions
  ADD COLUMN note        text NOT NULL DEFAULT '',
  ADD COLUMN canceled_at timestamptz;
CREATE INDEX subscriptions_plan ON subscriptions (plan_id, ends_at DESC);

-- +goose Down
DROP INDEX subscriptions_plan;
ALTER TABLE subscriptions DROP COLUMN note, DROP COLUMN canceled_at;
