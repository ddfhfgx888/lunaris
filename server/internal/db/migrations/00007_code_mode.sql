-- +goose Up
-- Code 模式：对话分为普通聊天与编码会话；编码会话在 code 里记录运行环境、仓库、权限模式与沙箱目录
ALTER TABLE chats ADD COLUMN mode text NOT NULL DEFAULT 'chat' CHECK (mode IN ('chat','code'));
ALTER TABLE chats ADD COLUMN code jsonb;
CREATE INDEX chats_user_mode_updated ON chats (user_id, mode, updated_at DESC);

-- +goose Down
DROP INDEX IF EXISTS chats_user_mode_updated;
ALTER TABLE chats DROP COLUMN code;
ALTER TABLE chats DROP COLUMN mode;
