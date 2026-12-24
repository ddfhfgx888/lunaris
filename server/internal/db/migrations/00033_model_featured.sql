-- +goose Up
-- 模型“推荐”标记（模型选择器的“常用”里优先显示，见 api/CHANGES.md §62）。只加列，重复执行安全。
ALTER TABLE models ADD COLUMN IF NOT EXISTS featured boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE models DROP COLUMN IF EXISTS featured;
