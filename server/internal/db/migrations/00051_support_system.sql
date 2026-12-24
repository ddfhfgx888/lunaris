-- +goose Up
-- 客服系统：独立客服坐席账号（与用户表完全隔离）、丰富细粒度权限、工单会话、消息与工具记录、快捷话术及客服操作审计。
-- 只加表 / 加索引，全部 IF NOT EXISTS，重复执行安全。

-- 1. 独立客服坐席账号
CREATE TABLE IF NOT EXISTS support_agents (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  username       text NOT NULL UNIQUE,
  display_name   text NOT NULL,
  password_hash  text NOT NULL,
  status         text NOT NULL DEFAULT 'active' CHECK (status IN ('active','disabled')),
  online         boolean NOT NULL DEFAULT false,
  max_concurrent int NOT NULL DEFAULT 20,
  permissions    text[] NOT NULL DEFAULT '{}',
  token_version  int NOT NULL DEFAULT 1,
  note           text NOT NULL DEFAULT '',
  last_login_at  timestamptz,
  last_seen_at   timestamptz,
  created_by     uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS support_agents_status ON support_agents (status, online);

-- 2. 客服会话 / 工单（支持登录用户与官网/登录页访客）
CREATE TABLE IF NOT EXISTS support_tickets (
  id                   uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  ticket_no            bigserial UNIQUE,
  user_id              uuid REFERENCES users(id) ON DELETE SET NULL,
  guest_token_hash     text NOT NULL DEFAULT '',
  guest_email          text NOT NULL DEFAULT '',
  guest_name           text NOT NULL DEFAULT '',
  source               text NOT NULL DEFAULT 'app',          -- app | landing | login | billing
  category             text NOT NULL DEFAULT 'general',      -- account | billing | model | desktop | general
  subject              text NOT NULL DEFAULT '',
  status               text NOT NULL DEFAULT 'open' CHECK (status IN ('open','waiting_human','resolved','closed')),
  handler_mode         text NOT NULL DEFAULT 'ai' CHECK (handler_mode IN ('ai','human')),
  assigned_agent_id    uuid REFERENCES support_agents(id) ON DELETE SET NULL,
  priority             text NOT NULL DEFAULT 'normal' CHECK (priority IN ('low','normal','high','urgent')),
  handoff_summary      text NOT NULL DEFAULT '',
  rating               int,
  rating_note          text NOT NULL DEFAULT '',
  last_message_preview text NOT NULL DEFAULT '',
  last_message_at      timestamptz NOT NULL DEFAULT now(),
  unread_for_agent     int NOT NULL DEFAULT 0,
  unread_for_user      int NOT NULL DEFAULT 0,
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  closed_at            timestamptz
);
CREATE INDEX IF NOT EXISTS support_tickets_user ON support_tickets (user_id, updated_at DESC) WHERE user_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS support_tickets_queue ON support_tickets (status, handler_mode, last_message_at DESC);
CREATE INDEX IF NOT EXISTS support_tickets_agent ON support_tickets (assigned_agent_id, updated_at DESC) WHERE assigned_agent_id IS NOT NULL;

-- 3. 客服消息（含内部备注与 AI 工具执行记录）
CREATE TABLE IF NOT EXISTS support_messages (
  id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  ticket_id     uuid NOT NULL REFERENCES support_tickets(id) ON DELETE CASCADE,
  sender_type   text NOT NULL CHECK (sender_type IN ('user','guest','ai','agent','system')),
  sender_id     text NOT NULL DEFAULT '',
  sender_name   text NOT NULL DEFAULT '',
  content       text NOT NULL DEFAULT '',
  internal_note boolean NOT NULL DEFAULT false,
  tool_actions  jsonb NOT NULL DEFAULT '[]',
  created_at    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS support_messages_ticket ON support_messages (ticket_id, created_at ASC);

-- 4. 快捷话术模板
CREATE TABLE IF NOT EXISTS support_quick_replies (
  id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title       text NOT NULL,
  shortcut    text NOT NULL DEFAULT '',
  category    text NOT NULL DEFAULT 'general',
  content     text NOT NULL,
  created_by  text NOT NULL DEFAULT '',
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);

-- 5. 客服操作审计日志（记录每一次客服对用户账号、额度、套餐、订单、密码的变更）
CREATE TABLE IF NOT EXISTS support_audit_logs (
  id             bigserial PRIMARY KEY,
  agent_id       uuid REFERENCES support_agents(id) ON DELETE SET NULL,
  agent_name     text NOT NULL DEFAULT '',
  ticket_id      uuid REFERENCES support_tickets(id) ON DELETE SET NULL,
  target_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
  action         text NOT NULL,
  reason         text NOT NULL DEFAULT '',
  detail         jsonb NOT NULL DEFAULT '{}',
  created_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS support_audit_logs_agent ON support_audit_logs (agent_id, id DESC);
CREATE INDEX IF NOT EXISTS support_audit_logs_user ON support_audit_logs (target_user_id, id DESC);

-- +goose Down
