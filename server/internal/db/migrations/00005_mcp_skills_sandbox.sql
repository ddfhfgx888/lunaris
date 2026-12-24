-- +goose Up
-- MCP：用户或组织安装的连接器（M4 支持远程 Streamable HTTP；沙箱/本地运行方式随后接入）
CREATE TABLE mcp_installs (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  scope         text NOT NULL DEFAULT 'user' CHECK (scope IN ('user','org')),
  owner_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id        uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name          text NOT NULL,
  run_mode      text NOT NULL DEFAULT 'remote' CHECK (run_mode IN ('remote','sandbox','local')),
  url           text NOT NULL DEFAULT '',
  headers_enc   bytea,                                  -- 请求头（含令牌）整体加密
  enabled       boolean NOT NULL DEFAULT true,
  tool_policies jsonb NOT NULL DEFAULT '{}',            -- {"工具名":"allow|ask|deny"}，缺省为 ask
  tools_cache   jsonb NOT NULL DEFAULT '[]',
  last_error    text NOT NULL DEFAULT '',
  created_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (owner_id, name)
);

-- Skills：Agent Skills（SKILL.md + 附带文件），以 zip 保存
CREATE TABLE skills (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  scope       text NOT NULL CHECK (scope IN ('user','org','platform')),
  owner_id    uuid REFERENCES users(id) ON DELETE CASCADE,
  org_id      uuid REFERENCES organizations(id) ON DELETE CASCADE,
  name        text NOT NULL,
  description text NOT NULL DEFAULT '',
  version     int NOT NULL DEFAULT 1,
  sha256      text NOT NULL,
  archive     bytea NOT NULL,
  body        text NOT NULL,                            -- SKILL.md 正文（已去掉 frontmatter）
  files       jsonb NOT NULL DEFAULT '[]',              -- [{"path","size","text":bool}]
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX skills_user_name ON skills (owner_id, name) WHERE scope='user';
CREATE UNIQUE INDEX skills_org_name ON skills (org_id, name) WHERE scope='org';
CREATE UNIQUE INDEX skills_platform_name ON skills (name) WHERE scope='platform';

CREATE TABLE skill_installs (
  user_id  uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  skill_id uuid NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
  enabled  boolean NOT NULL DEFAULT true,
  PRIMARY KEY (user_id, skill_id)
);

-- 沙箱节点与实例
CREATE TABLE sandbox_nodes (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name           text NOT NULL UNIQUE,
  endpoint       text NOT NULL,                         -- http(s)://内网地址:端口
  token_enc      bytea NOT NULL,
  mem_mb         int NOT NULL DEFAULT 0,
  max_sandboxes  int NOT NULL DEFAULT 15,
  enabled        boolean NOT NULL DEFAULT true,
  status         text NOT NULL DEFAULT 'unknown',       -- ok | down | unknown
  last_error     text NOT NULL DEFAULT '',
  last_checked_at timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sandboxes (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id       uuid NOT NULL,
  user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  node_id      uuid NOT NULL REFERENCES sandbox_nodes(id) ON DELETE CASCADE,
  status       text NOT NULL DEFAULT 'running' CHECK (status IN ('running','sleeping','removed')),
  mem_mb       int NOT NULL DEFAULT 512,
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_used_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX sandboxes_one_per_user ON sandboxes (user_id) WHERE status <> 'removed';

-- +goose Down
DROP TABLE sandboxes, sandbox_nodes, skill_installs, skills, mcp_installs;
