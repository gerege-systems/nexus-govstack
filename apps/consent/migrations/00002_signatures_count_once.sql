-- +goose Up

-- The fingerprints of signed payloads whose record a person had forgotten. They
-- name nobody, and keep such a payload from being given again.
CREATE TABLE forgotten_payloads (
    payload_hash bytea PRIMARY KEY
);

-- When a person was last forgotten: what they signed before that is over.
ALTER TABLE individuals ADD COLUMN forgotten_at timestamptz;

-- +goose Down
ALTER TABLE individuals DROP COLUMN forgotten_at;
DROP TABLE forgotten_payloads;
