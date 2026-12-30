-- +goose Up
CREATE TABLE IF NOT EXISTS operator_proposals (
  id         bigserial PRIMARY KEY,
  run_id     bigint NOT NULL REFERENCES operator_runs(id) ON DELETE CASCADE,
  created_at timestamptz NOT NULL DEFAULT now(),
  decided_at timestamptz,
  decided_by uuid REFERENCES users(id) ON DELETE SET NULL,
  status     text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'approved', 'rejected', 'failed')),
  kind       text NOT NULL,
  target     text NOT NULL,
  label      text NOT NULL DEFAULT '',
  reason     text NOT NULL DEFAULT '',
  choice     jsonb NOT NULL
);
CREATE INDEX IF NOT EXISTS operator_proposals_status_idx ON operator_proposals (status, created_at DESC);
CREATE INDEX IF NOT EXISTS operator_proposals_run_idx ON operator_proposals (run_id);

-- +goose Down
DROP TABLE IF EXISTS operator_proposals;
