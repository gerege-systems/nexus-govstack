# Building block-ууд

**Монгол** · [English](BLOCKS.en.md)

Энд GovStack-ийн building block бүр бие даасан үйлчилгээ байна: өөрийн хаяг, контейнер,
өгөгдлийн сантай, бусад систем түүнийг HTTP-ээр дуудна. Платформын процессын хэсэг биш тул
платформгүйгээр ашиглаж болно, мөн ижил API-тай өөр бүтээгдэхүүнээр сольж болно.

Блок бүрд хэрэгтэй зүйл `backend/pkg/blocksdk` гэсэн нэг санд бий. Блокт өөрт нь зөвхөн
хүснэгтүүд болон route-уудын хийх ажил үлдэнэ.

| Юу | Хэрхэн |
| --- | --- |
| Хэн дуудаж байна | Систем бүр өөрийн түлхүүртэй. Түлхүүрийг нэг удаа харуулж, hash-ийг нь хадгална. Түлхүүр эрх болон минутад хийх хүсэлтийн хязгаартай |
| Админ | Платформоор нэвтэрч, блокийг tab болгон нээнэ. Зөвхөн блокийг ажиллуулдаг workspace-ийн админ орно |
| Төрх | Хуудас бүр `/look/look.css`-ийг эхэнд нь холбоно: платформын өнгө, үсэг, товч, хүснэгт, төлөвийн шошго, бараан горим. Блокийн өөрийн CSS-д зөвхөн түүнд өөр байдаг зүйл үлдэнэ |
| Хэмжээ | Нэг хүсэлт 1 MB хүртэл. Блок зарим route-дээ `MaxBody`-оор илүүг зөвшөөрч болно |
| Аудит | Хэн юу хийснийг өөрчлөлттэй нь нэг transaction-д бичнэ. Өгөгдлийн сан түүнийг засах, устгахыг хориглоно |
| Үйл явдал | Блок хоорондын webhook: гарын үсэгтэй, дахин илгээгддэг, нэг л удаа боловсруулагддаг |
| OpenAPI | `/openapi.json`. Баримт route-уудаасаа зөрвөл тест унана |
| Ашиглалт | Эхлэхдээ migration хийнэ; `/healthz`, `/ready`, `/metrics`, JSON лог; гадагш TLS 1.3, гэрчилгээ өгвөл дотогш мөн TLS 1.3 |

## Блок үүсгэх

```sh
apps/new-block.sh messaging
cd apps/messaging
TEST_DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/nexus_platform_test?sslmode=disable' go test ./...
```

Энэ нь нэг жишээ нөөцтэй `apps/sample` блокийг хуулна. Дараа нь хүснэгтүүд (`migrations/`),
route-ууд (`main.go`), `openapi.json`-ийг өөрчилж, `manifest.json`-д блокийн жинхэнэ хаягийг
бичнэ.

Дотор нь хүн ажилладаг, эсвэл өөр систем дууддаг блок `backend/pkg/blocksdk/blockapi`-аас хоёр
зүйл нэмж авна: SCIM 2.0-оор ирдэг хүн, бүлэг, мөн түлхүүрийг нь шифрлэсэн холболт. Хүснэгт нь
хамт ирнэ. Workflow, Registration хоёр үүн дээр хийгдсэн. `TEST_POOL_MAX_CONNS=1` блокийн тестийг
өгөгдлийн сангийн нэг холболтоор ажиллуулна. Нэг холболтоо барьсан хэрнээ дахиад нэгийг хүлээдэг
хүсэлт ингэж илэрнэ.

## Ажиллуулах

```sh
createdb messaging
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/messaging?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
go run . key add -name "Татварын систем" -can records.read,records.write   # түлхүүрийг нэг удаа харуулна
go run .                                                                   # http://localhost:8080
```

Контейнерээр, репогийн үндсэн хавтаснаас:

```sh
docker build -f apps/Dockerfile --build-arg BLOCK=messaging -t nexus-messaging .
```

