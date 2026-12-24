-- +goose Up
-- 对话选择性分享快照（含 AI 一键脱敏标记、匿名开关与有效期）与对话概要总结缓存。

CREATE TABLE IF NOT EXISTS chat_shares (
  id          uuid        PRIMARY KEY DEFAULT gen_random_uuid(),
  token       text        NOT NULL UNIQUE,
  chat_id     uuid        REFERENCES chats(id) ON DELETE SET NULL,
  org_id      uuid        NOT NULL,
  user_id     uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  title       text        NOT NULL DEFAULT '',
  messages    jsonb       NOT NULL DEFAULT '[]'::jsonb,
  redacted    boolean     NOT NULL DEFAULT false,
  anonymous   boolean     NOT NULL DEFAULT true,
  author_name text        NOT NULL DEFAULT '',
  expires_at  timestamptz,
  view_count  int         NOT NULL DEFAULT 0,
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_chat_shares_user ON chat_shares (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_chat_shares_chat ON chat_shares (chat_id) WHERE chat_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS chat_summaries (
  chat_id       uuid        PRIMARY KEY REFERENCES chats(id) ON DELETE CASCADE,
  user_id       uuid        NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  leaf_id       uuid,
  message_count int         NOT NULL DEFAULT 0,
  summary       jsonb       NOT NULL DEFAULT '{}'::jsonb,
  model_slug    text        NOT NULL DEFAULT '',
  updated_at    timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS chat_summaries;
DROP TABLE IF EXISTS chat_shares;
