-- +goose Up
-- Code 会话的 Git 凭据：每个用户一份，令牌用 Vault 加密保存
CREATE TABLE user_git_credentials (
  user_id    uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  username   text NOT NULL,
  token_enc  bytea NOT NULL,
  name       text NOT NULL,
  email      text NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE user_git_credentials;
