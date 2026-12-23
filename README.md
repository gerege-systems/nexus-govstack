# Gerege Nexus

**Монгол** · [English](README.en.md)

[![CI](https://github.com/gerege-systems/nexus-govstack/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/gerege-systems/nexus-govstack/actions/workflows/ci.yml)
[![Лиценз: Apache 2.0](https://img.shields.io/badge/licence-Apache_2.0-blue.svg)](LICENSE)

Төрийн болон олон нийтийн цахим үйлчилгээнд зориулсан нээлттэй эхийн платформ.
Иргэн, байгууллага нэг удаа нэвтрээд бүх үйлчилгээгээ нэг дороос ашиглана.
Үйлчилгээ хөгжүүлэгч нэвтрэлт, эрх, зөвшөөрөл, бүртгэлийг дахин бичихгүй,
платформоос авна.

Платформыг [GovStack](https://govstack.global)-ийн building block-ийн шаардлагад
нийцүүлэн хөгжүүлж байна. Аль шаардлагыг хангасан, юугаар нотлохыг
[docs/GOVSTACK.md](docs/GOVSTACK.md)-д бичсэн. Энэ нь бидний өөрийн үнэлгээ бөгөөд
GovStack-ийн баг хянаагүй.

## Юу хийж чадах вэ

| Чадвар | Тайлбар |
| --- | --- |
| Нэвтрэлт | e-ID Mongolia, passkey, нууц үг ба нэг удаагийн код (TOTP), Google, Apple, Facebook, X, GitHub |
| Workspace | Хүн бүр хувийн, байгууллага бүр багийн орон зайтай. Гишүүн, үүрэг, урилга workspace бүрт тусдаа |
| App-ын бүртгэл | Гуравдагч этгээдийн app OAuth 2.0 ба OpenID Connect-ээр холбогдоно. App-ыг хаана ч байршуулж болно |
| Зөвшөөрөл | App ямар мэдээлэл авахыг хүн өөрөө шийднэ, хүссэн үедээ цуцална |
| Туслах | Хүний зөвшөөрсөн app, холболтоор дамжуулан ажилладаг AI туслах. Загварыг админ сонгоно, дотоод загвар ч болно |
| Файл, мэдэгдэл | Ярианд файл хавсаргах, хайх, хуваалцах; нээлттэй хуудсанд шууд хүрэх мэдэгдэл |
| Аудит | Хэн, хэзээ, юу өөрчилснийг гинжилсэн бүртгэлд хадгална |

Go болон PostgreSQL дээр ажиллах API нь React вэб хуудсаа өөрөө үйлчилдэг тул бүх зүйл
нэг container-т багтана. Бүтцийг [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md)-д
тайлбарласан.

## Туршиж үзэх

Compose-той Docker болон `openssl` хэрэгтэй.

```sh
git clone https://github.com/gerege-systems/nexus-govstack.git
cd nexus-govstack
cp .env.example deploy/.env          # дөрвөн нууц утга, хаягаа бөглөнө
docker compose -f deploy/docker-compose.yml up -d --build
```

Анхны админаа үүсгэх, бүх тохиргоо, шалгах жагсаалтыг
[docs/DEPLOYMENT.md](docs/DEPLOYMENT.md)-ээс үзнэ үү.

## Хөгжүүлэх

Go 1.26, Node.js 24, PostgreSQL 18 хэрэгтэй.

```sh
# API ба түүний тестүүд
createdb nexus_platform_test
cd backend
export TEST_DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/nexus_platform_test?sslmode=disable'
DATABASE_URL=$TEST_DATABASE_URL MIGRATIONS_DIR=db/migrations go run ./cmd/migrate
make test

# Вэб
cd ../web
npm ci && npm test && npm run build
```

API-г өөрийн машин дээр туршилтын өгөгдөлтэй асаах:

```sh
createdb nexus
cd backend
export ENVIRONMENT=development SEED_DEMO_DATA=true WEB_DIR=../web/dist \
  DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/nexus?sslmode=disable'
MIGRATIONS_DIR=db/migrations go run ./cmd/migrate
APP_CATALOG_PATH=../catalog/apps.json go run ./cmd/api      # http://localhost:8080
```

`SEED_DEMO_DATA` нь нууц үг нь нийтэд ил туршилтын данс үүсгэдэг
(`backend/internal/server/seed.go`). Production орчинд үл тоомсорлоно.

Платформыг бүх GovStack блок, жишээ өгөгдөлтэй нь нэг командаар асааж болно.
PostgreSQL нь `local-pg` нэртэй контейнерт (`PG_CONTAINER`) 5432 портоор ажиллаж
байх ёстой. Нэвтрэх хуудсанд нууц үггүй орох товч гарна; тэр нь зөвхөн
`ENVIRONMENT=development`, `SEED_DEMO_DATA=true`, хаяг нь `localhost` үед бий.

```sh
dev/local.sh          # асаах: http://localhost:8080
dev/local.sh stop     # зогсоох
```

## Юу хаана байна

| Зам | Агуулга |
| --- | --- |
| `backend/internal/domain` | Платформын хийдэг ажил, чиглэл бүр нэг package |
| `backend/internal/platform` | Бүх чиглэлийн ашигладаг суурь: өгөгдлийн сангийн хамгаалалт, аюулгүй байдал, хэмжилт |
| `backend/pkg` | App болон distribution бичихэд зориулсан нээлттэй Go API |
| `backend/db/migrations` | Өгөгдлийн сангийн бүтэц, түүний баталгааг шалгах тестүүд |
| `web` | React вэб |
| `apps/notes` | Гуравдагч этгээдийнхтэй ижил нөхцөлөөр бичсэн жишээ app |
| `apps/messaging` | GovStack-ийн Messaging building block: имэйл, SMS |
| `apps/identity` | GovStack-ийн Identity building block: үндэсний цахим үнэмлэхээр нэвтрэх, тийм/үгүй баталгаажуулалт |
| `apps/esignature` | GovStack-ийн E-Signature building block: PDF, hash дээр иргэнээр утсаар нь гарын үсэг зуруулах, шалгах |
| `apps/consent` | GovStack-ийн Consent building block: хүний мэдээлэл ашиглах зөвшөөрөл ба түүний нотолгоо |
| `apps/registries` | GovStack-ийн Digital Registries building block: бүртгэл үүсгэх, API-аар ашиглуулах, хэн юуг уншсаныг хадгалах |
| `apps/workflow` | GovStack-ийн Workflow building block: процессыг BPMN-ээр зурж, хүн, бусад системтэй хамт ажиллуулах |
| `apps/registration` | GovStack-ийн Registration building block: кодгүй зохион бүтээх төрийн үйлчилгээ, өргөдлийн портал, ажилтны дэлгэц |
| `apps/sample` | GovStack-ийн хоосон building block, `apps/new-block.sh` түүнийг хуулж шинэ блок үүсгэнэ |
| `conformance` | GovStack-ийн өөрийнх нь API тестүүд, аль нь давсны жагсаалт |
| `catalog` | Дагалдах app-ын каталог |
| `deploy` | Compose файл, TLS proxy, нөөцлөх ба сэргээх скрипт |

## Баримт

Бүх баримт монгол, англи хоёр хэлтэй. Монгол хувилбар нь `НЭР.md`, англи нь `НЭР.en.md`.

| Баримт | Хэнд, юунд |
| --- | --- |
| [ARCHITECTURE.md](docs/ARCHITECTURE.md) | Бүтэц, хүсэлтийн зам, өгөгдөл хэрхэн тусгаарлагддаг |
| [DEPLOYMENT.md](docs/DEPLOYMENT.md) | Суулгах, тохируулах, шинэчлэх, буцаах |
| [OPERATIONS.md](docs/OPERATIONS.md) | Нөөцлөх, сэргээх, түлхүүр, лог, хяналт, гэмтэл засах |
| [APPS.md](docs/APPS.md) | App бичиж холбох |
| [BLOCKS.md](docs/BLOCKS.md) | GovStack-ийн building block үүсгэж ажиллуулах |
| [openapi.json](docs/openapi.json) | HTTP API, router-ээс үүсгэсэн |
| [NAMING.md](docs/NAMING.md) | Route, талбар, хүснэгтийн нэрлэлт |
| [SECURITY.md](docs/SECURITY.md) | Аюулын загвар, хамгаалалт, шалгалтын үр дүн |
| [GOVSTACK.md](docs/GOVSTACK.md) | GovStack-ийн шаардлага ба нотолгоо |
| [CONTRIBUTING.md](CONTRIBUTING.md) | Салбар, код бичих хэв маяг, тест |
| [Аюулгүй байдлын бодлого](.github/SECURITY.md) | Эмзэг байдал мэдээлэх |
| [CHANGELOG.md](CHANGELOG.md) | Хувилбар бүрийн өөрчлөлт |

## Лиценз

[Apache License 2.0](LICENSE). Copyright 2026 Gerege Systems Development Team,
Gerege Nomadica Foundation.
