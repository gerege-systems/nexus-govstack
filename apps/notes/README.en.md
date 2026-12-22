# Notes

[Монгол](README.md) · **English**

The first app of Nexus's own, written on exactly the contract other people's apps get
([Apps](../../docs/APPS.en.md)). It runs on its own site and works on behalf of the
person signed in to Nexus, on three surfaces.

| Surface | How |
| --- | --- |
| Tab | The shell opens it in an iframe. It takes the launch token from `/app-sdk.js` and hands it to `/api/notes`, where the app checks it against the platform's JWKS (`appsdk.Verifier.Verify`) |
| Tools | The assistant calls `/mcp` (`list_notes`, `add_note`) with an access token the platform issued to this app for that person. The app asks the platform about it by introspection (`appsdk.Verifier.Introspect`). `add_note` changes something, so the assistant asks the person first |
| Link | `menus` in the manifest |

A note belongs to a workspace and a person: another member of the workspace can neither
see nor delete it.

## Run it

```sh
docker exec local-pg createdb -U postgres notes
NEXUS_ISSUER=https://nexus.example.mn NOTES_CLIENT_ID=app_gerege_notes \
DATABASE_URL=postgres://postgres:postgrespassword@localhost:5432/notes PORT=8095 go run .
```

With `TLS_CERT_FILE` and `TLS_KEY_FILE` it serves HTTPS itself (the platform calls tools
over HTTPS only).

## The whole way, on your machine

1. Make a CA of your own and a certificate for `localhost` (openssl). Run Notes with
   `PORT=8443 TLS_CERT_FILE=… TLS_KEY_FILE=…`.
2. Start the platform with `APP_CATALOG_PATH` (a catalogue whose manifest addresses are
   `https://localhost:8443`), `INTEGRATION_ALLOW_PRIVATE_TARGETS=1`,
   `SSL_CERT_FILE=<ca.pem>` and `GODEBUG=x509sslcertoverrideplatform=1` (a Go 1.26 module
   does not read `SSL_CERT_FILE` on macOS by default). In place of a model, point
   `GEMINI_API_BASE` at a stand-in server that calls tools.
3. Offer Notes at `/admin`, App Store. Set `apps.isolation` to `warn` for the time being
   (localhost is the same site as the platform). Then install it at `/apps` and open it. Set
   it back to `enforce` when you are done.

Tests: `NOTES_TEST_DATABASE_URL=postgres://postgres:postgrespassword@localhost:5432/notes_app_test?sslmode=disable go test ./...`
