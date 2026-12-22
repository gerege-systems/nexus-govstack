# Architecture

[Монгол](ARCHITECTURE.md) · **English**

What the platform is made of, the way a request goes, and why one organisation's
data does not show up in another's. Start here if you are new to the code.

## The whole

```
browser ──TLS 1.3──▶ proxy (Caddy) ──▶ API (Go)  ──▶ PostgreSQL   all the data
                                        │   └─────▶ Redis        limits, cache, live streams
                                        │                         (optional)
                                        └──TLS 1.3──▶ e-ID, apps' tools, AI models, mail, SMS
```

- **One process.** `backend/cmd/api` serves the API, the OAuth server and the React
  application on one address. Page and API share an origin, so there is no CORS to
  set up and the session cookie does not leave the site.
- **PostgreSQL alone is enough.** Even attached files are kept there. Redis, e-ID, AI
  models, traces and error tracking are all optional.
- **Apps run elsewhere.** Nobody else's code is in the platform's process. Sign-in,
  permissions and tool calls go through the API ([APPS.en.md](APPS.en.md)).

## Layers of the code

| Layer | What for | Rule |
| --- | --- | --- |
| `backend/cmd` | The programs: `api`, `migrate`, `bootstrap`, `oidc-signing-key` and others | Reads the environment and hands it down |
| `backend/internal/server` | Puts everything together: middleware, routes, background jobs | The only place that knows every area |
| `backend/internal/domain` | A package for each area | Checks requests and works with the database |
| `backend/internal/platform` | What every area uses | Knows nothing about the areas |
| `backend/pkg` | The public API | Kept compatible |

The main areas:

| Package | What it looks after |
| --- | --- |
| `auth`, `identity`, `federation`, `accounts` | Ways to sign in, sessions, linking e-ID and other accounts |
| `access`, `directory`, `profile` | Members, roles, invitations, what people and workspaces say about themselves |
| `oauthserver`, `oauthclients` | The OAuth 2.0 and OpenID Connect server, app registration, consent |
| `apps` | The catalogue, installing, opening a tab, calling an app's tools |
| `chat`, `ai` | Conversations, the assistant, and the policy for what reaches a model |
| `me` | A person's own connections, notifications and apps |
| `files`, `quota`, `audit` | Files, limits on use, the audit trail |
| `admin` | Administering the deployment: settings, keys, administrators |

In `backend/pkg`, `nexus` is the contract for modules, `appsdk` checks tokens on the
app's side, `catalog` has the rules for manifests, `host` starts a distribution with
modules of its own, and `migrate` and `nexustest` are for its migrations and tests.

## The way of a request

1. The proxy ends TLS and passes the browser's address on. The API believes that
   header only from the addresses in `TRUSTED_PROXY_CIDRS`.
2. Every request goes through the same steps: a number (`request_id`), trace and log,
   recovery, load shedding, security headers, CORS, the size of the body, UTF-8 and
   CSRF (`internal/server/server.go`).
3. Then the route's own: signed in, permission, rate limit, quota. The chain of every
   route is written in `internal/server/app/testdata/route_chains.txt`, and a test
   fails when it changes.
4. The handler reads and checks the body and asks the database. That is when the
   connection is told whose workspace, and which person, it works for.
5. The answer is JSON. An error has a stable `code`; the internal reason goes only to
   the log, with the `request_id`.

## How data is kept apart

There are two layers. Every query says `WHERE workspace_id = …`. Under it is
PostgreSQL's row-level security, so code that forgets the condition gets nothing
instead of another organisation's rows.

| On whose behalf | Role of the connection | What it sees |
| --- | --- | --- |
| Somebody working in a workspace | `gerege_nexus_workspace`, with the workspace and the person | Rows of that workspace; in personal tables, only their own |
| Somebody signed in without a workspace | The same role, no workspace | Their own rows only |
| The platform itself (signing in, cleaning up) | `gerege_nexus_api` | Rows across workspaces, without the right to change the schema |

Tests in `backend/db/migrations` check that every table has its policy. When the API is
connected with too much power, an `ERROR` line and a warning under `/admin` say so.

The database has three schemas: `registry` for people, workspaces and apps;
`workspace` for everything made inside one; `platform` for the deployment's own jobs,
keys and history of settings.

## Settings come from three places

| Where | What | When it takes effect |
| --- | --- | --- |
| Environment variables | What the process needs to start: database, addresses, secrets | On restart |
| `/admin`, Settings | What can change while it runs, each time with a reason and a history | At once, on every replica |
| `/admin`, Keys | Keys to other systems, stored sealed | At once |

A value saved under `/admin` wins over the environment.

## Running several copies

The API keeps no state, so run as many as you like. Redis is then needed: to count
rate limits together, to tell the others when a permission changes, and to go on with
an answer that another copy is writing. Without Redis, run one.

## Three ways to extend it

1. **An app**, on your own server, in any language. Usually the right one
   ([APPS.en.md](APPS.en.md)).
2. **A connector.** A service with an MCP server, which a person connects under
   Connectors for the assistant to use.
3. **A distribution.** Your own Go modules built into one program with the platform
   through `backend/pkg/host`. They run inside the process, so only for code you wrote
   and trust.
