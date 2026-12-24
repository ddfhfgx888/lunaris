-- +goose Up
-- 客户端（windows / android）的版本发布记录。安装包文件存在磁盘（LUNARIS_RELEASE_DIR），数据库只记元数据。
CREATE TABLE app_releases (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  platform      text NOT NULL CHECK (platform IN ('windows','android')),
  channel       text NOT NULL DEFAULT 'stable',
  version       text NOT NULL,
  notes         text NOT NULL DEFAULT '',
  force_update  boolean NOT NULL DEFAULT false,
  min_supported text NOT NULL DEFAULT '',
  download_url  text NOT NULL DEFAULT '',   -- 外部下载地址；上传了文件则为空
  file_name     text NOT NULL DEFAULT '',   -- 磁盘上的文件名（也是 latest.yml 里的 path）
  size          bigint NOT NULL DEFAULT 0,
  sha256        text NOT NULL DEFAULT '',
  sha512        text NOT NULL DEFAULT '',   -- base64，electron-updater 校验用
  published     boolean NOT NULL DEFAULT false,
  published_at  timestamptz,
  created_by    uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (platform, channel, version)
);
CREATE INDEX app_releases_lookup ON app_releases (platform, channel, published, published_at DESC);

-- +goose Down
DROP TABLE app_releases;
