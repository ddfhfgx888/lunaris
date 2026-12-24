-- +goose Up
-- 线路（见 api/CHANGES.md §57）：路由组兼作“线路”，用户可以按模型手动选择走哪条线路。
--  1) route_groups 增加面向用户的属性：label（显示名，空 = 用组名）、user_selectable（普通用户能否在模型选择器里选，默认否）、
--     sort_order（小的在前）、plan_ids / org_ids（线路的套餐 / 组织限定，空数组 = 不限）；
--     已有的 description 同时作为线路的“说明”（用户可见）。
--  2) models.default_route_group_id：管理员为模型设置的默认线路（空 = 自动，按用途分流）。
--  3) usage_records.route_group_id：本次实际使用的线路（自动 = 空），供管理端按线路统计花费；不加外键，删除线路后历史仍保留。
-- 只加列，重复执行安全。
ALTER TABLE route_groups ADD COLUMN IF NOT EXISTS label text NOT NULL DEFAULT '';
ALTER TABLE route_groups ADD COLUMN IF NOT EXISTS user_selectable boolean NOT NULL DEFAULT false;
ALTER TABLE route_groups ADD COLUMN IF NOT EXISTS sort_order int NOT NULL DEFAULT 0;
ALTER TABLE route_groups ADD COLUMN IF NOT EXISTS plan_ids uuid[] NOT NULL DEFAULT '{}';
ALTER TABLE route_groups ADD COLUMN IF NOT EXISTS org_ids uuid[] NOT NULL DEFAULT '{}';

ALTER TABLE models ADD COLUMN IF NOT EXISTS default_route_group_id uuid REFERENCES route_groups(id) ON DELETE SET NULL;

ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS route_group_id uuid;
CREATE INDEX IF NOT EXISTS usage_records_route_group ON usage_records (route_group_id, created_at) WHERE route_group_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS usage_records_route_group;
ALTER TABLE usage_records DROP COLUMN IF EXISTS route_group_id;
ALTER TABLE models DROP COLUMN IF EXISTS default_route_group_id;
ALTER TABLE route_groups DROP COLUMN IF EXISTS org_ids;
ALTER TABLE route_groups DROP COLUMN IF EXISTS plan_ids;
ALTER TABLE route_groups DROP COLUMN IF EXISTS sort_order;
ALTER TABLE route_groups DROP COLUMN IF EXISTS user_selectable;
ALTER TABLE route_groups DROP COLUMN IF EXISTS label;
