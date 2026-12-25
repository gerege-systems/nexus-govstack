# Нэрлэлтийн стандарт

**Монгол** · [English](NAMING.en.md)

Нэг ойлголт = нэг нэр: API route, JSON талбар, Go package/төрөл, DB schema/хүснэгт/баганад ижил.
Загвар: Microsoft Graph (`/me`, идэвхтэй tenant-аар хүрээлэгдсэн collection), Stripe/GitHub (олон
тооны нэр үг, үйлдэл нь `POST /{resource}/{id}/{verb}`), ChatGPT/Slack (workspace).

## Нэр томьёо

| Ойлголт | Нэр | Хэрэглэхгүй |
| --- | --- | --- |
| Нэвтэрсэн хүн | `user` (route дээр өөрийгөө `me`) | person, citizen, profile (хүний утгаар) |
| Хувийн болон байгууллагын нэгж | `workspace`, `type: personal \| team` | tenant, organisation, org |
| Workspace-ийн гишүүнчлэл | `member` | membership (API-д) |
| Платформын админ | `admin` (`registry.users.is_admin`) | operator, console, superadmin |
| Workspace-ийн админ | workspace-ийн `admin` role | root admin (API-д) |
| App-ын каталог | `catalog` | store |
| Суулгасан app | workspace/me доорх `apps` | installed-apps |
| OAuth client бүртгэл | `oauth-client` | sso-client |
| Ажилтнуудын мессенжер | `chat` | messages/conversations (AI чатад үлдээнэ) |
| AI яриа | `conversation` | — |

## Route-ийн дүрэм

1. Үндэс нь `/api/v1`. Замын хэсэг бүр жижиг үсэгтэй kebab-case, collection нь олон тоогоор, параметр нь `{id}` хэлбэртэй.
2. `/me/...` нь нэвтэрсэн хэрэглэгчийнх: түүний бүртгэл, нэвтрэлтийн арга, session, хувийн өгөгдөл.
3. `/workspace` нь идэвхтэй workspace өөрөө. `/members`, `/roles`, `/invitations` зэрэг workspace-ийн collection-ууд үндэс дээрээ байрлаж, session-ий идэвхтэй workspace-аар хүрээлэгдэнэ (Graph `/organization`, `/users` шиг).
4. `/auth/...` нь session эхлэхээс өмнөх болон session-ийг эргэн тойрсон алхмууд: нэвтрэх, гарах, workspace солих, гадны provider.
5. `/admin/...` нь зөвхөн платформын админд нээлттэй.
6. Үйлдэл нь `POST /{collection}/{id}/{verb}` хэлбэртэй (`/sessions/{id}/revoke`).
7. JSON талбар snake_case. Стандарт протоколууд (`/oauth2/*`, `/.well-known/*`) өөрчлөгдөхгүй.
8. URL-д хувийн мэдээлэл, түлхүүр бичихгүй. Хүн, ярианаас хайх нь body-той POST.

## Route-ийн хүснэгт (хуучин → шинэ, `/api/v1`-гүй)

2026-12-19-өөс өмнөх нэрээр холбогдсон системийг шилжүүлэх хүнд зориулав.

### Нэвтрэлт
- `GET auth/me` → `GET me`
- `GET auth/tenants` → `GET me/workspaces`
- `POST auth/switch-tenant`, `POST auth/tenants/active` → `POST auth/workspace`
- `auth/bind/*` → `auth/identity-binding/*`
- Бусад `auth/*` (login, logout, passkey, eid, provider start/callback/link, sso, device-grants) хэвээр.

### Хэрэглэгч (`profile`, `person` → `me`)
- `GET profile` → `GET me`; `POST profile/username` → `PUT me/username`
- `profile/2fa/*` → `me/authentication/totp/*`
- `profile/passkeys/*` → `me/authentication/passkeys/*`
- `POST profile/password` → `POST me/authentication/password`
- `profile/sessions/*` → `me/sessions/*`
- `profile/email/*`, `profile/phone/*`, `profile/identities/*`, `profile/preferences`, `profile/invitations/*`, `profile/dashboard`, `profile/eid/{resource}` → `me/...` (ижил дэд зам)
- `profile/device-grants/*` → `me/devices/*`
- `person/apps/*` → `me/apps/*`
- `me/organisations/*` → `me/workspaces/*` (`founded` → `owned`)
- `POST me/organisation/representatives` → `POST me/representations`
- `me/directory/organisations` → `me/directory/workspaces`
- `me/rp-applications` → `me/relying-party-applications`
- `core/*` (хуучин redirect) → устгана

