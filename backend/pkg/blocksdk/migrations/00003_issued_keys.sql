-- +goose Up
-- A key that a person took for themselves in a sandbox: whose it is, and when it ends.
ALTER TABLE block_clients ADD COLUMN owner text DEFAULT '' NOT NULL, ADD COLUMN expires_at timestamptz;
CREATE INDEX block_clients_owner ON block_clients (owner) WHERE owner <> '';

-- +goose Down
DROP INDEX block_clients_owner;
ALTER TABLE block_clients DROP COLUMN owner, DROP COLUMN expires_at;
