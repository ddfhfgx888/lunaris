-- +goose Up
-- 模型参数、思考档位、可用范围，以及“模型 → 渠道”的精细路由。

ALTER TABLE models
  ADD COLUMN max_output         int NOT NULL DEFAULT 0,          -- 单次最大输出 tokens，0 表示未设置
  ADD COLUMN temperature_min    numeric(5,2),
  ADD COLUMN temperature_max    numeric(5,2),
  ADD COLUMN top_p_min          numeric(5,2),
  ADD COLUMN top_p_max          numeric(5,2),
  ADD COLUMN supports_streaming boolean NOT NULL DEFAULT true,
  ADD COLUMN reasoning          jsonb,                           -- {type, levels[{id,label,value}], default, param}
  ADD COLUMN thinking_visibility text NOT NULL DEFAULT 'none' CHECK (thinking_visibility IN ('full','summary','none','encrypted')),
  ADD COLUMN input_modalities   text[] NOT NULL DEFAULT '{}',
  ADD COLUMN notes              text NOT NULL DEFAULT '',
  ADD COLUMN allowed_plan_ids   uuid[] NOT NULL DEFAULT '{}',    -- 空数组表示不限制
  ADD COLUMN allowed_org_ids    uuid[] NOT NULL DEFAULT '{}';

-- 模型的渠道不再唯一：models.channel_id / upstream_name 保留为“默认路由”的镜像，供老接口使用。
ALTER TABLE models ALTER COLUMN channel_id DROP NOT NULL;
ALTER TABLE models DROP CONSTRAINT models_channel_id_fkey;
ALTER TABLE models ADD CONSTRAINT models_channel_id_fkey FOREIGN KEY (channel_id) REFERENCES channels(id) ON DELETE SET NULL;

CREATE TABLE model_routes (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  model_id      uuid NOT NULL REFERENCES models(id) ON DELETE CASCADE,
  channel_id    uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  upstream_name text NOT NULL,
  priority      int NOT NULL DEFAULT 0,        -- 大的先用
  weight        int NOT NULL DEFAULT 1 CHECK (weight >= 1),
  enabled       boolean NOT NULL DEFAULT true,
  plan_ids      uuid[] NOT NULL DEFAULT '{}',  -- 非空：仅这些套餐的用户走此路由
  org_ids       uuid[] NOT NULL DEFAULT '{}',  -- 非空：仅这些组织走此路由
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX model_routes_model ON model_routes (model_id);
CREATE INDEX model_routes_channel ON model_routes (channel_id);

INSERT INTO model_routes (model_id, channel_id, upstream_name, priority, weight)
SELECT m.id, m.channel_id, m.upstream_name, c.priority, c.weight FROM models m JOIN channels c ON c.id = m.channel_id;

-- +goose Down
DROP TABLE model_routes;
ALTER TABLE models
  DROP COLUMN max_output, DROP COLUMN temperature_min, DROP COLUMN temperature_max, DROP COLUMN top_p_min, DROP COLUMN top_p_max,
  DROP COLUMN supports_streaming, DROP COLUMN reasoning, DROP COLUMN thinking_visibility, DROP COLUMN input_modalities,
  DROP COLUMN notes, DROP COLUMN allowed_plan_ids, DROP COLUMN allowed_org_ids;
