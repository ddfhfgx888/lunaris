-- +goose Up
-- 精细套餐：描述、默认套餐、并发上限、容量与数量限制；功能开关继续放在 features（缺省 = 开启）。
ALTER TABLE plans
  ADD COLUMN description         text NOT NULL DEFAULT '',
  ADD COLUMN is_default          boolean NOT NULL DEFAULT false,
  ADD COLUMN concurrency         int NOT NULL DEFAULT 0 CHECK (concurrency >= 0),
  ADD COLUMN max_projects        int NOT NULL DEFAULT 0 CHECK (max_projects >= 0),
  ADD COLUMN max_storage_mb      int NOT NULL DEFAULT 0 CHECK (max_storage_mb >= 0),
  ADD COLUMN max_file_mb         int NOT NULL DEFAULT 0 CHECK (max_file_mb >= 0),
  ADD COLUMN max_scheduled_tasks int NOT NULL DEFAULT 0 CHECK (max_scheduled_tasks >= 0),
  ADD COLUMN max_api_keys        int NOT NULL DEFAULT 0 CHECK (max_api_keys >= 0);

-- 最多一个默认套餐
CREATE UNIQUE INDEX plans_one_default ON plans (is_default) WHERE is_default;

-- +goose Down
DROP INDEX plans_one_default;
ALTER TABLE plans
  DROP COLUMN description, DROP COLUMN is_default, DROP COLUMN concurrency, DROP COLUMN max_projects,
  DROP COLUMN max_storage_mb, DROP COLUMN max_file_mb, DROP COLUMN max_scheduled_tasks, DROP COLUMN max_api_keys;
