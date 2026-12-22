# Consent

**Монгол** · [English](README.en.md)

GovStack-ийн Consent building block. Байгууллага хүний мэдээллийг юунд ашиглахаа гэрээнд,
баримтлах журмаа бодлогод бичнэ. Хүн түүнийг зөвшөөрнө эсвэл татгалзана. Бусад систем
мэдээллийг ашиглахын өмнө зөвшөөрөл байгаа эсэхийг үүнээс асууна. Энэ бүхний өөрчлөлт бүр
хоорондоо гинжлэгдэж, гарын үсэгтэй хадгалагддаг тул хэн, хэзээ, юуг зөвшөөрснийг аудитор
нотолж чадна. Түлхүүр, webhook, нийтлэг тохиргоо нь бүх блокт ижил:
[Building block-ууд](../../docs/BLOCKS.md).

## Ажиллуулах

```sh
createdb consent
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/consent?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
go run . key add -name "Гэрээ хариуцсан алба" -can consent.config,webhooks
go run . key add -name "Иргэний портал" -can consent.record
go run .
```

| Эрх | Юунд |
| --- | --- |
| `consent.config` | Бодлого, гэрээ, иргэний бүртгэл: `/config/…` |
| `consent.record` | Иргэний харах, хариулах, гарын үсэг зурах хэсэг: `/service/…` |
| `consent.verify` | Зөвшөөрөл байгаа эсэхийг асуух: `/service/verification/…` |
| `consent.audit` | Түүх ба түүний нотолгоо: `/audit/…` |
| `webhooks` | Үйл явдал: `/config/webhook/` эсвэл `/webhooks` |

`SIGNATURE_CA_FILE` нь иргэний гарын үсгийн гэрчилгээг олгодог байгууллагуудын гэрчилгээтэй PEM
файл. Байхгүй бол гэрчилгээтэй гарын үсгийг хүлээж авахгүй.

Нэг блок нэг байгууллагад, эсвэл нэг админд итгэдэг хэд хэдэн байгууллагад зориулагдсан.
`consent.config` эрхтэй түлхүүр доторх бүх гэрээг өөрчилж чадна.

## Гэрээ

```sh
curl https://consent.example.mn/config/data-agreement/ -H "Authorization: Bearer $KEY" \
  -H 'X-ConsentBB-User: B. Officer' -H 'Content-Type: application/json' -d '{"dataAgreement": {
    "version": "1.0", "active": true, "forgettable": true,
    "purpose": "Үзлэгийн цагийг тань сануулах", "lawfulBasis": "consent", "dpia": "DPIA 2026/14",
    "controller": {"name": "Хотын эмнэлэг", "url": "https://clinic.example.mn"},
    "dataAttributes": [{"name": "phone", "sensitivity": "personal", "category": "contact"}],
    "policy": {"name": "Нууцлалын бодлого", "version": "1.0", "url": "https://clinic.example.mn/privacy/1.0"}}}'
```

- `policy`-д зөвхөн `id` өгвөл байгаа бодлогыг авна. Гэрээ хийгдэх үеийнхээ бодлогын
  хувилбарыг хадгална. Дараа нь бодлого өөрчлөгдөхөд гэрээ өөрчлөгдөхгүй.
- Ноорог (`"lifecycle": {"name": "Draft"}`) иргэнд харагдахгүй. Зөвхөн идэвхтэй гэрээг
  зөвшөөрч болно.
- `DELETE` гэрээг дуусгавар болгоно. Шинээр зөвшөөрөх боломжгүй болж, өмнөх зөвшөөрлүүд
  хүчингүй болно.
- `X-ConsentBB-User` нь дуудаж байгаа системийн аль ажилтан хийснийг хэлнэ. Үргэлж илгээж байх
  хэрэгтэй, үгүй бол логт зөвхөн систем нь үлдэнэ.

## Иргэний хариулт

`POST /service/individual/` нь иргэний өөр систем дэх дугаарыг энэ блокийн дугаар болгоно.
Тухайн иргэнтэй холбоотой хүсэлт бүрд түүнийг `X-ConsentBB-IndividualId` толгойд явуулна.

```sh
curl -X POST "https://consent.example.mn/service/individual/record/data-agreement/1/?revisionId=$SHOWN" \
  -H "Authorization: Bearer $KEY" -H "X-ConsentBB-IndividualId: $PERSON"
```

