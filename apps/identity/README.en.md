# Identity

[Монгол](README.md) · **English**

GovStack's Identity building block, on the national electronic identity (eidmongolia.mn).
People sign in to services with the e-ID application on their phone and decide what each
service gets. Systems ask whether something is true of a person, such as an age, and get yes or
no. The PIN is typed only on the phone and never reaches this block. Keys, webhooks and the
common settings are those of every block: [Building blocks](../../docs/BLOCKS.en.md).

## Run it

Without a registration at eidmongolia.mn it can be tried with two made-up people:

```sh
createdb identity
export DATABASE_URL='postgres://postgres:postgrespassword@localhost:5432/identity?sslmode=disable'
export BLOCK_SECRET=$(openssl rand -hex 32)
export IDENTITY_ISSUER=http://localhost:8090 ENVIRONMENT=development IDENTITY_PROVIDER=test
go run . key add -name "Clinic" -can identity.clients,identity.verify
go run .
```

The people are `05a5eecd-8b70-480d-9662-b2e63e4bafdb` and `100000000001`, and they approve
after two seconds. The block does not start with them when `ENVIRONMENT` is anything but `test`
or `development`.

| Setting | What it is |
| --- | --- |
| `IDENTITY_ISSUER` | The block's own https address, without a path. Needed |
| `EID_RP_UUID`, `EID_RP_NAME`, `EID_RP_SECRET` | The registration at eidmongolia.mn. Needed, except with the test provider |
| `EID_CLIENT_CERT_FILE`, `EID_CLIENT_KEY_FILE` | The certificate for mutual TLS with eidmongolia.mn. With it, TLS is always 1.3 |
| `EID_BASE_URL` | Another address of eidmongolia.mn, for its test environment |
| `EID_REVOCATION` | `hard-fail` (the default) approves nobody while `ocsp.eidmongolia.mn` gives no answer, `soft-fail` does |
| `IDENTITY_WALLET_LINK` | What a QR code for another wallet starts with. Without it the page offers no other wallet |
| `IDENTITY_MESSAGING_URL`, `IDENTITY_MESSAGING_KEY`, `IDENTITY_MAIL_DOMAIN` | The [Messaging block](../messaging/README.en.md), a key of it with `messages.send`, and the domain where people have a mailbox by their Gerege ID. Without the three nobody is written to |

| Permission | What for |
| --- | --- |
| `identity.clients` | Register services that people sign in to: `/client-mgmt/…` |
| `identity.verify` | Ask a person to prove who they are: `/verifications` |
| `identity.link` | Virtual ids, aliases, external identities and the history of a person who is there |
| `identity.introspect` | For the platform's other blocks: whose access token this is, at `/oauth/introspect` |
| `identity.manage` | Disable an identity: `/administration/status` |
| `identity.audit` | Read an identity's history for a case: `/administration/history` |
| `webhooks` | Events: `/webhooks` |

Put the block behind a proxy that limits requests by address: `/authorize` and
`/linked-authorization/…` are open to everybody.

## Sign-in to a service

The block is an OpenID Connect provider, and `/.well-known/openid-configuration` says all a
library needs. A service is registered with its public key, and proves itself with a JWT it
signs (`private_key_jwt`), so there is no shared secret. Software that knows no keys, as GitLab
and Nextcloud, is registered with a random `clientSecret` (43 characters or more) in place of
`publicKey` and `"clientAuthMethods": ["client_secret_basic", "client_secret_post"]`. It has to use
PKCE, and gets `/oidc/userinfo` as plain JSON. The block keeps only the secret's hash:

```sh
curl https://identity.example.mn/client-mgmt/oidc-client -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{"requestTime": "2026-12-22T09:00:00Z", "request": {
    "clientId": "clinic", "clientName": "City clinic", "relyingPartyId": "clinic",
    "logoUri": "https://clinic.example.mn/logo.png", "redirectUris": ["https://clinic.example.mn/callback"],
    "publicKey": {"kty": "RSA", "e": "AQAB", "n": "…"}, "userClaims": ["name", "birthdate"],
    "authContextRefs": ["idbb:acr:linked-wallet-static-code"],
    "grantTypes": ["authorization_code"], "clientAuthMethods": ["private_key_jwt"]}}'
```

- GovStack's endpoints answer 200 and name what was wrong in `errors`.
- The button and the dialog are e-ID Mongolia's own, the same as the platform's (`page/eid-login.js`). The person scans
  a QR code, types a register number, or, on the phone itself, goes to the application and comes back to
  `/auth/eid/callback`. The registration at eidmongolia.mn has to list this block's address for that; without it a
  phone shows the QR code too. Then the person sees what the
  service asks for. What it marks as essential comes with the sign-in; the rest can be left out.
- `sub` is the person as this relying party knows them. Services with the same `relyingPartyId`
  get the same one, others another, so two organisations cannot join their data by it.
- `/oidc/userinfo` is a JWT signed by the block and encrypted to the service's key.
- eidmongolia.mn gives `name`, `given_name`, `family_name`, `birthdate` and `gender`. The
  register number is not given: GovStack's list of claims has none.
- With the scope `esignature` the person also lets the [E-Signature block](../esignature/README.en.md)
  learn their national number from the token. With `registries` they let
  the [Registries block](../registries/README.en.md) learn it, to use their own records. The page
  says so, and the history keeps who learned it.
