-- +goose Up
-- 在线支付（易支付 Epay）：支付渠道、价目表、订单、回调 / 查单 / 退款事件。见 api/CHANGES.md 第 71 节。
-- 金额：订单一律用人民币“分”（整数）；发放的额度仍是平台币种的微单位（face_micro / bonus_micro）。
-- 只加表 / 加列 / 加索引，全部 IF NOT EXISTS，重复执行安全。

-- 支付渠道（后台配置；商户密钥 Vault 加密后 base64 存 key_enc，只写不读）
CREATE TABLE IF NOT EXISTS payment_channels (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  provider     text NOT NULL DEFAULT 'epay' CHECK (provider IN ('epay')),
  name         text NOT NULL,
  gateway_url  text NOT NULL DEFAULT '',          -- 网关根地址（https://pay.example.com/），下单 / 查单路径由适配器拼接
  pid          text NOT NULL DEFAULT '',          -- 商户号
  key_enc      text NOT NULL DEFAULT '',          -- 商户密钥（Vault 加密，只写不读）
  sign_type    text NOT NULL DEFAULT 'MD5',
  methods      text[] NOT NULL DEFAULT '{alipay,wxpay}',   -- 本渠道开放的支付方式
  enabled      boolean NOT NULL DEFAULT false,
  options      jsonb NOT NULL DEFAULT '{}',       -- {protocol:"v1", payMode:"mapi"|"submit", verifyByQuery, refundApi, notifyIpAllow:[]}
  fee_note     text NOT NULL DEFAULT '',          -- 手续费率备注（仅展示）
  sort         int NOT NULL DEFAULT 0,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);

-- 价目表（可购买的商品）
CREATE TABLE IF NOT EXISTS price_items (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  kind             text NOT NULL CHECK (kind IN ('plan_subscription','credits_pack','reset_card')),
  name             text NOT NULL,
  description      text NOT NULL DEFAULT '',
  plan_id          uuid REFERENCES plans(id) ON DELETE SET NULL,   -- plan_subscription
  plan_days        int NOT NULL DEFAULT 0,
  face_micro       bigint NOT NULL DEFAULT 0,      -- credits_pack：面额（官方额度，平台币种微单位）
  bonus_micro      bigint NOT NULL DEFAULT 0,      -- 赠送额度（credits_pack / plan_subscription 附赠积分）
  price_cents      bigint NOT NULL CHECK (price_cents > 0),        -- 售价（人民币分）
  list_price_cents bigint,                          -- 划线原价（展示用）
  first_price_cents bigint,                         -- 首单价（该用户第一次买这个商品时的价格，可空）
  per_user_limit   int NOT NULL DEFAULT 0,          -- 每人限购次数，0 = 不限
  stock            int,                             -- 剩余库存，空 = 不限
  reset_max_per_7d int NOT NULL DEFAULT 0,          -- reset_card：每人每 7 天最多买几张，0 = 不限
  enabled          boolean NOT NULL DEFAULT true,
  sort             int NOT NULL DEFAULT 0,
  is_sample        boolean NOT NULL DEFAULT false,  -- 由“一键创建示例价目”生成（价格为占位，需主人修改）
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);

-- 订单
CREATE TABLE IF NOT EXISTS payment_orders (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  out_trade_no     text NOT NULL UNIQUE,
  user_id          uuid REFERENCES users(id) ON DELETE SET NULL,
  org_id           uuid,
  item_id          uuid REFERENCES price_items(id) ON DELETE SET NULL,
  item_snapshot    jsonb NOT NULL,
  kind             text NOT NULL DEFAULT '',        -- 下单时的商品类型（冗余，便于统计）
  face_micro       bigint NOT NULL DEFAULT 0,       -- 下单时的面额 / 赠送（冗余，便于收益页按面值折算）
  bonus_micro      bigint NOT NULL DEFAULT 0,
  return_to        text NOT NULL DEFAULT '',        -- 支付完成后浏览器回到的页面（同站相对路径）
  channel_id       uuid REFERENCES payment_channels(id) ON DELETE SET NULL,
  method           text NOT NULL CHECK (method IN ('alipay','wxpay')),
  amount_cents     bigint NOT NULL CHECK (amount_cents > 0),
  paid_cents       bigint,
  status           text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','paid','closed','refunding','refunded','failed')),
  gateway_trade_no text,
  api_trade_no     text,
  pay_url          text,
  qrcode           text,
  urlscheme        text,
  client           text NOT NULL DEFAULT '',
  client_ip        text NOT NULL DEFAULT '',
  device           text NOT NULL DEFAULT '',
  late             boolean NOT NULL DEFAULT false,  -- 关闭 / 过期后才收到的支付（照常发放并告警）
  fail_reason      text,
  fulfilled_at     timestamptz,
  fulfill_ref      jsonb,
  refund_cents     bigint NOT NULL DEFAULT 0,
  refund_reason    text,
  refunded_at      timestamptz,
  expires_at       timestamptz NOT NULL,
  paid_at          timestamptz,
  closed_at        timestamptz,
  last_query_at    timestamptz,
  final_check_at   timestamptz,                     -- 已关闭订单的每日补查时间
  created_at       timestamptz NOT NULL DEFAULT now(),
  updated_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS payment_orders_user ON payment_orders (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS payment_orders_pending ON payment_orders (created_at) WHERE status = 'pending';
CREATE INDEX IF NOT EXISTS payment_orders_status ON payment_orders (status, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS payment_orders_gw ON payment_orders (channel_id, gateway_trade_no) WHERE gateway_trade_no IS NOT NULL;

-- 回调 / 查单 / 退款 / 管理操作的原始事件（已脱敏：不含 sign、密钥）。dedup_key 唯一，用于回调幂等。
CREATE TABLE IF NOT EXISTS payment_events (
  id          bigserial PRIMARY KEY,
  order_id    uuid REFERENCES payment_orders(id) ON DELETE CASCADE,
  channel_id  uuid,
  source      text NOT NULL CHECK (source IN ('create','notify','return','query','refund','admin','reconcile')),
  remote_ip   text NOT NULL DEFAULT '',
  verified    boolean NOT NULL DEFAULT false,
  dedup_key   text,
  payload     jsonb NOT NULL DEFAULT '{}',
  result      text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS payment_events_dedup ON payment_events (dedup_key) WHERE dedup_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS payment_events_order ON payment_events (order_id, id);

-- 余额流水的来源订单（与 batch_id 并列）；subscriptions.source 新增取值 'order'，并记下来源订单便于退款时提前结束
ALTER TABLE credit_ledger ADD COLUMN IF NOT EXISTS order_id uuid;
CREATE INDEX IF NOT EXISTS credit_ledger_order ON credit_ledger (order_id) WHERE order_id IS NOT NULL;
ALTER TABLE subscriptions ADD COLUMN IF NOT EXISTS order_id uuid;

-- +goose Down
