-- +goose Up
-- 远程控制“我的电脑”阶段 1：设备注册与凭据、对话绑定设备、远程操作审计、套餐门控（见 docs/remote-control-design.md、api/CHANGES.md §50）。
-- 设备：proto=2 的桌面客户端首次连接 /ws 时注册；服务端只保存设备密钥的 SHA-256（用作 HMAC 挑战的密钥）。
CREATE TABLE IF NOT EXISTS devices (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  user_id        uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  name           text NOT NULL,
  platform       text NOT NULL DEFAULT 'windows',
  version        text NOT NULL DEFAULT '',
  proto          int  NOT NULL DEFAULT 2,
  secret_hash    text NOT NULL,
  remote_enabled boolean NOT NULL DEFAULT false,        -- 电脑端“允许远程控制”开关的镜像，以电脑端上报为准
  remote_max     text NOT NULL DEFAULT 'ask',           -- 电脑端允许的最高远程权限档 plan|ask|auto
  roots          jsonb NOT NULL DEFAULT '[]'::jsonb,    -- 电脑端上报的、允许远程访问的授权目录（只有 id 与显示名）
  last_ip        text,
  created_at     timestamptz NOT NULL DEFAULT now(),
  last_seen_at   timestamptz,
  revoked_at     timestamptz
);
CREATE INDEX IF NOT EXISTS devices_user ON devices (user_id, created_at);

-- 对话绑定的设备（远程控制）；之后每一轮都只发往这台设备
ALTER TABLE chats ADD COLUMN IF NOT EXISTS device_id uuid REFERENCES devices(id) ON DELETE SET NULL;

-- 远程操作审计：只有摘要与哈希，不含文件内容或命令输出
CREATE TABLE IF NOT EXISTS remote_audit (
  id              bigserial PRIMARY KEY,
  user_id         uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  device_id       uuid REFERENCES devices(id) ON DELETE SET NULL,
  device_name     text NOT NULL DEFAULT '',
  chat_id         uuid,
  origin_platform text NOT NULL DEFAULT '',
  origin_ip       text,
  tool            text NOT NULL,
  args_summary    text NOT NULL DEFAULT '',
  args_hash       text NOT NULL DEFAULT '',
  result_summary  text NOT NULL DEFAULT '',
  result_hash     text NOT NULL DEFAULT '',
  result_chars    int  NOT NULL DEFAULT 0,
  confirm         text NOT NULL DEFAULT 'none',          -- none|device|origin|origin_stepup
  result          text NOT NULL,                         -- ok|error|denied|timeout|cancelled|unknown
  error           text,
  duration_ms     int  NOT NULL DEFAULT 0,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS remote_audit_user ON remote_audit (user_id, id DESC);

-- 套餐限额：设备数、每天远程调用次数（0 = 不限，与其它限额一致）
ALTER TABLE plans ADD COLUMN IF NOT EXISTS max_devices int NOT NULL DEFAULT 0;
ALTER TABLE plans ADD COLUMN IF NOT EXISTS remote_calls_per_day int NOT NULL DEFAULT 0;

-- 预置六档：remoteControl 缺省关（与其它缺省开的开关不同），只给 plus 及以上显式开启；
-- plus 只读（remoteWrite=false），pro 起完整。只在套餐还没有这两个键时写入，不覆盖管理员的改动。
UPDATE plans SET features = features || '{"remoteControl": false, "remoteWrite": false}'::jsonb
 WHERE slug = 'free' AND NOT (features ? 'remoteControl');
UPDATE plans SET features = features || '{"remoteControl": true, "remoteWrite": false}'::jsonb
 WHERE slug = 'plus' AND NOT (features ? 'remoteControl');
UPDATE plans SET features = features || '{"remoteControl": true, "remoteWrite": true}'::jsonb
 WHERE slug IN ('pro','elite','ultra','max') AND NOT (features ? 'remoteControl');
UPDATE plans SET max_devices = v.d, remote_calls_per_day = v.c
  FROM (VALUES ('free',1,0), ('plus',2,200), ('pro',3,1000), ('elite',5,3000), ('ultra',10,10000), ('max',10,0)) AS v(slug, d, c)
 WHERE plans.slug = v.slug AND plans.max_devices = 0 AND plans.remote_calls_per_day = 0;

-- +goose Down
ALTER TABLE plans DROP COLUMN IF EXISTS remote_calls_per_day;
ALTER TABLE plans DROP COLUMN IF EXISTS max_devices;
DROP TABLE IF EXISTS remote_audit;
ALTER TABLE chats DROP COLUMN IF EXISTS device_id;
DROP TABLE IF EXISTS devices;
