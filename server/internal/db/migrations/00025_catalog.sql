-- +goose Up
-- 技能 / MCP 市场（目录）：管理员自建条目与隐藏内置条目、GitHub 响应缓存、已安装条目与目录的关联（见 api/CHANGES.md §52）。
-- 内置清单在代码里（go:embed），这里只存管理员增删的部分：
--   builtin=false：管理员加入的自定义条目，data 是完整条目；
--   builtin=true ：只用来隐藏内置条目（hidden=true），data 为空对象。
CREATE TABLE IF NOT EXISTS catalog_items (
  id         text PRIMARY KEY,
  kind       text NOT NULL CHECK (kind IN ('skill','mcp')),
  data       jsonb NOT NULL DEFAULT '{}'::jsonb,
  hidden     boolean NOT NULL DEFAULT false,
  builtin    boolean NOT NULL DEFAULT false,
  created_by uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- GitHub 响应缓存（TTL 1 小时，带 ETag 做条件请求）；键形如 api:/repos/o/r/git/trees/<sha>?recursive=1、raw:/o/r/<sha>/path
CREATE TABLE IF NOT EXISTS github_cache (
  key        text PRIMARY KEY,
  etag       text NOT NULL DEFAULT '',
  body       bytea NOT NULL,
  fetched_at timestamptz NOT NULL DEFAULT now()
);

-- 从市场安装的技能 / 连接器记录来源条目 id；技能额外记录来源（仓库、路径、提交）
ALTER TABLE skills ADD COLUMN IF NOT EXISTS catalog_id text;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS source jsonb;
ALTER TABLE mcp_installs ADD COLUMN IF NOT EXISTS catalog_id text;

-- +goose Down
ALTER TABLE mcp_installs DROP COLUMN IF EXISTS catalog_id;
ALTER TABLE skills DROP COLUMN IF EXISTS source;
ALTER TABLE skills DROP COLUMN IF EXISTS catalog_id;
DROP TABLE IF EXISTS github_cache;
DROP TABLE IF EXISTS catalog_items;
