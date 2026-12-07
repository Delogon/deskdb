# Background jobs and email

Status: milestone M3, issue #41. Companion to [`ARCHITECTURE.md`](ARCHITECTURE.md) §5.8. This
is the handoff for everything that runs outside a request: invitations, notifications,
webhooks, automations and audit retention.

## 1. Jobs

A job is a row in `deskdb.jobs`. There is no broker; PostgreSQL is the queue.

### Defining and enqueuing

A module registers its job kinds on the application's queue (`App.Jobs`) while the app is
built, before `Start`. The arguments are a Go type stored as JSON:

```go
type inviteArgs struct {
    InvitationID uuid.UUID `json:"invitationId"`
}

kind := jobs.Register(q, "invites.expire", jobs.KindOptions{MaxAttempts: 5},
    func(ctx context.Context, job jobs.Job[inviteArgs]) error {
        // job.Args.InvitationID, job.Attempt, job.MaxAttempts
        return nil
    })

// Inside the transaction that makes the change:
_, err := kind.Enqueue(ctx, tx, inviteArgs{InvitationID: id})
// Later rather than now:
_, err = kind.Enqueue(ctx, tx, args, jobs.RunAt(time.Now().Add(24*time.Hour)))
```

Enqueue takes the caller's transaction, so a job exists exactly when the change that asked for
it commits. `kind.EnqueueMany(ctx, tx, []args)` adds many jobs of a kind in one statement, as
automations do for a write that fires many runs. A queue only claims the kinds it registered.

**Handlers must tolerate running twice.** A worker can crash after the work but before
recording it, and the job then runs again. Make the effect idempotent (an upsert, a check of
what was already done, a unique key at the receiver).

### States

| State | Meaning |
|---|---|
| `queued` | Waiting for `run_at`. |
| `running` | Claimed by a worker until `lease_until`. |
| `failed` | The last attempt failed (`last_error`); it runs again at `run_at`. |
| `done` | Finished. |
| `skipped` | The handler returned `jobs.Skip(reason)`: there was nothing useful to do. |
| `dead` | Out of attempts, or the handler returned `jobs.Permanent(err)`. Kept for inspection. |

A handler returns `nil` for success, an error to retry, `jobs.Permanent(err)` when a retry
cannot help (bad arguments, a rejected recipient), or `jobs.Skip(reason)`. A panic counts as a
failed attempt.

### Claiming, leases and retries

- Workers claim due jobs with `FOR UPDATE SKIP LOCKED`, by priority and then oldest first. One
  query fills every free worker; an idle queue looks again every second. Several processes may
  share the table.
- Fairness between kinds: `KindOptions.Priority` (or `Queue.Tune`) ranks kinds, and
  `MaxConcurrent` caps how many jobs of a kind run at once in a process (`jobs.AllButOne` leaves
  one worker free). Mail, `webhooks.fanout` and `automations.schedule` have priority 10;
  `automations.run` and `webhooks.deliver` run on all workers but one, so an import that fires
  thousands of runs does not hold up invitations, notifications or the schedule tick.
- A claim is a lease (one minute by default) renewed every third of the lease while the handler
  runs. If the worker dies, the lease runs out and the job returns to `failed`, counting the
  lost attempt, so a job that crashes its worker every time ends up `dead` instead of looping.
- A worker that loses its lease (it was too slow to renew it) cancels its attempt; only the
  holder of the current claim token can record an outcome.
- After a failed attempt the wait is `Backoff`, doubled for each further attempt up to
  `MaxBackoff`, spread by ±10% so that jobs that failed together do not retry together.
  Defaults: 10 attempts, 10 s doubling to 1 h, 5 minutes per attempt.
- `done` and `skipped` jobs are removed after 7 days, `dead` ones after 30.

### Recurring jobs

```go
err := kind.Every("audit-retention", "0 3 * * *", retentionArgs{})
```

The audit log's retention (`audit.prune`, [`AUDIT.md`](AUDIT.md)) and the record history's
(`history.prune`, daily at 03:43 UTC, in steps along the primary key; with
`DESKDB_HISTORY_RETENTION=0` it finishes as `skipped`) are such schedules, so only one process
prunes however many run.

The spec is a five-field cron expression in UTC (`minute hour day-of-month month
day-of-week`, with `*`, lists, ranges and steps), or `@hourly`, `@daily`, `@weekly`,
`@monthly` or `@every 15m`. Schedules live in `deskdb.job_schedules`:

- The run is enqueued in the same transaction that moves `next_run_at` forward, with the row
  locked, so two processes or a restart never enqueue the same run twice.
- A restart keeps `next_run_at`; changing the spec in code recomputes it. A schedule that is no
  longer defined in code is removed at start.
