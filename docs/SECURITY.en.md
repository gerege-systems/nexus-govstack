# Security: threat model

[Монгол](SECURITY.md) · **English**

What the platform has to protect, what protection is in the code, and what has not been
checked yet, as of 2026-12-19. Each protection names a file or a test, so it can be
checked against the code. To report a vulnerability, see the
[security policy](../.github/SECURITY.en.md).

## What is protected

| Asset | Where | Who should reach it |
| --- | --- | --- |
| Conversations, messages, files | `workspace.*` | Only their owner, in that workspace |
| Sign-in sessions | `workspace.sessions` (hash), cookie `__Host-session_token` (production) | The owner's browser |
| OAuth tokens, consent | `workspace.oauth2_*` | That app, that person, that workspace |
| Secrets (provider API keys, client secrets) | `credentials`, hashes | An administrator writes them; nobody reads them back |
| Citizen data from e-ID (register number) | `registry.users` | The owner, and an app they agreed to |
| The deployment's settings | `settings` | The deployment's administrators (`registry.users.is_admin`) |

## Trust boundaries

```
browser (shell)  ──cookie──▶  Go API  ──RLS GUC──▶  Postgres
   │  postMessage                │  netguard
   ▼                             ▼
app tab (other origin)      app MCP / LLM provider / e-ID
```

1. **Browser and API.** Every writing request authenticated by a cookie must show that it
   came from our page (`security/csrf.go`). The cookie is `HttpOnly` and `SameSite=Lax`;
   in production also `Secure` with the `__Host-` prefix, so the browser insists on no
   domain and `Path=/`. A subdomain cannot plant a session of its own
   (`TestProductionSessionsUseAHostOnlyCookie`).
2. **API and database.** A workspace's requests run as the role `gerege_nexus_workspace` with
   the settings `app.current_workspace` and `app.current_user`. Every table has RLS
   `ENABLE` and `FORCE` (`dbguard/rls_integration_test.go`). A new table without a policy
   fails a test.
3. **Shell and app tab.** An app opens in a sandboxed frame on its own origin. An app on the
   deployment's own site is not framed (`ValidateEmbedOrigin`, `ownSite`). The bridge
   answers only the origin of a frame it opened (`web/src/apps/protocol.ts`).
4. **API and other services.** Every request to an app's MCP server, a person's connector or
   a webhook goes through `netguard`, which refuses private, loopback and link-local
   addresses after DNS has been resolved. HTTPS calls out of the platform need TLS 1.3
   (`platform/outbound`).

## STRIDE

| Threat | Example | Protection | Evidence |
| --- | --- | --- | --- |
| Spoofing | A stolen session cookie | `HttpOnly` cookie, only a hash in the database, sessions can be ended | `auth/session_revoke.go` |
| Spoofing | Another app's token used on ours | Introspection calls only the client's own tokens active | `TestAnAppTakesOnlyItsOwnTokens` |
| Spoofing | Guessing passwords | argon2id, rate limit on sign-in (by IP, shared in Redis) | `security/password.go`, `sharedlimit.go` |
| Tampering | Changing another workspace's row | RLS, `FORCE`, the workspace setting | the `dbguard` tests |
| Tampering | A redirect to another site | Exact match with a registered URI, `oauth.redirect_hosts` | `oauthserver/redirect.go` |
| Repudiation | An administrator denies an action | A reason for every change of a setting, `audit_events` | `admin/Settings.tsx`, `audit/audit.go` |
| Information disclosure | Internals in a 500 answer | `httpx.ServerError` answers general text only | `server_errors_test` |
| Information disclosure | An app reads members' data without consent | Consent, scopes within the registration, the assistant leaves out apps without consent | `TestTheAssistantGetsAToolTokenOnlyForWhatWasLetIn` |
| Information disclosure | A launch token in a log or a referrer | URL fragment, removed by the SDK at once, `no-referrer` | `public/app-sdk.js` |
| Denial of service | Registrations or tokens in bulk from one IP | A budget for each endpoint | `registration_limit_test.go` |
| Denial of service | A slow app MCP server | 20 second limit, list cached 5 minutes, one app failing leaves the rest working | `apps/tools.go` |
| Elevation | A member calls the administrator's API | `RequireAdmin`, recorded middleware chains | `TestTheMiddlewareChains` |
| Elevation | From an app's sandbox to the shell | Another origin, a sandbox, no top navigation | `Tab.test.tsx` |
| Elevation | SSRF: a manifest URL into the internal network | `netguard`, `mcp_url` on the launch host | `TestAnAppsToolsAreOnItsOwnHost` |

