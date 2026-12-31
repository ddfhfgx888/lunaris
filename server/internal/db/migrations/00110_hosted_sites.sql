-- +goose Up
-- 站点托管（Hosted Sites）与分布式部署节点（site_nodes）：
-- 允许用户将 AI 生成的网页/应用（Artifacts 或自定义 HTML/SVG/Markdown/App）一键发布托管到平台域名或分布式边缘节点，
-- 支持访问控制（私密 / 持链接 / 组织内 / 指定分享对象 / 公开）与自定义路径 slug。

CREATE TABLE IF NOT EXISTS site_nodes (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name            text NOT NULL,
  region          text NOT NULL DEFAULT '',
  public_base_url text NOT NULL,
  deploy_endpoint text NOT NULL DEFAULT '',
  api_secret_enc  bytea,
  enabled         boolean NOT NULL DEFAULT true,
  is_default      boolean NOT NULL DEFAULT false,
  weight          int NOT NULL DEFAULT 100 CHECK (weight >= 1 AND weight <= 10000),
  status          text NOT NULL DEFAULT 'healthy' CHECK (status IN ('healthy','degraded','offline')),
  last_checked_at timestamptz,
  last_error      text NOT NULL DEFAULT '',
  created_at      timestamptz NOT NULL DEFAULT now(),
  updated_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS site_nodes_enabled ON site_nodes (enabled, is_default DESC, weight DESC);

CREATE TABLE IF NOT EXISTS hosted_sites (
  id                  uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  owner_id            uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id              uuid REFERENCES organizations(id) ON DELETE SET NULL,
  chat_id             uuid REFERENCES chats(id) ON DELETE SET NULL,
  artifact_identifier text NOT NULL DEFAULT '',
  slug                text NOT NULL UNIQUE,
  title               text NOT NULL,
  description         text NOT NULL DEFAULT '',
  runtime             text NOT NULL DEFAULT 'html' CHECK (runtime IN ('html','svg','markdown','react','bundle')),
  content             text NOT NULL DEFAULT '',
  storage_key         text NOT NULL DEFAULT '',
  visibility          text NOT NULL DEFAULT 'link' CHECK (visibility IN ('private','link','org','users','public')),
  published           boolean NOT NULL DEFAULT true,
  node_id             uuid REFERENCES site_nodes(id) ON DELETE SET NULL,
  custom_domain       text NOT NULL DEFAULT '',
  version             int NOT NULL DEFAULT 1,
  views               bigint NOT NULL DEFAULT 0,
  last_viewed_at      timestamptz,
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS hosted_sites_owner ON hosted_sites (owner_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS hosted_sites_org ON hosted_sites (org_id, updated_at DESC) WHERE org_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS hosted_sites_chat_art ON hosted_sites (owner_id, chat_id, artifact_identifier) WHERE chat_id IS NOT NULL AND artifact_identifier <> '';

CREATE TABLE IF NOT EXISTS hosted_site_shares (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  site_id      uuid NOT NULL REFERENCES hosted_sites(id) ON DELETE CASCADE,
  target_type  text NOT NULL CHECK (target_type IN ('user','email','org')),
  target_value text NOT NULL,
  role         text NOT NULL DEFAULT 'viewer' CHECK (role IN ('viewer','editor')),
  created_at   timestamptz NOT NULL DEFAULT now(),
  UNIQUE (site_id, target_type, target_value)
);
CREATE INDEX IF NOT EXISTS hosted_site_shares_target ON hosted_site_shares (target_type, target_value);

-- +goose Down
DROP TABLE IF EXISTS hosted_site_shares;
DROP TABLE IF EXISTS hosted_sites;
DROP TABLE IF EXISTS site_nodes;
