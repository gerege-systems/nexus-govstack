# Operations

[Монгол](OPERATIONS.md) · **English**

For whoever keeps a deployment running. Installing and upgrading are in
[DEPLOYMENT.en.md](DEPLOYMENT.en.md). `docker compose …` below stands for
`docker compose -f deploy/docker-compose.yml`.

## What to do, and when

| How often | What |
| --- | --- |
| Every day | See that last night's backup was made and left the host |
| Every week | Look for `ERROR` lines and for warnings under `/admin`; check free disk space |
| Every month | Install the new release and the updates of the host; see when the certificate for e-ID expires; go through who is an administrator |
| Every three months | Restore a backup and write down how long it took |
| Every year, or after a suspicion | Rotate the keys |

## Backups

Everything the platform keeps is in PostgreSQL, uploaded files included. Redis
holds only what can be made again.

| | |
| --- | --- |
| What | The whole database, as a compressed `pg_dump` archive with a SHA-256 beside it |
| How often | Every day, and before every upgrade. Up to 24 hours of data can be lost; for less, add continuous archiving (WAL) |
| Where | A directory outside the database host, encrypted, readable by operators only |
| Kept | 14 days, `KEEP_DAYS` |
| Time to recover | Aim for one hour. The restore itself takes seconds for a small database and grows with its size: write down what yours takes at each drill |
| Tested | On every change, by the `restore` job in CI, and by you every three months on a real backup |

`deploy/backup.sh` needs the owner's URL, because `pg_dump` refuses to leave out rows
that row-level security hides from the API's role, and the client tools of the
server's major version. Put the password in `~/.pgpass` rather than in the URL.
From cron on the Compose host:

```cron
15 18 * * * cd /opt/nexus && docker compose -f deploy/docker-compose.yml run --rm --no-deps -T -v /var/backups/nexus:/backups -v ./deploy:/deploy:ro -e PGPASSWORD="$(sed -n 's/^POSTGRES_PASSWORD=//p' deploy/.env)" -e DATABASE_URL=postgres://postgres@postgres/nexus --entrypoint /deploy/backup.sh postgres /backups
```

Then copy the directory off the host.

**`INTEGRATION_ENCRYPTION_KEY` is not in the backup.** Keep it in a secret manager,
apart from the backups. With the backup but not the key, stored credentials and
signing keys cannot be read: they have to be entered and made again. Whoever has
both can read everything.

## Restore

`deploy/restore.sh` never writes to an existing database. It makes a new one, with
the roles, grants and settings that `pg_dump` leaves out, so you can look at the
result before anybody uses it.

1. Stop the API, so nothing more is written to the old database:
   `docker compose -f deploy/docker-compose.yml stop backend`.
2. Restore:

   ```sh
   docker compose -f deploy/docker-compose.yml run --rm --no-deps -T \
     -v /var/backups/nexus:/backups:ro -v ./deploy:/deploy:ro \
     -e PGPASSWORD=… -e ADMIN_URL=postgres://postgres@postgres/postgres \
     --entrypoint /deploy/restore.sh postgres /backups/nexus-20260102T030405Z.dump nexus_restored
   ```

   It checks the SHA-256 and prints the schema version, the number of accounts and
   workspaces, and the time of the last audit event. Compare them with what you expect.
3. On a new server, give the API's role its password:
   `ALTER ROLE gerege_nexus_api PASSWORD '…'`.
4. Put the restored database in place, keeping the old one until you are sure:

   ```sql
   ALTER DATABASE nexus RENAME TO nexus_old;
   ALTER DATABASE nexus_restored RENAME TO nexus;
   ```

