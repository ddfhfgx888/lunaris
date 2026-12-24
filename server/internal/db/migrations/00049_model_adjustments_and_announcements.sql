-- +goose Up
-- 1. 模型临时调整：按模型、套餐、用户、思考档位进行限时/限量优惠或临时开放/禁用，并在模型选择器展示特价角标。
CREATE TABLE model_adjustments (
  id                     uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name                   text NOT NULL,
  enabled                boolean NOT NULL DEFAULT true,
  priority               int NOT NULL DEFAULT 0,
  model_slugs            text[] NOT NULL DEFAULT '{}',
  plan_ids               uuid[] NOT NULL DEFAULT '{}',
  user_ids               uuid[] NOT NULL DEFAULT '{}',
  efforts                text[] NOT NULL DEFAULT '{}',
  access_mode            text NOT NULL DEFAULT 'keep' CHECK (access_mode IN ('keep', 'allow', 'deny')),
  deny_reason            text NOT NULL DEFAULT '',
  discount_rate          double precision CHECK (discount_rate IS NULL OR (discount_rate >= 0 AND discount_rate <= 2)),
  badge_text             text NOT NULL DEFAULT '',
  starts_at              timestamptz,
  ends_at                timestamptz,
  max_total_uses         int CHECK (max_total_uses IS NULL OR max_total_uses > 0),
  max_uses_per_user      int CHECK (max_uses_per_user IS NULL OR max_uses_per_user > 0),
  max_total_budget_micro bigint CHECK (max_total_budget_micro IS NULL OR max_total_budget_micro > 0),
  used_count             int NOT NULL DEFAULT 0,
  used_budget_micro      bigint NOT NULL DEFAULT 0,
  created_by             uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at             timestamptz NOT NULL DEFAULT now(),
  updated_at             timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX model_adjustments_active_idx ON model_adjustments (enabled, priority DESC, created_at DESC);

CREATE TABLE model_adjustment_usage (
  adjustment_id     uuid NOT NULL REFERENCES model_adjustments(id) ON DELETE CASCADE,
  user_id           uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  used_count        int NOT NULL DEFAULT 0,
  used_budget_micro bigint NOT NULL DEFAULT 0,
  updated_at        timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (adjustment_id, user_id)
);

-- 2. 三端富内容公告（Web / Windows / macOS / Android）：支持多种区块（markdown / image / models / highlights / action）。
CREATE TABLE announcements (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title        text NOT NULL,
  summary      text NOT NULL DEFAULT '',
  kind         text NOT NULL DEFAULT 'promo' CHECK (kind IN ('promo', 'notice', 'update', 'maintenance')),
  display_mode text NOT NULL DEFAULT 'banner' CHECK (display_mode IN ('banner', 'modal', 'both')),
  blocks       jsonb NOT NULL DEFAULT '[]'::jsonb,
  platforms    text[] NOT NULL DEFAULT '{}',
  plan_ids     uuid[] NOT NULL DEFAULT '{}',
  pinned       boolean NOT NULL DEFAULT false,
  dismissible  boolean NOT NULL DEFAULT true,
  enabled      boolean NOT NULL DEFAULT true,
  starts_at    timestamptz,
  ends_at      timestamptz,
  created_by   uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at   timestamptz NOT NULL DEFAULT now(),
  updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX announcements_active_idx ON announcements (enabled, pinned DESC, created_at DESC);

CREATE TABLE announcement_dismissals (
  announcement_id uuid NOT NULL REFERENCES announcements(id) ON DELETE CASCADE,
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  dismissed_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (announcement_id, user_id)
);

-- +goose Down
DROP TABLE IF EXISTS announcement_dismissals;
DROP TABLE IF EXISTS announcements;
DROP TABLE IF EXISTS model_adjustment_usage;
DROP TABLE IF EXISTS model_adjustments;