## Attack surface that was removed

- The separate console is gone. The deployment is administered inside the shell.
- Impersonation (support sessions) and the credential codes the console issued are gone.
  Nothing could issue them any more, but two endpoints that needed no sign-in were left.
- The `erp.*` scopes are gone. No code checked them, so they were an empty promise on the
  consent screen.

## Automatic checks (2026-12-19)

| Check | Result |
| --- | --- |
| `govulncheck ./...` (backend, apps/notes) | No vulnerabilities found |
| `npm audit` (web, development dependencies included) | 0 vulnerabilities |
| Load: 50 connections at once, 10 s each, one process on Apple Silicon, local Postgres and Redis | the table below |

| Endpoint | rps | p50 | p95 | p99 | Errors |
| --- | --- | --- | --- | --- | --- |
| `GET /health` | 26 672 | 1.84 ms | 2.31 ms | 2.57 ms | 0 |
| `GET /api/v1/me` | 5 532 | 8.89 ms | 10.21 ms | 11.12 ms | 0 |
| `GET /api/v1/conversations/` | 14 080 | 3.50 ms | 4.17 ms | 4.53 ms | 0 |
| `GET /` (shell) | 81 487 | 0.31 ms | 1.71 ms | 2.38 ms | 0 |

This was measured before each person had a limit. Now everybody signed in may make
`api.requests_per_minute` requests a minute (1200 by default, `/admin`, Settings; 0 is no
limit). It is counted in Redis over all devices and replicas, and beyond it the answer is
429 (`TestAPersonHasTheirOwnRequestBudget`). Without Redis this limit does not apply.

## Independent code review (2026-12-19)

Another agent read the new surfaces (app tools, team consent, App Store, a person's limit,
cookies, notes, the tab bridge) with an attacker's eyes. Each finding was fixed and has a
test:

| Finding | Fix | Test |
| --- | --- | --- |
| An app's manifest names another app's `sso_client_id` and gets the tokens issued to it (tab, tool) | The catalogue allows a client for one app only, and a client id cannot be an app id; before a token is issued, the client's `app_id` must be that app | `TestAClientBelongsToOneApp`, `TestTheAssistantGetsTheToolsOfAppsThePersonHasAndLetIn` |
| One connector's result (mail, say) passed unasked to another app's “read-only” tool | Once another connector's result has reached the model, every connector call asks the person | `TestDataDoesNotCrossToAnotherConnectorUnasked` |
| After consent was withdrawn and given again, a revoked token left in the cache was used | Before a cached token is used, the database is asked whether it is active | `TestTheAssistantGetsAToolTokenOnlyForWhatWasLetIn` |
| Any site could frame notes and hand it a token of its own | `frame-ancestors` is the platform only; the SDK's host is compared with the platform's origin | `TestOnlyThePlatformFramesTheApp` |
| An app used up a person's API limit through `getLaunchToken` | The shell takes no more than one new token in 30 seconds | `Tab.test.tsx` |
| A team administrator's “allow for all members” did not need a recent sign-in | `RequireFreshSignIn(10m)` | recorded middleware chains |

## Compared with nexus-light (2026-12-19)

Every protection of nexus-light was compared with the new code one by one (1 708 test names;
RLS and GRANTs table by table). Those of the platform layer are all still there: CSRF,
CSP/HSTS, netguard, secretbox, OAuth, RLS, TOTP, passkeys, e-ID, lockout, rate limits and
the audit chain. Removing the console had weakened the administrator's side:

| Finding | What was done |
| --- | --- |
| An administrator could sign in with a password alone (the console asked for TOTP) | `/admin` needs a session signed in with a passkey, e-ID, or a password and TOTP (`admin.require_second_factor`, on by default). The TOTP must have been confirmed before the session began. The web application has a Security page |
| An administrator's session lasted 12 hours (8 in the console) | An administrator signs in again after 8 hours (`admin.SessionAge`). Writing still needs a sign-in of the last 10 minutes |
| Three session tests went with impersonation | Restored (`auth/membership_db_test.go`) |
| The workspace role had rights on `platform_settings_history`, and the API's role could change and delete it | The workspace role has none; the API's role may only SELECT and INSERT (append-only) |

Left as they are, on purpose:
- **An administrator's queries do not run as a separate, weaker database role.** The console had
  `gerege_nexus_operator`. They now run on the platform path of the API's role. Bringing the
  role back would add about 100 policies to the schema. All of these queries take parameters
  and have tests.
