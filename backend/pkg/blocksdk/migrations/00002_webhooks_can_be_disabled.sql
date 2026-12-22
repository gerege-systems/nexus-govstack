-- +goose Up
ALTER TABLE block_subscriptions ADD COLUMN disabled boolean DEFAULT false NOT NULL;

-- +goose Down
ALTER TABLE block_subscriptions DROP COLUMN disabled;
