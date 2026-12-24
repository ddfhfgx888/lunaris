-- +goose Up
-- 组织资料、团队策略配置、多次数邀请支持
ALTER TABLE organizations
  ADD COLUMN IF NOT EXISTS description  text  NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS announcement text  NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS settings     jsonb NOT NULL DEFAULT '{}'::jsonb;

ALTER TABLE invitations
  ADD COLUMN IF NOT EXISTS max_uses  int  NOT NULL DEFAULT 1,
  ADD COLUMN IF NOT EXISTS use_count int  NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS note      text NOT NULL DEFAULT '';

-- 历史已使用邀请把 use_count 同步为 1
UPDATE invitations SET use_count = 1 WHERE used_at IS NOT NULL AND use_count = 0;

-- +goose Down
ALTER TABLE invitations
  DROP COLUMN IF EXISTS note,
  DROP COLUMN IF EXISTS use_count,
  DROP COLUMN IF EXISTS max_uses;

ALTER TABLE organizations
  DROP COLUMN IF EXISTS settings,
  DROP COLUMN IF EXISTS announcement,
  DROP COLUMN IF EXISTS description;
