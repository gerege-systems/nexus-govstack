# Registration

[Монгол](README.md) · **English**

GovStack's Registration building block. An analyst puts together a public service, such as a
licence or the registration of a company, without writing code. People apply for it on the
portal, officials process it at their desks, and at the end the applicant has a certificate that
anybody can check. Keys, webhooks and the common settings are those of every block:
[Building blocks](../../docs/BLOCKS.en.md).

## Run it

```sh
createdb registration
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/registration?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export REGISTRATION_ADDRESS=http://localhost:8080
go run . key add -name "Service designers" -can registration.design,registration.manage,registration.people,webhooks
go run . key add -name "Another portal" -can registration.apply
go run . key add -name "Another back office" -can registration.process
go run .
```

| Address | For whom |
| --- | --- |
| `/portal` | Applicants, signed in at the Identity block |
| `/verify` | Anybody who wants to check a certificate |
| `/` | A tab of the platform: the desk of officials and, for administrators, the designer, the overview, statistics, the log and the settings |

| Permission | What for |
| --- | --- |
| `registration.design` | Services, lists to choose from, institutions, connections: `/v1/services`, `/v1/catalogs`, `/v1/institutions`, `/v1/connections` |
| `registration.apply` | Apply on behalf of people: `/v1/my`, `/services`, `/documents` |
| `registration.process` | Process on behalf of officials: `/v1/work`, `/applications`, `/tasks` |
| `registration.manage` | Look into any application, revoke a certificate, try a step again, settings, the log: `/v1/overview`, `/v1/applications`, `/v1/settings`, `/v1/log` |
| `registration.people` | Officials and their groups by SCIM 2.0: `/scim/v2` |
| `registration.statistics` | Counts, which name nobody: `/data/statistics/1.0`, `/v1/statistics` |
| `webhooks` | Events: `application.changed`, `task.created`, `message.created` |

| Setting | What for |
| --- | --- |
| `REGISTRATION_ADDRESS` | The https address by which the block is reached. The sign-in, the QR codes of certificates and payments need it |
| `REGISTRATION_NAME` | What the portal is called. *Services portal*, when it is left out |
| `REGISTRATION_TIME_ZONE` | The time zone of dates and deadlines, such as `Asia/Ulaanbaatar`. UTC, when it is left out |

## Make a service

On the page, choose *Шинэ үйлчилгээ* and put it together. [example.json](web/example.json) is a
whole service, which the page can start from. A service is one JSON document, which can be
exported, kept, and imported at another installation. This is a small one, `dog.json`:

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

- `registrations` are what people are registered for: whom each is mandatory (`mandatory`) or open
  (`optional`) to, `all` or `some`, and its documents, fees and results. An applicant can have several
  at once. What two of them ask for is asked once, and what one gives another does not ask for.
- `when` is a condition: a field compared, a determinant by its id, a formula, or `all`, `any` and `not` of
  others. It can stand on nearly anything: a field, a screen, a document, a fee, a role, a
  line of a certificate.
- `screens` come in the order guide, form, documents, payment, send.
- `roles` process. A `human` one is for groups of people, a `bot` one does an action, such as asking another
  register. Roles can work at the same time, or wait for the others.
- `actions` run when a button is pressed or a field changes: call another system and fill in fields from its
  answer, go to a screen, make a PDF, send a message. A `readOnly` field that one filled in is emptied when
  the applicant changes what it was asked with.
- Formulas know the fields by their ids, `+ - * / %`, comparisons, `AND OR NOT`, and `IF SUM MIN MAX AVG
  MEDIAN COUNT CEILING FLOOR ROUND CONCAT CONCAT_WS LEN REPLACE UPPER_CASE LOWER_CASE CONTAINS EMPTY TODAY
  YEAR AGE DAYS ADD_DAYS ADD_MONTHS ADD_YEARS`.
- Texts can be in several languages: `{"en": "Name", "mn": "Нэр"}`.

A draft with a mistake in it is saved and not published: `POST /v1/check` lists the mistakes. `POST
/v1/services/{key}/trial` begins an application that nobody else sees, to try it out from the
form to the certificate. A published version does not change. Applications finish by the version
that they began with.

