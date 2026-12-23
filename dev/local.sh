#!/bin/bash
# The platform and the seven building blocks on this machine, with sample data
# and a one-click development sign-in. Never for a server: ENVIRONMENT is
# development, and the national e-ID is made-up people.
#
#   dev/local.sh          build, (re)start everything, make what sample data is missing
#   dev/local.sh stop     stop what this script started
#   dev/local.sh status   what is running, and where
#
# Needs Go, Node.js and a PostgreSQL 18 in a container (PG_CONTAINER, local-pg)
# on port 5432. Keys, logs, binaries and sent mail are kept in .dev/.
set -euo pipefail
cd "$(dirname "$0")/.."
root=$PWD dev=$PWD/.dev
PG_CONTAINER=${PG_CONTAINER:-local-pg}
platform=http://localhost:8080
# Another host than the platform's, because an app's tab may not be on its site.
blocks="identity:8090 messaging:8091 consent:8092 esignature:8093 registries:8094 workflow:8096 registration:8097"
workspace=00000000-0000-0000-0000-000000000001 # the demo seeder's (backend/internal/server/seed.go)

sql() { docker exec -i "$PG_CONTAINER" psql -U postgres -v ON_ERROR_STOP=1 -qtA "$@"; }
database() { echo "postgres://postgres:postgrespassword@localhost:5432/$1?sslmode=disable"; }

