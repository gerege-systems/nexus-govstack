# Каталог

**Монгол** · [English](README.en.md)

Платформтой хамт ирдэг app-ын каталог. Сервер асахдаа `APP_CATALOG_PATH`-аас
(`catalog/apps.json`) уншиж, manifest бүрийг `config.PlatformVersion`-той тулгана.
`backend/cmd/publish-catalog` мөн ижил кодоор (`appcatalog.LoadFile`) уншиж, App Store-ийн
хяналтын дараалалд илгээнэ. App нийтлэгч түүнийг өөрийн CI-аас ажиллуулна:

```sh
cd backend
go run ./cmd/publish-catalog -h      # боломжит тохиргоонууд
```

| Зам | Агуулга |
| --- | --- |
| `apps.json` | Энэ суулгацын санал болгож болох app-ууд. Одоо `[]`, app бүр distribution-ийн каталогоос ирнэ |
| `manifests/example-external.json` | Гадаад (SSO-оор нээгддэг) app-ын manifest-ийн жишээ. `apps.json` түүнийг нэрлээгүй тул ачаалагдахгүй |
| `chronicle/<slug>.json` | App-ын хувилбар бүрийн тэмдэглэл. Ачаалахад manifest-ийн `release_notes` болно |

## App нэмэх

1. `manifests/example-external.json`-ийг загвар болгон хуулж, нэр, хаяг, `sso_client_id`,
   scope-уудаа бичнэ. Талбаруудыг [App-ууд](../docs/APPS.md)-д тайлбарласан, дүрэм нь
   `backend/pkg/catalog`-д бий. Slug болон эрхийн код нэг л app-ынх байна, `package`-ийн
   slug `-tenant`-аар төгсөж болохгүй.
2. `apps.json`-д бичлэгийг нэмнэ, эсвэл өөрийн файлыг `APP_CATALOG_PATH`-аар заана.
3. Серверийг дахин асаана. Буруу manifest-ийг логт шалтгаантай нь хэлнэ.
4. `/admin` → App Store дээр санал болгоно. Үүний дараа хүмүүс суулгаж чадна.

## Яагаад `apps.json` хоосон вэ

Платформ нэг ч бизнес app-гүйгээр ажиллах ёстой ([Бүтэц](../docs/ARCHITECTURE.md)). Сүүлчийн
app 2026-08-25-нд App Store руу гарсан. 2026-09-21-нээс 10-25 хүртэл ганц бичлэг, API
гарц байсан. Түүнийг хассанаар `apps.json` дахин `[]` болсон.

Distribution өөрийн `catalog/apps.json`-ийг image барихдаа энэ каталогтой нийлүүлнэ, жишээ
нь `jq -s 'add | unique_by(.id)'`.

## Идэвхгүй chronicle файлууд

`chronicle/contacts.json`, `chronicle/ai.json`-ийн app-ууд каталогт байхгүй. Тэр хувилбарууд
бодитоор гарсан тул түүхийг нь зориуд үлдээсэн. `catalog.LoadChronicleFile`
(`backend/pkg/catalog`) зөвхөн `apps.json`-д байгаа slug-ийн файлыг нээдэг тул тэднийг юу ч
уншдаггүй. Шинэ app ижил slug авбал хуучин түүх нь дээр нь үргэлжилнэ.
