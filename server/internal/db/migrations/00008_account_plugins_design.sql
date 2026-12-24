-- +goose Up
-- 账户头像
ALTER TABLE users ADD COLUMN avatar_file_id uuid REFERENCES files(id) ON DELETE SET NULL;

-- 删除账号时不应被“创建人”外键挡住：保留邀请与兑换批次，创建人置空
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_created_by_fkey;
ALTER TABLE invitations ADD CONSTRAINT invitations_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE SET NULL;
ALTER TABLE redeem_batches DROP CONSTRAINT IF EXISTS redeem_batches_created_by_fkey;
ALTER TABLE redeem_batches ADD CONSTRAINT redeem_batches_created_by_fkey FOREIGN KEY (created_by) REFERENCES users(id) ON DELETE SET NULL;

-- 产物分享：保存分享当时的快照，接收方只读
CREATE TABLE shared_artifacts (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id       uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  from_user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  to_user_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  chat_id      uuid REFERENCES chats(id) ON DELETE SET NULL,
  chat_title   text NOT NULL DEFAULT '',
  identifier   text NOT NULL,
  title        text NOT NULL,
  type         text NOT NULL,
  content      text NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX shared_artifacts_to ON shared_artifacts (to_user_id, org_id, created_at DESC);
CREATE INDEX shared_artifacts_from ON shared_artifacts (from_user_id, org_id, created_at DESC);
CREATE UNIQUE INDEX shared_artifacts_uniq ON shared_artifacts (from_user_id, to_user_id, chat_id, identifier) WHERE chat_id IS NOT NULL;

-- 插件：一组 MCP 连接器与技能的组合；org_id 为空表示平台级
CREATE TABLE plugins (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id      uuid REFERENCES organizations(id) ON DELETE CASCADE,
  name        text NOT NULL,
  description text NOT NULL DEFAULT '',
  icon        text NOT NULL DEFAULT '',
  mcp_servers jsonb NOT NULL DEFAULT '[]',          -- [{name,url,headersEnc(base64)}]，请求头加密保存
  skill_ids   uuid[] NOT NULL DEFAULT '{}',
  created_by  uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX plugins_org_name ON plugins (org_id, name) WHERE org_id IS NOT NULL;
CREATE UNIQUE INDEX plugins_platform_name ON plugins (name) WHERE org_id IS NULL;

CREATE TABLE user_plugins (
  user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  plugin_id    uuid NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  installed_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, plugin_id)
);

-- 由插件创建的连接器，插件被删除时一并移除
ALTER TABLE mcp_installs ADD COLUMN plugin_id uuid REFERENCES plugins(id) ON DELETE CASCADE;

-- 设计系统
CREATE TABLE design_systems (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  owner_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name       text NOT NULL,
  colors     jsonb NOT NULL DEFAULT '{}',
  fonts      jsonb NOT NULL DEFAULT '{}',
  notes      text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX design_systems_owner ON design_systems (owner_id, created_at DESC);
ALTER TABLE chats ADD COLUMN design_system_id uuid REFERENCES design_systems(id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN design_system_id uuid REFERENCES design_systems(id) ON DELETE SET NULL;

-- 回顾
CREATE TABLE reflections (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  period      text NOT NULL CHECK (period IN ('week','month')),
  range_start timestamptz NOT NULL,
  range_end   timestamptz NOT NULL,
  title       text NOT NULL,
  content     text NOT NULL,
  model_slug  text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX reflections_user ON reflections (user_id, created_at DESC);

-- +goose Down
DROP TABLE reflections;
ALTER TABLE projects DROP COLUMN design_system_id;
ALTER TABLE chats DROP COLUMN design_system_id;
DROP TABLE design_systems;
ALTER TABLE mcp_installs DROP COLUMN plugin_id;
DROP TABLE user_plugins, plugins, shared_artifacts;
ALTER TABLE users DROP COLUMN avatar_file_id;
