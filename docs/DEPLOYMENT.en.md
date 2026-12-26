# Deployment

[Монгол](DEPLOYMENT.md) · **English**

One image holds the API, the web application and the commands an operator runs.
`deploy/docker-compose.yml` starts it with PostgreSQL, Redis and a proxy that
terminates TLS 1.3.

## Prerequisites

| | |
| --- | --- |
| Host | Linux, x86-64 or arm64, with 2 CPU cores, 4 GB of memory and 20 GB of disk to begin with |
| Software | Docker Engine 27 or newer with Compose v2, and `openssl` |
| Database | PostgreSQL 18; 17 is the oldest that has every setting the schema uses |
| Redis | 8, optional. Without it rate limits and cache invalidation stay inside each process, so run one replica |
| Network | Ports 80 and 443 in, and a DNS name that points at the host. Out: HTTPS to e-ID and whatever else you turn on |

## Install

1. Get the source at a release tag, or set `IMAGE` to a registry that has the image.
2. Copy the settings and fill them in:

   ```sh
   cp .env.example deploy/.env
   chmod 600 deploy/.env
   openssl rand -hex 32     # once for each of the four secrets
   ```

   At least these have to be right before the first start:

   | Variable | Example |
   | --- | --- |
   | `PUBLIC_ORIGIN`, `ALLOWED_ORIGINS` | `https://nexus.example.org`, the same in both |
   | `POSTGRES_PASSWORD`, `API_DB_PASSWORD` | two different values |
   | `SSO_DEFAULT_CLIENT_SECRET` | its own value |
   | `INTEGRATION_ENCRYPTION_KEY` | its own value; keep a copy outside the server |

   e-ID sign-in also needs `EID_RP_UUID`, `EID_RP_SECRET` and a
   [certificate for mutual TLS](#mutual-tls-with-e-id), which e-ID Mongolia gives you.

3. Start:

   ```sh
   docker compose -f deploy/docker-compose.yml up -d --build
   ```

   PostgreSQL starts, the `migrate` container brings the schema up to date and
   exits with 0, the API starts, and the proxy obtains a certificate.

4. Make the first administrator. The API logs one line with
   `"msg":"this deployment has no administrator yet…"` and a `setup` address; open
   it and sign in with e-ID. Treat that address as a secret until you have used it.
   To promote somebody who already has an account instead:

   ```sh
   docker compose -f deploy/docker-compose.yml exec backend /app/bootstrap -email person@example.org
   ```

## Settings

Everything is an environment variable; Compose reads `deploy/.env`. A variable is
plain text unless the table says otherwise: a *list* is separated by commas, a
*duration* is written `15s` or `12h`, a *flag* is `true` or `false`. An
administrator changes the rest under `/admin`, where a value saved there wins
over the environment.

The process refuses to start in production without the ones marked **required**.

| Variable | Meaning | Default |
| --- | --- | --- |
| `ENVIRONMENT` | `production`, `development` or `test`. Anything else, or nothing, is production | production |
| `DATABASE_URL` | **Required.** PostgreSQL URL of the login role `gerege_nexus_api`. For `migrate`, the owner's | |
| `PUBLIC_ORIGIN` | **Required.** The address people open: `https://host`, no path | |
| `ALLOWED_ORIGINS` | **Required.** List of origins a browser may write from | |
| `SSO_DEFAULT_CLIENT_SECRET` | **Required, secret.** Secret of the built-in client; also protects first setup | |
| `INTEGRATION_ENCRYPTION_KEY` | **Secret.** 32 bytes in hex or base64. Seals stored credentials and signing keys | storing them is refused |
| `INTEGRATION_ENCRYPTION_KEY_PREVIOUS` | **Secret.** The former key, during a rotation only | |
| `PORT` | Port the API listens on | 8080 |
| `TLS_CERT_FILE`, `TLS_KEY_FILE` | PEM files. Set both to have the API serve TLS 1.3 itself | plain HTTP |
| `OUTBOUND_TLS_MIN_VERSION` | Oldest TLS the platform accepts when it calls another system over HTTPS: `1.3` or `1.2`. `1.2` does not meet GovStack security 1 | `1.3` |
| `REDIS_URL` | `redis://host:6379/0` | none |
| `TRUST_PROXY_HEADERS` | Flag. Take the client's address from the proxy's headers | false |
| `TRUSTED_PROXY_CIDRS` | List of addresses of that proxy, and only it | loopback |
| `SSO_ISSUER` | Issuer of the tokens, when it is not `PUBLIC_ORIGIN` | `PUBLIC_ORIGIN` |
| `OAUTH_REDIRECT_HOSTS` | List of domains an app may redirect to | `open.gerege.mn` |
| `SESSION_IDLE_TIMEOUT`, `SESSION_TTL` | How long a session lasts unused, and at most | set under `/admin` |
| `BRAND_NAME` | What this platform is called. Many platforms run from one code, each with its name and database | Gerege Nexus |
| `PLATFORM_PLACES` | The parts of the web it shows: `assistant`, `apps`, `developer` (registering apps, trial keys). The first two are what people see, not what they may do. Without `developer` its API is not there either | assistant,apps |
| `BRAND_LOOK` | What the platform wears: `bold` or `soft`. It can be changed in `/admin` → Settings (`brand.look`), and everybody can choose another for themselves | bold |
| `DOCS_URL` | Where the menu item *Documents* leads: an https address, or a path such as `/docs/` | — |
| `PLATFORM_TIMEZONE` | IANA zone that decides which day it is. Timestamps are UTC regardless | Asia/Ulaanbaatar |
| `EID_RP_UUID`, `EID_RP_SECRET`, `EID_RP_NAME` | The e-ID Mongolia relying party. The secret is **secret** | e-ID off |
| `EID_CLIENT_CERT_FILE`, `EID_CLIENT_KEY_FILE` | The mutual TLS certificate e-ID issued and its key (**secret**), PEM. Set both or neither. Explained [below](#mutual-tls-with-e-id) | connects without one |
| `EID_VERIFY_RESPONSE` | `enforce` is required in production once `EID_RP_UUID` is set | |
| `EID_REVOCATION` | What happens when it cannot be checked whether an e-ID certificate is revoked: `hard-fail` refuses, `soft-fail` admits with a warning, `off` does not check. Explained [below](#revoked-e-id-certificates) | `hard-fail` |
| `EID_ACCOUNT_KEY` | **Secret.** Ties an e-ID to an account. Set it before `EID_RP_SECRET` is ever rotated | `EID_RP_SECRET` |
| `EID_ROOT_CA_FILE` | PEM file with extra roots for e-ID signatures | built in |
| `METRICS_TOKEN` | **Secret.** Bearer token for `/metrics` | not served in production |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Where traces go | off |
| `SENTRY_DSN`, `RELEASE_VERSION` | Where errors go, and the release they are filed under | off |
| `DB_MAX_CONNS`, `DB_MIN_CONNS`, `DB_JOB_MAX_CONNS` | Size of the connection pools | built in |
| `FILES_MAX_MB` | Largest uploaded file in megabytes, 100 at most | 25 |
| `APP_CATALOG_PATH`, `APP_CATALOG_URL` | The app catalogue: a JSON file, or a registry | the file in the image |

In Compose, `POSTGRES_PASSWORD` and `API_DB_PASSWORD` are the passwords of the
owner and of the API's role, `IMAGE` and `IMAGE_TAG` choose the image,
`HTTP_PORT` and `HTTPS_PORT` the ports, and `PROXY_SUBNET` and `PROXY_ADDRESS` the
proxy's network.

Give secrets to the container from your secret manager where there is one. They
are never in the image or the repository.

## TLS

The proxy in `deploy/` accepts TLS 1.3 only. With another proxy, set the same and
have it pass the client's address on. For nginx:

```nginx
ssl_protocols TLSv1.3;
proxy_set_header X-Forwarded-For $remote_addr;
proxy_buffering off;             # answers are streamed
proxy_read_timeout 90s;          # an e-ID approval is waited for
```

The API must not be reachable except through the proxy. To encrypt the hop
between them, or do without a proxy, set `TLS_CERT_FILE` and `TLS_KEY_FILE`.
Across a network, end `DATABASE_URL` with `sslmode=verify-full` and use
`rediss://`.

Calls the platform makes to other systems need TLS 1.3 as well. To see whether a
system has it before you connect it:

```sh
curl --tlsv1.3 -sv https://system.example.org -o /dev/null
```

When one does not, `OUTBOUND_TLS_MIN_VERSION=1.2` lets every call use 1.2. The
deployment then does not meet the GovStack requirement on transport security, and
the log says so at each start. The trace exporter, PostgreSQL and Redis have
settings of their own and are not covered by it.

### Mutual TLS with e-ID

With mutual TLS the platform proves who it is with a certificate, as the server does. e-ID
Mongolia [recommends it in production](https://developer.eidmongolia.mn/registration/) and
can require it of your registration, after which a call without the certificate gets a 401.
It is added to `EID_RP_SECRET` and does not replace it. The platform makes these calls over
TLS 1.3 only.

1. Make the key on your own server, and a certificate request (CSR). e-ID accepts Latin
   letters only in it:

   ```sh
   openssl ecparam -name prime256v1 -genkey -noout -out deploy/certs/rp.key
   chmod 600 deploy/certs/rp.key
   openssl req -new -key deploy/certs/rp.key -out rp.csr -subj "/C=MN/O=Your Organisation/CN=nexus.example.org"
   ```

   Send `rp.csr` and your `EID_RP_UUID` to e-ID Mongolia; the key never leaves the server.
   Save the certificate chain that comes back as `deploy/certs/rp.crt`. Git ignores that
   directory, and the container sees it read-only as `/certs`.
2. Let only the container's user read the key:

   ```sh
   docker compose -f deploy/docker-compose.yml run --rm --no-deps --entrypoint id backend   # shows the uid
   chown <uid> deploy/certs/rp.key && chmod 400 deploy/certs/rp.key
   ```

3. Put `EID_CLIENT_CERT_FILE=/certs/rp.crt` and `EID_CLIENT_KEY_FILE=/certs/rp.key` in
   `deploy/.env` and start again. In production the process does not start when a file is
   missing, expired or not a pair, and says why.
4. Check the connection from the server. When the certificate is accepted, the handshake
   finishes and an HTTP answer comes back:

   ```sh
   curl --tlsv1.3 --cert deploy/certs/rp.crt --key deploy/certs/rp.key -sv https://rp.eidmongolia.mn -o /dev/null
   ```

5. Once sign-in works, ask e-ID Mongolia to require the certificate for your registration.
   From then on the secret alone is of no use to anyone who gets hold of it.

To renew it, replace the files: they are read again for each connection. Calls to e-ID with
a certificate always use TLS 1.3, whatever `OUTBOUND_TLS_MIN_VERSION` says.

### Revoked e-ID certificates

At each e-ID sign-in the platform asks e-ID's OCSP responder whether the citizen's
certificate has been revoked, for example because the phone was lost. The server must
therefore reach `ocsp.eidmongolia.mn` on port 80. While the responder does not answer,
nobody signs in with e-ID; `EID_REVOCATION=soft-fail` lets them in with a warning in the
log. A revoked certificate is refused either way.

## What a good start looks like

`docker compose -f deploy/docker-compose.yml logs migrate backend`:

```
migrate  | goose: successfully migrated database to version: 3
migrate  | Migrations executed successfully!
backend  | {"level":"INFO","msg":"dbguard: the database login role is unprivileged","role":"gerege_nexus_api"}
backend  | {"level":"INFO","msg":"dbguard: row-level workspace isolation is active","role":"gerege_nexus_workspace"}
backend  | {"level":"INFO","msg":"cache invalidation configured","shared":true}
backend  | {"level":"INFO","msg":"starting Gerege Nexus API server","port":"8080","tls":false}
```

A configuration that is refused is one line saying which variable and why, and
the process exits.

## Verify

Replace the address with yours.

- [ ] `docker compose -f deploy/docker-compose.yml ps` shows `backend` and `postgres` healthy.
- [ ] `curl -fsS https://nexus.example.org/health` answers `{"status":"ok"}`.
- [ ] `curl -fsS https://nexus.example.org/ready` answers `{"status":"ready"}`: the database is reachable, the schema is current and workspace isolation is on.
- [ ] `curl --tls-max 1.2 https://nexus.example.org/health` fails with a protocol version alert.
- [ ] `curl -fsS https://nexus.example.org/.well-known/openid-configuration` names your address as `issuer`.
- [ ] `curl -o /dev/null -w '%{http_code}\n' https://nexus.example.org/metrics` prints 401.
- [ ] The log has no `ERROR` line, and `/admin` shows no configuration warning.
- [ ] You can sign in, and the first administrator exists.
- [ ] A backup has been made and restored once ([OPERATIONS.md](OPERATIONS.en.md)).

## Upgrade

1. Make a backup.
2. Set `IMAGE_TAG` to the new version and run
   `docker compose -f deploy/docker-compose.yml up -d`. The schema is migrated first;
   the API then has 60 seconds to finish what it is doing.
3. Go through the checks above.

## Roll back

Set `IMAGE_TAG` to the version before and run the same command. The schema stays
where it is: a migration keeps working with the release before it, and `/ready`
accepts a schema newer than the binary. So go back one release at a time.

When the data itself is wrong, restore the backup into a new database and point the
API at it ([OPERATIONS.md](OPERATIONS.en.md)). What was written after the backup is lost.

## When something is wrong

| What you see | Usual reason | What to do |
| --- | --- | --- |
| The API exits at once with `invalid production configuration` | A required variable is missing or malformed | The same line names it; correct `deploy/.env` and start again |
| `migrate` does not exit with 0 | The database is away, or the URL is not the owner's | `docker compose … logs migrate`; the API does not start until it succeeds |
| `/ready` answers 503 | The database is unreachable, the schema is older than the program, or workspace isolation is off | Read the API's log, then run `migrate` again |
| No certificate | The name does not point at this host, or port 80 or 443 is closed | `docker compose … logs proxy` |
| `Pool overlaps with other one on this address space` | Another Docker network has the proxy's range | Set `PROXY_SUBNET`, and `PROXY_ADDRESS` inside it |
| Pages open but saving is refused with 403 | The address in the browser is not in `ALLOWED_ORIGINS` | Make `PUBLIC_ORIGIN` and `ALLOWED_ORIGINS` the address people open |
| Everybody is rate limited together (429) | The API sees the proxy's address and not the caller's | Set `TRUST_PROXY_HEADERS=true` and `TRUSTED_PROXY_CIDRS` to the proxy's address |
| Another system fails with `protocol version not supported` | It has no TLS 1.3 | See [TLS](#tls) |
| e-ID answers `certificate required` or `bad certificate` | No mutual TLS certificate is set, or e-ID does not know it | Go through [mutual TLS with e-ID](#mutual-tls-with-e-id) |
| The log has no setup address | The deployment already has an administrator | Sign in as one, or use `/app/bootstrap` |
