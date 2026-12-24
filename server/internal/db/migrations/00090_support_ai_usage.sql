-- +goose Up
-- AI 客服的每次回复：用于每日限额与花费统计。访客没有账号，不能记进 usage_records（user_id 必填），而且客服的花费由平台承担、不算进用户用量。
CREATE TABLE IF NOT EXISTS support_ai_usage (
  id             bigserial PRIMARY KEY,
  ticket_id      uuid REFERENCES support_tickets(id) ON DELETE SET NULL,
  guest          boolean NOT NULL,
  visitor        text NOT NULL,               -- 登录用户为账号 id；访客为 IP 的哈希
  model_slug     text NOT NULL DEFAULT '',
  channel_id     uuid,
  upstream_model text NOT NULL DEFAULT '',
  rounds         int NOT NULL DEFAULT 0,      -- 本次回复调用上游的次数（含工具调用）
  input_tokens   bigint NOT NULL DEFAULT 0,
  output_tokens  bigint NOT NULL DEFAULT 0,
  cached_input_tokens bigint NOT NULL DEFAULT 0,
  cache_write_tokens  bigint NOT NULL DEFAULT 0,
  cost_micro     bigint NOT NULL DEFAULT 0,
  status         text NOT NULL DEFAULT 'running' CHECK (status IN ('running','done','error')),
  created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS support_ai_usage_time ON support_ai_usage (created_at);

-- +goose Down
DROP TABLE IF EXISTS support_ai_usage;
