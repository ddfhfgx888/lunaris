-- +goose Up
-- 允许 app_releases 发布 macOS 客户端版本（Apple Silicon 走 stable 渠道，Intel 可选走 intel 渠道）。
ALTER TABLE app_releases DROP CONSTRAINT IF EXISTS app_releases_platform_check;
ALTER TABLE app_releases ADD CONSTRAINT app_releases_platform_check CHECK (platform IN ('windows', 'macos', 'android'));

-- +goose Down
ALTER TABLE app_releases DROP CONSTRAINT IF EXISTS app_releases_platform_check;
ALTER TABLE app_releases ADD CONSTRAINT app_releases_platform_check CHECK (platform IN ('windows', 'android'));