## Apply

The block has a portal of its own. It signs people in at the [Identity](../identity/README.en.md) block or any
other OpenID Connect provider that takes `private_key_jwt`: register the `redirectUri` and the
`publicKey` that `GET /v1/settings` shows there, and write the issuer and the client's id on the
settings page. Drafts are saved as they are filled in. One person can make 240 requests a minute there.

A field with a `claim` has there what the sign-in says, and nobody types it. When it is required and
did not come, because the person did not agree to share it, they are asked to sign in again. So give
a `claim` only to what the provider can give: eidmongolia.mn has `name`, `given_name`, `family_name`,
`birthdate` and `gender`. What people may change begins with `"default": "applicant.email"` instead.

Another portal does the same through the API, and answers for having the right person:

```sh
curl https://registration.example.mn/v1/my/applications -H "Authorization: Bearer $PORTAL" -H 'X-RegistrationBB-User: dorj' \
  -d '{"service": "dog-licence"}'
curl -X PATCH https://registration.example.mn/v1/my/applications/$APPLICATION -H "Authorization: Bearer $PORTAL" -H 'X-RegistrationBB-User: dorj' \
  -d '{"values": {"dog": "Rex", "weight": 12}}'
curl https://registration.example.mn/v1/my/applications/$APPLICATION/send -H "Authorization: Bearer $PORTAL" -H 'X-RegistrationBB-User: dorj' \
  -d '{"confirmed": true}'
```

An answer says what is still missing, what is to be paid and which screens there are. Sending is
refused as long as something is missing. A table has at most 500 rows.

## Process

Each official sees the tasks of their groups, and of each application only what the registrations
of their role ask for. They approve, reject, or send back with marks on what is wrong, and write to
the applicant. A corrected application goes back to the roles that had it, and also to those that it went
past before and that it concerns now. What they change in the applicant's answers is marked. The page does all of it, and so can
another back office:

```sh
curl https://registration.example.mn/v1/work/tasks -H "Authorization: Bearer $OFFICE" -H 'X-RegistrationBB-User: bat'
curl https://registration.example.mn/v1/work/tasks/$TASK/decision -H "Authorization: Bearer $OFFICE" -H 'X-RegistrationBB-User: bat' \
  -d '{"decision": "approved"}'
```

With the header a system says which official it asks for, and gets only what has a task of their groups:
also from GovStack's `/applications` and `/tasks`. Without it, it processes for all.

When the role that `gives` a result approves, the certificate is numbered, made from its template
as a PDF, and handed over. While a fee is due it waits, as it was made, and is handed over when the
fee is paid. The QR code on it leads to `/verify`, which says whether it is valid,
and shows the file's SHA-256 and nothing personal. A `signed` result waits until the official
has uploaded the signed file.

## Fees, notices and other systems

- Other systems are called through a *connection*: an https address with the headers that carry
  its key. The key is kept encrypted and never shown. A bot's call that fails is made again,
  with the same `Idempotency-Key`.
- A payment system is a connection with, on the settings page, where an invoice is asked for and
  what its answer looks like. The block asks it whether an invoice was paid, and never takes
  anybody's word for it. Fees of several registrations are one sum, kept apart by registration.
- Without a payment system a fee is paid at the desk of a role with `cash`.
- With a connection to the [Messaging](../messaging/README.en.md) block, applicants get an email or SMS
  that something happened. What it was they read after signing in.

## What it keeps

Answers, documents, messages, notes and officials' names and addresses are encrypted with the
block's key (`BLOCK_SECRET`). Applicants are found by a keyed fingerprint. The state of an application,
the ids of fields and files, amounts and officials' user names are not encrypted. The log says who
did what, has nobody's answers, and can only be added to. It is kept for a year, and drafts that nobody touches for
90 days, unless the settings say otherwise. Sent applications are kept.

Any number of copies can run on one database.

The whole API is at `/openapi.json`. The addresses under `/services`, `/eForms`, `/applications`,
`/documents`, `/tasks` and `/data/statistics` are GovStack's Registration API. 43 of its 49 scenarios pass:
[why not the other six](../../docs/GOVSTACK.en.md#registration).
