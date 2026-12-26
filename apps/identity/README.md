# Identity

**Монгол** · [English](README.en.md)

GovStack-ийн Identity building block, үндэсний цахим үнэмлэх (eidmongolia.mn) дээр ажиллана.
Иргэн утсан дээрх e-ID аппаараа үйлчилгээнд нэвтэрч, аль мэдээллээ өгөхөө өөрөө шийднэ.
Систем иргэний тухай нэг зүйл, жишээ нь нас, үнэн эсэхийг асууж, тийм эсвэл үгүй гэсэн хариу
авна. PIN-ийг зөвхөн утсан дээр оруулдаг тул энэ блокт хэзээ ч ирэхгүй. Түлхүүр, webhook,
нийтлэг тохиргоо нь бүх блокт ижил: [Building block-ууд](../../docs/BLOCKS.md).

## Ажиллуулах

eidmongolia.mn-д бүртгүүлээгүй байхад зохиомол хоёр хүнээр туршиж болно:

```sh
createdb identity
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/identity?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export IDENTITY_ISSUER=http://localhost:8090 ENVIRONMENT=development IDENTITY_PROVIDER=test
go run . key add -name "Эмнэлэг" -can identity.clients,identity.verify
go run .
```

Хоёр хүн нь `05a5eecd-8b70-480d-9662-b2e63e4bafdb`, `100000000001` бөгөөд хоёр секундийн дараа
зөвшөөрнө. `ENVIRONMENT` нь `test`, `development`-ээс өөр бол блок тэдэнтэй асахгүй.

| Тохиргоо | Юу вэ |
| --- | --- |
| `IDENTITY_ISSUER` | Блокийн өөрийн https хаяг, замгүй. Заавал |
| `EID_RP_UUID`, `EID_RP_NAME`, `EID_RP_SECRET` | eidmongolia.mn дэх бүртгэл. Туршилтынхаас бусад үед заавал |
| `EID_CLIENT_CERT_FILE`, `EID_CLIENT_KEY_FILE` | eidmongolia.mn-тэй mutual TLS хийх гэрчилгээ. Үүнтэй үед TLS үргэлж 1.3 байна |
| `EID_BASE_URL` | eidmongolia.mn-ий өөр хаяг, туршилтын орчинд нь |
| `EID_REVOCATION` | `hard-fail` (анхдагч) бол `ocsp.eidmongolia.mn` хариулахгүй байхад хэнийг ч баталгаажуулахгүй. `soft-fail` бол баталгаажуулна |
| `IDENTITY_WALLET_LINK` | Өөр хэтэвч аппын QR код юугаар эхлэх. Байхгүй бол хуудас өөр хэтэвч санал болгохгүй |

| Эрх | Юунд |
| --- | --- |
| `identity.clients` | Иргэн нэвтрэх үйлчилгээг бүртгэх: `/client-mgmt/…` |
| `identity.verify` | Иргэнээс хэн болохоо батлахыг хүсэх: `/verifications` |
| `identity.link` | Тухайн үед байгаа иргэний виртуал дугаар, өөр нэр, гадаад бүртгэл, түүх |
| `identity.introspect` | Платформын бусад блокт: access token хэнийх болохыг `/oauth/introspect`-ээс мэдэх |
| `identity.manage` | Иргэний бүртгэлийг хаах: `/administration/status` |
| `identity.audit` | Хэргийн дагуу түүхийг унших: `/administration/history` |
| `webhooks` | Үйл явдал: `/webhooks` |

`/authorize`, `/linked-authorization/…` хэнд ч нээлттэй тул блокийн өмнө хаягаар хүсэлт
хязгаарладаг proxy тавина.

## Үйлчилгээнд нэвтрэх

Блок нь OpenID Connect provider бөгөөд `/.well-known/openid-configuration`-д номын сангуудад
хэрэгтэй бүхэн бий. Үйлчилгээ нийтийн түлхүүрээрээ бүртгүүлж, өөрийгөө гарын үсэгтэй JWT-гээр
(`private_key_jwt`) батална. Тиймээс хуваалцсан нууц үг байхгүй. GitLab, Nextcloud шиг түлхүүр
мэддэггүй бэлэн программыг `publicKey`-ийн оронд санамсаргүй `clientSecret` (43-аас дээш тэмдэгт),
`"clientAuthMethods": ["client_secret_basic", "client_secret_post"]`-оор бүртгэнэ. Тэдэнд PKCE заавал,
`/oidc/userinfo` энгийн JSON байна. Блок нууцын зөвхөн hash-ийг хадгална:

