# Changelog

[Монгол](CHANGELOG.md) · **English**

What changes for people who run the platform or call its API. Versions follow
[semantic versioning](https://semver.org).

## [Unreleased]

- Workflow runs more of BPMN: business rule tasks, event sub-processes, transactions, compensation,
  loops by a condition, and the events conditional, link and escalation.

## [0.1.0] - 2026-12-25

The first open source version, under Apache 2.0.

- API timestamps are ISO 8601 in UTC.
- A JSON body that is not valid UTF-8 is refused.
- `POST /api/v1/admin/users/search` replaces `GET /api/v1/admin/users?q=`.
- The API can serve TLS 1.3 itself: `TLS_CERT_FILE` and `TLS_KEY_FILE`.
- Calls to other systems need TLS 1.3. `OUTBOUND_TLS_MIN_VERSION=1.2` allows an
  older one.
- Mutual TLS with e-ID always uses TLS 1.3. The example deployment takes the certificate from
  `deploy/certs`.
- An e-ID sign-in with a revoked certificate is refused. The server must reach
  `ocsp.eidmongolia.mn`; `EID_REVOCATION` says what happens when it cannot.
- `POST /api/v1/conversations/search` replaces `GET /api/v1/conversations?q=`, and
  `POST /api/v1/shares/open` replaces `GET /api/v1/shares/{token}`. A share link is
  now `/s#token`; links made before still open.
- The documents are in Mongolian and in English.
- Security events are marked in the log, without personal data.
- A base for GovStack building blocks (`backend/pkg/blocksdk`, `apps/new-block.sh`), and
  GovStack's own API tests in CI.
- The Messaging building block (`apps/messaging`).
- The Consent building block (`apps/consent`).
- The Identity building block on eidmongolia.mn (`apps/identity`).
- The E-Signature building block on eidmongolia.mn (`apps/esignature`).
- The Digital Registries building block (`apps/registries`).
- The Workflow building block, with a process engine and a BPMN designer of its own (`apps/workflow`).
- The Registration building block, with a designer of services, a portal and certificates (`apps/registration`).
- Workflow and Identity no longer stop answering when very many requests come at once.
- Example deployment, backup and restore scripts, and an OpenAPI document.
