-- +goose Up
-- 通用人格与任务助手（见 api/CHANGES.md §54）：
--  1) 目录条目新增类型 assistant（任务助手）；原先的任务型“个性化预设”迁移为 assistant；
--  2) chats.persona_override：会话级人格覆盖（NULL 跟随账号；{"mode":"off"}；{"mode":"preset",...}）。
ALTER TABLE catalog_items DROP CONSTRAINT IF EXISTS catalog_items_kind_check;
ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_kind_check CHECK (kind IN ('skill','mcp','persona','assistant'));

-- 被隐藏的内置旧预设：id 前缀 persona- 改为 assistant-，与新清单一致
UPDATE catalog_items SET id = 'assistant-' || substr(id, 9), kind = 'assistant'
 WHERE kind = 'persona' AND builtin AND id LIKE 'persona-%'
   AND NOT EXISTS (SELECT 1 FROM catalog_items c2 WHERE c2.id = 'assistant-' || substr(catalog_items.id, 9));
-- 管理员自建的旧预设：persona.customInstructions → assistant.instructions
UPDATE catalog_items
   SET data = (data - 'persona') || jsonb_build_object('kind', 'assistant', 'assistant', jsonb_build_object('instructions', COALESCE(data->'persona'->>'customInstructions', ''))),
       kind = 'assistant'
 WHERE kind = 'persona' AND NOT builtin;
UPDATE catalog_items SET kind = 'assistant' WHERE kind = 'persona';

ALTER TABLE chats ADD COLUMN IF NOT EXISTS persona_override jsonb;

-- +goose Down
ALTER TABLE chats DROP COLUMN IF EXISTS persona_override;
DELETE FROM catalog_items WHERE kind = 'assistant';
ALTER TABLE catalog_items DROP CONSTRAINT IF EXISTS catalog_items_kind_check;
ALTER TABLE catalog_items ADD CONSTRAINT catalog_items_kind_check CHECK (kind IN ('skill','mcp','persona'));