```sh
curl https://identity.example.mn/client-mgmt/oidc-client -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{"requestTime": "2026-12-22T09:00:00Z", "request": {
    "clientId": "clinic", "clientName": "Хотын эмнэлэг", "relyingPartyId": "clinic",
    "logoUri": "https://clinic.example.mn/logo.png", "redirectUris": ["https://clinic.example.mn/callback"],
    "publicKey": {"kty": "RSA", "e": "AQAB", "n": "…"}, "userClaims": ["name", "birthdate"],
    "authContextRefs": ["idbb:acr:linked-wallet-static-code"],
    "grantTypes": ["authorization_code"], "clientAuthMethods": ["private_key_jwt"]}}'
```

- GovStack-ийн хаягууд 200 гэж хариулаад, юу буруу байсныг `errors`-т хэлнэ.
- Хуудасны товч, цонх нь e-ID Mongolia-гийн өөрийнх нь, платформынхтой ижил (`page/eid-login.js`). Иргэн QR код уншуулна,
  регистрийн дугаараа бичнэ, эсвэл утсан дээрээ нээсэн бол апп руу шууд шилжиж, `/auth/eid/callback`-ээр буцаж ирнэ. Энэ
  блокийн хаяг eidmongolia.mn дээрх бүртгэлд буцах хаягаар байх ёстой, үгүй бол утас дээр ч QR код гарна. Дараа нь үйлчилгээ юу
  хүсэж байгааг харна. Заавал гэсэн нь нэвтрэлттэй хамт өгөгдөнө, бусдыг нь өгөхгүй байж болно.
- `sub` нь тухайн байгууллагын таньдаг иргэний дугаар. `relyingPartyId` нь ижил үйлчилгээнүүдэд
  ижил, бусдад өөр байна. Тиймээс хоёр байгууллага мэдээллээ үүгээр нийлүүлж чадахгүй.
- `/oidc/userinfo` нь блокийн гарын үсэгтэй, үйлчилгээний түлхүүрээр шифрлэсэн JWT.
- eidmongolia.mn `name`, `given_name`, `family_name`, `birthdate`, `gender`-ийг өгнө. Регистрийн
  дугаар өгөхгүй: GovStack-ийн жагсаалтад тийм мэдээлэл байхгүй.
- `esignature` scope-оор иргэн [E-Signature блокт](../esignature/README.md) үндэсний дугаараа token-оор
  нь мэдэхийг зөвшөөрнө. `registries` scope-оор [Registries блокт](../registries/README.md) мөн адил
  зөвшөөрч, өөрийнхөө бичлэгийг ашиглана. Хуудас үүнийг хэлдэг, хэн мэдсэн нь түүхэд үлдэнэ.
- Блокийн хаягийг дангаар нь нээсэн хүнд хэрхэн нэвтэрдгийг хэлсэн хуудас гарна. Платформ дотор
  нээхэд тэр хаяг нь блокийн удирдлага.
- Нэг удаа нэвтэрсэн хөтөчид дараагийн үйлчилгээ утас руу дахин хандахгүй: блок нэвтрэлтийг найман цаг,
  эсвэл хөтчийг хаах хүртэл санана. Үйлчилгээнд ямар мэдээлэл өгөхийг эхний удаа л асууна. `esignature`,
  `registries` scope-ыг харин удаа бүр асууна. `prompt=login`, `max_age` нь утсаар дахин асуулгана,
  `prompt=none` нь асуухгүйгээр болох эсэхийг хэлнэ.
- `/oidc/logout` тэр санасныг арилгана (`id_token_hint`, `post_logout_redirect_uri`). Буцах хаяг нь
  үйлчилгээний `redirectUris`-ийн аль нэгтэй нэг сайт дээр байна. `id_token_hint`-гүй бол
  эхлээд асууна.
- `backchannelLogoutUri`-тай бүртгэсэн үйлчилгээнд хүн хаанаас ч гарсан блок өөрөө мэдэгдэнэ (OpenID Connect
  Back-Channel Logout 1.0): ID token-ых нь `sid`-тэй `logout_token` очих ба хариу өгөхгүй бол хоёр цагийн турш дахин
  хэлнэ. Хаяг нь `redirectUris`-ийн аль нэгтэй нэг сайт дээр байна. Ийм хаяггүй үйлчилгээнээс тусад нь гарна.
  Энд нэвтэрсэн найман цаг нь дуусахад үйлчилгээнүүдээс гаргахгүй.
- Нэвтрэлт хэр баталгаатай байхыг үйлчилгээ `acr_values`-аар заана: `low`, `substantial`, `high`, eIDAS-ын гурван түвшин.
  Тэгвэл ID token-ы `acr` нь баталсан түвшин, `amr` нь юугаар баталсныг хэлнэ. Эдний аль нь ч байхгүй бол `high`
  бөгөөд `acr` нь GovStack-ийн ангилал байна. `acr_values` хүний хөтчөөр дамждаг тул `high`-аас сулыг зөвхөн
  `authContextRefs`-дээ тэр түвшинтэй үйлчилгээ авна. Өөр өөр түвшин асуудаг бол `acr`-ыг заавал шалгана. e-ID Mongolia нь `high`.
