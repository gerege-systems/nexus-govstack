# Аюулгүй байдал: threat model

**Монгол** · [English](SECURITY.en.md)

Энэ баримт платформын хэн юуг хамгаалах ёстой, ямар хамгаалалт кодонд байгаа, юу хараахан
шалгагдаагүйг бичнэ. 2026-12-19-ний байдлаар. Хамгаалалт бүр файлын нэр эсвэл тестийн нэрээр
заагдсан тул кодоос шууд шалгаж болно. Эмзэг байдал мэдээлэх бол
[аюулгүй байдлын бодлогыг](../.github/SECURITY.md) үзнэ үү.

## Хамгаалах зүйлс

| Хөрөнгө | Хаана | Хэн хандах ёстой |
| --- | --- | --- |
| Яриа, мессеж, файл | `workspace.*` | Зөвхөн эзэн нь, тухайн workspace дотор |
| Нэвтрэх session | `workspace.sessions` (hash), cookie `__Host-session_token` (production) | Эзэн хөтөч |
| OAuth token, consent | `workspace.oauth2_*` | Тухайн app, тухайн хэрэглэгч, тухайн workspace |
| Нууц түлхүүр (provider API key, client secret) | `credentials`, hash | Админ бичнэ, хэн ч буцааж уншихгүй |
| e-ID иргэний мэдээлэл (РД) | `registry.users` | Эзэн нь, зөвшөөрсөн app |
| Deployment-ийн тохиргоо | `settings` | Deployment-ийн админ (`registry.users.is_admin`) |

## Итгэлцлийн хил

```
хөтөч (shell)  ──cookie──▶  Go API  ──RLS GUC──▶  Postgres
   │  postMessage                │  netguard
   ▼                             ▼
app tab (өөр origin)        app MCP / LLM provider / e-ID
```

1. **Хөтөч ↔ API.** Cookie-оор баталгаажсан бичих хүсэлт бүр манай хуудаснаас ирсэн гэх
   нотолгоотой байх ёстой (`security/csrf.go`). Cookie нь `HttpOnly`, `SameSite=Lax`; production-д `Secure` бөгөөд `__Host-` угтвартай тул хөтөч түүнийг domain-гүй, `Path=/` байхыг шаардана. Дэд домэйн өөрийн session суулгаж чадахгүй (`TestProductionSessionsUseAHostOnlyCookie`).
2. **API ↔ DB.** Workspace-ийн хүсэлт `gerege_nexus_workspace` role-оор, `app.current_workspace`
   болон `app.current_user` GUC-тэй явна. Хүснэгт бүрд RLS `ENABLE` + `FORCE`
   (`dbguard/rls_integration_test.go`). Шинэ хүснэгт policy-гүй бол тест унана.
3. **Shell ↔ app tab.** App өөрийн origin дээр sandbox frame-д нээгдэнэ. Deployment-ийн өөрийн
   сайтын app-ыг frame-д нээхгүй (`ValidateEmbedOrigin`, `ownSite`). Bridge зөвхөн өөрийн нээсэн
   frame-ийн origin-д хариулна (`web/src/apps/protocol.ts`).
4. **API ↔ гадаад сервис.** App-ын MCP, хэрэглэгчийн connector, webhook руу явах хүсэлт бүр
   `netguard`-аар явна. Энэ нь хувийн, loopback, link-local хаягийг DNS шийдсэний дараа хориглоно.
   Платформоос гарах HTTPS дуудлага TLS 1.3 шаардана (`platform/outbound`).

## STRIDE

