-- +goose Up
-- 计费口径从“积分”改为“按消耗金额”：金额一律用微单位整数（1e-6 个币种单位）存储，旧积分列保留并由金额派生。
-- 换算系数 creditValue 取默认 0.01（1 积分 = 0.01 个币种单位 = 10000 微单位）。

-- 平台计费设置
INSERT INTO settings (key, value) VALUES ('billing', '{"currency":"CNY","symbol":"¥","creditValue":0.01,"usdRate":7.2}')
ON CONFLICT (key) DO NOTHING;

-- 模型单价：币种单位 / 每百万 tokens；缓存价为空表示按输入价计
ALTER TABLE models
  ADD COLUMN price_input_per_m       numeric(20,6) NOT NULL DEFAULT 0,
  ADD COLUMN price_output_per_m      numeric(20,6) NOT NULL DEFAULT 0,
  ADD COLUMN price_cache_read_per_m  numeric(20,6),
  ADD COLUMN price_cache_write_per_m numeric(20,6),
  ADD COLUMN price_per_call          numeric(20,6) NOT NULL DEFAULT 0;   -- 听写 / 朗读按次计价（币种单位 / 次）

ALTER TABLE credit_accounts ADD COLUMN balance_micro bigint NOT NULL DEFAULT 0;
ALTER TABLE credit_ledger ADD COLUMN delta_micro bigint NOT NULL DEFAULT 0, ADD COLUMN balance_after_micro bigint NOT NULL DEFAULT 0;
ALTER TABLE plans ADD COLUMN quota_micro bigint NOT NULL DEFAULT 0;
ALTER TABLE redeem_batches ADD COLUMN amount_micro bigint NOT NULL DEFAULT 0;
ALTER TABLE usage_records
  ADD COLUMN cached_input_tokens int NOT NULL DEFAULT 0,
  ADD COLUMN cache_write_tokens  int NOT NULL DEFAULT 0,
  ADD COLUMN cost_micro          bigint NOT NULL DEFAULT 0;
ALTER TABLE generations ADD COLUMN cost_micro bigint NOT NULL DEFAULT 0;
CREATE INDEX usage_created ON usage_records (created_at DESC);

-- 上游同步（One API / New API）
ALTER TABLE channels
  ADD COLUMN upstream_type      text  NOT NULL DEFAULT 'openai' CHECK (upstream_type IN ('openai','newapi','oneapi')),
  ADD COLUMN upstream_token_enc bytea,
  ADD COLUMN upstream_user_id   text  NOT NULL DEFAULT '',
  ADD COLUMN sync_settings      jsonb NOT NULL DEFAULT '{}',
  ADD COLUMN upstream_balance   jsonb;

-- @convert-begin
-- 以下语句把旧的“积分”数据换算成金额（creditValue = 0.01，1 积分 = 10000 微单位）。
UPDATE models SET
  price_input_per_m  = round(input_price  * 1000 * 0.01, 6),
  price_output_per_m = round(output_price * 1000 * 0.01, 6);
UPDATE models SET price_per_call = round(input_price * 0.01, 6)
  WHERE capabilities && ARRAY['transcription','tts']::text[];
UPDATE models SET media = jsonb_set(media, '{unitPrice}', to_jsonb(round((media->>'unitPrice')::numeric * 0.01, 6)))
  WHERE media IS NOT NULL AND media ? 'unitPrice' AND jsonb_typeof(media->'unitPrice') = 'number';
UPDATE credit_accounts SET balance_micro = balance * 10000;
UPDATE credit_ledger SET delta_micro = delta * 10000, balance_after_micro = balance_after * 10000;
UPDATE plans SET quota_micro = credits_per_cycle * 10000;
UPDATE redeem_batches SET amount_micro = credits * 10000;
UPDATE usage_records SET cost_micro = credits * 10000;
UPDATE generations SET cost_micro = credits * 10000;
-- @convert-end

-- +goose Down
DROP INDEX usage_created;
ALTER TABLE channels DROP COLUMN upstream_type, DROP COLUMN upstream_token_enc, DROP COLUMN upstream_user_id, DROP COLUMN sync_settings, DROP COLUMN upstream_balance;
ALTER TABLE generations DROP COLUMN cost_micro;
ALTER TABLE usage_records DROP COLUMN cached_input_tokens, DROP COLUMN cache_write_tokens, DROP COLUMN cost_micro;
ALTER TABLE redeem_batches DROP COLUMN amount_micro;
ALTER TABLE plans DROP COLUMN quota_micro;
ALTER TABLE credit_ledger DROP COLUMN delta_micro, DROP COLUMN balance_after_micro;
ALTER TABLE credit_accounts DROP COLUMN balance_micro;
ALTER TABLE models DROP COLUMN price_input_per_m, DROP COLUMN price_output_per_m, DROP COLUMN price_cache_read_per_m, DROP COLUMN price_cache_write_per_m, DROP COLUMN price_per_call;
DELETE FROM settings WHERE key='billing';
