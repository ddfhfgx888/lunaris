-- +goose Up
-- 定时任务：按计划自动让模型执行一段提示词，结果保存为一个新对话
CREATE TABLE scheduled_tasks (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id     uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  org_id      uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  name        text NOT NULL,
  prompt      text NOT NULL,
  model_slug  text NOT NULL,
  tools       text[] NOT NULL DEFAULT '{}',                -- 目前只允许 web_search
  schedule    jsonb NOT NULL,                              -- {"kind","time","dow","tz"}
  enabled     boolean NOT NULL DEFAULT true,
  last_run_at timestamptz,
  next_run_at timestamptz,                                 -- 停用时为空
  last_status text,                                        -- ok | error
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX scheduled_tasks_user ON scheduled_tasks (user_id, created_at);
CREATE INDEX scheduled_tasks_due ON scheduled_tasks (next_run_at) WHERE enabled;

CREATE TABLE scheduled_runs (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  task_id     uuid NOT NULL REFERENCES scheduled_tasks(id) ON DELETE CASCADE,
  chat_id     uuid REFERENCES chats(id) ON DELETE SET NULL,
  status      text NOT NULL DEFAULT 'running' CHECK (status IN ('running','ok','error')),
  started_at  timestamptz NOT NULL DEFAULT now(),
  finished_at timestamptz,
  error       text NOT NULL DEFAULT ''
);
CREATE INDEX scheduled_runs_task ON scheduled_runs (task_id, started_at DESC);

-- +goose Down
DROP TABLE scheduled_runs, scheduled_tasks;
