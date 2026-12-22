#!/bin/sh
# Runs once, when the PostgreSQL volume is empty: the API's login role with its
# password. The migrations make the role too, but without a password, because a
# migration is not a place for one; they leave this one's as it is.
set -eu
psql -v ON_ERROR_STOP=1 -v password="$API_DB_PASSWORD" --username postgres --dbname "$POSTGRES_DB" <<'SQL'
CREATE ROLE gerege_nexus_api LOGIN NOSUPERUSER NOBYPASSRLS NOCREATEDB NOCREATEROLE NOREPLICATION NOINHERIT
  PASSWORD :'password';
SQL
