# GovStack: шаардлага ба нотолгоо

**Монгол** · [English](GOVSTACK.en.md)

GovStack бүтээгдэхүүнийг нэг удаад нэг building block-ийн нэг хувилбараар үнэлдэг. Блок
бүрд нийтлэг 19 шаардлага
[архитектурын тодорхойлолт 2.1.0](https://specs.govstack.global/architecture)-ийн
cross-functional requirement-д бий. Энэ хуудас тэдгээрийн тухай. 2026-12-22-ны өдрийн
бидний өөрийн үнэлгээ бөгөөд GovStack-ийн баг хянаагүй.

«Хангасан» гэдэг нь энэ repo-д нотолгоо нь байгаа, боломжтой газар нь шаардлага зөрчигдвөл
тест унадаг гэсэн үг.

| Шаардлага | Төлөв | Нотолгоо |
| --- | --- | --- |
| development 1: хувилбарын удирдлага, баримтжуулсан салбарлалт | Хангасан | [CONTRIBUTING.md](../CONTRIBUTING.md) |
| development 2: англи код ба comment, баримтжуулсан хэв маяг | Хангасан | [CONTRIBUTING.en.md](../CONTRIBUTING.en.md), `backend/.golangci.yml`. Монголоор үлдсэн нь дэлгэцийн бичвэр, тестийн өгөгдөл, баримтын монгол хувилбар |
| deployment 1: container, хувилбартай image, Compose | Хангасан | `Dockerfile`, `deploy/docker-compose.yml`; `.github/workflows/release.yml` image-д semantic version-оор нэр өгнө |
| deployment 2: баримтжуулж, туршсан нөөцлөлт ба сэргээлт | Хангасан | [OPERATIONS.md](OPERATIONS.md#нөөцлөх); CI нөөцийг сэргээж, дээр нь бүтцийн тестүүдийг ажиллуулна |
| deployment 3: суулгах заавар | Хангасан | [DEPLOYMENT.md](DEPLOYMENT.md); CI зааврыг image-ээс шалгалт хүртэл дагана |
| architecture 1: бие даасан | Хангасан | PostgreSQL ганцаараа хангалттай; e-ID, Redis, туслах, хэмжилт заавал биш |
| architecture 2: бусад систем зөвхөн API-аар хандана | Хангасан | API-аас гадна өгөгдлийн санд зөвхөн статистик цуглуулагч нэвтэрнэ; [openapi.json](openapi.json) |
| architecture 6: TMF630 1-р хэсэг, URL-д хувийн мэдээлэл байхгүй | Хангасан | Тодорхойлолтод нэрлэсэн зарчим [нэг бүрээр](#tmf630-1-р-хэсэг). 1-р хэсгийн бусад дүрмийг хангасан гэж мэдэгдэхгүй |
| quality 1: суулгах, тохируулах, ажиллуулах англи баримт | Хангасан | [DEPLOYMENT.en.md](DEPLOYMENT.en.md), [OPERATIONS.en.md](OPERATIONS.en.md) |
| quality 2: зөв HTML5 ба CSS3 | Хангасан | [Хэрхэн шалгасан](#html-ба-css): нэвтрэхээс өмнөх, дараах аль ч хуудсанд Nu validator HTML алдаа олоогүй |
| security 1: TLS 1.3 ба түүнээс дээш | Хангасан | Орох: `deploy/Caddyfile`, `TLS_CERT_FILE`; CI 1.2-оос татгалздагийг шалгана. Гарах: `backend/internal/platform/outbound` ба тестүүд; e-ID рүү mTLS, `TestEIDTransportPresentsClientCert`. 1.3 дэмждэггүй системд зориулж `OUTBOUND_TLS_MIN_VERSION=1.2` тавивал энэ шаардлага хангагдахаа болино |
| security 3: OAuth 2.0 ба OpenID Connect | Хангасан | `backend/internal/domain/oauthserver` |
| security 4: тохиргоо орчноос | Хангасан | [DEPLOYMENT.md](DEPLOYMENT.md#тохиргоо) |
| security 5: repo-д нууц утга байхгүй | Хангасан | `.gitignore`; түгээмэл хэв загвараар хайхад зөвхөн тестэд зохиосон утга олдсон |
| security 7: аюулгүй байдлын үйл явдал тусдаа, цаг ба нөхцөлтэй | Хангасан | `log_type`, `TestTheAuditLineIsTaggedAndNamesNobody`, [OPERATIONS.md](OPERATIONS.md#лог) |
| security 16: алдаа, логт эмзэг мэдээлэл байхгүй | Хангасан | `telemetry.Redact`, `httpx.ServerError` ба тестүүд |
| data 1: зөвхөн UTF-8 | Хангасан | `httpx.RequireUTF8`; өөр кодчилолтой JSON body-г хүлээж авахгүй |
| data 2: ISO 8601, UTC | Хангасан | `internal/server/wire_format_test.go` |
| data 3: JSON | Хангасан | [openapi.json](openapi.json) |

## TMF630 1-р хэсэг

Architecture 6 доорх зарчмуудыг нэрлэдэг. TMF630-ийн 1-р хэсэгт талбар сонгох, хуудаслах,
шүүх зэрэг илүү нарийн дүрэм бий. Тэдгээрийг хангасан гэж мэдэгдэхгүй.

| Зарчим | API хэрхэн дагадаг вэ |
| --- | --- |
| URL-д хувийн мэдээлэл, session-ы түлхүүр байхгүй | Session нь cookie эсвэл `Authorization` толгой. Хүн болон ярианаас хайх нь body-той POST. Apple анх нэвтрэхэд өгдөг нэр cookie-д хүлээнэ. Хуваалцсан ярианы түлхүүр линкийн fragment-д байдаг бөгөөд хөтөч түүнийг серверт илгээдэггүй |
| Cache | `/api/`-ийн хариу `no-store`; нэрэндээ hash-тай файл хугацаагүй хадгалагдана; discovery баримт, түлхүүр хэдий хугацаанд хүчинтэйгээ хэлнэ |
| Давтан илгээх | GET, PUT, DELETE-ийг давтаж болно. Давтамж эсвэл ачааллаас болж татгалзсан хариу `Retry-After`-тай |
| Нөөцийн хаяг нь дүрслэлээсээ тусдаа | `/api/v1/{collection}/{id}`, дугаар эсвэл slug-аар: [NAMING.md](NAMING.md) |
| Дүрслэлээр нь дамжуулж өөрчлөх | PUT, PATCH нь GET-ийн буцаадаг талбаруудыг авна |
| Мессеж өөрийгөө тайлбарладаг | Хариу бүр media type-тай, алдаа нь тогтмол `code`-той JSON |

OAuth 2.0 өөрийн `code`, `state` утгыг redirect-д тавьдаг. `code` нь client-д үлдсэн
verifier-гүйгээр үнэгүй бөгөөд нэг л удаа ажиллана.

## HTML ба CSS

2026-12-22-нд платформыг данс, яриатай нь ажиллуулж, Chromium-оор 26 төлөвийг нээсэн: нүүр;
хүснэгт, код, томьёо, диаграммтай яриа; app-ууд; тохиргооны есөн хэсэг; удирдлагын зургаан
хэсэг; хуваалцсан яриа; хайлт; зөвшөөрөл; нээлттэй цэсүүд; утасны өргөн. Зурагдсан HTML
бүрийг [Nu validator](https://validator.github.io/validator/)-оор шалгахад алдаа үлдээгүй.
Нэвтрэх, анхны тохиргооны хуудас өмнө нь давсан.

CSS-д validator гурван зүйлийг нэрлэдэг: `@property`, `container-type`, `margin-trim`.
Эдгээр нь validator-ын дүрмээс шинэ W3C тодорхойлолт бөгөөд Tailwind CSS-ээс ирдэг.

## Анхаарах зүйл

- Бусад систем рүү хийх дуудлага TLS 1.3-аас доошхоос татгалзана. Танай ашигладаг систем,
  жишээ нь гэрчилгээжүүлэгч байгууллага дэмждэггүй бол логт protocol version-ий алдаа гарна.
  `curl --tlsv1.3 -sv https://хаяг` гэж шалгана.
- Суулгац өмнөө TLS-тэй байж л security 1-ийг хангана. `deploy/` ийм байдлаар бэлдсэн.
- Үнэлгээ зөвхөн платформд хамаарна. Бусдын бичсэн app-д хамаарахгүй.

## Хангасан зөвлөмжүүд

OpenAPI тодорхойлолт ([openapi.json](openapi.json): зам, параметр, нэвтрэлт; body бүрийн
бүтэц хараахан байхгүй), OSI-ийн баталсан лиценз, өөрчлөлт бүрд тест, linter, эмзэг байдлын
шалгалт, хувилбар бүрд CycloneDX бүрэлдэхүүний жагсаалт.

## Building block-ууд

Identity, Messaging, Consent, E-Signature, Registries, Workflow, Registration долоо бэлэн. Блок бүр өөрийн шаардлагатай бөгөөд нэг суурь
дээр, нэг нэгээр нь үйлчилгээ болгож хийнэ: [BLOCKS.md](BLOCKS.md).

GovStack зарим блокийн API тестийг нийтэлсэн. CI тэдгээрийг өөрчлөлгүй ажиллуулдаг бөгөөд
давсан тестүүдийн жагсаалт `conformance/blocks.json`-д бий.

| Блок | GovStack-ийн API тест | Байдал |
| --- | --- | --- |
| Identity | 85 тестээс 61 | Нэвтрэлт, баталгаажуулалт, гадаад бүртгэл холбох нь eidmongolia.mn дээр ажиллаж байна. Иргэнийг бүртгэх, үнэмлэх олгох нь энд байхгүй: [apps/identity](../apps/identity/README.md), [шаардлага тус бүрээр, мөн 24 яагаад давахгүй нь](#identity) |
| Messaging | 33 тестээс 33 | Заавал байх зургаан үүрэг ажиллаж байна: [apps/messaging](../apps/messaging/README.md), [шаардлага тус бүрээр](#messaging) |
| Consent | 4 тестээс 4 | Заавал байх үүргүүд ажиллаж байна, нэг зүйл нээлттэй: [apps/consent](../apps/consent/README.md), [шаардлага тус бүрээр](#consent) |
| E-Signature | Нийтлээгүй | PDF, hash дээр e-ID аппаар гарын үсэг зуруулж, шалгаж байна. Тусгай төхөөрөмж дэх нэг удаагийн түлхүүр энд байхгүй: [apps/esignature](../apps/esignature/README.md), [шаардлага тус бүрээр](#e-signature) |
| Registries | 57 тестээс 48 | Бүртгэл, хувилбар, эрх, харилцаа, түүх, солилцоо ажиллаж байна. Хадгалалт үргэлж PostgreSQL: [apps/registries](../apps/registries/README.md), [шаардлага тус бүрээр, мөн ес яагаад давахгүй нь](#registries) |
| Workflow | 18 тестээс 6 | Процессыг BPMN-ээр зурж, хүн, өөр систем, мессеж, цагтай нь ажиллуулна. BPMN-ийн ховор зарим элемент байхгүй: [apps/workflow](../apps/workflow/README.md), [шаардлага тус бүрээр, мөн 12 яагаад давах боломжгүй нь](#workflow) |
| Registration | 49 тестээс 43 | Үйлчилгээг кодгүй зохион бүтээж, порталаар өргөдөл авч, шийдвэрлэж, шалгаж болох гэрчилгээ олгоно: [apps/registration](../apps/registration/README.md), [шаардлага тус бүрээр, мөн зургаа нь яагаад давдаггүй нь](#registration) |

### Identity

[Identity тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-identity/blob/main/spec/6-functional-requirements.md) шаардлагууд ба нотолгоо.
Тестүүд `apps/identity/identity_test.go`, `apps/identity/eidmongolia_test.go`-д бий.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| 6.2 Иргэнийг аль нэг дугаараар нь баталгаажуулах | Хангасан | `TestAPersonHasVirtualIDsAndAliases`, `TestAnApprovalOnThePhoneIsWhoThePersonIs` |
| 6.2 Нэг шинжийн тухай тийм/үгүй хариу, мэдээллийг нь өгөхгүйгээр | Хангасан | `TestAQuestionIsAnsweredWithYesOrNo` |
| 6.2 Хэн болохоо батлах аргууд | Хэсэгчлэн | e-ID аппын PIN. Хурууны хээ, нэг удаагийн кодыг санал болгохгүй |
| 6.3 Иргэний зөвшөөрлөөр, зөвшөөрөгдсөн түншид, шифрлэсэн мэдээлэл өгөх | Хангасан | `TestAPersonSignsInAndChoosesWhatTheClientGets` |
| 6.3, 6.8 Асуулга бүрийн бүртгэл, шалгаж болох түүх | Хангасан | `TestAnIdentitysHistoryIsKeptAndReadWithAReason` |
| 6.5 Гадаад бүртгэлийг баталгааны түвшинтэй нь холбох, харах, салгах | Хангасан | `TestAnExternalIdentityIsLinkedAndUnlinked` |
| 6.6 Үүссэн, өөрчлөгдсөн, хаагдсан үйл явдалд бүртгүүлэх, дэлгэрэнгүйг авах | Хангасан | `TestSystemsAreToldOfWhatChangesForPeopleTheyKnow` |
| 6.7 Виртуал дугаар, өөр нэр, тэдгээрийг хүчингүй болгох | Хангасан | `TestAPersonHasVirtualIDsAndAliases` |
| 6.8 Зөвхөн бүртгэлтэй систем, тус бүр өөрийн эрхтэй | Хангасан | `TestAClientIsRegisteredByItsOwner`, `TestOnlyAPersonWhoIsThereIsManaged` |
| 6.8 Илүү зүйл задруулахгүй, хувийн мэдээлэл шифрлэгдсэн | Хангасан | `TestThePersonIsNotReadableInTheDatabase`, `TestNobodyLearnsWhoIsRegistered`, `TestAnotherRelyingPartyKnowsThePersonByAnotherName` |
| 6.8 Мэдээлэлтэй зөвшөөрөл | Хангасан | `TestAPersonSignsInAndChoosesWhatTheClientGets`, `TestARefusalOnThePhoneIsShown` |

Хангаагүй:

- 6.1 иргэнийг бүртгэх, 6.4 үнэмлэх олгох, удирдах. Энэ хоёрыг eidmongolia.mn хуулийн дагуу, энэ
  платформоос гадуур хийдэг. Ийм системгүй улсад өөр бүтээгдэхүүн, жишээ нь MOSIP хэрэгтэй.
- 6.3 танигдаагүй хүнийг мэдээллээр нь олох. eidmongolia.mn-д тийм үйлчилгээ байхгүй.
- 6.8 зөвхөн сонгосон хүмүүст хандах эрх: түлхүүрийн эрх зөвшөөрсөн хүн бүрд үйлчилнэ.

eidmongolia.mn-ий холболтыг түүн шиг гарын үсэг зурдаг дуураймал дээр шалгасан. Жинхэнэ дээр нь
хараахан шалгаагүй, үүнд тэнд бүртгүүлэх хэрэгтэй.

GovStack-ийн 24 тест давахгүй:

- `wallet_binding`-ийн 8: ноорог шатны энэ хаяг хэтэвчид өөрийн түлхүүр өгдөг. Энд тэр түлхүүр
  e-ID аппад байдаг тул санал болгохгүй.
- `oauth_token`, `oidc_userinfo`-гийн 6 нь зохиомол код, гарын үсэггүй баталгаагаар token авахыг
  хүсдэг.
- `oidc_authorize`-ийн 5 нь client-ийн бүртгүүлээгүй хаягаар нэвтрэх хуудас нээхийг хүсдэг. OpenID
  Connect-ийн шаардлагаар түүнийг татгалздаг.
- `wallet_link_transaction:5` хүсэлтээ хоёр удаа илгээж, нэг удаагийн кодыг хоёуланд нь ажиллахыг
  хүсдэг.
- `wallet_consent:14` хэн ч нэвтрээгүй байхад зөвшөөрөл өгдөг. `wallet_generate_link_auth_code:5`,
  `:77`, `wallet_link_status:39` өөрсдөө хүлээж аваагүй дугаараар үргэлжлүүлдэг.

### E-Signature

[E-Signature тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-esignature/blob/main/spec/6-functional-requirements.md) шаардлагууд ба
нотолгоо. GovStack энэ блокт API тест нийтлээгүй. Тестүүд `apps/esignature/esignature_test.go`,
`apps/esignature/eidmongolia_test.go`-д бий.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| 6.2 Түлхүүр иргэний төхөөрөмжид, гаргаж авах боломжгүй, PIN-тэй | e-ID апп хангадаг | Блокт иргэний түлхүүр байхгүй, PIN авдаггүй: `TestAPhoneSignsForEIDMongolia` |
| 6.3 Гарын үсэг бүрд RFC 3161 цагийн тэмдэг | Хангасан | `TestAPersonSignsAHashByPseudonym`, `TestATimeStampOfAnotherSignatureIsNotTaken`, `TestTheAuthoritysOutageCostsNoSignature` |
| 6.4 Гэрчилгээ олгогч байгууллага | Хэсэгчлэн | Иргэний гэрчилгээг eidmongolia.mn үндэсний root-ийн дор олгодог. Блок түүнийг ашиглах боловч өөрөө олгохгүй |
| 6.5 Төхөөрөмж бүртгүүлэх, түүгээр зурах | Хангасан | `TestAPersonSignsAHashByPseudonym`, `TestAPseudonymIsOnePersons` |
| 6.5 Identity блокоор нэвтэрч нэг удаа зурах | Хэсэгчлэн | `TestSomebodyWithoutAPseudonymSignsOnce`. Нэг удаад зориулж үүсгэсэн биш, утсан дээрх иргэний өөрийн түлхүүрээр зурна |
| 6.5 Нэвтрэхгүйгээр псевдонимоор зурах | Хангасан | `TestAPersonSignsAHashByPseudonym` |
| 6.5 Гарын үсгийн бүх төрөл | Хэсэгчлэн | PAdES-д бүтэн баримт: `TestAnotherSystemHasADocumentSignedAndChecksIt`. XAdES, CAdES, JWS, ASiC-д гарын үсэг, гэрчилгээ, цагийн тэмдгийг өгөх ба дуудагчийн номын сан нийлүүлнэ. SHA-3, BLAKE2B дээр зурах боломжгүй: `TestAHashThatNobodyCanSignIsRefused` |
| 6.5 Хуудас руу илгээх, буцаах | Хангасан | `TestAPersonWritesTheirPseudonymOnThePage`, `TestCallbacksAreHTTPSAndOneClients` |
| 6.6, 5.2 Бүх үйлдэл засвал мэдэгдэх түүхэнд, гүйлгээний нотолгоо | Хангасан | `TestTheLogProvesWhatWasSigned` |
| 6.7 Гэрчилгээг харах, түр зогсоох, хүчингүй болгох, шалтгаантай нь; иргэн өөрийнхөө харна | Хэсэгчлэн | `TestAPersonRulesTheirCertificates`. Эндээс хүчингүй болгосон нь энэ блокт үйлчилнэ. Үндэсний түвшинд e-ID апп дотор хийдэг бөгөөд шалтгаан нь энд мэдэгдэхгүй |
| 6.8 Амжилттай, амжилтгүй бүрийг имэйл, SMS-ээр мэдэгдэх | Хангасан | `TestPeopleAreToldWhatCameOfIt`. Иргэн эсвэл дуудагч систем хаяг өгсөн үед Messaging блокоор илгээнэ |
| 5.3 Хувийн нууц | Хангасан | `TestTheDatabaseDoesNotSayWhoSignedWhat` |
| 5.4 Мөрдөх боломж, логт эмзэг мэдээлэл байхгүй | Хангасан | `backend/pkg/blocksdk`: хүсэлтийн дугаар, route-ийн загвар. Бодит хаягийг бичдэггүй |

Хангаагүй:

- 6.1, 5.1: нэг гарын үсэгт түлхүүр үүсгэдэг тусгай төхөөрөмж (HSM, FIPS 140-2 level 3). Блок иргэнд
  түлхүүр үүсгэдэггүй. eidmongolia.mn-ий өөрийнх нь төхөөрөмж хангадаг эсэхэд тэдний нотолгоо
  хэрэгтэй, бидэнд хараахан байхгүй.
- CSR-ээр гэрчилгээ авах (`/cert/create`): үндэсний байгууллага өөр системээс CSR авдаггүй.
- Төлбөр, заавал биш: `X-GovStack-PaymentToken`-ыг үл тооно.

eidmongolia.mn болон түүний цагийн тэмдгийн серверийн холболтыг тэдэн шиг гарын үсэг зурдаг дуураймал
дээр шалгасан. Жинхэнэ дээр нь хараахан шалгаагүй, үүнд тэнд бүртгүүлэх хэрэгтэй.

### Messaging

[Messaging тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-messaging/blob/main/spec/6-functional-requirements.md) үүргийн шаардлагууд ба
нотолгоо. Тестүүд `apps/messaging/messaging_test.go`-д бий.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| 6.1.1 Дараалал: яаралтай нь түрүүнд, бусад нь ирсэн дарааллаар, hash ба давтагдашгүй дугаар | Хангасан | `TestAnEmergencyGoesFirstAndTheRestInOrder`, `TestTheSameRequestTwiceIsOneMessage` |
| 6.1.2 Шалгалт, давхардал, стандарт алдаа | Хангасан | `TestWhatIsWrongIsRefusedBeforeItIsQueued`, `TestTheSameRequestTwiceIsOneMessage` |
| 6.1.3 Хуваарь: багц, давталт, хурдны хязгаар, дахин илгээх | Хангасан | `TestAMessageWaitsForItsTimeAndRepeats`, `TestARelayThatIsBusyIsAskedAgainAndThenGivenUp`, `EMAIL_PER_SECOND` |
| 6.2.1 Хүсэлт: нэвтрэлт, хэмжээ ба оролтын шалгалт, хязгаар, дуудлага бүрийн лог | Хангасан | Систем бүрийн түлхүүр ба эрх, минутын хязгаар, `backend/pkg/blocksdk` ба түүний тестүүд |
| 6.2.2 Багц: мессеж бүр тусдаа бичлэг | Хангасан | `TestABatchIsAMessageForEachRecipient` |
| 6.2.3 Эмзэг мэдээлэлгүй аудит | Хангасан | `TestAnEmailArrivesAndLeavesNothingBehind` |

Мөн тодорхойлолтын 5-р хэсэг бүтээгдэхүүнийг хэрхэн бүтээхийг шаарддаг. Түүнээс дараахыг
хангаагүй: UPDATE, DELETE-гүй өгөгдлийн сан (5.1.1; блок хүрсэн мессежийн агуулгыг устгадаг,
үүнийг 5.1.8 шаарддаг), төгсгөл хоорондын шифрлэлт (5.1.9; агуулга өгөгдлийн санд болон мэйл
сервер хүртэл шифрлэгдсэн), хугацаат цуваа хэлбэрийн, хадгалах хугацаатай аудит (5.1.10),
бүтэцгүй өгөгдөлд Elasticsearch (5.1.20).

### Consent

[Consent тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-consent/blob/main/spec/6-functional-requirements.md) шаардлагууд ба нотолгоо.
Тестүүд `apps/consent/consent_test.go`-д бий.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| 6.1 Байгаа эсвэл шинэ бодлогоор гэрээ үүсгэх, хувилбарыг хянах | Хангасан | `TestAnAgreementIsUnderVersionControl` |
| 6.1 Гэрээг харах, өөрчлөх, дуусгавар болгох | Хангасан | `TestAnAgreementIsUnderVersionControl` |
| 6.1 Гэрээ, бодлого, бичлэгийн өөрчлөлт бүр гарын үсэгтэй, засвал мэдэгдэх хувилбарт | Хангасан | `TestRevisionsCannotBeTamperedWith`, `TestManyAtOnceMakeOneChain` |
| 6.1 Иргэнд мэдэгдэхийг асаах, унтраах (зөвлөмж: мэдэгдэх) | Хангасан | `TestPeopleAreToldOfAChangeUnlessItIsTurnedOff` |
| 6.1 Админы үйлдэл бүрийг логд бичих | Хангасан | `TestAnAgreementIsUnderVersionControl` |
| 6.2 Гэрээг харах, зөвшөөрөх эсвэл гарын үсэг зурах, татгалзах | Хангасан | `TestAPersonAgreesAndTakesItBack`, `TestAPersonSignsWithTheirCertificate` |
| 6.2 Иргэний үйлдэл бүрийг логд бичих | Хангасан | `TestAPersonAgreesAndTakesItBack` |
| 6.2 Иргэн мэдэгдлийг асаах, унтраах | Хангасан | `TestPeopleAreToldOfAChangeUnlessItIsTurnedOff` |
| 6.3 Засвал мэдэгдэх лог, хуваалцсан гэрээг харах, шалгах | Хангасан | `TestRevisionsCannotBeTamperedWith` |
| 6.3 Бүх зүйлийн хувилбарын түүхийг шүүх, эрэмбэлэх | Хангасан | `TestAnAuditorFiltersAndSorts` |
| 5.1.1 Хувийн мэдээллийг нууцлах | Хангасан | `TestWhoAPersonIsElsewhereIsNotReadable`, `TestAKeyOpensOnlyItsPartOfTheBlock` |
| 5.1.2 Өөрчлөлт бүрийг цаг, хүн, байгууллагатай нь | Хангасан | `TestAnAgreementIsUnderVersionControl`. Дуудаж байгаа систем ажилтнаа `X-ConsentBB-User`-т нэрлэнэ |

Хангаагүй, эсвэл дутуу зүйлс:

- 5.2.1 түлхүүр юу хийж болохыг Identity блок хэлэхийг шаарддаг. Энд блок бүр түлхүүр,
  эрхээ өөрөө хадгална: Identity блок системийн биш, хүний тухай.
- Блок өөрчлөлтийг хэнд мэдэгдэхийг зарлана. Мессежийг нь хаягийг нь мэддэг систем илгээнэ.
- Админ API-аар ажиллана. Блокийн өөрийнх нь хуудсанд зөвхөн түлхүүр, аудит бий.
- Нэг бичлэгт хэд хэдэн гарын үсэг (`pending more signatures`), мөн `compatibleWithVersion`-ыг
  авахгүй. Тодорхойлолтод нь энэ хоёр дуусаагүй байгаа.

### Registries

[Digital Registries тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-digital-registries/blob/main/spec/6-functional-requirements.md) шаардлагууд ба
нотолгоо. Тестүүд `apps/registries`-д бий. "Блокийн хуудас" нь аналистын хуудас бөгөөд түүнийг
скриптээр туршсан, CI-д ажилладаггүй.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| DRS-1 Бүртгэл үүсгэх: нэр, код, схем, тайлбар мэдээлэл, төлөв | Хэсэгчлэн | `TestGovStacksDatabaseAPI`, `TestStatisticsDocumentAndRetention`. Хадгалалт үргэлж PostgreSQL: мөр, багана, баримтын сангаас сонгохгүй |
| DRS-2 Олон бүртгэл, талбараар холбох, бичлэгээс холбоотой руу нь үсрэх | Хангасан | `TestLinksHold`, `TestRelationsAreFollowed`, `TestRelationsShowWhatIsGranted`. Блокийн хуудас. Олноос олонд холбох харилцаа нь өөрийн талбартай тусдаа бүртгэлийн бичлэг болно |
| DRS-3 Талбарын төрлүүд, жагсаалт, бүлэг, файл, каталогтой нь | Хангасан | `TestARecordIsWrittenAndFound`, `TestWhatIsWrongIsRefused`, `TestFiles` |
| DRS-4 Нийтлэх, хувилбар, хуучин хувилбар нэг өгөгдөл дээр, юу эвдрэх | Хангасан | `TestASchemaGrows` |
| DRS-5, 31 Бүртгэл бүрд API: үйлчилгээг нуух, устгах, хуулах, хязгаарлах | Хангасан | `TestACallerSeesOnlyWhatWasGranted`, `TestManyAreDeletedOrNone` |
| DRS-6 Үйлчилгээ, бичлэг, талбараар, нөхцөлтэй эрх | Хэсэгчлэн | `TestACallerSeesOnlyWhatWasGranted`, `TestAPersonSeesTheirOwn`, `TestARoleIsGivenForManyDatabases`, `TestStaffHaveTheirOwnRights`, `TestMembersOfTheWorkspace`, `TestSomebodyActsForAnother`, `TestAConsentIsCheckedEachTime`. Доор үзнэ үү |
| DRS-7 Бүх үйлдэл логт, хайж болно, гинжтэй | Хангасан | `TestTheLogIsAChain` |
| DRS-8, 35, 37 Иргэний мэдээллийг хэн уншсан, иргэнд өөрт нь ч | Хангасан | `TestAPersonSeesTheirOwn` |
| DRS-9 Бүртгэлийн харагдац, нээлттэй өгөгдөл болгож (заавал биш) | Хангасан | `TestACallerSeesOnlyWhatWasGranted` |
| DRS-10, 11 Схемийг JSON, YAML-аар гаргах, оруулах | Хангасан | `TestASchemaGrows`. Заавал биш XLS байхгүй |
| DRS-12, 26, 36 Статистик: хугацаагаар, талбараар, ашиглалтаар | Хангасан | `TestStatisticsDocumentAndRetention`. Өөр систем өгөгдлийг API, экспортоор авна. Заавал биш самбар угсрах хэсэг байхгүй |
| DRS-13, 14 Хувийн мэдээлэл, эзнийг нь тэмдэглэх (заавал биш) | Хангасан | `TestAPersonSeesTheirOwn` |
| DRS-15, 18 Нууц талбар, бүртгэлийн өөрийн түлхүүрээр шифрлэсэн | Хангасан | `TestSecretsAreForTheKey` |
| DRS-16, 21 Схем, бичлэг, баримт, өөрчлөлт, уншсан хүнийг харах | Хангасан | `TestTheLogIsAChain`, `TestFiles`. Блокийн хуудас |
| DRS-17 Талбарын шинж, триггер | Хангасан | `TestARecordIsWrittenAndFound`, `TestWhatIsWrongIsRefused`, `TestATriggerRunsAScript`. JavaScript-ийг блокт тусгайлан асаасан үед л ажиллуулна |
| DRS-19 Бүртгэл хооронд, бусад системтэй автомат солилцоо | Хангасан | `TestAutomations` |
| DRS-20 Схемийн загвар (заавал биш) | Хэсэгчлэн | `TestASchemaGrows`. Схемийг хуулж, оруулж болно. Загварын дэлгүүр байхгүй |
| DRS-22, 23 Хүснэгтэд, бичлэг дээр засах, хайх, шүүх, эрэмбэлэх | Хангасан | `TestAListIsSearched`. Блокийн хуудас |
| DRS-24, 25 Импорт, экспорт | Хангасан | `TestImportAndExport`. Хүснэгт нь XLSX, хуучин XLS биш |
| DRS-27 Бичлэгийг холбоосоор хуваалцах | Хангасан | `TestSharedLinks`, `TestSharedLinksForSome`. И-мэйлээр биш, аюулгүй хаягаар: тодорхойлолт хоёрын аль нэгийг шаарддаг. Хуудсыг зөвхөн үзэх тул усан тэмдэг нь хуудсан дээрээ байна |
| DRS-28, 29, 30, 32 Бүртгэлийг API-аар үүсгэх, нийтлэх, унших | Хангасан | `TestGovStacksDatabaseAPI`, `TestASchemaGrows` |
| DRS-33 Нээлттэй API-аар үүсгэх, унших, өөрчлөх, устгах, хайх | Хангасан | `TestARecordIsWrittenAndFound`, `TestAListIsSearched` |
| DRS-34 API бүрийн тайлбар, талбар, жишээтэй нь | Хангасан | `TestStatisticsDocumentAndRetention`, `TestTheOpenAPIDocumentIsTheRoutes` |

Хангаагүй:

- 1: мөр, багана, баримтын сангаас сонгох. Бүртгэл бүр PostgreSQL-д, бүхэлдээ индекстэй баримт
  хэлбэрээр хадгалагдана.
- 6: бүртгэлийг удирдах эрх нь түлхүүрт эсвэл блокийн админд байна. Хүн, бүлэгт бичлэгийн эрх олгож
  болох ба бүртгэлийг өөрийг нь удирдуулахгүй.
- 20: схемийн загварын дэлгүүр. Заавал биш.

GovStack-ийн ес тест давахгүй:

- `data_delete`-ийн 4 нь хаяг доторх `{id}`-г бөглөлгүй илгээгээд бичлэг устахыг хүлээдэг.
- `data_update`-ийн 4 нь хүсэлтээ нэгээс олон удаа илгээдэг. Эхнийх нь бичлэгийг өөрчилдөг тул
  дараагийнх нь өмнөх утгаар нь хайгаад олохгүй.
- `db_modify` нь "some object", "some string" гэсэн төрөлтэй схем илгээдэг. Тийм бүртгэлийг ашиглах
  боломжгүй тул хүлээж авахгүй.

### Workflow

[Workflow тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-workflow/blob/main/spec/6-functional-requirements.md) шаардлага, түүний нийтлэг шаардлагууд ба нотолгоо. Тестүүд
`apps/workflow`-д бий. "Блокийн хуудас" нь админы хуудас бөгөөд түүнийг хөтөч дээр скриптээр туршсан,
CI-д ажилладаггүй.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| 6.1 Процессыг хуудсанд зурах, зургаас BPMN гаргах | Хангасан | `TestAModelComesBackFromBPMN`. Блокийн хуудас |
| 6.1 Алхам, баримт, сум, эгнээ, тайлбар | Хангасан | `TestAModelComesBackFromBPMN`, `TestOtherToolsFiles`. Баримт, эгнээ, мессежийн сум, тайлбар нь BPMN-ийн адил зөвхөн зурагдана |
| 6.1 Өргөтгөсөн элементүүд (зөвлөмж) | Хэсэгчлэн | `TestAReminderDoesNotEndTheTask`, `TestLoops`, `TestALoopGoesOnAsLongAsItsConditionHolds`, `TestTheFirstRuleThatHoldsDecides`, `TestAnEventSubProcessEndsWhatIsAroundIt`, `TestAConditionComesWhenAValueMakesItTrue`, `TestAnEscalationTellsWhatIsAround`, `TestWhatWasDoneIsUndoneBackwards`, `TestATransactionThatIsCancelledUndoesWhatItDid`, `TestALinkGoesOnWhereItIsCaught`, `TestAWithdrawnApplicationIsPaidBack`, `TestWhatCannotBeRunIsRefused`. Доор үзнэ үү |
| 6.1 Салаа: аль нэг, түрүүлсэн үйл явдал, хэд хэдэн, зэрэг (зөвлөмж) | Хангасан | `TestGateways`, `TestAnInclusiveJoinWaitsForWhatCanStillCome`, `TestAnEventGatewayTakesTheFirst` |
| 6.1 Ямар ч програмыг алхам болгох, скрипт | Хангасан | `TestACallIsMadeOnceAndTriedAgain`, `TestAProcessThatNeverWaitsIsStopped`. Програмыг HTTPS-ээр дуудна, скрипт нь JavaScript |
| 6.1 Эцгийнхээ утгыг хардаг дэд процесс | Хангасан | `TestSubProcessesSeeTheirParent` |
| 6.1 Дахин ашиглах процесс, утгыг нь зааж дамжуулах | Хангасан | `TestAProcessCallsAnother`, `TestProcessesThatStartEachOtherEnd` |
| 6.2 Процессыг, мөн зөв BPMN файлыг ажиллуулах | Хангасан | `TestGovStack`, `TestDrafts`. Ажиллахгүй элементтэй файлыг авахгүй |
| 6.2 API-аар утгатай нь эхлүүлж дугаар авах, хүлээхгүйгээр ч, дуустал нь ч | Хангасан | `TestAnswersAtOnce`, `TestAStartThatIsRepeatedStartsOnce`. Хамгийн ихдээ 50 секунд хүлээнэ |
| 6.2 Cron, цагаар эхлүүлэх, хуудсанд тохируулах | Хангасан | `TestTriggers`, `TestTimes`. Блокийн хуудас |
| 6.2 Өөр процесс дууссан эсвэл гацсаны дараа эхлүүлэх | Хангасан | `TestTriggers` |
| 6.2 Мессежийн сувагтай холбох (зөвлөмж) | Хангасан | `TestACallIsMadeOnceAndTriedAgain`. Messaging блок руу холболтоор |
| 6.2 Байгууллага хооронд, нэгж хооронд мессеж | Хангасан | `TestMessagesFindTheirInstance`, `TestAMessageAndItsWaitDoNotMiss`, `TestSignalsReachEverybody`. Өөр байгууллага руу HTTPS-ээр. Бодит X-Road дээр туршаагүй |
| 6.3 Бүх процессыг харах, удирдах, явц ба системийн төлөвийн самбар | Хангасан | `TestSystemsSeeOnlyWhatIsTheirs`, `TestACallIsMadeOnceAndTriedAgain`. Блокийн хуудас |
| 6.4 Процессыг асаах, унтраах, API-д харагдах | Хангасан | `TestMessagesFindTheirInstance`, `TestGovStack`. Хаяг нь GovStack-ийн API баримтынх шиг `/processes` |
| 6.5 Хэрэглэгч, эрх шинэчлэх, OpenIAM-тай нийцтэй | Хэсэгчлэн | `TestSCIM`, `TestTasksAreForWhoeverIsInTheGroup`. SCIM 2.0 стандартаар. OpenIAM-тай өөртэй нь туршаагүй |
| 5.1.1 Хувийн мэдээллийг хамгаалах | Хангасан | `TestNothingPersonalIsKeptAsItIs`, `TestSystemsSeeOnlyWhatIsTheirs` |
| 5.1.2 Цаг, хэрэглэгч, байгууллагатай лог | Хангасан | `TestNothingPersonalIsKeptAsItIs`, `TestSystemsSeeOnlyWhatIsTheirs` |
| 5.1.4 Хэд хэдэн хуулбар нэг зүйлийг хоёр хийхгүй | Хангасан | `TestTimersAreOnTimeAndOnce`, `TestAStartThatIsRepeatedStartsOnce`. Дуудлагын дунд хуулбар унтарвал ижил `Idempotency-Key`-тэй давтагдаж болно |

Хангаагүй: BPMN-ийн өргөтгөсөн элементүүдээс ad-hoc sub-process, complex gateway, хэд хэдэн төрөлтэй
үйл явдал, мөн процессыг нөхцөлөөр эхлүүлэх. Бүгд зөвлөмж. Эхний гурвын аль нэгтэй файлыг нэрийг нь
хэлээд авахгүй, сүүлийнхтэй процесс нийтлэгдэхгүй. Escalation дуудсан процесст хүрэхгүй, compensation-ыг
үргэлж хүлээнэ, дуудсан өөр процесс зөвхөн дуудсан алхамд нь холбосон ажлаар буцаагдана. Дүрмийн хүснэгт
нь блокийн өөрийнх, DMN биш.

Business rule task, event sub-process, transaction, compensation, standard loop, conditional, link,
escalation-ыг хуудсыг хөтөч дээр туршсаны дараа нэмсэн. Хуудсан дээр эдгээрийг товчийг нь дардаг
скриптээр, хөтөчгүйгээр (jsdom) туршсан, хөтөч дээр хараахан туршаагүй.

GovStack-ийн 18 тестээс 12 нь юу хариулснаас үл хамааран давах боломжгүй:

- `start-instance`, `stop-instance`-ийн 6 нь хоёр удаа тодорхойлсон алхам ашигладаг тул тестийн хэрэгсэл
  алийг нь ажиллуулахаа мэдэхгүй. Дээр нь GovStack-ийн API-д байхгүй `/processes/…/stop` хаягийг
  дууддаг.
- 4 нь хариуны талбаруудыг хэзээ ч ирэхгүй дуудлага хүлээдэг алхмаар шалгадаг тул хугацаа нь дуусдаг.
  Түүний хайдаг бүх талбар хариунд байгаа.
- 2 нь сая 200 хариу авсан хүсэлтээ дахин илгээгээд 400 хүлээдэг.

### Registration

[Registration тодорхойлолтын](https://github.com/GovStackWorkingGroup/bb-registration/blob/main/spec/6-functional-requirements.md) шаардлага, түүний нийтлэг шаардлагууд ба нотолгоо. Тестүүд
`apps/registration`-д бий. "Портал" нь өргөдөл гаргагчийн, "Блокийн хуудас" нь ажилтан, зохион
бүтээгчийн хуудас. Хоёуланг нь хөтөч дээр скриптээр туршсан, CI-д ажилладаггүй.

| Шаардлага | Байдал | Нотолгоо |
| --- | --- | --- |
| 6.1 Нэвтэрсэн өргөдөл гаргагчийн самбар | Хангасан | `TestSigningInAtThePortal`. Портал |
| 6.1 Алхам алхмаар: заавар, маягт, баримт, төлбөр, илгээх | Хангасан | `TestFromTheFormToTheCertificate`. Портал |
| 6.1 Ноорог: хадгалах, үргэлжлүүлэх, устгах, жагсаах | Хангасан | `TestFromTheFormToTheCertificate`. Портал |
| 6.1 Аль бүртгэл хамаарах, аль нь заавал болох | Хангасан | `TestTheJudgement` |
| 6.1 Баримтыг нэг л удаа асуух, оруулах эсвэл аваачих | Хангасан | `TestTheJudgement`, `TestFromTheFormToTheCertificate` |
| 6.1 Төлбөр: эхэнд, дунд, төгсгөлд, онлайн, бэлнээр, нийт дүн, тус бүрээр | Хэсэгчлэн | `TestPayingOnline`, `TestAFeeBeforeARoleAndOneAtTheEnd`, `TestCashAtTheDesk`, `TestAFeeCanWaitForTheDeskThatTakesCash`. Төлбөрийн системийн дуураймал дээр туршсан, бодитой нь хараахан холбоогүй |
| 6.1 Илгээх, төлөв, түүх, гэрчилгээг харах, засаад дахин илгээх | Хангасан | `TestFromTheFormToTheCertificate`, `TestSentBackEverybodyBeginsAgain`. Портал |
| 6.1 QR код, зураасан кодыг талбарт унших (зөвлөмж) | Хангасан | `TestReadingACodeFromAPicture` |
| 6.2 Үүрэг, байгууллагаар даалгавар харах, өөртөө авах | Хангасан | `TestFromTheFormToTheCertificate`, `TestTwoDecisionsAtOnce`. Блокийн хуудас |
| 6.2 Өргөдлийг түүхтэй нь, зөвхөн үүрэгт хэрэгтэйг харах | Хангасан | `TestFromTheFormToTheCertificate`. Блокийн хуудас |
| 6.2 Зөвшөөрөх, татгалзах, бурууг тэмдэглэж буцаах | Хангасан | `TestFromTheFormToTheCertificate`, `TestSentBackEverybodyBeginsAgain` |
| 6.2 Гэрчилгээ хэвлэх, гарын үсэг зурах, оруулах | Хангасан | `TestFromTheFormToTheCertificate`. Гарын үсэгтэй файлыг оруулна. Блок дотор гарын үсэг зурахгүй |
| 6.2 Хариултыг засах, өөрчлөлт нь тэмдэгтэй | Хангасан | `TestFromTheFormToTheCertificate`. Блокийн хуудас |
| 6.2 Ажилтан, өргөдөл гаргагчийн бичилцээ, бусад сувгаар ч | Хангасан | `TestApplicantsAreTold`, `TestFromTheFormToTheCertificate`. Мэдэгдэл Messaging блокоор явна |
| 6.3.1 Үйлчилгээ, бүртгэл, хэнд хамаарах, үр дүн, баримт, төлбөр, өгөгдөл | Хангасан | `TestTheJudgement`, `TestFaultsOfAService`. Блокийн хуудас |
| 6.3.1 Нэг үйлчилгээнд хэд хэдэн бүртгэл, давхар асуухгүй | Хангасан | `TestTheJudgement` |
| 6.3.1 AND, OR-оор холбох шинж, функцууд | Хангасан | `TestFormulas`, `TestTheJudgement` |
| 6.3.1 Бичвэр, зураг, талбар, QR кодтой загвар, PDF | Хангасан | `TestFromTheFormToTheCertificate`. Блокийн хуудас |
| 6.3.2 Дэлгэц, талбар, бүлгийг чирж байрлуулах | Хангасан | `TestTheExampleHasNoFaults`. Блокийн хуудас |
| 6.3.2 Хүн, автомат алхам, дараалал, шийдвэр, зургаар | Хангасан | `TestRolesAtOnceAndOneThatWaits`, `TestABotAsksAnotherSystem`. Блокийн хуудас |
| 6.3.2 Үйлдэл, томьёо | Хангасан | `TestABotAsksAnotherSystem`, `TestFormulas` |
| 6.3.2 Урьдчилж харах, турших, гаргах, оруулах | Хангасан | `TestATrialIsNobodys`, `TestTheOldVersionStaysForWhatWasBegun`. Блокийн хуудас |
| 6.3.2 Бичвэрийг дуугаар унших (зөвлөмж) | Хангасан | Портал, хөтчид байгаа хоолойгоор |
| 6.3.3 Талбарыг, мөн өөр системээр, бүхлээр нь шалгах | Хангасан | `TestTheJudgement`, `TestABotAsksAnotherSystem` |
| 5.1.1 Бүх үйлдлийн лог, нэг жил эсвэл тохируулснаар | Хангасан | `TestNothingPersonalIsKeptAsItIs` |
| 5.1.2 Хэрэглэгч, эрх шинэчлэх | Хангасан | `TestSystemsSeeWhatIsTheirs`. SCIM 2.0 стандартаар |
| 5.1.3 Хэд хэдэн хэл, хүртээмж | Хэсэгчлэн | Үйлчилгээ ямар ч хэлтэй, портал хоёр хэлтэй, админы хуудас монгол. Хүртээмжийг мэргэжлийн шалгалтаар үзээгүй |
| 5.1.4 Information Mediator, gateway-гээр дамжих | Хэсэгчлэн | `TestSystemsSeeWhatIsTheirs`. Толгойг нь авч логт бичнэ. Бодит X-Road дээр туршаагүй |

Хангаагүй: дуут хөтөч, энэ нь заавал биш. Ажлын дарааллыг алхмын зургаар харуулдаг ба зөвлөмж болгосон
BPMN-ээр биш: түүнд Workflow блок бий.

GovStack-ийн 49 тестээс 6 нь давдаггүй:

- `data_statistics`-ийн 4 нь параметрээ хаягт хоёр удаа залгадаг тул `timeframe=day?startDate=…` болдог. Хаяг
  зөв бол ижил асуултад хариулдаг.
- `applicant_complete_task:15`-ийн даалгаврын дугаарт `#` байгаа тул хаягийн үлдсэн хэсэг тасардаг. Үлдсэн
  хаяг нь GovStack-ийн API-д байхгүй үйлдэл.
- `services_serviceid:5` нь `/services/{serviceId}`-ээс жагсаалт хүлээдэг. GovStack-ийн API баримтад тэнд нэг
  үйлчилгээ гэж бий.
