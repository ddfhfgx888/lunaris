-- +goose Up
-- 编码代理令牌与设备码授权（见 api/CHANGES.md §65）。只建新表 / 索引，全部 IF NOT EXISTS，重复执行安全。
--  1) agent_tokens：短期、限作用域（scope = v1:chat，只能调用 /v1/chat/completions 与 /v1/models）的不透明令牌，只存哈希。
--     kind = session（登录用户为某个 Code 会话 / 设备签发，默认 2 小时）| device（设备码授权换出，给独立 CLI，默认 12 小时）。
--     refresh_hash：刷新令牌的哈希（每次刷新轮换）；cap_micro：本令牌累计金额上限（0 = 不另设上限，仍受套餐窗口与余额约束）。
--  2) agent_device_codes：RFC 8628 风格的设备码；device_code 只存哈希，user_code 明文（短、一次性、10 分钟过期）。
CREATE TABLE IF NOT EXISTS agent_tokens (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id            uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id             uuid NOT NULL,
  kind               text NOT NULL DEFAULT 'session' CHECK (kind IN ('session', 'device')),
  name               text NOT NULL DEFAULT '',
  prefix             text NOT NULL,
  token_hash         text NOT NULL UNIQUE,
  refresh_hash       text UNIQUE,
  scope              text NOT NULL DEFAULT 'v1:chat',
  chat_id            uuid REFERENCES chats(id) ON DELETE CASCADE,
  device_id          text NOT NULL DEFAULT '',
  client_name        text NOT NULL DEFAULT '',
  cap_micro          bigint NOT NULL DEFAULT 0 CHECK (cap_micro >= 0),
  expires_at         timestamptz NOT NULL,
  refresh_expires_at timestamptz,
  last_used_at       timestamptz,
  revoked_at         timestamptz,
  created_ip         text NOT NULL DEFAULT '',
  created_at         timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_tokens_user ON agent_tokens (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS agent_tokens_chat ON agent_tokens (chat_id) WHERE chat_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS agent_device_codes (
  id           uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  device_hash  text NOT NULL UNIQUE,
  user_code    text NOT NULL UNIQUE,
  client_name  text NOT NULL DEFAULT '',
  scope        text NOT NULL DEFAULT 'v1:chat',
  status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'denied', 'consumed')),
  user_id      uuid REFERENCES users(id) ON DELETE CASCADE,
  org_id       uuid,
  interval_sec int NOT NULL DEFAULT 5,
  last_poll_at timestamptz,
  created_ip   text NOT NULL DEFAULT '',
  expires_at   timestamptz NOT NULL,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS agent_device_codes_expires ON agent_device_codes (expires_at);

-- +goose Down
DROP TABLE IF EXISTS agent_device_codes;
DROP TABLE IF EXISTS agent_tokens;
