# Gerege Nexus

[![CI](https://github.com/gerege-systems/nexus-govstack/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/gerege-systems/nexus-govstack/actions/workflows/ci.yml)
[![Licence: Apache 2.0](https://img.shields.io/badge/licence-Apache_2.0-blue.svg)](LICENSE)

A platform for digital public services: one sign-in, workspaces for people and
organisations, an app registry with OAuth 2.0 / OpenID Connect, consent, an
assistant that works through the apps a person let in, files, notifications and
an audit trail. Go and PostgreSQL behind a React application, in one container.

It is being built towards the [GovStack](https://govstack.global) building block
specifications. [docs/GOVSTACK.md](docs/GOVSTACK.md) says which requirements are
met, with the evidence, and which are not yet. It has not been assessed by
GovStack.

## Try it

You need Docker with Compose, and `openssl`.

```sh
cp .env.example deploy/.env          # set the four secrets and the address
docker compose -f deploy/docker-compose.yml up -d --build
```

[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md) has every step, setting and check.

## Develop

You need Go 1.26, Node.js 24 and PostgreSQL 18.

```sh
createdb nexus_platform_test
cd backend
export TEST_DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/nexus_platform_test?sslmode=disable'
DATABASE_URL=$TEST_DATABASE_URL MIGRATIONS_DIR=db/migrations go run ./cmd/migrate
make test

cd ../web
npm ci && npm test && npm run build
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
| `deploy` | Compose file, TLS proxy, backup and restore |

## Documentation

| Document | About |
| --- | --- |
| [DEPLOYMENT.md](docs/DEPLOYMENT.md) | Installing, configuring, upgrading, rolling back |
| [OPERATIONS.md](docs/OPERATIONS.md) | Backups, restoring, keys, logs, monitoring |
| [openapi.json](docs/openapi.json) | The HTTP API, generated from the router |
| [GOVSTACK.md](docs/GOVSTACK.md) | GovStack requirements and evidence |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Branches, style, tests |
| [Security policy](.github/SECURITY.md) | Reporting a vulnerability |
| [CHANGELOG.md](CHANGELOG.md) | What changed for operators and callers |
| [SECURITY.md](docs/SECURITY.md), [APPS.md](docs/APPS.md), [NAMING.md](docs/NAMING.md) | Threat model, apps, naming (in Mongolian) |

## Licence

[Apache License 2.0](LICENSE). Copyright 2026 Gerege Systems Development Team and
Gerege Nomadica Foundation.