| Аюул | Жишээ | Хамгаалалт | Нотолгоо |
| --- | --- | --- | --- |
| Spoofing | Хулгайлсан session cookie | `HttpOnly` cookie, DB-д зөвхөн hash, session цуцлах | `auth/session_revoke.go` |
| Spoofing | Өөр app-ын token-оор манай app руу | Introspection зөвхөн өөрийн client-ийн token-ыг идэвхтэй гэнэ | `TestAnAppTakesOnlyItsOwnTokens` |
| Spoofing | Нууц үг таах | argon2id, нэвтрэлтийн rate limit (IP + Redis shared) | `security/password.go`, `sharedlimit.go` |
| Tampering | Өөр workspace-ийн мөрийг өөрчлөх | RLS, `FORCE`, tenant GUC | `dbguard` тестүүд |
| Tampering | Redirect URI-г өөр сайт руу | Бүртгэлтэй URI яг таарах, `oauth.redirect_hosts` | `oauthserver/redirect.go` |
| Repudiation | Админ үйлдэл үгүйсгэх | Тохиргоо өөрчлөхөд шалтгаан заавал, `audit_events` | `admin/Settings.tsx`, `audit/audit.go` |
| Info disclosure | 500 алдаагаар дотоод мэдээлэл | `httpx.ServerError` зөвхөн ерөнхий текст буцаана | `server_errors_test` |
| Info disclosure | App гишүүний мэдээллийг зөвшөөрөлгүй унших | Consent, scope ⊆ бүртгэл, туслах зөвшөөрөлгүй app-ыг алгасна | `TestTheAssistantGetsAToolTokenOnlyForWhatWasLetIn` |
| Info disclosure | Launch token лог/referrer-т | URL fragment, SDK шууд арилгана, `no-referrer` | `public/app-sdk.js` |
| DoS | Нэг IP-ээс бүртгэл, token спам | Endpoint тус бүрийн budget | `registration_limit_test.go` |
| DoS | App MCP удаан хариулах | 20 сек хязгаар, жагсаалт 5 мин cache, нэг app унахад бусад нь ажиллана | `apps/tools.go` |
| Elevation | Гишүүн админы API дуудах | `RequireAdmin`, middleware chain golden | `TestTheMiddlewareChains` |
| Elevation | App sandbox-оос shell руу | Өөр origin, sandbox, top navigation хориотой | `Tab.test.tsx` |
| Elevation | SSRF: manifest-ийн URL дотоод сүлжээ рүү | `netguard`, `mcp_url` launch host дээр | `TestAnAppsToolsAreOnItsOwnHost` |

## Халдлагын гадаргууг багасгасан

- Console бүхэлдээ хасагдсан. Deployment-ийг анхны админ shell дотроос удирдана.
- Impersonation (support session) болон console-оос олгодог credential code хасагдсан. Тэдгээрийг
  олгох газар байхгүй болсон ч нэвтрэлтгүй хоёр endpoint үлдсэн байсан.
- `erp.*` scope хасагдсан. Тэдгээрийг шалгах код байгаагүй тул consent дэлгэц дээр хоосон амлалт байв.

## Автомат шалгалт (2026-12-19)

| Шалгалт | Үр дүн |
| --- | --- |
| `govulncheck ./...` (backend, apps/notes) | No vulnerabilities found |
| `npm audit` (web, dev dependency-тэй) | 0 vulnerabilities |
| Ачаалал: 50 зэрэг холболт, тус бүр 10 сек, Apple Silicon дээрх нэг процесс, Postgres/Redis локал | доорх хүснэгт |

| Endpoint | rps | p50 | p95 | p99 | Алдаа |
| --- | --- | --- | --- | --- | --- |
| `GET /health` | 26 672 | 1.84 ms | 2.31 ms | 2.57 ms | 0 |
| `GET /api/v1/me` | 5 532 | 8.89 ms | 10.21 ms | 11.12 ms | 0 |
| `GET /api/v1/conversations/` | 14 080 | 3.50 ms | 4.17 ms | 4.53 ms | 0 |
| `GET /` (shell) | 81 487 | 0.31 ms | 1.71 ms | 2.38 ms | 0 |

Дээрх хэмжилт хэрэглэгч тус бүрийн хязгаарыг нэмэхээс өмнө хийгдсэн. Одоо нэвтэрсэн хүн бүр
минутад `api.requests_per_minute` (анхдагч 1200, `/admin` → Тохиргоо, 0 бол хязгааргүй) хүсэлт
илгээж болно. Бүх төхөөрөмж, бүх replica нийлээд Redis-д тоологдоно; хэтэрвэл 429
(`TestAPersonHasTheirOwnRequestBudget`). Redis-гүй үед энэ хязгаар үйлчлэхгүй.

## Бие даасан код review (2026-12-19)

Шинэ гадаргуунуудыг (app tool, багийн зөвшөөрөл, App Store, хэрэглэгчийн хязгаар, cookie, notes,
tab bridge) өөр агент халдагчийн нүдээр уншсан. Олдвор бүр засагдаж, тестээр бэхжсэн:

| Олдвор | Засвар | Тест |
| --- | --- | --- |
| App manifest өөр app-ын `sso_client_id`-г нэрлээд тэр app-д олгосон token-ыг авах (tab, tool) | Catalog нэг client-ийг нэг app-д л зөвшөөрнө, client id нь app id байж болохгүй; token олгохын өмнө client-ийн `app_id` тухайн app мөн эсэхийг шалгана | `TestAClientBelongsToOneApp`, `TestTheAssistantGetsTheToolsOfAppsThePersonHasAndLetIn` |
| Нэг connector-ын үр дүнг (жишээ нь мэйл) өөр app-ын «read-only» tool руу зөвшөөрөлгүй дамжуулах | Өөр connector-ын үр дүн model-д орсны дараах connector дуудлага бүр хүнээс зөвшөөрөл асууна | `TestDataDoesNotCrossToAnotherConnectorUnasked` |
| Зөвшөөрлөө цуцлаад дахин өгөхөд cache-д үлдсэн цуцлагдсан token ашиглагдах | Cache-ийн token-ыг ашиглахаас өмнө DB-д идэвхтэй эсэхийг шалгана | `TestTheAssistantGetsAToolTokenOnlyForWhatWasLetIn` |
| Дурын сайт notes-ийг frame хийж өөрийн token-ыг өгөх | `frame-ancestors` зөвхөн платформ; SDK-ийн host-ыг платформын origin-той тулгана | `TestOnlyThePlatformFramesTheApp` |
| App `getLaunchToken`-оор хэрэглэгчийн API хязгаарыг шавхах | Shell 30 секундэд нэгээс олон шинэ token авахгүй | `Tab.test.tsx` |
| Багийн админы «бүх гишүүнд зөвшөөрөх» сүүлийн нэвтрэлт шаардаагүй | `RequireFreshSignIn(10m)` | middleware golden |

## nexus-light-тай харьцуулалт (2026-12-19)

nexus-light-ын хамгаалалт бүрийг шинэ кодтой нэг бүрчлэн тулгасан (1 708 тестийн нэр, RLS болон GRANT-ыг хүснэгт бүрээр).
Платформын давхаргын хамгаалалтууд бүгд хэвээр байна: CSRF, CSP/HSTS, netguard, secretbox, OAuth, RLS, TOTP, passkey, e-ID,
lockout, rate limit, audit chain. Console-ыг хассанаар admin талд дараах сулрал гарсан байсан:

| Олдвор | Шийдэл |
| --- | --- |
| Admin нууц үг дангаар нэвтэрч болдог байсан (console TOTP шаарддаг байсан) | `/admin` нь passkey, e-ID эсвэл нууц үг + TOTP-оор нэвтэрсэн сесс шаардана (`admin.require_second_factor`, анхдагчаар асаалттай). TOTP нь сесс нээгдэхээс өмнө баталгаажсан байх ёстой. Вэбэд «Хамгаалалт» хуудас нэмсэн. |
| Admin сесс 12 цаг хүчинтэй байсан (console 8 цаг) | Admin нэвтэрснээс хойш 8 цагийн дараа дахин нэвтэрнэ (`admin.SessionAge`). Бичих үйлдлүүдэд 10 минутын fresh sign-in хэвээр. |
| Impersonation-тэй хамт 3 сессийн тест устсан | Сэргээсэн (`auth/membership_db_test.go`). |
| `platform_settings_history`-д workspace role эрхтэй, API role засаж устгаж чаддаг | Workspace-ийн эрх хасагдсан; API role зөвхөн SELECT, INSERT (append-only). |

Шийдээгүй, санаатайгаар:
- **Admin query-ууд тусгай бага эрхтэй DB role-оор ажилладаггүй.** Console `gerege_nexus_operator` role-той байсан. Admin одоо API role-ийн
  platform path дээр ажиллана. Тусгай role-ыг сэргээх нь schema-д ~100 policy нэмнэ. Admin кодын бүх query параметртэй, тестээр хамгаалагдсан.
- **Admin нь shell-тэй нэг origin.** Console тусдаа host, IP allowlist-тэй байсан. Одоо app-ууд `apps.isolation=enforce`-оор sandbox-лагддаг,
  admin бичих үйлдэл бүр fresh sign-in болон хоёр дахь хамгаалалт шаарддаг. Илүү хатуу байлгах бол reverse proxy дээр `/api/v1/admin`-ыг IP-ээр хязгаарлана.

