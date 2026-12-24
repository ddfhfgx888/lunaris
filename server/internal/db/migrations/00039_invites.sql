-- +goose Up
-- 注册邀请码（用户推广）与邀请奖励（见 api/CHANGES.md 客户运营一节）。只加列 / 表 / 索引，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义。
--  1) user_invites：邀请码。kind = personal（每个用户一个，owner_id 为邀请人）| admin（管理员批量生成，可设次数、有效期、赠送额度、套餐试用、渠道标签）。
--     code 大小写不敏感（存大写）；max_uses NULL = 不限次数；expires_at NULL = 不过期。
--  2) users.invited_by / invite_code_id：注册时使用的邀请人与邀请码（无邀请为 NULL；邀请人 / 邀请码删除后置空）。
--  3) invite_signups：每次凭邀请码注册的明细与奖励发放状态（防刷依据：规范化邮箱、IP、设备）。user_id 在账号删除后置空，
--     但规范化邮箱保留，同一邮箱删号重注册不会再次拿到被邀请奖励。
--     invitee_status：granted | skipped | none；inviter_status：none | pending（等待被邀请人首次使用 / 付费并过了延迟）| granted | skipped | capped。
CREATE TABLE IF NOT EXISTS user_invites (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  code          text NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('personal', 'admin')),
  owner_id      uuid REFERENCES users(id) ON DELETE CASCADE,
  batch_id      uuid,
  batch_name    text NOT NULL DEFAULT '',
  channel       text NOT NULL DEFAULT '',
  note          text NOT NULL DEFAULT '',
  max_uses      int CHECK (max_uses IS NULL OR max_uses > 0),
  used_count    int NOT NULL DEFAULT 0,
  expires_at    timestamptz,
  bonus_micro   bigint NOT NULL DEFAULT 0 CHECK (bonus_micro >= 0),
  trial_plan_id uuid REFERENCES plans(id) ON DELETE SET NULL,
  trial_days    int NOT NULL DEFAULT 0 CHECK (trial_days >= 0),
  disabled      boolean NOT NULL DEFAULT false,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS user_invites_code ON user_invites (upper(code));
CREATE UNIQUE INDEX IF NOT EXISTS user_invites_personal ON user_invites (owner_id) WHERE kind = 'personal';
CREATE INDEX IF NOT EXISTS user_invites_batch ON user_invites (batch_id) WHERE batch_id IS NOT NULL;

ALTER TABLE users ADD COLUMN IF NOT EXISTS invited_by uuid REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE users ADD COLUMN IF NOT EXISTS invite_code_id uuid REFERENCES user_invites(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS users_invited_by ON users (invited_by) WHERE invited_by IS NOT NULL;
CREATE INDEX IF NOT EXISTS users_invite_code ON users (invite_code_id) WHERE invite_code_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS users_created ON users (created_at);

CREATE TABLE IF NOT EXISTS invite_signups (
  id                   bigserial PRIMARY KEY,
  user_id              uuid UNIQUE REFERENCES users(id) ON DELETE SET NULL,
  code_id              uuid REFERENCES user_invites(id) ON DELETE SET NULL,
  inviter_id           uuid REFERENCES users(id) ON DELETE SET NULL,
  email_norm           text NOT NULL,
  ip                   text NOT NULL DEFAULT '',
  device               text NOT NULL DEFAULT '',
  invitee_reward_micro bigint NOT NULL DEFAULT 0,
  invitee_status       text NOT NULL DEFAULT 'none',
  invitee_note         text NOT NULL DEFAULT '',
  inviter_reward_micro bigint NOT NULL DEFAULT 0,
  inviter_status       text NOT NULL DEFAULT 'none',
  inviter_note         text NOT NULL DEFAULT '',
  inviter_rewarded_at  timestamptz,
  created_at           timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS invite_signups_email ON invite_signups (email_norm);
CREATE INDEX IF NOT EXISTS invite_signups_ip ON invite_signups (ip, created_at);
CREATE INDEX IF NOT EXISTS invite_signups_inviter ON invite_signups (inviter_id);
CREATE INDEX IF NOT EXISTS invite_signups_pending ON invite_signups (inviter_status) WHERE inviter_status = 'pending';

-- +goose Down
DROP TABLE IF EXISTS invite_signups;
DROP INDEX IF EXISTS users_created;
DROP INDEX IF EXISTS users_invite_code;
DROP INDEX IF EXISTS users_invited_by;
ALTER TABLE users DROP COLUMN IF EXISTS invite_code_id;
ALTER TABLE users DROP COLUMN IF EXISTS invited_by;
DROP TABLE IF EXISTS user_invites;
