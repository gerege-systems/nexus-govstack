#!/bin/sh
# Writes one restorable backup of the platform's database.
#
#   DATABASE_URL=postgres://postgres:…@host:5432/nexus deploy/backup.sh /var/backups/nexus
#
# The URL is the owner's, not the API's: row-level security hides rows from the
# API's role, and pg_dump refuses rather than leave them out. Needs pg_dump of
# the server's major version or newer. KEEP_DAYS (14) old backups are removed.
#
# Everything the platform keeps is in the database, uploaded files included.
# What is not in the backup is INTEGRATION_ENCRYPTION_KEY: docs/OPERATIONS.md.
set -eu
umask 077

dir=${1:?usage: backup.sh <directory>}
: "${DATABASE_URL:?set DATABASE_URL to the URL of the database, as its owner}"
keep=${KEEP_DAYS:-14}

mkdir -p "$dir"
file="$dir/nexus-$(date -u +%Y%m%dT%H%M%SZ).dump"
trap 'rm -f "$file.partial"' EXIT

pg_dump --format=custom --no-password --file="$file.partial" --dbname="$DATABASE_URL"
# A dump cut short has no table of contents to read.
pg_restore --list "$file.partial" > /dev/null
mv "$file.partial" "$file"
(cd "$dir" && sha256sum "$(basename "$file")" > "$(basename "$file").sha256")

# Only after a good backup, so a failing job never eats the last ones.
find "$dir" -maxdepth 1 -name 'nexus-*.dump*' -mtime +"$keep" -exec rm -f {} +
echo "$file"
