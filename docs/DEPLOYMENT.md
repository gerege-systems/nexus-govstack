# Суулгах

**Монгол** · [English](DEPLOYMENT.en.md)

Нэг image дотор API, вэб хуудас, операторын ажиллуулах командууд бүгд бий.
`deploy/docker-compose.yml` түүнийг PostgreSQL, Redis, TLS 1.3 proxy-той хамт асаана.

## Урьдчилсан нөхцөл

| | |
| --- | --- |
| Сервер | Linux, x86-64 эсвэл arm64. Эхлэхэд 2 цөм CPU, 4 ГБ санах ой, 20 ГБ диск |
| Програм | Docker Engine 27 ба түүнээс шинэ, Compose v2, `openssl` |
| Өгөгдлийн сан | PostgreSQL 18. Бүтцэд хэрэгтэй бүх тохиргоотой хамгийн хуучин нь 17 |
| Redis | 8, заавал биш. Байхгүй бол давтамжийн хязгаар, cache-ийн мэдэгдэл процесс тус бүрийн дотор үлдэх тул API-г нэг хувь ажиллуулна |
| Сүлжээ | Орох: 80, 443 порт, сервер рүү заасан DNS нэр. Гарах: e-ID болон асаасан бусад үйлчилгээ рүү HTTPS |

## Суулгах алхмууд