- `revisionId` нь иргэний харсан гэрээний хувилбар. Түүнээс хойш өөрчлөгдсөн бол 409 хариу
  ирэх тул шинэ хувилбарыг иргэнд үзүүлнэ.
- `?optIn=false` татгалзсаныг бүртгэнэ. `PUT …/consent-record/{id}/`-д `"optIn": false`
  илгээж зөвшөөрлөө буцаана. Буцаах нь үргэлж боломжтой.
- Яг тэр иргэн мөн эсэхийг дуудаж байгаа систем хариуцна. Блок үүнийг зөвхөн гарын үсгээр
  шалгана.

Гарын үсэг зурахдаа `POST …/consent-record/draft/`-аас `signature.payload` авна. Иргэн түүнд
`x5c`-д нь гэрчилгээ нь байгаа JWS (PS256, RS256, ES256) хэлбэрээр гарын үсэг зурна. Дараа нь
ноорогийг `signature`, `verificationJwsHeader`-ийг бөглөөд `POST …/consent-record/` руу
илгээнэ. Блок гарын үсэг, гэрчилгээг хэн олгосон, доторх `serialNumber` (`PNOMN-…`) нь иргэний
`externalId` мөн эсэхийг шалгана. Гэрчилгээ хүчингүй болсон эсэхийг асуудаггүй. Цаасан дээрх
гарын үсгийг `verificationMethod: "attested"`-аар оруулах бөгөөд түүнийг илгээсэн систем
хариуцна.

## Зөвшөөрөл байгаа эсэх

`GET /service/verification/consent-records/?dataAgreementId=1&individualId=…` зөвхөн хүчинтэй
зөвшөөрлийг жагсаана: идэвхтэй гэрээнд өгсөн, иргэний хамгийн сүүлийн, «тийм» гэсэн хариулт.
Хоосон жагсаалт бол зөвшөөрөл байхгүй. Өөрчлөлт бүрийг `consent-record.changed` мэдэгддэг тул
систем мэдээллийг ашиглахаа тэр даруй зогсоож чадна.

## Иргэнд мэдэгдэх

Гэрээ өөрчлөгдөхөд түүнийг зөвшөөрсөн иргэдийг `individuals.notify` үйл явдал жагсаана, нэг
үйл явдалд хамгийн олондоо 500. Блокт иргэний хаяг байхгүй. Хаягийг нь мэддэг систем
мессежийг илгээнэ, жишээ нь [Messaging](../messaging/README.md) блокоор. Мэдэгдлийг гэрээ бүрд
(`notifyIndividuals`), мөн иргэн өөрөө (`/service/individual/notification/`) унтрааж болно.

## Нотолгоо

Хувилбар бүр агуулгынхаа hash (SHA-256), өмнөх хувилбарын hash, блокийн Ed25519 гарын үсэгтэй.
`GET /audit/verification/` тэдгээрийг дарааллаар нь, `POST /audit/verification/` хэн нэгэнд
өгөгдсөн нэг хувилбарыг шалгана. Өгөгдлийн санг бүхэлд нь дахин бичиж чадах хүн хамгийн
сүүлийн хувилбаруудыг мэдэгдэлгүй таслаж чадна. Тиймээс аудитор хоёр зүйлийг өөр газар
хадгална: нийтийн түлхүүрүүд (`/audit/keys/`), мөн сүүлийн шалгалтын `head`. Дараагийн
шалгалтаа түүнээс үргэлжлүүлнэ (`?after=…&chainHash=…`).

`GET /audit/revisions/` бүх зүйлийн түүхийг шүүж, эрэмбэлнэ.

## Юу хадгалдаг вэ

Иргэний өөр систем дэх дугаар болон гарын үсэг өгөгдлийн санд шифрлэгдсэн байна. Хувилбар,
үйл явдал, логт зөвхөн блокийн өөрийнх нь дугаар бичигдэнэ. `DELETE /service/individual/record/`
иргэнийг мартана: `forgettable` гэж тэмдэглэсэн гэрээний бичлэгүүд нь хувилбаруудынхаа
агуулгатай хамт устана. Hash нь үлддэг тул гинж тасрахгүй.

Бүтэн API нь `/openapi.json`-д бий. Энэ нь GovStack-ийн Consent BB API 1.1.0-rc1 бөгөөд
GovStack-ийн 4 тест бүгд давсан. GovStack hash-ийг SHA-1-ээр бичсэн боловч тэр нь аюулгүй байхаа
больсон тул SHA-256 ашигласан.
