# Consent

[Монгол](README.md) · **English**

GovStack's Consent building block. An organisation writes down what it asks people's data
for (an agreement, under a policy), people say yes or no to it, and other systems ask whether
there is consent before they use the data. Every state of all this is kept, chained and
signed, so that an auditor can prove what was agreed to and when. Keys, webhooks and the
common settings are those of every block: [Building blocks](../../docs/BLOCKS.en.md).

## Run it

```sh
createdb consent
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/consent?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
go run . key add -name "Agreements office" -can consent.config,webhooks
go run . key add -name "Citizen portal" -can consent.record
go run .
```

| Permission | What for |
| --- | --- |
| `consent.config` | Policies, agreements, individuals: `/config/…` |
| `consent.record` | What people see, answer and sign: `/service/…` |
| `consent.verify` | Is there consent: `/service/verification/…` |
| `consent.audit` | Histories and their proof: `/audit/…` |
| `webhooks` | Events: `/config/webhook/` or `/webhooks` |

`SIGNATURE_CA_FILE` is a PEM file with the issuers of the certificates people sign with.
Without it, signatures by certificate are refused.

One block is for one organisation, or for several that trust the same administrators: a key
with `consent.config` can change every agreement in it.

## An agreement

```sh
curl https://consent.example.mn/config/data-agreement/ -H "Authorization: Bearer $KEY" \
  -H 'X-ConsentBB-User: B. Officer' -H 'Content-Type: application/json' -d '{"dataAgreement": {
    "version": "1.0", "active": true, "forgettable": true,
    "purpose": "To remind you of your appointments", "lawfulBasis": "consent", "dpia": "DPIA 2026/14",
    "controller": {"name": "City clinic", "url": "https://clinic.example.mn"},
    "dataAttributes": [{"name": "phone", "sensitivity": "personal", "category": "contact"}],
    "policy": {"name": "Privacy policy", "version": "1.0", "url": "https://clinic.example.mn/privacy/1.0"}}}'
```

- `policy` with only an `id` takes one that is there. The agreement keeps the revision of the
  policy it was made with; a policy that changes later does not change it.
- A draft (`"lifecycle": {"name": "Draft"}`) is not shown to people. Only an active agreement
  can be agreed to.
- `DELETE` terminates it: nobody can agree any more, and the consents there are no longer count.
- `X-ConsentBB-User` says which person at the calling system did it. Send it always: without
  it the log knows only the system.

## A person's answer

`POST /service/individual/` turns a person's number in another system into an id of this
block. `X-ConsentBB-IndividualId` carries that id in every request about them.

```sh
curl -X POST "https://consent.example.mn/service/individual/record/data-agreement/1/?revisionId=$SHOWN" \
  -H "Authorization: Bearer $KEY" -H "X-ConsentBB-IndividualId: $PERSON"
```

- `revisionId` is the agreement as the person saw it. If it has changed since, the answer is
  409 and they have to be shown the new one.
- `?optIn=false` keeps a no. `PUT …/consent-record/{id}/` with `"optIn": false` takes a
  consent back, which is always possible.
- The calling system answers for having the right person before it. The block checks that only
  for a signature.

To sign: `POST …/consent-record/draft/` gives a `signature.payload`. The person signs it as a
JWS (PS256, RS256 or ES256) with their certificate in `x5c`, and the draft goes to
`POST …/consent-record/` with `signature` and `verificationJwsHeader` filled in. The block
checks the signature, the certificate's issuer, and that the `serialNumber` in it
(`PNOMN-…`) is the person's `externalId`. It does not ask whether the certificate was revoked.
A signed draft counts once, and not when the person has answered or was forgotten since it
was made: then the answer is 409, and they sign a new one.
A signature on paper goes in as `verificationMethod: "attested"`, for which the calling
system answers.

## Is there consent

`GET /service/verification/consent-records/?dataAgreementId=1&individualId=…` lists only
consents in force: a yes, the person's newest answer, to an agreement that is still active. An
empty list is a no. `GET /service/verification/consent-record/{id}/` gives one record as it is,
and `inForce` in it says whether it counts. Go by that: `optIn` stays a yes after a newer answer
and after the agreement was terminated. `consent-record.changed` announces each change, so that a system can stop
using the data at once.

## Telling people

When an agreement changes, `individuals.notify` lists the people who had agreed to it, at most
500 in an event. The block has no addresses: the system that has them sends the message, with
the [Messaging](../messaging/README.en.md) block for example. It can be turned off for an
agreement (`notifyIndividuals`) and by each person (`/service/individual/notification/`).

## The proof

Each revision has the hash of its text (SHA-256), the hash of the revision before it, and the
block's Ed25519 signature. `GET /audit/verification/` checks them in order, and
`POST /audit/verification/` checks one that somebody was given. Whoever could rewrite the whole
database could cut off the newest revisions unseen, and that is why an auditor keeps two things
elsewhere: the public keys (`/audit/keys/`), and the `head` of the last check, to go on from
next time (`?after=…&chainHash=…`).

`GET /audit/revisions/` filters and sorts every object's history.

## What it keeps

A person's number in another system and their signature are encrypted in the database. In
revisions, events and logs there is only the block's own id for them.
`DELETE /service/individual/record/` forgets a person: their records of agreements marked
`forgettable` are deleted, with the text of the revisions. The hashes stay, so the chain still
holds. If a deleted record came after a consent to an earlier revision that is not
`forgettable`, that consent stays in the history and is taken back, so forgetting never puts
it in force again. Of a signature only the fingerprint of its payload stays, which names
nobody, so that it cannot be given a second time.

The whole API is at `/openapi.json`. It is GovStack's Consent BB API 1.1.0-rc1, and GovStack's
4 tests pass. Hashes are SHA-256 where its text says SHA-1, which is no longer safe.
