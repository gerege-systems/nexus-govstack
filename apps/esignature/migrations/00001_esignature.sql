-- +goose Up

-- Somebody who signs with a name of their own choosing. Who they are is
-- encrypted, and national_print finds them by it.
CREATE TABLE people (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    national_print bytea NOT NULL UNIQUE,
    national_sealed bytea NOT NULL,
    pseudonym text NOT NULL UNIQUE,
    contact_sealed bytea,
    created_at timestamptz DEFAULT now() NOT NULL
);

-- The certificates people registered here. status is this block's own word: the
-- certificate itself ends at the authority that issued it.
CREATE TABLE certificates (
    id text PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    print bytea NOT NULL,
    sealed bytea NOT NULL,
    status text DEFAULT 'ACTIVE' NOT NULL CHECK (status IN ('ACTIVE', 'SUSPENDED', 'REVOKED')),
    reason text DEFAULT '' NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    UNIQUE (person_id, print)
);

-- Where a client's page is told that a signature is ready.
CREATE TABLE callbacks (
    url text PRIMARY KEY,
    client_id uuid NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

-- What people are asked for. choose: which certificate; sign: the PIN; finish:
-- the time stamp and the document, for which nobody is asked any more.
CREATE TABLE requests (
    id text PRIMARY KEY,
    client_id uuid NOT NULL,
    client_name text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('document', 'hash', 'certificate')),
    signature_type text NOT NULL CHECK (signature_type IN ('SCD', 'ONETIME')),
    person_print bytea,
    status text DEFAULT 'waiting' NOT NULL CHECK (status IN ('waiting', 'signed', 'refused', 'expired', 'failed')),
    step text NOT NULL CHECK (step IN ('choose', 'sign', 'finish', 'nobody')),
    code text DEFAULT '' NOT NULL,
    message text DEFAULT '' NOT NULL,
    nonce text DEFAULT '' NOT NULL,
    order_sealed bytea NOT NULL,
    state_sealed bytea,
    work_sealed bytea,
    result_sealed bytea,
    file_sealed bytea,
    certificate_id text,
    tries integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    finished_at timestamptz
);
CREATE INDEX requests_due ON requests (next_at) WHERE status = 'waiting';
CREATE INDEX requests_person ON requests (person_print, created_at);
CREATE INDEX requests_finished ON requests (finished_at);
-- A nonce that was used does not work again, unless nothing came of it.
CREATE UNIQUE INDEX requests_nonce ON requests (client_id, nonce) WHERE nonce <> '' AND status IN ('waiting', 'signed');

-- What came of every request, for the people and the auditors. Each line's hash
-- covers the one before it, and the block signs it.
CREATE TABLE log (
    id bigint PRIMARY KEY,
    at timestamptz NOT NULL,
    request_id text NOT NULL,
    person_print bytea NOT NULL,
    sealed bytea NOT NULL,
    previous text NOT NULL,
    hash text NOT NULL,
    signature text NOT NULL
);
CREATE INDEX log_person ON log (person_print, id);
CREATE INDEX log_request ON log (request_id);

-- +goose StatementBegin
CREATE FUNCTION log_is_kept() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'the log of signatures is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER log_append_only BEFORE UPDATE OR DELETE ON log
    FOR EACH ROW EXECUTE FUNCTION log_is_kept();
CREATE TRIGGER log_no_truncate BEFORE TRUNCATE ON log
    FOR EACH STATEMENT EXECUTE FUNCTION log_is_kept();

-- What the Messaging block still has to be given.
CREATE TABLE notices (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    sealed bytea NOT NULL,
    tries integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

-- +goose Down
DROP TABLE notices, log, requests, callbacks, certificates, people;
DROP FUNCTION log_is_kept();