5. `docker compose -f deploy/docker-compose.yml up -d`, then go through the checks in
   [DEPLOYMENT.md](DEPLOYMENT.en.md#verify).

## Database roles

| Role | Who | May |
| --- | --- | --- |
| the owner (`postgres`) | `migrate`, backup, restore | everything |
| `gerege_nexus_api` | the API logs in as it | what the API does; row-level security holds it |
| `gerege_nexus_workspace` | taken by the API for a workspace's request | that workspace's rows |
| `monitoring` | `postgres_exporter` | statistics |

Never point the API at the owner: row-level security does not hold a superuser.
The API says so with an `ERROR` line, the metric `db_login_role_privileged` and a
warning under `/admin`.

## Keys

- **Signing keys of the tokens.** `docker compose … exec backend /app/oidc-signing-key`
  lists them, `-rotate` makes a new one. Every replica signs with it within five
  minutes; the old one stays published for 1 h 15 min, until its tokens have expired.
- **`INTEGRATION_ENCRYPTION_KEY`.** Put the current value in
  `INTEGRATION_ENCRYPTION_KEY_PREVIOUS`, set a new one and restart. What was sealed
  under the former key can still be read. Save each credential under `/admin` again
  and rotate the signing key, then wait for the log to stop saying that something was
  opened with the previous key before you remove it.
- **The mutual TLS certificate for e-ID.** Replace the files in `deploy/certs` before it
  expires; no restart is needed ([DEPLOYMENT.en.md](DEPLOYMENT.en.md#mutual-tls-with-e-id)).
  `openssl x509 -enddate -noout -in deploy/certs/rp.crt` shows the date.
- **`EID_RP_SECRET`.** Set `EID_ACCOUNT_KEY` to the current secret first. Accounts are
  found by a digest under that key; without it people would get a second, empty account.

## Logs

One JSON object a line on standard output, in UTF-8, with the time in UTC. Send
them to a log store; the container does not keep them.

| Field | |
| --- | --- |
| `time`, `level`, `msg` | When, how bad, what |
| `log_type` | `security` on sign-ins, permission changes, administration and the rest of the audit trail |
| `request_id`, `trace_id` | The same on every line of one request |
| `workspace_id`, `user_id` | Whose request it was, by identifier |

Names, addresses, phone numbers, tokens and secrets are removed from a line's
details. The full audit trail is in `workspace.audit_events`, where each row is
chained to the one before it, so a change shows.

## Monitoring

| Address | Use |
| --- | --- |
| `/health` | Is the process alive? Restart when it is not |
| `/ready` | May it have traffic? 503 while the database is away or the schema is behind |
| `/metrics` | Prometheus, with `Authorization: Bearer $METRICS_TOKEN` |

Worth an alert: `/ready` failing for two minutes, `db_login_role_privileged` at 1, a
rise in 5xx answers, a backup older than 26 hours, a certificate with fewer than 14
days left.

## Rate limits and the proxy

Limits count by client address. `TRUSTED_PROXY_CIDRS` names the proxy's own address
and nothing else: every address in it can choose which client it claims to be.

## Common tasks

| Task | How |
| --- | --- |
| Make somebody an administrator | `/admin`, Administrators; or on the server `docker compose … exec backend /app/bootstrap -email person@example.org` |
| Lock an account | `/admin`, Users. Their sessions and tokens end at once |
| Suspend an organisation | `/admin`, Team workspaces. Reversible, and nothing is deleted |
| Change a setting | `/admin`, Settings, with a reason. The history says who changed what |
| Find one failing request | Take the `X-Request-Id` header of the answer, and search the log for that `request_id` |
| See who did something | `workspace.audit_events`, by time, person or `action` |

## In an incident

1. **Stop it spreading.** Lock the account or suspend the workspace. If a key leaked,
   take it back at the system that gave it, then put the new one under `/admin`.
2. **Keep the evidence.** Copy the log and make a backup before you change anything.
3. **Find how far it went.** Go from `log_type: security` lines to the audit trail by
   `request_id` and `user_id`.
4. **Repair**, and check with the list in
   [DEPLOYMENT.en.md](DEPLOYMENT.en.md#verify).
5. **Tell** the people it concerns and whoever the law says. If the fault is in the
   platform, report it by the [security policy](../.github/SECURITY.en.md).
