-- +goose Up

-- What a client asked for: one message to one or many, now, later or again and
-- again. The text and the addresses are only in sealed, and only while a round
-- of it is still to come.
CREATE TABLE requests (
    id uuid PRIMARY KEY,
    client_id uuid NOT NULL REFERENCES block_clients,
    transaction_id varchar(200) DEFAULT '' NOT NULL,
    hash bytea NOT NULL,
    channel text NOT NULL CHECK (channel IN ('email', 'sms')),
    priority smallint NOT NULL CHECK (priority IN (0, 1)), -- 0 is an emergency
    recipients integer NOT NULL CHECK (recipients > 0),
    sealed bytea,
    next_at timestamptz,
    repeat_seconds bigint CHECK (repeat_seconds >= 60),
    repeat_until timestamptz,
    created_at timestamptz DEFAULT now() NOT NULL,
    cancelled_at timestamptz,
    CHECK ((next_at IS NULL) = (sealed IS NULL)),
    CHECK ((repeat_seconds IS NULL) = (repeat_until IS NULL))
);
CREATE UNIQUE INDEX requests_transaction ON requests (client_id, transaction_id) WHERE transaction_id <> '';
CREATE INDEX requests_hash ON requests (client_id, hash, created_at);
CREATE INDEX requests_due ON requests (priority, next_at) WHERE next_at IS NOT NULL;

-- One message to one recipient. sealed is emptied when it is over.
CREATE TABLE messages (
    id uuid PRIMARY KEY,
    request_id uuid NOT NULL REFERENCES requests ON DELETE CASCADE,
    channel text NOT NULL,
    priority smallint NOT NULL,
    destination bytea NOT NULL, -- a fingerprint of the address
    sealed bytea,
    state text DEFAULT 'processing' NOT NULL CHECK (state IN ('processing', 'deferred', 'bounced', 'not_sent', 'delivered')),
    attempts integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL,
    reason text DEFAULT '' NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    finished_at timestamptz
);
CREATE INDEX messages_request ON messages (request_id);
CREATE INDEX messages_due ON messages (channel, priority, next_at) WHERE state IN ('processing', 'deferred');

-- +goose Down
DROP TABLE messages, requests;
