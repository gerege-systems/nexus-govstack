-- +goose Up

-- A session keeps what the provider said when the person signed in, and those
-- from before have no gerege_id. People sign in with their phone once more.
DELETE FROM sessions;

-- +goose Down
SELECT 1;
