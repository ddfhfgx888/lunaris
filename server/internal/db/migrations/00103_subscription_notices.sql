-- +goose Up
ALTER TABLE subscriptions ADD COLUMN reminded_until timestamptz;
CREATE INDEX subscription_notice_due ON subscriptions(ends_at)
 WHERE canceled_at IS NULL AND reminded_until IS DISTINCT FROM ends_at;
-- +goose Down
DROP INDEX subscription_notice_due;
ALTER TABLE subscriptions DROP COLUMN reminded_until;
