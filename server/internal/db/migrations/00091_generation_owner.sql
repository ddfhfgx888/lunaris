-- +goose Up
-- 后端进程的心跳：进程被强行结束后，它正在生成的回答会一直停在 streaming；据此判断哪些回答已经没有进程在处理。
CREATE TABLE IF NOT EXISTS server_instances (
  id      uuid PRIMARY KEY,
  seen_at timestamptz NOT NULL DEFAULT now()
);
ALTER TABLE messages ADD COLUMN IF NOT EXISTS gen_instance uuid; -- 正在生成这条回答的进程
CREATE INDEX IF NOT EXISTS messages_streaming ON messages (created_at) WHERE status = 'streaming';

-- +goose Down
DROP INDEX IF EXISTS messages_streaming;
ALTER TABLE messages DROP COLUMN IF EXISTS gen_instance;
DROP TABLE IF EXISTS server_instances;
