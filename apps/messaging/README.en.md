# Messaging

[Монгол](README.md) · **English**

GovStack's Messaging building block. Another system hands it a message for a person; it
queues, sends, retries and reports what became of it. It sends email through a mail relay
(SMTP) and SMS through the Gerege API Gateway. Keys, webhooks and the common settings are
those of every block: [Building blocks](../../docs/BLOCKS.en.md).

## Run it

```sh
createdb messaging
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/messaging?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export SMTP_URL='smtp://user:password@mail.example.mn:587' MAIL_FROM='Nexus <no-reply@example.mn>'
go run . key add -name "Tax system" -can messages.send,messages.read,webhooks
go run .
```

| Variable | What |
| --- | --- |
| `SMTP_URL` | `smtp://` with STARTTLS or `smtps://`. Without it there is no email. `?tls=off` is only for a relay on the same machine |
| `MAIL_FROM` | The address every email comes from. A sender's own name and reply address go beside it |
| `EMAIL_PER_SECOND`, `SMS_PER_SECOND` | How fast one copy of the block may send; 10 by default |
| `SMS_API_KEY`, `SMS_URL` | The gateway's key, and its address if another. Without the key there is no SMS |
| `RETRY_MINUTES` | Minutes between attempts, `1,5,30,120,360,1440` by default. After the last the message is not sent |

A relay must speak TLS 1.3; `OUTBOUND_TLS_MIN_VERSION=1.2` allows an older one.

## Send a message

```sh
curl https://messaging.example.mn/v1/messages -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{
    "transaction_id": "tax-2026-000123",
    "channel": "email",
    "content": {"title": "Your request", "body": "It has been decided."},
    "recipients": [{"address": "citizen@example.mn"}]
  }'
```

- `transaction_id` is the caller's own id. Sending the same request again is safe: it gets
  the same answer and no second message. The same id with another message is refused.
- `"type": "emergency"` goes before everything that waits. The rest goes in the order it came.
- `send_at` puts it off, and `repeat` (`every_minutes`, `until`) sends it again and again.
- With many recipients each gets a message of their own and sees nobody else's address.
  Copies (`cc`, `bcc`) are at most 100 for one recipient, and a request has at most 5000
  addresses with them.
- `GET /v1/messages/{id}` says how many are scheduled, processing, deferred, bounced, not
  sent and delivered. `POST …/cancel` stops what is still scheduled, and `POST …/resend`
  tries the unsent again.
- Webhooks: `message.delivered`, `message.bounced`, `message.not_sent`, `message.reply`.

“Delivered” means that the mail relay or the SMS gateway took the message. A mail server
further on can still return it, and the block does not see that.

The whole API is at `/openapi.json`. GovStack's own (`/send/email/single`,
`/send/email/batch`, `/status/email`, `/callback/email`) is there too, and its 33 tests pass.
In front of the block, nginx needs `underscores_in_headers on` for its `api_key` header.

## What it keeps

Addresses and texts are encrypted in the database and erased when the message has arrived or
was refused; a message that could not be sent keeps them for 7 days, so that it can be sent
again. The audit log has a fingerprint in place of the address. The status is kept for 90
days, and events in webhooks for 30, encrypted.
