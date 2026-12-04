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
