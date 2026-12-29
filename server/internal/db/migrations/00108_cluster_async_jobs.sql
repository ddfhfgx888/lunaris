-- +goose Up
-- 多集群节点元数据扩展（角色、集群名、区域、优雅摘流状态、活跃请求与任务数）
ALTER TABLE server_instances
    ADD COLUMN IF NOT EXISTS hostname        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS role            TEXT NOT NULL DEFAULT 'all',
    ADD COLUMN IF NOT EXISTS cluster_name    TEXT NOT NULL DEFAULT 'default',
    ADD COLUMN IF NOT EXISTS region          TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS version         TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS status          TEXT NOT NULL DEFAULT 'ready',
    ADD COLUMN IF NOT EXISTS started_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS active_requests INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS active_jobs     INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS meta            JSONB NOT NULL DEFAULT '{}'::jsonb;

-- 生成任务支持多节点分布式租约认领（图片/视频生成均可由独立 worker 或任意集群节点无冲突接管）
ALTER TABLE generations
    ADD COLUMN IF NOT EXISTS worker_instance TEXT,
    ADD COLUMN IF NOT EXISTS lease_until     TIMESTAMPTZ;

CREATE INDEX IF NOT EXISTS idx_generations_claim
    ON generations (status, lease_until, created_at)
    WHERE status IN ('queued', 'running');

-- 通用分布式异步任务队列（基于 PostgreSQL FOR UPDATE SKIP LOCKED，零强依赖 Redis）
CREATE TABLE IF NOT EXISTS async_jobs (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    queue           TEXT NOT NULL DEFAULT 'default',
    kind            TEXT NOT NULL,
    payload         JSONB NOT NULL DEFAULT '{}'::jsonb,
    status          TEXT NOT NULL DEFAULT 'queued'
                    CHECK (status IN ('queued', 'running', 'succeeded', 'failed', 'dead', 'canceled')),
    priority        INT NOT NULL DEFAULT 0,
    attempts        INT NOT NULL DEFAULT 0,
    max_attempts    INT NOT NULL DEFAULT 5,
    idempotency_key TEXT,
    run_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
    lease_until     TIMESTAMPTZ,
    worker_instance TEXT,
    last_error      TEXT NOT NULL DEFAULT '',
    result          JSONB,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at      TIMESTAMPTZ,
    finished_at     TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS idx_async_jobs_idempotency
    ON async_jobs (idempotency_key)
    WHERE idempotency_key IS NOT NULL AND idempotency_key <> '';

CREATE INDEX IF NOT EXISTS idx_async_jobs_claim
    ON async_jobs (queue, priority DESC, run_at ASC)
    WHERE status = 'queued';

CREATE INDEX IF NOT EXISTS idx_async_jobs_lease
    ON async_jobs (lease_until)
    WHERE status = 'running';

-- +goose Down
DROP TABLE IF EXISTS async_jobs;
DROP INDEX IF EXISTS idx_generations_claim;
ALTER TABLE generations
    DROP COLUMN IF EXISTS lease_until,
    DROP COLUMN IF EXISTS worker_instance;
ALTER TABLE server_instances
    DROP COLUMN IF EXISTS meta,
    DROP COLUMN IF EXISTS active_jobs,
    DROP COLUMN IF EXISTS active_requests,
    DROP COLUMN IF EXISTS started_at,
    DROP COLUMN IF EXISTS status,
    DROP COLUMN IF EXISTS region,
    DROP COLUMN IF EXISTS cluster_name,
    DROP COLUMN IF EXISTS version,
    DROP COLUMN IF EXISTS role,
    DROP COLUMN IF EXISTS hostname;
