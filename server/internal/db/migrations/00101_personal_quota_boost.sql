-- +goose Up
ALTER TABLE users
  ADD COLUMN boost_5h integer NOT NULL DEFAULT 0 CHECK (boost_5h BETWEEN 0 AND 500),
  ADD COLUMN boost_7d integer NOT NULL DEFAULT 0 CHECK (boost_7d BETWEEN 0 AND 500),
  ADD COLUMN boost_until timestamptz;
-- +goose Down
ALTER TABLE users DROP COLUMN boost_5h, DROP COLUMN boost_7d, DROP COLUMN boost_until;
