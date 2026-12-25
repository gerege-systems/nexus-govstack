# Naming

[Монгол](NAMING.md) · **English**

One idea has one name: the same in API routes, JSON fields, Go packages and types, and
database schemas, tables and columns. The models are Microsoft Graph (`/me`, collections
scoped by the active tenant), Stripe and GitHub (plural nouns, actions as
`POST /{resource}/{id}/{verb}`), and ChatGPT and Slack (workspaces).

## Terms

| Idea | Name | Not |
| --- | --- | --- |
| Somebody signed in | `user` (in a route, oneself is `me`) | person, citizen, profile (for a human) |
| A personal or an organisation's unit | `workspace`, `type: personal \| team` | tenant, organisation, org |
| Belonging to a workspace | `member` | membership (in the API) |
| The platform's administrator | `admin` (`registry.users.is_admin`) | operator, console, superadmin |
| A workspace's administrator | the workspace's `admin` role | root admin (in the API) |
| The catalogue of apps | `catalog` | store |
| An installed app | `apps` under workspace or me | installed-apps |
| An OAuth client's registration | `oauth-client` | sso-client |
| Staff messenger | `chat` | messages/conversations (kept for the AI chat) |
| A talk with the AI | `conversation` | — |

## Rules for routes

1. The root is `/api/v1`. Each part of a path is lower-case kebab-case, a collection is plural, and a parameter looks like `{id}`.
2. `/me/...` belongs to the person signed in: their account, ways to sign in, sessions and personal data.
3. `/workspace` is the active workspace itself. Its collections, such as `/members`, `/roles` and `/invitations`, sit at the root and are scoped by the session's active workspace, like `/organization` and `/users` in Graph.
4. `/auth/...` is the steps before and around a session: signing in and out, switching workspace, outside providers.
5. `/admin/...` is open to the platform's administrators only.
6. An action is `POST /{collection}/{id}/{verb}` (`/sessions/{id}/revoke`).
7. JSON fields are snake_case. Standard protocols (`/oauth2/*`, `/.well-known/*`) stay as they are.
8. Nothing personal and no key goes into a URL. A search among people or conversations is a POST with a body.

## Routes, old and new (without `/api/v1`)

For whoever moves an integration from the names used before 2026-12-19.

### Signing in
- `GET auth/me` → `GET me`
- `GET auth/tenants` → `GET me/workspaces`
- `POST auth/switch-tenant`, `POST auth/tenants/active` → `POST auth/workspace`
- `auth/bind/*` → `auth/identity-binding/*`
- The other `auth/*` (login, logout, passkey, eid, provider start/callback/link, sso, device-grants) stayed.

### The person (`profile`, `person` → `me`)
- `GET profile` → `GET me`; `POST profile/username` → `PUT me/username`
- `profile/2fa/*` → `me/authentication/totp/*`
- `profile/passkeys/*` → `me/authentication/passkeys/*`
- `POST profile/password` → `POST me/authentication/password`
- `profile/sessions/*` → `me/sessions/*`
- `profile/email/*`, `profile/phone/*`, `profile/identities/*`, `profile/preferences`, `profile/invitations/*`, `profile/dashboard`, `profile/eid/{resource}` → `me/...` (the same path below it)
- `profile/device-grants/*` → `me/devices/*`
- `person/apps/*` → `me/apps/*`
- `me/organisations/*` → `me/workspaces/*` (`founded` → `owned`)
- `POST me/organisation/representatives` → `POST me/representations`
- `me/directory/organisations` → `me/directory/workspaces`
- `me/rp-applications` → `me/relying-party-applications`
- `core/*` (old redirects) → removed

### The active workspace (`tenant`, `organisation`, `admin/access` → `workspace` and collections)
- `tenant/profile` → `workspace`; `tenant/profile/dashboard` → `workspace/dashboard`; `tenant/profile/sync-core` → `workspace/sync`
- `tenant/plan`, `tenant/services/*`, `tenant/children/*` → `workspace/plan`, `workspace/services/*`, `workspace/children/*`
- `admin/access/overview` → `workspace/access`
- `admin/access/roles/*` → `roles/*`
- `admin/access/memberships/{id}/roles` → `members/{id}/roles`
- `admin/access/invitations/*` → `invitations/*`
- `admin/access/join-requests/*` → `join-requests/*`
- `admin/access/requests/{inbox,outbox}` → `access-requests/{inbox,outbox}`
- `GET join/{slug}` → `GET workspaces/{slug}/join`

