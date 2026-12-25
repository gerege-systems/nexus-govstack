# GovStack: requirements and evidence

[Монгол](GOVSTACK.md) · **English**

GovStack measures a product against one version of one building block at a time.
Every block also carries the 19 requirements that all of them share, the
cross-functional ones of the
[architecture specification 2.1.0](https://specs.govstack.global/architecture),
and those are what this page is about. It is our own assessment, made on
2026-12-22; nobody at GovStack has reviewed it.

“Met” means that something in this repository shows it and, where that is
possible, that a test fails when it stops being true.

| Requirement | State | Evidence |
| --- | --- | --- |
| development 1: version control, documented branching | Met | [CONTRIBUTING.en.md](../CONTRIBUTING.en.md) |
| development 2: English code and comments, documented style | Met | [CONTRIBUTING.en.md](../CONTRIBUTING.en.md), `backend/.golangci.yml`. What stays in Mongolian is text people read on screen, test data and the Mongolian edition of each document |
| deployment 1: container, versioned image, Compose | Met | `Dockerfile`, `deploy/docker-compose.yml`, `.github/workflows/release.yml` tags the image with the semantic version |
| deployment 2: backup and restore, documented and tested | Met | [OPERATIONS.en.md](OPERATIONS.en.md#backups); CI restores a backup and runs the schema's tests on it |
| deployment 3: deployment guide | Met | [DEPLOYMENT.en.md](DEPLOYMENT.en.md); CI follows it from the image to the checks |
| architecture 1: autonomous | Met | Runs with PostgreSQL alone; e-ID, Redis, the assistant and telemetry are optional |
| architecture 2: other systems come in through the API only | Met | Besides the API only the statistics exporter logs in to the database; [openapi.json](openapi.json) |
| architecture 6: TMF630 part 1, nothing personal in URLs | Met | The principles the specification takes from it, [one by one](#tmf630-part-1). What part 1 adds beyond them is not claimed |
| quality 1: installation, configuration and operation in English | Met | [DEPLOYMENT.en.md](DEPLOYMENT.en.md), [OPERATIONS.en.md](OPERATIONS.en.md) |
| quality 2: valid HTML5 and CSS3 | Met | [How it was checked](#html-and-css): the Nu validator finds no HTML error in any page, before the sign-in or behind it |
| security 1: TLS 1.3 or newer | Met | In: `deploy/Caddyfile`, `TLS_CERT_FILE`; CI checks that 1.2 is refused. Out: `backend/internal/platform/outbound` and its tests; mutual TLS to e-ID, `TestEIDTransportPresentsClientCert`. `OUTBOUND_TLS_MIN_VERSION=1.2` gives it up for a system without 1.3 |
| security 3: OAuth 2.0 and OpenID Connect | Met | `backend/internal/domain/oauthserver` |
| security 4: configuration from the environment | Met | [DEPLOYMENT.en.md](DEPLOYMENT.en.md#settings) |
| security 5: no secrets in the repository | Met | `.gitignore`; a search for the usual patterns found only values made up for tests |
| security 7: security events apart, with time and context | Met | `log_type`, `TestTheAuditLineIsTaggedAndNamesNobody`, [OPERATIONS.en.md](OPERATIONS.en.md#logs) |
| security 16: nothing sensitive in errors and logs | Met | `telemetry.Redact`, `httpx.ServerError` and their tests |
| data 1: UTF-8 only | Met | `httpx.RequireUTF8`; a JSON body in anything else is refused |
| data 2: ISO 8601 in UTC | Met | `internal/server/wire_format_test.go` |
| data 3: JSON | Met | [openapi.json](openapi.json) |

## TMF630 part 1

Architecture 6 names the principles below. Part 1 goes further, with rules for
choosing fields, paging and filtering, and this API does not claim those.

| Principle | How the API follows it |
| --- | --- |
| Nothing personal and no session key in a URL | A session is a cookie or an `Authorization` header. Searches among people and conversations are a POST with a body. The name Apple posts at a first sign-in waits in a cookie, and the token of a shared conversation is in the link's fragment, which a browser never sends |
| Caching | Answers under `/api/` say `no-store`; files with a hash in their name are immutable; discovery documents and keys say how long they last |
| Retries | GET, PUT and DELETE can be repeated. An answer that turns a caller away for its rate, or for load, has `Retry-After` |
| A resource has an address apart from its representation | `/api/v1/{collection}/{id}` by identifier or slug: [NAMING.en.md](NAMING.en.md) |
| Changed through its representation | PUT and PATCH take the fields that GET answers with |
| Messages describe themselves | Every answer has its media type, and an error is JSON with a stable `code` |

OAuth 2.0 puts its own values in a redirect (`code`, `state`). The code is worth
nothing without the verifier its client kept, and works once.

## HTML and CSS

On 2026-12-22 the application ran with an account and a conversation in it.
Chromium opened 26 states of it (home, a conversation with a table, code, a
formula and a diagram, apps, the nine parts of the settings, the six of the
administration, a shared conversation, search, consent, open menus, a phone's width), and
the HTML of each as rendered went through the
[Nu validator](https://validator.github.io/validator/)
with no error left. The sign-in and setup pages had passed before.

In the CSS the validator names three things: `@property`, `container-type` and
`margin-trim`. They are W3C specifications newer than the validator's grammar,
and come from Tailwind CSS.

## What to know

- Calls to other systems refuse anything below TLS 1.3. If one of yours, a
  certificate authority for example, does not speak it, the log says so with a
  protocol version alert. Check with `curl --tlsv1.3 -sv https://host`.
- A deployment meets security 1 only with TLS in front of it, as `deploy/` has.
- The assessment covers the platform, not apps that others write for it.

## Recommended ones that are done

OpenAPI definition ([openapi.json](openapi.json): paths, parameters and
authentication, not yet the shape of each body), an OSI-approved licence, tests,
linting and vulnerability checks on every change, and a CycloneDX bill of
materials with every release.

## Building blocks

Identity, Messaging, Consent, E-Signature, Registries, Workflow and Registration are there. Each has requirements of its own, and they come one at a time, as
services made on one base: [BLOCKS.en.md](BLOCKS.en.md).

GovStack publishes API tests for some blocks. CI runs them unchanged, and
`conformance/blocks.json` lists the scenarios that pass.

| Block | GovStack's API tests | State |
| --- | --- | --- |
| Identity | 61 of 85 scenarios | Sign-in, verification and federation work on eidmongolia.mn. Enrolment and the issuing of credentials are not here: [apps/identity](../apps/identity/README.en.md), [requirement by requirement, and why 24 do not pass](#identity) |
| Messaging | 33 of 33 scenarios | The six required functions work: [apps/messaging](../apps/messaging/README.en.md), [requirement by requirement](#messaging) |
| Consent | 4 of 4 scenarios | The required functions work, one point is open: [apps/consent](../apps/consent/README.en.md), [requirement by requirement](#consent) |
| E-Signature | None published | PDFs and hashes are signed with the e-ID application, and checked. One-time keys in a hardware module are not here: [apps/esignature](../apps/esignature/README.en.md), [requirement by requirement](#e-signature) |
| Registries | 48 of 57 scenarios | Databases, versions, rights, relations, history and exchange work. Storage is always PostgreSQL: [apps/registries](../apps/registries/README.en.md), [requirement by requirement, and why nine do not pass](#registries) |
| Workflow | 6 of 18 scenarios | Processes are drawn in BPMN and run, with people, other systems, messages and timers. Some of BPMN's rarer elements are not there: [apps/workflow](../apps/workflow/README.en.md), [requirement by requirement, and why twelve cannot pass](#workflow) |
| Registration | 43 of 49 scenarios | Services are put together without code, applied for on a portal, processed, and end in a certificate that can be checked: [apps/registration](../apps/registration/README.en.md), [requirement by requirement, and why six do not pass](#registration) |

### Identity

The requirements of the
[Identity specification](https://github.com/GovStackWorkingGroup/bb-identity/blob/main/spec/6-functional-requirements.md), and what shows each. The tests are in
`apps/identity/identity_test.go` and `apps/identity/eidmongolia_test.go`.

| Requirement | State | Evidence |
| --- | --- | --- |
| 6.2 Verify somebody by one of their identifiers | Met | `TestAPersonHasVirtualIDsAndAliases`, `TestAnApprovalOnThePhoneIsWhoThePersonIs` |
| 6.2 Yes or no about one characteristic, without the attribute | Met | `TestAQuestionIsAnsweredWithYesOrNo` |
| 6.2 The ways to prove who one is | Partly | The PIN of the e-ID application. Fingerprints and one-time codes are not offered |
| 6.3 Attributes, with the person's permission, to approved partners, encrypted | Met | `TestAPersonSignsInAndChoosesWhatTheClientGets` |
| 6.3, 6.8 A record of every query, and an auditable history | Met | `TestAnIdentitysHistoryIsKeptAndReadWithAReason` |
| 6.5 Link, review and unlink external identities, with their assurance | Met | `TestAnExternalIdentityIsLinkedAndUnlinked` |
| 6.6 Subscribe to creation, update and disabling, and collect the details | Met | `TestSystemsAreToldOfWhatChangesForPeopleTheyKnow` |
| 6.7 Virtual ids and aliases, and their revocation | Met | `TestAPersonHasVirtualIDsAndAliases` |
| 6.8 Only registered systems, each with its own permissions | Met | `TestAClientIsRegisteredByItsOwner`, `TestOnlyAPersonWhoIsThereIsManaged` |
| 6.8 Nothing unnecessary is disclosed, personal data is encrypted | Met | `TestThePersonIsNotReadableInTheDatabase`, `TestNobodyLearnsWhoIsRegistered`, `TestAnotherRelyingPartyKnowsThePersonByAnotherName` |
| 6.8 Informed consent | Met | `TestAPersonSignsInAndChoosesWhatTheClientGets`, `TestARefusalOnThePhoneIsShown` |

Not met:

- 6.1 enrolment and 6.4 issuing and managing credentials. eidmongolia.mn does both, by law and
  outside this platform. A country without such a system needs another product for them, MOSIP
  for example.
- 6.3 finding an unknown person by their attributes. eidmongolia.mn has no such service.
- 6.8 access for chosen people only: a key's permission is for everybody who approves.

The connection to eidmongolia.mn has been tested against an imitation that signs as it does, and
not yet against the real one, which needs a registration there.

24 of GovStack's scenarios do not pass:

- 8 of `wallet_binding`: the endpoint, a draft, gives a wallet a key of its own. Here that key is
  the e-ID application's, so it is not offered.
- 6 of `oauth_token` and `oidc_userinfo` want tokens for a made-up code and an unsigned assertion.
- 5 of `oidc_authorize` want the sign-in page with a redirect address that their client was not
  registered with. The page is refused, as OpenID Connect demands.
- `wallet_link_transaction:5` sends its request twice and wants a one-time code to work both times.
- `wallet_consent:14` gives consent before anybody has signed in, and
  `wallet_generate_link_auth_code:5` and `:77` and `wallet_link_status:39` go on with an id that
  they have not received.

### E-Signature

The requirements of the
[E-Signature specification](https://github.com/GovStackWorkingGroup/bb-esignature/blob/main/spec/6-functional-requirements.md), and what shows each. GovStack has published no
API tests for this block. The tests are in `apps/esignature/esignature_test.go` and
`apps/esignature/eidmongolia_test.go`.

| Requirement | State | Evidence |
| --- | --- | --- |
| 6.2 Keys on a device the person has, not exportable, with a PIN | Met by the e-ID application | The block has no key of a person and takes no PIN: `TestAPhoneSignsForEIDMongolia` |
| 6.3 An RFC 3161 time stamp on every signature | Met | `TestAPersonSignsAHashByPseudonym`, `TestATimeStampOfAnotherSignatureIsNotTaken`, `TestTheAuthoritysOutageCostsNoSignature` |
| 6.4 A certifying authority | Partly | People's certificates are issued by eidmongolia.mn, under the national root. The block uses them and issues none |
| 6.5 Onboard a device; sign with it | Met | `TestAPersonSignsAHashByPseudonym`, `TestAPseudonymIsOnePersons` |
| 6.5 One-time signature, signed in through the Identity block | Partly | `TestSomebodyWithoutAPseudonymSignsOnce`. The key is the person's own on their phone, not one made for the occasion |
| 6.5 Sign by pseudonym without a sign-in | Met | `TestAPersonSignsAHashByPseudonym` |
| 6.5 All signature types | Partly | A whole document for PAdES: `TestAnotherSystemHasADocumentSignedAndChecksIt`. For XAdES, CAdES, JWS and ASiC the signature, certificate and time stamp, which the caller's library puts together. Nobody signs SHA-3 or BLAKE2B: `TestAHashThatNobodyCanSignIsRefused` |
| 6.5 Redirection and callback | Met | `TestAPersonWritesTheirPseudonymOnThePage`, `TestCallbacksAreHTTPSAndOneClients` |
| 6.6, 5.2 All activity in a log that shows tampering, and proof of a transaction | Met | `TestTheLogProvesWhatWasSigned` |
| 6.7 List, suspend and revoke certificates, with the reason; people see theirs | Partly | `TestAPersonRulesTheirCertificates`. A revocation here holds in this block. The national one is made in the e-ID application, and for it the reason is not known here |
| 6.8 Notify the person of successes and failures, by email or SMS | Met | `TestPeopleAreToldWhatCameOfIt`, through the Messaging block, when the person or the calling system gave an address |
| 5.3 Privacy | Met | `TestTheDatabaseDoesNotSayWhoSignedWhat` |
| 5.4 Tracing, and nothing sensitive in the logs | Met | `backend/pkg/blocksdk`: a request id and the route's pattern, never the address itself |

Not met:

- 6.1 and 5.1: a hardware security module (FIPS 140-2 level 3) that makes a key for one signature.
  The block makes no keys for people. Whether eidmongolia.mn's own modules meet it needs their
  evidence, which we do not have yet.
- A certificate from a CSR (`/cert/create`): the national authority takes none from other systems.
- Payment, which is optional: `X-GovStack-PaymentToken` is ignored.

The connection to eidmongolia.mn and its time stamp authority has been tested against an imitation
that signs as they do, and not yet against the real ones, which needs a registration there.

### Messaging

The functional requirements of the
[Messaging specification](https://github.com/GovStackWorkingGroup/bb-messaging/blob/main/spec/6-functional-requirements.md), and what shows each. The tests are in
`apps/messaging/messaging_test.go`.

| Requirement | State | Evidence |
| --- | --- | --- |
| 6.1.1 Queue: emergencies first, the rest first in first out, a hash and a unique id | Met | `TestAnEmergencyGoesFirstAndTheRestInOrder`, `TestTheSameRequestTwiceIsOneMessage` |
| 6.1.2 Validation, duplicates, standard errors | Met | `TestWhatIsWrongIsRefusedBeforeItIsQueued`, `TestTheSameRequestTwiceIsOneMessage` |
| 6.1.3 Scheduling: batches, repeats, limits of throughput, resending | Met | `TestAMessageWaitsForItsTimeAndRepeats`, `TestARelayThatIsBusyIsAskedAgainAndThenGivenUp`, `EMAIL_PER_SECOND` |
| 6.2.1 Requests: authentication, size and input checks, quotas, a log of every call | Met | A key and permission for each system, a limit a minute, `backend/pkg/blocksdk` and its tests |
| 6.2.2 Batching: each message an entry of its own | Met | `TestABatchIsAMessageForEachRecipient` |
| 6.2.3 Audit trail without sensitive data | Met | `TestAnEmailArrivesAndLeavesNothingBehind` |

Section 5 of the same specification also asks for things about how a product is built. Of those,
these are not met: a database without UPDATE and DELETE (5.1.1; the block erases a text once it
has arrived, which 5.1.8 asks for), end-to-end encryption (5.1.9; texts are encrypted in the
database and on the way to the relay), audit logs in a time-series format with a term (5.1.10),
and Elasticsearch for unstructured data (5.1.20).

### Consent

The requirements of the
[Consent specification](https://github.com/GovStackWorkingGroup/bb-consent/blob/main/spec/6-functional-requirements.md), and what shows each. The tests are in
`apps/consent/consent_test.go`.

| Requirement | State | Evidence |
| --- | --- | --- |
| 6.1 Create an agreement on an existing or a new policy, under version control | Met | `TestAnAgreementIsUnderVersionControl` |
| 6.1 View, update and terminate an agreement | Met | `TestAnAgreementIsUnderVersionControl` |
| 6.1 Every change of agreements, policies and records in a signed, tamper-proof revision | Met | `TestRevisionsCannotBeTamperedWith`, `TestManyAtOnceMakeOneChain` |
| 6.1 Turn the notification of people on or off (and, recommended, send it) | Met | `TestPeopleAreToldOfAChangeUnlessItIsTurnedOff` |
| 6.1 Log all administrative functions | Met | `TestAnAgreementIsUnderVersionControl` |
| 6.2 See the agreement, agree or sign, opt out | Met | `TestAPersonAgreesAndTakesItBack`, `TestAPersonSignsWithTheirCertificate` |
| 6.2 Log every act of the person | Met | `TestAPersonAgreesAndTakesItBack` |
| 6.2 The person turns notifications on or off | Met | `TestPeopleAreToldOfAChangeUnlessItIsTurnedOff` |
| 6.3 Tamper-proof logs; view and verify a shared agreement | Met | `TestRevisionsCannotBeTamperedWith` |
| 6.3 Filter and sort every object's revisions | Met | `TestAnAuditorFiltersAndSorts` |
| 5.1.1 Personal data kept private | Met | `TestWhoAPersonIsElsewhereIsNotReadable`, `TestAKeyOpensOnlyItsPartOfTheBlock` |
| 5.1.2 Each change with its time, user and affiliation | Met | `TestAnAgreementIsUnderVersionControl`; the calling system names its user in `X-ConsentBB-User` |

Not met, or not whole:

- 5.2.1 wants the Identity block to say what a key may do. Here every block keeps
  its own keys and their permissions: the Identity block is about people, not systems.
- The block announces who is to be told of a change. The message itself is sent by the system
  that has their addresses.
- Administrators work through the API: the block's own page has only the keys and the audit log.
- Several signatures on one record (`pending more signatures`) and `compatibleWithVersion`,
  which the specification calls unfinished, are not taken.

### Registries

The requirements of the
[Digital Registries specification](https://github.com/GovStackWorkingGroup/bb-digital-registries/blob/main/spec/6-functional-requirements.md), and what shows each. The tests are in
`apps/registries`. "The page" is the analysts' page of the block, tried with a script that CI does
not run.

| Requirement | State | Evidence |
| --- | --- | --- |
| DRS-1 Create a registry: name, code, schema, metadata, life cycle | Partly | `TestGovStacksDatabaseAPI`, `TestStatisticsDocumentAndRetention`. Storage is always PostgreSQL: there is no choice of row, column or document store |
| DRS-2 Several databases, linked by fields; click from a record to the linked ones | Met | `TestLinksHold`, `TestRelationsAreFollowed`, `TestRelationsShowWhatIsGranted`. The page. Many-to-many lines are records of a database of their own, with its fields |
| DRS-3 Field types, also lists, groups, files, catalogues | Met | `TestARecordIsWrittenAndFound`, `TestWhatIsWrongIsRefused`, `TestFiles` |
| DRS-4 Publish, versions, old versions on the same data, what a change breaks | Met | `TestASchemaGrows` |
| DRS-5, 31 An API for every database: hide, delete, copy, limit its services | Met | `TestACallerSeesOnlyWhatWasGranted`, `TestManyAreDeletedOrNone` |
| DRS-6 Rights by service, record and field, with conditions | Partly | `TestACallerSeesOnlyWhatWasGranted`, `TestAPersonSeesTheirOwn`, `TestARoleIsGivenForManyDatabases`, `TestStaffHaveTheirOwnRights`, `TestMembersOfTheWorkspace`, `TestSomebodyActsForAnother`, `TestAConsentIsCheckedEachTime`. See below |
| DRS-7 Everything logged, searchable and chained | Met | `TestTheLogIsAChain` |
| DRS-8, 35, 37 Who has read a person's data, for that person too | Met | `TestAPersonSeesTheirOwn` |
| DRS-9 Views of a database, also as open data (optional) | Met | `TestACallerSeesOnlyWhatWasGranted` |
| DRS-10, 11 Schema out and in as JSON and YAML | Met | `TestASchemaGrows`. XLS, which is optional, is not there |
| DRS-12, 26, 36 Statistics: over time, by field, of use | Met | `TestStatisticsDocumentAndRetention`. Other systems take the data by API or export; there are no dashboards to build, which are optional |
| DRS-13, 14 Mark personal data and whose it is (optional) | Met | `TestAPersonSeesTheirOwn` |
| DRS-15, 18 Secret fields, encrypted with the database's own key | Met | `TestSecretsAreForTheKey` |
| DRS-16, 21 See the schema, the records, documents, changes and readers | Met | `TestTheLogIsAChain`, `TestFiles`. The page |
| DRS-17 Properties of a field, and triggers | Met | `TestARecordIsWrittenAndFound`, `TestWhatIsWrongIsRefused`, `TestATriggerRunsAScript`. A block runs JavaScript only when it is set up to |
| DRS-19 Exchange between databases and with other systems | Met | `TestAutomations` |
| DRS-20 Templates of schemas (optional) | Partly | `TestASchemaGrows`. A schema is copied or imported. There is no marketplace |
| DRS-22, 23 Edit in the grid or the record; search, filter, order | Met | `TestAListIsSearched`. The page |
| DRS-24, 25 Import and export | Met | `TestImportAndExport`. Spreadsheets are XLSX, not the old XLS |
| DRS-27 Share a record by a link | Met | `TestSharedLinks`, `TestSharedLinksForSome`. By a secure address, and not by e-mail: the specification wants one of the two. The page can only be looked at, so what has a watermark is the page |
| DRS-28, 29, 30, 32 Make, publish and read databases by API | Met | `TestGovStacksDatabaseAPI`, `TestASchemaGrows` |
| DRS-33 Create, read, update, delete, search by open API | Met | `TestARecordIsWrittenAndFound`, `TestAListIsSearched` |
| DRS-34 A description of every API, with fields and examples | Met | `TestStatisticsDocumentAndRetention`, `TestTheOpenAPIDocumentIsTheRoutes` |

Not met:

- 1: a choice of row, column or document store. Every database is kept in PostgreSQL, as documents
  that are indexed whole.
- 6: managing a database is the right of a key or of the block's administrators. A person or a group
  can be given its records, and not the database itself.
- 20: a marketplace of schemas, which is optional.

Nine of GovStack's scenarios do not pass:

- 4 of `data_delete` leave `{id}` in the address unfilled and want a record deleted by it.
- 4 of `data_update` send their request more than once. The first changes the record, and the
  second looks for it by the value that it had before.
- `db_modify` sends a schema with the types "some object" and "some string". Such a database could
  not be used, so it is refused.

### Workflow

The requirements of the
[Workflow specification](https://github.com/GovStackWorkingGroup/bb-workflow/blob/main/spec/6-functional-requirements.md) and its cross-cutting ones, and what shows each. The tests are
in `apps/workflow`. "The page" is the administrators' page of the block, which was walked through
in a browser by a script run by hand and not in CI.

| Requirement | State | Evidence |
| --- | --- | --- |
| 6.1 Design processes in a user interface, and get BPMN from the diagram | Met | `TestAModelComesBackFromBPMN`. The page |
| 6.1 Flow objects, data, connecting objects, swimlanes and artifacts | Met | `TestAModelComesBackFromBPMN`, `TestOtherToolsFiles`. Data, lanes, message flows and artifacts are drawn and change nothing in what runs, as in BPMN |
| 6.1 Extended elements (recommended) | Partly | `TestAReminderDoesNotEndTheTask`, `TestLoops`, `TestALoopGoesOnAsLongAsItsConditionHolds`, `TestTheFirstRuleThatHoldsDecides`, `TestAnEventSubProcessEndsWhatIsAroundIt`, `TestAConditionComesWhenAValueMakesItTrue`, `TestAnEscalationTellsWhatIsAround`, `TestWhatWasDoneIsUndoneBackwards`, `TestATransactionThatIsCancelledUndoesWhatItDid`, `TestALinkGoesOnWhereItIsCaught`, `TestAWithdrawnApplicationIsPaidBack`, `TestWhatCannotBeRunIsRefused`. See below |
| 6.1 Gateways: exclusive, event-based, inclusive, parallel (recommended) | Met | `TestGateways`, `TestAnInclusiveJoinWaitsForWhatCanStillCome`, `TestAnEventGatewayTakesTheFirst` |
| 6.1 Any program as a step, and scripts | Met | `TestACallIsMadeOnceAndTriedAgain`, `TestAProcessThatNeverWaitsIsStopped`. Programs are called over HTTPS, scripts are JavaScript |
| 6.1 Embedded sub-processes that see the parent's data | Met | `TestSubProcessesSeeTheirParent` |
| 6.1 Reusable sub-processes, with explicit mapping | Met | `TestAProcessCallsAnother`, `TestProcessesThatStartEachOtherEnd` |
| 6.2 Run a process, also from a valid BPMN file | Met | `TestGovStack`, `TestDrafts`. A file with an element that does not run is refused |
| 6.2 Start by API with data, and get a unique id, without waiting or waiting for the end | Met | `TestAnswersAtOnce`, `TestAStartThatIsRepeatedStartsOnce`. Waiting takes at most 50 seconds |
| 6.2 Start by cron or timer, set in a user interface | Met | `TestTriggers`, `TestTimes`. The page |
| 6.2 Start after another process was completed or failed | Met | `TestTriggers` |
| 6.2 Integrate with messaging channels (recommended) | Met | `TestACallIsMadeOnceAndTriedAgain`. By a connection to the Messaging block |
| 6.2 Messages between organizations and between their units | Met | `TestMessagesFindTheirInstance`, `TestAMessageAndItsWaitDoNotMiss`, `TestSignalsReachEverybody`. To another organization over HTTPS, not tried over a real X-Road |
| 6.3 See and manage all processes; a dashboard of instances and of the system's health | Met | `TestSystemsSeeOnlyWhatIsTheirs`, `TestACallIsMadeOnceAndTriedAgain`. The page |
| 6.4 Turn processes on and off, which then appear in the API | Met | `TestMessagesFindTheirInstance`, `TestGovStack`. The address is `/processes`, as in GovStack's API document |
| 6.5 Provision users and privileges, compatible with OpenIAM | Partly | `TestSCIM`, `TestTasksAreForWhoeverIsInTheGroup`. By the standard, SCIM 2.0. Not tried with OpenIAM itself |
| 5.1.1 Personal data is private | Met | `TestNothingPersonalIsKeptAsItIs`, `TestSystemsSeeOnlyWhatIsTheirs` |
| 5.1.2 A log with time, user and affiliation | Met | `TestNothingPersonalIsKeptAsItIs`, `TestSystemsSeeOnlyWhatIsTheirs` |
| 5.1.4 Several copies do nothing twice | Met | `TestTimersAreOnTimeAndOnce`, `TestAStartThatIsRepeatedStartsOnce`. A call can be repeated when a copy dies in the middle of it, with the same `Idempotency-Key` |

Not met: of BPMN's extended elements, ad-hoc sub-processes, complex gateways, events of several kinds,
and a process that starts by a condition. All of them are recommended. A file that has one of the first
three is refused by name, and one with the last cannot be published. An escalation does not go to the
process that called this one, a compensation is always waited for, and a process that was called is
undone only by what its call activity is given for that. Rules are the block's own and not DMN.

Business rule tasks, event sub-processes, transactions, compensation, standard loops, and the
events conditional, link and escalation were added after the walk through the page. On the page they were tried by a script
that presses its buttons without a browser (jsdom), and not yet in one.

Twelve of GovStack's 18 scenarios cannot pass, whatever answers them:

- The 6 of `start-instance` and `stop-instance` use a step that is written down twice, so that their tool
  does not know which one is meant. They would also ask `/processes/…/stop`, which GovStack's API
  does not have.
- 4 compare an answer's fields in a step that waits for a call which never comes, and run out of
  time. The answers have all the fields that the step looks for.
- 2 send the request that has just been answered 200 once more, and want 400.

### Registration

The requirements of the
[Registration specification](https://github.com/GovStackWorkingGroup/bb-registration/blob/main/spec/6-functional-requirements.md) and its cross-cutting ones, and what shows each. The tests are
in `apps/registration`. "The portal" and "the page" are what applicants, and officials and analysts,
see. Both were walked through in a browser by scripts run by hand and not in CI.

| Requirement | State | Evidence |
| --- | --- | --- |
| 6.1 A dashboard for applicants, who are signed in | Met | `TestSigningInAtThePortal`. The portal |
| 6.1 Step by step: guide, form, documents, payment, send | Met | `TestFromTheFormToTheCertificate`. The portal |
| 6.1 Drafts: save, go on, delete, list | Met | `TestFromTheFormToTheCertificate`. The portal |
| 6.1 Which registrations apply, and which are mandatory | Met | `TestTheJudgement` |
| 6.1 Documents, each asked for once, uploaded or taken to the counter | Met | `TestTheJudgement`, `TestFromTheFormToTheCertificate` |
| 6.1 Fees: before, in the middle or at the end, online or cash, in one sum and apart | Partly | `TestPayingOnline`, `TestAFeeBeforeARoleAndOneAtTheEnd`, `TestCashAtTheDesk`, `TestAFeeCanWaitForTheDeskThatTakesCash`. Tried against an imitation of a payment system, and with no real one yet |
| 6.1 Send, and see the status, the history and the certificates; correct and send again | Met | `TestFromTheFormToTheCertificate`, `TestSentBackEverybodyBeginsAgain`. The portal |
| 6.1 Read a QR code or bar code into a field (recommended) | Met | `TestReadingACodeFromAPicture` |
| 6.2 Task lists by role and institution, claiming | Met | `TestFromTheFormToTheCertificate`, `TestTwoDecisionsAtOnce`. The page |
| 6.2 The file with its history, and only what the role needs | Met | `TestFromTheFormToTheCertificate`. The page |
| 6.2 Approve, reject, send back with marks on what is wrong | Met | `TestFromTheFormToTheCertificate`, `TestSentBackEverybodyBeginsAgain` |
| 6.2 Print, sign and upload a certificate | Met | `TestFromTheFormToTheCertificate`. The signed file is uploaded. It is not signed inside the block |
| 6.2 Correct the applicant's answers, which is marked | Met | `TestFromTheFormToTheCertificate`. The page |
| 6.2 Messages between officials and applicants, also over other channels | Met | `TestApplicantsAreTold`, `TestFromTheFormToTheCertificate`. Notices go through the Messaging block |
| 6.3.1 Services, registrations, subjects, results, documents, fees, data | Met | `TestTheJudgement`, `TestFaultsOfAService`. The page |
| 6.3.1 Several registrations in one service, with nothing asked twice | Met | `TestTheJudgement` |
| 6.3.1 Determinants, combined with AND and OR, and their functions | Met | `TestFormulas`, `TestTheJudgement` |
| 6.3.1 Templates with texts, images, fields and QR codes, as PDF | Met | `TestFromTheFormToTheCertificate`. The page |
| 6.3.2 Screens, fields, containers, by drag and drop | Met | `TestTheExampleHasNoFaults`. The page |
| 6.3.2 Roles of people and bots, their order and decisions, shown as a diagram | Met | `TestRolesAtOnceAndOneThatWaits`, `TestABotAsksAnotherSystem`. The page |
| 6.3.2 Actions and formulas | Met | `TestABotAsksAnotherSystem`, `TestFormulas` |
| 6.3.2 Preview, trial, export and import | Met | `TestATrialIsNobodys`, `TestTheOldVersionStaysForWhatWasBegun`. The page |
| 6.3.2 Text to speech (recommended) | Met | The portal, with the voices that the browser has |
| 6.3.3 Validation of fields, also by another system, and of the whole | Met | `TestTheJudgement`, `TestABotAsksAnotherSystem` |
| 5.1.1 A log of all activity, kept for a year or as set | Met | `TestNothingPersonalIsKeptAsItIs` |
| 5.1.2 Provision identities and rights | Met | `TestSystemsSeeWhatIsTheirs`. By the standard, SCIM 2.0 |
| 5.1.3 Several languages, accessibility | Partly | Services take any language, the portal has two, the administrators' page is in Mongolian. Accessibility was not audited |
| 5.1.4 In and out through the Information Mediator or a gateway | Partly | `TestSystemsSeeWhatIsTheirs`. The header is taken and logged. Not tried over a real X-Road |

Not met: the voice guide, which is optional. The order of the work is drawn as a diagram of
roles, and not in BPMN, which is recommended: that is what the Workflow block is for.

Six of GovStack's 49 scenarios do not pass:

- 4 of `data_statistics` add their parameters to the address twice, so that it says
  `timeframe=day?startDate=…`. With the address as it should be, the same question is answered.
- `applicant_complete_task:15` has a `#` in its task's id, which cuts the rest of the address off. What is
  left is not an operation of GovStack's API.
- `services_serviceid:5` wants a list of services from `/services/{serviceId}`, where GovStack's API
  document says one service.
