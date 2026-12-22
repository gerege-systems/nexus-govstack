-- +goose Up

-- A person this block has seen. Who they are elsewhere is encrypted, and
-- national_print finds them by it. seen has a fingerprint of each attribute, to
-- tell that one changed without keeping it.
CREATE TABLE people (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    national_print bytea NOT NULL UNIQUE,
    national_sealed bytea NOT NULL,
    seen jsonb DEFAULT '{}' NOT NULL,
    disabled_at timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL
);

-- What happened to an identity, for its audit and for those who are told.
CREATE TABLE history (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    at timestamptz DEFAULT clock_timestamp() NOT NULL,
    actor text NOT NULL,
    action text NOT NULL,
    detail jsonb DEFAULT '{}' NOT NULL
);
CREATE INDEX history_person ON history (person_id, at);

-- +goose StatementBegin
CREATE FUNCTION history_is_kept() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'the history of an identity is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER history_append_only BEFORE UPDATE OR DELETE ON history
    FOR EACH ROW EXECUTE FUNCTION history_is_kept();
CREATE TRIGGER history_no_truncate BEFORE TRUNCATE ON history
    FOR EACH STATEMENT EXECUTE FUNCTION history_is_kept();

-- Which system knows a person, and as part of which relying party ('' is the
-- system itself). Only these are told that the identity changed.
CREATE TABLE relations (
    person_id uuid NOT NULL REFERENCES people,
    system_id uuid NOT NULL,
    relying_party text NOT NULL,
    PRIMARY KEY (person_id, system_id, relying_party)
);

CREATE TABLE virtual_ids (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    print bytea NOT NULL UNIQUE,
    sealed bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    expires_at timestamptz,
    revoked_at timestamptz
);

CREATE TABLE aliases (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    print bytea NOT NULL,
    sealed bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    revoked_at timestamptz
);
CREATE UNIQUE INDEX aliases_one_person ON aliases (print) WHERE revoked_at IS NULL;

CREATE TABLE external_identities (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    issuer text NOT NULL,
    print bytea NOT NULL,
    sealed bytea NOT NULL,
    assurance text NOT NULL CHECK (assurance IN ('low', 'substantial', 'high')),
    linked_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    unlinked_at timestamptz
);
CREATE UNIQUE INDEX external_identities_one_person ON external_identities (issuer, print) WHERE unlinked_at IS NULL;

-- An OpenID Connect client. owner_id is the system whose key registered it.
CREATE TABLE clients (
    id text PRIMARY KEY,
    owner_id uuid NOT NULL,
    name text NOT NULL,
    relying_party text NOT NULL,
    logo_uri text NOT NULL,
    redirect_uris text[] NOT NULL,
    acrs text[] NOT NULL,
    claims text[] NOT NULL,
    public_key jsonb NOT NULL,
    active boolean DEFAULT true NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

-- One visit to /authorize. Its id is a secret of the page, so the table has the
-- hash; browser_hash is of the cookie that ties the page to its browser.
CREATE TABLE transactions (
    hash bytea PRIMARY KEY,
    browser_hash bytea,
    client_id text NOT NULL REFERENCES clients,
    redirect_uri text NOT NULL,
    state text DEFAULT '' NOT NULL,
    nonce text DEFAULT '' NOT NULL,
    scopes text[] NOT NULL,
    essential text[] DEFAULT '{}' NOT NULL,
    voluntary text[] DEFAULT '{}' NOT NULL,
    locales text[] DEFAULT '{}' NOT NULL,
    code_challenge text DEFAULT '' NOT NULL,
    expires_at timestamptz NOT NULL,
    completed_at timestamptz
);
CREATE INDEX transactions_expiry ON transactions (expires_at);

-- One try to find out who somebody is: for a transaction, or for a system that
-- asked for a verification.
CREATE TABLE attempts (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    transaction_hash bytea REFERENCES transactions ON DELETE CASCADE,
    system_id uuid,
    status text DEFAULT 'waiting' NOT NULL CHECK (status IN ('unlinked', 'linked', 'waiting', 'approved', 'refused', 'expired')),
    -- A wallet that takes part: the code it scans, then the id it goes on with.
    code_hash bytea UNIQUE,
    code_expires_at timestamptz,
    linked_hash bytea UNIQUE,
    linked_at timestamptz,
    failures integer DEFAULT 0 NOT NULL,
    -- The provider's session; NULL when there is none, which nobody is told.
    provider_state bytea,
    verification_code text DEFAULT '' NOT NULL,
    target_print bytea,
    polling_until timestamptz DEFAULT now() NOT NULL,
    -- Set when the person approved.
    person_id uuid REFERENCES people,
    attributes bytea,
    authenticated_at timestamptz,
    -- What the person let the client have.
    accepted_claims text[],
    accepted_scopes text[],
    -- A verification's questions, and their answers.
    purpose text DEFAULT '' NOT NULL,
    checks bytea,
    answers jsonb,
    created_at timestamptz DEFAULT now() NOT NULL,
    expires_at timestamptz NOT NULL,
    CHECK ((transaction_hash IS NULL) <> (system_id IS NULL))
);
CREATE INDEX attempts_transaction ON attempts (transaction_hash, created_at);
CREATE INDEX attempts_target ON attempts (target_print, created_at) WHERE target_print IS NOT NULL;
CREATE INDEX attempts_expiry ON attempts (expires_at);

-- An authorization code, and the access token it was exchanged for. A person's
-- attributes are here, encrypted, until the token ends.
CREATE TABLE grants (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    code_hash bytea NOT NULL UNIQUE,
    client_id text NOT NULL REFERENCES clients,
    person_id uuid NOT NULL REFERENCES people,
    redirect_uri text NOT NULL,
    nonce text NOT NULL,
    code_challenge text NOT NULL,
    scopes text[] NOT NULL,
    attributes bytea NOT NULL,
    authenticated_at timestamptz NOT NULL,
    used_at timestamptz,
    token_hash bytea UNIQUE,
    expires_at timestamptz NOT NULL
);
CREATE INDEX grants_expiry ON grants (expires_at);

CREATE TABLE signing_keys (
    id text PRIMARY KEY,
    sealed bytea NOT NULL,
    certificate bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    expires_at timestamptz NOT NULL
);

-- +goose Down
DROP TABLE signing_keys, grants, attempts, transactions, clients, external_identities, aliases, virtual_ids, relations, history, people;
DROP FUNCTION history_is_kept();
