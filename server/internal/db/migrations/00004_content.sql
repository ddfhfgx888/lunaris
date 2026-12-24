-- +goose Up
-- 联网搜索服务（管理员配置，不预置）
CREATE TABLE search_providers (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  type        text NOT NULL CHECK (type IN ('tavily','searxng','brave')),
  name        text NOT NULL,
  base_url    text NOT NULL DEFAULT '',
  keys_enc    bytea[] NOT NULL DEFAULT '{}',
  daily_limit int NOT NULL DEFAULT 0,          -- 0 表示不限
  used_day    date,
  used_count  int NOT NULL DEFAULT 0,
  priority    int NOT NULL DEFAULT 0,
  enabled     boolean NOT NULL DEFAULT true,
  created_at  timestamptz NOT NULL DEFAULT now()
);

-- 用户偏好（记忆开关等）
ALTER TABLE users ADD COLUMN preferences jsonb NOT NULL DEFAULT '{}';

CREATE TABLE memories (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id uuid,
  content    text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX memories_user ON memories (user_id, created_at DESC);

CREATE TABLE projects (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id        uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  owner_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name          text NOT NULL,
  instructions  text NOT NULL DEFAULT '',
  default_model text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE memories ADD CONSTRAINT memories_project_fk FOREIGN KEY (project_id) REFERENCES projects(id) ON DELETE CASCADE;

CREATE TABLE assistants (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id        uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  owner_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name          text NOT NULL,
  description   text NOT NULL DEFAULT '',
  instructions  text NOT NULL DEFAULT '',
  default_model text NOT NULL DEFAULT '',
  tools         text[] NOT NULL DEFAULT '{}',
  visibility    text NOT NULL DEFAULT 'private' CHECK (visibility IN ('private','org')),
  created_at    timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE chats
  ADD COLUMN project_id   uuid REFERENCES projects(id) ON DELETE SET NULL,
  ADD COLUMN assistant_id uuid REFERENCES assistants(id) ON DELETE SET NULL;

-- 文件：先放数据库（≤20MB），之后由 storage-vm 的 MinIO 接管，接口不变
CREATE TABLE files (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id     uuid NOT NULL,
  owner_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  project_id uuid REFERENCES projects(id) ON DELETE CASCADE,
  name       text NOT NULL,
  mime       text NOT NULL,
  size       int NOT NULL,
  data       bytea NOT NULL,
  text_content text,                       -- 文本类文件的提取结果
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX files_owner ON files (owner_id, created_at DESC);

CREATE TABLE api_keys (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id          uuid NOT NULL,
  name            text NOT NULL,
  key_hash        text NOT NULL UNIQUE,
  prefix          text NOT NULL,
  model_whitelist text[] NOT NULL DEFAULT '{}',
  expires_at      timestamptz,
  last_used_at    timestamptz,
  revoked_at      timestamptz,
  created_at      timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE api_keys, files;
ALTER TABLE chats DROP COLUMN project_id, DROP COLUMN assistant_id;
DROP TABLE assistants;
ALTER TABLE memories DROP CONSTRAINT memories_project_fk;
DROP TABLE projects, memories;
ALTER TABLE users DROP COLUMN preferences;
DROP TABLE search_providers;
