-- +goose Up
-- 邀请漏斗第一步“打开邀请链接”：注册页按邀请码校验（GET /invites/{code}）时按 码 × 北京时间自然日 计数。只加表，重复执行安全。
CREATE TABLE IF NOT EXISTS invite_visits (
  code_id uuid NOT NULL REFERENCES user_invites(id) ON DELETE CASCADE,
  day     date NOT NULL,
  views   bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (code_id, day)
);

-- +goose Down
DROP TABLE IF EXISTS invite_visits;
