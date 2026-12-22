# Contributing

## Branches

- `main` is what the next release is made of. It is always deployable.
- Work happens on a short-lived branch from `main` and comes back through a pull
  request with green checks and one review.
- A release is a tag on `main`: `v` and a [semantic version](https://semver.org),
  equal to `PlatformVersion` in `backend/internal/platform/config/version.go`.
  The tag builds the image with that version as its tag.

## Commits

One change per commit. The subject is an English sentence saying what is
different now; the body says why. No generated noise, no secrets: `.env` files
are ignored, and tests use values that are obviously made up.

## Style

- Code, comments, commit messages and the documents an operator needs are in
  English. Text a person reads on screen goes through the translations.
- Go: `gofmt`, [Effective Go](https://go.dev/doc/effective_go), and the linters in
  `backend/.golangci.yml`. A comment says why, not what.
- TypeScript: strict mode, formatted by `web/.prettierrc.json`.
- SQL: every change is a new file in `backend/db/migrations`. A migration that has
  shipped is never edited, and each one works with the previous release too, so
  a rollback needs only the old image.
- Names of routes, fields and tables follow [docs/NAMING.md](docs/NAMING.md).
- Dates on the wire are ISO 8601 in UTC, bodies are JSON in UTF-8, and nothing
  personal goes in a URL or a log line.

## Tests

`make test` in `backend` needs a migrated PostgreSQL 18 (README). A change to
the routes or the documents also changes files that are written, not edited:

```sh
cd backend
ENVIRONMENT=test go test ./internal/server -update   # routes.txt, docs/openapi.json
go run ./cmd/knowledge-pack                          # what the assistant knows
```

## Reporting a vulnerability

Not in a public issue: see the [security policy](.github/SECURITY.md).

## Conduct

Everyone here follows the [code of conduct](CODE_OF_CONDUCT.md). Contributions are
made under the [Apache License 2.0](LICENSE).
