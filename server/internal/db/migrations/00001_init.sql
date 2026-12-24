-- +goose Up
CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE organizations (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL,
  slug       text NOT NULL UNIQUE,
  type       text NOT NULL DEFAULT 'personal' CHECK (type IN ('personal','team')),
  status     text NOT NULL DEFAULT 'active',
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE users (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email         text NOT NULL UNIQUE,
  password_hash text NOT NULL,
  display_name  text,
  status        text NOT NULL DEFAULT 'active' CHECK (status IN ('active','pending','disabled')),
  platform_role text NOT NULL DEFAULT '' CHECK (platform_role IN ('','admin','ops')),
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE org_members (
  org_id    uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  role      text NOT NULL DEFAULT 'member' CHECK (role IN ('owner','admin','member')),
  status    text NOT NULL DEFAULT 'active',
  joined_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (org_id, user_id)
);

CREATE TABLE user_sessions (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  device_name  text NOT NULL DEFAULT '',
  platform     text NOT NULL DEFAULT 'web',
  refresh_hash text NOT NULL UNIQUE,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  revoked_at   timestamptz
);

CREATE TABLE settings (
  key        text PRIMARY KEY,
  value      jsonb NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- 渠道：OpenAI 兼容端点。不预置任何内容，由平台管理员添加。
CREATE TABLE channels (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name       text NOT NULL,
  base_url   text NOT NULL,
  keys_enc   bytea[] NOT NULL DEFAULT '{}',   -- AES-256-GCM 密文
  priority   int NOT NULL DEFAULT 0,
  weight     int NOT NULL DEFAULT 1,
  status     text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  created_at timestamptz NOT NULL DEFAULT now()
);

-- 对外模型：slug 是用户看到的名称，upstream_name 是发给渠道的名称
CREATE TABLE models (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  slug          text NOT NULL UNIQUE,
  display_name  text NOT NULL,
  channel_id    uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  upstream_name text NOT NULL,
  capabilities  text[] NOT NULL DEFAULT '{}',
  context_window int NOT NULL DEFAULT 0,
  enabled       boolean NOT NULL DEFAULT true,
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE chats (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id          uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title           text NOT NULL DEFAULT '',
  pinned          boolean NOT NULL DEFAULT false,
  archived        boolean NOT NULL DEFAULT false,
  is_temporary    boolean NOT NULL DEFAULT false,
  current_leaf_id uuid,
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX chats_user_updated ON chats (user_id, updated_at DESC);

CREATE TABLE messages (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  chat_id    uuid NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
  parent_id  uuid REFERENCES messages(id) ON DELETE CASCADE,
  role       text NOT NULL CHECK (role IN ('user','assistant','system','tool')),
  content    jsonb NOT NULL,                 -- {"text": "...", "reasoning": "..."}
  model_slug text,
  status     text NOT NULL DEFAULT 'done' CHECK (status IN ('streaming','done','error','stopped')),
  input_tokens  int,
  output_tokens int,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX messages_chat ON messages (chat_id, created_at);

-- +goose Down
DROP TABLE messages, chats, models, channels, settings, user_sessions, org_members, users, organizations;
