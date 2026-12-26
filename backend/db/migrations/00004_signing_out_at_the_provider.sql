-- Which session at the SSO provider a session is of (OpenID Connect's sid), so
-- that signing out there ends it here. Works with the previous release, which
-- leaves the column empty.

-- +goose Up
ALTER TABLE workspace.sessions ADD COLUMN sso_session character varying(255) DEFAULT '' NOT NULL;
CREATE INDEX sessions_sso_session ON workspace.sessions (sso_session) WHERE sso_session <> '';

-- +goose Down
ALTER TABLE workspace.sessions DROP COLUMN sso_session;
