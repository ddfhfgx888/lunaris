-- +goose Up
-- 客户运营统计：用量的客户端来源与场景（见 api/CHANGES.md 第 68 节）。只加列 / 表 / 索引，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义。
--  1) usage_records.client / chats.client / generations.client：发起端 web | windows | android | api | agent | unknown；
--     服务端按请求头 X-Lunaris-Client（客户端自报名称）→ X-Lunaris-Platform → User-Agent 推断，/v1 记 api、代理令牌记 agent。NULL = 旧数据（界面显示“未知”）。
--  2) usage_records.scene：场景 chat | code | project_thread | research | image | audio | background | title_summary | api | agent，各扣费点写入；NULL = 旧数据。
--  3) usage_records.tool_calls / tool_errors：本次回复里模型发起的工具调用数与其中出错的个数（工具调用成功率），旧数据为 0。
--  4) ops_rejections：因套餐限额 / 余额不足等在开始生成前被拒绝的请求（任务质量里的“超限”），只存用户、模型、场景、客户端与错误码。
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS client text;
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS scene text;
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS tool_calls int NOT NULL DEFAULT 0;
ALTER TABLE usage_records ADD COLUMN IF NOT EXISTS tool_errors int NOT NULL DEFAULT 0;
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_client_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_client_check CHECK (client IS NULL OR client IN ('web', 'windows', 'android', 'api', 'agent', 'unknown'));
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_scene_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_scene_check CHECK (scene IS NULL OR scene IN
  ('chat', 'code', 'project_thread', 'research', 'image', 'audio', 'background', 'title_summary', 'api', 'agent'));
CREATE INDEX IF NOT EXISTS usage_records_user_time ON usage_records (user_id, created_at);

ALTER TABLE chats ADD COLUMN IF NOT EXISTS client text;
ALTER TABLE chats DROP CONSTRAINT IF EXISTS chats_client_check;
ALTER TABLE chats ADD CONSTRAINT chats_client_check CHECK (client IS NULL OR client IN ('web', 'windows', 'android', 'api', 'agent', 'unknown'));

ALTER TABLE generations ADD COLUMN IF NOT EXISTS client text;

CREATE TABLE IF NOT EXISTS ops_rejections (
  id         bigserial PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  model_slug text NOT NULL DEFAULT '',
  scene      text,
  client     text,
  code       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS ops_rejections_time ON ops_rejections (created_at);

-- +goose Down
DROP TABLE IF EXISTS ops_rejections;
ALTER TABLE generations DROP COLUMN IF EXISTS client;
ALTER TABLE chats DROP CONSTRAINT IF EXISTS chats_client_check;
ALTER TABLE chats DROP COLUMN IF EXISTS client;
DROP INDEX IF EXISTS usage_records_user_time;
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_scene_check;
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_client_check;
ALTER TABLE usage_records DROP COLUMN IF EXISTS tool_errors;
ALTER TABLE usage_records DROP COLUMN IF EXISTS tool_calls;
ALTER TABLE usage_records DROP COLUMN IF EXISTS scene;
ALTER TABLE usage_records DROP COLUMN IF EXISTS client;
