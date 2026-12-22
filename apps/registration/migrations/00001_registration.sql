-- +goose Up

CREATE TABLE services (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    key text NOT NULL UNIQUE,
    draft jsonb NOT NULL, -- what the designer has, published or not
    enabled boolean DEFAULT false NOT NULL,
    created_by text NOT NULL,
    changed_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

-- A published version never changes: applications go by it to their end.
CREATE TABLE versions (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    service_id uuid NOT NULL REFERENCES services ON DELETE CASCADE,
    version integer NOT NULL, -- 0 is a draft that is being tried out
    model jsonb NOT NULL,
    published_by text NOT NULL,
    published_at timestamptz DEFAULT now() NOT NULL
);
CREATE UNIQUE INDEX versions_number ON versions (service_id, version) WHERE version > 0;

-- The forms of a version, by which GovStack's API knows its screens and roles.
CREATE TABLE eforms (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES versions ON DELETE CASCADE,
    part text NOT NULL, -- the screen's or the role's id
    is_role boolean NOT NULL,
    position integer NOT NULL,
    UNIQUE (version_id, is_role, part)
);

-- Lists to choose from, for every service.
CREATE TABLE catalogs (
    name text PRIMARY KEY,
    title jsonb NOT NULL,
    options jsonb NOT NULL,
    changed_by text NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

CREATE TABLE institutions (
    id text PRIMARY KEY,
    name jsonb NOT NULL,
    parent text REFERENCES institutions,
    changed_by text NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

-- Pictures of screens and templates.
CREATE TABLE pictures (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    type text NOT NULL,
    body bytea NOT NULL,
    created_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);

CREATE TABLE settings (
    one boolean DEFAULT true PRIMARY KEY CHECK (one),
    data jsonb NOT NULL,
    key bytea, -- with which the block signs in at the identity provider, sealed
    changed_by text DEFAULT '' NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

CREATE TABLE counters (
    name text PRIMARY KEY,
    value bigint NOT NULL
);

CREATE TABLE applications (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    number text UNIQUE, -- when it was sent
    service_id uuid NOT NULL REFERENCES services,
    version_id uuid NOT NULL REFERENCES versions,
    applicant bytea NOT NULL, -- a fingerprint: it may be a person's number
    state text NOT NULL CHECK (state IN ('draft', 'pending', 'payment', 'sentBack', 'approved', 'rejected')),
    trial boolean DEFAULT false NOT NULL,
    client text NOT NULL, -- through which system
    data bytea NOT NULL, -- who, their answers, and where it stands, sealed
    created_at timestamptz DEFAULT now() NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL,
    sent_at timestamptz,
    due_at timestamptz,
    ended_at timestamptz
);
CREATE INDEX applications_applicant ON applications (applicant, created_at DESC);
CREATE INDEX applications_service ON applications (service_id, created_at DESC);
CREATE INDEX applications_created ON applications (created_at DESC);

CREATE TABLE tasks (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    application_id uuid NOT NULL REFERENCES applications ON DELETE CASCADE,
    service_id uuid NOT NULL,
    role text NOT NULL,
    role_name text NOT NULL,
    registrations text[] NOT NULL, -- their names, for the statistics
    entity text NOT NULL,
    groups text[] NOT NULL,
    bot boolean NOT NULL,
    state text DEFAULT 'open' NOT NULL CHECK (state IN ('open', 'approved', 'rejected', 'sentBack', 'cancelled')),
    assignee text DEFAULT '' NOT NULL, -- the user name of who took it
    operator text DEFAULT '' NOT NULL, -- and their name
    trial boolean NOT NULL,
    note bytea, -- what was said with the decision, sealed
    created_at timestamptz DEFAULT now() NOT NULL,
    due_at timestamptz,
    closed_at timestamptz,
    -- of a bot
    next_at timestamptz,
    attempts integer DEFAULT 0 NOT NULL,
    problem text DEFAULT '' NOT NULL
);
CREATE INDEX tasks_open ON tasks (created_at) WHERE state = 'open';
CREATE UNIQUE INDEX tasks_once ON tasks (application_id, role) WHERE state = 'open';
CREATE INDEX tasks_application ON tasks (application_id, created_at);
CREATE INDEX tasks_closed ON tasks (closed_at) WHERE closed_at IS NOT NULL;
CREATE INDEX tasks_next ON tasks (next_at) WHERE next_at IS NOT NULL;

-- Files of applicants and of operators, and the results that were made.
CREATE TABLE documents (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    application_id uuid REFERENCES applications ON DELETE CASCADE, -- null until an application has it
    client text NOT NULL,
    document text DEFAULT '' NOT NULL, -- its id in the service
    given boolean DEFAULT false NOT NULL, -- a result, or an operator's
    result boolean DEFAULT false NOT NULL, -- a result that a registration gives
    meta bytea NOT NULL, -- its name and what an operator said of it, sealed
    type text NOT NULL,
    size integer NOT NULL,
    body bytea NOT NULL, -- sealed
    sha256 bytea NOT NULL,
    created_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    -- of a result that was handed over
    number text,
    code text UNIQUE, -- by which anybody can check it
    handed_at timestamptz, -- when the applicant got it
    valid_until date,
    revoked_at timestamptz
);
CREATE INDEX documents_application ON documents (application_id);
CREATE INDEX documents_loose ON documents (created_at) WHERE application_id IS NULL;

CREATE TABLE payments (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    application_id uuid NOT NULL REFERENCES applications ON DELETE CASCADE,
    fees jsonb NOT NULL, -- each fee, whose it is and its amount
    currency text NOT NULL,
    amount numeric(18, 2) NOT NULL CHECK (amount > 0),
    method text NOT NULL CHECK (method IN ('online', 'cash')),
    state text DEFAULT 'waiting' NOT NULL CHECK (state IN ('waiting', 'paid', 'failed')),
    reference text DEFAULT '' NOT NULL, -- the payment system's, or the receipt's number
    url text DEFAULT '' NOT NULL,
    created_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    paid_at timestamptz,
    next_at timestamptz -- when it is asked about again
);
CREATE INDEX payments_application ON payments (application_id);
CREATE INDEX payments_next ON payments (next_at) WHERE next_at IS NOT NULL;

CREATE TABLE messages (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    application_id uuid NOT NULL REFERENCES applications ON DELETE CASCADE,
    from_applicant boolean NOT NULL,
    body bytea NOT NULL, -- with its author's name, sealed
    created_at timestamptz DEFAULT now() NOT NULL,
    read_at timestamptz
);
CREATE INDEX messages_application ON messages (application_id, created_at);

-- Notices that go to applicants through another system.
CREATE TABLE notices (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    application_id uuid NOT NULL REFERENCES applications ON DELETE CASCADE,
    body bytea NOT NULL,
    attempts integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX notices_next ON notices (next_at);

-- People who are signed in at the portal.
CREATE TABLE sessions (
    id bytea PRIMARY KEY, -- a hash
    claims bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE TABLE logins (
    state bytea PRIMARY KEY, -- a hash
    secret bytea NOT NULL,
    expires_at timestamptz NOT NULL
);

-- What happened, and by whom. It has ids and states and nobody's answers.
CREATE TABLE log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at timestamptz DEFAULT clock_timestamp() NOT NULL,
    application_id uuid,
    service text DEFAULT '' NOT NULL,
    action text NOT NULL,
    actor text NOT NULL,
    person text DEFAULT '' NOT NULL,
    affiliation text DEFAULT '' NOT NULL,
    detail jsonb DEFAULT '{}' NOT NULL
);
CREATE INDEX log_application ON log (application_id, id);
CREATE INDEX log_at ON log (at);

-- It is only added to, until the time that it is kept for is over.
-- +goose StatementBegin
CREATE FUNCTION log_stays() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' AND OLD.at < now() - interval '30 days' AND current_setting('registration.expire', true) = 'on' THEN
        RETURN OLD;
    END IF;
    RAISE EXCEPTION 'the log is only added to';
END $$;
-- +goose StatementEnd
CREATE TRIGGER log_append_only BEFORE UPDATE OR DELETE ON log FOR EACH ROW EXECUTE FUNCTION log_stays();
CREATE TRIGGER log_no_truncate BEFORE TRUNCATE ON log FOR EACH STATEMENT EXECUTE FUNCTION log_stays();

-- +goose Down
DROP TABLE log, logins, sessions, notices, messages, payments, documents, tasks, applications, counters, settings, pictures, institutions, catalogs, eforms, versions, services;
DROP FUNCTION log_stays;