- **Administration shares its origin with the shell.** The console had its own host and an IP
  allow-list. Now apps are sandboxed by `apps.isolation=enforce`, and each change an
  administrator makes needs a recent sign-in and a second factor. To be stricter, limit
  `/api/v1/admin` by IP at the reverse proxy.

## New surfaces in the chat (2026-12-20)

Each feature taken from LibreChat came in with the protection it needs:

| Feature | Protection |
| --- | --- |
| Attachments (`message_files`) | 4 files; images 5 MB, checked by content; documents 256 KB of UTF-8; the owner's only (`owner_isolation`); downloads have `nosniff` and `CSP: sandbox`, and all but images are `attachment` |
| Images and AI | An image cannot be redacted, so it reaches only the organisation's own model, with `ai.data_policy = local`; otherwise the guard answers `ErrRefused` and the person `ai_images_off` |
| Searching your files | `search_my_files` finds only the caller's documents in this workspace; under `blind` and `public` the model does not read what was found |
| Share links | A 256-bit token with only its SHA-256 in the database; the token travels in the link's fragment and in a POST body, so it stays out of server logs; a snapshot without attachments; only somebody signed in can open it; read by hash on the platform path; `no-store`, `noindex`; revoked at once |
| Temporary chats | Not listed, closed as soon as they expire, deleted by a sweep every 15 minutes |
| Instructions | A member's or workspace's come **after** the platform's rules, framed as “requests”; no route writes a shared prompt |
| Artifacts (HTML/SVG preview) | The `/artifact` page runs in a `sandbox="allow-scripts"` iframe with an opaque origin (no cookies, storage or API) and its own CSP: `sandbox allow-scripts; default-src 'none'`, with fetch, forms and base closed, framed only by this origin; the content comes by `postMessage`, not in the URL. Checked in a browser: scripts run, `fetch` is stopped by the CSP |
| MCP UI widgets | A connector's `ui://` `text/html` resource (≤256 KB, ≤4) never reaches the model (the `_ui` key is taken off before the model or renderFound sees it), is kept with the answer in `messages.widgets` and shows in the artifact sandbox; it is not in a share's snapshot. Actions started by a widget (tool calls, prompts) are not supported yet |
| Choosing a model | Only models in the administrator's `ai.models` whose key is set; anything else falls back to the default; all go through the same guard |

## Hardening review (2026-12-20)

The code was read in full from four directions (sign-in and sessions; workspace isolation and
permissions; chat, AI and connections; the web and HTTP layer). `govulncheck` and `npm audit`
found 0 vulnerabilities; `go vet` and `staticcheck` found only unused code, now removed. No
cross-tenant leak or IDOR reachable over HTTP was found. Found and fixed:

| Severity | Problem | Fix |
| --- | --- | --- |
| High | With a stolen password, adding a passkey or TOTP to get past the administrator's second-factor gate | An account that has a factor adds another only from a session signed in with one (`SessionStore.MayAddFactor`); removing a passkey needs a recent sign-in with a factor |
| High | Open redirect at `/login?next=/%09/evil` (browsers drop the tab) | `safeNext` parses the address as a browser does and keeps only this origin |
| High | Under blind and public, making a title sent data found by tools to the model | When the model may not see data, the title comes from the question alone, through the workspace's own provider |
| Medium | OAuth grants and the `roles` claim of a deactivated member stayed valid | Refresh, userinfo and introspection refuse an inactive membership of that workspace; role claims need `m.active AND r.active` |
| Medium | One person could open about 1000 event streams and make a replica answer 503 | 16 streams a person (`live.PerUser`), 8 answers followed; `/api/v1/me/live` does not count in the load shedder |
| Medium | After workspace data was read, sending it out through a read-only connector (prompt injection) | Once a workspace tool's result has reached the model, any connector call needs the person's approval |
| Medium | `GuardOwn` did not redact tool results | `FunctionResponse` is redacted too |
| Medium | No limit on connections or the tool cache | 20 connections a person, 64 tools a connector, 160 in all; the cache drops what is older than 5 minutes |
| Medium | A question with attachments ran into the 1 MB body limit | `chat.MaxSendBody` for POST to `/conversations/*/messages` |
| Medium | An artifact or widget frame can navigate itself elsewhere (CSP does not stop that) | On a second `load` the frame is closed and the person told; the HTML is handed over only once |
| Low | A wrong code when turning TOTP off, or a wrong recovery code, did not count towards lockout | It counts towards the sign-in lockout, and a locked account gets 429 |
| Low | `/metrics` was open | `METRICS_TOKEN` (Bearer); without one, 404 in production |
| Low | `ALLOWED_ORIGINS` accepted `null`, `*` and http | Only `https://host[:port]` in production |
| Low | A document with a NUL byte broke the conversation | Refused |
| Low | A Bearer token went out in the clear on an https to http redirect | `netguard.Client` refuses a redirect that downgrades |
| Defence in depth | The application's CSP had no `base-uri`, `form-action` or `frame-ancestors`; API answers could be cached | Added; `/api/` answers have `Cache-Control: no-store` |
| Defence in depth | A member's database connection could open another person's session or change its owner, edit or delete the platform's rows (prompts, knowledge, catalogue clients), change a workspace's `suspended_at`, `type` or owner, and read others' consent, codes and push tokens | Restrictive RLS policies and column privileges (`db/migrations/hardening_test.go`) |

