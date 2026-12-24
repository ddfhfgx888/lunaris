-- +goose Up
-- 六档会员 + 滚动窗口金额限额 + 额外用量 + 重置卡 + 图片单独额度。
-- 金额一律是微单位（1e-6 个币种单位，与 00016 一致）。旧的“周期额度”列（credits_per_cycle / quota_micro / cycle_days）保留，仅作显示与兑换时的可选发放，计费不再依赖。

ALTER TABLE plans
  ADD COLUMN slug          text,
  ADD COLUMN tier          int    NOT NULL DEFAULT 2 CHECK (tier >= 0 AND tier <= 100),   -- 档位序号：free0 … max5；模型 min_tier 的序号 <= 套餐 tier 才可用
  ADD COLUMN limit_5h_micro bigint NOT NULL DEFAULT 0 CHECK (limit_5h_micro >= 0),         -- 5 小时滚动窗口金额限额，0 = 不限
  ADD COLUMN limit_7d_micro bigint NOT NULL DEFAULT 0 CHECK (limit_7d_micro >= 0),         -- 7 天滚动窗口金额限额，0 = 不限
  -- 图片额度（张）：0 = 不限，-1 = 不可用
  ADD COLUMN img_basic_day int NOT NULL DEFAULT 0 CHECK (img_basic_day >= -1),
  ADD COLUMN img_basic_7d  int NOT NULL DEFAULT 0 CHECK (img_basic_7d >= -1),
  ADD COLUMN img_adv_day   int NOT NULL DEFAULT 0 CHECK (img_adv_day >= -1),
  ADD COLUMN img_adv_7d    int NOT NULL DEFAULT 0 CHECK (img_adv_7d >= -1);
CREATE UNIQUE INDEX plans_slug_uq ON plans (slug) WHERE slug IS NOT NULL;

ALTER TABLE models ADD COLUMN min_tier text NOT NULL DEFAULT 'free' CHECK (min_tier IN ('free','plus','pro'));

ALTER TABLE generations ADD COLUMN image_tier text NOT NULL DEFAULT '';   -- basic | advanced（图片），用于图片额度统计

ALTER TABLE users ADD COLUMN limits_reset_at timestamptz;                 -- 限额窗口只统计这个时刻之后的用量（重置卡 / 管理员重置）

ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_type_check;
ALTER TABLE redeem_batches ADD CONSTRAINT redeem_batches_type_check CHECK (type IN ('credits','plan','reset'));
ALTER TABLE redeem_batches ADD COLUMN reset_max_per_7d int NOT NULL DEFAULT 0 CHECK (reset_max_per_7d >= 0);   -- 重置卡：每用户每 7 天最多用几张，0 = 不限

-- 已有模型按名称回填最低档位（规则与代码里的 inferMinTier 一致）；非聊天类（听写 / 朗读 / 绘图 / 嵌入等）一律 free
-- @tier-begin
UPDATE models SET min_tier = CASE
  WHEN capabilities && ARRAY['transcription','tts','embedding','rerank','image_gen','video_gen','realtime','moderation']::text[] THEN 'free'
  WHEN lower(slug || ' ' || upstream_name) ~ 'grok.*mini' THEN 'plus'
  WHEN lower(slug || ' ' || upstream_name) ~ '(haiku|flash[-_. ]?lite|nano|(^|[-_. /])mini($|[-_. ])|[-_]lite)' THEN 'free'
  WHEN lower(slug || ' ' || upstream_name) ~ '(flash|sonnet|kimi|moonshot|deepseek-chat|deepseek-v3|qwen[0-9.]*-(plus|turbo|flash))' THEN 'plus'
  ELSE 'pro' END;
-- @tier-end

-- 预置六档套餐（幂等：按 slug 判断，已存在不覆盖，管理员的改动不会被迁移冲掉）。free 在没有任何默认套餐时成为默认套餐。
-- 窗口限额（币种单位）：free 1/5，plus 6/30，pro 30/150，elite = pro×5，ultra = ×20，max = ×100。
-- 图片额度：0 = 不限，-1 = 不可用。
-- @seed-begin
INSERT INTO plans (slug, name, description, is_default, tier, limit_5h_micro, limit_7d_micro, rate_limit_rpm, concurrency,
                   img_basic_day, img_basic_7d, img_adv_day, img_adv_7d, cycle_days)
SELECT v.slug, v.name, v.descr, (v.slug = 'free' AND NOT EXISTS (SELECT 1 FROM plans WHERE is_default)), v.tier,
       v.l5, v.l7, v.rpm, v.conc, v.bd, v.b7, v.ad, v.a7, 30
FROM (VALUES
  ('free',  'Free',  '基础模型，适合轻度使用',                     0,   1000000::bigint,    5000000::bigint,   20, 2,   0,  3, -1, -1),
  ('plus',  'Plus',  '增加 Flash 系列与 Sonnet 等常用模型',        1,   6000000::bigint,   30000000::bigint,   40, 3,  20,  0, -1, -1),
  ('pro',   'Pro',   '全部模型',                                   2,  30000000::bigint,  150000000::bigint,   60, 4, 100,  0, 30,  0),
  ('elite', 'Elite', 'Pro 的 5 倍用量',                            3, 150000000::bigint,  750000000::bigint,   90, 6,   0,  0,  0,  0),
  ('ultra', 'Ultra', 'Pro 的 20 倍用量',                           4, 600000000::bigint, 3000000000::bigint,  120, 8,   0,  0,  0,  0),
  ('max',   'Max',   'Pro 的 100 倍用量',                          5,3000000000::bigint,15000000000::bigint,  180,10,   0,  0,  0,  0)
) AS v(slug, name, descr, tier, l5, l7, rpm, conc, bd, b7, ad, a7)
WHERE NOT EXISTS (SELECT 1 FROM plans p WHERE p.slug = v.slug);
-- @seed-end

-- +goose Down
DELETE FROM plans WHERE slug IN ('free','plus','pro','elite','ultra','max') AND NOT EXISTS (SELECT 1 FROM subscriptions s WHERE s.plan_id = plans.id) AND NOT EXISTS (SELECT 1 FROM redeem_batches b WHERE b.plan_id = plans.id);
ALTER TABLE redeem_batches DROP COLUMN reset_max_per_7d;
ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_type_check;
ALTER TABLE redeem_batches ADD CONSTRAINT redeem_batches_type_check CHECK (type IN ('credits','plan'));
ALTER TABLE users DROP COLUMN limits_reset_at;
ALTER TABLE generations DROP COLUMN image_tier;
ALTER TABLE models DROP COLUMN min_tier;
DROP INDEX plans_slug_uq;
ALTER TABLE plans DROP COLUMN slug, DROP COLUMN tier, DROP COLUMN limit_5h_micro, DROP COLUMN limit_7d_micro,
  DROP COLUMN img_basic_day, DROP COLUMN img_basic_7d, DROP COLUMN img_adv_day, DROP COLUMN img_adv_7d;
