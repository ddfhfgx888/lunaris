-- +goose Up
-- Team 版：团队自己的套餐、席位、额度方式与团队额度。个人套餐（subscriptions）与团队互不影响。

-- ---------- 套餐 ----------
-- audience：personal（个人）| team（团队）。seat_price 是每席位每个周期的价格（分），0 = 不在线出售。
ALTER TABLE plans
  ADD COLUMN IF NOT EXISTS audience       text   NOT NULL DEFAULT 'personal',
  ADD COLUMN IF NOT EXISTS seat_min       int    NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS seat_max       int    NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS seat_price     bigint NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS billing_period text   NOT NULL DEFAULT 'month';
ALTER TABLE plans
  ADD CONSTRAINT plans_audience_check CHECK (audience IN ('personal','team')),
  ADD CONSTRAINT plans_seats_check CHECK (seat_min >= 1 AND seat_max >= seat_min AND seat_price >= 0),
  ADD CONSTRAINT plans_billing_period_check CHECK (billing_period IN ('month','year')),
  ADD CONSTRAINT plans_team_not_default CHECK (audience = 'personal' OR NOT is_default);

-- 预置团队套餐：以 pro 的当前配置为底，每席位额度约 1.25 倍。没有 pro 时用出厂数值。
INSERT INTO plans (name, slug, description, audience, seat_min, seat_max, seat_price, billing_period, cycle_days, tier,
                   allowed_models, features, rate_limit_rpm, concurrency, limit_5h_micro, limit_7d_micro,
                   img_basic_day, img_basic_7d, img_adv_day, img_adv_7d,
                   max_projects, max_storage_mb, max_file_mb, max_scheduled_tasks, max_api_keys,
                   max_generations_per_day, max_media_storage_mb, max_searches_per_day, max_devices, remote_calls_per_day, max_video_minutes)
SELECT 'Team', 'team', '面向团队：共享对话、团队项目与知识库、成员与用量管理，按席位计费', 'team', 2, 200, 0, 'month', 30, COALESCE(p.tier, 2),
       COALESCE(p.allowed_models, '{}'), COALESCE(p.features, '{}'::jsonb),
       ceil(COALESCE(p.rate_limit_rpm, 60) * 1.25)::int, ceil(COALESCE(p.concurrency, 4) * 1.25)::int,
       round(COALESCE(p.limit_5h_micro, 30000000) * 1.25)::bigint, round(COALESCE(p.limit_7d_micro, 150000000) * 1.25)::bigint,
       -- 图片额度里 -1 表示不可用、0 表示不限，只放大正数
       CASE WHEN COALESCE(p.img_basic_day, 100) > 0 THEN ceil(COALESCE(p.img_basic_day, 100) * 1.25)::int ELSE p.img_basic_day END,
       CASE WHEN COALESCE(p.img_basic_7d, 0) > 0 THEN ceil(p.img_basic_7d * 1.25)::int ELSE COALESCE(p.img_basic_7d, 0) END,
       CASE WHEN COALESCE(p.img_adv_day, 30) > 0 THEN ceil(COALESCE(p.img_adv_day, 30) * 1.25)::int ELSE p.img_adv_day END,
       CASE WHEN COALESCE(p.img_adv_7d, 0) > 0 THEN ceil(p.img_adv_7d * 1.25)::int ELSE COALESCE(p.img_adv_7d, 0) END,
       ceil(COALESCE(p.max_projects, 0) * 1.25)::int, ceil(COALESCE(p.max_storage_mb, 0) * 1.25)::int, COALESCE(p.max_file_mb, 0),
       ceil(COALESCE(p.max_scheduled_tasks, 0) * 1.25)::int, ceil(COALESCE(p.max_api_keys, 0) * 1.25)::int,
       ceil(COALESCE(p.max_generations_per_day, 0) * 1.25)::int, ceil(COALESCE(p.max_media_storage_mb, 0) * 1.25)::int,
       ceil(COALESCE(p.max_searches_per_day, 0) * 1.25)::int, COALESCE(p.max_devices, 0),
       ceil(COALESCE(p.remote_calls_per_day, 0) * 1.25)::int, COALESCE(p.max_video_minutes, 0)
