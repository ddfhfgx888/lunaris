-- +goose Up
-- 邮箱验证码、找回密码、第三方登录（见 api/CHANGES.md §69）。只加列 / 新表，全部 IF NOT EXISTS，重复执行安全。
--  1) users.email_verified_at：邮箱经验证码 / Google 证明归属的时间（NULL = 未验证）。
--     password_hash = '' 表示没有设置密码（只用 Google / 验证码登录的账号），密码登录永远失败。
--  2) email_codes：6 位验证码，只存 HMAC（不存明文）；一次性、10 分钟过期、错误 5 次作废。
--     delivered=false 的行是“没有真正发出”的占位（邮箱不存在等），用来让频率限制与响应对外一致（防枚举）。
--  3) user_identities：第三方登录身份（provider + subject 唯一）。
--  4) oauth_states：授权流程中的 state / nonce / PKCE verifier（只存 state 的哈希），10 分钟过期。
--  5) auth_exchange_codes：回调后交给前端的一次性登录码（只存哈希，60 秒过期），换取令牌对。
ALTER TABLE users ADD COLUMN IF NOT EXISTS email_verified_at timestamptz;

CREATE TABLE IF NOT EXISTS email_codes (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  email      text NOT NULL,
  purpose    text NOT NULL CHECK (purpose IN ('register', 'login', 'reset', 'verify')),
  code_hash  text NOT NULL,
  attempts   int NOT NULL DEFAULT 0,
  delivered  boolean NOT NULL DEFAULT true,
  ip         text NOT NULL DEFAULT '',
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS email_codes_lookup ON email_codes (email, purpose, created_at DESC);
CREATE INDEX IF NOT EXISTS email_codes_ip ON email_codes (ip, created_at DESC);

CREATE TABLE IF NOT EXISTS user_identities (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  provider   text NOT NULL,
  subject    text NOT NULL,
  email      text NOT NULL DEFAULT '',
  created_at timestamptz NOT NULL DEFAULT now(),
  last_login_at timestamptz,
  UNIQUE (provider, subject),
  UNIQUE (user_id, provider)
);

CREATE TABLE IF NOT EXISTS oauth_states (
  state_hash       text PRIMARY KEY,
  provider         text NOT NULL,
  nonce            text NOT NULL,
  code_verifier    text NOT NULL,
  redirect_uri     text NOT NULL,
  return_to        text NOT NULL DEFAULT '',
  client_challenge text NOT NULL DEFAULT '',
  link_user_id     uuid REFERENCES users(id) ON DELETE CASCADE,
  platform         text NOT NULL DEFAULT 'web',
  ip               text NOT NULL DEFAULT '',
  expires_at       timestamptz NOT NULL,
  created_at       timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS auth_exchange_codes (
  code_hash        text PRIMARY KEY,
  user_id          uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  client_challenge text NOT NULL DEFAULT '',
  expires_at       timestamptz NOT NULL,
  used_at          timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS auth_exchange_codes;
DROP TABLE IF EXISTS oauth_states;
DROP TABLE IF EXISTS user_identities;
DROP TABLE IF EXISTS email_codes;
ALTER TABLE users DROP COLUMN IF EXISTS email_verified_at;
