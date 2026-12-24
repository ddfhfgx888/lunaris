-- +goose Up
-- 记忆迁移：从 ChatGPT / Claude / Claude Code / Codex 等导入记忆、项目与对话。
-- memory_imports 是一次导入的任务（解析 → 预览 → 应用 → 可撤销）；payload 存解析结果（应用或过期后清空），result 只存统计与明细，不存正文。
-- 导入创建的数据带 import_id（撤销时按它删除）与 source（如 import:chatgpt）。只加表 / 加列，重复执行安全。
CREATE TABLE IF NOT EXISTS memory_imports (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id      uuid NOT NULL,
  status      text NOT NULL DEFAULT 'parsing' CHECK (status IN ('parsing','ready','applying','done','failed','undone','expired')),
  progress    int NOT NULL DEFAULT 0,
  format      text NOT NULL DEFAULT '',
  filename    text NOT NULL DEFAULT '',
  size        bigint NOT NULL DEFAULT 0,
  stats       jsonb NOT NULL DEFAULT '{}',
  payload     jsonb,
  result      jsonb,
  error       text,
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  applied_at  timestamptz,
  undone_at   timestamptz
);
CREATE INDEX IF NOT EXISTS memory_imports_user ON memory_imports (user_id, created_at DESC);

ALTER TABLE memories   ADD COLUMN IF NOT EXISTS source    text;
ALTER TABLE memories   ADD COLUMN IF NOT EXISTS category  text;
ALTER TABLE memories   ADD COLUMN IF NOT EXISTS import_id uuid REFERENCES memory_imports(id) ON DELETE SET NULL;
ALTER TABLE chats      ADD COLUMN IF NOT EXISTS source    text;
ALTER TABLE chats      ADD COLUMN IF NOT EXISTS import_id uuid REFERENCES memory_imports(id) ON DELETE SET NULL;
ALTER TABLE projects   ADD COLUMN IF NOT EXISTS source    text;
ALTER TABLE projects   ADD COLUMN IF NOT EXISTS import_id uuid REFERENCES memory_imports(id) ON DELETE SET NULL;
ALTER TABLE assistants ADD COLUMN IF NOT EXISTS source    text;
ALTER TABLE assistants ADD COLUMN IF NOT EXISTS import_id uuid REFERENCES memory_imports(id) ON DELETE SET NULL;
ALTER TABLE files      ADD COLUMN IF NOT EXISTS import_id uuid REFERENCES memory_imports(id) ON DELETE SET NULL;
CREATE INDEX IF NOT EXISTS memories_import ON memories (import_id) WHERE import_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS chats_import ON chats (import_id) WHERE import_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS projects_import ON projects (import_id) WHERE import_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS files_import ON files (import_id) WHERE import_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS files_import;
DROP INDEX IF EXISTS projects_import;
DROP INDEX IF EXISTS chats_import;
DROP INDEX IF EXISTS memories_import;
ALTER TABLE files      DROP COLUMN IF EXISTS import_id;
ALTER TABLE assistants DROP COLUMN IF EXISTS import_id;
ALTER TABLE assistants DROP COLUMN IF EXISTS source;
ALTER TABLE projects   DROP COLUMN IF EXISTS import_id;
ALTER TABLE projects   DROP COLUMN IF EXISTS source;
ALTER TABLE chats      DROP COLUMN IF EXISTS import_id;
ALTER TABLE chats      DROP COLUMN IF EXISTS source;
ALTER TABLE memories   DROP COLUMN IF EXISTS import_id;
ALTER TABLE memories   DROP COLUMN IF EXISTS category;
ALTER TABLE memories   DROP COLUMN IF EXISTS source;
DROP TABLE IF EXISTS memory_imports;