### Идэвхтэй workspace (`tenant`, `organisation`, `admin/access` → `workspace` ба collection)
- `tenant/profile` → `workspace`; `tenant/profile/dashboard` → `workspace/dashboard`; `tenant/profile/sync-core` → `workspace/sync`
- `tenant/plan`, `tenant/services/*`, `tenant/children/*` → `workspace/plan`, `workspace/services/*`, `workspace/children/*`
- `admin/access/overview` → `workspace/access`
- `admin/access/roles/*` → `roles/*`
- `admin/access/memberships/{id}/roles` → `members/{id}/roles`
- `admin/access/invitations/*` → `invitations/*`
- `admin/access/join-requests/*` → `join-requests/*`
- `admin/access/requests/{inbox,outbox}` → `access-requests/{inbox,outbox}`
- `GET join/{slug}` → `GET workspaces/{slug}/join`

### App-ууд
- `store/apps`, `store/apps/{slug}`, `store/apps/{slug}/history` → `catalog/apps/...`
- `store/apps/{slug}/{install,enable,disable,upgrade,auto-update}` → `workspace/apps/{slug}/...`
- `GET installed-apps` → `GET workspace/apps`
- `admin/store/{overview,status,sync}` → `catalog/{overview,status,sync}`
- `miniapps/{slug}/launch` → `tabs/{slug}` (app нэг л ойлголт; shell дотор нээгдэх нь app-ын `tab` гадаргуу)
- `apps/{slug}/*` (app-ын API proxy) хэвээр
- `sso-clients/apps/*` → `oauth-clients/*`; `sso-clients/{audit,endpoints,scopes,signing-keys}` → `oauth-clients/...`

### Хэвээр үлдсэн
`ai/*`, `mcp`.

### Хасагдсан (2026-12-19)
Онцгой шаардлагагүй тул код, route, хүснэгт, SQL функц, эрх, SDK-ийн хэсгээ дагуулан хасагдсан:
`esign/*` (PDF гарын үсэг, HSM), тайлан (`reporting`, хуваарь, хуваалцал), `partners/*`, `offerings/*`,
`profile-details/*`, `monitoring/*` (Grafana), ажилтны мессенжер (`messages/*`, дуудлага). e-ID-ийн
гарын үсгийн ceremony (`EIDSigner`) нь нэвтрэлт, админ урилгад хэрэглэгддэг тул үлдсэн.
«Work» (`me/tasks`, `me/projects`, `me/schedules`, `me/pages`, `pages/{token}`, `me/channels`, Telegram webhook,
`me/api-keys`) нь workspace-ээс гадуур, хэрэглэгч дээр хадгалагддаг байсан тул `conversations` (доор)-аар солигдсон.
`me/skills`, `me/connectors` нь туслахын хэрэгсэл тул үлдсэн.

### Хасагдсан (2026-12-20)
Claude шиг болгох үүднээс: `integrations/*` (Google Drive, Dropbox, Meet, webhook, Token Hub) — MCP
connector-той давхардсан тул; workspace-ийн хуулийн профайл (`workspace_profiles`: хуулийн нэр, регистр,
татвар, хаяг, лого, эх байгууллага), `join_policy`/`join_fields`, sandbox workspace — баг нь зөвхөн нэртэй;
native app-ын үлдэгдэл: `push-tokens`, `web-push`, APNs/FCM/WNS, `auth/device-grants/*`, `me/devices`,
`auth/embed/exchange` болон embed.* cookie. `PUT /workspace` нь зөвхөн нэр солино.

## Go (2026-12-19 хийгдсэн)

Identifier: `Tenant`/`Organisation` → `Workspace`, `Person` → `User`, `Membership` → `Member` бүх
Go нэрэнд (type-aware хэрэгслээр, 264k identifier-ийн binding өөрчлөгдөөгүйг шалгасан). JSON tag,
SQL, header (`X-Tenant-ID`), manifest-ийн утга (`"person"`, `"tenant"` surface) нь wire тул DB-ийн
алхамд хамт солигдоно.

