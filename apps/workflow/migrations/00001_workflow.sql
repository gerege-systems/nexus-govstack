-- +goose Up

CREATE TABLE processes (
    key text PRIMARY KEY,
    name text NOT NULL,
    draft jsonb NOT NULL, -- what the designer has, published or not
    enabled boolean DEFAULT false NOT NULL,
    starters text[] DEFAULT '{}' NOT NULL, -- groups whose people may start it; none is everybody
    keep_days integer DEFAULT 0 NOT NULL CHECK (keep_days >= 0), -- 0 is for ever
    created_by text NOT NULL,
    changed_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

-- A published version never changes: instances run by it to their end.
CREATE TABLE versions (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    process_key text NOT NULL REFERENCES processes ON DELETE CASCADE,
    version integer NOT NULL,
    model jsonb NOT NULL,
    published_by text NOT NULL,
    published_at timestamptz DEFAULT now() NOT NULL,
    UNIQUE (process_key, version)
);

CREATE TABLE instances (
    id uuid PRIMARY KEY,
    version_id uuid NOT NULL REFERENCES versions,
    process_key text NOT NULL REFERENCES processes,
    parent_id uuid REFERENCES instances ON DELETE SET NULL,
    parent_token text,
    depth integer DEFAULT 0 NOT NULL, -- how many processes led to this one
    started_by text NOT NULL,
    started_as text DEFAULT '' NOT NULL, -- the person, as the caller named them
    state text DEFAULT 'running' NOT NULL CHECK (state IN ('running', 'failed', 'completed', 'stopped')),
    suspended boolean DEFAULT false NOT NULL,
    error text DEFAULT '' NOT NULL,
    at_elements text[] DEFAULT '{}' NOT NULL,
    data bytea NOT NULL, -- where it stands and its values, sealed
    created_at timestamptz DEFAULT now() NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL,
    ended_at timestamptz
);
CREATE INDEX instances_process ON instances (process_key, created_at DESC);
CREATE INDEX instances_created ON instances (created_at DESC);
CREATE INDEX instances_parent ON instances (parent_id) WHERE parent_id IS NOT NULL;
CREATE INDEX instances_ended ON instances (ended_at) WHERE ended_at IS NOT NULL;

-- What instances wait for, so that a message, a signal or the clock finds them.
CREATE TABLE waits (
    instance_id uuid NOT NULL REFERENCES instances ON DELETE CASCADE,
    id text NOT NULL,
    kind text NOT NULL CHECK (kind IN ('timer', 'message', 'signal')),
    name text DEFAULT '' NOT NULL,
    key bytea, -- a fingerprint: it may be a person's number
    due_at timestamptz,
    PRIMARY KEY (instance_id, id)
);
CREATE INDEX waits_name ON waits (kind, name, key) WHERE kind <> 'timer';
CREATE INDEX waits_due ON waits (due_at) WHERE kind = 'timer';

CREATE TABLE tasks (
    id uuid PRIMARY KEY,
    instance_id uuid NOT NULL REFERENCES instances ON DELETE CASCADE,
    token text NOT NULL,
    process_key text NOT NULL,
    element text NOT NULL,
    name text NOT NULL,
    assignee text DEFAULT '' NOT NULL,
    groups text[] DEFAULT '{}' NOT NULL,
    due_at timestamptz,
    data bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    closed_at timestamptz,
    closed_by text,
    outcome text CHECK (outcome IN ('done', 'cancelled'))
);
CREATE INDEX tasks_open ON tasks (created_at) WHERE closed_at IS NULL;
CREATE INDEX tasks_instance ON tasks (instance_id);

-- What is done outside an instance's own transaction: calls to other systems,
-- and whatever one instance does to another.
CREATE TABLE jobs (
    id uuid PRIMARY KEY,
    kind text NOT NULL,
    instance_id uuid REFERENCES instances ON DELETE CASCADE,
    token text,
    payload bytea NOT NULL,
    due_at timestamptz DEFAULT now() NOT NULL,
    leased_until timestamptz,
    attempts integer DEFAULT 0 NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX jobs_due ON jobs (due_at);
CREATE INDEX jobs_instance ON jobs (instance_id);

-- Messages that came before anybody waited for them.
CREATE TABLE messages (
    id uuid PRIMARY KEY,
    name text NOT NULL,
    key bytea NOT NULL,
    body bytea NOT NULL,
    expires_at timestamptz NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX messages_name ON messages (name, key, created_at);

CREATE TABLE connections (
    name text PRIMARY KEY,
    description text DEFAULT '' NOT NULL,
    url text NOT NULL,
    headers bytea NOT NULL, -- sealed: they carry keys
    changed_by text NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

-- What starts a process by itself. Those with an element are its published
-- diagram's, and go and come with it.
CREATE TABLE triggers (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    process_key text NOT NULL REFERENCES processes ON DELETE CASCADE,
    kind text NOT NULL CHECK (kind IN ('timer', 'message', 'signal', 'after')),
    element text,
    name text DEFAULT '' NOT NULL, -- the message, the signal, or the process that comes before
    spec jsonb DEFAULT '{}' NOT NULL,
    enabled boolean DEFAULT true NOT NULL,
    next_at timestamptz,
    last_at timestamptz,
    last_error text DEFAULT '' NOT NULL,
    created_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    UNIQUE (process_key, element)
);
CREATE INDEX triggers_name ON triggers (kind, name);
CREATE INDEX triggers_next ON triggers (next_at) WHERE next_at IS NOT NULL;

-- People and their groups, as an identity management system provisions them.
CREATE TABLE people (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    user_name text NOT NULL,
    external_id text DEFAULT '' NOT NULL,
    active boolean DEFAULT true NOT NULL,
    data bytea NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);
CREATE UNIQUE INDEX people_name ON people (lower(user_name));

CREATE TABLE groups (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    name text NOT NULL,
    external_id text DEFAULT '' NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);
CREATE UNIQUE INDEX groups_name ON groups (lower(name));

CREATE TABLE members (
    group_id uuid NOT NULL REFERENCES groups ON DELETE CASCADE,
    person_id uuid NOT NULL REFERENCES people ON DELETE CASCADE,
    PRIMARY KEY (group_id, person_id)
);
CREATE INDEX members_person ON members (person_id);

-- What happened, and by whom. It has names of elements and no values.
CREATE TABLE log (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at timestamptz DEFAULT clock_timestamp() NOT NULL,
    instance_id uuid,
    process_key text NOT NULL,
    element text DEFAULT '' NOT NULL,
    action text NOT NULL,
    actor text NOT NULL,
    person text DEFAULT '' NOT NULL,
    affiliation text DEFAULT '' NOT NULL,
    detail jsonb DEFAULT '{}' NOT NULL
);
CREATE INDEX log_instance ON log (instance_id, id);
CREATE INDEX log_process ON log (process_key, id);

-- +goose StatementBegin
CREATE FUNCTION log_stays() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'the log is only added to';
END $$;
-- +goose StatementEnd
CREATE TRIGGER log_append_only BEFORE UPDATE OR DELETE ON log FOR EACH ROW EXECUTE FUNCTION log_stays();
CREATE TRIGGER log_no_truncate BEFORE TRUNCATE ON log FOR EACH STATEMENT EXECUTE FUNCTION log_stays();

-- +goose Down
DROP TABLE log, members, groups, people, triggers, connections, messages, jobs, tasks, waits, instances, versions, processes;
DROP FUNCTION log_stays;