### Apps
- `store/apps`, `store/apps/{slug}`, `store/apps/{slug}/history` → `catalog/apps/...`
- `store/apps/{slug}/{install,enable,disable,upgrade,auto-update}` → `workspace/apps/{slug}/...`
- `GET installed-apps` → `GET workspace/apps`
- `admin/store/{overview,status,sync}` → `catalog/{overview,status,sync}`
- `miniapps/{slug}/launch` → `tabs/{slug}` (there is one idea of an app; opening in the shell is its `tab` surface)
- `apps/{slug}/*` (proxy to an app's API) stayed
- `sso-clients/apps/*` → `oauth-clients/*`; `sso-clients/{audit,endpoints,scopes,signing-keys}` → `oauth-clients/...`

### Unchanged
`ai/*`, `mcp`.

### Removed (2026-12-19)
Not needed often enough, so removed with their code, routes, tables, SQL functions,
permissions and part of the SDK: `esign/*` (PDF signing, HSM), reports (`reporting`,
schedules, sharing), `partners/*`, `offerings/*`, `profile-details/*`, `monitoring/*`
(Grafana) and the staff messenger (`messages/*`, calls). The e-ID signing ceremony
(`EIDSigner`) stayed, because sign-in and administrators' invitations use it. “Work”
(`me/tasks`, `me/projects`, `me/schedules`, `me/pages`, `pages/{token}`, `me/channels`, the
Telegram webhook, `me/api-keys`) was kept by person outside any workspace, and
`conversations` (below) took its place. `me/skills` and `me/connectors` are the assistant's
tools and stayed.

### Removed (2026-12-20)
To make it work like Claude: `integrations/*` (Google Drive, Dropbox, Meet, webhooks, Token
Hub), which MCP connectors already do; a workspace's legal profile (`workspace_profiles`:
legal name, register number, tax, address, logo, parent), `join_policy`/`join_fields` and
sandbox workspaces, so that a team has only a name; and what was left of the native apps:
`push-tokens`, `web-push`, APNs/FCM/WNS, `auth/device-grants/*`, `me/devices`,
`auth/embed/exchange` and the embed.* cookies. `PUT /workspace` changes only the name.

## Go (done 2026-12-19)

In every Go name, `Tenant`/`Organisation` → `Workspace`, `Person` → `User`, `Membership` →
`Member` (with a type-aware tool; the binding of 264k identifiers was checked to be the
same). JSON tags, SQL, the `X-Tenant-ID` header and values in manifests (the surfaces
`"person"` and `"tenant"`) are on the wire, so they changed together with the database.

Folders and packages:

| Old | New |
| --- | --- |
| `internal/workspace/` (the layer) | `internal/domain/` |
| `person` | `me` |
| `appinstall` | `apps` (`store_*.go` → `catalog_*.go`) |
| `ssoprovider` | `oauthserver` |
| `ssoclients` | `oauthclients` |
| `ssoclient` | `federation` |
| `pushtokens` | `push` |
| `platform/geregecore` | `platform/gateway` |

Files follow the same rule (`tenants.go` → `workspaces.go`, `person_*.go` → `user_*.go`).

## Database and wire (done 2026-12-19)

Changed directly in the single baseline (`00001_baseline.sql`). There was no production, so
there are no aliases for a transition.

