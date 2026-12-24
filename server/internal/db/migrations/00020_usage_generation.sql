-- +goose Up
-- 用量记录关联生成任务：上游实际花费补正后，同步更新生成记录上显示的费用。
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS generation_id uuid;
CREATE INDEX IF NOT EXISTS usage_records_generation_idx ON usage_records (generation_id) WHERE generation_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS usage_records_generation_idx;
ALTER TABLE usage_records DROP COLUMN IF EXISTS generation_id;
