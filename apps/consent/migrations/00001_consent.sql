-- +goose Up

-- The public halves of the keys that revisions were signed with.
CREATE TABLE signing_keys (
    id text PRIMARY KEY,
    public bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

-- Every state that a policy, an agreement and a consent record ever had, in the
-- order they came to be. Each is chained to the one before it, whatever that
-- one is about, and signed: one that is changed, taken out or put in shows.
CREATE TABLE revisions (
    id bigint PRIMARY KEY CHECK (id > 0), -- without gaps
    schema_name text NOT NULL,
    object_id text NOT NULL,
    snapshot text, -- NULL when a person asked to be forgotten; the hash stays
    hash text NOT NULL,
    at timestamptz NOT NULL,
    by_individual uuid,
    by_other text DEFAULT '' NOT NULL,
    predecessor_hash text DEFAULT '' NOT NULL,
    predecessor_signature text DEFAULT '' NOT NULL,
    previous_chain_hash text NOT NULL,
    chain_hash text NOT NULL,
    signature text NOT NULL,
    key_id text NOT NULL REFERENCES signing_keys
);
CREATE INDEX revisions_object ON revisions (schema_name, object_id, id);
CREATE INDEX revisions_individual ON revisions (by_individual) WHERE by_individual IS NOT NULL;
CREATE INDEX revisions_at ON revisions (at);

-- +goose StatementBegin
CREATE FUNCTION revisions_are_kept() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'UPDATE' THEN
        IF OLD.schema_name = 'ConsentRecord' AND NEW.snapshot IS NULL AND NEW.by_individual IS NULL
            AND to_jsonb(NEW) - 'snapshot' - 'by_individual' = to_jsonb(OLD) - 'snapshot' - 'by_individual' THEN
            RETURN NEW;
        END IF;
    END IF;
    RAISE EXCEPTION 'revisions are append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER revisions_append_only BEFORE UPDATE OR DELETE ON revisions
    FOR EACH ROW EXECUTE FUNCTION revisions_are_kept();
CREATE TRIGGER revisions_no_truncate BEFORE TRUNCATE ON revisions
    FOR EACH STATEMENT EXECUTE FUNCTION revisions_are_kept();

-- What a policy or an agreement says is in its revision and nowhere else, so
-- that what is read is what was signed.
CREATE TABLE policies (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    revision_id bigint REFERENCES revisions,
    deleted_at timestamptz
);

CREATE TABLE agreements (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    policy_id bigint NOT NULL REFERENCES policies,
    revision_id bigint REFERENCES revisions,
    active boolean NOT NULL,
    draft boolean NOT NULL,
    terminated_at timestamptz,
    CHECK (NOT active OR (NOT draft AND terminated_at IS NULL))
);
CREATE INDEX agreements_policy ON agreements (policy_id) WHERE terminated_at IS NULL;

-- A person, by a number of this block's own. Who that is in another system is
-- only in sealed; the fingerprint is for finding the same person again.
CREATE TABLE individuals (
    id uuid PRIMARY KEY,
    sealed bytea NOT NULL,
    fingerprint bytea UNIQUE,
    notify boolean DEFAULT true NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

CREATE TABLE records (
    id uuid PRIMARY KEY,
    agreement_id bigint NOT NULL REFERENCES agreements,
    agreement_revision_id bigint NOT NULL REFERENCES revisions,
    individual_id uuid NOT NULL REFERENCES individuals,
    opt_in boolean NOT NULL,
    state text DEFAULT 'unsigned' NOT NULL CHECK (state IN ('unsigned', 'signed')),
    signature_id bigint,
    forgettable boolean NOT NULL,
    revision_id bigint REFERENCES revisions,
    created_at timestamptz DEFAULT now() NOT NULL,
    CHECK ((state = 'signed') = (signature_id IS NOT NULL)),
    UNIQUE (agreement_revision_id, individual_id)
);
CREATE INDEX records_individual ON records (individual_id, agreement_id, agreement_revision_id);
CREATE INDEX records_agreement ON records (agreement_id, individual_id);
CREATE INDEX records_order ON records (created_at, id);

-- A signature names its signer, so it is sealed.
CREATE TABLE signatures (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    record_id uuid NOT NULL REFERENCES records ON DELETE CASCADE,
    sealed bytea NOT NULL,
    signed boolean NOT NULL,
    payload_hash bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX signatures_record ON signatures (record_id, id);
-- One signed payload counts once: it cannot bring back a consent that was
-- withdrawn after it.
CREATE UNIQUE INDEX signatures_once ON signatures (payload_hash) WHERE signed;

-- Agreements that changed and whose people are still to be told.
CREATE TABLE notices (
    revision_id bigint PRIMARY KEY REFERENCES revisions,
    agreement_id bigint NOT NULL REFERENCES agreements,
    change text NOT NULL,
    after uuid DEFAULT '00000000-0000-0000-0000-000000000000' NOT NULL
);

-- +goose Down
DROP TABLE notices, signatures, records, individuals, agreements, policies, revisions, signing_keys;
DROP FUNCTION revisions_are_kept();
