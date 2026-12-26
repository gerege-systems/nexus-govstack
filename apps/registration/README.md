# Registration

**Монгол** · [English](README.en.md)

GovStack-ийн Registration building block. Зөвшөөрөл олгох, компани бүртгэх мэт төрийн үйлчилгээг
код бичихгүйгээр зохион бүтээнэ. Иргэн порталаар өргөдлөө өгч, ажилтан дэлгэц дээрээ шийдвэрлэж,
эцэст нь хэн ч шалгаж болох гэрчилгээ гарна. Түлхүүр, webhook, нийтлэг тохиргоо нь бүх блокийнхтой
адил: [Building block](../../docs/BLOCKS.md).

## Ажиллуулах

```sh
createdb registration
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/registration?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export REGISTRATION_ADDRESS=http://localhost:8080
go run . key add -name "Үйлчилгээ зохион бүтээгч" -can registration.design,registration.manage,registration.people,webhooks
go run . key add -name "Өөр портал" -can registration.apply
go run . key add -name "Өөр байгууллагын систем" -can registration.process
go run .
```

| Хаяг | Хэнд |
| --- | --- |
| `/portal` | Identity блокоор нэвтэрсэн өргөдөл гаргагчид |
| `/verify` | Гэрчилгээ шалгах хэн бүхэнд |
| `/` | Платформын таб: ажилтны дэлгэц, админд нэмээд зохион бүтээгч, тойм, статистик, лог, тохиргоо |

| Эрх | Юунд |
| --- | --- |
| `registration.design` | Үйлчилгээ, сонголтын жагсаалт, байгууллага, холболт: `/v1/services`, `/v1/catalogs`, `/v1/institutions`, `/v1/connections` |
| `registration.apply` | Хүний өмнөөс өргөдөл гаргах: `/v1/my`, `/services`, `/documents` |
| `registration.process` | Ажилтны өмнөөс шийдвэрлэх: `/v1/work`, `/applications`, `/tasks` |
| `registration.manage` | Аль ч өргөдлийг харах, гэрчилгээ хүчингүй болгох, гацсан алхмыг дахин оролдох, тохиргоо, лог: `/v1/overview`, `/v1/applications`, `/v1/settings`, `/v1/log` |
| `registration.people` | Ажилтан, бүлгийг SCIM 2.0-оор шинэчлэх: `/scim/v2` |
| `registration.statistics` | Хэнийг ч нэрлэдэггүй тоо: `/data/statistics/1.0`, `/v1/statistics` |
| `webhooks` | Үйл явдал: `application.changed`, `task.created`, `message.created` |

| Тохиргоо | Юунд |
| --- | --- |
| `REGISTRATION_ADDRESS` | Блокийн https хаяг. Нэвтрэлт, гэрчилгээний QR код, төлбөрт хэрэгтэй |
| `REGISTRATION_NAME` | Порталын нэр. Заагаагүй бол «Үйлчилгээний портал» |
| `REGISTRATION_TIME_ZONE` | Огноо, хугацааны цагийн бүс, жишээ нь `Asia/Ulaanbaatar`. Заагаагүй бол UTC |

## Үйлчилгээ хийх

Хуудсанд *Шинэ үйлчилгээ* гэж ороод угсарна. [example.json](web/example.json) нь бүтэн
үйлчилгээ бөгөөд хуудсан дээр түүнээс эхэлж болно. Үйлчилгээ бол нэг JSON баримт. Түүнийг гаргаж
авч хадгалах, өөр суулгацад оруулах боломжтой. Жижиг жишээ, `dog.json`:

