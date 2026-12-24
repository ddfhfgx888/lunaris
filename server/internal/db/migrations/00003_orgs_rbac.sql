-- +goose Up
CREATE TABLE roles (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id      uuid REFERENCES organizations(id) ON DELETE CASCADE,  -- 为空表示内置角色
  key         text,                                                  -- 内置角色的固定标识
  name        text NOT NULL,
  permissions text[] NOT NULL DEFAULT '{}',
  created_at  timestamptz NOT NULL DEFAULT now()
);

INSERT INTO roles (id, key, name, permissions) VALUES
 ('00000000-0000-0000-0000-0000000000a1', 'owner',  '所有者',
  '{member:read,member:write,invite:create,role:write,usage:read,audit:read,org:write}'),
 ('00000000-0000-0000-0000-0000000000a2', 'admin',  '管理员',
  '{member:read,member:write,invite:create,usage:read,audit:read}'),
 ('00000000-0000-0000-0000-0000000000a3', 'member', '成员', '{}');

ALTER TABLE org_members ADD COLUMN role_id uuid REFERENCES roles(id);
UPDATE org_members SET role_id = CASE role
  WHEN 'owner' THEN '00000000-0000-0000-0000-0000000000a1'::uuid
  WHEN 'admin' THEN '00000000-0000-0000-0000-0000000000a2'::uuid
  ELSE '00000000-0000-0000-0000-0000000000a3'::uuid END;
ALTER TABLE org_members ALTER COLUMN role_id SET NOT NULL, DROP COLUMN role;

ALTER TABLE users ADD COLUMN last_org_id uuid;
ALTER TABLE user_sessions ADD COLUMN org_id uuid;
ALTER TABLE audit_logs ADD COLUMN org_id uuid;
CREATE INDEX audit_org ON audit_logs (org_id, id DESC);

CREATE TABLE invitations (
  id         uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id     uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  email      text,                               -- 为空表示任何持链接的人
  token_hash text NOT NULL UNIQUE,
  role_id    uuid NOT NULL REFERENCES roles(id),
  created_by uuid REFERENCES users(id),
  expires_at timestamptz NOT NULL,
  used_at    timestamptz,
  created_at timestamptz NOT NULL DEFAULT now()
);

-- +goose Down
DROP TABLE invitations;
ALTER TABLE audit_logs DROP COLUMN org_id;
ALTER TABLE user_sessions DROP COLUMN org_id;
ALTER TABLE users DROP COLUMN last_org_id;
ALTER TABLE org_members ADD COLUMN role text NOT NULL DEFAULT 'member';
ALTER TABLE org_members DROP COLUMN role_id;
DROP TABLE roles;
