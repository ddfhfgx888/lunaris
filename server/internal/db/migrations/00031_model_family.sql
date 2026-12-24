-- +goose Up
-- 模型家族与类别的管理员覆盖（见 api/CHANGES.md §58，分流规则按家族 / 类别匹配）：
--  family_override：家族（如 openai-gpt、kimi、deepseek），空 = 按名称与预设库自动判断；
--  class_override：类别 closed | open-cn | open-other | unknown，空 = 自动判断。
-- 另外 model_routes.managed 新增 'auto:backup'：分流规则为模型在备用渠道上建的低优先级备用路由（全部用途，首选渠道全部失败后才用）。
-- 只加列与放宽约束，重复执行安全。
ALTER TABLE models ADD COLUMN IF NOT EXISTS family_override text;
ALTER TABLE models ADD COLUMN IF NOT EXISTS class_override text;
ALTER TABLE models DROP CONSTRAINT IF EXISTS models_class_override_check;
ALTER TABLE models ADD CONSTRAINT models_class_override_check CHECK (class_override IS NULL OR class_override IN ('closed','open-cn','open-other','unknown'));
ALTER TABLE model_routes DROP CONSTRAINT IF EXISTS model_routes_managed_check;
ALTER TABLE model_routes ADD CONSTRAINT model_routes_managed_check CHECK (managed IN ('', 'auto:chat', 'auto:code', 'auto:backup'));

-- +goose Down
UPDATE model_routes SET managed = '' WHERE managed = 'auto:backup';
ALTER TABLE model_routes DROP CONSTRAINT IF EXISTS model_routes_managed_check;
ALTER TABLE model_routes ADD CONSTRAINT model_routes_managed_check CHECK (managed IN ('', 'auto:chat', 'auto:code'));
ALTER TABLE models DROP CONSTRAINT IF EXISTS models_class_override_check;
ALTER TABLE models DROP COLUMN IF EXISTS class_override;
ALTER TABLE models DROP COLUMN IF EXISTS family_override;
