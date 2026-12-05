# Operations

Status: milestone M4, issue #86. What an operator needs to run DeskDB: health and readiness,
metrics, log levels, shutdown, and the admin panel's **Jobs**, **E-mail**, **Storage** and
**System** sections. Instance administration in general is in [`ADMIN.md`](ADMIN.md); background
jobs in [`JOBS.md`](JOBS.md).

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
| `deskdb_mail_sent_total` | | E-mails handed to the SMTP server. |
| `deskdb_mail_failed_total` | | Send attempts that failed, including ones that are retried. |
| `deskdb_backup_last_success_timestamp_seconds` | | Unix time of the last successful backup; 0 before the first. |
| `deskdb_backup_last_size_bytes` | | Size of the last successful backup. |
| `deskdb_backup_failures_total` | | Failed backups. |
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
| `jobs.dead` | warning | A background job is dead (it used up its attempts). | None is dead: each was retried or discarded. | Jobs |
| `database.checksum_failures` | critical | PostgreSQL counted a page checksum failure in this database (`pg_stat_database.checksum_failures` above zero). Raised by the scorecard run, so only the running server raises it; `deskdb doctor` just shows the row. | The count is back to zero (PostgreSQL resets it with `pg_stat_reset()`; do that only after the cause is dealt with). | Setup scorecard |

Every message exists in English and German. The banner and the admin panel use the language of the
request; e-mail uses each admin's language; the webhook and push URL use the language chosen in the
section.

**Where admins see alerts.** A banner above every page of the app, for instance admins only, with
the title, a link to the fix and *Acknowledge*. It appears without a reload: the server announces
`alerts.changed` to every active admin's own realtime resource (`user`), and the page reads the list
again. An acknowledged alert leaves the banner and stops notifying, but stays open (and in the
section's list) until its cause is gone. The admin panel's **Alerts** section lists the open alerts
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
existing indexes. Take a backup, run `REINDEX DATABASE <name>;`, then `ALTER DATABASE <name> REFRESH
COLLATION VERSION;` and, for each named collation, `ALTER COLLATION <name> REFRESH VERSION;`.

**Wraparound, transactions and slots.** End or roll back the offending session or prepared transaction
(`SELECT pg_terminate_backend(pid)`, `ROLLBACK PREPARED 'gid'`), drop an abandoned slot with
`SELECT pg_drop_replication_slot('name')`, then `VACUUM (FREEZE)` the oldest tables if the age stays
high.

**Upgrading from M4.** Nothing needs doing. The rows are new; an install without checksums (every M4
install made before PostgreSQL 18) shows one failing row with the steps above, a database reached over
a compose network with `sslmode` below `verify-full` shows a warning.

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
| Warning | 10% or 2 GiB (`DESKDB_DISK_WARN_PERCENT`, `DESKDB_DISK_WARN_BYTES`) | The alert `disk.warning` (banner, mail and the other channels, see Alerts). |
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
  Use it when the web app cannot be reached.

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