1. Эх кодыг хувилбарын tag дээр нь татна. Эсвэл image байгаа registry-г `IMAGE`-д заана.
2. Тохиргооны файлыг хуулж бөглөнө:

   ```sh
   cp .env.example deploy/.env
   chmod 600 deploy/.env
   openssl rand -hex 32     # дөрвөн нууц утга тус бүрд нэг удаа
   ```

   Анх асаахаас өмнө дор хаяж эдгээр зөв байх ёстой:

   | Хувьсагч | Жишээ |
   | --- | --- |
   | `PUBLIC_ORIGIN`, `ALLOWED_ORIGINS` | `https://nexus.example.org`, хоёуланд нь ижил |
   | `POSTGRES_PASSWORD`, `API_DB_PASSWORD` | хоёр өөр утга |
   | `SSO_DEFAULT_CLIENT_SECRET` | тусдаа утга |
   | `INTEGRATION_ENCRYPTION_KEY` | тусдаа утга; хуулбарыг серверээс гадна хадгална |

   e-ID-ээр нэвтрүүлэхэд e-ID Mongolia-гаас өгөх `EID_RP_UUID`, `EID_RP_SECRET`
   болон [mTLS гэрчилгээ](#e-id-ийн-mtls) мөн хэрэгтэй.
3. Асаана:

   ```sh
   docker compose -f deploy/docker-compose.yml up -d --build
   ```

   PostgreSQL асаж, `migrate` container өгөгдлийн сангийн бүтцийг шинэчлээд 0 кодоор
   дуусна. Дараа нь API асаж, proxy гэрчилгээгээ авна.

4. Анхны админыг үүсгэнэ. API логт `"msg":"this deployment has no administrator yet…"`
   гэсэн нэг мөр, `setup` хаяг бичнэ. Хаягийг нээж e-ID-ээр нэвтэрнэ. Ашиглах хүртлээ
   энэ хаягийг нууц гэж үзнэ. Данстай хүнийг админ болгох бол:

   ```sh
   docker compose -f deploy/docker-compose.yml exec backend /app/bootstrap -email person@example.org
   ```

## Тохиргоо

Бүгд орчны хувьсагч. Compose `deploy/.env`-ээс уншина. Тусад нь заагаагүй бол энгийн
бичвэр: *жагсаалт*-ыг таслалаар тусгаарлана, *хугацаа*-г `15s`, `12h` гэж бичнэ, *туг* нь
`true` эсвэл `false`. Бусдыг нь админ `/admin`-д өөрчилнө. Тэнд хадгалсан утга орчны
хувьсагчаас давуу.

**Заавал** гэж тэмдэглэснийг бөглөөгүй бол production орчинд процесс асахгүй.

| Хувьсагч | Утга | Анхдагч |
| --- | --- | --- |
| `ENVIRONMENT` | `production`, `development`, `test`. Өөр утга эсвэл хоосон бол production | production |
| `DATABASE_URL` | **Заавал.** `gerege_nexus_api` эрхийн PostgreSQL хаяг. `migrate`-д эзэмшигчийнх | |
| `PUBLIC_ORIGIN` | **Заавал.** Хүмүүсийн нээх хаяг: `https://host`, замгүй | |
| `ALLOWED_ORIGINS` | **Заавал.** Хөтчөөс бичих эрхтэй origin-уудын жагсаалт | |
| `SSO_DEFAULT_CLIENT_SECRET` | **Заавал, нууц.** Дагалдах client-ийн нууц утга, анхны тохиргоог мөн хамгаална | |
| `INTEGRATION_ENCRYPTION_KEY` | **Нууц.** Hex эсвэл base64 хэлбэрийн 32 байт. Хадгалсан түлхүүр, гарын үсгийн түлхүүрийг шифрлэнэ | түлхүүр хадгалахаас татгалзана |
| `INTEGRATION_ENCRYPTION_KEY_PREVIOUS` | **Нууц.** Өмнөх түлхүүр, зөвхөн солих үед | |
| `PORT` | API-ийн порт | 8080 |
| `TLS_CERT_FILE`, `TLS_KEY_FILE` | PEM файлууд. Хоёуланг нь өгвөл API өөрөө TLS 1.3-аар үйлчилнэ | энгийн HTTP |
| `OUTBOUND_TLS_MIN_VERSION` | Бусад систем рүү HTTPS-ээр хандахад зөвшөөрөх хамгийн хуучин TLS: `1.3` эсвэл `1.2`. `1.2` нь GovStack security 1-ийг хангахгүй | `1.3` |
| `REDIS_URL` | `redis://host:6379/0` | байхгүй |
| `TRUST_PROXY_HEADERS` | Туг. Хэрэглэгчийн хаягийг proxy-ийн толгойноос авах | false |
| `TRUSTED_PROXY_CIDRS` | Зөвхөн тэр proxy-ийн хаягийн жагсаалт | loopback |
| `SSO_ISSUER` | Token-ы issuer, `PUBLIC_ORIGIN`-оос өөр бол | `PUBLIC_ORIGIN` |
| `OAUTH_REDIRECT_HOSTS` | App буцаж очиж болох домэйнуудын жагсаалт | `open.gerege.mn` |
| `SESSION_IDLE_TIMEOUT`, `SESSION_TTL` | Session ашиглаагүй үед, хамгийн ихдээ хэдий хугацаанд хүчинтэй | `/admin`-д тохируулна |
| `BRAND_NAME` | Энэ платформын нэр. Нэг кодоос олон платформ, тус бүр өөрийн нэр, өгөгдлийн сантай | Gerege Nexus |
| `PLATFORM_PLACES` | Вэбд харагдах хэсэг: `assistant`, `apps`, `developer` (апп бүртгэх, туршилтын түлхүүр). Эхний хоёр нь зөвхөн харагдах байдал, эрхэд нөлөөлөхгүй. `developer` байхгүй бол түүний API ч байхгүй | assistant,apps |
| `BRAND_LOOK` | Платформын загвар: `bold` эсвэл `soft`. `/admin` → Тохиргоо (`brand.look`) дээр сольж болно. Хүн бүр өөртөө өөрийг сонгож чадна | bold |
| `DOCS_URL` | «Баримт» цэсний холбоос: https хаяг, эсвэл `/docs/` гэх мэт зам | — |
| `PLATFORM_TIMEZONE` | Аль өдөр болохыг тогтоох IANA бүс. Цагийн тэмдэглэгээ ямагт UTC | Asia/Ulaanbaatar |
| `EID_RP_UUID`, `EID_RP_SECRET`, `EID_RP_NAME` | e-ID Mongolia-гийн relying party. Secret нь **нууц** | e-ID унтраалттай |
| `EID_CLIENT_CERT_FILE`, `EID_CLIENT_KEY_FILE` | e-ID-ээс олгосон mTLS гэрчилгээ, түүний түлхүүр (**нууц**), PEM. Хоёуланг нь хамт тавина. [Доор](#e-id-ийн-mtls) тайлбарласан | гэрчилгээгүй холбогдоно |
| `EID_VERIFY_RESPONSE` | `EID_RP_UUID` өгсөн production орчинд `enforce` байх ёстой | |
| `EID_REVOCATION` | e-ID гэрчилгээ хүчингүй болсон эсэхийг шалгаж чадаагүй үед: `hard-fail` нэвтрүүлэхгүй, `soft-fail` анхааруулаад нэвтрүүлнэ, `off` огт шалгахгүй. [Доор](#хүчингүй-болсон-e-id-гэрчилгээ) тайлбарласан | `hard-fail` |
| `EID_ACCOUNT_KEY` | **Нууц.** e-ID-г данстай холбоно. `EID_RP_SECRET`-ийг анх удаа солихоос өмнө тавина | `EID_RP_SECRET` |
| `EID_ROOT_CA_FILE` | e-ID гарын үсгийн нэмэлт root гэрчилгээтэй PEM файл | дотроо байгаа |
| `METRICS_TOKEN` | **Нууц.** `/metrics`-ийн Bearer token | production-д нээхгүй |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Trace илгээх хаяг | унтраалттай |
| `SENTRY_DSN`, `RELEASE_VERSION` | Алдаа илгээх хаяг, хамаарах хувилбар | унтраалттай |
| `DB_MAX_CONNS`, `DB_MIN_CONNS`, `DB_JOB_MAX_CONNS` | Өгөгдлийн сангийн холболтын тоо | дотроо тогтоосон |
| `FILES_MAX_MB` | Хавсаргах файлын дээд хэмжээ, мегабайтаар, 100 хүртэл | 25 |
| `APP_CATALOG_PATH`, `APP_CATALOG_URL` | App-ын каталог: JSON файл эсвэл registry | image доторх файл |

Compose-д: `POSTGRES_PASSWORD`, `API_DB_PASSWORD` нь эзэмшигч болон API эрхийн нууц үг,
`IMAGE`, `IMAGE_TAG` нь image, `HTTP_PORT`, `HTTPS_PORT` нь порт, `PROXY_SUBNET`,
`PROXY_ADDRESS` нь proxy-ийн сүлжээ.

Нууц утга хадгалах систем (secret manager) байгаа бол тэндээс дамжуулна. Нууц утга image
болон repo-д хэзээ ч ордоггүй.

## TLS

`deploy/` дахь proxy зөвхөн TLS 1.3 хүлээж авна. Өөр proxy хэрэглэвэл мөн адил тохируулж,
хэрэглэгчийн хаягийг дамжуулна. nginx-д:

```nginx
ssl_protocols TLSv1.3;
proxy_set_header X-Forwarded-For $remote_addr;
proxy_buffering off;             # хариулт урсгалаар ирдэг
proxy_read_timeout 90s;          # e-ID баталгаажуулалтыг хүлээнэ
```

API руу proxy-гоор л хүрдэг байх ёстой. Тэр хоёрын хоорондын холболтыг шифрлэх, эсвэл
proxy-гүй ажиллуулах бол `TLS_CERT_FILE`, `TLS_KEY_FILE`-ийг тавина. Өгөгдлийн сан, Redis
сүлжээний цаана байвал `DATABASE_URL`-ийг `sslmode=verify-full`-ээр төгсгөж, `rediss://`
хэрэглэнэ.

Платформоос бусад систем рүү хийх дуудлага мөн TLS 1.3 шаардана. Систем дэмждэг эсэхийг
холбохоосоо өмнө шалгана:

```sh
curl --tlsv1.3 -sv https://system.example.org -o /dev/null
```

Дэмждэггүй бол `OUTBOUND_TLS_MIN_VERSION=1.2` нь бүх дуудлагад 1.2-ыг зөвшөөрнө. Тэгвэл
суулгац GovStack-ийн холболтын аюулгүй байдлын шаардлагыг хангахгүй бөгөөд асах бүрдээ
логт сануулна. Trace илгээгч, PostgreSQL, Redis өөрийн тохиргоотой тул үүнд хамаарахгүй.

### e-ID-ийн mTLS

mTLS-ээр сервер төдийгүй платформ ч өөрийгөө гэрчилгээгээр баталгаажуулна. e-ID Mongolia
үүнийг [production орчинд зөвлөдөг](https://developer.eidmongolia.mn/registration/) бөгөөд
таны бүртгэлд заавал болгож болно. Тэгсний дараа гэрчилгээгүй дуудлага 401 хариу авна.
Гэрчилгээ нь `EID_RP_SECRET`-ийг орлохгүй, түүн дээр нэмэгдэнэ. Платформ эдгээр дуудлагыг
зөвхөн TLS 1.3-аар хийнэ.

1. Түлхүүр, гэрчилгээний хүсэлтээ (CSR) өөрийн сервер дээр үүсгэнэ. e-ID хүсэлтэд зөвхөн
   латин үсэг зөвшөөрдөг:

   ```sh
   openssl ecparam -name prime256v1 -genkey -noout -out deploy/certs/rp.key
   chmod 600 deploy/certs/rp.key
   openssl req -new -key deploy/certs/rp.key -out rp.csr -subj "/C=MN/O=Your Organisation/CN=nexus.example.org"
   ```

   `rp.csr`, `EID_RP_UUID` хоёрыг e-ID Mongolia-д илгээнэ. Түлхүүр серверээс хэзээ ч гарахгүй.
   Буцаж ирсэн гэрчилгээний гинжийг `deploy/certs/rp.crt` гэж хадгална. Энэ хавтсыг git үл
   тооно, container `/certs` гэж зөвхөн уншихаар хардаг.
2. Container-ын хэрэглэгч л түлхүүрийг уншдаг болгоно:

   ```sh
   docker compose -f deploy/docker-compose.yml run --rm --no-deps --entrypoint id backend   # uid-г харуулна
   chown <uid> deploy/certs/rp.key && chmod 400 deploy/certs/rp.key
   ```

3. `deploy/.env`-д `EID_CLIENT_CERT_FILE=/certs/rp.crt`, `EID_CLIENT_KEY_FILE=/certs/rp.key`
   гэж бичээд дахин асаана. Файл дутуу, хугацаа нь дууссан эсвэл хос биш бол production
   орчинд процесс шалтгаанаа хэлээд асахгүй.
4. Холболтыг серверээсээ шалгана. Гэрчилгээг хүлээж авбал handshake дуусаж, HTTP хариу ирнэ:

   ```sh
   curl --tlsv1.3 --cert deploy/certs/rp.crt --key deploy/certs/rp.key -sv https://rp.eidmongolia.mn -o /dev/null
   ```

5. Нэвтрэлт ажиллаж байвал гэрчилгээг таны бүртгэлд заавал болгохыг e-ID Mongolia-гаас
   хүснэ. Үүнээс хойш secret дангаараа алдагдсан ч хэнд ч хэрэг болохгүй.

Гэрчилгээг шинэчлэхэд файлуудыг солиход хангалттай: холболт бүрд дахин уншдаг. e-ID рүү
гэрчилгээтэй хийх дуудлага ямагт TLS 1.3 байх бөгөөд `OUTBOUND_TLS_MIN_VERSION` үүнд
нөлөөлөхгүй.

### Хүчингүй болсон e-ID гэрчилгээ

e-ID-ээр нэвтрэх бүрд платформ иргэний гэрчилгээ хүчингүй болсон эсэхийг e-ID-ийн OCSP
серверээс асууна. Жишээ нь утсаа гээсэн хүний гэрчилгээ хүчингүй болдог. Тиймээс сервер
`ocsp.eidmongolia.mn`-ийн 80 порт руу хүрдэг байх ёстой. OCSP сервер хариу өгөхгүй үед
e-ID-ээр хэн ч нэвтрэхгүй. `EID_REVOCATION=soft-fail` гэвэл логт анхааруулга бичээд нэвтрүүлнэ.
Хүчингүй болсон гэрчилгээг аль ч тохиолдолд хүлээж авахгүй.

## Зөв ассан эсэх

`docker compose -f deploy/docker-compose.yml logs migrate backend`:

```
migrate  | goose: successfully migrated database to version: 3
migrate  | Migrations executed successfully!
backend  | {"level":"INFO","msg":"dbguard: the database login role is unprivileged","role":"gerege_nexus_api"}
backend  | {"level":"INFO","msg":"dbguard: row-level workspace isolation is active","role":"gerege_nexus_workspace"}
backend  | {"level":"INFO","msg":"cache invalidation configured","shared":true}
backend  | {"level":"INFO","msg":"starting Gerege Nexus API server","port":"8080","tls":false}
```

Тохиргоо буруу бол аль хувьсагч, яагаад болохыг нэг мөрөөр хэлээд процесс дуусна.

## Шалгах

Хаягийг өөрийнхөөрөө солино.

- [ ] `docker compose -f deploy/docker-compose.yml ps` дээр `backend`, `postgres` healthy.
- [ ] `curl -fsS https://nexus.example.org/health` нь `{"status":"ok"}` буцаана.
- [ ] `curl -fsS https://nexus.example.org/ready` нь `{"status":"ready"}` буцаана: өгөгдлийн сан холбогдсон, бүтэц шинэ, workspace-ийн тусгаарлалт ажиллаж байна.
- [ ] `curl --tls-max 1.2 https://nexus.example.org/health` нь protocol version-ий алдаагаар бүтэлгүйтнэ.
- [ ] `curl -fsS https://nexus.example.org/.well-known/openid-configuration` дахь `issuer` таны хаяг байна.
- [ ] `curl -o /dev/null -w '%{http_code}\n' https://nexus.example.org/metrics` нь 401 хэвлэнэ.
- [ ] Логт `ERROR` мөр, `/admin`-д тохиргооны анхааруулга байхгүй.
- [ ] Нэвтэрч чадаж байна, анхны админ бий.
- [ ] Нөөц нэг удаа хийж, сэргээж үзсэн ([OPERATIONS.md](OPERATIONS.md)).

## Шинэчлэх

1. Нөөц хийнэ.
2. `IMAGE_TAG`-ийг шинэ хувилбар болгож,
   `docker compose -f deploy/docker-compose.yml up -d` ажиллуулна. Эхлээд өгөгдлийн
   сангийн бүтэц шинэчлэгдэнэ. Дараа нь API эхлүүлсэн ажлаа дуусгах 60 секундтэй.
3. Дээрх шалгалтыг дахин хийнэ.

## Буцаах

`IMAGE_TAG`-ийг өмнөх хувилбар болгож, мөн командыг ажиллуулна. Өгөгдлийн сангийн бүтэц
хэвээр үлдэнэ: migration бүр өмнөх хувилбартайгаа ажилладаг, `/ready` програмаасаа шинэ
бүтцийг хүлээн авдаг. Тиймээс нэг удаад нэг хувилбараар буцаана.

Өгөгдөл өөрөө эвдэрсэн бол нөөцийг шинэ өгөгдлийн санд сэргээж, API-г түүн рүү заана
([OPERATIONS.md](OPERATIONS.md)). Нөөцөөс хойш бичигдсэн зүйл алдагдана.

## Асуудал гарвал

| Юу харагдаж байна | Ихэвчлэн юунаас | Юу хийх |
| --- | --- | --- |
| API `invalid production configuration` гээд шууд дуусна | Заавал хувьсагч дутуу эсвэл буруу | Мөн мөрөнд нэрийг нь хэлсэн. `deploy/.env`-ээ засаад дахин асаана |
| `migrate` 0-ээр дуусахгүй | Өгөгдлийн сан холбогдоогүй, эсвэл хаяг эзэмшигчийнх биш | `docker compose … logs migrate`. Амжилттай болтол API асахгүй |
| `/ready` 503 | Өгөгдлийн сан холбогдохгүй, бүтэц програмаас хуучин, эсвэл тусгаарлалт унтарсан | API-ийн логийг уншаад `migrate`-ийг дахин ажиллуулна |
| Гэрчилгээ авахгүй | DNS нэр энэ сервер рүү заагаагүй, эсвэл 80, 443 порт хаалттай | `docker compose … logs proxy` |
| `Pool overlaps with other one on this address space` | Proxy-ийн хаягийн мужийг өөр Docker сүлжээ эзэлсэн | `PROXY_SUBNET`, түүн доторх `PROXY_ADDRESS`-ийг солино |
| Хуудас нээгддэг ч хадгалахад 403 | Хөтчийн хаяг `ALLOWED_ORIGINS`-д байхгүй | `PUBLIC_ORIGIN`, `ALLOWED_ORIGINS`-ийг хүмүүсийн нээдэг хаягтай ижил болгоно |
| Бүх хүн зэрэг хязгаарлагдана (429) | API хэрэглэгчийн биш, proxy-ийн хаягийг харж байна | `TRUST_PROXY_HEADERS=true`, `TRUSTED_PROXY_CIDRS`-д proxy-ийн хаяг |
| Өөр систем `protocol version not supported` | Тэр систем TLS 1.3 дэмждэггүй | [TLS](#tls) хэсгийг үзнэ |
| e-ID `certificate required` эсвэл `bad certificate` | mTLS гэрчилгээ тавиагүй, эсвэл e-ID түүнийг танихгүй | [e-ID-ийн mTLS](#e-id-ийн-mtls) хэсгийн алхмыг шалгана |
| Логт setup хаяг алга | Суулгац аль хэдийн админтай | Админаар нэвтрэх, эсвэл `/app/bootstrap` ашиглах |