| Old | New |
| --- | --- |
| `registry.tenants` (`kind`: `organisation`/`personal`) | `registry.workspaces` (`type`: `team`/`personal`) |
| `tenant_id`, `sender_tenant_id`, … | `workspace_id`, `sender_workspace_id`, … |
| `registry.person_*`, `person_etsi` | `registry.user_*`, `user_etsi` |
| `workspace.memberships`, `membership_roles` | `workspace.members`, `member_roles` |
| `tenant_profiles`, `tenant_quotas` | `workspace_profiles`, `workspace_quotas` |
| role `gerege_nexus_tenant` | `gerege_nexus_workspace` |
| GUC `app.current_tenant`, `app.allowed_tenants` | `app.current_workspace`, `app.allowed_workspaces` |
| policies `organisations_are_read_across`, `person_*_self` | `workspaces_are_read_across`, `a_workspace_is_changed_by_its_own`, `user_*_self` |
| permission and audit codes `tenant.*`, `person.*`, `organisation.read/manage` | `workspace.*`, `user.*`, `workspace.read/manage` |
| JSON `tenant_id`/`tenant_name`/`tenant_slug`/`workspace_kind` | `workspace_id`/`workspace_name`/`workspace_slug`/`workspace_type` |
| JSON `kind` (switcher, group) | `type` |
| header `X-Tenant-ID` | `X-Workspace-ID` |
| manifest surface/gate `"person"`; aliases `tenant`/`operator` | `"user"`; aliases removed |
| join form codes `person.*` | `user.*` |
| app id `io.gerege.nexus.organisation`; local app kind `organisation` | `io.gerege.nexus.workspace`; `workspace` |

Also removed: `registry.tenants.partner_policy`, the tables that renamed old app ids and slugs
(`internal/platform/appid`, `catalog/alias.go`), and the unused `testdata/upgrade/seed.sql`.
Other people's names (Microsoft Entra `tid`/tenant, e-ID) stayed.

## What was left of the console (done 2026-12-19)

| Old | New |
| --- | --- |
| schema `operator` | `platform` (module_jobs, packages, platform_credentials, platform_settings_history) |
| `operator.operator_accounts` | removed; `changed_by` → `registry.users` |
| `registry.operator_impersonations` (`operator_id`, `operator_email`) | `registry.impersonations` (`admin_id`, `admin_email`) |
| `credential_grants.issued_by_operator` | `issued_by` (→ `registry.users`) |
| audit details `operator_id`, actor `operator:<id>` | `admin_id`, `admin:<id>` |
| manifest surface `console`, SDK `ConsoleApp`/`ConsolePageServer` | removed |
| `registry.local_apps.kind` | removed (a plain list) |

In comments and error messages `tenant`/`organisation` → `workspace` (other people's names
stayed: `multi-tenant`, Entra's `tenant`, the gateway's `/core/partner/organization`). `person`
and `membership` in English prose stayed.

## Administering the deployment (`/api/v1/admin`, 2026-12-19)

