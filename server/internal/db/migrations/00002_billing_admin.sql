-- +goose Up
ALTER TABLE models
  ADD COLUMN input_price  numeric(12,4) NOT NULL DEFAULT 0,   -- 每 1000 输入 tokens 的积分
  ADD COLUMN output_price numeric(12,4) NOT NULL DEFAULT 0;   -- 每 1000 输出 tokens 的积分

CREATE TABLE plans (
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name             text NOT NULL,
  credits_per_cycle bigint NOT NULL DEFAULT 0,
  cycle_days       int NOT NULL DEFAULT 30,
  allowed_models   text[] NOT NULL DEFAULT '{}',   -- 空数组表示不限
  features         jsonb NOT NULL DEFAULT '{}',
  rate_limit_rpm   int NOT NULL DEFAULT 0,          -- 0 表示不限
  created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE subscriptions (
  id        uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  plan_id   uuid NOT NULL REFERENCES plans(id),
  starts_at timestamptz NOT NULL DEFAULT now(),
  ends_at   timestamptz NOT NULL,
  source    text NOT NULL DEFAULT 'redeem'
);
CREATE INDEX subscriptions_user ON subscriptions (user_id, ends_at DESC);

CREATE TABLE credit_accounts (
  user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  balance bigint NOT NULL DEFAULT 0
);

CREATE TABLE credit_ledger (
  id            bigserial PRIMARY KEY,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  delta         bigint NOT NULL,
  balance_after bigint NOT NULL,
  reason        text NOT NULL,         -- redeem | usage | admin_adjust | plan_grant
  ref_type      text,
  ref_id        text,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX credit_ledger_user ON credit_ledger (user_id, id DESC);

CREATE TABLE redeem_batches (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL,
  type       text NOT NULL CHECK (type IN ('credits','plan')),
  credits    bigint NOT NULL DEFAULT 0,
  plan_id    uuid REFERENCES plans(id),
  plan_days  int NOT NULL DEFAULT 0,
  max_uses   int NOT NULL DEFAULT 1,
  expires_at timestamptz,
  created_by uuid REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE redeem_codes (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  batch_id    uuid NOT NULL REFERENCES redeem_batches(id) ON DELETE CASCADE,
  code_hash   text NOT NULL UNIQUE,    -- 只存哈希
  code_prefix text NOT NULL,
  used_count  int NOT NULL DEFAULT 0,
  disabled    boolean NOT NULL DEFAULT false
);

CREATE TABLE redemptions (
  code_id     uuid NOT NULL REFERENCES redeem_codes(id) ON DELETE CASCADE,
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  redeemed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (code_id, user_id)
);

CREATE TABLE usage_records (
  id            bigserial PRIMARY KEY,
  org_id        uuid NOT NULL,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  chat_id       uuid,
  model_slug    text NOT NULL,
  input_tokens  int NOT NULL DEFAULT 0,
  output_tokens int NOT NULL DEFAULT 0,
  credits       bigint NOT NULL DEFAULT 0,
  latency_ms    int NOT NULL DEFAULT 0,
  status        text NOT NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX usage_user ON usage_records (user_id, id DESC);
CREATE INDEX usage_org_time ON usage_records (org_id, created_at DESC);

CREATE TABLE audit_logs (
  id          bigserial PRIMARY KEY,
  actor_id    uuid,
  action      text NOT NULL,
  target_type text,
  target_id   text,
  detail      jsonb NOT NULL DEFAULT '{}',
  ip          text,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX audit_time ON audit_logs (id DESC);

-- +goose Down
DROP TABLE audit_logs, usage_records, redemptions, redeem_codes, redeem_batches, credit_ledger, credit_accounts, subscriptions, plans;
ALTER TABLE models DROP COLUMN input_price, DROP COLUMN output_price;
