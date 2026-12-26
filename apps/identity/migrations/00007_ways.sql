-- +goose Up

-- Ways to sign in besides the e-ID, which a person adds with it. A sign-in by
-- one of them asks the provider nothing, so what the provider said last is kept
-- (encrypted) for as long as there is one, and counts for 90 days.
ALTER TABLE people ADD COLUMN kept bytea, ADD COLUMN proved_at timestamptz,
    ADD COLUMN register_print bytea;
CREATE INDEX people_register ON people (register_print) WHERE register_print IS NOT NULL;

CREATE TABLE passkeys (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    credential_id bytea NOT NULL UNIQUE,
    credential jsonb NOT NULL,
    name text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    used_at timestamptz
);
CREATE INDEX passkeys_person ON passkeys (person_id);

-- An authenticator application on the person's phone (RFC 6238). step is the
-- last one used: a code works once. failures are those in a row.
CREATE TABLE authenticators (
    person_id uuid PRIMARY KEY REFERENCES people,
    sealed bytea NOT NULL,
    step bigint DEFAULT 0 NOT NULL,
    failures integer DEFAULT 0 NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    confirmed_at timestamptz,
    used_at timestamptz
);

-- What a device was asked to sign, until it answers.
ALTER TABLE transactions ADD COLUMN passkey jsonb;
ALTER TABLE sessions ADD COLUMN passkey jsonb;

-- +goose Down
ALTER TABLE sessions DROP COLUMN passkey;
ALTER TABLE transactions DROP COLUMN passkey;
DROP TABLE authenticators, passkeys;
DROP INDEX people_register;
ALTER TABLE people DROP COLUMN register_print, DROP COLUMN proved_at, DROP COLUMN kept;
