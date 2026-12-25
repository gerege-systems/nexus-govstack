# The catalogue

[Монгол](README.md) · **English**

The catalogue of apps that comes with the platform. The server reads it at start from
`APP_CATALOG_PATH` (`catalog/apps.json`) and checks every manifest against
`config.PlatformVersion`. `backend/cmd/publish-catalog` reads it with the same code
(`appcatalog.LoadFile`) and submits it to the App Store's review queue. Whoever publishes
an app runs that from their own CI:

```sh
cd backend
go run ./cmd/publish-catalog -h      # what it takes
```

| Path | What |
| --- | --- |
| `apps.json` | The apps this deployment may offer. Now `[]`: every app comes from a distribution's catalogue |
| `manifests/example-external.json` | An example manifest of an external app, one opened through single sign-on. `apps.json` does not name it, so it is not loaded |
| `chronicle/<slug>.json` | Notes on each version of an app, which become the manifest's `release_notes` |

## Add an app

1. Copy `manifests/example-external.json` and put in the name, address, `sso_client_id` and
   scopes. [Apps](../docs/APPS.en.md) explains the fields, and the rules are in
   `backend/pkg/catalog`. A slug and a permission code belong to one app, and the slug of
   a `package` does not end in `-tenant`.
2. Add the entry to `apps.json`, or point `APP_CATALOG_PATH` at a file of your own.
3. Restart the server. The log says what is wrong with a manifest that is refused.
4. Offer it at `/admin`, App Store. After that people can install it.

## Why `apps.json` is empty

The platform has to run without a single business app
([Architecture](../docs/ARCHITECTURE.en.md)). The last one moved to the App Store on
2026-08-25. From 2026-09-21 to 10-25 there was one entry, the API gateway; it was removed
and `apps.json` is `[]` again.

A distribution merges its own `catalog/apps.json` with this one when it builds its image,
for example with `jq -s 'add | unique_by(.id)'`.

## Chronicles nothing reads

The apps of `chronicle/contacts.json` and `chronicle/ai.json` are not in the catalogue.
Those versions were really released, so their history stays. `catalog.LoadChronicleFile`
(`backend/pkg/catalog`) opens only the files of slugs in `apps.json`, so nothing reads
them. A new app that takes one of those slugs goes on from its history.
