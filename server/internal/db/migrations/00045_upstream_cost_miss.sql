-- +goose Up
-- 上游真实耗费覆盖率：每条用量记录记下“为什么还没拿到实际花费”与最近一次尝试的时间（见 api/CHANGES.md 第 77 节）。
-- 只加列 / 加索引，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义；旧记录 upstream_miss 为空串（= 尚未尝试 / 未知）。
ALTER TABLE usage_records
  ADD COLUMN IF NOT EXISTS upstream_miss       text NOT NULL DEFAULT '', -- 未拿到实际花费的原因代码（no_channel / local / mixed_channels / no_logs / id_not_found / ambiguous / or_lookup_failed …）；匹配成功后清空
  ADD COLUMN IF NOT EXISTS upstream_checked_at timestamptz;               -- 最近一次尝试读取实际花费的时间（日志匹配 / OpenRouter generation 查询）

-- +goose Down
ALTER TABLE usage_records DROP COLUMN IF EXISTS upstream_checked_at;
ALTER TABLE usage_records DROP COLUMN IF EXISTS upstream_miss;