# Only a process whose program is ours: a number in a file may be somebody else's by now.
running() { local pid; pid=$(cat "$dev/run/$1.pid" 2>/dev/null) && ps -o command= -p "$pid" 2>/dev/null | grep -qF "$root/"; }
stop() {
  for file in "$dev"/run/*.pid; do
    [ -e "$file" ] || continue
    name=$(basename "$file" .pid)
    if running "$name"; then
      kill "$(cat "$file")"
      for _ in $(seq 100); do running "$name" || break; sleep 0.1; done
    fi
    rm -f "$file"
  done
}
status() {
  for entry in platform:8080 $blocks mail:1025; do
    name=${entry%%:*} state=stopped
    running "$name" && state=running
    printf '%-13s %-8s %s\n' "$name" "$state" "${entry##*:}"
  done
}
start() { # name port command…
  local name=$1 port=$2; shift 2
  if lsof -nP -iTCP:"$port" -sTCP:LISTEN >/dev/null 2>&1; then
    echo "port $port, for $name, is taken:" >&2
    lsof -nP -iTCP:"$port" -sTCP:LISTEN >&2
    exit 1
  fi
  nohup env PORT="$port" "$@" >"$dev/log/$name.log" 2>&1 </dev/null &
  echo $! >"$dev/run/$name.pid"
}
ready() { # name address
  for _ in $(seq 150); do
    curl -fsS -o /dev/null "$2" 2>/dev/null && return
    running "$1" || break
    sleep 0.2
  done
  echo "$1 did not start:" >&2; tail -n 20 "$dev/log/$1.log" >&2; exit 1
}
secret() { [ -s "$dev/$1" ] || (umask 077; openssl rand -hex 32 >"$dev/$1"); cat "$dev/$1"; }

case "${1:-start}" in
  stop) stop; exit ;;
  status) status; exit ;;
  start) ;;
  *) sed -n '2,12s/^# \{0,1\}//p' "$0"; exit 2 ;;
esac

mkdir -p "$dev"/{bin,log,run,keys,mail,catalog/manifests}
echo "Building"
[ -d web/node_modules ] || (cd web && npm ci --no-fund --no-audit --silent)
(cd web && npm run build >"$dev/log/web-build.log" 2>&1) || { tail -n 30 "$dev/log/web-build.log" >&2; exit 1; }
(cd backend && go build -o "$dev/bin/" ./cmd/api ./cmd/migrate ./cmd/bootstrap)
for entry in $blocks; do (cd "apps/${entry%%:*}" && go build -o "$dev/bin/${entry%%:*}" .); done

echo "Starting"
stop
for name in govstack $(for entry in $blocks; do echo "govstack_${entry%%:*}"; done); do
  [ -n "$(sql -c "SELECT 1 FROM pg_database WHERE datname = '$name'")" ] || sql -c "CREATE DATABASE $name"
done
export ENVIRONMENT=development INTEGRATION_ALLOW_PRIVATE_TARGETS=1 OUTBOUND_TLS_MIN_VERSION=1.3
DATABASE_URL=$(database govstack) MIGRATIONS_DIR=backend/db/migrations "$dev/bin/migrate" >"$dev/log/migrate.log" 2>&1 ||
  { tail -n 20 "$dev/log/migrate.log" >&2; exit 1; }

# The blocks' own manifests, at the addresses they have here.
node dev/catalog.mjs "$dev/catalog" $blocks

start mail 1025 node "$root/dev/mail.mjs" "$dev/mail"
start platform 8080 DATABASE_URL="$(database govstack)" WEB_DIR="$root/web/dist" CORE_MIGRATIONS_DIR="$root/backend/db/migrations" \
  APP_CATALOG_PATH="$dev/catalog/apps.json" PUBLIC_ORIGIN=$platform ALLOWED_ORIGINS=$platform SSO_ISSUER=$platform \
  SEED_DEMO_DATA=true ADMIN_REQUIRE_SECOND_FACTOR=false PLATFORM_TIMEZONE=Asia/Ulaanbaatar \
  INTEGRATION_ENCRYPTION_KEY="$(secret platform.secret)" "$dev/bin/api"
ready platform $platform/ready

identity=http://127.0.0.1:8090 messaging=http://127.0.0.1:8091
for entry in $blocks; do
  name=${entry%%:*} port=${entry##*:}
  settings=(DATABASE_URL="$(database "govstack_$name")" BLOCK_SECRET="$(secret "$name.secret")" BLOCK_CLIENT_ID="app_gerege_$name"
    BLOCK_WORKSPACE_ID=$workspace NEXUS_ISSUER=$platform)
  case $name in
    identity) can=identity.clients,identity.verify,identity.link,identity.manage,identity.audit,identity.introspect,webhooks
      settings+=(IDENTITY_PROVIDER=test IDENTITY_ISSUER=$identity) ;;
    messaging) can=messages.send,messages.read,webhooks
      settings+=("SMTP_URL=smtp://localhost:1025?tls=off" "MAIL_FROM=Nexus <no-reply@example.mn>") ;;
    consent) can=consent.config,consent.record,consent.verify,consent.audit,webhooks ;;
    esignature) can=esignature.sign,esignature.certificates,esignature.verify,esignature.audit,webhooks
      settings+=(ESIGNATURE_PROVIDER=test IDENTITY_URL=$identity IDENTITY_KEY="$(cat "$dev/keys/identity")"
        MESSAGING_URL=$messaging MESSAGING_KEY="$(cat "$dev/keys/messaging")") ;;
    registries) can=registries.manage,registries.data,registries.audit,webhooks
      settings+=(IDENTITY_URL=$identity IDENTITY_KEY="$(cat "$dev/keys/identity")" REGISTRIES_URL=http://127.0.0.1:$port) ;;
    workflow) can=workflow.design,workflow.run,workflow.tasks,workflow.manage,workflow.people,webhooks
      settings+=(WORKFLOW_TIME_ZONE=Asia/Ulaanbaatar) ;;
    registration) can=registration.design,registration.apply,registration.process,registration.manage,registration.people,registration.statistics,webhooks
      settings+=(REGISTRATION_TIME_ZONE=Asia/Ulaanbaatar REGISTRATION_ADDRESS=http://127.0.0.1:$port) ;;
  esac
  if [ ! -s "$dev/keys/$name" ]; then
    (umask 077; env "${settings[@]}" "$dev/bin/$name" key add -name "Жишээ дата" -can $can 2>"$dev/log/$name.log" | awk '$1 == "key" { print $2 }' >"$dev/keys/$name")
  fi
  start "$name" "$port" "${settings[@]}" "$dev/bin/$name"
done
for entry in $blocks; do ready "${entry%%:*}" "http://127.0.0.1:${entry##*:}/ready"; done

echo "Sample data"
sql -d govstack <dev/people.sql
DATABASE_URL=$(database govstack) "$dev/bin/bootstrap" -email admin@example.com >/dev/null
node dev/seed.mjs "$dev" $blocks
status
echo "Open $platform and press the development sign-in."
