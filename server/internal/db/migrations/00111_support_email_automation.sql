-- +goose Up
-- 邮件客服自动化 + Cloudflare Email Worker 接入：
-- 复用既有 support_tickets / support_messages 表，严格增量扩展邮件线程字段、自动化状态、意图分类与人工队列。

ALTER TABLE support_tickets
  ADD COLUMN IF NOT EXISTS email_thread_root     text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS email_last_message_id text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS email_references      text[] NOT NULL DEFAULT '{}',
  ADD COLUMN IF NOT EXISTS email_from            text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS email_to              text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS automation_status     text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS queue                 text NOT NULL DEFAULT 'general',
  ADD COLUMN IF NOT EXISTS intent                text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS intent_confidence     real NOT NULL DEFAULT 0;

ALTER TABLE support_messages
  ADD COLUMN IF NOT EXISTS email_message_id  text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS email_in_reply_to text NOT NULL DEFAULT '',
  ADD COLUMN IF NOT EXISTS email_references  text[] NOT NULL DEFAULT '{}',
  ADD COLUMN IF NOT EXISTS email_attachments jsonb NOT NULL DEFAULT '[]';

CREATE UNIQUE INDEX IF NOT EXISTS support_messages_email_mid_uq
  ON support_messages (email_message_id) WHERE email_message_id <> '';
CREATE INDEX IF NOT EXISTS support_tickets_email_refs
  ON support_tickets USING gin (email_references);
CREATE INDEX IF NOT EXISTS support_tickets_queue_auto
  ON support_tickets (queue, automation_status, last_message_at DESC);

CREATE TABLE IF NOT EXISTS support_email_webhook_events (
  event_id    text PRIMARY KEY,
  message_id  text NOT NULL DEFAULT '',
  received_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS support_email_webhook_events_at ON support_email_webhook_events (received_at);

-- +goose Down
DROP TABLE IF EXISTS support_email_webhook_events;
DROP INDEX IF EXISTS support_tickets_queue_auto;
DROP INDEX IF EXISTS support_tickets_email_refs;
DROP INDEX IF EXISTS support_messages_email_mid_uq;
ALTER TABLE support_messages
  DROP COLUMN IF EXISTS email_attachments,
  DROP COLUMN IF EXISTS email_references,
  DROP COLUMN IF EXISTS email_in_reply_to,
  DROP COLUMN IF EXISTS email_message_id;
ALTER TABLE support_tickets
  DROP COLUMN IF EXISTS intent_confidence,
  DROP COLUMN IF EXISTS intent,
  DROP COLUMN IF EXISTS queue,
  DROP COLUMN IF EXISTS automation_status,
  DROP COLUMN IF EXISTS email_to,
  DROP COLUMN IF EXISTS email_from,
  DROP COLUMN IF EXISTS email_references,
  DROP COLUMN IF EXISTS email_last_message_id,
  DROP COLUMN IF EXISTS email_thread_root;
