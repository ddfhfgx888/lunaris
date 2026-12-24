-- +goose Up
-- 模型路由分组：让不同用户 / 组织 / 套餐用同一个模型时走不同的渠道。
CREATE TABLE route_groups (
  id              uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name            text NOT NULL UNIQUE,
  description     text NOT NULL DEFAULT '',
  enabled         boolean NOT NULL DEFAULT true,
  is_default      boolean NOT NULL DEFAULT false,
  fallback_to_all boolean NOT NULL DEFAULT true,   -- 组内没有可用路由时回退到不分组的全部路由
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX route_groups_one_default ON route_groups (is_default) WHERE is_default;

CREATE TABLE route_group_members (
  group_id   uuid NOT NULL REFERENCES route_groups(id) ON DELETE CASCADE,
  channel_id uuid NOT NULL REFERENCES channels(id) ON DELETE CASCADE,
  priority   int,                                   -- 空 = 沿用路由自身的优先级
  weight     int CHECK (weight IS NULL OR weight >= 1),
  enabled    boolean NOT NULL DEFAULT true,
  PRIMARY KEY (group_id, channel_id)
);

CREATE TABLE route_group_bindings (
  group_id     uuid NOT NULL REFERENCES route_groups(id) ON DELETE CASCADE,
  subject_type text NOT NULL CHECK (subject_type IN ('user','org','plan')),
  subject_id   uuid NOT NULL,
  PRIMARY KEY (subject_type, subject_id)            -- 同一个对象只能绑一个组
);
CREATE INDEX route_group_bindings_group ON route_group_bindings (group_id);

-- +goose Down
DROP TABLE route_group_bindings, route_group_members, route_groups;