FROM (SELECT 1) one LEFT JOIN plans p ON p.slug = 'pro'
WHERE NOT EXISTS (SELECT 1 FROM plans WHERE slug = 'team');

-- 只对 pro 开放的模型与线路同样对 Team 开放
UPDATE models SET allowed_plan_ids = allowed_plan_ids || t.id FROM plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND p.id = ANY(allowed_plan_ids) AND NOT t.id = ANY(allowed_plan_ids);
UPDATE model_routes SET plan_ids = plan_ids || t.id FROM plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND p.id = ANY(plan_ids) AND NOT t.id = ANY(plan_ids);
UPDATE route_groups SET plan_ids = plan_ids || t.id FROM plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND p.id = ANY(plan_ids) AND NOT t.id = ANY(plan_ids);
UPDATE model_adjustments SET plan_ids = plan_ids || t.id FROM plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND p.id = ANY(plan_ids) AND NOT t.id = ANY(plan_ids);
UPDATE announcements SET plan_ids = plan_ids || t.id FROM plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND p.id = ANY(plan_ids) AND NOT t.id = ANY(plan_ids);
INSERT INTO route_group_bindings (group_id, subject_type, subject_id)
  SELECT b.group_id, 'plan', t.id FROM route_group_bindings b, plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND b.subject_type = 'plan' AND b.subject_id = p.id ON CONFLICT DO NOTHING;
INSERT INTO settings (key, value)
  SELECT 'plan_defaults:' || t.id, s.value FROM settings s, plans t, plans p
  WHERE t.slug = 'team' AND p.slug = 'pro' AND s.key = 'plan_defaults:' || p.id ON CONFLICT (key) DO NOTHING;

-- ---------- 团队的套餐时段与加购席位 ----------
-- 一行是一段连续的有效期；同一团队的时段首尾相接，不重叠。不引用 users（下单、发放时先锁用户再锁团队，外键会反过来加锁）。
CREATE TABLE org_subscriptions (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  plan_id     uuid NOT NULL REFERENCES plans(id),
  seats       int  NOT NULL CHECK (seats > 0),
  starts_at   timestamptz NOT NULL,
  ends_at     timestamptz NOT NULL,
  source      text NOT NULL CHECK (source IN ('order','redeem','admin','trial','migration')),
  order_id    uuid,
  note        text NOT NULL DEFAULT '',
  created_by  uuid,
  canceled_at timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now(),
  CHECK (ends_at >= starts_at)
);
CREATE INDEX org_subscriptions_org ON org_subscriptions (org_id, ends_at DESC) WHERE canceled_at IS NULL;
CREATE INDEX org_subscriptions_order ON org_subscriptions (order_id) WHERE order_id IS NOT NULL;

