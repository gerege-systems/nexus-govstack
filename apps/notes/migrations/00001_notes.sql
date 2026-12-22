-- +goose Up
CREATE TABLE notes (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    workspace_id uuid NOT NULL,
    user_id uuid NOT NULL,
    body varchar(4000) NOT NULL CHECK (length(btrim(body)) > 0),
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX notes_owner ON notes (workspace_id, user_id, created_at DESC);

-- +goose Down
DROP TABLE notes;