- `individual_id` буюу иргэний бүртгэлийн дугаарыг `identity.introspect` эрхтэй түлхүүрээр бүртгэсэн
  үйлчилгээ л, иргэний зөвшөөрлөөр авна. Энэ нь платформ өөрөө эндээс нэвтэрч, хүний байгаа дансыг олоход хэрэгтэй.
- `gerege_id` буюу e-ID Mongolia-гийн өгдөг Gerege бүртгэлийн дугаарыг мөн ийм эрхээр авна. Хүн бүрт байдаггүй.

Хэтэвч апп ч GovStack-ийн `/linked-authorization/…`-оор оролцож болно. eidmongolia.mn-тэй үед
цорын ганц баталгаа нь `WLA`: иргэнээс e-ID апп нь асууна. Хэтэвчийн илгээсэн PIN-ийг авахгүй.

## Үнэн эсэхийг асуух

```sh
curl https://identity.example.mn/verifications -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{"individualId": "…", "purpose": "Тамхи худалдах",
    "checks": [{"attribute": "age", "atLeast": 21}]}'
```

Иргэний утсан дээр хэн, юунд асууж байгаа нь гарна. Дараа нь `GET /verifications/{id}` нь
`approved` ба `"answers": [true]` гэж хариулна, төрсөн огноог хэзээ ч өгөхгүй. `null` нь тухайн
мэдээлэл provider-т байхгүй гэсэн үг. `verificationCode`-ыг дэлгэцэд гаргавал иргэн утсан дээрхтэйгээ
тулгана. `individualId` өгөөгүй бол хариуд QR код болгож харуулах `qrLink` ирнэ. Дугаар бүртгэлтэй
эсэхийг хэнд ч хэлэхгүй: бүртгэлгүй дугаарын хүсэлт хугацаа нь дуустал хүлээгээд л дуусна. Арван минутад таван удаа асуугаад
зөвшөөрөл аваагүй дугаар эсвэл өөр нэр бүртгэлтэй эсэхээс үл хамааран 429 хариу авна. Тэр иргэнээс
бусад нэрээр нь ч асуухгүй, тэдгээр хүсэлт мөн адил хүлээгээд л дуусна.

Зөвшөөрснөөс хойш арван минутын турш `identity.link` эрхтэй түлхүүр тухайн иргэний өмнөөс
`/verifications/{id}/` дотор ажиллаж болно:

- `virtual-ids`: үндэсний дугаарын оронд өгөх дугаар, хүчингүй болгож болно.
- `aliases`: утас, имэйл, бичиг баримтаар олдох нэр. Нэг нэр нэг л хүнийх.
- `external-identities`: өөр газар байгаа бүртгэл, баталгааны түвшинтэйгээ. `weaker` нь үндэсний
  үнэмлэхээс сул гэсэн тэмдэг. Үүгээр энд нэвтэрч болохгүй.
- `history`: үнэмлэх нь юунд ашиглагдсан.

## Бүртгэл өөрчлөгдөхөд

`identity.created`, `identity.updated`, `identity.disabled`, `identity.enabled` үйл явдал зөвхөн
тухайн иргэнийг таньдаг системүүдэд очно. Үйл явдалд зөвхөн дугаар нь байна. Хэний тухай, аль
мэдээлэл өөрчлөгдсөнийг (утгыг нь биш) `/identity-events/{id}` хэлнэ. eidmongolia.mn
өөрчлөлтөө зарладаггүй тул блок өөрчлөлтийг иргэн дараагийн удаа зөвшөөрөхөд мэднэ.

Бүртгэлийг хаахдаа үндэслэл болсон шийдвэрийг `evidence`-д бичнэ. Түүнээс хойш хэнийг ч үүгээр
баталгаажуулахгүй, байгаа token-ууд дуусна.

## Юу хадгалдаг

Үндэсний дугаар, виртуал дугаар, өөр нэр, мэдээллүүд өгөгдлийн санд шифрлэгдсэн. Иргэний мэдээлэл
тухайн token болон хөтчийн нэвтрэлт дуустал, хамгийн ихдээ найман цаг үлдэнэ. Аль үйлчилгээнд юу зөвшөөрснийг нь хадгална. Түүхийг нэмэхээс өөрөөр өөрчилж болохгүй
бөгөөд хэргийн дагуу уншсан нь өөрөө түүхэд бичигдэнэ.

Бүх API `/openapi.json`-д бий. GovStack-ийн тест, мөн тодорхойлолтоос юу дутуу байгааг эндээс
үзнэ үү: [шаардлага тус бүрээр](../../docs/GOVSTACK.md#identity).