CREATE TABLE org_seat_addons (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  seats       int  NOT NULL CHECK (seats > 0),
  starts_at   timestamptz NOT NULL,
  ends_at     timestamptz NOT NULL,
  source      text NOT NULL CHECK (source IN ('order','redeem','admin')),
  order_id    uuid,
  canceled_at timestamptz,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX org_seat_addons_org ON org_seat_addons (org_id, ends_at DESC) WHERE canceled_at IS NULL;

-- 每个支付订单只发放一次、只撤销一次；团队解散后仍保留，便于核对。
CREATE TABLE org_order_grants (
  order_id    uuid PRIMARY KEY,
  org_id      uuid NOT NULL,
  buyer_id    uuid,
  action      text NOT NULL,
  seats       int  NOT NULL,
  state       text NOT NULL CHECK (state IN ('applied','reversed')),
  result      jsonb NOT NULL DEFAULT '{}'::jsonb,
  applied_at  timestamptz,
  reversed_at timestamptz,
  reason      text NOT NULL DEFAULT ''
);

-- ---------- 额度方式与团队额度 ----------
-- quota_mode：member = 每人各用一份套餐额度；shared = 额度 × 席位，全队共用。
-- shared_member_pct：共用时单个成员最多用总额的百分之几，空 = 不限。
-- default_member_cap_micro：每人每月最多花多少团队额度，空 = 不限。
CREATE TABLE org_billing (
  org_id                   uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  quota_mode               text NOT NULL DEFAULT 'member' CHECK (quota_mode IN ('member','shared')),
  shared_member_pct        int CHECK (shared_member_pct BETWEEN 1 AND 100),
  extra_enabled            boolean NOT NULL DEFAULT false,
  default_member_cap_micro bigint CHECK (default_member_cap_micro >= 0),
  next_seats               int CHECK (next_seats > 0),
  updated_at               timestamptz NOT NULL DEFAULT now()
);
-- 个别成员的团队额度月上限；空 = 用团队默认值
ALTER TABLE org_members ADD COLUMN IF NOT EXISTS credit_cap_micro bigint CHECK (credit_cap_micro >= 0);

CREATE TABLE org_credit_accounts (
  org_id        uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  balance_micro bigint NOT NULL DEFAULT 0
);
CREATE TABLE org_credit_ledger (
  id                  bigserial PRIMARY KEY,
  org_id              uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id             uuid,           -- 产生这笔变动的成员（用量）或操作人（充值、调整）
  delta_micro         bigint NOT NULL,
  balance_after_micro bigint NOT NULL,
  reason              text NOT NULL,  -- usage | usage_trueup | redeem | admin_adjust
  ref_type            text NOT NULL DEFAULT '',
  ref_id              text NOT NULL DEFAULT '',
  note                text NOT NULL DEFAULT '',
  created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX org_credit_ledger_org ON org_credit_ledger (org_id, id DESC);
CREATE INDEX org_credit_ledger_member ON org_credit_ledger (org_id, user_id, created_at) WHERE reason IN ('usage','usage_trueup');

-- ---------- 用量归属 ----------
-- 团队用量单独标记：团队解散后也不会被算进个人额度。
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS team_usage boolean NOT NULL DEFAULT false,
  ADD COLUMN IF NOT EXISTS team_charged boolean NOT NULL DEFAULT false; -- charged_micro 是从团队额度扣的
UPDATE usage_records u SET team_usage = true FROM organizations o WHERE o.id = u.org_id AND o.type = 'team';
ALTER TABLE search_calls ADD COLUMN IF NOT EXISTS org_id uuid;

-- ---------- 团队资料、邀请、角色 ----------
ALTER TABLE organizations ADD COLUMN IF NOT EXISTS icon text NOT NULL DEFAULT '';
ALTER TABLE users ADD COLUMN IF NOT EXISTS team_trial_used_at timestamptz;
ALTER TABLE invitations ADD COLUMN IF NOT EXISTS declined_at timestamptz;
CREATE INDEX invitations_email ON invitations (lower(email)) WHERE email IS NOT NULL;

-- 账单权限默认只给所有者；新增内置角色“数据查看者”
UPDATE roles SET permissions = permissions || '{billing:manage}'::text[]
  WHERE id = '00000000-0000-0000-0000-0000000000a1' AND NOT 'billing:manage' = ANY(permissions);
INSERT INTO roles (id, key, name, permissions) VALUES
  ('00000000-0000-0000-0000-0000000000a4', 'analyst', '数据查看者', '{usage:read}') ON CONFLICT (id) DO NOTHING;

-- ---------- 兑换码 ----------
ALTER TABLE redeem_batches ADD COLUMN IF NOT EXISTS plan_seats int NOT NULL DEFAULT 0;
ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_type_check;
ALTER TABLE redeem_batches ADD CONSTRAINT redeem_batches_type_check CHECK (type IN ('credits','plan','reset','team_plan'));

-- ---------- 已有团队 ----------
-- 升级时赠送 30 天 Team，席位等于当前在用成员数（不低于套餐下限）
INSERT INTO org_subscriptions (org_id, plan_id, seats, starts_at, ends_at, source, note)
SELECT o.id, p.id, GREATEST(p.seat_min, (SELECT count(*) FROM org_members m WHERE m.org_id = o.id AND m.status = 'active')::int),
       now(), now() + interval '30 days', 'migration', '升级赠送'
FROM organizations o CROSS JOIN (SELECT id, seat_min FROM plans WHERE slug = 'team' AND audience = 'team') p
WHERE o.type = 'team';

-- +goose Down
DELETE FROM redeem_batches WHERE type = 'team_plan';
ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_type_check;
ALTER TABLE redeem_batches ADD CONSTRAINT redeem_batches_type_check CHECK (type IN ('credits','plan','reset'));
ALTER TABLE redeem_batches DROP COLUMN IF EXISTS plan_seats;
UPDATE org_members SET role_id = '00000000-0000-0000-0000-0000000000a3' WHERE role_id = '00000000-0000-0000-0000-0000000000a4';
UPDATE invitations SET role_id = '00000000-0000-0000-0000-0000000000a3' WHERE role_id = '00000000-0000-0000-0000-0000000000a4';
DELETE FROM roles WHERE id = '00000000-0000-0000-0000-0000000000a4';
UPDATE roles SET permissions = array_remove(permissions, 'billing:manage');
DROP INDEX IF EXISTS invitations_email;
ALTER TABLE invitations DROP COLUMN IF EXISTS declined_at;
ALTER TABLE users DROP COLUMN IF EXISTS team_trial_used_at;
ALTER TABLE organizations DROP COLUMN IF EXISTS icon;
ALTER TABLE search_calls DROP COLUMN IF EXISTS org_id;
ALTER TABLE usage_records DROP COLUMN IF EXISTS team_charged, DROP COLUMN IF EXISTS team_usage;
DROP TABLE IF EXISTS org_credit_ledger, org_credit_accounts;
ALTER TABLE org_members DROP COLUMN IF EXISTS credit_cap_micro;
DROP TABLE IF EXISTS org_billing, org_order_grants, org_seat_addons, org_subscriptions;
UPDATE models SET allowed_plan_ids = array_remove(allowed_plan_ids, t.id) FROM plans t WHERE t.audience = 'team' AND t.id = ANY(allowed_plan_ids);
UPDATE model_routes SET plan_ids = array_remove(plan_ids, t.id) FROM plans t WHERE t.audience = 'team' AND t.id = ANY(plan_ids);
UPDATE route_groups SET plan_ids = array_remove(plan_ids, t.id) FROM plans t WHERE t.audience = 'team' AND t.id = ANY(plan_ids);
UPDATE model_adjustments SET plan_ids = array_remove(plan_ids, t.id) FROM plans t WHERE t.audience = 'team' AND t.id = ANY(plan_ids);
UPDATE announcements SET plan_ids = array_remove(plan_ids, t.id) FROM plans t WHERE t.audience = 'team' AND t.id = ANY(plan_ids);
DELETE FROM route_group_bindings b USING plans t WHERE b.subject_type = 'plan' AND b.subject_id = t.id AND t.audience = 'team';
DELETE FROM settings s USING plans t WHERE t.audience = 'team' AND s.key = 'plan_defaults:' || t.id;
DELETE FROM plans WHERE audience = 'team';
ALTER TABLE plans
  DROP CONSTRAINT IF EXISTS plans_team_not_default, DROP CONSTRAINT IF EXISTS plans_billing_period_check,
  DROP CONSTRAINT IF EXISTS plans_seats_check, DROP CONSTRAINT IF EXISTS plans_audience_check,
  DROP COLUMN IF EXISTS billing_period, DROP COLUMN IF EXISTS seat_price, DROP COLUMN IF EXISTS seat_max,
  DROP COLUMN IF EXISTS seat_min, DROP COLUMN IF EXISTS audience;
