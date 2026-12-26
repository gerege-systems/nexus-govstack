# Apps

[Монгол](APPS.md) · **English**

The platform knows one thing: an **app**. An app is a registered identity
(`client_id`), a manifest and the scopes it asks for. It can be hosted anywhere. The
platform keeps the registration, the permissions and the consent, and does not run the
app's code. This is the way app registrations work in Microsoft Entra and apps do on
Facebook.

Where an app shows up is called a surface. It is not a kind of app; it says what this
one can do:

| Surface | What it is | Where |
| --- | --- | --- |
| tab | Opens inside the shell, in a sandboxed frame on the app's own origin (manifest: `external.embed: "iframe"`) | `/apps/{slug}`, `POST /api/v1/tabs/{slug}` |
| link | The app's own site opens in a new tab and signs in with Gerege (`embed: "new_tab"`, the default) | `external.launch_url` |
| sign-in | Only an OAuth 2.0 / OIDC client: signs people in and reads what they agreed to | `/developer`, `/oauth2/*` |
| tools | The assistant calls the app's MCP tools on the person's behalf (`external.mcp_url`) | `internal/domain/apps/tools.go` |

## For the people who use them

- A GovStack building block (`"block": true` in its manifest) is on the page `/blocks`, every other app on `/apps`. Nothing else differs.
- `/apps` has three parts: your apps, apps you can add, and apps you gave access.
- A person adds their own apps (`/me/apps`). An administrator adds a team workspace's
  (`/workspace/apps`).
- Consent is separate for each workspace. A person can take it back at any time:
  `GET /api/v1/oauth2/grants`, `DELETE /api/v1/oauth2/grants/{client}`. That ends the
  consent and every token the app holds for that person in one statement, and touches
  nobody else's and no other workspace's.
- A team's administrator can consent once for all members (Microsoft Entra's “admin
  consent”): `GET/PUT/DELETE /api/v1/workspace/consents/{client}`. Members then see no
  consent screen. The scopes cannot go beyond the app's registration, and the consent
  holds in that workspace only, never in a personal one. Taking it back ends all of the
  app's tokens in that workspace.

## For developers

1. Register the app at `/developer` (`/api/v1/oauth-clients`) of the platform for developers. Only a
   platform with `developer` in `PLATFORM_PLACES` has this page and its API; people sign in to the
   app through that platform. Anybody can, in their
   personal workspace. In a team workspace it takes the `sso_clients.manage` permission.
2. The redirect address must be HTTPS, on a domain in the `oauth.redirect_hosts` setting
   (`/admin`, Settings; its default is the variable `OAUTH_REDIRECT_HOSTS`, whose own
   default is `open.gerege.mn`). `localhost` is allowed while developing.
3. Sign-in is authorization code with PKCE (S256). Somebody not signed in goes to
   `/login?next=`, and somebody who has not consented to `/oauth/consent`. The consent
   screen does not check the request itself: the server does, both when it describes the
   request and when it is answered.
4. An app with a server (confidential) gets a secret. It is shown once, when it is made
   or replaced.
5. Addresses: `GET /api/v1/oauth-clients/endpoints` (discovery, JWKS, token, userinfo).

### A first sign-in, step by step

1. Register the app at that platform's `/developer` and take its `client_id` and redirect address.
2. Make a random `code_verifier`; its SHA-256 in base64url is the `code_challenge`. Send
   the person's browser to:

   ```
   https://<platform>/oauth2/auth?response_type=code&client_id=<client_id>
     &redirect_uri=https%3A%2F%2Fapp.example.mn%2Fcallback
     &scope=openid%20profile&state=<random>
     &code_challenge=<challenge>&code_challenge_method=S256
   ```

3. Once they have signed in and agreed, they come back to the redirect address with
   `code` and `state`. Stop if `state` is not the one you sent.
4. Exchange the `code` for tokens. An app with a server sends its secret too:

   ```sh
   curl https://<nexus>/oauth2/token \
     -d grant_type=authorization_code -d client_id=<client_id> \
     -d redirect_uri=https://app.example.mn/callback \
     -d code=<code> -d code_verifier=<verifier>
   ```