Known and left: Redis reads that follow an answer have no client of their own (limited to 8 a
person); chat attachments do not count towards the storage quota; a workspace's session can
write a notification to any person through `registry.notify` (today only by a route whose id
has been checked); a shared snapshot includes what tools found (the interface warns); hosts
cannot frame an embedded page (`X-Frame-Options: DENY`), which would need a
`frame-ancestors` allow-list in use.

## Review of every block (2026-12-25)

The platform and the blocks were read in full once more, from six directions, and each fault
was proved with a test before it was put right. What a person who runs it notices is in the
[changelog](../CHANGELOG.en.md). What holds since then:

| Where | Protection | Test |
| --- | --- | --- |
| Ways of signing in | Linking or removing one needs a sign-in of the last 10 minutes, with a factor when the account has one (`identity/ways_in.go`) | `ways_in_db_test.go` |
| Accounts by SSO | Only an address the provider verified becomes the account's, and nobody is matched by an address the platform made up | `sso_provision_db_test.go` |
| Packages | An early or a second header, or a trailer, does not undo the platform's own | `packages_proxy_test.go` |
| Permissions | One belongs to one app, and an outside app cannot declare the platform's | `contract_test.go`, `upgrade_choices_db_test.go` |
| Load shedder | One address has at most 100 requests whose body has not come (`security/unfinished.go`) | `timeouts_test.go` |
| Connectors | What asks before data crosses to another connector holds for the whole conversation | `crossing_test.go` |
| Identity, E-Signature | An ask is counted before the phone rings, one at a time for a person | `TestAsksAtTheSameTimeAreCounted` |
| Registries | A mask covers all that is in a group, and a mark for personal data every version | `TestAMaskedGroupIsNotSearched`, `TestWhatBecamePersonalIsSoInEveryVersion` |
| Registration | A certificate waits for its fee, and an applicant gives only what applicants are asked for | `TestACertificateIsHandedOverWhenItIsPaidFor`, `TestWhatTheOfficeAddsIsNotTheApplicantsToGive` |
| Workflow, Messaging | What fails or panics is put off, so that it does not keep the others waiting | `TestWhatPanicsDoesNotKeepTheOthersWaiting` |
| Consent | Forgetting puts no older consent into force, and a signed one counts once | `TestForgettingBringsNoOlderConsentIntoForce` |

Known and left: one native step of a script in Workflow (a huge list, very deep nesting) can still
use much memory, so give its container a limit; a link between registries that is published keeps
working after the grant behind it is taken away.

## Not done

- **No penetration test by people has been done.** All of the above is code and automatic tests.
  Before production, an outside team should test the OAuth flows, the tab bridge, RLS and
  e-ID.
- **No usability test with users has been done.** That a 375 px screen does not scroll sideways
  was checked automatically. Real people have not tried it.
- The load test ran on one machine with one session. Calls to a model provider and a real mix
  of many users have not been measured.
- The whole way of an app's tools was checked over local HTTPS (2026-12-19), with Notes on
  `https://localhost:8443` under its own CA and a stand-in server instead of the Gemini API:
  an administrator offers the app, a person installs it and agrees from the tab, the tab's API
  works with the launch token (a forged one gets 401), the assistant calls `list_notes` and
  reads a real note, `add_note` asks first and writes after approval, repeating the same
  approval is refused, and once access is withdrawn the assistant no longer sees the tools. It
  has not been checked with a real model or on a real domain.
