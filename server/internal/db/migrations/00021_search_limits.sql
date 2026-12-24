-- +goose Up
-- 联网搜索：套餐每日搜索次数上限（0 = 不限）与搜索调用记录（按次计数，不进 token 计费）。
ALTER TABLE plans ADD COLUMN IF NOT EXISTS max_searches_per_day int NOT NULL DEFAULT 0;
CREATE TABLE IF NOT EXISTS search_calls (
  id         bigserial PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  chat_id    uuid,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS search_calls_user_time ON search_calls (user_id, created_at DESC);

-- +goose Down
DROP TABLE IF EXISTS search_calls;
ALTER TABLE plans DROP COLUMN IF EXISTS max_searches_per_day;