- The block's bare address shows a page that says how signing in works, for somebody who typed it.
  In the platform's frame the same address is the block's administration.
- In a browser where somebody has signed in, the next service does not ask their phone again: the
  block remembers them for eight hours, or until the browser is closed. What a service gets is asked
  the first time only; the scopes `esignature` and `registries` are asked every time. `prompt=login`
  and `max_age` ask the phone again, and `prompt=none` says whether it can go without a question.
- `/oidc/logout` ends that (`id_token_hint`, `post_logout_redirect_uri`). The address to go back to is
  on the site of one of the service's `redirectUris`. Without `id_token_hint` it asks first.
- A service registered with `backchannelLogoutUri` is told when the person signs out, wherever they did it
  (OpenID Connect Back-Channel Logout 1.0): it gets a `logout_token` with the `sid` of its ID token, and is told again for
  two hours if it does not answer. The address is on the site of one of its `redirectUris`. A service without
  it is signed out of by itself. A sign-in here that just runs out after eight hours signs nobody out of a service.
- A service says how sure the sign-in has to be with `acr_values`: `low`, `substantial` or `high`, the three levels of eIDAS.
  `acr` in the ID token is then the level that was proven, and `amr` says by what. Without one of the three it is `high`,
  and `acr` is GovStack's class. `acr_values` comes through the person's browser, so a service gets less than
  `high` only when its `authContextRefs` has the weaker level. It has to look at `acr` if it asks for different levels. e-ID Mongolia is `high`.
- `individual_id`, the civil number, is only for a service registered with a key that has
  `identity.introspect` too, and the person agrees to it. The platform itself signs people in here with
  it, to find the account they already have.
- `gerege_id`, the number in the Gerege register that e-ID Mongolia gives with a person, takes the same.
  Not everybody has one.

A wallet application can take part too, with GovStack's `/linked-authorization/…`. With
eidmongolia.mn its one challenge is `WLA`: the person is asked by the e-ID application, and a PIN
that a wallet sends is not taken.

## A person's own page

At `/me` a person signs in to the block itself. They see the browsers they are signed in in and sign out of them, see
what they agreed to give which service and take it back, and read the last lines of their history. They can close their access:
then nobody signs in anywhere as them, and no system is told anything about them, until they sign in to this page with their e-ID and open it.
A sign-in from a browser that is new for the person is written to their mailbox, `<Gerege ID>@IDENTITY_MAIL_DOMAIN`.
The page keeps what the browser calls itself, and no address of it.

Within ten minutes of a sign-in with the e-ID they can add other ways to sign in, and are written to about it:

| Way | Level | At a service |
| --- | --- | --- |
| e-ID | `high` | Every one |
| Passkey | `substantial` | Registered with `substantial` or `low` in `authContextRefs`, and asking for it in `acr_values` |
| Registration number and the code of an authenticator application | `low` | Registered with `low`, and asking for it |

Until the last of them is removed the block keeps, encrypted, what the provider said of the person: such a sign-in asks the provider nothing.
It works for 90 days after the last sign-in with the e-ID, so a revoked e-ID is noticed no later. Twenty wrong codes in a row
stop the authenticator until the next one.

## Is it true

```sh
curl https://identity.example.mn/verifications -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' -d '{"individualId": "…", "purpose": "Sale of tobacco",
    "checks": [{"attribute": "age", "atLeast": 21}]}'
```

The person's phone shows who asks and why. `GET /verifications/{id}` then says `approved` and
`"answers": [true]`, never the date of birth; `null` is an attribute the provider does not have.
Show the `verificationCode`, which the person compares with the phone. Without `individualId` the
answer has `qrLink` to show as a QR code. Nobody is told whether a number is registered: for one
that is not, the request just waits until it runs out. A number or alias that was asked five times
in ten minutes without an approval gets 429, whether it is registered or not. The person is then
not asked by their other names either, and those requests just wait too.

For ten minutes after an approval, a key with `identity.link` can act for the person who is
there, under `/verifications/{id}/`:

- `virtual-ids`: a number to give instead of the national one, which can be revoked.
- `aliases`: a phone number, email address or document to be found by. It belongs to one person.
- `external-identities`: an account elsewhere, with its assurance. `weaker` marks one that is
  less sure than the national identity. It is never a way to sign in here.
- `history`: what the identity was used for.

## When an identity changes

`identity.created`, `identity.updated`, `identity.disabled` and `identity.enabled` go to the
systems that know the person, and to nobody else. An event has only an id; `/identity-events/{id}`
says whom it is about, by the name the caller knows them by, and which attributes changed, without
their values. An update is seen when the person next approves something: eidmongolia.mn does not
announce changes.

An identity is disabled with the decision it follows as `evidence`. From then on nobody is
verified by it, and its tokens stop working.

## What it keeps

National numbers, virtual ids, aliases and attributes are encrypted in the database. Attributes
stay until the token and the browser's sign-in end, eight hours at most. What a person agreed to for
which service is kept. The history of an identity is append-only,
and reading it for a case is itself in it.

The whole API is at `/openapi.json`. GovStack's tests, and what of its specification is not here:
[requirement by requirement](../../docs/GOVSTACK.en.md#identity).
