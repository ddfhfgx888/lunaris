-- +goose Up
ALTER TABLE users
    ADD COLUMN IF NOT EXISTS totp_secret_enc text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS totp_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS totp_backup_hashes text[] NOT NULL DEFAULT '{}';

-- +goose Down
ALTER TABLE users
    DROP COLUMN IF EXISTS totp_backup_hashes,
    DROP COLUMN IF EXISTS totp_enabled,
    DROP COLUMN IF EXISTS totp_secret_enc;
