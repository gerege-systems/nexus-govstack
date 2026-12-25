# E-Signature

[Монгол](README.md) · **English**

GovStack's E-Signature building block, on the national electronic identity (eidmongolia.mn).
Other systems have a PDF or a hash signed by a person, and check signatures. The person signs
with the PIN of the e-ID application on their phone: the key is there, and neither it nor the PIN
ever reaches this block. Keys, webhooks and the common settings are those of every block:
[Building blocks](../../docs/BLOCKS.en.md).

## Run it

Without a registration at eidmongolia.mn it can be tried with made-up people:

```sh
createdb esignature
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/esignature?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export ENVIRONMENT=development ESIGNATURE_PROVIDER=test
go run . key add -name "City hall" -can esignature.sign,esignature.verify
go run .
```

Any number of 6 to 14 digits is then a person, who signs after two seconds. The signatures are
real ones, under an authority that is made anew at each start and is worth nothing. The block does
not start so when `ENVIRONMENT` is anything but `test` or `development`.

| Setting | What it is |
| --- | --- |
| `EID_RP_UUID`, `EID_RP_NAME`, `EID_RP_SECRET` | The registration at eidmongolia.mn. Needed, except with the test provider |
| `EID_CLIENT_CERT_FILE`, `EID_CLIENT_KEY_FILE` | The certificate for mutual TLS with eidmongolia.mn. With it, TLS is always 1.3 |
| `EID_BASE_URL` | Another address of eidmongolia.mn, for its test environment |
| `ESIGNATURE_TSA_URL` | Another time stamp authority under the national root |
| `ESIGNATURE_KEEP_DAYS` | After how many days a signed document is deleted. 30 |
| `IDENTITY_URL`, `IDENTITY_KEY` | The [Identity block](../identity/README.en.md) and a key of it with `identity.introspect`. Without them nobody can register a certificate or sign once |
| `MESSAGING_URL`, `MESSAGING_KEY` | The [Messaging block](../messaging/README.en.md) and a key that sends. Without them nobody is notified |

| Permission | What for |
| --- | --- |
| `esignature.sign` | Have people sign, and collect what they signed |
| `esignature.certificates` | A person's certificates and history, with the person's token |
| `esignature.verify` | Check signatures |
| `esignature.audit` | The whole log, proofs, and whether the log was changed |
| `webhooks` | Events: `/webhooks` |

Put the block behind a proxy that limits requests by address: the page at
`/v1/sign/interactivePseudonym` is open to everybody. For each system it takes as many requests a
minute as a key does (`BLOCK_RATE_PER_MINUTE`), and they are not taken from the system's own.

## Sign a PDF

```sh
curl https://esignature.example.mn/v1/documents -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{"individualId": "…", "title": "Lease",
    "document": "JVBERi0xLjcK…", "reason": "I agree"}'
```

- The phone shows your system's name and the title. Show the `verificationCode` of
  `GET /v1/documents/{id}`: the person compares it with the phone. When the person is not
  registered here, the phone asks twice: which certificate, and then the PIN.
- `signature.signed` or `signature.not_signed` is announced when it is over. The signed PDF is at
  `/v1/documents/{id}/file`, a PAdES signature with a time stamp and the proof that the certificate
  was good, so it can be checked years later in any PDF reader that trusts the national root.
- For several signers, send the signed PDF again with the next person.
- Once a person has signed they are not asked again. When the time stamp authority does not
  answer, the block tries for a day.
- A person who did not sign five requests is left alone for ten minutes, whoever asks.

`POST /v1/documents/verify` checks every signature in a PDF: who, when, and what is wrong.
`indeterminate` means that something could not be found out, or that the document was changed
after the signature in a way that the check cannot judge. Take only `valid` as signed.

## Sign by a pseudonym

This is GovStack's API, spelled as there. A person registers once, under a name of their choosing:

1. The service signs them in at the Identity block with the scope `openid esignature`.
2. `POST /v1/cert/create` with the access token in `X-GovStack-AuthenticationToken` and a
   `pseudonym`. The person chooses the certificate on the phone. With another `pseudonym` later
   the person has that one instead, and nobody else gets the one they gave up.

From then on no sign-in is needed. `GET /v1/token/pseodonym/{pseudonym}` gives a token, and
`POST /v1/sign/pseudonym` with it in `X-Pseodonym-Token` has the hash signed. Without the token
the answer sends the browser to a page of this block, on which the person writes the pseudonym;
afterwards it goes back to the service with `signatureId`, `nonce` and `state`. Register the
address first, at `/v1/callbacks`. `GET /v1/sign/response/{signatureId}` gives the signature, the
certificate and the time stamp, and `POST /v1/signatures/verify` checks them.

`POST /v1/sign/onetime` has somebody sign who has registered nothing: the Identity block's token
says who. It answers when they have signed.

The signature is the bare one, for a library to put into XAdES, CAdES, JWS or ASiC. For PDFs use
`/v1/documents`, which makes the whole document.

`PATCH /v1/cert/{certificateId}` suspends or revokes a certificate in this block, which then
has nothing signed with it, whoever asks. To end it everywhere, the person does so in the e-ID
application, and this block learns of it at the next signature.

## The log

Every signature, refusal and change of a certificate is a line of the log. A line's hash covers the
line before it, and the block signs it, so a line cannot be changed or taken out unnoticed, not
even by whoever runs the database.

- `GET /v1/audit/log`: a person's own with their token, everybody's with `esignature.audit`.
- `GET /v1/audit/proof/{signatureId}`: one line with what anybody needs to check it.
- `GET /v1/audit/chain`: whether the log is whole. Keep the `head` it gives somewhere else and send
  it the next time: only so does a cut-off end show.

National numbers, titles, documents, certificates and addresses are encrypted in the database. The
document goes after `ESIGNATURE_KEEP_DAYS`, and the log stays.

The whole API is at `/openapi.json`. What of GovStack's specification is not here:
[requirement by requirement](../../docs/GOVSTACK.en.md#e-signature).
