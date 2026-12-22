# Notes

**Монгол** · [English](README.en.md)

Nexus-ийн анхны өөрийн app. Гуравдагч этгээдийн app-д олгодог гэрээн дээр яг адилхан
бичигдсэн ([App-ууд](../../docs/APPS.md)): өөрийн сайт дээр ажиллаж, Nexus-д нэвтэрсэн
хүний нэрийн өмнөөс гурван гадаргуутай.

| Гадаргуу | Яаж |
| --- | --- |
| Tab | Shell iframe-д нээнэ; `/app-sdk.js`-ээс launch token авч `/api/notes`-д дамжуулна. App токеныг платформын JWKS-ээр шалгана (`appsdk.Verifier.Verify`) |
| Tools | Туслах `/mcp`-г дуудна (`list_notes`, `add_note`). Платформ энэ app-д тухайн хүний нэрээр олгосон access token ирнэ; app платформаас introspect хийж асууна (`appsdk.Verifier.Introspect`). `add_note` төлөв өөрчилдөг тул туслах хүнээс зөвшөөрөл авна |
| Link | Manifest-ийн `menus` |

Тэмдэглэл бүр (workspace, хэрэглэгч)-ийнх: нэг workspace-ийн өөр гишүүн харахгүй, устгахгүй.

## Ажиллуулах

```sh
docker exec local-pg createdb -U postgres notes
NEXUS_ISSUER=https://nexus.example.mn NOTES_CLIENT_ID=app_gerege_notes \
DATABASE_URL=postgres://postgres:postgrespassword@localhost:5432/notes PORT=8095 go run .
```

`TLS_CERT_FILE`, `TLS_KEY_FILE` өгвөл өөрөө HTTPS-ээр үйлчилнэ (платформ tool-ыг зөвхөн https-ээр дуудна).

## Локал e2e

1. Өөрийн CA болон `localhost`-ийн гэрчилгээ үүсгэнэ (openssl). Notes-ийг `PORT=8443 TLS_CERT_FILE=… TLS_KEY_FILE=…`-ээр ажиллуулна.
2. Платформыг `APP_CATALOG_PATH` (manifest-ийн хаягуудыг `https://localhost:8443` болгосон catalog),
   `INTEGRATION_ALLOW_PRIVATE_TARGETS=1`, `SSL_CERT_FILE=<ca.pem>`, `GODEBUG=x509sslcertoverrideplatform=1`
   (Go 1.26 module macOS дээр `SSL_CERT_FILE`-ийг анхдагчаар уншдаггүй) тохиргоотой асаана.
   LLM-ийн оронд `GEMINI_API_BASE`-ийг tool дууддаг хуурамч сервер рүү заана.
3. `/admin` → App Store → Notes-ийг санал болгоно. `apps.isolation`-ийг түр `warn` болгоно (localhost нь
   платформтой ижил сайт). Дараа нь `/apps`-аас суулгаад нээнэ. Шалгаж дууссаны дараа `enforce` болгож буцаана.

Тест: `NOTES_TEST_DATABASE_URL=postgres://postgres:postgrespassword@localhost:5432/notes_app_test?sslmode=disable go test ./...`
