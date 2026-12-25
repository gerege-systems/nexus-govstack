# Registries

[Монгол](README.md) · **English**

GovStack's Digital Registries building block. An analyst describes a register (births,
vehicles, benefits) as a database with fields, and publishes it. From then on it has an API
of its own, and other systems and people use as much of it as they were given. Who read what
about whom is kept, and people can see it about themselves. Keys, webhooks and the common
settings are those of every block: [Building blocks](../../docs/BLOCKS.en.md).

## Run it

```sh
createdb registries
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/registries?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
go run . key add -name "Civil registration office" -can registries.manage,registries.data,registries.audit,webhooks
go run . key add -name "City clinic" -can registries.data
go run .
```

| Permission | What for |
| --- | --- |
| `registries.manage` | Make databases, publish them, and rule those that the key made or was given `manage` on: `/v1/databases/…` |
| `registries.data` | Records, as far as the database's grants go: `/data/…` |
| `registries.audit` | The log, its proof, statistics, and who has used a person's data |
| `webhooks` | Events: `record.changed`, `database.published` |

| Setting | What for |
| --- | --- |
| `IDENTITY_URL`, `IDENTITY_KEY` | The [Identity](../identity/README.en.md) block and a key of it with `identity.introspect`, for people to use their own records |
| `REGISTRIES_URL` | This block's own https address, for links that are shared |

Analysts do all of what follows on the block's page as well, which opens as a tab of the
platform: databases, fields, rights, records, import, statistics and the log.

## A register

```sh
curl https://registries.example.mn/v1/databases -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' -d '{
  "code": "births", "name": "Births", "classification": "restricted", "retentionDays": 3650,
  "schema": {"type": "object", "required": ["Name", "Mother"], "properties": {
    "Number": {"type": "string", "primaryKey": true, "readOnly": true, "triggers": [{
      "conditions": [{"logic": "==", "value": ""}],
      "actions": [{"type": "set-value", "value": "B-{year}-{indexNoByCode}"}]}]},
    "Name": {"type": "string", "maxLength": 100},
    "Born": {"type": "string", "format": "date"},
    "Mother": {"type": "string", "personalData": true, "personalDataId": true},
    "Diagnosis": {"type": "string", "secret": true}}}}'
curl -X PUT https://registries.example.mn/v1/databases/births/key -H "Authorization: Bearer $KEY" -d '{}'
curl -X POST https://registries.example.mn/v1/databases/births/publish -H "Authorization: Bearer $KEY" -d '{}'
```

- The second request gives the database an encryption key, which is needed because a field is
  secret. It is shown once: whoever sends it reads the secrets.
- `personalDataId` is the number of the person whom the record is about. `personalData` marks
  what the log has to name when somebody reads it.
- A trigger works when a record is written: it sets a value, adds a prefix or suffix, or
  changes the case, if its conditions hold. JavaScript is not run.
- `link` ties a field to a unique field of another database, and says what happens when that
  record is deleted: `restrict`, `cascade` or `orphan`. A link tells whether a value is there. So
  into a database that you do not manage it needs `data-exists`, with that field in full and no
  filter. It is asked when the version is published, and holds after the grant is withdrawn.
- The schema is read and written as JSON or YAML (`?format=yaml`), so one register's can be the
  start of another.

Publishing makes a version: 1.0, 1.1, and 2.0 when something would break for those who use it.
`GET …/changes` says what breaks beforehand, and publishing then wants `"acceptBreaking": true`.
A field keeps its id when it gets another name, so the same records are read and written
through every version. A field that a newer version marks as personal or secret is so in the
older ones too. A version can be switched off, or deleted with its services.

## Who may do what

Whoever made a database may do everything with it. Everybody else needs a grant:

```sh
curl -X PUT "https://registries.example.mn/v1/databases/births/grants/client:$CLINIC" -H "Authorization: Bearer $KEY" -d '{
  "services": ["data-list", "data-read"], "fields": ["Number", "Name", "Mother"], "masked": ["Mother"],
  "filter": {"field": "Born", "logic": ">=", "value": "2026-01-01"}}'
```

