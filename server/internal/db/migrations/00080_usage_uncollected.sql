-- +goose Up
-- 该扣但余额不够、没有收到的金额（微单位）。扣费时余额最低到 0，差额记在这里，不让余额变负，也不悄悄丢掉。
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS uncollected_micro bigint NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE usage_records DROP COLUMN IF EXISTS uncollected_micro;
