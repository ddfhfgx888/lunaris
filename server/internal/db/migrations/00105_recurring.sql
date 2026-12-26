-- +goose Up
CREATE TABLE recurring_accounts(
 user_id uuid PRIMARY KEY REFERENCES users(id) ON DELETE RESTRICT,
 ref text UNIQUE NOT NULL,
 plan_id uuid NOT NULL REFERENCES plans(id),
 price text NOT NULL,
 reserved_at timestamptz NOT NULL DEFAULT now(),
 customer text NOT NULL DEFAULT '',
 external_id text UNIQUE,
 status text NOT NULL DEFAULT 'pending',
 cancel_at_end boolean NOT NULL DEFAULT false,
 paid_until timestamptz,
 local_id uuid REFERENCES subscriptions(id) ON DELETE SET NULL
);
CREATE TABLE recurring_receipts (
 invoice text PRIMARY KEY,
 user_id uuid NOT NULL REFERENCES users(id),
 external_id text NOT NULL,
 currency text NOT NULL,
 amount bigint NOT NULL,
 paid_until timestamptz NOT NULL,
 created_at timestamptz NOT NULL DEFAULT now()
);
-- +goose Down
DROP TABLE recurring_receipts,recurring_accounts;
