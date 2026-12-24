-- +goose Up
-- 外部收款 / 发卡对接：每笔外部订单一行，保证只发一次，并支持待处理、退款和拒付。

CREATE TABLE IF NOT EXISTS integration_orders (
  id                uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  integration_id    uuid NOT NULL REFERENCES payment_integrations(id) ON DELETE CASCADE,
  external_order_id text NOT NULL,
  payment_ref       text NOT NULL DEFAULT '',     -- 网关的付款编号（Stripe payment_intent），退款 / 争议事件靠它找到订单
  dedup_key         text NOT NULL DEFAULT '',     -- 码支付：签名本身
  state             text NOT NULL CHECK (state IN ('pending_review','fulfilled','refunded','revoked','dismissed')),
  review_reason     text NOT NULL DEFAULT '',     -- 需要管理员处理的原因，空 = 不需要
  sku               text NOT NULL DEFAULT '',
  product_id        text NOT NULL DEFAULT '',
  quantity          int NOT NULL DEFAULT 1,
  currency          text NOT NULL DEFAULT '',
  total_minor       bigint NOT NULL DEFAULT 0,    -- 实付（含税），币种最小单位
  refunded_minor    bigint NOT NULL DEFAULT 0,
  paid_micro        bigint,                       -- 折算成平台币种的实收，收益统计用；算不出来为空
  email             text NOT NULL DEFAULT '',
  user_id           uuid REFERENCES users(id) ON DELETE SET NULL,
  batch_id          uuid,
  subscription_id   uuid,                         -- 直接开通的套餐
  codes_enc         bytea,                        -- 签发的兑换码（加密），重复回调与管理员查看时解密
  effect            text NOT NULL DEFAULT '',
  source            text NOT NULL DEFAULT 'webhook' CHECK (source IN ('webhook','pull')),
  mail_tries        int NOT NULL DEFAULT 0,
  mailed_at         timestamptz,
  fulfilled_at      timestamptz,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (integration_id, external_order_id)
);
CREATE UNIQUE INDEX IF NOT EXISTS integration_orders_pay ON integration_orders (integration_id, payment_ref) WHERE payment_ref <> '';
CREATE UNIQUE INDEX IF NOT EXISTS integration_orders_dedup ON integration_orders (integration_id, dedup_key) WHERE dedup_key <> '';
CREATE INDEX IF NOT EXISTS integration_orders_review ON integration_orders (created_at DESC) WHERE review_reason <> '';

-- 退款与争议：可能先于付款通知到达，所以按外部编号保存，不要求订单已存在。amount_minor 是这个 ref 的累计金额。
CREATE TABLE IF NOT EXISTS integration_refunds (
  integration_id    uuid NOT NULL REFERENCES payment_integrations(id) ON DELETE CASCADE,
  external_order_id text NOT NULL DEFAULT '',
  payment_ref       text NOT NULL DEFAULT '',
  ref               text NOT NULL,
  amount_minor      bigint NOT NULL DEFAULT 0,
  whole             boolean NOT NULL DEFAULT false,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (integration_id, external_order_id, payment_ref, ref)
);

ALTER TABLE payment_integrations ADD COLUMN IF NOT EXISTS last_pull_at timestamptz;
ALTER TABLE payment_integrations ADD COLUMN IF NOT EXISTS pull_fails int NOT NULL DEFAULT 0;
-- 补查只看这个时间之后的订单：升级前、或建立对接之前的订单不会被补发
ALTER TABLE payment_integrations ADD COLUMN IF NOT EXISTS pull_from timestamptz NOT NULL DEFAULT now();

-- 已经发过货的外部订单：升级后网关重发或补查时不能再发一次。以前 Stripe 记的是事件编号，这里换成会话编号。
INSERT INTO integration_orders (integration_id, external_order_id, state, effect, fulfilled_at, created_at)
SELECT integration_id,
       COALESCE(NULLIF(CASE WHEN external_order_id LIKE 'evt\_%' THEN payload #>> '{data,object,id}' END, ''), external_order_id),
       'fulfilled', '升级前已发放', created_at, created_at
FROM integration_events WHERE status = 'fulfilled' AND external_order_id <> '' AND integration_id IS NOT NULL
ON CONFLICT DO NOTHING;
-- 以前发卡平台和自定义回调可以直接在请求头里传密钥：已有的对接保持可用，新建的默认关闭
UPDATE payment_integrations SET config = config || '{"allowPlainSecret":true}'::jsonb
WHERE kind IN ('card_dujiaoka','card_acg','card_generic','custom_webhook');

-- +goose Down
ALTER TABLE payment_integrations DROP COLUMN IF EXISTS pull_from, DROP COLUMN IF EXISTS pull_fails, DROP COLUMN IF EXISTS last_pull_at;
DROP TABLE IF EXISTS integration_refunds;
DROP TABLE IF EXISTS integration_orders;