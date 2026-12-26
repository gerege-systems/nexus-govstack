# App-ууд

**Монгол** · [English](APPS.en.md)

Платформд **app** гэсэн ганц л ойлголт бий. App гэдэг нь бүртгэгдсэн identity (`client_id`),
manifest болон хүссэн scope-ууд юм. App-ыг хаана ч host хийж болно. Платформ зөвхөн
бүртгэл, эрх, зөвшөөрлийг хадгалдаг; app-ын кодыг ажиллуулдаггүй. Энэ нь Microsoft Entra-ийн
app registration болон Facebook app-ын зарчимтай ижил.

App хаана харагдахыг гадаргуу (surface) гэж нэрлэнэ. Энэ нь app-ын төрөл биш, тухайн app
юу хийж чадахыг заана:

| Гадаргуу | Юу вэ | Хаана |
| --- | --- | --- |
| tab | Shell дотор, app-ын өөрийн origin дээр sandbox frame-д нээгдэнэ (manifest: `external.embed: "iframe"`) | `/apps/{slug}`, `POST /api/v1/tabs/{slug}` |
| link | App-ын өөрийн сайт шинэ tab-д нээгдэж, «Gerege-ээр нэвтрэх»-ээр орно (`embed: "new_tab"`, анхдагч) | `external.launch_url` |
| sign-in | Зөвхөн OAuth2/OIDC client: «Gerege-ээр нэвтрэх», хэрэглэгчийн зөвшөөрлөөр мэдээлэл унших | `/developer`, `/oauth2/*` |
| tools | Туслах (chat) app-ын MCP tool-уудыг хэрэглэгчийн нэрийн өмнөөс дуудна (`external.mcp_url`) | `internal/domain/apps/tools.go` |

## Хэрэглэгчид

- GovStack-ийн блок (manifest-д `"block": true`) `/blocks` хуудсанд, бусад app `/apps`-д байна. Өөр ялгаа байхгүй. `/apps` хуудсанд гурван хэсэг бий: таны app-ууд, нэмэх боломжтой app-ууд, хандалт өгсөн app-ууд.
- Хувийн app-ыг (`/me/apps`) хэрэглэгч өөрөө нэмнэ. Багийн workspace-ийн app-ыг (`/workspace/apps`) админ нэмнэ.
- Зөвшөөрөл нь workspace тус бүрт тусдаа. Хэрэглэгч хандалтаа хүссэн үедээ цуцалж болно:
  `GET /api/v1/oauth2/grants`, `DELETE /api/v1/oauth2/grants/{client}`. Цуцлахад consent болон
  тухайн app-ын тухайн хэрэглэгчийн нэр дээрх бүх token нэг statement-ээр хүчингүй болно.
  Өөр хэрэглэгч эсвэл өөр workspace-ийн зөвшөөрөлд хүрэхгүй.
- Багийн админ app-д бүх гишүүний өмнөөс нэг удаа зөвшөөрөл өгч болно (Microsoft Entra-ийн
  «admin consent»): `GET/PUT/DELETE /api/v1/workspace/consents/{client}`. Гишүүнд зөвшөөрлийн
  дэлгэц гарахгүй. Админ өгсөн scope нь app-ын бүртгэлд байгаа scope-оос хэтрэхгүй. Энэ
  зөвшөөрөл зөвхөн тухайн workspace-д хүчинтэй, хувийн workspace-д хүрэхгүй. Цуцлахад
  тухайн workspace дахь тухайн app-ын бүх token хүчингүй болно.

## Хөгжүүлэгчид

1. Хөгжүүлэгчид зориулсан платформын `/developer` хуудсанд app бүртгэнэ (`/api/v1/oauth-clients`).
   Энэ хуудас, API нь зөвхөн `PLATFORM_PLACES`-д `developer` байгаа платформд бий; app-ын хүмүүс
   тэр платформоор нэвтэрнэ. Хэрэглэгч бүр хувийн
   workspace-даа бүртгэж чадна. Багийн workspace-д `sso_clients.manage` эрх хэрэгтэй.
