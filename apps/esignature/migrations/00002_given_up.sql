-- +goose Up

-- The pseudonyms that people had before. Nobody else gets one: systems may still
-- know the person by it.
CREATE TABLE given_up (
    pseudonym text PRIMARY KEY,
    person_id uuid NOT NULL REFERENCES people,
    at timestamptz DEFAULT now() NOT NULL
);

-- +goose Down
DROP TABLE given_up;
