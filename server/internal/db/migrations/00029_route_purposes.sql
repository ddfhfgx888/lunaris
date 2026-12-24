-- +goose Up
-- 路由“用途”维度与 OpenRouter 上游（见 api/CHANGES.md §56）：
--  1) model_routes.purposes：这条路由服务哪些用途（chat | code | auxiliary），空数组 = 全部用途；
--  2) model_routes.managed：'' = 管理员手工配置；'auto:chat' / 'auto:code' = 由“批量分流”（POST /platform/routing/auto-split）创建并管理；
--  3) model_routes.extra：路由级附加配置（目前只有 OpenRouter 的 provider 偏好，覆盖渠道级）；
--  4) channels.upstream_type 允许 openrouter；channels.extra：渠道的附加配置（OpenRouter 的 HTTP-Referer / X-Title / provider 偏好）。
-- 只加列与放宽约束，不预置任何渠道、密钥或路由。重复执行安全。
ALTER TABLE model_routes ADD COLUMN IF NOT EXISTS purposes text[] NOT NULL DEFAULT '{}';
ALTER TABLE model_routes ADD COLUMN IF NOT EXISTS managed text NOT NULL DEFAULT '';
ALTER TABLE model_routes ADD COLUMN IF NOT EXISTS extra jsonb NOT NULL DEFAULT '{}';
ALTER TABLE model_routes DROP CONSTRAINT IF EXISTS model_routes_purposes_check;
ALTER TABLE model_routes ADD CONSTRAINT model_routes_purposes_check CHECK (purposes <@ ARRAY['chat','code','auxiliary']::text[]);
ALTER TABLE model_routes DROP CONSTRAINT IF EXISTS model_routes_managed_check;
ALTER TABLE model_routes ADD CONSTRAINT model_routes_managed_check CHECK (managed IN ('', 'auto:chat', 'auto:code'));

ALTER TABLE channels DROP CONSTRAINT IF EXISTS channels_upstream_type_check;
ALTER TABLE channels ADD CONSTRAINT channels_upstream_type_check CHECK (upstream_type IN ('openai','newapi','oneapi','openrouter'));
ALTER TABLE channels ADD COLUMN IF NOT EXISTS extra jsonb NOT NULL DEFAULT '{}';

-- +goose Down
UPDATE channels SET upstream_type = 'openai' WHERE upstream_type = 'openrouter';
ALTER TABLE channels DROP CONSTRAINT IF EXISTS channels_upstream_type_check;
ALTER TABLE channels ADD CONSTRAINT channels_upstream_type_check CHECK (upstream_type IN ('openai','newapi','oneapi'));
ALTER TABLE channels DROP COLUMN IF EXISTS extra;
ALTER TABLE model_routes DROP CONSTRAINT IF EXISTS model_routes_managed_check;
ALTER TABLE model_routes DROP CONSTRAINT IF EXISTS model_routes_purposes_check;
ALTER TABLE model_routes DROP COLUMN IF EXISTS managed;
ALTER TABLE model_routes DROP COLUMN IF EXISTS extra;
ALTER TABLE model_routes DROP COLUMN IF EXISTS purposes;
