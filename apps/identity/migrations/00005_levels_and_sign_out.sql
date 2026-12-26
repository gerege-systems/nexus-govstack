-- +goose Up

-- How strongly a person was identified (eIDAS's three levels), and by what. A
-- client that names no level gets the highest.
ALTER TABLE transactions ADD COLUMN level text DEFAULT 'high' NOT NULL CHECK (level IN ('low', 'substantial', 'high')),
    ADD COLUMN by_level boolean DEFAULT false NOT NULL;
ALTER TABLE attempts ADD COLUMN level text DEFAULT 'high' NOT NULL CHECK (level IN ('low', 'substantial', 'high')),
    ADD COLUMN amr text[] DEFAULT '{}' NOT NULL, ADD COLUMN session_id uuid;

-- A session's id outlives its cookie: signing in again in the same browser
-- changes the hash. Each client is told an id of its own (sid).
ALTER TABLE sessions ADD COLUMN id uuid DEFAULT gen_random_uuid() NOT NULL UNIQUE,
    ADD COLUMN level text DEFAULT 'high' NOT NULL CHECK (level IN ('low', 'substantial', 'high')),
    ADD COLUMN amr text[] DEFAULT '{}' NOT NULL;
ALTER TABLE grants ADD COLUMN acr text DEFAULT '' NOT NULL, ADD COLUMN amr text[] DEFAULT '{}' NOT NULL,
    ADD COLUMN session_id uuid REFERENCES sessions (id) ON DELETE CASCADE;
CREATE INDEX grants_session ON grants (session_id) WHERE session_id IS NOT NULL;

-- Where a session was used, and who still has to be told that it ended.
ALTER TABLE clients ADD COLUMN backchannel_logout_uri text DEFAULT '' NOT NULL;
CREATE TABLE session_clients (
    session_id uuid NOT NULL REFERENCES sessions (id) ON DELETE CASCADE,
    client_id text NOT NULL REFERENCES clients,
    PRIMARY KEY (session_id, client_id)
);
CREATE TABLE logouts (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    client_id text NOT NULL REFERENCES clients,
    person_id uuid NOT NULL REFERENCES people,
    session_id uuid NOT NULL,
    tries integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX logouts_due ON logouts (next_at);

-- +goose Down
DROP TABLE logouts, session_clients;
ALTER TABLE clients DROP COLUMN backchannel_logout_uri;
ALTER TABLE grants DROP COLUMN session_id, DROP COLUMN amr, DROP COLUMN acr;
ALTER TABLE sessions DROP COLUMN amr, DROP COLUMN level, DROP COLUMN id;
ALTER TABLE attempts DROP COLUMN session_id, DROP COLUMN amr, DROP COLUMN level;
ALTER TABLE transactions DROP COLUMN by_level, DROP COLUMN level;
