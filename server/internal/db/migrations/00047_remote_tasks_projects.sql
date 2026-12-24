-- +goose Up
ALTER TABLE scheduled_tasks ADD COLUMN IF NOT EXISTS device_id UUID REFERENCES devices(id) ON DELETE SET NULL;
ALTER TABLE projects ADD COLUMN IF NOT EXISTS device_id UUID REFERENCES devices(id) ON DELETE SET NULL;

-- +goose Down
ALTER TABLE projects DROP COLUMN IF EXISTS device_id;
ALTER TABLE scheduled_tasks DROP COLUMN IF EXISTS device_id;
