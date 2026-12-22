-- +goose Up

-- Other systems that the block calls.
CREATE TABLE connections (
    name text PRIMARY KEY,
    description text DEFAULT '' NOT NULL,
    url text NOT NULL,
    headers bytea NOT NULL, -- sealed: they carry keys
    changed_by text NOT NULL,
    changed_at timestamptz DEFAULT now() NOT NULL
);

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

-- +goose Down
DROP TABLE members, groups, people, connections;
