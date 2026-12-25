# Өөрчлөлтийн түүх

**Монгол** · [English](CHANGELOG.en.md)

Платформыг ажиллуулдаг, API-г нь дууддаг хүнд мэдрэгдэх өөрчлөлтүүд. Хувилбарын дугаар
[semantic versioning](https://semver.org)-ийг дагана.

## [Unreleased]

- Workflow BPMN-ийн илүү олон элементийг ажиллуулна: business rule task, event sub-process, transaction,
  compensation, нөхцөлөөр давтах, мөн conditional, link, escalation үйл явдал.

## [0.1.0] - 2026-12-25

Apache 2.0 лицензтэй анхны нээлттэй эхийн хувилбар.

- API-ийн огноо, цаг ISO 8601 хэлбэртэй, UTC бүсээр.
- UTF-8 биш JSON body-г хүлээж авахгүй.
- `GET /api/v1/admin/users?q=`-ийн оронд `POST /api/v1/admin/users/search`.
- API өөрөө TLS 1.3-аар үйлчилж чадна: `TLS_CERT_FILE`, `TLS_KEY_FILE`.
- Бусад систем рүү хийх дуудлага TLS 1.3 шаардана. Хуучин хувилбарыг
  `OUTBOUND_TLS_MIN_VERSION=1.2`-оор зөвшөөрнө.
- e-ID руу mTLS-ээр ямагт TLS 1.3 дээр холбогдоно. Жишээ суулгац гэрчилгээг `deploy/certs`-ээс уншина.
- Хүчингүй болсон гэрчилгээтэй e-ID нэвтрэлтийг хүлээж авахгүй. Сервер `ocsp.eidmongolia.mn` руу
  хүрдэг байх ёстой. Хүрч чадаагүй үед яахыг `EID_REVOCATION` тогтооно.
- `GET /api/v1/conversations?q=`-ийн оронд `POST /api/v1/conversations/search`,
  `GET /api/v1/shares/{token}`-ийн оронд `POST /api/v1/shares/open`. Хуваалцах линк
  `/s#token` хэлбэртэй болсон, өмнөх линкүүд нээгдсээр байна.
- Баримтууд монгол, англи хоёр хэлтэй.
- Аюулгүй байдлын үйл явдлыг логт тусад нь тэмдэглэнэ, хувийн мэдээлэл оруулахгүй.
- GovStack-ийн building block хийх суурь (`backend/pkg/blocksdk`, `apps/new-block.sh`), мөн
  GovStack-ийн API тестүүд CI-д ажиллана.
- Messaging building block (`apps/messaging`).
- Consent building block (`apps/consent`).
- eidmongolia.mn дээр ажиллах Identity building block (`apps/identity`).
- eidmongolia.mn дээр ажиллах E-Signature building block (`apps/esignature`).
- Digital Registries building block (`apps/registries`).
- Workflow building block, өөрийн процессын хөдөлгүүр, BPMN зурагчтай (`apps/workflow`).
- Registration building block, үйлчилгээ зохион бүтээгч, портал, гэрчилгээтэй (`apps/registration`).
- Маш олон хүсэлт зэрэг ирэхэд Workflow, Identity гацахгүй болов.
- Жишээ суулгац, нөөцлөх ба сэргээх скрипт, OpenAPI баримт.