| Хувьсагч | Юу |
| --- | --- |
| `DATABASE_URL` | Блокийн өөрийн өгөгдлийн сан, эсвэл `search_path`-аар заасан өөрийн schema |
| `BLOCK_SECRET` | Хамгийн багадаа 32 тэмдэгт. Webhook-ийн нууцууд үүнээс гардаг тул солибол хүлээн авагч бүр шинэ нууц авах ба блокийн шифрлэсэн мэдээллийг дахин уншиж чадахгүй |
| `BLOCK_RATE_PER_MINUTE` | Нэг түлхүүр минутад хийх хүсэлт, анхдагч нь 600 |
| `BLOCK_ISSUER_KEY`, `BLOCK_ISSUED_PERMISSIONS` | Зөвхөн sandbox-д: доор |
| `PORT` | Анхдагч нь 8080 |
| `TLS_CERT_FILE`, `TLS_KEY_FILE` | Блок өөрөө TLS 1.3-аар үйлчилнэ. Байхгүй бол өмнө нь TLS proxy тавина |
| `NEXUS_ISSUER` | Платформын хаяг. Байхгүй бол админы tab байхгүй, түлхүүрийг дээрх командаар удирдана |
| `BLOCK_CLIENT_ID` | Платформ дахь блокийн `client_id`, manifest-ийн `sso_client_id` |
| `BLOCK_WORKSPACE_ID` | Админууд нь блокийг удирдах workspace |
| `METRICS_TOKEN` | `/metrics`-ийн шаардах bearer token |
| `INTEGRATION_ALLOW_PRIVATE_TARGETS` | `1` бол webhook дотоод сүлжээ рүү, мөн энгийн HTTP-ээр явж болно. Блокууд нэг сүлжээн дотор бие биеэ дуудах үед хэрэгтэй |

`key list` түлхүүрүүдийг харуулна. `key revoke ID` түлхүүрийг webhook-уудтай нь хамт хүчингүй
болгоно.

## Sandbox

Жинхэнэ өгөгдөлгүй, тусдаа database-тай хуулбар блок. Хөгжүүлэгч платформын «Хөгжүүлэгч» хуудаснаас түлхүүрээ өөрөө авна: блок бүрд 3 хүртэл, 90 хоног хүчинтэй.

- Блокт: `BLOCK_ISSUER_KEY` (32-оос дээш тэмдэгт), `BLOCK_ISSUED_PERMISSIONS` (олгох эрхүүд, таслалаар).
- Платформд: `SANDBOX_URL`, `SANDBOX_BLOCKS` (`messaging=http://host:8080,…`), `SANDBOX_ISSUER_KEY` (дээрхтэй ижил).

Жинхэнэ өгөгдөлтэй блокт эдгээрийг тавихгүй. Reverse proxy `/issued-keys`-ийг гадагш нээхгүй.

## Webhook

`webhooks` эрхтэй түлхүүрээр бүртгүүлнэ:

```sh
curl https://messaging.example.mn/webhooks -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://tax.example.mn/hooks/messaging", "events": ["record.created"]}'
```

Хариунд зөвхөн энд харагдах `secret` ирнэ. Систем зөвхөн өөрт нь хамаатай,
эсвэл эрх нь хүрэх үйл явдлыг авна.

- Хэлбэр нь [Standard Webhooks](https://www.standardwebhooks.com): `webhook-id`,
  `webhook-timestamp`, `webhook-signature` (HMAC-SHA256). Бусад хэл дээрх бэлэн сангууд нь
  шууд шалгана.
- Үйл явдлыг өөрчлөлттэй нь нэг transaction-д бичдэг тул нэг нь нөгөөгүйгээр үлдэхгүй.
- 2xx хариу бүр амжилт. Үгүй бол 10 секунд, 1, 5, 30 минут, дараа нь 2, 6, 12, 24 цагийн
  зайтай дахин илгээнэ. Redirect-ийг дагахгүй.
- `GET /webhooks/{id}/deliveries` сүүлийн 100 үйл явдал юу болсныг харуулна.
  `POST /webhooks/{id}/retry` амжилтгүй болсныг дахин илгээнэ.
- Нэг үйл явдал хоёр удаа ирж болно, `webhook-id` нь үргэлж ижил. `Block.Receive`-ээр хүлээн
  авдаг блок гарын үсэг, хугацааг шалгаж, үйл явдал бүрийг нэг удаа боловсруулна.

## GovStack-ийн API тестүүд

GovStack найман блокийнхоо API тестийг нийтэлсэн. `conformance/run.mjs` тэдгээрийг
нийтэлснээр нь, тогтсон commit дээр, `http://localhost:3333` хаягт ажиллаж байгаа зүйл рүү
ажиллуулна:

```sh
node conformance/run.mjs messaging
```

Давсан тестүүдийн жагсаалт `conformance/blocks.json`-д бий. Жагсаалтад байгаа тест унавал CI
унана. Жагсаалтад байхгүй тест давж эхэлсэн ч CI унана. Ингэснээр жагсаалт үргэлж үнэн байна.
Шинээр тест давуулсан бол `--update`-тэй ажиллуулж, жагсаалтыг commit хийнэ.

Consent-ийн тестүүд зөвхөн HTTPS-ээр, түлхүүргүй ханддаг. Тиймээс энэ команд блокийн өмнө жижиг
proxy тавьж, `CONFORMANCE_KEY` дэх түлхүүрийг нэмж өгнө. Identity-ийн тестүүд 2023 онд хугацаа нь
дууссан түлхүүр илгээдэг. Тэнд блок 3334 порт дээр ажиллаж, энэ команд 3333 дээр хүлээн авч
түлхүүрийг нь солино.
