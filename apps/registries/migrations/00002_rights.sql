-- +goose Up

-- A role is a set of rights that is said once and given for many databases.
CREATE TABLE roles (
    code text PRIMARY KEY,
    name text NOT NULL,
    description text DEFAULT '' NOT NULL,
    services text[] NOT NULL,
    personal text DEFAULT 'show' NOT NULL CHECK (personal IN ('show', 'mask', 'hide')), -- what is seen of the fields that say something of a person
    changed_by text NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

-- grants.subject is now also person:<id>, group:<id> and staff:<id of a key>.
-- A grant with a role or a consent keeps services empty: the release before
-- knows neither, and lets nobody in by it.
ALTER TABLE grants ADD COLUMN role text REFERENCES roles;
ALTER TABLE grants ADD COLUMN consent text DEFAULT '' NOT NULL; -- the agreement at the Consent block that has to be agreed to
ALTER TABLE grants ADD COLUMN asked text[]; -- the services of a grant that wants a consent

-- Who may act for whom in a database: a guardian for a child, somebody with a
-- power of attorney.
CREATE TABLE mandates (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    database_id bigint NOT NULL REFERENCES databases ON DELETE CASCADE,
    holder_print bytea NOT NULL,
    person_print bytea NOT NULL,
    sealed bytea NOT NULL, -- both numbers
    kind text NOT NULL CHECK (kind IN ('guardian', 'parent', 'representative')),
    basis text NOT NULL,
    services text[], -- NULL is all that people may use
    until timestamptz,
    created_by text NOT NULL,
    created_at timestamptz DEFAULT now() NOT NULL,
    CHECK (holder_print <> person_print)
);
CREATE INDEX mandates_holder ON mandates (database_id, holder_print, person_print);
CREATE INDEX mandates_person ON mandates (person_print);

-- A link that only some may open, or only while there is a consent. Its hash is
-- made in another way than that of an open link, so that the release before does
-- not find it.
ALTER TABLE shares ADD COLUMN openers text[]; -- NULL is whoever has the link
ALTER TABLE shares ADD COLUMN agreement text DEFAULT '' NOT NULL;
ALTER TABLE shares ADD COLUMN consent text DEFAULT '' NOT NULL;

-- +goose Down
ALTER TABLE shares DROP COLUMN openers, DROP COLUMN agreement, DROP COLUMN consent;
DROP TABLE mandates;
ALTER TABLE grants DROP COLUMN role, DROP COLUMN consent, DROP COLUMN asked;
DROP TABLE roles;
