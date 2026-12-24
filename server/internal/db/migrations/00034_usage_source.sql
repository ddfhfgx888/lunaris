-- +goose Up
-- 用量来源（见 api/CHANGES.md 编码代理一节）。只加列 / 索引，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义。
--  1) usage_records.source：NULL = 应用内对话（网页 / 客户端 / 后台任务）；'api' = 开放 API（个人 API Key）；
--     'agent' = 编码代理（代理令牌，或开放 API 请求头 X-Lunaris-Source: agent）。
--  2) usage_records.agent_token_id：经代理令牌调用时记下令牌 id（不加外键：令牌删除后用量记录照常保留），
--     用于按令牌统计累计金额（令牌额度上限）。
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS source text;
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS agent_token_id uuid;
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_source_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_source_check CHECK (source IS NULL OR source IN ('api', 'agent'));
CREATE INDEX IF NOT EXISTS usage_records_agent_token ON usage_records (agent_token_id) WHERE agent_token_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS usage_records_agent_token;
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_source_check;
ALTER TABLE usage_records DROP COLUMN IF EXISTS agent_token_id;
ALTER TABLE usage_records DROP COLUMN IF EXISTS source;
