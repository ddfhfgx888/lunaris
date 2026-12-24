-- +goose Up
-- 上游实际花费：每条用量记录可记下走的渠道、上游请求 ID，并在从上游日志拉到实际花费后回填。
-- 全部 IF NOT EXISTS，重复执行无副作用。
ALTER TABLE usage_records
  ADD COLUMN IF NOT EXISTS channel_id           uuid,                          -- 实际服务这次请求的渠道（没有记录的路径为 NULL）
  ADD COLUMN IF NOT EXISTS upstream_model       text    NOT NULL DEFAULT '',   -- 路由使用的上游模型名
  ADD COLUMN IF NOT EXISTS upstream_request_id  text    NOT NULL DEFAULT '',   -- 响应头里的请求 ID；多轮调用用 , 分隔，同一轮的多个候选 ID 用 | 分隔
  ADD COLUMN IF NOT EXISTS upstream_cost_micro  bigint,                        -- 上游实际花费（折成本币种，微单位，未乘 markup）；NULL = 还没匹配到
  ADD COLUMN IF NOT EXISTS upstream_match       text    NOT NULL DEFAULT '',   -- '' | exact | approx
  ADD COLUMN IF NOT EXISTS upstream_group_ratio numeric,                       -- 上游日志里的分组倍率（按 token 计价时）
  ADD COLUMN IF NOT EXISTS upstream_matched_at  timestamptz,
  ADD COLUMN IF NOT EXISTS list_cost_micro      bigint,                        -- 请求结束时按公示价算的费用（补正前），NULL = 旧记录，等同 cost_micro
  ADD COLUMN IF NOT EXISTS charged_micro        bigint  NOT NULL DEFAULT 0,    -- 这条记录实际从余额扣掉的金额（窗口内只记用量时为 0）
  ADD COLUMN IF NOT EXISTS true_up_micro        bigint  NOT NULL DEFAULT 0,    -- 补正差额（正 = 补收，负 = 退还）
  ADD COLUMN IF NOT EXISTS true_up_at           timestamptz;
CREATE INDEX IF NOT EXISTS usage_up_pending ON usage_records (channel_id, created_at) WHERE channel_id IS NOT NULL AND upstream_cost_micro IS NULL;
CREATE INDEX IF NOT EXISTS usage_up_matched ON usage_records (channel_id, created_at) WHERE upstream_cost_micro IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS usage_up_matched;
DROP INDEX IF EXISTS usage_up_pending;
ALTER TABLE usage_records
  DROP COLUMN IF EXISTS channel_id, DROP COLUMN IF EXISTS upstream_model, DROP COLUMN IF EXISTS upstream_request_id,
  DROP COLUMN IF EXISTS upstream_cost_micro, DROP COLUMN IF EXISTS upstream_match, DROP COLUMN IF EXISTS upstream_group_ratio,
  DROP COLUMN IF EXISTS upstream_matched_at, DROP COLUMN IF EXISTS list_cost_micro, DROP COLUMN IF EXISTS charged_micro,
  DROP COLUMN IF EXISTS true_up_micro, DROP COLUMN IF EXISTS true_up_at;