## Чатын шинэ гадаргуу (2026-12-20)

LibreChat-аас авсан функц бүрийг хамгаалалтын шаардлагатай нь хамт оруулсан:

| Функц | Хамгаалалт |
| --- | --- |
| Хавсралт (`message_files`) | 4 файл, зураг 5 MB (агуулгаар нь шалгана), баримт 256 KB UTF-8; эзэнд нь л (`owner_isolation`); татахад `nosniff`, `CSP: sandbox`, зурагнаас бусад нь `attachment` |
| Зураг ба AI | Зураг редакцлагдахгүй тул зөвхөн `ai.data_policy = local` үед байгууллагын өөрийн загварт очно, бусад үед guard `ErrRefused`, хэрэглэгчид `ai_images_off` |
| Өөрийн файлаас хайх | `search_my_files` зөвхөн дуудагчийн энэ workspace дахь баримтыг олно; `blind`/`public` үед олдсоныг загвар уншихгүй |
| Хуваалцах линк | 256 бит токен, DB-д зөвхөн SHA-256; токен линкийн fragment болон POST body-д явдаг тул серверийн логт үлдэхгүй; snapshot (хавсралтгүй); нэвтэрсэн хүн л нээнэ; platform path-аар hash-аар л уншина; `no-store`, `noindex`; шууд цуцлагдана |
| Түр чат | жагсаалтад орохгүй, хугацаа дуусмагц хаагдана, 15 минут тутамд sweep устгана |
| Заавар | гишүүн/workspace-ийн заавар платформын дүрмийн **дараа**, «хүсэлт» гэж хүрээлэгдэнэ; хуваалцсан prompt-ыг route-оор бичихгүй |
| Artifacts (HTML/SVG preview) | `/artifact` хуудас `sandbox="allow-scripts"` iframe-д opaque origin-оор ажиллана (cookie, storage, API хүрэхгүй); өөрийн CSP: `sandbox allow-scripts; default-src 'none'`, fetch/form/base хаалттай, зөвхөн энэ origin frame хийнэ; агуулгыг URL-д биш `postMessage`-ээр дамжуулна. Браузер дээр шалгасан: script ажиллана, `fetch` CSP-ээр хаагдана |
| MCP UI widget | connector-ийн `ui://` `text/html` resource (≤256 KB, ≤4) нь загварт хэзээ ч очихгүй (`_ui` түлхүүрийг загвар/renderFound-оос өмнө салгана), хариулттай хамт `messages.widgets`-д хадгалагдаж artifact sandbox frame-д харагдана; хуваалцах snapshot-д орохгүй. Widget-ээс эхлэх үйлдэл (tool дуудах, prompt) одоогоор дэмжихгүй |
| Model сонголт | админы `ai.models`-д байгаа, түлхүүр нь тавигдсан загвар л; бусад нь анхдагч руу буцна; бүгд ижил guard-аар |

## Hardening review (2026-12-20)

Дөрвөн чиглэлээр (нэвтрэлт ба session, workspace тусгаарлалт ба эрх, чат/AI/холболт,
вэб ба HTTP давхарга) кодыг бүтнээр нь уншиж шалгасан. `govulncheck`, `npm audit` 0
эмзэг байдал; `go vet`, `staticcheck` зөвхөн ашиглагдаагүй код олсон (устгасан). HTTP-ээр
хүрч болох cross-tenant алдагдал, IDOR олдсонгүй. Олдсон ба зассан:

| Ноцтой байдал | Асуудал | Засвар |
| --- | --- | --- |
| Өндөр | Хулгайлсан нууц үгээр passkey/TOTP нэмээд админы second-factor хаалгыг давах | Аль хэдийн factor-тай данс шинийг зөвхөн тийм factor-оор нэвтэрсэн session-оос нэмнэ (`SessionStore.MayAddFactor`); passkey устгахад шинэхэн, factor-той нэвтрэлт хэрэгтэй |
| Өндөр | `/login?next=/%09/evil` open redirect (браузер tab-ыг хаядаг) | `safeNext` хаягийг браузер шиг задлаад зөвхөн энэ origin-ыг үлдээнэ |
| Өндөр | Блайнд/public үед гарчиг үүсгэхэд tool-ын олсон өгөгдөл загварт очдог байсан | Загвар өгөгдөл харахгүй үед гарчгийг зөвхөн асуултаас; workspace-ийн өөрийн provider-оор |
| Дунд | Идэвхгүй болсон гишүүний OAuth grant, `roles` claim хүчинтэй хэвээр | Refresh/userinfo/introspection тухайн workspace-ийн идэвхгүй гишүүнчлэлийг татгалзана; role claim-д `m.active AND r.active` |
| Дунд | Нэг хэрэглэгч ~1000 event-stream нээж replica-г 503 болгох | Нэг хүнд 16 stream (`live.PerUser`), 8 дагаж буй хариулт; `/api/v1/me/live` load shedder-т тоологдохгүй |
| Дунд | Workspace-ийн өгөгдөл уншсаны дараа read-only connector-оор гадагш гаргах (prompt injection) | Workspace tool-ын үр дүн загварт орсны дараа ямар ч connector дуудлага хүний баталгаа хүснэ |
| Дунд | `GuardOwn` tool-ын үр дүнг редакцлахгүй байсан | `FunctionResponse` мөн редакцлагдана |
| Дунд | Холболтын тоо, tool-ын cache хязгааргүй | Хүнд 20 холболт, connector-т 64, нийт 160 tool; cache 5 минутаас хуучныг хаяна |
| Дунд | Хавсралттай асуулт 1 MB body хязгаарт тээглэдэг байсан | `/conversations/*/messages` POST-д `chat.MaxSendBody` |
| Дунд | Artifact/widget frame өөрөө өөр хуудас руу шилжиж чадна (CSP үүнийг хаадаггүй) | Хоёр дахь `load` дээр frame-ийг хааж мэдэгдэнэ; HTML-ийг ганц удаа л дамжуулна |
| Бага | TOTP унтраах/recovery code-д буруу код lockout-д тоологдохгүй | Нэвтрэлтийн lockout-д тоологдоно, түгжигдсэн үед 429 |
| Бага | `/metrics` нээлттэй | `METRICS_TOKEN` (Bearer); production-д токенгүй бол 404 |
| Бага | `ALLOWED_ORIGINS`-д `null`, `*`, http орж болно | Production-д зөвхөн `https://host[:port]` |
| Бага | NUL байттай баримт харилцааг эвддэг | Хүлээж авахгүй |
| Бага | https→http redirect дээр Bearer токен ил дамжина | `netguard.Client` downgrade redirect-ийг татгалзана |
| Гүнзгий хамгаалалт | SPA CSP-д `base-uri`, `form-action`, `frame-ancestors` алга; API хариу кэшлэгдэж болно | Нэмсэн; `/api/` хариу `Cache-Control: no-store` |
| Гүнзгий хамгаалалт | Гишүүний DB холболт өөр хүний session нээх/эзнийг солих, платформын мөр (prompt, knowledge, catalogue client) засах/устгах, workspace-ийн `suspended_at`/`type`/эзнийг солих, бусдын consent/код/push токен унших боломжтой | Restrictive RLS policy ба баганын эрх (`db/migrations/hardening_test.go`) |

Мэдсээр үлдээсэн: хариулт дагах Redis уншилт тусдаа client-гүй (хүнд 8-аар хязгаарласан);
чатын хавсралт storage quota-д тоологдохгүй; workspace-ийн session `registry.notify`-аар
дурын хэрэглэгчид мэдэгдэл бичиж чадна (одоо зөвхөн шалгагдсан id-тай замаар); хуваалцсан
snapshot-д tool-ын олсон мэдээлэл орно (UI-д анхааруулсан); embed host-ыг frame хийх боломжгүй
(`X-Frame-Options: DENY`) — ажиллуулах үед `frame-ancestors` allowlist хэрэгтэй.

## Бүх блокийн шалгалт (2026-12-25)

Платформ болон блокуудыг зургаан чиглэлээр дахин бүтнээр нь уншиж, алдаа бүрийг засахаас өмнө
тестээр баталсан. Ажиллуулж байгаа хүнд мэдрэгдэх өөрчлөлт [өөрчлөлтийн түүхэнд](../CHANGELOG.md)
бий. Түүнээс хойш мөрдөгдөх зүйл:

| Хаана | Хамгаалалт | Тест |
| --- | --- | --- |
| Нэвтрэх арга | Холбох, салгахад сүүлийн 10 минутын нэвтрэлт, factor-той данс бол түүгээрээ (`identity/ways_in.go`) | `ways_in_db_test.go` |
| SSO данс | Зөвхөн provider баталгаажуулсан хаяг дансных болно; платформын зохиосон хаягаар хэнийг ч данстай холбохгүй | `sso_provision_db_test.go` |
| Багц (package) | Эрт ирсэн, давхардсан header болон trailer платформын header-ийг хүчингүй болгохгүй | `packages_proxy_test.go` |
| Эрх (permission) | Нэг эрх нэг аппынх; гаднын апп платформын эрхийг зарлаж чадахгүй | `contract_test.go`, `upgrade_choices_db_test.go` |
| Load shedder | Нэг хаягаас body нь ирж дуусаагүй хүсэлт 100 хүртэл (`security/unfinished.go`) | `timeouts_test.go` |
| Connector | Өгөгдөл өөр connector руу гарахаас өмнө асуудаг дүрэм харилцааг бүхэлд нь хамарна | `crossing_test.go` |
| Identity, E-Signature | Хүсэлтийг утас дуугарахаас өмнө, нэг хүнд нэг нэгээр нь тоолно | `TestAsksAtTheSameTimeAreCounted` |
| Registries | Далдлалт бүлэг доторх бүхнийг, хувийн мэдээллийн тэмдэг бүх хувилбарыг хамарна | `TestAMaskedGroupIsNotSearched`, `TestWhatBecamePersonalIsSoInEveryVersion` |
| Registration | Гэрчилгээ хураамжаа хүлээнэ; иргэн зөвхөн өөрөөс нь шаардсан баримтыг өгнө | `TestACertificateIsHandedOverWhenItIsPaidFor`, `TestWhatTheOfficeAddsIsNotTheApplicantsToGive` |
| Workflow, Messaging | Унасан, panic болсон ажлыг хойшлуулж, бусдыг хүлээлгэхгүй | `TestWhatPanicsDoesNotKeepTheOthersWaiting` |
| Consent | Мартахад хуучин зөвшөөрөл дахин хүчинтэй болохгүй; гарын үсэгтэй зөвшөөрөл нэг л удаа тооцогдоно | `TestForgettingBringsNoOlderConsentIntoForce` |

Мэдсээр үлдээсэн: Workflow-ийн скриптийн нэг дотоод алхам (асар том жагсаалт, маш гүн бүтэц) их
санах ой хэрэглэж чадсаар байгаа тул контейнерт нь хязгаар тавина; бүртгэл хоорондын нийтлэгдсэн
холбоос цаад эрхийг нь хассаны дараа ч ажилласаар байна.

## Хийгдээгүй

- **Хүний гүйцэтгэсэн pentest хийгдээгүй.** Дээрх бүх зүйл код болон автомат тест юм.
  Production-д гарахаас өмнө гадны баг OAuth flow, tab bridge, RLS, e-ID-г шалгах шаардлагатай.
- **Хэрэглэгчийн usability тест хийгдээгүй.** 375px дэлгэцэн дээр хэвтээ гүйлгэлт байхгүйг
  автоматаар шалгасан. Бодит хүмүүс ашиглаж үзээгүй.
- Ачааллын тест нэг машин дээр, нэг session-оор хийгдсэн. LLM provider-ийн дуудлага, олон
  хэрэглэгчийн бодит холимог ачаалал хэмжигдээгүй.
- App tool-ын бүтэн замыг локал HTTPS дээр шалгасан (2026-12-19). Notes-ийг өөрийн CA-тай
  `https://localhost:8443` дээр, Gemini API-ийн оронд хуурамч сервер ажиллуулав. Шалгасан дараалал:
  админ App Store-д санал болгох → хэрэглэгч суулгах → tab-аас зөвшөөрөл өгөх → launch token-оор
  tab API (хуурамч token 401) → туслах `list_notes`-ийг дуудаж бодит тэмдэглэлийг уншсан →
  `add_note` зөвшөөрөл хүссэн → зөвшөөрсний дараа бичигдсэн → ижил зөвшөөрлийг давтахад
  татгалзсан → хандалтыг цуцлахад туслах tool-уудыг харахаа больсон. Бодит LLM болон бодит
  домэйн дээр шалгаагүй.
