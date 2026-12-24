-- +goose Up
-- 个性化市场：目录条目新增类型 persona（个性化预设），见 api/CHANGES.md §53。
ALTER TABLE catalog_items DROP CONSTRAINT IF EXISTS catalog_items_kind_check;
ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_kind_check CHECK (kind IN ('skill','mcp','persona'));

-- +goose Down
DELETE FROM catalog_items WHERE kind = 'persona';
ALTER TABLE catalog_items DROP CONSTRAINT IF EXISTS catalog_items_kind_check;
ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_kind_check CHECK (kind IN ('skill','mcp'));
