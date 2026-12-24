-- +goose Up
-- 模型身份提示词：管理员可为模型指定“开发商”和“型号显示名”，为空时服务端按模型名推断。
ALTER TABLE models ADD COLUMN IF NOT EXISTS identity_vendor text;
ALTER TABLE models ADD COLUMN IF NOT EXISTS identity_name text;

-- +goose Down
ALTER TABLE models DROP COLUMN IF EXISTS identity_name;
ALTER TABLE models DROP COLUMN IF EXISTS identity_vendor;