5. Check the signature of the `id_token` against `/.well-known/jwks.json`, and the values
   of `iss`, `aud` and `exp`. The rest comes from `GET /oauth2/userinfo` with the access
   token.

`/.well-known/openid-configuration` has every address and what is supported, so read it
instead of writing addresses into code. Standard OIDC libraries do this for you.

## Tab: the SDK and the protocol

The app's page loads `https://<nexus>/app-sdk.js`:

```html
<script src="https://<nexus>/app-sdk.js"></script>
<script>
  const app = window.NexusApp;
  app.launchToken;            // an id_token: check it with <issuer>/.well-known/jwks.json
  await app.ready();          // so that the shell hides its loading mark
  await app.setTitle('Calendar');
  await app.openLink('https://example.mn');
  const token = await app.refreshToken();
  app.on('theme-changed', ({ scheme, look }) => {});
</script>
```

Each request is a postMessage of the form `{ nexus: "app", v: 1, id, method, params }`.
The methods of v1 are `ready`, `close`, `setTitle`, `openLink`, `getLaunchToken` and
`theme`. What the platform wears (`bold`, `soft`) is on `<html data-nexus-look>`; the blocks'
`/look/look.css` follows it, and your style sheet may. The shell answers only frames it opened itself, and only from their origin
(`web/src/apps/protocol.ts`).

Security:
- The launch token travels in the URL's fragment (`#nexus_launch=…&nexus_host=…`), which
  is never sent to a server. The SDK removes it from the address bar at once.
- The frame has `sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads"`,
  `allow=""` and `referrerPolicy="no-referrer"`: no top navigation and no device
  permissions.
- An app on the deployment's own site is not framed (`apps.isolation: enforce`), because it
  could take its own sandbox off. The server (`catalog.ValidateEmbedOrigin`) and the shell
  (`ownSite`) both check.

## Tools: letting the assistant call an app

With `external.mcp_url` in the manifest, the assistant can use the app's tools:

```json
"external": {
  "launch_url": "https://notes.example.mn/",
  "sso_client_id": "app_notes",
  "scopes": ["openid", "profile"],
  "mcp_url": "https://notes.example.mn/mcp"
}
```

- `mcp_url` must be HTTPS, on the same host as `launch_url`, and `sso_client_id` must be
  there (`catalog.ValidateManifest`).
- The assistant sees the tools only of apps that the person (or their workspace)
  installed and for which the person or the team's administrator agreed to every scope in
  the manifest. It never asks for consent itself; it leaves the others out.
- For every call the platform issues a short-lived access token for that app, that person
  and that workspace (`SSOProvider.ToolToken`), with no refresh token. Consent is checked
  again at every question, so the tools are gone as soon as it is taken back.
- The app checks the token at `/oauth2/introspect` as its own public client
  (`appsdk.Verifier.Introspect`). A token made for another app is answered as inactive.
- Before a tool without `readOnlyHint`, one that changes something, the assistant asks.
- Requests go through `netguard`, which refuses private and loopback addresses. The limit is
  20 seconds. The list of tools is cached for 5 minutes.

## An example: Notes

`apps/notes` is the first app of our own written on the contract other people's apps get.
It has a tab (launch token, JWKS), tools (`list_notes`, `add_note`, introspection) and a
database of its own. Each note belongs to a workspace and a person.
[apps/notes/README.en.md](../apps/notes/README.en.md)

## The catalogue and the App Store

`catalog/apps.json` is empty on purpose: every app comes from a distribution's catalogue
([catalog/README.en.md](../catalog/README.en.md)). An app being in the catalogue does not
let people install it. The deployment's administrator offers it first, at `/admin`, App
Store (`GET/PUT/DELETE /api/v1/admin/apps/{id}`, `registry.local_apps`; each change is
audited and needs a recent sign-in). Apps that come with the binary are always offered.
Removing one leaves it with those who have it, and nobody new can install it.

## Protection around tools

- An app's `sso_client_id` must belong to it, by `oauth2_clients.app_id`. Otherwise it gets
  neither a tab nor a tool token.
- After the model has read one connector's result, every call to another connector asks the
  person, even a read-only one. So one app's data does not reach another unasked.
