-- +goose Up
-- 收益统计与“展示价 = 官方价”（见 api/CHANGES.md §61）。只加列 / 表 / 索引，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义。
--  1) redeem_batches.paid_micro：每张码（每次兑换）的实收金额（微单位）。
--     NULL = 未填：额外用量积分码按面值计（实收 / 面值 = 1，不虚构收入）；套餐码视为未记录实收（按 0 计入充值总额）。
--  2) credit_ledger.batch_id：余额流水的来源兑换码批次（兑换充值 / 套餐发放），便于按批次折算；老流水按 ref_id（兑换码 id）回填。
--  3) channel_cost_prices：渠道上游的参考成本价（“同步上游价格”在不覆盖展示价时写这里），按 渠道 + 上游模型名（小写）存，
--     路由删改不影响它；只用于对账与收益页的成本估算，不参与扣费。
--  4) usage_records(created_at) 索引：收益页按时间段聚合。
ALTER TABLE redeem_batches ADD COLUMN IF NOT EXISTS paid_micro bigint;
ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_paid_check;
ALTER TABLE redeem_batches ADD CONSTRAINT redeem_batches_paid_check CHECK (paid_micro IS NULL OR paid_micro >= 0);

ALTER TABLE credit_ledger ADD COLUMN IF NOT EXISTS batch_id uuid;
UPDATE credit_ledger l SET batch_id = c.batch_id
  FROM redeem_codes c
 WHERE l.batch_id IS NULL AND l.reason = 'redeem' AND l.ref_type = 'code' AND l.ref_id = c.id::text;
CREATE INDEX IF NOT EXISTS credit_ledger_batch ON credit_ledger (batch_id) WHERE batch_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS channel_cost_prices (
  channel_id        uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  upstream_name     text NOT NULL,             -- 小写
  input_per_m       numeric NOT NULL DEFAULT 0, -- 币种单位 / 百万 tokens
  output_per_m      numeric NOT NULL DEFAULT 0,
  cache_read_per_m  numeric,
  cache_write_per_m numeric,
  unit_price        numeric,                    -- 图片按张
  source            text NOT NULL DEFAULT '',   -- newapi | oneapi | openrouter | actual
  synced_at         timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (channel_id, upstream_name)
);

CREATE INDEX IF NOT EXISTS usage_records_created ON usage_records (created_at);

-- 5) 美元汇率默认值由 7.2 改为 7：只改仍是旧默认 7.2 的设置，管理员改过的值不动（再次执行不会再改）。
--    汇率只用于美元价 → 本币价的换算（官方价覆盖、上游价格同步、上游实际花费折算），已有模型单价与已发生的扣费不变。
UPDATE settings SET value = jsonb_set(value, '{usdRate}', '7'::jsonb), updated_at = now()
 WHERE key = 'billing' AND jsonb_typeof(value->'usdRate') = 'number' AND (value->>'usdRate')::numeric = 7.2;
CREATE INDEX IF NOT EXISTS redemptions_time ON redemptions (redeemed_at);

-- +goose Down
DROP INDEX IF EXISTS redemptions_time;
DROP INDEX IF EXISTS usage_records_created;
DROP TABLE IF EXISTS channel_cost_prices;
DROP INDEX IF EXISTS credit_ledger_batch;
ALTER TABLE credit_ledger DROP COLUMN IF EXISTS batch_id;
ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_paid_check;
ALTER TABLE redeem_batches DROP COLUMN IF EXISTS paid_micro;