Folder/package:

| Хуучин | Шинэ |
| --- | --- |
| `internal/workspace/` (давхарга) | `internal/domain/` |
| `person` | `me` |
| `appinstall` | `apps` (`store_*.go` → `catalog_*.go`) |
| `ssoprovider` | `oauthserver` |
| `ssoclients` | `oauthclients` |
| `ssoclient` | `federation` |
| `pushtokens` | `push` |
| `platform/geregecore` | `platform/gateway` |

Файлын нэр мөн ижил дүрмээр (`tenants.go` → `workspaces.go`, `person_*.go` → `user_*.go`).

## DB ба wire (2026-12-19 хийгдсэн)

Нэг baseline (`00001_baseline.sql`) дотор шууд солигдсон; production байхгүй тул шилжилтийн alias үлдээгээгүй.

| Хуучин | Шинэ |
| --- | --- |
| `registry.tenants` (`kind`: `organisation`/`personal`) | `registry.workspaces` (`type`: `team`/`personal`) |
| `tenant_id`, `sender_tenant_id`, … | `workspace_id`, `sender_workspace_id`, … |
| `registry.person_*`, `person_etsi` | `registry.user_*`, `user_etsi` |
| `workspace.memberships`, `membership_roles` | `workspace.members`, `member_roles` |
| `tenant_profiles`, `tenant_quotas` | `workspace_profiles`, `workspace_quotas` |
| role `gerege_nexus_tenant` | `gerege_nexus_workspace` |
| GUC `app.current_tenant`, `app.allowed_tenants` | `app.current_workspace`, `app.allowed_workspaces` |
| policy `organisations_are_read_across`, `person_*_self` | `workspaces_are_read_across`, `a_workspace_is_changed_by_its_own`, `user_*_self` |
| permission/audit код `tenant.*`, `person.*`, `organisation.read/manage` | `workspace.*`, `user.*`, `workspace.read/manage` |
| JSON `tenant_id`/`tenant_name`/`tenant_slug`/`workspace_kind` | `workspace_id`/`workspace_name`/`workspace_slug`/`workspace_type` |
| JSON `kind` (switcher, group) | `type` |
| header `X-Tenant-ID` | `X-Workspace-ID` |
| manifest surface/gate `"person"`; alias `tenant`/`operator` | `"user"`; alias хасагдсан |
| join-form код `person.*` | `user.*` |
| app id `io.gerege.nexus.organisation`; local app kind `organisation` | `io.gerege.nexus.workspace`; `workspace` |

Мөн хасагдсан: `registry.tenants.partner_policy`, хуучин app id/slug-ийн rename хүснэгт
(`internal/platform/appid`, `catalog/alias.go`), ашиглагддаггүй `testdata/upgrade/seed.sql`.
Гадны нэр (Microsoft Entra `tid`/tenant, e-ID) хэвээр.

## Console-ийн үлдэгдэл (2026-12-19 хийгдсэн)

| Хуучин | Шинэ |
| --- | --- |
| schema `operator` | `platform` (module_jobs, packages, platform_credentials, platform_settings_history) |
| `operator.operator_accounts` | хасагдсан; `changed_by` → `registry.users` |
| `registry.operator_impersonations` (`operator_id`, `operator_email`) | `registry.impersonations` (`admin_id`, `admin_email`) |
| `credential_grants.issued_by_operator` | `issued_by` (→ `registry.users`) |
| audit details `operator_id`, actor `operator:<id>` | `admin_id`, `admin:<id>` |
| manifest surface `console`, SDK `ConsoleApp`/`ConsolePageServer` | хасагдсан |
| `registry.local_apps.kind` | хасагдсан (энгийн жагсаалт) |

Comment, алдааны мессеж дэх `tenant`/`organisation` → `workspace` (гадны нэр: `multi-tenant`, Entra `tenant`,
gateway-ийн `/core/partner/organization` хэвээр). Англи prose дахь `person`, `membership` хэвээр.

## Deployment-ийн удирдлага (`/api/v1/admin`, 2026-12-19)

