-- +goose Up
CREATE TABLE office_links(
  user_id uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  channel text NOT NULL,
  identity text,
  challenge text UNIQUE,
  expires_at timestamptz,
  PRIMARY KEY(user_id,channel),
  UNIQUE(channel,identity)
);
CREATE TABLE office_messages(
  channel text NOT NULL,
  message_id text NOT NULL,
  received_at timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY(channel,message_id)
);
CREATE INDEX office_messages_time ON office_messages(received_at);
CREATE TABLE office_decisions(
  code text PRIMARY KEY,
  actor uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  target uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  expires_at timestamptz NOT NULL DEFAULT now()+interval '10 minutes'
);
-- +goose Down
DROP TABLE office_decisions,office_messages,office_links;