```json
{
  "key": "dog-licence",
  "name": {"en": "Dog licence"},
  "type": "Public",
  "languages": ["en"],
  "determinants": [
    {"id": "big", "name": {"en": "A big dog"}, "when": {"field": "weight", "op": ">", "value": 30}}
  ],
  "registrations": [
    {
      "id": "licence", "name": {"en": "Dog licence"}, "mandatory": "all",
      "documents": [{"document": "vaccination", "how": "upload", "when": {"determinant": "big"}}],
      "fees": [{"id": "fee", "name": {"en": "Fee"}, "currency": "EUR", "formula": "IF(weight > 30, 10, 0)"}],
      "results": [{"document": "card", "template": "card", "number": "DOG-{number}", "months": 12}]
    }
  ],
  "documents": [
    {"id": "vaccination", "name": {"en": "Vaccination card"}},
    {"id": "card", "name": {"en": "Licence"}}
  ],
  "templates": [
    {
      "id": "card", "name": {"en": "Licence"}, "size": "A5",
      "items": [
        {"id": "name", "type": "text", "x": 10, "y": 20, "w": 120, "size": 20, "text": "{dog}, {certificate.number}"},
        {"id": "code", "type": "qr", "x": 10, "y": 50, "w": 30, "h": 30, "text": "{certificate.url}"}
      ]
    }
  ],
  "screens": [
    {
      "id": "dog_form", "kind": "form", "name": {"en": "The dog"},
      "elements": [
        {"id": "dog", "type": "text", "label": {"en": "Its name"}, "required": true},
        {"id": "weight", "type": "number", "label": {"en": "Its weight, kg"}, "required": true, "rules": {"min": 1, "max": 120}}
      ]
    },
    {"id": "papers", "kind": "documents", "name": {"en": "Documents"}},
    {"id": "last", "kind": "send", "name": {"en": "Send"}}
  ],
  "roles": [
    {
      "id": "clerk", "name": {"en": "Clerk"}, "kind": "human", "groups": ["clerks"], "days": 3,
      "cash": true, "gives": ["card"], "approved": {"to": ["end"]}, "rejected": {"to": ["end"]}, "sentBack": {}
    }
  ],
  "start": ["clerk"],
  "messages": {"applicant": true, "operator": true}
}
```

```sh
curl https://registration.example.mn/v1/services -H "Authorization: Bearer $KEY" -d @dog.json
curl -X POST https://registration.example.mn/v1/services/dog-licence/publish -H "Authorization: Bearer $KEY"
```

- `registrations` нь хүн юунд бүртгүүлэхийг хэлнэ: хэнд заавал (`mandatory`), хэнд сонголтоор (`optional`)
  болохыг `all`, `some`-оор, мөн баримт, төлбөр, үр дүнг нь. Нэг өргөдлөөр хэд хэдэн бүртгэлд
  зэрэг хамрагдаж болно. Хоёр бүртгэлд хоёуланд нь хэрэгтэй зүйлийг нэг л удаа асууна, нэгнийх нь үр
  дүн нөгөөд нь хэрэгтэй бол огт асуухгүй.
- `when` нь нөхцөл: талбарын харьцуулалт, шинжийн (`determinants`) дугаар, томьёо, эсвэл эдгээрийг `all`,
  `any`, `not`-оор холбосон нь. Талбар, дэлгэц, баримт, төлбөр, алхам, гэрчилгээний мөр гээд бараг юунд ч
  тавьж болно.
- `screens` нь заавар, маягт, баримт, төлбөр, илгээх гэсэн дарааллаар гарна.
- `roles` нь боловсруулах алхмууд. `human` алхмыг бүлгийн хүмүүс, `bot` алхмыг блок өөрөө хийнэ, жишээ нь өөр
  бүртгэлээс лавлана. Алхмууд зэрэг явж, эсвэл бусдыгаа хүлээж болно.
- `actions` нь товч дарах, талбар өөрчлөгдөхөд ажиллана: өөр систем дуудаж хариугаар нь талбар бөглөх, дэлгэц
  рүү шилжих, PDF гаргах, мессеж илгээх. Үйлдлийн бөглөсөн `readOnly` талбар нь асуусан утгыг өргөдөл гаргагч
  өөрчлөхөд хоосорно.