2. Redirect хаяг HTTPS байх ёстой бөгөөд домэйн нь `oauth.redirect_hosts` тохиргоонд
   (`/admin` → Тохиргоо, анхдагч нь `OAUTH_REDIRECT_HOSTS` env, түүний анхдагч `open.gerege.mn`)
   байх ёстой. Хөгжүүлэлтийн үед `localhost` зөвшөөрөгдөнө.
3. Нэвтрэлт: authorization code + PKCE (S256). Нэвтрээгүй хэрэглэгч `/login?next=` руу,
   зөвшөөрөл өгөөгүй бол `/oauth/consent` руу шилжинэ. Consent дэлгэц хүсэлтийг өөрөө
   шалгадаггүй: server тайлбарлах, хариулах үед аль алинд нь дахин шалгана.
4. Сервертэй app (confidential) нууц түлхүүр авна. Түлхүүр зөвхөн үүсгэх болон солих үед нэг удаа харагдана.
5. Хаягууд: `GET /api/v1/oauth-clients/endpoints` (discovery, JWKS, token, userinfo).

### Анхны нэвтрэлт, алхам алхмаар

1. App-аа тэр платформын `/developer` дээр бүртгэж, `client_id` болон redirect хаягаа авна.
2. Санамсаргүй `code_verifier` үүсгэж, түүний SHA-256-г base64url хэлбэрээр
   `code_challenge` болгоно. Хэрэглэгчийг хөтчөөр нь илгээнэ:

   ```
   https://<платформ>/oauth2/auth?response_type=code&client_id=<client_id>
     &redirect_uri=https%3A%2F%2Fapp.example.mn%2Fcallback
     &scope=openid%20profile&state=<санамсаргүй>
     &code_challenge=<challenge>&code_challenge_method=S256
   ```

3. Хэрэглэгч нэвтэрч, зөвшөөрсний дараа redirect хаяг руу `code`, `state`-тэй буцаж ирнэ.
   `state` өөрийн илгээснээс өөр бол зогсооно.
4. `code`-ыг token болгож солино. Сервертэй app өөрийн нууц түлхүүрээ хамт илгээнэ:

   ```sh
   curl https://<nexus>/oauth2/token \
     -d grant_type=authorization_code -d client_id=<client_id> \
     -d redirect_uri=https://app.example.mn/callback \
     -d code=<code> -d code_verifier=<verifier>
   ```

5. `id_token`-ы гарын үсгийг `/.well-known/jwks.json`-оор, `iss`, `aud`, `exp`-ийг утгаар нь
   шалгана. Бусад мэдээллийг `GET /oauth2/userinfo`-оос access token-оор авна.

Бүх хаяг, дэмждэг зүйлсийг `/.well-known/openid-configuration` хэлдэг тул хаягийг кодод
бичихийн оронд тэндээс уншаарай. Стандарт OIDC сангууд үүнийг өөрсдөө хийдэг.

## Tab: SDK ба протокол

App-ын хуудас `https://<nexus>/app-sdk.js`-ийг ачаална:

```html
<script src="https://<nexus>/app-sdk.js"></script>
<script>
  const app = window.NexusApp;
  app.launchToken;            // id_token: <issuer>/.well-known/jwks.json-оор шалгана
  await app.ready();          // shell ачааллын тэмдгээ нуухад
  await app.setTitle('Хуанли');
  await app.openLink('https://example.mn');
  const token = await app.refreshToken();
  app.on('theme-changed', ({ scheme, look }) => {});
</script>
```

Хүсэлт бүр `{ nexus: "app", v: 1, id, method, params }` хэлбэртэй postMessage болно.
v1-ийн аргууд: `ready`, `close`, `setTitle`, `openLink`, `getLaunchToken`, `theme`.
Платформын загвар (`bold`, `soft`) `<html data-nexus-look>` дээр ирнэ. Блокийн `/look/look.css` түүнийг дагадаг; өөрийн CSS-д хэрэглэх нь заавал биш.
Shell зөвхөн өөрийн нээсэн frame-ээс, түүний origin-оос ирсэн хүсэлтэд хариулна
(`web/src/apps/protocol.ts`).

Аюулгүй байдал:
- Launch token URL-ийн fragment-д (`#nexus_launch=…&nexus_host=…`) дамжина. Fragment
  server рүү хэзээ ч илгээгддэггүй. SDK үүнийг хаягийн мөрөөс шууд арилгана.
