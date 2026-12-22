-- +goose Up
CREATE TABLE records (
    id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
    client_id uuid NOT NULL REFERENCES block_clients,
    title varchar(200) NOT NULL CHECK (length(btrim(title)) > 0),
    created_at timestamptz DEFAULT now() NOT NULL
);
CREATE INDEX records_client ON records (client_id, created_at DESC);

-- +goose Down
DROP TABLE records;
