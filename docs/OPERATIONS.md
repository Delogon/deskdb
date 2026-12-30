# Operations

Status: milestone M4, issue #86. What an operator needs to run DeskDB: health and readiness,
metrics, log levels, shutdown, and the admin panel's **Jobs**, **E-mail**, **Storage** and
**System** sections. Instance administration in general is in [`ADMIN.md`](ADMIN.md); background
jobs in [`JOBS.md`](JOBS.md).

## The maintenance process

`deskdb serve` connects as the runtime role `deskdb_app` only, and refuses to start when
`DESKDB_OWNER_DATABASE_URL` is set: whoever takes over the server process must not find the owner
role's password in it. The few jobs that need the owner run in a second process, `deskdb maintain`,
which has that URL. It needs `DESKDB_DATABASE_URL`, the runtime role's, too, and only for the restore
drill: the owner creates the scratch database and drops it, and the archive is restored into it, counted
and checked as `deskdb_app` (see [BACKUP.md](BACKUP.md#the-weekly-restore-drill)):

| Job | Why it needs the owner |
|---|---|
| Weekly restore drill (`backups.verify_restore`) and dropping leftover scratch databases at start | creates and drops a database |
| Audit retention (`audit.prune`) | `deskdb.audit_prune` is the owner's ([`AUDIT.md`](AUDIT.md)) |
| Daily audit anchor and the signatures of anchors and pruning markers (`audit.anchor`) | `deskdb.audit_set_signature` is the owner's |
| Collation rebuild (`admin.reindex_collation`) | `REINDEX` needs the table owner |
| PostgreSQL logins: making, changing and dropping them (`pgconn.apply`) and the check every five minutes (`pgconn.check`). The server asks for the work: when rights or tables change, and once a minute for what expired or was missed (`pgconn.read_sweep`) | `CREATE ROLE`; see [INSTALL.md](INSTALL.md#roles-for-postgres-connections) |
| App databases: dropping the due ones, their size limits, and the include file of `pg_hba.conf` (`pgconn.appdb`) | `CREATE` and `ALTER DATABASE`; see [POSTGRES.md](POSTGRES.md#app-databases) |
| Backups and restores of app databases: the login of each dump (`pgconn.dump_login`), the last backup before a drop (`pgconn.final_backup`) and the restore of one (`pgconn.restore`) | `CREATE ROLE` and `CREATE DATABASE`; see [BACKUP.md](BACKUP.md#app-databases) |
| Creating the instance's signing key, once | the runtime role only reads `deskdb.signing_keys` |

Both processes share the job table. The server enqueues these jobs (on their schedules, or when an
admin presses a button) and does not claim them; `deskdb maintain` claims only them, with five workers,
and nothing else: it has no listener and sends no mail itself (its alerts go out through the server).
It also applies pending migrations at its start when `DESKDB_AUTO_MIGRATE=true` is in its environment,
holds the server lock, so `deskdb restore` refuses while it runs, and makes itself non-dumpable, so
other processes of its user cannot read its environment or memory. It reads the secret key that the
server made (it never makes one: without it, it exits and its restart rule tries again). Give it the
server's other settings too: the jobs read `DESKDB_AUDIT_RETENTION`, `DESKDB_BACKUP_*` and `DESKDB_DATA_DIR`
(the drill restores from a backup directory there, and the last backup of an app database is written there), and a different retention in the two processes
makes the integrity check report the pruning markers.

- **Compose:** the `deskdb-maintain` service, the only one with the owner URL (it has the runtime
  role's URL as well, for the drill). Commands that need the
  owner run there: `docker compose -f deploy/compose.yml run --rm deskdb-maintain migrate` (also
  `restore`, `kit rotate`, `audit verify`).
- **All-in-one image:** the entrypoint starts `deskdb maintain` with the owner URL from
  `/data/roles.env`, and `deskdb serve` without it; a maintenance process that exits is started again
  after 30 seconds. PostgreSQL runs as uid 70 there, serve and maintain both as uid 65532; see
  [admin/protection.md](admin/protection.md) for what that does and does not protect.
- **systemd:** `deskdb-maintain.service` (migrations as `ExecStartPre`, then `deskdb maintain`) reads
  `/etc/deskdb/maintain.env` besides `/etc/deskdb/deskdb.env`; `deskdb.service` starts after it.

**When it is not running** the jobs wait in the queue (one per schedule, they do not pile up) and run
when it is back. A heartbeat job every 5 minutes tells the server it runs: when the heartbeat's
schedule has not moved on for 10 minutes, or a heartbeat waits unclaimed that long, the scorecard row
"The database role has least privilege" warns ("No `deskdb maintain` process has run the maintenance
jobs since ...") and the alert `maintain.missing` goes to the banner and the channels. A single-role
setup (the server's role owns DeskDB's tables, see [`INSTALL.md`](INSTALL.md#database-roles)) needs no
maintenance process: the server runs these jobs itself.

## Health and readiness

| Endpoint | Answers | Use |
|---|---|---|
| `GET /healthz` | `200 {"status":"ok"}` whenever the process runs. It checks nothing else. | Liveness probe, `deskdb healthcheck`. |
| `GET /readyz` | `200` when everything below passes, else `503`. | Readiness probe, load balancer. |

`/readyz` runs every check (each limited to 2 seconds) and answers JSON that names what failed:

```json
{"status":"unavailable","failed":["storage"],"checks":{"database":"ok","migrations":"ok","jobs":"ok","storage":"failed"}}
```

| Check | Passes when |
|---|---|
| `database` | The pool can reach PostgreSQL. |
| `migrations` | No migration is pending. |
| `jobs` | The job queue's maintenance loop ran within the last 30 seconds (it runs every second). |
| `storage` | Attachment storage is reachable: the directory exists and can be used, or the S3 bucket answers. |
| `shutdown` | Only listed once the server started to shut down; it then fails so traffic moves away. |

The reason for a failure is in the server log (`readiness check failed`), not in the answer.

## Metrics

`/metrics` serves the Prometheus text format on the main listener, or only on the separate
listener when `DESKDB_METRICS_ADDR` is set. `DESKDB_METRICS_TOKEN` requires `Authorization: Bearer ...`.
Route labels are templates (`/api/v1/tables/{tableId}`), never ids.

| Series | Labels | Meaning |
|---|---|---|
| `deskdb_http_requests_total` | `method`, `route`, `status_class` | Requests handled. `status_class` is `2xx`, `3xx`, `4xx` or `5xx`. |
| `deskdb_http_request_duration_seconds` | `method`, `route`, `status_class` | Request duration histogram. |
| `deskdb_http_requests_in_flight` | | Requests being handled now. |
| `deskdb_db_pool_acquired_conns`, `_idle_conns`, `_total_conns`, `_max_conns`, `_constructing_conns` | | Connection pool gauges. |
| `deskdb_db_pool_acquire_count_total`, `_acquire_duration_seconds_total`, `_empty_acquire_count_total`, `_canceled_acquire_count_total` | | Pool acquire counters. |
| `deskdb_jobs` | `kind`, `state` | Jobs by kind and state: `queued`, `running`, `failed` (waiting to retry), `dead`. Every registered kind reports every state. |
| `deskdb_jobs_finished_total` | `kind`, `outcome` | Attempts by outcome: `done`, `failed`, `skipped`, `dead`, `released`. |
| `deskdb_jobs_duration_seconds` | `kind` | How long attempts ran. |
| `deskdb_realtime_connections`, `deskdb_realtime_pending_connections` | | Open realtime connections, and those not yet authenticated. |
| `deskdb_realtime_subscriptions` | `resource` | Subscriptions by `table`, `base`, `workspace`. |
| `deskdb_outbox_events_delivered_total` | `topic` | Change events delivered. |
| `deskdb_outbox_delivery_lag_seconds`, `deskdb_outbox_last_delivery_lag_seconds` | | Delivery lag. |
| `deskdb_outbox_pending_events`, `deskdb_outbox_oldest_pending_age_seconds` | | Undelivered backlog. |
| `deskdb_pg_connections_open` | `kind` | Open sessions of database logins, `read` or `app` ([POSTGRES.md](POSTGRES.md#monitoring)). |
| `deskdb_app_database_bytes` | `slug` | Size of each app database when it was last measured. The admin chooses the names; `pgconn.appdb_max` caps their number. |
| `deskdb_page_data_seconds` | | How long the data of a page took, all its blocks together ([PAGES.md](PAGES.md#the-data-of-blocks)). |
| `deskdb_page_data_blocks_total` | `block`, `outcome` | Blocks answered, by kind of block. `outcome` is `ok`, `not_available`, `timeout`, `invalid` or `error`. |
| `deskdb_mail_sent_total` | | E-mails handed to the SMTP server. |
| `deskdb_mail_failed_total` | | Send attempts that failed, including ones that are retried. |
| `deskdb_backup_last_success_timestamp_seconds` | | Unix time of the last successful backup; 0 before the first. |
| `deskdb_backup_last_size_bytes` | | Size of the last successful backup. |
| `deskdb_backup_failures_total` | | Failed backups. |
| `deskdb_backup_last_verified_timestamp_seconds` | | Unix time of the last restore drill that restored the newest backup and found it sound; 0 before the first ([BACKUP.md](BACKUP.md#verification-and-drills)). |
| `deskdb_attachment_scrub_failures_total` | | Attachment files the scrub found missing or changed, counted once each time one starts to fail. |
| `deskdb_pitr_archive_lag_seconds` | | Age of the oldest WAL file still in the spool (0 when it is empty): what a disk loss now would cost ([PITR.md](PITR.md)). |
| `deskdb_pitr_spool_bytes` | | Bytes in the WAL spool. |
| `deskdb_pitr_last_shipped_timestamp_seconds` | | Archive time of the newest WAL file with a verified copy on every target. |
| `deskdb_pitr_last_base_backup_timestamp_seconds` | | End of the newest verified base backup. |
| `deskdb_pitr_recoverable_since_timestamp_seconds` | | The earliest moment a point-in-time restore reaches. |
| `deskdb_pitr_segments_dropped_total` | | WAL files the archive command dropped (backpressure or a full spool). |
| `deskdb_pitr_ship_failures_total` | | Failed attempts to ship a WAL file. |
| `deskdb_pitr_base_backup_failures_total` | | Base backups that failed or did not verify. |
| `deskdb_pitr_objects_shipped_total` | | WAL files and base backup files stored on a target and verified. |
| `go_*`, `process_*` | | Go runtime and process collectors. |

The backup series are filled by the backup engine through `metrics.RecordBackupSuccess(at, bytes)`
and `metrics.RecordBackupFailure()`. Useful alerts: `deskdb_jobs{state="dead"} > 0`, a stale
`deskdb_backup_last_success_timestamp_seconds`, `deskdb_outbox_oldest_pending_age_seconds` growing.

## Log levels

`DESKDB_LOG_LEVEL` (`debug`, `info`, `warn`, `error`) sets the level at start. Each part of the
server logs under a module name (`app`, `http`, `jobs`, `mail`, `realtime`, `attachments`,
`automations`, `webhooks`, `notifications`, `comments`) in the `module` attribute, and can have a
level of its own.

An admin changes them while the server runs, in **System** or with the command line:

```
deskdb loglevel                    # show
deskdb loglevel debug              # the global level
deskdb loglevel jobs=debug mail=error
deskdb loglevel jobs=default       # a module follows the global level again
```

The command talks to the running server through `deskdb.sock` in `DESKDB_DATA_DIR` (mode 0600,
so only the server's own user), so run it as that user with the same `DESKDB_DATA_DIR`. Changes
last until the server restarts, then `DESKDB_LOG_LEVEL` applies again. Each change is audited
(`admin.log_level_change`, `via` is `admin` or `cli`).

## Shutdown

On `SIGTERM` or `SIGINT` the server stops in order. The whole sequence, including the cancelling
of jobs that do not finish, stays within `DESKDB_SHUTDOWN_TIMEOUT` (default `15s`):

1. `/readyz` starts failing (`shutdown`). For `DESKDB_SHUTDOWN_DELAY` (default `5s`, part of the
   timeout, at most half of it; `0` skips it) the listeners stay open, so that a load balancer
   sees the 503 and moves traffic away.
2. The listeners stop accepting connections. Running requests finish; those still running when
   their time is used up are cut off.
3. Realtime connections are closed with WebSocket code 1001 (going away), so clients reconnect.
4. Running jobs get the rest of the time to finish, less a short reserve (up to 5 s, a quarter of
   the timeout at most) for cancelling them. Jobs still running are cancelled and handed back as
   `queued` without counting an attempt.
5. The database pool is closed.

A second `SIGTERM` or `SIGINT` during a slow shutdown ends the process at once; running jobs then
fall back to their lease (they are reclaimed and the lost attempt counts).

Set the orchestrator's stop timeout above `DESKDB_SHUTDOWN_TIMEOUT` (for Docker,
`stop_grace_period`; for systemd, `TimeoutStopSec`). The shipped `compose.yml` uses `30s`,
`compose.aio.yml` `40s` (it also stops PostgreSQL) and the systemd unit `30s`. If you raise
`DESKDB_SHUTDOWN_TIMEOUT`, raise these too: a `SIGKILL` before the server is done leaves the job
`running` until its lease ends, and the attempt is lost.

## Admin panel sections

**Jobs.** Counts by kind and state; the failed (waiting to retry) and dead jobs with their last
error and attempts. *Retry* queues a job again with its attempts reset; *Discard* removes it.
Both are audited (`admin.job_retry`, `admin.job_discard`). Job payloads are never shown.
The body of a mail job can hold a link that grants access (a password reset, an invitation, a
sign-up confirmation), so it is sealed with the secret key while the message waits (without a key it
is stored as text) and removed from the job when the job ends, whether it was sent, skipped for
lack of an SMTP server, or given up. A job whose body was removed cannot be retried; the person
asks for a new link.

**E-mail.** The SMTP server, port, encryption, user, password and sender. All but the password are
instance settings (`mail.host`, `mail.port`, `mail.tls`, `mail.user`, `mail.from`, changed only here, not through the generic `PATCH /admin/settings`); the password is
sealed with the instance's secret key (`DESKDB_SECRET_KEY`, see [`ARCHITECTURE.md`](ARCHITECTURE.md)) and kept in
`deskdb.smtp_secret`. Without a secret key a password cannot be stored. Changes apply to the next
message with no restart (other server processes within 15 seconds). When `DESKDB_SMTP_HOST` is set the
environment describes the whole mail server: the section shows it read-only. *Send a test message*
sends at once, to any address, and shows what the SMTP server answered (`admin.email_test`).

**Storage.** The database size, each workspace's data (tables and indexes of its bases, trashed
bases included) and attachment bytes, the ten largest bases.

**System.** Version, commit, Go and PostgreSQL versions, profile, uptime, the log levels, and the
effective configuration with secrets masked (the same view as `deskdb config`).

**Extensions.** Whether pgvector is installed, created and new enough, why not, the SQL line for a
database administrator, and the setting `extensions.vector`
([PostgreSQL extensions](#postgresql-extensions)).

## Alerts

Status: milestone M5, item S05. A fresh install has no SMTP server, so an alert cannot depend on
e-mail. The server keeps its own list of **instance alerts** and shows them to instance admins
first; every other channel is optional.

An alert has a stable **key**, a severity (`info`, `warning`, `critical`), the values its message is
written from, when it was first and last seen, and who acknowledged it. It is *open* until the
condition that raised it is gone, then it moves to the history (kept for a year). The server raises:

| Key | Severity | Raised when | Cleared when | Fix |
|---|---|---|---|---|
| `backup.failed` | critical | A backup run failed for good, after its retries. | The next backup succeeds. | Backups |
| `scorecard.failing` | warning | At least one check of the setup scorecard is failing. The scorecard runs every 10 minutes. | No check is failing. | Setup scorecard |
| `backup.appdb_failed` | warning | A backup has no good dump of an app database. | The next backup holds all of them. | Backups |
| `backup.verify_failed` | critical | Reading a backup back after it was written found a copy damaged (checksum, encryption or the dump's table of contents). | The next backup verifies on every target. | Backups |
| `backup.restore_drill_failed` | critical | The weekly restore drill could not restore the newest backup, a row count differed from the archive's or, where `pg_amcheck` runs (not in the shipped images, see [BACKUP.md](BACKUP.md)), it found corruption. | A drill succeeds. | Setup scorecard |
| `attachments.scrub_failed` | critical | The attachment scrub found files that are missing or whose content changed. | The files check out again (a nightly sample re-checks them), or a full pass no longer finds them. | Storage |
| `tls.certificate_expiring` | warning, critical below 7 days or without a certificate | With `DESKDB_TLS` on, the certificate has 20 days or less left because it was not renewed (ACME) or replaced (files), or none exists an hour after start. | The certificate has more than 20 days left. | Setup scorecard |
| `jobs.dead` | warning | A background job is dead (it used up its attempts). | None is dead: each was retried or discarded. | Jobs |
| `database.checksum_failures` | critical | PostgreSQL counted a page checksum failure in this database (`pg_stat_database.checksum_failures` above zero). Raised by the scorecard run, so only the running server raises it; `deskdb doctor` just shows the row. | The count is back to zero (PostgreSQL resets it with `pg_stat_reset()`; do that only after the cause is dealt with). | Setup scorecard |
| `pitr.archive_failing` | critical | Point-in-time recovery: the oldest WAL file has waited in the spool for over 30 minutes, or shipping has failed for that long ([PITR.md](PITR.md#watching-it)). | The spool is shipped again and the lag is under 15 minutes. | Backups |
| `pitr.chain_broken` | warning | WAL was dropped under backpressure (spool full or a disk low): the message names the window that cannot be restored to a point in time. | The next verified base backup closes the window. | Backups |
| `pitr.base_backup_failed` | critical | A base backup failed or did not pass `pg_verifybackup`. | The next base backup verifies. | Backups |
| `mcp.token_refused` | warning | One API token was refused at `/mcp` more often within an hour than `mcp.alert_refusals_per_hour` allows (over its request limit, or tools it may not use). See [MCP.md](MCP.md#limits-and-safety). | No token is over the limit in the current hour. | Agents |

The notice `pitr.enabled` (info) is sent once, when point-in-time recovery ships its first WAL file.

Every message exists in English and German. The banner and the admin panel use the language of the
request; e-mail uses each admin's language; the webhook and push URL use the language chosen in the
section.

**Where admins see alerts.** A banner above every page of the app, for instance admins only, with
the title, a link to the fix and *Acknowledge*. It appears without a reload: the server announces
`alerts.changed` to every active admin's own realtime resource (`user`), and the page reads the list
again. An acknowledged alert leaves the banner and stops notifying, but stays open (and in the
section's list) until its cause is gone, unless it gets worse: a higher severity (a certificate that goes from
warning to critical) or a new failing setup check removes the acknowledgement, and the alert is in the banner
and sent again (still at most once a day per channel). The admin panel's **Alerts** section lists the open alerts
and the history, and holds the channel settings. Everything is admin-only (`/api/v1/admin/alerts…`,
404 for anybody else).

**Channels.** Each one is optional and gets an alert **at most once per alert key and day (UTC)**:
a failure that persists is a daily reminder, and one that clears and returns the same day is not
announced twice. Webhook and push calls are jobs (`alerts.deliver`) with five attempts and a
growing delay; the day's allowance is used by the first attempt, so a receiver that stays down is
not called again until the next day.

| Channel | On by default | What it sends |
|---|---|---|
| E-mail | yes | One message per active instance admin, through the mail queue (so it is recorded as skipped while there is no SMTP server). |
| Webhook | no | `POST` of JSON, signed like DeskDB webhooks, through the guarded outbound client. |
| Push (ntfy) | no | `POST` of the message text to an [ntfy](https://ntfy.sh)-compatible topic URL, with `Title`, `Priority` (3 info, 4 warning, 5 critical), `Tags` and `Click` headers, through the guarded outbound client. |
| Heartbeat | no | `GET` of one URL after each successful backup and each scorecard run, so an external monitor (healthchecks.io, Uptime Kuma, …) notices a dead server. |

The webhook's body:

```json
{"event":"instance.alert","id":"…","key":"backup.failed","severity":"critical",
 "title":"A backup failed","message":"…","args":{"error":"…"},
 "firstSeenAt":"2026-12-05T03:00:00Z","url":"https://deskdb.example.org/admin/backups"}
```

The headers are those of [`WEBHOOKS.md`](WEBHOOKS.md): `Deskdb-Delivery`, `Idempotency-Key`,
`Deskdb-Event` (`instance.alert`, or `instance.alert.test` for the test button), `Deskdb-Timestamp`
and `Deskdb-Signature`, which is verified exactly as there (HMAC-SHA256 of `timestamp.body`). The
signing secret is made when the webhook is first turned on, shown **once**, and can be replaced with
*Make a new signing secret*.

All three URLs are subject to the outbound rules of [`ARCHITECTURE.md`](ARCHITECTURE.md) section 6:
http or https, ports 80, 443 and 1024 up, no private, loopback or link-local address unless
`DESKDB_OUTBOUND_ALLOWED_NETWORKS` admits it (a home-lab ntfy server on the LAN needs that). A URL that breaks
the rules is refused when saved. The webhook signing secret, the push URL and the heartbeat URL are
sealed with the instance's secret key in `deskdb.alert_secrets` (a topic or ping URL is as good as a
password); the section shows only their host, never the URL. Without a secret key
(`DESKDB_SECRET_KEY`) they cannot be stored, and the channels stay off; the banner and e-mail need no
key. *Send a test* sends a test notification to the webhook and the push URL, and pings the heartbeat
URL, now and without the daily limit, and shows each outcome. Changes are audited
(`admin.alert_channels_update`, `admin.alert_acknowledge`); an event never holds a URL or a secret.

**For developers.** Other modules raise alerts through the small `alerts.Raiser` interface
(`Raise(ctx, key, severity, args)`, `Clear(ctx, key)`; see the package documentation of
`internal/alerts`) and register a message in both languages with `alerts.Define`.

**Upgrading from M4.** Nothing needs doing. The e-mails for failed backups and failing scorecard
checks keep going to every admin, now through the alert path, so they come at most once per alert
and day (a backup that failed three times in a day used to send three e-mails) and their template
is the common `instance_alert`. New: the banner, dead-job alerts and the optional channels, all off
until set. The scorecard's earlier per-check state (`scorecard.state.alerts` in the instance
settings) is no longer used and is harmless.

## Database health checks

Status: milestone M5, item S02. The setup scorecard (and `deskdb doctor`) has eight rows about the
database and its storage. They only read from PostgreSQL, so they work with the application's own role;
the open-transaction row sees other sessions only if the role has `pg_read_all_stats`.

| Row | Warning | Failing |
|---|---|---|
| Data checksums are on | Checksums are being switched (`inprogress-on`/`-off`) | `data_checksums` is `off` |
| No checksum failures | | `pg_stat_database.checksum_failures` is above zero for this database (skipped while checksums are off). Also raises the critical alert `database.checksum_failures`. |
| Collation versions match | The recorded version of the database's collation, or of a collation used by a column or index, differs from the one the C library or ICU reports now. Collations whose provider reports no version are skipped. | |
| Transaction ID age is safe | `age(datfrozenxid)` or `mxid_age(datminmxid)` of this database is at least 1.0 billion | at least 1.5 billion (PostgreSQL stops writing at about 2.1 billion) |
| No long-open or abandoned transactions | A transaction of another session open for more than an hour, or a prepared transaction (`pg_prepared_xacts`) older than an hour | |
| No inactive replication slots | A slot in `pg_replication_slots` is not active | |
| Database connection is verified | The host is on a private or link-local network (RFC 1918, `fc00::/7`, `169.254/16`, `100.64/10`, a compose service name) and `sslmode` is weaker than `verify-full` | The host is public and `sslmode` is weaker than `verify-full` |
| Database and app clocks agree | The clocks differ by more than 30 seconds, after allowing for half the round trip | |

A Unix socket, `localhost` and any loopback address count as local and pass. Other host names are
resolved when the check runs (the one DNS look-up the scorecard makes, for the host the server already
connects to); a name that does not resolve is treated as private, so it warns instead of failing.

**Enabling data checksums (offline).** PostgreSQL cannot switch checksums on in a running cluster.
With the database stopped, as the user that owns the data directory:

1. Take a backup (`deskdb backup`), then stop PostgreSQL (`docker compose stop postgres`, or stop the
   all-in-one container; with the systemd unit `systemctl stop postgresql`).
2. Run `pg_checksums --check -D <data directory>` and then `pg_checksums --enable -D <data directory>`.
   It rewrites every page, so allow about as long as it takes to read the cluster once. In the
   all-in-one image the directory is `/data/pg` (run it as `postgres`); with compose, run it in a
   one-off container of the same PostgreSQL image with the data volume mounted.
3. Start PostgreSQL and open the scorecard: the row turns to pass. New clusters made with
   `initdb --data-checksums` (the default from PostgreSQL 18) have them from the start.

**Collation mismatch.** After an operating-system or image upgrade the sorting rules can change under
existing indexes. The row's button, "Rebuild the indexes now" (admin panel, Scorecard), starts a
background job (`admin.reindex_collation`, visible under Jobs) that finds every index with a key column
in a collation whose recorded version is stale, rebuilds each with `REINDEX INDEX CONCURRENTLY` (reads
and writes carry on), and only then records the new versions with `ALTER COLLATION ... REFRESH VERSION`
and `ALTER DATABASE ... REFRESH COLLATION VERSION`. It records nothing while any rebuild failed, so the
row keeps warning. See "Sorting and collations" below, which also says which role runs it.

By hand: take a backup, run `REINDEX DATABASE <name>;`, then `ALTER DATABASE <name> REFRESH COLLATION
VERSION;` and, for each named collation, `ALTER COLLATION <name> REFRESH VERSION;`.

**Wraparound, transactions and slots.** End or roll back the offending session or prepared transaction
(`SELECT pg_terminate_backend(pid)`, `ROLLBACK PREPARED 'gid'`), drop an abandoned slot with
`SELECT pg_drop_replication_slot('name')`, then `VACUUM (FREEZE)` the oldest tables if the age stays
high.

**Upgrading from M4.** Nothing needs doing. The rows are new; an install without checksums (every M4
install made before PostgreSQL 18) shows one failing row with the steps above, a database reached over
a compose network with `sslmode` below `verify-full` shows a warning.

## Big tables and time series

DeskDB keeps tables of tens of millions of records usable on a small server, and does most of it without being asked ([what it does by itself](guide/automatic.md), for people; this chapter is for whoever runs the server). The pieces, and where each is described:

| Piece | What an operator needs to know | Where |
|---|---|---|
| **Table health** | Sizes, growth, findings and running heavy jobs, per table and for the instance. Nightly samples at 03:10 UTC. | [Table health](guide/table-health.md), the **Table health** section of the admin panel |
| **Managed indexes** | DeskDB builds the indexes views need (B-tree, full-text for large tables, vector for search by meaning) and drops the unused ones. | [Automatic indexes](guide/automatic-indexes.md) |
| **Heavy lane** | One heavy job at a time, below. | [JOBS.md](JOBS.md#the-heavy-lane) |
| **Partitions** | The record history and every time series table are partitioned. The lock budget of `pg_dump`. | [Partitions](#partitions) |
| **Retention and summaries** | A daily job drops old partitions of tables whose owner set retention. | [Disk planning](#disk-planning-for-time-series) |
| **Batch ingest** | Rates and limits per token. | [Ingest limits](#ingest-limits-and-rates) |
| **pgvector** | Search by meaning needs it. Created by DeskDB where allowed. | [PostgreSQL extensions](#postgresql-extensions) |
| **Disk guard** | The instance turns read-only when the disk is nearly full. | [Disk full](#disk-full) |

### The heavy lane

Work that reads or writes a whole user table (an index build, filling vectors, a summary refresh, a conversion, partition work) never runs inside a request and never two at a time. It takes an advisory lock, so the one-at-a-time rule holds across `deskdb serve` and `deskdb maintain`. Before it starts, and while it runs, it checks the disk against the disk guard's critical line; it waits while a backup, a snapshot or a restore drill runs; and it can be cancelled from Table health, which also shows its progress. A job whose process died is marked failed, and the one that started it runs again. What this means in practice:

- **A long build does not block the instance.** Reads and writes go on while an index builds (`CREATE INDEX CONCURRENTLY`). A conversion makes the one table read-only until it is done.
- **Waiting is normal.** On a small server a second job waits for the first, and for a backup. The queue is in Table health. If nothing moves, look for a backup that runs for hours or for a job the disk guard stopped.
- **Memory.** A vector index build stays within `maintenance_work_mem`, set by the profile: 64 MB on `pi` and `mini`, 256 MB on `standard`. A bigger graph builds more slowly on disk, not with more memory.
- **Nothing starts it over MCP.** Agents cannot start any heavy job.

### Settings

These are instance settings (admin panel, or `PATCH /api/v1/admin/settings`), not environment variables.

| Setting | Default | What it does |
|---|---|---|
| `storage.large_rows` | 1,000,000 (250,000 on `pi`) | From about this many records a table runs in large-table mode: estimated counts, bounded lists, full-text search. Medium starts at a tenth. The record count is PostgreSQL's estimate, so a table enters a class at 95 % of its line and leaves it only below 90 %. |
| `storage.auto_index` | on | Automatic indexes, including full-text and vector. A base can switch itself off. |
| `storage.max_indexes_per_table` | 6 | Cap on indexes DeskDB builds for one table. |
| `storage.list_timeout_seconds` | 15 | How many seconds a list, a count or a footer of a large table may run before it is stopped with a message that names the slow sort or filter. |
| `storage.max_partitions` | 500 | Partitions of one table. A write that would need more fails with a message that names this setting. |
| `history.partition_width` | `month` | Width of new partitions of the record history. |
| `timeseries.future_window_days` | 730 | How far ahead of now a reading's time may lie. |
| `timeseries.ingest_max_records`, `timeseries.ingest_max_bytes` | 10,000 and 8 MB | Limits of one ingest request (at most 100,000 and 64 MB). |
| `embeddings.exact_rows` | 50,000 (20,000 on `pi` and `mini`) | Above this many vectors in one field, an index is built. |
| `embeddings.max_chars` | 8,000 | The text of one value is cut after this many characters before it is sent. |
| `search.meaning_per_minute`, `search.meaning_per_token_hour` | 20 per member, 60 per token | Limits of searches by meaning, which each send a text to the AI provider. |
| `extensions.vector` | `auto` | `off` never creates pgvector. |
| `traverse.max_depth`, `traverse.max_nodes` | 6 (12 along a hierarchy) and 2,000 | Limits of a walk along links. |

### Disk planning for time series

A time series table with no retention grows for ever: Table health says so (`disk.timeseries_growth`, with `settles` false and the bytes it adds per year). With retention it settles. Because partitions are dropped whole, the table holds the retention **plus up to one partition width** (a day, a week, a month or a year) of readings:

```
settles at = bytes per day x (retention days + width in days)
```

Table health measures the two figures from the table's own sample (`bytesPerRow` counts records and indexes together, `rowsPerDay` is the growth over the last 30 days), so read it after a week of real traffic, not before. A table with retention of 30 days and monthly partitions holds 30 to 61 days of readings. Plan the disk for:

- **The tables at their settling size**, each series field index included. Fewer series fields and fewer extra indexes cost less on every reading.
- **Summary tables.** A summary holds one record per bucket and series, so an hourly summary of 1,000 devices is 8.76 million records a year, much smaller than the readings but not nothing. They are not dropped by retention.
- **WAL and backups.** Retention frees table space at the next run, but WAL, backups, snapshots and point-in-time recovery keep what they already took. Backups are of the whole database, so they hold the partitions that existed at backup time until the backup expires. A backup taken before a retention run is as large as the table was then.
- **The free space the disk guard needs**: a heavy job refuses to start when the volume has less room than the job states above the critical line, and an index build needs room for the index. A conversion needs about the size of the table again, and says so in its dialog.
- **Room for ingest.** A standard installation takes more than 20,000 readings a second ([SCALE.md](SCALE.md)). At that rate a table gains about 1.7 billion readings a day, and only a short retention keeps a small disk ahead of it. Work the figure out from your own rate before you choose the retention.

The retention job runs daily at 04:27 UTC in the heavy lane and writes the audit event `table.retention.dropped` before the drop, in the same transaction. It leaves a table alone while a conversion, an embedding backfill or an index build runs on it, and while a summary has not yet computed the range that would go.

### Ingest limits and rates

One request holds at most `timeseries.ingest_max_records` readings and `timeseries.ingest_max_bytes`. Each API token has an ingest bucket of its own, apart from its ordinary rate limit (which an ingest request does not use up):

| Profile | Requests a minute | Readings a minute | Batches at once (whole server) |
|---|---|---|---|
| `pi` | 120 | 150,000 | 2 |
| `mini` | 300 | 400,000 | 3 |
| `standard` | 600 | 1,500,000 | 4 |

A refused request answers 429 with `Retry-After`. A batch holds its readings in memory until it is written, so the server reads and writes only a few at once, from all tokens together; one more answers 503 with `Retry-After` (`deskdb ingest` tries again by itself). Like every write, ingest stops with 503 while the disk guard has the instance read-only.

### pgvector on managed services

Search by meaning needs pgvector 0.8.0 or newer in the schema `deskdb_ext`. [PostgreSQL extensions](#postgresql-extensions) has the exact SQL and a table of the steps for Debian and Ubuntu, Amazon RDS and Aurora, Google Cloud SQL and AlloyDB, Azure, Supabase, Neon and Crunchy Bridge. The points that decide whether it works on a managed service: the service offers `vector` at all; **who may run `CREATE EXTENSION`** (the owner role of DeskDB, or only the provider's superuser role, in which case an administrator runs the SQL once); and that the extension can live in the schema `deskdb_ext`. Check the version the service offers: before 0.8.0 DeskDB does not use it. Without pgvector everything else works, search by meaning stays off, and Table health says why.

After a restore onto a server without pgvector, the vector side tables are left out and the fields are paused; install the extension, and the fields resume by themselves within the hour (or at once with **Resume**). All vectors are then computed again: the texts go to the provider again, and use that month's AI budget.

### What to watch

| Where | What | What it means and what to do |
|---|---|---|
| Table health, `partitions.lock_budget` | A dump locks half or more of the lock table. | Raise `max_locks_per_transaction` and restart PostgreSQL ([The lock budget](#the-lock-budget)). More partitions means more locks: choose a wider width for new time series tables. |
| Table health, `disk.growth` and `disk.timeseries_growth` | The table fills the disk within 90 days, or never settles. | Set retention, or add disk. |
| Table health, `summary.behind` | A summary table has ranges to compute. | Normal after a large late import. If it persists, look at the failed heavy job and the disk guard. |
| Table health, `embedding.behind`, `embedding.paused` | Vectors are missing, or paused with a reason (budget, provider, pgvector missing). | Wait for next month's budget, fix the provider, or install the extension. |
| Table health, `search.slow`, `index.missing` | A large table has no ready index for a search or a list. | Build it from the finding, or turn automatic indexes on. |
| Admin panel, **Table health** | The largest tables and every running heavy job. | Cancel a job that blocks the lane. |
| Admin panel, **Extensions** | pgvector state. | See [PostgreSQL extensions](#postgresql-extensions). |
| Metrics and alerts | `disk.warning`, `disk.critical`, failed or dead jobs. | A dead heavy job leaves nothing half done; retry it from **Jobs**. |

## Partitions

Status: milestone M7, item D03. Some tables grow without end, first of all DeskDB's own record history
(`deskdb.record_history`), later time series tables. PostgreSQL can split such a table into
**partitions**, one per stretch of time; DeskDB's partitioning engine (`internal/partition`) runs them.

- **What you see in the database.** The parent (`record_history`) holds no rows itself; its partitions
  are named `<parent>_p<yyyymmdd>` after the day (UTC) they start, for example
  `record_history_p20261201`. The history gets one partition per month (instance setting
  `history.partition_width`: `day`, `week`, `month` or `year`; existing partitions keep their width).
  Partitions are never shown as tables in DeskDB.
- **They are made ahead.** The daily job `partition.maintain` (04:17 UTC, in the maintenance process)
  keeps three partitions ready ahead of now and analyses every partitioned table, which autovacuum
  does not do for the parent. If it does not run, nothing breaks: a write that finds no partition for
  its moment makes one and goes on.
- **Old ones are dropped whole.** History retention (`DESKDB_HISTORY_RETENTION`) drops partitions that
  lie entirely before the cutoff, with the audit event `history.partitions.dropped`, and deletes row by
  row only in the one month the cutoff falls into.
- **A cap.** One table has at most `storage.max_partitions` partitions (500). Beyond it, making a
  partition fails with an error that names the setting and the width; raise the setting or choose a
  wider width.
- **Backups.** Backups, snapshots, restores, forks and the restore drill carry partitioned tables like
  any other; a base restore makes the history partitions its entries need.

### The lock budget

`pg_dump`, which every backup, snapshot and restore drill runs, takes a lock on every table **and every
partition** it dumps, all at once. PostgreSQL's lock table holds `max_locks_per_transaction ×
(max_connections + max_prepared_transactions)` locks for all sessions together. When a dump needs more,
it fails with "out of shared memory", and so do other sessions meanwhile.

Table health shows the finding **`partitions.lock_budget`** on partitioned tables when the relations a
dump locks (tables, partitions, materialised views of the `deskdb` and base schemas) reach half of that
room (Advice) or 80 % (Attention); the daily job logs a warning as well. Its evidence reads:

| Evidence | Meaning |
|---|---|
| `relations`, `partitions` | What a dump locks, and how many of those are partitions |
| `capacity`, `sharePercent` | The room in the lock table, and how much of it a dump takes |
| `setting`, `current` | `max_locks_per_transaction` and its value now |
| `suggested` | A value that gives four times the room the dump needs |

To act on it, set `max_locks_per_transaction` in `postgresql.conf` (or the provider's parameter group)
to the suggested value and restart PostgreSQL; the setting cannot be changed while it runs, so DeskDB
offers no button. Each lock slot costs a few hundred bytes of shared memory.

## The database link: TLS and the hybrid group

In `deploy/compose.yml` the app talks to PostgreSQL over TLS 1.3 with the hybrid post-quantum key exchange `X25519MLKEM768` as the only group the server accepts (`ssl_groups`, which PostgreSQL has had since version 18 as the successor of `ssl_ecdh_curve`; it needs OpenSSL 3.5 or newer for the hybrid group; the smoke test prints the OpenSSL version it ran against). The server side of this is configuration PostgreSQL documents. What can be observed, and where:

| What | How it is checked |
|---|---|
| The app's connections use TLS 1.3 | `SELECT ssl, version, cipher FROM pg_stat_ssl` (join `pg_stat_activity` on `pid`). `deploy/scripts/smoke-app.sh` asserts it for every session of the app and for a running `pg_dump`; CI's `container` job runs it. |
| The server negotiates `X25519MLKEM768` and refuses TLS 1.2 | `openssl s_client -starttls postgres -connect HOST:5432 -groups X25519MLKEM768` prints `Negotiated TLS1.3 group`. The smoke test runs it inside the PostgreSQL container when that image has the `openssl` command, and says so in its log when it does not. |
| The group of a given session | **Not observable from SQL.** `pg_stat_ssl` has no column for the key exchange group; the smoke test prints the columns of the server it runs against. Neither `log_connections` nor libpq reports the group, and libpq has no documented setting to choose it: it uses the OpenSSL defaults of the client, which since 3.5 offer the hybrid group first. So for `pg_dump` and `pg_restore` the proof is indirect: the server accepts only that group, and a session of `pg_dump` is established (TLS 1.3 in `pg_stat_ssl`), which cannot happen unless the client offered it. |

If the smoke test fails with a refused connection after you changed the PostgreSQL image, the client in the app image and the server disagree about groups: check `openssl version` in both.

## Post-quantum status

Status: M5-S15. The admin panel's **Encryption** section lists every destination the server connected to, the key exchange it last negotiated (hybrid, classical, local socket or plain text) and when, the switch "Require a post-quantum hybrid key exchange" per class of destination, the inbound hop and the signing key. The same facts are in the scorecard row "Outbound connections use a post-quantum hybrid key exchange".

- **What is recorded** is what the TLS handshake negotiated (`ConnectionState.CurveID`), per class (database, S3 and WebDAV and SFTP backup targets, attachment storage, SMTP, single sign-on, webhooks, automations, alert channels, update check, breached-password check) and host. The row is written when the group changes and at most once an hour otherwise (`deskdb.tls_seen`). A destination is shown only after a connection to it was made.
- **Require hybrid** is off by default for every class. When it is on and the other side negotiates a classical group, the handshake fails before anything is sent (for SFTP the client then offers only `mlkem768x25519-sha256` in its key exchange, so a server without it fails the negotiation before the password or key is used), with an error that names the setting (`tls.require_hybrid.<class>`), the connection is counted as refused in the panel, and the scorecard row warns for a day. Turn it on per class once the panel shows that the destination is hybrid. For the database link the switch is the environment variable `DESKDB_DATABASE_REQUIRE_HYBRID=on` (the database is reached before the settings can be read); leave it off for a PostgreSQL that has no hybrid group in `ssl_groups`, or the server will not start. The compose files set the server side (`ssl_groups=X25519MLKEM768`), which already refuses a classical client; the variable makes the client check it too.
- **Local connections** (a Unix socket to PostgreSQL) show as "local socket: no network encryption needed". A connection without TLS shows as "plain text".
- **The inbound hop.** Behind a reverse proxy DeskDB sees no handshake. The panel shows "terminated by your proxy: not visible to DeskDB" and the one-line check, for example `openssl s_client -connect deskdb.example.com:443 -groups X25519MLKEM768 </dev/null 2>&1 | grep 'Negotiated TLS1.3 group'` (OpenSSL 3.5 or newer). With the built-in HTTPS the groups browsers negotiated since the start are counted and shown.

## Disk full

Status: milestone M5, item S08. A full WAL directory stops PostgreSQL with a PANIC, and a full data
volume takes the instance down at the worst time. The disk-full guard (`internal/diskguard`) keeps
that from happening unseen: it warns early, then stops the instance from writing before the disk is
really full, and it keeps a reserve that an admin can free in an emergency.

**What is watched.** The volumes of the data directory (`DESKDB_DATA_DIR`), the attachment
directory (`<data>/attachments`, with the local attachment backend) and, when this process can see
it, the PostgreSQL data directory (asked from the database as `data_directory`; with PostgreSQL in
another container it is not visible and not watched, so watch that volume with your own monitoring).
Paths on one volume are judged once. The check runs at start and every 30 seconds, every 10 while a
line is crossed.

**The lines.** Each line is given as a share of the volume and as bytes, and the **smaller** of the
two applies, so a large disk is judged by the byte figure and a small one by the percentage. Free
space below the line means "low".

| Line | Defaults | What happens below it |
|---|---|---|
| Warning | 10% or 2 GiB (`DESKDB_DISK_WARN_PERCENT`, `DESKDB_DISK_WARN_BYTES`) | The alert `disk.warning` (banner, mail and the other channels, see Alerts). [App databases](POSTGRES.md#app-databases) become read-only. |
| Critical | 5% or 500 MiB (`DESKDB_DISK_CRITICAL_PERCENT`, `DESKDB_DISK_CRITICAL_BYTES`) | Read-only mode and the alert `disk.critical`. |

Examples with the defaults: on a 2 TB disk the warning is at 2 GiB free and the critical line at
500 MiB; on a 10 GB disk they are 1 GB and 500 MiB; on a 4 GB card 400 MB and 200 MB. The critical
line is never above the warning line (the settings are refused when it is). `DESKDB_DISK_GUARD=false`
switches the whole guard off.

**Read-only mode.** While any watched volume is below the critical line:

- every change through the API (anything but GET, HEAD and OPTIONS) is answered `503 Service
  Unavailable` with the problem type `urn:deskdb:problem:read-only` and `Retry-After: 60`. The web
  app shows a banner that says so, in English or German. Reading, queries (the POST routes that only
  read), downloads and the live connection keep working.
- sign-in, the second step, and sign-out keep working, so people and admins can still get in. An admin
  also keeps what recovery needs: releasing the ballast, changing the backup settings and running a
  backup, acknowledging alerts, discarding a job and changing the log level. The list is
  `httpx.ReadOnlyExempt`; a test drives every write route of the API description against it.
- background jobs that write wait in the queue (a running job finishes). Mail, alert delivery and the
  housekeeping that shrinks data (audit, history, notification and job clean-up) go on. Every other
  kind pauses, including kinds added later. Backups continue when their target is another volume or
  S3; a local backup directory on the full volume waits.

Read-only mode ends **by itself**, within about 30 seconds, once every volume is back above the
warning line. Between the lines the mode stays as it is, so the instance does not flap. Nothing needs
restarting.

**The ballast.** A file `ballast` in the data directory, 256 MiB with `DESKDB_PROFILE=pi` and 1 GiB
otherwise, never more than 5% of the volume (`DESKDB_DISK_BALLAST_BYTES` sets another size, `0` none).
It is made when the server starts and the volume stays above the warning line with it; it is
preallocated with `fallocate` where the file system can do that, else written with real bytes, never
a sparse file. Do not put anything else at that path. Backups do not include it.

It is released only by an explicit admin action, never by the guard:

- the **Disk** section of the admin panel: *Release the ballast* (audited as `admin.ballast_release`);
- `deskdb ballast release` on the server, over the control socket in the data directory (the same
  way as `deskdb kit show`; `deskdb ballast status` shows the volumes without changing anything).
  Use it when the web app cannot be reached. Both need the server to be running and its control
  socket to exist. If the server is not running, delete `<DESKDB_DATA_DIR>/ballast` by hand.

Both show the recovery steps. Releasing gives the space back at once but does not end read-only mode:
that ends only above the warning line. The guard makes the ballast again by itself when the volume is
above the warning line.

**Recovery steps.**

1. Find what takes the room: the Storage section lists the largest workspaces and bases;
   `du -xh --max-depth=2 <data directory>` shows the files.
2. Release the ballast if PostgreSQL or the web app is struggling.
3. Delete old local backups after copying them elsewhere, empty the trash of large bases, or remove
   files that are not DeskDB's. If the volume can grow (cloud disk, LVM), grow it.
4. Wait for read-only mode to end; the banner and the alert go away with it.

**Upgrading from M4.** Nothing needs doing. After the upgrade the server makes the ballast file in
the data directory, so a volume that was already close to the warning line loses 256 MiB to 1 GiB of
free space, and an instance that was short of room is told so (alert, and read-only mode below the
critical line) where it used to run until PostgreSQL failed. Set `DESKDB_DISK_GUARD=false` to keep
the old behaviour.

## PostgreSQL extensions

DeskDB runs on a PostgreSQL it does not control, so it finds out at run time which extensions the server has. The one it uses is **pgvector** (PostgreSQL licence), for search by meaning. It is never required: without it every other feature, text search included, works unchanged.

**What DeskDB does.** At start and then hourly it reads the catalogue (`pg_available_extensions`, `pg_extension`) and caches the answer. The admin panel's *Extensions* page shows it: not installed on the server, installed but not created in this database, or created, with the version, the oldest version DeskDB accepts, and what it enables. The state is *absent*, *available* or *ready*; search by meaning is on only when the extension is ready, created in the schema `deskdb_ext`, at least version 0.8.0, and the application role may use the schema.

**Creation.** When the extension is available and the instance setting `extensions.vector` is `auto` (the default; `off` never creates it), the maintenance process ([above](#the-maintenance-process)) runs, as the owner role, every ten minutes and at every start:

```sql
CREATE SCHEMA IF NOT EXISTS deskdb_ext;
CREATE EXTENSION IF NOT EXISTS vector SCHEMA deskdb_ext;
GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app;
GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_bases;
```

and records the audit event `extension.created` (`extension.updated` for an update). The application role never creates extensions. All references to the extension's types and functions are schema-qualified (`deskdb_ext.halfvec`), so it does not depend on any search path.

**Where creation is refused.** pgvector is not a trusted extension, so a role that is not a superuser may not create it unless the server's operator allows it. Nothing fails: the refusal is recorded, DeskDB runs without search by meaning, and the Extensions page shows the exact SQL above for a database administrator, who runs it once (as a superuser, or the managed service's admin role). The next look, at most an hour later or when the page is opened, shows it ready. The all-in-one image marks the extension trusted, so the owner role creates it there.

**Minimum version.** 0.8.0 (October 2024). It adds iterative index scans, which keep a filtered nearest-neighbour search (and every DeskDB query is filtered by permission) from returning too few rows, and it is the first release without PostgreSQL 12. An older version is not used: the page shows the version found and what to do, and DeskDB does not create an old extension from an old package.

**Upgrading the extension.** After a package or image update the server's files are newer than the created version. The maintenance process runs `ALTER EXTENSION vector UPDATE` by itself (audit event `extension.updated`) when it may; otherwise the Extensions page shows that line for a database administrator. Update the package or image first, then the extension.

**If the extension goes away.** A restore onto a server without pgvector, or a server that was replaced, leaves embedding fields without their extension. Table health then shows one line for each affected table, the fields are paused, text search still works, and nothing crashes. An instance restore never runs the dump's own `CREATE EXTENSION vector` (only a superuser may create pgvector): it creates the extension in `deskdb_ext` itself where its role may, and otherwise, like a base restore onto such a server, leaves the vector side tables out, with a note in the restore's output, and pauses the fields. The weekly restore drill does the same in its scratch database; a drill that had to leave the side tables out succeeds with the note "Vectors not verified". Once pgvector is back, the hourly check (or **Resume** in the field's settings) resumes them, makes the side tables again, and computes every vector anew, which sends the texts to the AI provider again.

**Enabling pgvector on common services.** Check the service's current documentation; the usual steps are:

| Where | How |
|---|---|
| Debian, Ubuntu (PGDG repository) | `apt install postgresql-19-pgvector` (your major version in the name), then let DeskDB create it, or run the SQL line once as a superuser. |
| RHEL, Fedora, Rocky (PGDG) | `dnf install pgvector_19` (name differs by repository), then as above. |
| Alpine | the `pgvector` package of the same Alpine release as your PostgreSQL, or build from source as `deploy/Dockerfile` does. |
| Amazon RDS and Aurora for PostgreSQL | Supported on current versions. Connect as a user with the `rds_superuser` role and run the SQL line (or grant `rds_superuser` to the role in `DESKDB_OWNER_DATABASE_URL`). No parameter group change. |
| Google Cloud SQL, AlloyDB | The extension is available; run the SQL line as the `cloudsqlsuperuser` or a user with that role. |
| Azure Database for PostgreSQL | Allow-list it first: set the server parameter `azure.extensions` to include `VECTOR`, then run the SQL line. |
| Supabase, Neon, Crunchy Bridge | Available; run the SQL line, or use the service's extension switch, then reload the Extensions page. |

On a service where the extension's schema is fixed (for example it must live in `public` or `extensions`), move it with `ALTER EXTENSION vector SET SCHEMA deskdb_ext;` (pgvector is relocatable); the Extensions page shows this line when it finds the extension elsewhere.

## Workspace time zone

`workspaces.time_zone` (migration 0093, default `UTC`) is the IANA zone a workspace's days, weeks and
months begin and end in. `GET` and `PUT /api/v1/workspaces/{id}/time-zone` read and set it (owners
and admins set it; the audit event is `workspace.time_zone_update`); the session also carries it as
`timeZone`, and the command palette has the entry "Time zone of this workspace". It is the default of
a bucketed aggregate (`aggregateRecords`, the MCP tool `deskdb_aggregate`) that names no zone, and of
a shared chart. A chart view stores the zone it was saved with (the workspace's, when the person
chose none), so changing the workspace zone later moves no saved chart. Summary tables keep their
buckets in UTC: a daily summary answers an aggregate only in UTC, an hourly one also in a zone whose
offsets are whole hours; in any other zone the aggregate reads the source table.

## Sorting and collations

Status: milestone M5, item S10.

**What the problem is.** PostgreSQL sorts text with a collation. The default collation of a database
is fixed when the cluster is created, comes from the operating system's C library (or ICU), and
differs between images. Three things follow: lists look different on different installs, a library
update can change the order under existing indexes and silently break them (the scorecard row
"Collation versions match" exists for this), and text comparisons in a query depend on all of it.

**What DeskDB does.**

1. *New clusters use the built-in C.UTF-8 provider.* The all-in-one image and the compose file's
   PostgreSQL service run `initdb --locale-provider=builtin --builtin-locale=C.UTF-8` (set in
   `deploy/aio-entrypoint.sh` and `deploy/compose.yml`, PostgreSQL 17 and later). The built-in
   provider orders by code point, ships inside PostgreSQL, and has no version: no library update can
   change it, so no index of DeskDB's own tables depends on one. Unique and equality semantics are
   code-point exact everywhere.
2. *User-visible sorts are explicit.* A sort of a text, long text, email or URL field, and of a
   formula whose result is text, is `ORDER BY ((column) COLLATE "de-x-icu")`; the comparison a
   cursor uses to continue a page is collated the same way, or pages would repeat or skip rows. The
   ordering comparisons `<`, `<=`, `>` and `>=` between text in a formula are collated too. `=`, `<>`,
   "contains", grouping, unique indexes and everything that is not text keep the database's rules; the
   ICU collations used are deterministic, so no two different strings ever compare equal.
3. *The collation comes from the workspace's sort locale.* `workspaces.sort_locale` (migration 0048)
   is a language tag, default `und`: the CLDR root order, a sound order for every language (digits
   before letters, accents and case only break ties, lower case first). Owners and admins set it with
   `PUT /api/v1/workspaces/{id}/sort-locale` (`{"locale": "de"}`; `GET` on the same path reads it,
   with the collation it became). There is no screen for it yet. The tag is matched against
   `pg_collation` (a regional tag falls back to its language, `de-CH` to `de-x-icu`, an unknown
   language is refused) and the collation name that reaches SQL is always one the catalogue holds,
   written as a quoted identifier. A tag from a request is never put into a statement.
4. *Without ICU* (a PostgreSQL built without it) every workspace sorts with the fallback collation:
   `pg_c_utf8` where it exists (PostgreSQL 17 and later), else `C`. Both order by code point, so
   capital letters precede small ones and `Ä` follows `z`. The setting is still stored, and takes
   effect when the server has ICU. `GET .../sort-locale` reports `"icu": false` in that case.
5. *Existing clusters are not converted.* An M4 install keeps its default collation (usually glibc
   `en_US.utf8`); it gets the explicit collation in queries and the version check, and the workspaces
   get `und` (see below for what changes).

**How text sorts today, by image.** Measured here: PostgreSQL 16 on Ubuntu 24.04 with its ICU, the
collations `und-x-icu`, `de-x-icu`, `en-x-icu`, `sv-x-icu`, `fr-x-icu` and `C` (the golden tests
`internal/collation` `TestGoldenOrder` and `internal/integration` `TestWorkspaceSortLocale` pin
them, on whatever server runs the tests: CI runs PostgreSQL 19). Derived, not measured, because the
authors' environment has no container runtime: the default of the official images, from the
documentation of PostgreSQL, glibc and musl.

| Where | Default collation of a new database | `Zebra apfel Äpfel Apfel zahl` sorts as |
|---|---|---|
| `postgres:*` (Debian, glibc) | `en_US.utf8` (the image sets `LANG=en_US.utf8`, and `initdb` takes it), libc provider, versioned by glibc | `apfel Apfel Äpfel zahl Zebra` (linguistic) |
| `postgres:*-alpine` (musl) | whatever `LANG` the image sets, musl's `strcoll` compares by code point and has no collation tables, so the order is C-like and unversioned | `Apfel Zebra apfel zahl Äpfel` (code point) |
| DeskDB new cluster (built-in `C.UTF-8`) | `C.UTF-8`, builtin provider, never changes | `Apfel Zebra apfel zahl Äpfel` (code point) |
| any, with `COLLATE "de-x-icu"` / `"und-x-icu"` | explicit, ICU | `apfel Apfel Äpfel zahl Zebra` |
| any, with `COLLATE "sv-x-icu"` | explicit, ICU | `apfel Apfel zahl Zebra Äpfel` |

Sources: PostgreSQL documentation, "Collation Support" and "Locale Support"
(<https://www.postgresql.org/docs/current/collation.html>, `locale.html`), `initdb`
(`--locale-provider`, `--builtin-locale`, PostgreSQL 17 release notes: the `builtin` provider and
`pg_c_utf8`); the Docker Official Image `postgres` README, "Locale Customization" and "Image
Variants" (the Debian image sets `LANG en_US.utf8`; the `-alpine` variant is built on musl, whose
locale and collation support is limited); the musl libc functional differences from glibc
(<https://wiki.musl-libc.org/functional-differences-from-glibc.html>: `strcoll` and `wcscoll` do not
implement locale collation, they compare code points). Before relying on the table for a production
cluster, measure it on the image you run:

```sql
SELECT string_agg(v, ' ' ORDER BY v) FROM unnest(ARRAY['Zebra','apfel','Äpfel','Apfel','zahl']) v;
SHOW lc_collate; SELECT datlocprovider FROM pg_database WHERE datname = current_database();
```

**What changes for an install that upgrades from M4.** Every workspace gets the sort locale `und`
(migration 0048). On a Debian-based PostgreSQL the order of text sorts changes slightly (the root order
instead of glibc's `en_US`: digits, punctuation and accents can order differently); on an Alpine-based
one it changes from code point order to the linguistic one: `apfel` now sorts next to `Apfel`, not
after `Zebra`, and `Äpfel` next to `Apfel`. Set the workspace's language to get its own rules (`de`,
`sv`, ...). Stored values, equality and filters do not change, and no index is rebuilt. If the server
has no ICU the order is unchanged from an Alpine install.

**Rebuilding after a collation change, and which role does it.** Changing indexes needs the table
owner. The admin panel's button queues the job; with the three database roles it runs in
[`deskdb maintain`](#the-maintenance-process), which connects as the owner. A single-role setup, where
the server's own role owns the tables, runs it in the server. If the job stays queued, the maintenance
process is not running (the scorecard row "The database role has least privilege" says so). Collations of `pg_catalog`
(the ICU ones) belong to the superuser: when the owner role cannot `ALTER COLLATION` them the job
rebuilds the indexes, reports that it could not record the version, and the row keeps warning until a
superuser runs `ALTER COLLATION "und-x-icu" REFRESH VERSION;` (or `ALTER DATABASE ... REFRESH
COLLATION VERSION`). DeskDB's own indexes do not use named ICU collations, because the collation is
applied at query time; the job exists for the database default collation of an existing cluster and for
indexes that an operator added.
