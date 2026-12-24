-- +goose Up
-- 白标品牌资源（Logo / 深色 Logo / Favicon）、套餐参考月价、发卡网站与聚合支付扩展对接。
-- 只加表 / 加列 / 加索引，全部 IF NOT EXISTS，重复执行安全。

-- 1. 套餐参考月价（人民币分 / 平台币种分）：用于“套餐价格 vs 实际模型成本”盈亏分析；0 时自动回退价目表里的月价。
ALTER TABLE plans ADD COLUMN IF NOT EXISTS monthly_price_cents bigint NOT NULL DEFAULT 0;

-- 2. 白标品牌静态资源（支持后台直接上传 PNG / SVG / ICO / WebP，公开长缓存读取）
CREATE TABLE IF NOT EXISTS brand_assets (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind       text NOT NULL CHECK (kind IN ('logo','logo_dark','favicon','apple_touch_icon','og_image')),
  mime       text NOT NULL,
  filename   text NOT NULL DEFAULT '',
  data       bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS brand_assets_kind ON brand_assets (kind, created_at DESC);

-- 3. 发卡网站 & 聚合支付对接配置（密钥使用 Vault 加密存储，只写不读）
CREATE TABLE IF NOT EXISTS payment_integrations (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind               text NOT NULL CHECK (kind IN ('epay','codepay','stripe','lemonsqueezy','paddle','card_dujiaoka','card_acg','card_generic','custom_webhook')),
  category           text NOT NULL CHECK (category IN ('card_platform','payment_aggregator')),
  name               text NOT NULL,
  enabled            boolean NOT NULL DEFAULT false,
  endpoint_url       text NOT NULL DEFAULT '',
  merchant_id        text NOT NULL DEFAULT '',
  secret_enc         bytea,
  webhook_secret_enc bytea,
  fulfill_mode       text NOT NULL DEFAULT 'issue_code' CHECK (fulfill_mode IN ('issue_code','credit_user')),
  config             jsonb NOT NULL DEFAULT '{}',
  sku_map            jsonb NOT NULL DEFAULT '[]',
  last_event_at      timestamptz,
  last_status        text NOT NULL DEFAULT '',
  created_at         timestamptz NOT NULL DEFAULT now(),
  updated_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS payment_integrations_cat ON payment_integrations (category, created_at DESC);

-- 4. 外部发卡 / 聚合支付回调事件日志（含幂等去重索引）
CREATE TABLE IF NOT EXISTS integration_events (
  id                bigserial PRIMARY KEY,
  integration_id    uuid REFERENCES payment_integrations(id) ON DELETE CASCADE,
  external_order_id text NOT NULL DEFAULT '',
  event_type        text NOT NULL DEFAULT 'webhook',
  status            text NOT NULL DEFAULT 'received',
  verified          boolean NOT NULL DEFAULT false,
  remote_ip         text NOT NULL DEFAULT '',
  payload           jsonb NOT NULL DEFAULT '{}',
  response          jsonb NOT NULL DEFAULT '{}',
  result            text NOT NULL DEFAULT '',
  created_at        timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS integration_events_idem
  ON integration_events (integration_id, external_order_id)
  WHERE external_order_id <> '' AND status = 'fulfilled';
CREATE INDEX IF NOT EXISTS integration_events_int
  ON integration_events (integration_id, id DESC);

-- +goose Down
