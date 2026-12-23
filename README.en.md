# Gerege Nexus

[Монгол](README.md) · **English**

[![CI](https://github.com/gerege-systems/nexus-govstack/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/gerege-systems/nexus-govstack/actions/workflows/ci.yml)
[![Licence: Apache 2.0](https://img.shields.io/badge/licence-Apache_2.0-blue.svg)](LICENSE)

An open source platform for digital public services. A person or an organisation
signs in once and uses every service from one place. Whoever builds a service gets
sign-in, permissions, consent and an audit trail from the platform instead of
writing them again.

It is being built towards the [GovStack](https://govstack.global) building block
specifications. [docs/GOVSTACK.en.md](docs/GOVSTACK.en.md) says which requirements
are met and what shows it. That is our own assessment; GovStack has not reviewed it.

## What it does

| | |
| --- | --- |
| Sign-in | e-ID Mongolia, passkeys, a password with a one-time code (TOTP), Google, Apple, Facebook, X, GitHub |
| Workspaces | A personal one for each person and a team one for each organisation, each with its own members, roles and invitations |
| App registry | Other people's apps connect over OAuth 2.0 and OpenID Connect, wherever they are hosted |
| Consent | A person decides what an app may read, and can take it back at any time |
| Assistant | An AI assistant that works through the apps and connections a person let in. The administrator chooses the model, which can be one of your own |
| Files and notifications | Attach files to a conversation, search and share; notifications reach an open page at once |
| Audit | Who changed what and when, in a chained record |

The API is Go on PostgreSQL and serves its React application itself, so all of it is
one container. [docs/ARCHITECTURE.en.md](docs/ARCHITECTURE.en.md) explains how it is
put together.

## Try it

You need Docker with Compose, and `openssl`.

```sh
git clone https://github.com/gerege-systems/nexus-govstack.git
cd nexus-govstack
cp .env.example deploy/.env          # set the four secrets and the address
docker compose -f deploy/docker-compose.yml up -d --build
```

[docs/DEPLOYMENT.en.md](docs/DEPLOYMENT.en.md) covers the first administrator, every
setting and the checks.

## Develop

You need Go 1.26, Node.js 24 and PostgreSQL 18.

```sh
# The API and its tests
createdb nexus_platform_test
cd backend
export TEST_DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/nexus_platform_test?sslmode=disable'
DATABASE_URL=$TEST_DATABASE_URL MIGRATIONS_DIR=db/migrations go run ./cmd/migrate
make test

# The web application
cd ../web
npm ci && npm test && npm run build
```

To run it on your own machine with example data:

```sh
createdb nexus
cd backend
export ENVIRONMENT=development SEED_DEMO_DATA=true WEB_DIR=../web/dist \
  DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/nexus?sslmode=disable'
MIGRATIONS_DIR=db/migrations go run ./cmd/migrate
APP_CATALOG_PATH=../catalog/apps.json go run ./cmd/api      # http://localhost:8080
```

`SEED_DEMO_DATA` makes an account whose password is published
(`backend/internal/server/seed.go`). In production it is ignored.

One command starts the platform with every GovStack block and sample data. It
wants PostgreSQL in a container named `local-pg` (`PG_CONTAINER`) on port 5432.
The sign-in page then has a button that asks for no password; it is there only
with `ENVIRONMENT=development`, `SEED_DEMO_DATA=true` and an address on
`localhost`.

```sh
dev/local.sh          # start: http://localhost:8080
dev/local.sh stop     # stop
```

## Where things are

| Path | What |
| --- | --- |
| `backend/internal/domain` | What the platform does, a package for each area |
| `backend/internal/platform` | What every area uses: database guard, security, telemetry |
| `backend/pkg` | The public Go API for apps and distributions |
| `backend/db/migrations` | The schema and the tests of its guarantees |
| `web` | The React application |
| `apps/notes` | An example app on the same terms as anyone's |
| `apps/messaging` | GovStack's Messaging building block: email and SMS |
| `apps/identity` | GovStack's Identity building block: sign-in and yes or no answers with the national e-ID |
| `apps/esignature` | GovStack's E-Signature building block: people sign PDFs and hashes on their phone, and signatures are checked |
| `apps/consent` | GovStack's Consent building block: consent to the use of people's data, and its proof |
| `apps/registries` | GovStack's Digital Registries building block: registers with an API, and a history of who read what |
| `apps/workflow` | GovStack's Workflow building block: processes are drawn in BPMN, and run with people and other systems |
| `apps/registration` | GovStack's Registration building block: public services put together without code, a portal to apply on, and desks to process at |
| `apps/sample` | An empty GovStack building block; `apps/new-block.sh` copies it |
| `conformance` | GovStack's own API tests, and which of them pass |
| `catalog` | The catalogue of apps that ships with it |
| `deploy` | Compose file, TLS proxy, backup and restore |

## Documentation

Every document is in Mongolian (`NAME.md`) and English (`NAME.en.md`).

| Document | About |
| --- | --- |
| [ARCHITECTURE](docs/ARCHITECTURE.en.md) | The parts, the way of a request, how data is kept apart |
| [DEPLOYMENT](docs/DEPLOYMENT.en.md) | Installing, configuring, upgrading, rolling back |
| [OPERATIONS](docs/OPERATIONS.en.md) | Backups, restoring, keys, logs, monitoring, troubleshooting |
| [APPS](docs/APPS.en.md) | Writing and connecting an app |
| [BLOCKS](docs/BLOCKS.en.md) | Making and running a GovStack building block |
| [openapi.json](docs/openapi.json) | The HTTP API, generated from the router |
| [NAMING](docs/NAMING.en.md) | Names of routes, fields and tables |
| [SECURITY](docs/SECURITY.en.md) | Threat model, protections, results of the reviews |
| [GOVSTACK](docs/GOVSTACK.en.md) | GovStack requirements and evidence |
| [CONTRIBUTING](CONTRIBUTING.en.md) | Branches, style, tests |
| [Security policy](.github/SECURITY.en.md) | Reporting a vulnerability |
| [CHANGELOG](CHANGELOG.en.md) | What changed in each version |

## Licence

[Apache License 2.0](LICENSE). Copyright 2026 Gerege Systems Development Team and
Gerege Nomadica Foundation.
