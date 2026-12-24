-- +goose Up
-- 视频理解（上传视频 / 平台链接）：任务表、产物表（原件、关键帧）、套餐“单个视频时长上限”、用量场景 video。
-- 见 api/CHANGES.md 第 73 节。只加表 / 加列 / 加索引 / 放宽约束，全部 IF NOT EXISTS，重复执行安全，不改已有字段含义。

CREATE TABLE IF NOT EXISTS video_jobs (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id        uuid,
  user_id       uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  chat_id       uuid,                                  -- 来自聊天附件时记录（可空）
  file_id       uuid,                                  -- 来自已上传文件（/files）时记录；文件本身归用户管理，不随任务删除
  source_kind   text NOT NULL CHECK (source_kind IN ('upload','file','link')),
  source_url    text,                                  -- link：规范化后的地址
  platform      text,                                  -- link：平台标识（youtube / bilibili …）
  title         text NOT NULL DEFAULT '',              -- 文件名或链接标题
  status        text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','done','failed','canceled')),
  stage         text NOT NULL DEFAULT '',              -- probe | media | transcribe | summary | link
  progress      int  NOT NULL DEFAULT 0,               -- 0–100
  duration_ms   bigint,
  meta          jsonb NOT NULL DEFAULT '{}',           -- 分辨率、编码、格式；link：作者、封面、发布时间…
  result        jsonb,                                 -- {transcript:{segments,chars,lang,source}, frames:[{n,t,w,h}], summary, warnings}
  want_summary  boolean NOT NULL DEFAULT false,
  error_code    text,
  error_msg     text,                                  -- 中文，可直接展示，不含内部细节
  cost_micro    bigint NOT NULL DEFAULT 0,             -- 已计费金额（处理费 + 转写费 + 摘要费）
  attempts      int  NOT NULL DEFAULT 0,
  lease_until   timestamptz,                           -- 领取租约（FOR UPDATE SKIP LOCKED；过期可被重新领取）
  worker_id     text,
  source_expires_at timestamptz,                       -- 原件保留到期（默认处理完成后 24 小时）
  expires_at    timestamptz,                           -- 产物保留到期（默认 30 天）
  started_at    timestamptz,
  finished_at   timestamptz,
  created_at    timestamptz NOT NULL DEFAULT now(),
  updated_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS video_jobs_queue   ON video_jobs (status, created_at) WHERE status IN ('queued','running');
CREATE INDEX IF NOT EXISTS video_jobs_user    ON video_jobs (user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS video_jobs_file    ON video_jobs (user_id, file_id) WHERE file_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS video_jobs_expires ON video_jobs (expires_at) WHERE expires_at IS NOT NULL;

-- 产物：上传的原件（kind=source，默认 24 小时删除）与关键帧（kind=frame，JPEG，随任务保留期删除）
CREATE TABLE IF NOT EXISTS video_assets (
  id         bigserial PRIMARY KEY,
  job_id     uuid NOT NULL REFERENCES video_jobs(id) ON DELETE CASCADE,
  kind       text NOT NULL CHECK (kind IN ('source','frame')),
  idx        int  NOT NULL DEFAULT 0,
  mime       text NOT NULL DEFAULT '',
  t_ms       bigint NOT NULL DEFAULT 0,
  width      int  NOT NULL DEFAULT 0,
  height     int  NOT NULL DEFAULT 0,
  size       bigint NOT NULL DEFAULT 0,
  data       bytea NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX IF NOT EXISTS video_assets_job_kind_idx ON video_assets (job_id, kind, idx);

-- 公开链接的解析缓存（只存公开元数据与官方字幕，跨用户共享，默认 7 天）
CREATE TABLE IF NOT EXISTS media_link_cache (
  url_key     text PRIMARY KEY,                        -- 规范化后的地址
  platform    text NOT NULL,
  meta        jsonb NOT NULL DEFAULT '{}',
  transcript  jsonb,                                   -- 官方字幕（含自动字幕）{segments, lang, source}
  created_at  timestamptz NOT NULL DEFAULT now(),
  expires_at  timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS media_link_cache_expires ON media_link_cache (expires_at);

-- 套餐：单个视频时长上限（分钟，0 = 不限）。新加列时按 slug 预置：free 5 / plus 20 / pro 60 / elite 及以上 120（自建套餐保持 0 = 不限）。
-- +goose StatementBegin
DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='plans' AND column_name='max_video_minutes') THEN
    ALTER TABLE plans ADD COLUMN max_video_minutes int NOT NULL DEFAULT 0;
    UPDATE plans SET max_video_minutes = CASE slug WHEN 'free' THEN 5 WHEN 'plus' THEN 20 WHEN 'pro' THEN 60 ELSE 120 END
     WHERE slug IN ('free','plus','pro','elite','ultra','max');
  END IF;
END $$;
-- +goose StatementEnd

-- 用量场景新增 video（视频处理费、视频转写费、视频摘要费）
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_scene_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_scene_check CHECK (scene IS NULL OR scene IN
  ('chat', 'code', 'project_thread', 'research', 'image', 'audio', 'background', 'title_summary', 'api', 'agent', 'video'));

-- +goose Down
ALTER TABLE usage_records DROP CONSTRAINT IF EXISTS usage_records_scene_check;
ALTER TABLE usage_records ADD CONSTRAINT usage_records_scene_check CHECK (scene IS NULL OR scene IN
  ('chat', 'code', 'project_thread', 'research', 'image', 'audio', 'background', 'title_summary', 'api', 'agent')) NOT VALID;
ALTER TABLE plans DROP COLUMN IF EXISTS max_video_minutes;
DROP TABLE IF EXISTS media_link_cache;
DROP TABLE IF EXISTS video_assets;
DROP TABLE IF EXISTS video_jobs;
