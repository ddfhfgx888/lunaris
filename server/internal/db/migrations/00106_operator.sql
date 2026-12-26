-- +goose Up
ALTER TABLE redeem_codes ADD COLUMN recipient uuid REFERENCES users(id) ON DELETE CASCADE, ADD COLUMN delivery text;
CREATE INDEX redeem_recipient ON redeem_codes(recipient) WHERE recipient IS NOT NULL;
CREATE TABLE operator_runs (
 id bigserial PRIMARY KEY, started timestamptz NOT NULL DEFAULT now(),
 finished timestamptz, preview boolean NOT NULL, report jsonb
);
CREATE TABLE operator_actions (
 id bigserial PRIMARY KEY, run_id bigint NOT NULL REFERENCES operator_runs(id),
 created timestamptz NOT NULL DEFAULT now(), kind text NOT NULL, target text NOT NULL,
 detail jsonb NOT NULL, discount int NOT NULL DEFAULT 0, expires timestamptz
);
CREATE INDEX operator_history ON operator_actions(kind,target,created);
-- +goose Down
DROP TABLE operator_actions, operator_runs;
ALTER TABLE redeem_codes DROP COLUMN recipient, DROP COLUMN delivery;
