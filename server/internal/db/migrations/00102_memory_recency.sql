-- +goose Up
ALTER TABLE memories ADD COLUMN edited_at timestamptz;
-- +goose Down
ALTER TABLE memories DROP COLUMN edited_at;