- Томьёонд талбарыг дугаараар нь бичнэ. `+ - * / %`, харьцуулалт, `AND OR NOT`, мөн `IF SUM MIN MAX AVG MEDIAN
  COUNT CEILING FLOOR ROUND CONCAT CONCAT_WS LEN REPLACE UPPER_CASE LOWER_CASE CONTAINS EMPTY TODAY YEAR AGE
  DAYS ADD_DAYS ADD_MONTHS ADD_YEARS` функц бий.
- Бичвэр хэд хэдэн хэлтэй байж болно: `{"en": "Name", "mn": "Нэр"}`.

Алдаатай ноорог хадгалагдана, харин нийтлэгдэхгүй: `POST /v1/check` алдааг жагсаана. `POST
/v1/services/{key}/trial` өөр хэн ч харахгүй өргөдөл эхлүүлж, маягтаас гэрчилгээ хүртэл туршина. Нийтэлсэн
хувилбар өөрчлөгдөхгүй. Өргөдөл эхэлсэн хувилбараараа дуусна.

## Өргөдөл гаргах

Блок өөрийн порталтай. Хүмүүс [Identity](../identity/README.md) блок, эсвэл `private_key_jwt` авдаг өөр OpenID
Connect системээр нэвтэрнэ: `GET /v1/settings`-ийн `redirectUri`, `publicKey`-г тэнд бүртгүүлж, хаяг, client-ийн
дугаарыг нь тохиргооны хуудсанд бичнэ. Ноорог бөглөх явцдаа хадгалагдана.
Нэг хүн тэнд минутад 240 хүсэлт илгээж болно.

Тэнд `claim`-тэй талбар нэвтрэлтээс ирсэн утгаа авах бөгөөд хэн ч гараар бөглөхгүй. Заавал бөглөх талбарын утга
хүн хуваалцахыг зөвшөөрөөгүйгээс ирээгүй бол дахин нэвтрэхийг хүснэ. Тиймээс нэвтрэлтийн систем өгч чадах
зүйлд л `claim` тавина: eidmongolia.mn-д `name`, `given_name`, `family_name`, `birthdate`, `gender` бий. Хүн өөрчилж
болох зүйлд оронд нь `"default": "applicant.email"` гэж анхны утга өгнө.

Өөр портал ч үүнийг API-аар хийнэ. Хүн нь мөн эсэхийг тэр портал хариуцна:

```sh
curl https://registration.example.mn/v1/my/applications -H "Authorization: Bearer $PORTAL" -H 'X-RegistrationBB-User: dorj' \
  -d '{"service": "dog-licence"}'
curl -X PATCH https://registration.example.mn/v1/my/applications/$APPLICATION -H "Authorization: Bearer $PORTAL" -H 'X-RegistrationBB-User: dorj' \
  -d '{"values": {"dog": "Rex", "weight": 12}}'
curl https://registration.example.mn/v1/my/applications/$APPLICATION/send -H "Authorization: Bearer $PORTAL" -H 'X-RegistrationBB-User: dorj' \
  -d '{"confirmed": true}'
```

Хариу нь юу дутуу, хэдийг төлөх, ямар дэлгэц байгааг хэлнэ. Дутуу зүйл байгаа цагт илгээгдэхгүй.
Хүснэгт хамгийн ихдээ 500 мөртэй байна.

## Шийдвэрлэх

Ажилтан өөрийн бүлгийн даалгаврыг, өргөдлөөс зөвхөн өөрийнх нь алхмын бүртгэлд хэрэгтэй зүйлийг
харна. Зөвшөөрөх, татгалзах, эсвэл буруу зүйлийг нь тэмдэглэж буцаах, өргөдөл гаргагчтай бичилцэх боломжтой.
Зассан өргөдөл байсан алхамдаа буцаж очихоос гадна өмнө нь алгассан, харин одоо хамаатай болсон алхамд очно.
Ажилтны өөрчилсөн хариулт тэмдэгтэй харагдана. Энэ бүхнийг хуудсанд, эсвэл өөр байгууллагын системээс хийнэ:

