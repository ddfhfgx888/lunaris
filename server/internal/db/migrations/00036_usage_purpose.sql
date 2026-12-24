-- +goose Up
-- 用量记录的“用途”（见 api/CHANGES.md 第 66 节）：只加列，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义。
--  1) usage_records.purpose：本次调用判定的用途 chat | code | auxiliary；NULL = 旧记录、用途分流关闭或不经对话路由（媒体、听写等）。
--  2) usage_records.purpose_reason：判定原因，如 default、local_tools_used、tool_rounds、long_input、code_session、agent_task、
--     internal:title、line:default（选了线路，用途不参与选路）、disabled；末尾的 +fallback_all_routes 表示该用途没有路由、回退到了全部路由。
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS purpose text;
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS purpose_reason text;
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_purpose_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_purpose_check CHECK (purpose IS NULL OR purpose IN ('chat', 'code', 'auxiliary'));

-- +goose Down
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_purpose_check;
ALTER TABLE usage_records DROP COLUMN IF EXISTS purpose_reason;
ALTER TABLE usage_records DROP COLUMN IF EXISTS purpose;
