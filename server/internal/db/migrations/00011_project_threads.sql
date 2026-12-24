-- +goose Up
-- 项目 = 总助手（主对话）+ 子线程（副助手）；项目目标、图标、置顶与 Code 关联。

ALTER TABLE projects
  ADD COLUMN goal         text NOT NULL DEFAULT '',
  ADD COLUMN icon         text NOT NULL DEFAULT '' CHECK (char_length(icon) <= 32),
  ADD COLUMN pinned       boolean NOT NULL DEFAULT false,
  ADD COLUMN code         jsonb,
  ADD COLUMN main_chat_id uuid;

ALTER TABLE chats
  ADD COLUMN kind           text NOT NULL DEFAULT 'chat' CHECK (kind IN ('chat','main','thread')),
  ADD COLUMN parent_chat_id uuid REFERENCES chats(id) ON DELETE CASCADE,
  ADD COLUMN thread_status  text CHECK (thread_status IN ('running','idle','waiting','resolved')),
  ADD COLUMN thread_note    text;

ALTER TABLE projects ADD CONSTRAINT projects_main_chat_fk FOREIGN KEY (main_chat_id) REFERENCES chats(id) ON DELETE SET NULL;
CREATE INDEX chats_project_kind ON chats (project_id, kind, updated_at DESC) WHERE project_id IS NOT NULL;
CREATE INDEX chats_parent ON chats (parent_chat_id) WHERE parent_chat_id IS NOT NULL;

-- 文件库按更新时间展示：覆盖保存时刷新
ALTER TABLE files ADD COLUMN updated_at timestamptz NOT NULL DEFAULT now();

-- +goose Down
ALTER TABLE files DROP COLUMN updated_at;
DROP INDEX IF EXISTS chats_parent;
DROP INDEX IF EXISTS chats_project_kind;
ALTER TABLE projects DROP CONSTRAINT projects_main_chat_fk;
ALTER TABLE chats DROP COLUMN thread_note, DROP COLUMN thread_status, DROP COLUMN parent_chat_id, DROP COLUMN kind;
ALTER TABLE projects DROP COLUMN main_chat_id, DROP COLUMN code, DROP COLUMN pinned, DROP COLUMN icon, DROP COLUMN goal;