```sh
curl https://registration.example.mn/v1/work/tasks -H "Authorization: Bearer $OFFICE" -H 'X-RegistrationBB-User: bat'
curl https://registration.example.mn/v1/work/tasks/$TASK/decision -H "Authorization: Bearer $OFFICE" -H 'X-RegistrationBB-User: bat' \
  -d '{"decision": "approved"}'
```

Энэ толгойгоор систем аль ажилтны өмнөөс асууж байгаагаа хэлэх бөгөөд GovStack-ийн `/applications`, `/tasks`-аас ч
зөвхөн тэр ажилтны бүлгийн даалгавартай зүйлийг авна. Толгойгүй бол бүгдийн өмнөөс ажиллана.

Үр дүнг `gives` гэж заасан алхам зөвшөөрөхөд гэрчилгээ дугаарлагдаж, загвараасаа PDF болж, өргөдөл
гаргагчид очно. Төлөх ёстой хураамж үлдсэн бол бэлтгэсэн хэвээрээ хүлээж, төлөгдмөгц очно. QR код нь `/verify` рүү хөтөлнө. Тэнд хүчинтэй эсэх, файлын SHA-256 харагдах ба хувийн
мэдээлэл гарахгүй. `signed` үр дүн бол ажилтан гарын үсэгтэй файлыг оруулах хүртэл хүлээнэ.

## Төлбөр, мэдэгдэл, бусад систем

- Өөр системийг *холболтоор* дуудна: https хаяг, түлхүүр нь байгаа толгойтой нь. Түлхүүрийг шифрлэж хадгалах
  ба хэзээ ч харуулахгүй. Автомат алхмын дуудлага амжилтгүй бол ижил `Idempotency-Key`-тэй дахин оролдоно.
- Төлбөрийн систем нь холболт бөгөөд нэхэмжлэх хаанаас авах, хариу нь ямар байхыг тохиргооны хуудсанд
  бичнэ. Төлөгдсөн эсэхийг блок тэр системээс өөрөө асууна, хэний ч үгэнд итгэхгүй. Хэд хэдэн бүртгэлийн
  төлбөр нэг дүн болох ба бүртгэл тус бүрийнх нь тусдаа хадгалагдана.
- Төлбөрийн систем байхгүй бол `cash` гэсэн алхмын ажилтанд бэлнээр төлнө.
- [Messaging](../messaging/README.md) блок руу холболттой бол өргөдөл гаргагчид шинэ зүйл гарсныг имэйл, SMS-ээр
  хэлнэ. Юу болсныг нэвтэрч байж уншина.

## Юу хадгалдаг

Хариулт, баримт, мессеж, тэмдэглэл, ажилтны нэр, хаягийг блокийн түлхүүрээр (`BLOCK_SECRET`) шифрлэнэ.
Өргөдөл гаргагчийг түлхүүртэй хураангуйгаар нь олно. Өргөдлийн төлөв, талбар, файлын дугаар, мөнгөн
дүн, ажилтны хэрэглэгчийн нэр шифрлэгдэхгүй. Лог нь хэн юу хийснийг хэлэх бөгөөд хэний ч хариултыг агуулахгүй,
зөвхөн нэмэгдэнэ. Логийг нэг жил, хөндөөгүй ноорогийг 90 хоног хадгална, тохиргоонд өөрчилж болно. Илгээсэн
өргөдөл хадгалагдсаар байна.

Нэг өгөгдлийн сан дээр хэдэн ч хуулбар ажиллуулж болно.

Бүх API `/openapi.json` дээр. `/services`, `/eForms`, `/applications`, `/documents`, `/tasks`,
`/data/statistics`-ээр эхэлсэн нь GovStack-ийн Registration API. Түүний 49 тестээс 43 нь давдаг:
[үлдсэн зургаа нь яагаад давдаггүй вэ](../../docs/GOVSTACK.md#registration).
