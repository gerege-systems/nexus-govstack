-- +goose Up

-- What a person was asked by: their number, or a name of theirs as it was
-- written. target_print is whom it reached. The limit counts both, so that it
-- tells nobody whose name it is.
ALTER TABLE attempts ADD COLUMN asked_print bytea;
CREATE INDEX attempts_asked ON attempts (asked_print, created_at) WHERE asked_print IS NOT NULL;

-- +goose Down
DROP INDEX attempts_asked;
ALTER TABLE attempts DROP COLUMN asked_print;