- Frame: `sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"`,
  `allow=""`, `referrerPolicy="no-referrer"`. Top navigation болон төхөөрөмжийн эрх олгохгүй.
- Deployment-ийн өөрийн сайт дээрх app-ыг frame-д нээхгүй (`apps.isolation: enforce`):
  sandbox-оо өөрөө тайлах боломжтой болохоор. Server (`catalog.ValidateEmbedOrigin`) болон
  shell (`ownSite`) хоёулаа шалгана.

## Tools: туслах app-ыг дуудах

Manifest-д `external.mcp_url` зааж өгвөл туслах app-ын tool-уудыг ашиглаж чадна:

```json
"external": {
  "launch_url": "https://notes.example.mn/",
  "sso_client_id": "app_notes",
  "scopes": ["openid", "profile"],
  "mcp_url": "https://notes.example.mn/mcp"
}
```

- `mcp_url` нь HTTPS байх ёстой бөгөөд `launch_url`-тай нэг host дээр байна. Мөн `sso_client_id`
  заавал байх ёстой (`catalog.ValidateManifest`).
- Туслах зөвхөн хэрэглэгчид (эсвэл түүний workspace-д) суулгасан, хэрэглэгч эсвэл багийн админ
  manifest-ийн бүх scope-д зөвшөөрөл өгсөн app-ын tool-ыг харна. Туслах өөрөө зөвшөөрөл
  хүсдэггүй, зөвшөөрөлгүй app-ыг зүгээр алгасна.
- Дуудлага бүрд платформ тухайн app-д, тухайн хэрэглэгчийн нэрээр, тухайн workspace-д
  богино хугацаатай access token олгоно (`SSOProvider.ToolToken`). Refresh token олгохгүй.
  Зөвшөөрлийг асуулт бүрд дахин шалгадаг тул цуцлагдсан даруйд tool-ууд алга болно.
- App token-ыг `/oauth2/introspect`-оор өөрийн public client болж шалгана
  (`appsdk.Verifier.Introspect`). Өөр app-д олгосон token идэвхгүй гэж хариулагдана.
- `readOnlyHint` тэмдэглээгүй tool (өөрчлөлт хийдэг) дуудагдахаас өмнө туслах хэрэглэгчээс асууна.
- Хүсэлт `netguard`-аар явна: хувийн болон loopback хаяг руу хандахыг хориглоно. Хугацааны хязгаар
  20 секунд. Tool-ын жагсаалт 5 минут cache-д хадгалагдана.

## Жишээ app: Notes

`apps/notes` бол гуравдагч этгээдийн app-д олгодог гэрээн дээр бичигдсэн анхны өөрийн app юм.
Tab (launch token, JWKS), tools (`list_notes`, `add_note`, introspection), өөрийн DB-тэй.
Тэмдэглэл бүр (workspace, хэрэглэгч)-ийнх. [apps/notes/README.md](../apps/notes/README.md)

## Catalog ба App Store

`catalog/apps.json` зориуд хоосон байна. App бүр distribution-ийн catalog-оос ирнэ
(`catalog/README.md`). Catalog-д байгаа app-ыг хэрэглэгч шууд суулгаж чадахгүй: deployment-ийн
админ `/admin` → App Store-д санал болгосны дараа л суулгана (`GET/PUT/DELETE /api/v1/admin/apps/{id}`,
`registry.local_apps`, өөрчлөлт бүр audit-д бичигдэж, сүүлийн нэвтрэлт шаардана). Binary-тай хамт
ирдэг app үргэлж санал болгогдоно. Хассан app-ыг суулгасан хүмүүст үлдэнэ, шинээр суулгах боломжгүй.

## Tool-уудын хамгаалалт

- App-ын `sso_client_id` нь `oauth2_clients.app_id`-аар тухайн app-д харьяалагдах ёстой. Харьяалагдахгүй бол tab болон туслахын tool token олгогдохгүй.
- Нэг connector-ын үр дүнг model уншсаны дараа өөр connector-ыг дуудах бүрт (read-only байсан ч) хүнээс зөвшөөрөл асууна. Ингэснээр нэг app-ын өгөгдөл өөр app руу асуулгүйгээр дамжихгүй.