`registry.users.is_admin`-тэй хэрэглэгчид (DB-ээс шалгана; `claims.IsAdmin` нь workspace-ийн админ — өөр асуулт).
Impersonated session татгалзана. Олгох/өөрчлөх/дахин нээх нь шинэ нэвтрэлт (10 мин) шаардана; цуцлах/арилгах/түдгэлзүүлэх/түгжих шаардахгүй.
Impersonation эхлүүлэх боломж зориуд байхгүй (нэг домэйн дээр админы session-ыг солих тул).

| Route | Утга |
| --- | --- |
| `GET /admin/settings`, `GET /admin/settings/history?key=` | платформын тохиргоо, түүх |
| `PUT /admin/settings/{key}` `{value, reason}` | тохиргоо өөрчлөх (step-up) |
| `GET /admin/credentials` | түлхүүр хаана байгаа (утга хэзээ ч буцахгүй) |
| `PUT /admin/credentials/{name}` `{value}` / `DELETE` | түлхүүр бичих (step-up) / арилгах |
| `GET /admin/admins`, `POST /admin/admins` `{email}`, `DELETE /admin/admins/{id}` | админ жагсаах / олгох (step-up) / цуцлах (сүүлчийнхийг биш) |
| `GET /admin/workspaces?q=`, `POST /admin/workspaces/{id}/suspension` `{reason}` / `DELETE` | team workspace хайх / түдгэлзүүлэх (бүх session, OAuth токен дуусна) / сэргээх (step-up; үүсгэгч нь устгаж буй нь хаалттай хэвээр) |
| `POST /admin/users/search` `{q}`, `POST /admin/users/{id}/lock` `{reason}` / `DELETE` | данс хайх / түгжих (session, токен дуусна; өөрийгөө биш) / тайлах (step-up) |

Өөрчлөлт бүр audit мөрөө (`admin.setting.changed`, `admin.credential.set|cleared`, `admin.granted|revoked`, `admin.workspace.suspended|resumed`, `admin.user.locked|unlocked`) нэг transaction-д бичнэ.

## Чат (`/api/v1/conversations`, 2026-12-19)

| Route | Утга |
| --- | --- |
| `GET /conversations?archived=` | өөрийн харилцаа энэ workspace-д (pinned эхэнд); `archived=true` бол архив. Түр харилцаа жагсаалтад орохгүй |
| `POST /conversations/search` `{q, archived?}` | мөн жагсаалт, `q`-г гарчиг, мессежийн текстээс хайна. Хайсан үг хувийн мэдээлэл тул URL-д биш, body-д |
| `POST /conversations` `{title?, temporary?}` | шинэ харилцаа; `temporary` бол 24 цагийн дараа sweep устгана (`expires_at`) |
| `GET /conversations/{id}` | харилцаа, мессежийн мод бүтнээрээ |
| `PATCH /conversations/{id}` `{title?, pinned?, archived?}` / `DELETE` | нэрлэх, тогтоох / устгах (бүрмөсөн) |
| `POST /conversations/{id}/messages` `{text, parent_id?, confirm?, model?, files?}` | асуух: асуулт хадгалагдаж, туслах хариулна. `parent_id` байхгүй бол хамгийн сүүлийн мессежийг дагана; `00000000-…` бол шинэ мод (эхний асуултыг засах) |
| `POST /conversations/{id}/messages/{message}/answers?model=` | тухайн асуултад өөр хариулт (салаа), хүсвэл өөр загвараар; бүтэлгүйтсэн хариултыг дахин авах |
| `PUT /conversations/{id}/messages/{message}/feedback` `{rating: 1\|-1\|0, note?}` | хариултад 👍/👎; `0` бол буцаана (`workspace.message_feedback`) |
| `GET /conversations/{id}/files/{file}` | асуултад хавсаргасан файл, эзэнд нь л: зураг `inline`, бусад нь `attachment`; `nosniff`, `CSP: sandbox` |
| Хариултын `widgets` `[{connector, uri, html}]` | connector (MCP) tool-ын буцаасан `ui://` HTML (MCP-UI): хүнд л харагдана, загвар уншихгүй; `/artifact` frame-д зурагдана, frame өндрөө `postMessage {artifact:"height"}`-ээр хэлнэ |
| `GET/POST /me/prompts`, `PUT/DELETE /me/prompts/{id}` `{name, body}` | хадгалсан prompt (`workspace.prompts`, owner_isolation): тухайн гишүүнийх л, энэ workspace-д; нэр ≤80, текст ≤6000, нэг хүнд ≤200 (`too_many_prompts`). Чатад `/нэр` гэж дуудна |
| `GET /conversations/{id}/live` | бичигдэж буй хариулт (дахин ачаалсан, өөр төхөөрөмж): эхнээс нь, дараа нь бичигдэхийн хирээр event-stream (`delta`, `tool`, `answer`, `error`); байхгүй бол 204. Redis stream `chat:live:{conversation}` дээр, бүх replica-д; Redis-гүй бол үргэлж 204 |
| `POST /conversations/{id}/share` `{message_id}` / `GET` / `DELETE` | тухайн салааны уншихад зориулсан хуулбар (snapshot) үүсгэх (өмнөхийг солино), байгаа эсэх, цуцлах. Токен нэг удаа л буцна, DB-д зөвхөн SHA-256 |
| `POST /shares/open` `{token}` | линк нь `/s#<token>`: токен URL-ийн лог руу орохгүй. Хуваалцсан хуулбар: нэвтэрсэн, линктэй хэн ч (workspace-ээс үл хамааран), platform path-аар зөвхөн hash-аар уншина; хавсралт ордоггүй; `no-store`, `noindex` |
| `GET /ai/models` | сонгож болох загварууд: анхдагч + `ai.models` (түлхүүр нь тавигдсан үйлчилгээ үзүүлэгчийнх л) |
| `GET/PUT /me/instructions` `{content}` | гишүүний өөрийн заавар энэ workspace-д (≤3000), зөвхөн түүнд хариулахад нэмэгдэнэ |
| `GET/PUT /workspace/instructions` `{content}` | workspace-ийн заавар (≤6000): гишүүд уншина, workspace-ийн админ л бичнэ |

