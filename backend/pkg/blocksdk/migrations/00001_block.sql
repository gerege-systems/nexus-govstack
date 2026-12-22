-- What every building block has beside its own tables. The names begin with
-- block_ so that they never meet a block's.

-- +goose Up
CREATE TABLE block_clients (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    name varchar(200) NOT NULL CHECK (length(btrim(name)) > 0),
    -- SHA-256 of the key. The key itself is shown once and kept nowhere.
    key_hash bytea NOT NULL UNIQUE,
    permissions text[] NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    revoked_at timestamptz
);

CREATE TABLE block_audit (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at timestamptz DEFAULT now() NOT NULL,
    actor text NOT NULL,
    action text NOT NULL,
    target text NOT NULL,
    detail jsonb DEFAULT '{}' NOT NULL
);

-- +goose StatementBegin
CREATE FUNCTION block_audit_is_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'the audit log is append-only';
END $$;
-- +goose StatementEnd
CREATE TRIGGER block_audit_append_only BEFORE UPDATE OR DELETE OR TRUNCATE ON block_audit
    FOR EACH STATEMENT EXECUTE FUNCTION block_audit_is_append_only();

CREATE TABLE block_subscriptions (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    client_id uuid NOT NULL REFERENCES block_clients,
    url text NOT NULL,
    events text[] NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX block_subscriptions_client ON block_subscriptions (client_id);

CREATE TABLE block_events (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    body bytea NOT NULL, -- as signed and sent, the same in every attempt
    type text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX block_events_age ON block_events (created_at);

CREATE TABLE block_deliveries (
    event_id uuid NOT NULL REFERENCES block_events ON DELETE CASCADE,
    subscription_id uuid NOT NULL REFERENCES block_subscriptions ON DELETE CASCADE,
    attempts integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL,
    last_result text DEFAULT '' NOT NULL,
    delivered_at timestamptz,
    failed_at timestamptz, -- out of attempts
    PRIMARY KEY (event_id, subscription_id)
);
CREATE INDEX block_deliveries_due ON block_deliveries (next_at) WHERE delivered_at IS NULL AND failed_at IS NULL;
CREATE INDEX block_deliveries_subscription ON block_deliveries (subscription_id);

-- Events another block sent here, so that a repeated one is handled once.
CREATE TABLE block_received (
    source text NOT NULL,
    id text NOT NULL,
    at timestamptz DEFAULT now() NOT NULL,
    PRIMARY KEY (source, id)
);
CREATE INDEX block_received_age ON block_received (at);

-- +goose Down
DROP TABLE block_received, block_deliveries, block_events, block_subscriptions, block_audit, block_clients;
DROP FUNCTION block_audit_is_append_only();
