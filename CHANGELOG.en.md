# Changelog

[Монгол](CHANGELOG.md) · **English**

What changes for people who run the platform or call its API. Versions follow
[semantic versioning](https://semver.org).

## [Unreleased]

- Many platforms run from one image: `BRAND_NAME` is what one is called and `PLATFORM_PLACES` the parts of the web it shows, and `DOCS_URL` adds a menu item for its documents. The language button is at the top right of every page.
- **Changed:** registering apps and taking trial keys, and their API (`/api/v1/oauth-clients`,
  `/api/v1/sandbox-keys`), are only on a platform with `developer` in `PLATFORM_PLACES`. Apps that were
  registered before keep working.
- The page of apps is two: *Blocks* (`/blocks`) and *Apps* (`/apps`). A block says so with the new `block` of its manifest.
- The platform has the sign of Nexus and its favicon. Every design, block and sign-in page is in one typeface, Manrope.
- The platform's design can be changed: bold, and soft, after docs.nexus.gerege.net. An administrator sets the platform's with
  `brand.look` (`BRAND_LOOK`), a person their own in Settings → General. The tabs of the blocks follow.
- The portal of the Registration block takes a name of its own from `REGISTRATION_NAME`.
- The Identity block has a page for the person, `/me`: the browsers they are signed in in, what they agreed to and their history. They
  end any of it there, or close their access altogether. A sign-in from a new browser is written to their mailbox
  (`IDENTITY_MESSAGING_URL`, `IDENTITY_MESSAGING_KEY`, `IDENTITY_MAIL_DOMAIN`). There they can also add a passkey (level `substantial`) or an authenticator application (`low`), for the
  services that take those levels; the others take the e-ID alone, as before. Two migrations, which the previous release works with.
- Signing out of the Identity block signs out of the services too: a service registered with `backchannelLogoutUri` is
  told by the block (OpenID Connect Back-Channel Logout). The platform listens at
  `/api/v1/auth/sso/backchannel-logout`. One migration in each, which the previous release works with.
- A service says how sure a sign-in at the Identity block has to be with `acr_values` (`low`, `substantial`, `high`), and
  learns it from `acr` and `amr`. For one that says nothing, nothing changes.
- The Identity block gives `gerege_id`, the Gerege ID that e-ID Mongolia says, to a service registered with a key that has
  `identity.introspect`, when the person agrees. One migration: open sign-ins end, and people use their phone once more.
- The Identity block is a single sign-on now: a browser in which somebody has signed in by phone is not asked again
  by the next service for eight hours, and `/oidc/logout` ends that. Software such as GitLab and Nextcloud connects
  with a `clientSecret`. One migration.
- The Identity block signs people in with the same page as the platform: e-ID Mongolia's button and dialog, the register
  number, and the application on the same phone. A platform that signs people in only there has a front page with one button.
  On a phone, the tab that the application opens finishes the sign-in. After signing out, `/oidc/logout` sends
  people back to the service.
- Signing out of the portal signs out at the sign-in provider too (`end_session_endpoint`), and comes back.
- The platform itself can sign people in through the Identity block: `SSO_CLIENT_ISSUER`, `SSO_CLIENT_ID`,
  `SSO_CLIENT_SECRET`, `SSO_CLIENT_EID=true`. Accounts opened by e-ID, and what they may do, stay. Should the block
  be down, `SSO_CLIENT_LOCAL_LOGIN=true` opens the platform's own sign-in again.
- The platform, the applicants' portal and the blocks have one look: one blue, the typefaces
  Montserrat and Fira Sans, light and dark. The colours are in `web/src/styles.css` and
  `backend/pkg/blocksdk/look`.
- The platform's menu is at the top of the page, with the apps that open in a tab.
- The portal opens on a home page, `/portal`, with a search, the applications of the person
  signed in, and the services. All of the services are at `/portal#/services`.
- The menus of Registration and Workflow are shorter: what is set up once is under Тохиргоо.
- Every block serves the files of its look from `/look/`. A proxy that lets only some
  addresses through has to let this one through.
- Workflow runs more of BPMN: business rule tasks, event sub-processes, transactions, compensation,
  loops by a condition, and the events conditional, link and escalation.
- Digital Registries gives rights to people, groups, the staff of a system and roles, and can ask
  the Consent block each time (`CONSENT_URL`, `CONSENT_KEY`). It relates records many to many, deletes many at
  once, shares links for some people only and with a QR code, and runs JavaScript in triggers where
  `REGISTRIES_SCRIPTS=1`. One migration, which the previous release works with: it lets nobody in by
  the new kinds of rights and links.

Faults that a review of the platform and every block found, put right. Please
read this before upgrading; the lines marked **check** need something from the
people who run it.

**Platform**

- Linking or removing a way of signing in (e-ID, Google and the others) needs a
  sign-in of the last 10 minutes, made with the account's passkey, e-ID or
  authenticator app when it has one.
- An account opened through `SSO_ISSUER` gets the address only if the provider
  says it verified it (`email_verified`). **Check** that yours sends it: without it
  new people have an address ending in `@identity.invalid`, and the Registration
  block does not know an official by it.
- Signing out everywhere, a withdrawn consent and a suspended workspace also end
  OAuth codes that were not exchanged yet.
- A founder who deletes a suspended team, and takes that back, no longer reopens
  it. Administrators can suspend a team that is being deleted.
- In teams founded from now on an app's permissions are given when it is installed,
  as the app says. Teams that exist keep what they have.
- A permission belongs to one app, and the platform's own to none. **Check** a
  registry of your own: a catalogue where two apps declare the same one is refused.
- **Check** `SELECT app_id, slug FROM platform.packages WHERE slug LIKE '%-tenant'`: a
  package with such a slug leaves the store until it has another.
- One address may have 100 requests waiting for their body, and post 300 sign-outs a
  minute from other sites.
- Migrations: two in the platform, one each in Identity, E-Signature and Consent. They
  are applied as usual, and the previous release works with them, so going back needs only
  the older image.

**Registration**

- A certificate is handed over once every fee is paid, dated from the approval.
- An application that was sent back goes to the roles that it concerns after the
  correction, too.
- At the block's own portal nobody types what comes from the sign-in. **Check**
  services that require such a field: eidmongolia.mn gives no e-mail or phone, so
  give those a default (`applicant.email`) instead of a claim, and publish again.
- Applicants give only the documents that they are asked for. Tables have at most
  500 rows, a scan 13 megapixels, and a person 240 requests a minute.
- `/applications` with `X-RegistrationBB-User` shows what that operator's groups have
  a task of. A key's `/v1/statistics` names no officials.

**Digital Registries**

- `*` in a grant is every service, and not `manage`. **Check** systems that manage a
  database with `*` alone: they need `manage` as well.
- An automation stops when the key that saved it is revoked: save it again.
- A field that was marked personal or secret is so in the older versions too, and
  what is in a masked group cannot be searched.
- A file that a person sent is theirs until a record has it. A portal sends the
  person's token both when it uploads and when it writes, or neither time.
- The log keeps only the host that an automation sends to. **Check** addresses with
  a token in them: what was logged before stays, so change those tokens.
- A database is not made with a person's token.
- A new link to another's database needs `data-exists` there without a filter and
  with the field shown.

**Workflow**

- One value, timer or job that fails no longer holds up the other processes. A date
  after the year 9999 stops only its instance.
- A regular expression ends after a second, and a script makes texts of at most 4 MB.
- Processes that start each other by signals or messages end after 50.

**Messaging**

- A repeat is at most five years, a message has at most 100 copies, and copies count
  in the 5000 recipients.
- A redirect of the SMS gateway is not followed. **Check** that `SMS_URL` is the
  gateway's own address.

**Consent**

- `GET /service/verification/consent-record/{id}/` has `inForce`. **Check**
  systems that read `optIn` there: only `inForce` says whether the consent counts.
- Forgetting a person takes back an older consent that would count again.
- A consent signed before the person's last answer is refused, and a shared revision
  is checked in every field.

**Identity and E-Signature**

- Five asks in ten minutes are counted before the phone rings, and starting over
  does not begin them anew.
- A `code_verifier` for a code that was asked for without a `code_challenge` is refused.
- A certificate that its owner suspended or revoked in the block signs nothing there.
- The signing page has a limit of its own, and nobody gets a pseudonym that somebody
  else gave up.

## [0.1.0] - 2026-12-25

The first open source version, under Apache 2.0.

- API timestamps are ISO 8601 in UTC.
- A JSON body that is not valid UTF-8 is refused.
- `POST /api/v1/admin/users/search` replaces `GET /api/v1/admin/users?q=`.
- The API can serve TLS 1.3 itself: `TLS_CERT_FILE` and `TLS_KEY_FILE`.
- Calls to other systems need TLS 1.3. `OUTBOUND_TLS_MIN_VERSION=1.2` allows an
  older one.
- Mutual TLS with e-ID always uses TLS 1.3. The example deployment takes the certificate from
  `deploy/certs`.
- An e-ID sign-in with a revoked certificate is refused. The server must reach
  `ocsp.eidmongolia.mn`; `EID_REVOCATION` says what happens when it cannot.
- `POST /api/v1/conversations/search` replaces `GET /api/v1/conversations?q=`, and
  `POST /api/v1/shares/open` replaces `GET /api/v1/shares/{token}`. A share link is
  now `/s#token`; links made before still open.
- The documents are in Mongolian and in English.
- Security events are marked in the log, without personal data.
- A base for GovStack building blocks (`backend/pkg/blocksdk`, `apps/new-block.sh`), and
  GovStack's own API tests in CI.
- The Messaging building block (`apps/messaging`).
- The Consent building block (`apps/consent`).
- The Identity building block on eidmongolia.mn (`apps/identity`).
- The E-Signature building block on eidmongolia.mn (`apps/esignature`).
- The Digital Registries building block (`apps/registries`).
- The Workflow building block, with a process engine and a BPMN designer of its own (`apps/workflow`).
- The Registration building block, with a designer of services, a portal and certificates (`apps/registration`).
- Workflow and Identity no longer stop answering when very many requests come at once.
- Example deployment, backup and restore scripts, and an OpenAPI document.