- Хадгалалт: `workspace.conversations`, `workspace.messages` (`parent_id`-тай мод, FTS `search`). Харилцаа нь зохиогчийнх, эхэлсэн workspace-дээ (`owner_isolation`: workspace **ба** хэрэглэгч). Хамт ажиллагч, workspace-ийн админ, өөр workspace дахь зохиогч өөрөө ч харахгүй. Гишүүнчлэл дуусахад харилцаа хамт устана.
- Impersonated session татгалзана (`impersonated`). Туслахад зөвхөн DB-д буй салааг (сүүлийн 40) явуулна, хөтөчийн илгээсэн түүхийг биш.
- Streaming: `Accept: text/event-stream` илгээвэл ижил POST нь SSE буцаана — `question`, `delta {text}`, `tool {tool}`, `answer` (хадгалсан хэлбэр, урсгалыг орлоно), `error {code,message}`. Gemini, OpenAI-нийцтэй (OpenAI/DeepSeek/Qwen/local), Anthropic бүгд жинхэнэ урсгалтай; нууцлалын policy-ийн placeholder хэсэгчилж ирсэн ч сэргээгдэнэ. Хүлээн авсан асуулт клиент тасарсан ч дуусаж хадгалагдана — буцаж ирэхэд хариулт бэлэн (resume).
- Хариулт бүр аль загвар бичсэнээ (`model`, `"provider:model"`) хадгална. Шинэ харилцааны эхний хариултын дараа загвар гарчиг бичнэ (хүн өөрөө нэр өгсөн бол үгүй).
- Хавсралт (`files: [{name, mime, data(base64)}]`, ≤4): зураг (PNG/JPEG/WebP/GIF ≤5 MB, агуулгаар нь шалгана) ба текст баримт (TXT/MD/CSV/JSON ≤256 KB, UTF-8). Баримтын текст асуултад `<file name>` хэлбэрээр нэмэгдэж, дараагийн асуултын түүхэнд ч орно. Зургийг **зөвхөн** `ai.data_policy = local` үед байгууллагын өөрийн загварт үзүүлнэ; бусад бодлогод `400 ai_images_off` (зураг редакцлагдахгүй тул платформоос гарахгүй). Хадгалалт: `workspace.message_files` (`owner_isolation`).
- Хайлт ба ишлэл: туслах `search_my_files` tool-оор хэрэглэгчийн энэ workspace-д хавсаргасан баримтуудаас (`message_files.content`, `search` GIN) хайж, файлын нэр ба харилцааны холбоосыг (`/c/{id}`) эх сурвалж болгон өгнө. Бусдын файл, зураг хэзээ ч олдохгүй. Data policy хэвээр: `blind`/`public` үед олдсоныг загвар биш, хүн өөрөө ишлэлтэйгээр харна; `local` үед загвар уншаад `[файл.md]` гэж иш татна.
- Заавар нь платформын дүрмийн **дараа**, «хүсэлт, дүрэм биш» гэж хүрээлэгдэж prompt-д ордог: workspace-ийн болон гишүүний заавар платформын дүрмийг сольж чадахгүй, хуваалцсан (`workspace_id IS NULL`) prompt-ыг хэн ч route-оор бичихгүй.
- Асуух нь `/ai/chat`-тай ижил эрх (`ai.read`), rate limit, quota-тай. Туслах бүтэлгүйтвэл асуулт хадгалагдсан хэвээр, кодыг нь туслах өөрөө өгнө (`ai_balance|ai_key|ai_busy|ai_unavailable`).

