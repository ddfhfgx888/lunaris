-- +goose Up
-- 图片 / 视频生成：模型媒体配置、套餐限额、生成任务、输出文件与分享。
ALTER TABLE models ADD COLUMN media jsonb;

ALTER TABLE plans ADD COLUMN max_generations_per_day int NOT NULL DEFAULT 0;  -- 0 = 不限
ALTER TABLE plans ADD COLUMN max_media_storage_mb    int NOT NULL DEFAULT 0;  -- 0 = 不限

CREATE TABLE generations (
  id                 uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id             uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id            uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  kind               text NOT NULL CHECK (kind IN ('image','video')),
  model_slug         text NOT NULL,
  prompt             text NOT NULL,
  params             jsonb NOT NULL DEFAULT '{}',
  reference_file_ids uuid[] NOT NULL DEFAULT '{}',
  status             text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','succeeded','failed','canceled')),
  progress           int NOT NULL DEFAULT 0,
  error              text NOT NULL DEFAULT '',
  adapter            text NOT NULL DEFAULT '',
  channel_id         uuid,                       -- 视频：提交成功的渠道，重启后据此继续轮询
  upstream_name      text NOT NULL DEFAULT '',
  upstream_task_id   text,
  n_outputs          int NOT NULL DEFAULT 0,
  credits            bigint NOT NULL DEFAULT 0,
  chat_id            uuid,
  message_id         uuid,
  project_id         uuid,
  created_at         timestamptz NOT NULL DEFAULT now(),
  started_at         timestamptz,
  finished_at        timestamptz
);
CREATE INDEX generations_user_created ON generations (user_id, created_at DESC, id DESC);
CREATE INDEX generations_created ON generations (created_at DESC, id DESC);
CREATE INDEX generations_active ON generations (status) WHERE status IN ('queued','running');

CREATE TABLE generation_outputs (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  generation_id  uuid NOT NULL REFERENCES generations(id) ON DELETE CASCADE,
  idx            int NOT NULL,
  file_name      text NOT NULL,
  mime           text NOT NULL,
  size           bigint NOT NULL DEFAULT 0,
  width          int NOT NULL DEFAULT 0,
  height         int NOT NULL DEFAULT 0,
  duration_sec   int NOT NULL DEFAULT 0,
  thumb_name     text,
  UNIQUE (generation_id, idx)
);

CREATE TABLE generation_shares (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  generation_id uuid NOT NULL REFERENCES generations(id) ON DELETE CASCADE,
  owner_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  shared_with   uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  created_at    timestamptz NOT NULL DEFAULT now(),
  UNIQUE (generation_id, shared_with)
);
CREATE INDEX generation_shares_with ON generation_shares (shared_with, created_at DESC);

-- +goose Down
DROP TABLE generation_shares, generation_outputs, generations;
ALTER TABLE plans DROP COLUMN max_media_storage_mb, DROP COLUMN max_generations_per_day;
ALTER TABLE models DROP COLUMN media;
