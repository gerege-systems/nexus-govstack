# GovStack: requirements and evidence

GovStack measures a product against one version of one building block at a time.
Every block also carries the 19 requirements that all of them share, the
cross-functional ones of the
[architecture specification 2.1.0](https://specs.govstack.global/architecture),
and those are what this page is about. It is our own assessment, made on
2026-12-22; nobody at GovStack has reviewed it.

“Met” means that something in this repository shows it and, where that is
possible, that a test fails when it stops being true.

| Requirement | State | Evidence |
| --- | --- | --- |
| development 1: version control, documented branching | Met | [CONTRIBUTING.md](../CONTRIBUTING.md) |
| development 2: English code and comments, documented style | Met | [CONTRIBUTING.md](../CONTRIBUTING.md), `backend/.golangci.yml`. What stays in Mongolian is text people read on screen, and test data |
| deployment 1: container, versioned image, Compose | Met, first release to come | `Dockerfile`, `deploy/docker-compose.yml`, `.github/workflows/release.yml` tags the image with the semantic version |
| deployment 2: backup and restore, documented and tested | Met | [OPERATIONS.md](OPERATIONS.md#backups); CI restores a backup and runs the schema's tests on it |
| deployment 3: deployment guide | Met | [DEPLOYMENT.md](DEPLOYMENT.md); CI follows it from the image to the checks |
| architecture 1: autonomous | Met | Runs with PostgreSQL alone; e-ID, Redis, the assistant and telemetry are optional |
| architecture 2: other systems come in through the API only | Met | Besides the API only the statistics exporter logs in to the database; [openapi.json](openapi.json) |
| architecture 6: TMF630 part 1, nothing personal in URLs | Partly | Routes follow [NAMING.md](NAMING.md); a session is a cookie and searching for a person is a POST. Open: see 1 and 2 below |
| quality 1: installation, configuration and operation in English | Met | [DEPLOYMENT.md](DEPLOYMENT.md), [OPERATIONS.md](OPERATIONS.md) |
| quality 2: valid HTML5 and CSS3 | Partly | The Nu validator finds no HTML error in the sign-in and setup pages as rendered. In the CSS it names only `@property`, container queries and `margin-trim`, which are newer than it. Pages behind the sign-in are not checked yet |
| security 1: TLS 1.3 or newer | Partly | `deploy/Caddyfile`, `TLS_CERT_FILE`; CI checks that 1.2 is refused. Open: see 3 below |
| security 3: OAuth 2.0 and OpenID Connect | Met | `backend/internal/domain/oauthserver` |
| security 4: configuration from the environment | Met | [DEPLOYMENT.md](DEPLOYMENT.md#settings) |
| security 5: no secrets in the repository | Met | `.gitignore`; a search for the usual patterns found only values made up for tests |
| security 7: security events apart, with time and context | Met | `log_type`, `TestTheAuditLineIsTaggedAndNamesNobody`, [OPERATIONS.md](OPERATIONS.md#logs) |
| security 16: nothing sensitive in errors and logs | Met | `telemetry.Redact`, `httpx.ServerError` and their tests |
| data 1: UTF-8 only | Met | `httpx.RequireUTF8`; a JSON body in anything else is refused |
| data 2: ISO 8601 in UTC | Met | `internal/server/wire_format_test.go` |
| data 3: JSON | Met | [openapi.json](openapi.json) |

## Open

1. TMF630 part 1 has been followed for names, methods, status codes and URLs, not
   gone through clause by clause.
2. When somebody signs in with Apple for the first time, the name Apple posts is
   carried through one redirect in the URL. A share link carries its own token,
   which is what makes it a link; it works only for somebody signed in, and is
   stored as a digest.
3. Calls out to e-ID accept TLS 1.2, because it has not been confirmed that every
   endpoint there speaks 1.3. Raising it unconfirmed could stop sign-in.

## Recommended ones that are done

OpenAPI definition ([openapi.json](openapi.json): paths, parameters and
authentication, not yet the shape of each body), an OSI-approved licence, tests,
linting and vulnerability checks on every change, and a CycloneDX bill of
materials with every release.

## Building blocks

None is claimed. Identity, consent, messaging, registration, payments and the
others each have requirements of their own, and come one at a time.