## Shell ба app-ууд (`web/`, 2026-12-19)

- React shell нь `web/` хавтсанд байна (Vite, React 19, React Query, Jotai, mn/en). Go server
  `WEB_DIR`-ээс (build хийсэн `web/dist`) API-тай нэг origin дээр түүнийг үйлчилнэ.
  `/api/`, `/oauth2/`, `/.well-known/`, `/mcp`, `/r/` модноос бусад GET хүсэлтэд `index.html` буцна.
  `/assets/` нь immutable cache-тэй, `index.html` нь `no-cache`.
- «Mini app» гэсэн тусдаа ойлголт байхгүй, бүгд **app** юм. Shell дотор нээгдэх нь app-ын `tab`
  гадаргуу: `POST /api/v1/tabs/{slug}` (хуучин нэр `mini-apps/{slug}/launch`). SDK нь
  `/app-sdk.js` (`window.NexusApp`), протоколын тэмдэг нь `nexus: "app"`. Дэлгэрэнгүйг [APPS.md](APPS.md)-аас үзнэ үү.
- Хэрэглэгчийн өөрийн зөвшөөрлүүд: `GET /oauth2/grants`, `DELETE /oauth2/grants/{client}`.
- Shell-ийн хуудсууд: `/` болон `/c/{id}` (чат), `/s#<token>` (хуваалцсан яриа), `/apps`, `/apps/{slug}` (tab),
  `/settings/{part}`, `/admin`, `/login?next=`, `/oauth/consent`.
- `/me`-д `administers` талбар нэмэгдсэн: хэрэглэгч deployment-ийн админ эсэх
  (`registry.users.is_admin`). Харин `is_admin` нь тухайн workspace-ийнх.
- Хасагдсан: `erp.read`/`erp.write` scope-ууд. Тэдгээрийг хаана ч шалгадаггүй байсан тул consent
  дэлгэц дээр хоосон амлалт болж байв. Бүртгэлийн анхдагч scope нь `openid profile email`.
- Багийн админы зөвшөөрөл: `workspace.oauth2_workspace_consents`, `/api/v1/workspace/consents/{client}`.
- Redirect хостын жагсаалт тохиргоо болсон: `oauth.redirect_hosts` (env `OAUTH_REDIRECT_HOSTS`).
- App-ын tool: manifest `external.mcp_url`; туслах `apps.Tool`-ыг `ai.ConnectorTool` болгон авна.
- Token-ы claim `tenant_slug` → `workspace_slug` (federation нь хуучин peer-ийн `tenant_slug`-ийг уншсаар).
- Tab-ын menu зам `/apps/ext/{slug}` → `/apps/{slug}` (shell-ийн route-тэй ижил).
- Админы App Store: `/api/v1/admin/apps/{id}` (`registry.local_apps`). Console хасагдсанаас хойш үүнийг бичих газар байгаагүй.
- Хэрэглэгчийн API хязгаар: `api.requests_per_minute`. Production-ийн session cookie: `__Host-session_token`.
- Хасагдсан: impersonation (support session) болон console-оос олгодог credential code.
  Тэдгээрийг олгох газар байхгүй болсон бөгөөд нэвтрэлтгүй хоёр endpoint үлдээд байсан.
