# Messaging

**Монгол** · [English](README.en.md)

GovStack-ийн Messaging building block. Өөр систем хүнд хүргэх мессежээ үүнд өгнө. Блок
дараалалд оруулж, илгээж, хүрээгүй бол дахин оролдож, юу болсныг мэдээлнэ. Имэйлийг мэйл
сервер (SMTP), SMS-ийг Gerege API Gateway-ээр илгээнэ. Түлхүүр, webhook, нийтлэг тохиргоо нь
бүх блокт ижил: [Building block-ууд](../../docs/BLOCKS.md).

## Ажиллуулах

```sh
createdb messaging
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/messaging?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export SMTP_URL='smtp://user:password@mail.example.mn:587' MAIL_FROM='Nexus <no-reply@example.mn>'
go run . key add -name "Татварын систем" -can messages.send,messages.read,webhooks
go run .
```

| Хувьсагч | Юу |
| --- | --- |
| `SMTP_URL` | STARTTLS-тэй `smtp://`, эсвэл `smtps://`. Байхгүй бол имэйл илгээхгүй. `?tls=off` зөвхөн нэг машин дээрх мэйл серверт |
| `MAIL_FROM` | Бүх имэйлийн илгээгч хаяг. Илгээгчийн нэр, хариу авах хаяг нь дэргэд нь бичигдэнэ |
| `EMAIL_PER_SECOND`, `SMS_PER_SECOND` | Блокийн нэг хувь секундэд хэдийг илгээх вэ, анхдагч нь 10 |
| `SMS_API_KEY`, `SMS_URL` | Gateway-ийн түлхүүр, өөр бол хаяг нь. Түлхүүргүй бол SMS илгээхгүй |
| `RETRY_MINUTES` | Оролдлого хоорондын минут, анхдагч нь `1,5,30,120,360,1440`. Сүүлийнх нь бүтэхгүй бол илгээгдээгүйд тооцно |

Мэйл сервер TLS 1.3 дэмжсэн байна. Хуучныг `OUTBOUND_TLS_MIN_VERSION=1.2`-оор зөвшөөрнө.

## Мессеж илгээх

```sh
curl https://messaging.example.mn/v1/messages -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{
    "transaction_id": "tax-2026-000123",
    "channel": "email",
    "content": {"title": "Таны хүсэлт", "body": "Хүсэлт тань шийдэгдлээ."},
    "recipients": [{"address": "citizen@example.mn"}]
  }'
```

- `transaction_id` нь дуудаж байгаа системийн өөрийн дугаар. Нэг хүсэлтийг дахин илгээхэд
  аюулгүй: ижил хариу ирнэ, хоёр дахь мессеж явахгүй. Ижил дугаартай өөр мессежийг авахгүй.
- `"type": "emergency"` нь хүлээж байгаа бүхний өмнө явна. Бусад нь ирсэн дарааллаараа.
- `send_at` хойшлуулна, `repeat` (`every_minutes`, `until`) давтан илгээнэ.
- Олон хүлээн авагчтай бол хүн бүрд тусдаа мессеж очих тул бусдын хаяг харагдахгүй. Нэг хүлээн
  авагчид хуулбар (`cc`, `bcc`) нийт 100 хүртэл, нэг хүсэлтэд хуулбартайгаа 5000 хүртэл хаяг байна.
- `GET /v1/messages/{id}` хэд нь хуваарьт байгаа, явж байгаа, хойшилсон, буцсан, илгээгдээгүй,
  хүрснийг хэлнэ. `POST …/cancel` хуваарьт үлдсэнийг зогсооно, `POST …/resend` илгээгдээгүйг
  дахин оролдоно.
- Webhook: `message.delivered`, `message.bounced`, `message.not_sent`, `message.reply`.

«Delivered» гэдэг нь мэйл сервер эсвэл SMS gateway мессежийг хүлээж авсныг хэлнэ. Цаашдын мэйл
сервер буцааж болох бөгөөд түүнийг блок мэдэхгүй.

Бүтэн API нь `/openapi.json`-д бий. GovStack-ийн өөрийн API (`/send/email/single`,
`/send/email/batch`, `/status/email`, `/callback/email`) мөн байгаа, түүний 33 тест бүгд давсан.
Блокийн өмнө nginx тавибал `api_key` толгойд нь `underscores_in_headers on` хэрэгтэй.

## Юу хадгалдаг вэ

Хаяг, агуулга өгөгдлийн санд шифрлэгдсэн байна. Мессеж хүрсэн эсвэл буцсан даруйд устана.
Илгээж чадаагүйг дахин илгээх боломжтой байлгахын тулд 7 хоног хадгална. Аудитад хаягийн оронд
хурууны хээ (fingerprint) бичигдэнэ. Төлөвийг 90 хоног, webhook-ийн үйл явдлыг 30 хоног
шифрлэж хадгална.