For users with `registry.users.is_admin`, checked in the database. (`claims.IsAdmin` is a
workspace's administrator, which is another question.) An impersonated session is refused.
Granting, changing and reopening need a new sign-in (10 minutes, “step-up” below); revoking,
clearing, suspending and locking do not. Starting an impersonation is left out on purpose,
because on one domain it would replace the administrator's own session.

| Route | Meaning |
| --- | --- |
| `GET /admin/settings`, `GET /admin/settings/history?key=` | the platform's settings and their history |
| `PUT /admin/settings/{key}` `{value, reason}` | change a setting (step-up) |
| `GET /admin/credentials` | where each key is set (its value never comes back) |
| `PUT /admin/credentials/{name}` `{value}` / `DELETE` | write a key (step-up) / clear it |
| `GET /admin/admins`, `POST /admin/admins` `{email}`, `DELETE /admin/admins/{id}` | list administrators / grant (step-up) / revoke (never the last one) |
| `GET /admin/workspaces?q=`, `POST /admin/workspaces/{id}/suspension` `{reason}` / `DELETE` | find a team workspace by its name / suspend it (all sessions and OAuth tokens end) / resume it (step-up; one its founder is deleting stays closed) |
| `POST /admin/users/search` `{q}`, `POST /admin/users/{id}/lock` `{reason}` / `DELETE` | find an account / lock it (sessions and tokens end; not one's own) / unlock it (step-up) |

Every change writes its audit row (`admin.setting.changed`, `admin.credential.set|cleared`,
`admin.granted|revoked`, `admin.workspace.suspended|resumed`, `admin.user.locked|unlocked`) in
the same transaction.

## Chat (`/api/v1/conversations`, 2026-12-19)

| Route | Meaning |
| --- | --- |
| `GET /conversations?archived=` | your conversations in this workspace, pinned first; the archive with `archived=true`. Temporary ones are not listed |
| `POST /conversations/search` `{q, archived?}` | the same list, with `q` looked for in titles and messages. What somebody searches for is personal, so it is in the body and not in the URL |
| `POST /conversations` `{title?, temporary?}` | a new conversation; a `temporary` one is deleted by a sweep after 24 hours (`expires_at`) |
| `GET /conversations/{id}` | the conversation and its whole tree of messages |
| `PATCH /conversations/{id}` `{title?, pinned?, archived?}` / `DELETE` | rename, pin / delete for good |
| `POST /conversations/{id}/messages` `{text, parent_id?, confirm?, model?, files?}` | ask: the question is kept and the assistant answers. Without `parent_id` it follows the last message; `00000000-…` starts a new tree (editing the first question) |
| `POST /conversations/{id}/messages/{message}/answers?model=` | another answer to that question (a branch), with another model if you like; also asks again after a failure |
| `PUT /conversations/{id}/messages/{message}/feedback` `{rating: 1\|-1\|0, note?}` | 👍 or 👎 for an answer; `0` takes it back (`workspace.message_feedback`) |
| `GET /conversations/{id}/files/{file}` | a file attached to a question, for its owner only: images `inline`, the rest `attachment`; `nosniff`, `CSP: sandbox` |
| `widgets` of an answer, `[{connector, uri, html}]` | the `ui://` HTML a connector's (MCP) tool returned (MCP-UI): shown to the person, not read by the model; drawn in the `/artifact` frame, which reports its height by `postMessage {artifact:"height"}` |
| `GET/POST /me/prompts`, `PUT/DELETE /me/prompts/{id}` `{name, body}` | saved prompts (`workspace.prompts`, owner_isolation): the member's own, in this workspace; name ≤80, text ≤6000, ≤200 a person (`too_many_prompts`). Called in the chat as `/name` |
| `GET /conversations/{id}/live` | the answer being written (after a reload, or on another device): from its start and then as it is written, as an event stream (`delta`, `tool`, `answer`, `error`); 204 when there is none. On the Redis stream `chat:live:{conversation}`, on every replica; always 204 without Redis |
| `POST /conversations/{id}/share` `{message_id}` / `GET` / `DELETE` | make a read-only copy (snapshot) of that branch, replacing the one before / whether there is one / revoke it. The token is returned once, and the database has only its SHA-256 |
| `POST /shares/open` `{token}` | the link is `/s#<token>`, so the token stays out of URL logs. The shared copy: for anybody signed in who has the link, whatever their workspace, read by hash alone on the platform path; without attachments; `no-store`, `noindex` |
| `GET /ai/models` | the models to choose from: the default and `ai.models` (only from providers whose key is set) |
| `GET/PUT /me/instructions` `{content}` | the member's own instructions in this workspace (≤3000), added only when answering them |
| `GET/PUT /workspace/instructions` `{content}` | the workspace's instructions (≤6000): members read them, only its administrator writes them |

- Storage: `workspace.conversations` and `workspace.messages` (a tree by `parent_id`, full-text `search`). A conversation belongs to its author, in the workspace it began in (`owner_isolation`: workspace **and** user). Not a colleague, not the workspace's administrator, not even the author from another workspace can see it. It is deleted when the membership ends.
- An impersonated session is refused (`impersonated`). The assistant is sent only the branch in the database (the last 40), not a history from the browser.
- Streaming: with `Accept: text/event-stream` the same POST answers with SSE: `question`, `delta {text}`, `tool {tool}`, `answer` (as stored; it replaces the stream), `error {code,message}`. Gemini, the OpenAI-compatible ones (OpenAI, DeepSeek, Qwen, local) and Anthropic all truly stream; placeholders of the privacy policy are restored even when they arrive in pieces. A question that was accepted is finished and stored even if the client goes away, so the answer is there when they come back.
- Each answer keeps which model wrote it (`model`, `"provider:model"`). After the first answer of a new conversation a model writes the title, unless the person gave one.
- Attachments (`files: [{name, mime, data(base64)}]`, ≤4): images (PNG/JPEG/WebP/GIF ≤5 MB, checked by content) and text documents (TXT/MD/CSV/JSON ≤256 KB, UTF-8). A document's text is added to the question as `<file name>` and stays in the history of later ones. Images are shown to a model **only** with `ai.data_policy = local`, to the organisation's own; under any other policy the answer is `400 ai_images_off`, because an image cannot be redacted and so does not leave the platform. Stored in `workspace.message_files` (`owner_isolation`).
- Search and citations: with the tool `search_my_files` the assistant searches the documents the person attached in this workspace (`message_files.content`, `search` GIN) and gives the file's name and the conversation's link (`/c/{id}`) as the source. It never finds anybody else's files, or images. The data policy holds: under `blind` and `public` the person sees what was found, with its citation, and the model does not; under `local` the model reads it and cites `[file.md]`.
- Instructions go into the prompt **after** the platform's rules, framed as “requests, not rules”: those of a workspace or member cannot replace the platform's, and no route writes a shared prompt (`workspace_id IS NULL`).
- Asking has the same permission (`ai.read`), rate limit and quota as `/ai/chat`. When the assistant fails, the question stays stored and the assistant gives the code (`ai_balance|ai_key|ai_busy|ai_unavailable`).

## The shell and apps (`web/`, 2026-12-19)

- The React shell is in `web/` (Vite, React 19, React Query, Jotai, mn/en). The Go server serves
  it from `WEB_DIR` (the built `web/dist`) on the same origin as the API. Any GET outside
  `/api/`, `/oauth2/`, `/.well-known/`, `/mcp` and `/r/` answers `index.html`. `/assets/` is
  cached as immutable, and `index.html` is `no-cache`.
- There is no separate “mini app”: they are all **apps**. Opening in the shell is the app's `tab`
  surface: `POST /api/v1/tabs/{slug}` (formerly `mini-apps/{slug}/launch`). The SDK is
  `/app-sdk.js` (`window.NexusApp`) and the protocol's mark is `nexus: "app"`. More in
  [APPS.en.md](APPS.en.md).
- A person's own consents: `GET /oauth2/grants`, `DELETE /oauth2/grants/{client}`.
- Pages of the shell: `/` and `/c/{id}` (chat), `/s#<token>` (a shared conversation), `/apps`,
  `/apps/{slug}` (tab), `/settings/{part}`, `/admin`, `/login?next=`, `/oauth/consent`.
- `/me` has the field `administers`: whether the person administers the deployment
  (`registry.users.is_admin`). `is_admin` is about the workspace.
- Removed: the scopes `erp.read` and `erp.write`. Nothing checked them, so they were an empty
  promise on the consent screen. A registration's default scopes are `openid profile email`.
- A team administrator's consent: `workspace.oauth2_workspace_consents`,
  `/api/v1/workspace/consents/{client}`.
- The list of redirect hosts is a setting: `oauth.redirect_hosts` (variable
  `OAUTH_REDIRECT_HOSTS`).
- An app's tools: `external.mcp_url` in the manifest; the assistant takes `apps.Tool` as
  `ai.ConnectorTool`.
- The token claim `tenant_slug` → `workspace_slug` (federation still reads `tenant_slug` from an
  older peer).
- A tab's menu path `/apps/ext/{slug}` → `/apps/{slug}`, the same as the shell's route.
- The administrator's App Store: `/api/v1/admin/apps/{id}` (`registry.local_apps`). Since the
  console went, nothing had written it.
- A person's API limit: `api.requests_per_minute`. The session cookie in production:
  `__Host-session_token`.
- Removed: impersonation (support sessions) and the credential codes the console issued.
  Nothing could issue them any more, and two endpoints without a sign-in were left.
