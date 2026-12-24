-- +goose Up
-- 头像独立存储：服务端重编码后的图片（≤512×512，去 EXIF），通过不需要登录的随机 ID 读取，
-- 这样网页 <img src> 可以直接显示。public_id 每次更换头像都重新生成，旧地址随即失效（兼作缓存版本号）。
-- 见 api/CHANGES.md 第 76 节。只加表，IF NOT EXISTS，重复执行安全；users.avatar_file_id 保留（旧客户端仍可用 PATCH /me 设置）。

CREATE TABLE IF NOT EXISTS user_avatars (
  user_id    uuid PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
  public_id  text NOT NULL UNIQUE,          -- 32 位随机十六进制，不可枚举，不含任何用户信息
  mime       text NOT NULL,                 -- image/png 或 image/jpeg
  data       bytea NOT NULL,
  etag       text NOT NULL,                 -- 内容 sha256 前 16 位
  source_file_id uuid,                      -- 由 PATCH /me avatarFileId 转换而来时记录来源文件
  updated_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE IF EXISTS user_avatars;
