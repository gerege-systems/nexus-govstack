-- +goose Up

-- Ordinary software proves itself with a secret instead of a key. A client has
-- one or the other.
ALTER TABLE clients ALTER COLUMN public_key DROP NOT NULL, ADD COLUMN secret_hash bytea,
    ADD CONSTRAINT clients_one_proof CHECK ((public_key IS NULL) <> (secret_hash IS NULL));

-- A browser in which a person has signed in: the next service does not ask
-- their phone again. The cookie has the secret, the table its hash. What the
-- provider said of the person is encrypted, and goes with the row.
CREATE TABLE sessions (
    hash bytea PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    attributes bytea NOT NULL,
    authenticated_at timestamptz NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX sessions_expiry ON sessions (expires_at);
CREATE INDEX sessions_person ON sessions (person_id);

-- What a person was asked for by a client, and what of it they gave, so that
-- they are asked once.
CREATE TABLE consents (
    person_id uuid NOT NULL REFERENCES people,
    client_id text NOT NULL REFERENCES clients,
    asked text[] NOT NULL,
    claims text[] NOT NULL,
    at timestamptz DEFAULT now() NOT NULL,
    PRIMARY KEY (person_id, client_id)
);

ALTER TABLE transactions ADD COLUMN ask_consent boolean DEFAULT false NOT NULL;

-- +goose Down
ALTER TABLE transactions DROP COLUMN ask_consent;
DROP TABLE consents, sessions;
DELETE FROM transactions WHERE client_id IN (SELECT id FROM clients WHERE secret_hash IS NOT NULL);
DELETE FROM grants WHERE client_id IN (SELECT id FROM clients WHERE secret_hash IS NOT NULL);
DELETE FROM clients WHERE secret_hash IS NOT NULL;
ALTER TABLE clients DROP COLUMN secret_hash, ALTER COLUMN public_key SET NOT NULL;