The clinic now finds births from 2026 on, three fields of them, and the mother as `••••01`.
In `services`, `*` stands for all of them, now and later. The database itself (its rights, its
key, its schema) is ruled by whoever was given `manage`, which is not in `*`.
Besides `client:<id of a key>`, a grant can be for:

- `people`: whoever signed in with Identity. With `"own": true`, only the records about themselves.
- `anyone`: also without a key. Only to read, only in a database whose `classification` is
  `open`, and never personal data or secrets. Together they have as many requests a minute as one
  key has, for each open database apart, and so has each link that is shared.

A service can be limited in the same way, hidden or deleted, and more can be made from the
sixteen that a database has (`PUT …/services/{name}`).

## Records

```sh
curl https://registries.example.mn/data/births/1.0/create -H "Authorization: Bearer $KEY" \
  -d '{"write": {"content": {"Name": "Bat", "Born": "2026-12-01", "Mother": "AA00000001"}}}'
curl "https://registries.example.mn/data/births/1.0?search=bat" -H "Authorization: Bearer $KEY"
```

- `latest` stands for the newest version.
- `search` looks for part of a value in every field that the caller sees. With `filter=<field>`
  it is a regular expression for the whole value of that field, as GovStack has it.
- An update that matches several records is refused with 409. `updateEntries` changes them all.
- `validate` says what is wrong with a record and writes nothing. It does not look whether a
  unique value is taken.
- `archive` takes a record out of the lists. It is erased when `retentionDays` have passed.
- `…/openapi.json` under a version describes this one database, with only what the caller may use.

A system says on whose behalf it asks: `X-RegistriesBB-User` and `X-RegistriesBB-UserName`
(the person there), `X-RegistriesBB-Basis` (by what right) and `X-RegistriesBB-Consent` (the
number of the consent). A database can demand the first and the third. They are kept as they were
sent: the block does not ask the Consent block whether the consent is there. Secrets are shown
to who sends the database's key in `X-RegistriesBB-EncryptionKey`.

## A person's own

A service signs the person in with the Identity block, with the scope `registries`, and sends
their token in `X-GovStack-AuthenticationToken` beside its own key. The person then uses what
`people` were granted, and `GET /v1/me/usage` lists who has read their data, when, for whom and
why. A portal that has found out by itself who is there asks `/data/myPersonalDataUsage`, for
which it needs `registries.audit`.

## The log

Every reading, search, change, export and share is in the log, with the values before and after a
change. Lines are chained with a key of the block. `GET /v1/log/verify` checks them, and an
auditor who keeps the `head` of the last check elsewhere (`?after=…&chain=…`) also sees
whether the end was cut off. A key that can only audit sees which fields were changed, not what
was in them.

Erasing a record (`…/records/{id}/erase`) also takes its values out of the log. That it was
there, and who used it, stays, and the chain still holds.

## In and out

- Import: JSON, CSV or XLSX, at most 10 000 records and 10 MB. All of them or none, and
  `dryRun` only checks. The old `.xls` is not read.
- Export: what a list would show, as JSON, CSV or XLSX, at most 50 000 records.
- Files: `POST …/files`, then `{"$documentId": …}` in the record's field. Send both with the
  person's token, or both without it: what one sent, another cannot put in a record.
- A link shows chosen fields of one record without a key, for at most 90 days, if the database
  has `sharing`. Secret fields cannot be shared.
- An automation looks every so often (10 seconds or more) for records for which its conditions
  hold, and sends each to another database here or to an https address, field by field. What
  the other side answers can be written back. After ten failures a record is left alone. It works
  for whoever saved it, and stops when that key is revoked, until another one saves it again.

## What it keeps

Records are kept in PostgreSQL. Secret fields are encrypted with the database's key, and that key,
files and the values in the log with the block's (`BLOCK_SECRET`). Other fields are readable for
whoever has the PostgreSQL database, so protect it and its backups.

The whole API is at `/openapi.json`. The addresses under `/data` and `/database` are GovStack's
Digital Registries API, and 48 of GovStack's 57 scenarios pass:
[why nine do not](../../docs/GOVSTACK.en.md#registries).
