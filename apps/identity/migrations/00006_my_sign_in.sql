-- +goose Up

-- The person's own page, /me: where they are signed in, what they agreed to, and
-- a way to close their access. It is signed in to like a service, whose client
-- is here; nobody holds its secret, and it is given no codes.
INSERT INTO clients (id, owner_id, name, relying_party, logo_uri, redirect_uris, acrs, claims, secret_hash)
VALUES ('my-sign-in', '00000000-0000-0000-0000-000000000000', 'Миний нэвтрэлт', '', '', '{}', '{low}', '{}', '\x00');

-- While it is set nobody signs in anywhere as this person. They set it and take
-- it away themselves; disabled_at is the administration's.
ALTER TABLE people ADD COLUMN closed_at timestamptz;

-- What a browser calls itself, in two words.
ALTER TABLE sessions ADD COLUMN browser text DEFAULT '' NOT NULL;

-- Browsers in which a person has signed in before, by the hash of a cookie.
CREATE TABLE browsers (
    hash bytea NOT NULL,
    person_id uuid NOT NULL REFERENCES people,
    seen_at timestamptz DEFAULT now() NOT NULL,
    PRIMARY KEY (hash, person_id)
);

-- Letters to people about their sign-in, until the Messaging block has them.
CREATE TABLE notices (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    sealed bytea NOT NULL,
    tries integer DEFAULT 0 NOT NULL,
    next_at timestamptz DEFAULT now() NOT NULL
);

-- +goose Down
DROP TABLE notices, browsers;
ALTER TABLE sessions DROP COLUMN browser;
ALTER TABLE people DROP COLUMN closed_at;
DELETE FROM session_clients WHERE client_id = 'my-sign-in';
DELETE FROM transactions WHERE client_id = 'my-sign-in';
DELETE FROM consents WHERE client_id = 'my-sign-in';
DELETE FROM clients WHERE id = 'my-sign-in';