- Runs missed while the server was down are made up once, not once per missed time.
- Two processes can split the kinds (`Queue.SetClaimable`): `deskdb serve` leaves the kinds that
  need the database owner role to `deskdb maintain` ([`OPERATIONS.md`](OPERATIONS.md#the-maintenance-process)).
  Every kind is registered in both, so either can enqueue it; each process claims, schedules and
  removes the schedules of its own kinds only, so neither undoes the other's.

`jobs.ParseScheduleIn(spec, loc)` reads the same expressions as wall-clock time in a time zone,
for schedules that people set, such as automations (docs/AUTOMATIONS.md). A time that the change
to summer time skips does not run that day; a time the change back repeats runs once.
- While a run is still queued, running or waiting to retry, the next one is not added.

A kind that runs long can keep its progress in its own table and continue from it when it is
retried or reclaimed. `tables.convert_field` (a field type conversion on a large table, see
[`TABLES.md`](TABLES.md) section 8) walks a whole table in one attempt with a 24 hour timeout,
saves a cursor after every batch, and rolls the change back when it dead-letters.

### Shutdown

On `SIGTERM` the queue stops claiming and gives running jobs up to 10 seconds to finish. Jobs
still running then are cancelled and handed back as `queued` without counting the attempt, so
the next start runs them again.

### Workers and metrics

`DESKDB_JOB_WORKERS` sets how many jobs run at once (1 on the `pi` profile, 2 on `mini`, 4 on
`standard`). It must stay below the database pool size.

The job series (`deskdb_jobs{kind,state}`, `deskdb_jobs_finished_total`, `deskdb_jobs_duration_seconds`) are listed in
[`OPERATIONS.md`](OPERATIONS.md). Failed and dead jobs can be retried or discarded in the admin panel's Jobs section.

A growing `dead` count or `failed` gauge is worth an alert.

## 2. Email

`internal/mail` renders a template and sends it through the queue (kind `mail.send`):

```go
_, err := app.Mail.Send(ctx, tx, mail.Message{
    To:       "Ada <ada@example.org>",
    Template: "invitation",
    Lang:     user.Language, // "de", "de-AT", "en"…; anything else falls back to English
    Data:     map[string]any{"Inviter": name, "Token": token},
})
```

`Send` checks the address and renders the message before enqueuing, so a mistake is returned
to the caller, and the job stores the rendered message, so a retry sends exactly the same one.

### Templates

Templates live in `internal/mail/templates`, one pair of files per language (English and
German are required for every template; a test checks it):

- `NAME.LANG.txt` defines `subject` and the plain-text `body`.
- `NAME.LANG.html` defines the HTML `body`, placed in `layout.html`.

Data is `.Data`; a missing key is an error. `{{link "/path"}}` builds an absolute link on
`DESKDB_PUBLIC_ORIGIN` and accepts only paths, so a template cannot link elsewhere, and
`{{origin}}` is the origin itself. HTML is escaped by `html/template`.

### Settings

| Variable | Default | |
|---|---|---|
| `DESKDB_SMTP_HOST` | | SMTP server. Without it no mail is sent (see below). |
| `DESKDB_SMTP_PORT` | 587, 465 with `tls`, 25 with `none` | |
| `DESKDB_SMTP_TLS` | `starttls` | `starttls` (required, not opportunistic), `tls` (implicit TLS) or `none`. |
| `DESKDB_SMTP_USER`, `DESKDB_SMTP_PASSWORD` | | Both or neither. Not allowed with `none`. |
| `DESKDB_SMTP_FROM` | | Required with a host, e.g. `deskdb <db@example.org>`. |

All are validated at start, and `deskdb config` prints them with the password masked.

**Without SMTP**, every message is still enqueued and then finished as `skipped` with the
reason "SMTP is not configured", and a warning names the template and the recipient. The
server also warns once at start. Nothing is lost silently, and setting the host later does not
resend skipped mail.

**Failures:** a permanent (5xx) rejection of the recipient or the message makes the job `dead`
at once. Anything else, such as an unreachable server, a 4xx reply or a rejected sender, is
retried for about a day and a half (40 attempts, 30 s doubling to 1 h).

## The heavy lane

Work that reads or writes a whole user table (index builds, embedding backfills, summary refreshes, table conversions,
partition work) runs in the heavy lane (`jobs.Runner.Heavy`, called from an ordinary job's handler):

- **One at a time per instance.** The lane is a PostgreSQL advisory lock, so it spans `deskdb serve` and
  `deskdb maintain`. Waiting jobs get it in the order they asked. A waiting job holds no database connection.
- **Not a worker.** When a job's handler enters the heavy lane, it gives its worker slot back to the queue, and the
  queue then runs at most one job of that kind at a time per process. Mail, webhooks, automations and backups keep
  running while a heavy job waits or works, even with a single worker (`pi`), and a backup that starts makes the
  heavy job pause.
- **Disk.** The caller states the bytes it needs. The lane refuses to start when the database volume has less than
  that above its critical line, and stops a running job when the disk guard trips.
- **Pauses.** A heavy job waits while a backup, a snapshot or a restore drill runs, before it starts and at each
  checkpoint.
- **Progress and cancel.** Each heavy job has a row in `deskdb.heavy_jobs` with its progress, so the table health view
  of any process shows it and can ask for a cancel. A job whose process died is marked failed (a waiting one once it
  has not checked in for a minute). Finished rows are kept
  for 30 days.
- A heavy job is resumable or leaves nothing behind when it stops. None can be started through MCP.
