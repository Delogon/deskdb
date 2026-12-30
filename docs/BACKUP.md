# Backup and restore

`deskdb backup` writes one archive of a whole installation. `deskdb restore` loads it into an empty database. The engine is the package `internal/backup`; scheduled backups, S3 targets, the admin view, snapshots and safe upgrades build on it.

The database part of the archive is written by `pg_dump` and read back by `pg_restore`; everything around it (the manifest, the attachment files, checksums and encryption) is DeskDB's own. Backups, restores and snapshots therefore need the PostgreSQL client programs `pg_dump` and `pg_restore` of the server's major version or newer. The container images have them; for a binary install see [INSTALL.md](INSTALL.md), which also describes `DESKDB_PG_DUMP` and `DESKDB_PG_RESTORE` for programs outside `PATH`. Passwords are never put on their command line: they get the connection string without it and the password in their environment.

## Commands

```
deskdb backup [--output <file>|-] [--base <base id>] [--plain]
deskdb restore [--yes] [--force-replace] [--skip-attachments]
               [--target-schema <name>] [--with-metadata] [--skip-app-databases]
               [--passphrase-file <file> | --kit <file> | --recovery-key-file <file>] <archive>
deskdb restore --app-database <name> [--yes] [--kit <file> | ...] <archive>
```

Both read the usual `DESKDB_*` configuration (`DESKDB_DATABASE_URL`, `DESKDB_DATA_DIR`, the attachment settings).

`backup` writes `deskdb-backup-<UTC time>.tar.gz.enc` in the current directory by default: **the archive is encrypted** with the instance's recovery key, as scheduled backups are (see [Encrypted archives](#encrypted-archives)). That needs the instance's secret key (`DESKDB_SECRET_KEY`, `DESKDB_SECRET_KEY_FILE` or `secret.key` in `DESKDB_DATA_DIR`) to open the recovery key; without it the command stops and says so rather than write a plain archive. `--plain` writes an unencrypted `.tar.gz` on purpose. `DESKDB_BACKUP_ENCRYPTION` and `DESKDB_BACKUP_PASSPHRASE` choose another mode here too (`none` writes a plain archive). `--output -` streams the archive to standard output (encrypted too). A file is written under a temporary name and renamed when the backup is complete, so a failed backup never leaves a plausible archive behind. It runs beside a live server. A summary goes to standard error.

`restore` needs a file, not standard input, because it reads the archive more than once: first to check it, then to load it.

## What the archive holds

| Part | How |
| --- | --- |
| Database | `pg_dump` of the whole database in custom format, uncompressed (`-Fc -Z0`: the archive is compressed already): the `deskdb` schema with `schema_migrations`, every base schema (`b_*`), and the extensions the database has. |
| [App databases](#app-databases) | `pg_dump -Fc -Z0` of each `app_…` database. |
| Attachments, local backend | Every file under `DESKDB_DATA_DIR/attachments`, including files only the trash still refers to. |
| Attachments, S3 backend | `attachments-s3.json`: bucket, endpoint, region and the object keys that rows refer to. **The objects are not in the archive.** Back the bucket up with the means of the storage provider (versioning, replication). |

The `deskdb` schema includes sessions, secret key check values, password hashes and API token hashes. Treat an archive like the database itself: it is encrypted by default, but not when `--plain` or `backup.encryption = none` say otherwise (see [Encrypted archives](#encrypted-archives)). `DESKDB_SECRET_KEY` is not in the archive, and the restored instance cannot read sealed secrets (webhook secrets, TOTP secrets) without the same key.

### Format (version 2)

A gzip-compressed tar stream. Entries, in order:

1. `manifest.json`: `kind`, `format` (2), `deskdbVersion`, `migrationVersion` and the applied `migrations` with their checksums, the data `layoutVersion` ([UPGRADING.md](UPGRADING.md#data-layout-version)), `serverVersionNum`, `createdAt`, `scope`, the exported `snapshot` id, the base `schemas`, for a base archive the `tables` of the `deskdb` schema whose rows it holds (in load order, with their columns), the `attachmentBackend` and `notes`.
2. `db/database.dump/<NNNNNN>`: the output of `pg_dump -Fc -Z0`, cut into chunks of about 4 MiB (a tar entry needs its size up front, and pg_dump's is not known until it ends). Concatenating the chunks gives the dump that `pg_restore` reads.
3. Base archives only: `data/deskdb/<table>/<NNNNNN>.copy`, the `COPY` text-format stream of the base's rows of one `deskdb` table, cut into chunks the same way.
4. `attachments/<workspace id>/<file id>[.png]` (local backend), or `attachments-s3.json`.
5. `app-databases/<database>.dump/<NNNNNN>`: the `pg_dump` output of each app database, cut into chunks like the main dump. The manifest lists the databases with their size on the server (`appDatabases`).
6. `trailer.json`: for each entry above its size, SHA-256 and, for data chunks, row count; the row count of each table, counted in the backup's snapshot; for a base archive the value of every sequence owned by a column of the `deskdb` tables it holds (the dump has those of its own tables); attachment keys that rows referenced but storage did not have; for each app database the size and SHA-256 of its dump, or why it could not be made.

Checksums cannot be known before an entry is streamed, so the manifest cannot carry them. The trailer does, and a reader verifies every entry against it. An archive without a trailer is incomplete and is refused.

Format 1, which held the base schemas as DDL read from the catalog and every table as `COPY` chunks, was only written by development builds before backups used pg_dump. It is refused with a message; take a new backup.

## Consistency and memory

The backup opens one connection and one `REPEATABLE READ`, read-only transaction and exports its snapshot with `pg_export_snapshot()` (the id is recorded in the manifest). `pg_dump --snapshot=<id>` then reads the database in exactly that snapshot while the transaction stays open, and the rows of a base archive's `deskdb` tables are copied in the same transaction, so writes during the backup never produce a torn archive: every table is seen as of the same instant. The trailer's row counts are counted in the snapshot too.

Rewriting a table (`ALTER COLUMN ... TYPE`, which DeskDB does for some field changes, or `TRUNCATE`) is not MVCC-safe: a snapshot older than the rewrite sees the table empty. So the backup takes `ACCESS SHARE` locks on every table it dumps right after the snapshot (for a base archive only that base's tables and the `deskdb` tables in scope), waiting at most 30 seconds (`Engine.LockTimeout`, also passed to pg_dump as `--lock-wait-timeout`) so that it fails rather than queueing behind a schema change. It then compares each table's storage file (`pg_class.relfilenode` in the snapshot against `pg_relation_filenode`), and again after pg_dump and after each `COPY`; a table that was rewritten or dropped between the snapshot and the lock stops the backup with an error, and the next attempt succeeds. While a backup runs, a schema change that rewrites a table it holds waits for the backup to finish.

pg_dump's output is cut into chunks and written out as it comes. Memory use is about one chunk, whatever the size of the database. Attachment files are streamed from disk. Nothing is spooled to a temporary file, except that `--output <file>` writes beside its target. If pg_dump fails, the backup fails with what pg_dump printed and no trailer is written, so the partial archive is refused by every reader (and `--output`, scheduled backups and snapshots never keep it).

The transaction stays open while the database part is written, so a slow output delays vacuum of dead rows for that time. Attachment files are copied after the transaction ends.

Because the files are read after the snapshot ends, a file can be gone by then (a trash purge deleted it meanwhile). The backup lists, in the snapshot, every file that rows refer to (attachment cells and comment attachments) and records each one it did not find in the trailer's `missingFiles`, for the whole instance as for one base. A run with missing files still succeeds; a scheduled run shows them in its warning, `deskdb backup` prints them, and a restore's plan warns about them. Local uploads are written under a temporary name (`.upload-…`) and renamed into place when complete; the backup skips those names, so it never archives half a file.

## What the dump covers

pg_dump dumps every object of the schemas it dumps, so nothing in a base schema is left out, whatever made it (a view or a comment someone added by hand comes back too). A database with a schema DeskDB did not create, or with tables in `public`, is still refused for a whole-instance backup: the target of a restore must be a database of DeskDB's own.

Outside DeskDB's own schemas, DeskDB creates nothing but the roles of [PostgreSQL logins](INSTALL.md#roles-for-postgres-connections), which are not in a backup (after a restore they are made again, without a password), and the schemas of their views (`c_*`), which are left out and built again. It makes no extensions and no event triggers. The dump of a whole instance holds the extensions and event triggers of the source (`CREATE EXTENSION IF NOT EXISTS`); the manifest lists them in `notes` and a restore prints them as warnings, because the target server must offer the extensions and restoring event triggers needs a superuser. Table ownership and grants are not restored (`pg_restore --no-owner --no-privileges`): restored objects belong to the restoring role.

## Restore

`restore` checks everything before it touches the database:

- the whole archive is read and every checksum verified, and the trailer must be complete;
- the format version is known (2; format 1 is refused with a message);
- the archive's migration version is not newer than this binary, and its migrations have the same checksums as the binary's;
- the target PostgreSQL is supported (`MinServerVersionNum`) and its major version is not older than the source's;
- the target database is empty. A database that is migrated but holds no user, workspace or base counts as empty. Otherwise `--force-replace` is required, and it drops the `deskdb` schema and all `b_*` schemas. A database with schemas DeskDB did not create is never restored into;
- no server is running against the target (see below);
- the attachment directory has enough free space for the files.

It then prints what it will do and asks for `yes`, unless `--yes` is given.

Then, in this order:

1. The attachment files are written (a failed restore can leave unreferenced files behind, never rows that refer to missing ones).
2. With `--force-replace`, the `deskdb` schema and the base schemas of the target are renamed aside (`<name>_replaced_<random>`), not dropped.
3. `pg_restore --single-transaction --exit-on-error --no-owner --no-privileges` loads the dump: the `deskdb` schema as of the archive's migration (with its `schema_migrations`), the base schemas, the rows, then constraints, indexes and triggers (after the data, which is faster) and the sequence values. Triggers are created after the rows are in, so restored rows are inserted as they were. If pg_restore fails, its transaction changes nothing and the schemas set aside get their names back: the target is as it was.
4. One more transaction drops the schemas set aside and removes conversion triggers that no running field conversion owns.
5. Newer migrations of the binary run, each in its own transaction as `deskdb migrate` does, and the data is upgraded to the build's layout; if one fails the data is restored and `deskdb migrate` can be run again.

If the process dies between steps 2 and 4, the old contents are still in the `*_replaced_*` schemas, and the next restore refuses the database (it holds schemas DeskDB did not create) until they are dropped or renamed back.

`--skip-attachments` restores the database only. A restore of files into an S3-backed instance is not supported; use `--skip-attachments` and upload the files of `attachments/` yourself.

After that, the [app databases](#app-databases) in the archive are restored one by one. One that fails does not undo the rest: the command names it and ends with an error, and you can try it again with `--app-database`.

### The server must not run

A running server holds a shared advisory lock on a connection of its own (`backup.HoldServerLock`); restore takes the lock exclusively and refuses if it cannot. As a second line, restore refuses while another session named `deskdb` is connected to the database, which also catches a running `deskdb migrate`. Stop the server, restore, start the server.

### Restore in the all-in-one image

The server runs whenever PostgreSQL runs in the all-in-one image, so `restore` would refuse. Use maintenance mode, which starts PostgreSQL only:

```sh
docker stop deskdb && docker rm deskdb            # or: docker compose -f deploy/compose.aio.yml down
# start again with the same volume and AIO_MODE=maintenance, for example
docker run -d --name deskdb --stop-timeout 40 -v deskdb_data:/data \
  -e DESKDB_PUBLIC_ORIGIN=http://localhost:8080 -e AIO_MODE=maintenance \
  ghcr.io/delogon/deskdb-aio:latest
docker cp backup.tar.gz deskdb:/tmp/backup.tar.gz   # or keep it on the volume, under /data
docker exec deskdb deskdb restore --force-replace /tmp/backup.tar.gz
docker rm -f deskdb                                # then start the normal container again, without AIO_MODE
```

Put the archive on the volume (for example `/data/restore.tar.gz`) if `/tmp` is a small tmpfs.

### Older data layouts

The database stores a data layout version (`deskdb.instance_meta`, key `layout_version`), separate from the migration number, and every archive records it in the manifest (`layoutVersion`). A restore of an instance archive from an older layout (or from before the layout was recorded) shows a warning in its plan, and after the commit and the newer migrations it upgrades the data to the layout of the running build. A restore of a base archive runs the layout steps on that base inside its transaction. An archive with a newer layout than the build is refused. See [`UPGRADING.md`](UPGRADING.md).

## App databases

Status: PC05. Code: `internal/backup/appdb.go`, `internal/backup/backupops/appdb.go`, `internal/pgconn/appdb_copy.go`, `internal/pgconn/appdb_backup.go`, migrations 0103 and 0104.

A backup of the instance (scheduled, "Back up now", `deskdb backup`) also dumps every [app database](POSTGRES.md#app-databases) into the same archive, with the same encryption. The copies on further targets, the read-back after each run and `deskdb backup verify` cover them; a damaged dump is reported with the name of its database. The backup before an upgrade leaves them out, because an upgrade does not touch them.

- Each app database is dumped in a snapshot of its own, some time after DeskDB's. The archive does not hold one moment of all databases. [Point-in-time recovery](PITR.md) does.
- An app database that cannot be dumped does not fail the backup: another program must not be able to stop DeskDB's backups. The run's warning names it, and the alert `backup.appdb_failed` stays until a run has all of them.

### Whose rights are used

The content of an app database belongs to another program, which can put code into it. So `pg_dump` and `pg_restore` never sign in as DeskDB's owner role. For each run `deskdb maintain`, or the command, makes a login `deskdb_t_…` that is a member of the app's role and has no other right. It is dropped when the run ends, and stops working after 13 hours in any case. `SET ROLE` from the owner role would not be enough: code in the database could undo it.

On PostgreSQL that you configure yourself, `pg_hba.conf` must let these logins in from DeskDB's addresses; see [POSTGRES.md](POSTGRES.md#binary-systemd-and-external-postgresql).

### Restore one

In **Administration → App databases**, choose **Restore from backup** at the database, pick a backup and type the database's name. The row shows how far the restore is and why it failed. The API is `POST /api/v1/admin/app-databases/{id}/restore-backup`. On the command line, while DeskDB runs:

```sh
deskdb restore --app-database shop deskdb-backup-….tar.gz.enc
docker compose -f deploy/compose.yml run --rm deskdb-maintain restore --app-database shop /data/backups/…
```

The dump goes into a new database. When the whole archive was read, every checksum was right and `pg_restore` succeeded, the sessions on the app database end and the new one takes its name, in one transaction. Then the old one is dropped. Until that moment nothing changes, so a failed restore keeps the old database. There must be room on the disk for both. If `deskdb maintain` stops after that moment, the job only finishes the rest when it runs again: what the app has written since stays.

The login keeps its password. Settings of the database (`ALTER DATABASE … SET`) are kept as they are now. The app database must exist in DeskDB. For one that was dropped, make a new one with the same name first.

### Restore with the instance

`deskdb restore` restores the app databases after DeskDB's own data, and replaces those of the same name. `--skip-app-databases` leaves them out. An app database made after the backup stays on the server, but DeskDB no longer knows it.

On another server the databases come back with their content. Their logins are made again without a password, so set a new one for each. If an app database could not be restored, or was skipped, DeskDB shows it as missing. It then refuses a new password, so that no empty database appears in its place. Restore it (**Restore from backup**), or say that you want to start with an empty one (**Start empty**, or `…/start-empty`). Then set the new password.

A copy of DeskDB on the *same* server cannot restore the app databases: they belong to the first one.

### The last backup before a drop

Before DeskDB drops an app database, it writes an archive of this database alone, `deskdb-backup-app-<name>-<UTC time>-<id>.tar.gz`, to the primary target and to every further target, and reads it back. Without a good archive on the primary target nothing is dropped, and DeskDB tries again: eight times over some hours, then again with the next check. The app database shows the error. To drop it without a last backup, choose **Delete without a last backup** at the database, which the page offers while the backup fails, or send `skipBackup: true` with the drop.

This is a job of its own (`pgconn.final_backup`), so a large database does not hold up the work on other logins.

These archives are kept as long as a backup of the same moment could be: while fewer than `keep_last` backups are newer, or for `keep_daily` days, `keep_weekly` weeks or `keep_monthly` months of 31 days, whichever is longest. `GET /api/v1/admin/app-databases/backups?name=shop` lists every stored archive that holds a database, also after it was dropped.

### Limits

- What the owner of the database may not read is not in the dump. A table with `FORCE ROW LEVEL SECURITY` makes the dump fail.
- Grants to other roles, publications and subscriptions do not come back.
- An extension that a superuser made (pgvector, for example) cannot be made by the restore, which then fails. DeskDB does not offer such extensions to app databases.

## Scheduled backups

Status: M4, issue #83; on and encrypted by default since M5 (S4). Code: `internal/backup/schedule*.go`, `internal/backup/targets`, the admin API in `internal/admin/ops_backups.go` and the **Backups** section of the admin panel.

A new instance backs up **every night, encrypted, with no setup**: see [Defaults](#defaults). An instance admin changes this in the admin panel (Backups) or with environment variables. A run is a job (`backups.run`) that streams a whole-instance archive to the target, verifies it, records it and prunes by retention. Nothing is written to a local temporary file for an S3 target: the archive is cut into multipart parts of 16 MiB that are uploaded as they are produced, so memory use is one part. (The part size doubles every 2000 parts, so an archive can grow to about a terabyte within S3's 10000-part limit.)

### Settings

Every setting is an instance setting (changes are audited as `admin.setting_update`) and can be forced by an environment variable, which then shows as locked in the panel and cannot be changed there. A value that does not fit stops the server at start.

| Setting | Variable | Default | |
|---|---|---|---|
| `backup.schedule` | `DESKDB_BACKUP_SCHEDULE` | not set: daily at about 03:00 server time | Five-field cron in UTC, `@daily`, `@weekly`, `@every 6h`. An empty value saved in the panel, or `off` in the environment, switches scheduled backups off (an empty environment variable counts as not set). Changing it counts from now: it never runs at once and never makes up the past. |
| `backup.target` | `DESKDB_BACKUP_TARGET` | `local` | `local` or `s3`. |
| `backup.local_dir` | `DESKDB_BACKUP_DIR` | `DESKDB_DATA_DIR/backups` | Absolute path. Created with mode 0700; archives are 0600. |
| `backup.s3_bucket`, `_endpoint`, `_region`, `_prefix` | `DESKDB_BACKUP_S3_BUCKET`, `_ENDPOINT`, `_REGION`, `_PREFIX` | | An S3-compatible bucket of its own, not the attachment bucket. Without an endpoint it is AWS. The prefix is a folder in the bucket. |
| (secret) S3 access key id and secret access key | `DESKDB_BACKUP_S3_ACCESS_KEY_ID`, `DESKDB_BACKUP_S3_SECRET_ACCESS_KEY` | | Stored sealed with `DESKDB_SECRET_KEY` (`deskdb.backup_secrets`), never shown again. Both empty uses the AWS default credential chain of the server. |
| `backup.keep_last`, `keep_daily`, `keep_weekly`, `keep_monthly` | `DESKDB_BACKUP_KEEP_LAST`, `_DAILY`, `_WEEKLY`, `_MONTHLY` | 7, 7, 4, 0 | Retention, see below. |
| `backup.encryption` | `DESKDB_BACKUP_ENCRYPTION` | `recovery_key` | `recovery_key`, `passphrase`, `instance_key` or `none`. |
| (secret) passphrase | `DESKDB_BACKUP_PASSPHRASE` | | For `passphrase`. Stored sealed like the S3 credentials. |

Storing a secret needs a secret key on the server (`DESKDB_SECRET_KEY`); without one only the plain settings can be saved and the environment variables are the way to give credentials. Audit events: `admin.setting_update` for settings, `admin.backup_secret_update` for secrets (never the value), `admin.backup_run` and `admin.backup_download` ([AUDIT.md](AUDIT.md)).

### Defaults

Nobody has to switch backups on (M5-S4):

- **Schedule.** While `backup.schedule` was never saved and `DESKDB_BACKUP_SCHEDULE` is not set, the schedule is *daily at a quiet local-night hour*: 03:`mm` in the server's time zone (`TZ`, else the system's; UTC in a container without one), written as the cron expression in UTC that matches today's offset (daylight saving time moves the UTC hour, the local time stays). `mm` is a random minute chosen once per instance (`deskdb.backup_defaults.minute_spread`, set by migration 0042), so a fleet of instances does not start in the same minute. The panel shows the default as the schedule; it is not stored, so saving the settings stores it. The tick, the panel and the scorecard all read it through `destinations.Store.EffectiveSchedule`.
- **Retention.** The newest 7, plus the newest of each of the last 7 days and 4 weeks. **Target** `local`, in `DESKDB_DATA_DIR/backups`.
- **Encryption.** `recovery_key`, see below.
- **Off is respected.** Saving an empty schedule (or `DESKDB_BACKUP_SCHEDULE=off`) is a decision: nothing runs, and the setup checklist row "Backups are scheduled and recent" fails. So does "Backups are encrypted" when the mode is `none`, and "Backups are not on the same disk as the data" warns while the local backup directory is on the same device as `DESKDB_DATA_DIR` (or the PostgreSQL data directory, where the role may read its path): the default directory is, so a default install keeps that warning until archives go to another disk or an [off-site target](#off-site-targets).

**What an upgraded M4 instance sees.** Migration 0042 adds the minute and remembers that the instance already had accounts. If no schedule was ever saved (no `backup.schedule` setting, no environment variable) the default is in force from the first start: the Backups section shows a notice with the time ("daily backups are now switched on"), the checklist row says "scheduled, none has run yet" until the first run, and from then on archives are encrypted with the recovery key (created at the first start, S3). An instance that had a schedule keeps it, and one that had it empty (the form saved with no schedule) stays off. An instance with `backup.encryption` saved as `none` (the M4 default of the panel's form) keeps `none` and fails the encryption row until an admin picks another mode; one that never saved the encryption setting now gets `recovery_key`. Retention that was saved stays as saved; unsaved retention is now 7 daily and 4 weekly archives besides the newest 7. The backup that `deskdb migrate` (or `DESKDB_AUTO_MIGRATE`) takes before the upgrade is encrypted too: the recovery key does not exist before migration 41, so that one archive uses the instance's secret key (`instance_key`; created in `DESKDB_DATA_DIR` if the instance had none), and restores with the same key. `--no-backup` skips it as before; with `DESKDB_BACKUP_ENCRYPTION=none` it is plain.

### A run

1. "Back up now" (or the one-minute tick `backups.tick`, which starts a run when the schedule is due, safely in any number of processes) records a run in `deskdb.backup_runs` and enqueues the job. One run at a time: a click while a run is active is refused with 409, and a scheduled slot that falls while one runs is skipped.
2. The job writes `deskdb-backup-<UTC time>-<run id>.tar.gz` (`.enc` added when encrypted) to the target: the engine's archive, optionally encrypted, counted and hashed on the way.
3. Verification before the run counts as done. Local: the file is read back and its size and SHA-256 compared with what was written, then renamed into place; a failed backup never leaves a plausible archive. S3: every part is sent with its SHA-256; after completing the upload the object is asked for its size and its composite SHA-256 checksum, both compared with what was sent, and a mismatch deletes the object. A storage service that returns no checksum is accepted on size alone and the run says so in its warning.
4. The run records start, end, size, SHA-256, target, location, encryption, attempts and the error. `RecordBackupSuccess` and `RecordBackupFailure` update the metrics of [OPERATIONS.md](OPERATIONS.md).
5. Before the run counts as done the archive is read back from every target that got a copy and checked, see [Verification and drills](#verification-and-drills).
6. Retention prunes.

A failed attempt is retried (3 attempts, 2 minutes doubling), the run showing "failed, will retry". Settings that cannot work (no bucket, a missing passphrase) fail at once without retries. When the last attempt fails, the run is `failed`, the failure metric counts it, and **instance admins are alerted** (the `backup.failed` alert: banner, e-mail and the optional channels of [`OPERATIONS.md`](OPERATIONS.md#alerts), at most once a day; the next successful backup clears it). The failed run, with its error, stays in the history. A run whose job was lost (a crash that used up the attempts) is closed as interrupted after a day.

**Deviation: no in-app notification.** The notification centre's inbox is per workspace (`notifications.workspace_id`, visibility by workspace role), and an instance-wide alert has no workspace to live in. The failure is e-mailed to admins (SMTP configured, see [JOBS.md](JOBS.md)), shown in the panel's history and counted by `deskdb_backup_failures_total`.

### Off-site targets

Status: M5-S07. Code: `internal/backup/targets` (`sftp.go`, `webdav.go`, `s3.go`, `local.go`, `kinds.go`, `probe.go`), `internal/backup/backupops/schedule_targets.go`, `internal/backup/destinations/targets.go`, migration 0045.

A backup on the disk it protects does not survive that disk. Besides the primary target (the settings above: this server's directory, or one S3 bucket), the Backups section keeps a **list of further targets**. Every run streams its archive to the primary target and to each enabled one of the list at once, so "this server plus one off-site copy" (3-2-1) needs no extra tooling. The primary target stays in the settings so that an install's existing local or S3 target keeps working, and `DESKDB_BACKUP_*` can still force it; the list is stored in `deskdb.backup_targets`.

| Kind | Fields | Notes |
|---|---|---|
| `s3` | bucket, endpoint, region, prefix, access key id and secret (secret) | As the primary S3 target. The Test and every copy record whether the bucket has **versioning** or **Object Lock** on (`GetBucketVersioning`, `GetObjectLockConfiguration`), when the credentials may ask. A bucket with neither is flagged: whoever holds the keys can delete the backups. |
| `sftp` | host, port (22), user, folder, **host key fingerprint**, password and/or private key (secret), key passphrase (secret) | `golang.org/x/crypto/ssh` and `github.com/pkg/sftp`. The connection is refused unless the server presents the pinned key (`SHA256:...`, as `ssh-keygen -lf` prints it). There is no trust on first use: Test with the fingerprint left empty connects, learns the key the server presents, sends **no credentials**, and shows it so that the admin compares it with the server and pins it. |
| `webdav` | folder URL, user, password (secret) | Own client on the standard library: `PUT` (chunked, to a temporary name), `GET`, `DELETE`, `PROPFIND`, `MKCOL`, `MOVE`. The URL must be `https://`, except for a loopback host or a host on a network of `DESKDB_OUTBOUND_ALLOWED_NETWORKS` (a Nextcloud on the LAN). The same rule applies to an S3 endpoint. Redirects are not followed. The server must accept chunked request bodies. |
| `local` | directory | Another directory or mounted disk on this server. Not counted as off-site. |

**Guarantees, the same for every kind** (the shared conformance tests in `internal/backup/targets/conformance_test.go` run against all of them, with in-process servers: `s3test`, `sftptest` on `pkg/sftp`'s server, and `webdavtest` on `golang.org/x/net/webdav`):

- An upload goes to a temporary name (`.deskdb-partial-*`, never listed) or a multipart upload. Before it gets the name of an archive its size and SHA-256 are compared with what was sent (read back from the temporary file for local, SFTP and WebDAV; the object's composite checksum for S3). An interrupted upload, a killed process or a failed check leaves nothing with the name of an archive.
- Retention deletes only names that DeskDB wrote and recorded (`deskdb-backup-*` that a run row names, in the folder the run recorded); anything else in a shared folder or bucket prefix is left alone.
- A name that exists is never overwritten.

**Test.** The wizard's "Test" (`POST /api/v1/admin/backups/targets/test`, nothing is saved) runs `targets.Probe`: it checks that the target is reachable and writable, writes a small object, reads it back, compares it, deletes it and checks it is gone. It stops at the first failure and shows the step (`settings`, `connect`, `write`, `read`, `delete`) and the exact error of the library or server. Test is audited as `admin.backup_target_test`.

**A run with several targets.** The primary copy decides whether the run succeeds: if it fails, the run fails and is retried as before. A failed copy to a further target does not fail the run (the archive is safe on the primary target); it is recorded in `deskdb.backup_run_targets`, shown on the run in the history, and raises the **`backup.offsite_failed`** alert (warning; banner, e-mail and the optional channels) until a later run copies to every enabled target again, or the failing target is removed or switched off. A slow further target slows the run, because the archive is written to all targets in step. Retention applies to each target on its own.

**Credentials** of a target are a JSON object sealed with the instance's secret key (`backup_targets.secrets`, listed in the secret-scan tests) and never returned: the list shows only which secret fields are set. A form that leaves a secret out keeps it; sending it empty removes it. Without a secret key on the server a target with a password cannot be saved. The servers a target connects to are chosen by an instance admin, so they do not go through the guarded outbound client that refuses private addresses (a backup server is often on the admin's own network).

**The scorecard** has a row **Off-site copy**: a warning until a run has copied to an off-site target (an S3 bucket, SFTP or WebDAV) and again while the latest run's off-site copy failed, with the bucket's versioning or Object Lock noted. A successful off-site copy also clears the warning of "Backups are not on the same disk as the data": the local copy is then a convenience.

**Restore from an off-site copy.** The history lists each copy with its target. Fetch the archive with the target's own tools (`sftp`, a WebDAV client, `aws s3 cp`) and run `deskdb restore` on the file; restore from a copy needs the same key material as from the primary (the recovery kit).

**What an upgraded M4 install sees.** Migration 0045 adds the empty list. Nothing changes until an admin adds a target: the primary target and its credentials are untouched, runs have no copies, and the scorecard row "Off-site copy" warns until one is added (and an S3 primary target counts as off-site already).

### Retention

After every successful run, archives that no rule keeps are deleted from the target. The newest `keep_last` are kept; plus the newest archive of each of the last `keep_daily` days, `keep_weekly` ISO weeks and `keep_monthly` months that have one (UTC). An archive that any rule keeps is kept, and the newest archive is always kept. All four zero keeps everything. Only archives recorded as runs are touched, and only those in the current directory or bucket, so other files are never deleted. Archives found missing from the target (compared with its listing) are marked missing and do not count as kept backups. A failure to prune does not fail the run; it is shown as the run's warning.

An archive whose read-back failed (see Verification) does not count toward these rules, and the newest archive that verified is never deleted: damaged archives cannot push out ones that restore. A damaged archive is kept until a newer archive of the same target has verified, then deleted. A run whose primary copy does not read back still shows as succeeded, but it leaves the "backup failed" alert as it is, does not ping the heartbeat URL of the alert channels and does not update the last-success metric; `backup.verify_failed` is raised.

### The admin panel

The Backups section shows the settings, "Back up now", the next scheduled run and the history. For a **local** archive "Download" asks the server for a signed link that is valid for two minutes, is bound to the admin who asked and works only with that admin's session (`POST /api/v1/admin/backups/runs/{id}/download-link`, then `GET .../download?expires=&signature=`, recorded as `admin.backup_download`). The signing key is per process, so a link is only good on the server that made it. Archives in S3 are not offered for download: fetch them with the storage provider's tools. "Restore command" shows the exact command for a chosen archive; restore itself stays a CLI step (the server must not run):

```
deskdb restore /data/backups/deskdb-backup-20261204T030000Z-01a24256.tar.gz
# encrypted with a passphrase:
deskdb restore --passphrase-file /path/to/passphrase.txt /data/backups/deskdb-backup-....tar.gz.enc
# in S3:
aws s3 cp --endpoint-url https://s3.example.org s3://bucket/prefix/deskdb-backup-....tar.gz ./deskdb-backup-....tar.gz
deskdb restore ./deskdb-backup-....tar.gz
```

### Encrypted archives

With `backup.encryption` set, the archive is encrypted as a stream before it leaves the server, so nothing readable reaches the target. The format is an XChaCha20-Poly1305 chunked stream (`internal/backup/crypt/encrypt.go`):

```
"DESKDBENC" 0x02        magic and format version (0x01 archives are still read)
uint16 (big endian)     length of the header
header                  JSON: mode, chunk size, nonce prefix and the key source
chunk*                  each: ciphertext of up to 64 KiB + 16 byte Poly1305 tag
```

Chunks are bound to the magic, so the version number cannot be changed after the fact. Archives of every mode written from M5 on start with `0x02`; the header version is 2 because of the `recovery_key` mode, whose header fields (`recovery_key_id`, `wrapped_key`) a version 1 reader would not understand. A `recovery_key` header under the `0x01` magic is refused.

Chunk `n` is sealed with the nonce `noncePrefix (16 bytes) || n (8 bytes)` and the additional data `SHA-256(magic, length, header) || final`. The last chunk carries `final = 1`. So a flipped bit, a stream cut short (even at a chunk boundary), swapped or dropped chunks and chunks of another archive all fail to decrypt. Memory use is one chunk.

The header records where the key comes from:

- `passphrase`: Argon2id (time 3, memory 64 MiB, 4 threads, 16 byte salt, all in the header; a reader refuses parameters beyond 16 passes, 1 GiB or 16 threads) derives the 256-bit key from the passphrase.
- `instance_key`: a random 256-bit key for this archive, sealed with the instance's secret key by `internal/secrets` (context `deskdb.backup_archive`) and kept in the header. Decrypting needs the `DESKDB_SECRET_KEY` (any version still in the keyring) of the instance that wrote it.

- `recovery_key` (the default): a random 256-bit key for this archive, wrapped by the instance's recovery key (`internal/recovery`, XChaCha20-Poly1305, context `deskdb.backup_archive`). The header holds `recovery_key_id` (16 hex characters, the id the kit shows) and `wrapped_key`. A reader picks the recovery key with that id from the keys it was given and refuses an archive none of them fits, naming the id. The id of the key is also in the run's history (`recoveryKeyId`).

**Lose the key or the passphrase and the archive is unreadable.** Keep a copy of the passphrase, and of `DESKDB_SECRET_KEY`, outside the server.

`deskdb restore` recognises an encrypted archive by its magic bytes. For a passphrase archive it reads the passphrase from `--passphrase-file` (a trailing newline is ignored), else `DESKDB_BACKUP_PASSPHRASE`, else asks (the input is hidden where `stty` exists; when stdin is not a terminal, use the file). For an instance-key archive it needs `DESKDB_SECRET_KEY` or `DESKDB_SECRET_KEY_FILE` in the environment. For a **recovery-key archive** it needs the recovery kit and nothing else: no secret key and no running instance (see below). Because restore reads the archive more than once, the decrypted archive goes to a temporary file under `DESKDB_DATA_DIR` that is removed afterwards: have as much free space as the plain archive. A wrong key, a damaged or an incomplete archive is refused before the database is touched.

### Signed archives

Status: M5-S15. Code: `internal/backup/crypt/signature.go`, `internal/backup/signature.go`, `internal/pqsign`.

Every archive of the whole instance carries a hybrid signature in its trailer: **Ed25519 and ML-DSA-65** (FIPS 204) over a hash of the trailer, which lists the SHA-256 of every other entry, the manifest included. Both must verify, so the signature holds while either algorithm does. It records a format version, the algorithm identifiers and the id of the signing key, and carries the public keys it was made with. The instance makes the key pair at its first start (migration 0052, `deskdb.signing_keys`): the private halves are sealed with the secret key, the public halves are printed in the recovery kit (`Signing key ID` and `Signing key`), and they travel in the dump, sealed, so a restore on a new machine signs with the same key once it has the secret key.

A signature that is present is always checked, by `deskdb restore`, by `deskdb backup verify` and by the check after every scheduled backup: an archive whose signature is damaged, has only one of the two algorithms, or does not match its content is refused. **Where it came from** is checked against the key you trust: the signing key in the kit given with `--kit`, else the keys of the database the command runs against. An archive signed by another key is refused; with nothing to compare, the signature is only checked for integrity and `restore` prints a warning with the key id. **An archive from before this change is unsigned**: it restores, with a warning, because there is no compatibility break to be made; `--require-signature` refuses it. A signature that was removed from an archive looks the same as one that never existed, so the warning is all `restore` can say; the recovery kit and your own copies of the anchors (see [AUDIT.md](AUDIT.md)) are what to check against. Base archives (snapshots) are not signed.

### Restoring with the recovery kit

The recovery kit (the file the admin panel's checklist offers, `deskdb kit show` prints it) holds the recovery key. On a new machine, with an empty PostgreSQL database and `DESKDB_OWNER_DATABASE_URL` set to the URL of the database owner role (`deskdb_owner`). Restoring creates schemas, which the server's role `deskdb_app` may not, so `restore` checks the connection first and stops, before it writes anything, with a message that names `DESKDB_OWNER_DATABASE_URL` when it cannot create them. In compose run the command in the `deskdb-maintain` service (`docker compose -f deploy/compose.yml run --rm deskdb-maintain restore --kit ...`, with the kit and archive mounted into the container). An install with one database role sets `DESKDB_DATABASE_URL` to it instead:

```
deskdb restore --kit /path/to/deskdb-recovery-kit.txt deskdb-backup-....tar.gz.enc
# or with only the key, from a file that holds the text "deskdb-rk1-...":
deskdb restore --recovery-key-file /path/to/recovery-key.txt deskdb-backup-....tar.gz.enc
```

Nothing else is needed to open the archive. Before it asks for confirmation `restore` checks the archive's signature against the signing key in the kit and prints `signing key matches the recovery kit` when they agree (a different key is refused; a kit without a signing key leaves the check to the key of the target database, or to your own comparison). `deskdb backup verify --kit` prints the same line. The restored database keeps its stored secrets (signing keys, recovery keys, two-factor secrets, target credentials) sealed with the kit's **secret key**, so the server must run with that key afterwards. When `--kit` is given for a whole-instance archive, `restore` compares the kit's `Secret key:` line with the key this server uses. **On a fresh install you set no key yourself**: the second case below writes it. Set it by hand only in the third case.


- the same key: nothing to do;
- the server uses the automatic key file (`secret.key` in `DESKDB_DATA_DIR`, as on a fresh compose or all-in-one install, where the first start made one) or has none, and the target database is empty or unused: `restore` writes the kit's key to `secret.key` after the restore (mode 0600) and keeps the old file as `secret.key.before-restore`. The plan names this before you confirm;
- the key comes from `DESKDB_SECRET_KEY` or a key file of your own, or the database holds data: `restore` stops before it changes anything and says what to set. Set the kit's key and run it again, or give the recovery key with `--recovery-key-file` to restore without touching the key.

`deskdb restore --to` (point-in-time recovery) does the same with the kit's key. If the server still meets another key at start, its error names the kit's `Secret key:` line as the fix. If neither option is given, `restore` tries the recovery keys of the instance it runs against (current and retired ones), so restoring on the instance that wrote the archive just works. After a **rotation** of the recovery key, archives made before it need the kit that was current then, or the instance that still holds the retired key; the error names the id of the key an archive wants. Restoring needs the pre-restore state of the target as usual (empty, or `--force-replace`).

## Verification and drills

Status: M5-S06. Code: `internal/backup/verify*.go`, `internal/scrub`, `cmd/deskdb/backup_verify.go`, migration 0044.

A checksum proves an archive was written intact, not that it restores. DeskDB checks both, and checks the attachment files that stay outside the archive.

### After every backup

Before a run counts as done, the archive is **read back from each target that got a copy** (the primary target and every further one) and checked in one pass:

- every entry against the SHA-256 and size in the trailer, and the trailer's completeness (as `restore` checks);
- for an encrypted archive, every chunk is decrypted, so every chunk's authentication tag is checked, and the stream's end is checked too (a cut at a chunk boundary is found);
- the dump goes through `pg_restore --list`, which parses its table of contents.

The outcome is recorded on the run (`verify`: `ok` or `failed`, the time, the error, the number of entries of the dump's table of contents) and on each further copy (`copies[].verify`; migration 0044, `backup_runs.verify_*` and `backup_copy_verifications`). A copy that does not verify does not fail the run (the archive is written and may be the only one), but it raises the critical alert **`backup.verify_failed`**, until the next backup verifies everywhere. Reading back an S3, SFTP or WebDAV copy downloads the archive once more.

### The weekly restore drill

Every Sunday at 04:30 UTC (job `backups.verify_restore`, priority below everything else, one at a time) the newest archive that a target still holds is restored into a **scratch database** on the same server and checked:

1. a database `deskdb_verify_<name of this database>_<8 hex digits>` is created from `template0` with the encoding and locale of the live one, by the owner connection (below);
2. the archive is streamed from its target into `pg_restore --single-transaction --exit-on-error --no-owner --no-privileges` while the same pass checks its checksums (so the drill does not need space for a copy of the archive);
3. the row count of every table is compared with the trailer's (counted in the backup's snapshot); any difference fails the drill;
4. `pg_amcheck --heapallindexed` checks every heap and B-tree index of the copy (the `amcheck` extension is installed in the scratch database only). `pg_amcheck` is found like `pg_dump`: beside the program `DESKDB_PG_DUMP` names, else in `PATH`. When it is missing, or the role may not install the extension, this step is skipped (it is, in the shipped compose and all-in-one setups: the app image has no `pg_amcheck`, and `deskdb_owner` is not a superuser, so it cannot create `amcheck`) and the drill says why (`amcheck_status = skipped`); corruption fails the drill;
5. the largest [app database](#app-databases) under 1 GB is restored into a scratch database of its own, `deskdb_appdrill_…`, by a login with no other rights, and opened. When none can be restored, the drill says why; when its dump does not restore, the drill fails and names it;
6. the scratch databases are dropped, also when the drill failed or was canceled.

The drill is **skipped, with a visible reason**, when the role may not create databases (`CREATEDB` or superuser), when less than **2.5 times the database's size** is free on the PostgreSQL server's disk (measured where this process can see the data directory; with PostgreSQL in another container it cannot, and the drill runs), when another drill holds the lock (one at a time across processes), or when no backup exists yet. A skipped drill is recorded in `deskdb.restore_drills` and shown in the scorecard row; it is not an alarm. A failed drill raises the critical alert **`backup.restore_drill_failed`** until a drill succeeds. The setting `verify.restore_drill` (default on) switches the weekly drill off.

**The scratch database never survives.** The drill drops it in all ways it can end, and the process that runs drills drops leftovers at its start (a crash, a kill) and at the start of every drill: databases named `deskdb_verify_<this database's name>_<8 hex digits>` that no running drill holds the advisory lock for. Scratch databases of other databases on the same server (another DeskDB instance, another test) are never touched.

**Which connection.** Creating a database needs a role with `CREATEDB`. With the role split (M5-S09) the drill, and the removal of leftovers at start, run in `deskdb maintain`, which connects as the owner (`DESKDB_OWNER_DATABASE_URL`); the server only queues the drill ([OPERATIONS.md](OPERATIONS.md#the-maintenance-process)). The owner only creates the scratch database, lets the runtime role (`DESKDB_DATABASE_URL`, `deskdb_app`) connect to it and create objects in its schema `public` while it is still empty, installs `amcheck` there where it may, and drops it afterwards. `pg_restore` (with `--no-owner --no-privileges --no-publications --no-subscriptions --no-security-labels`), the row counts and `pg_amcheck` run as the runtime role: SQL in an archive, which a server could have written, gets no more rights than the server has, and the owner never connects to the copy once the archive is in it (M5 review S1). `deskdb backup verify --restore` does the same with the two URLs of its environment. In a single-role setup the server runs the drill on `DESKDB_DATABASE_URL`, and that role restores. The setup scorecard's row **Last verified restore** says when a drill last succeeded: warning after 14 days, failing after 30 (counted from the first backup while none has been verified). The metric `deskdb_backup_last_verified_timestamp_seconds` of the server carries the same time; with the split it is read at the server's start, so it lags a drill that `deskdb maintain` ran until the next restart (the scorecard row does not).

### By hand

```
deskdb backup verify [--passphrase-file <f> | --kit <f> | --recovery-key-file <f>] <archive>
deskdb backup verify --restore <archive>
```

The first does what runs after every backup, on any archive file, encrypted or not, without a database or a temporary copy (the archive is decrypted as a stream). With `--restore` it runs the drill on that archive: scratch database, row counts, `pg_amcheck`, drop. Exit status is not zero when anything is wrong, or when the drill cannot run (the reason is printed).

### Attachment scrub

Attachment files stay outside the archive when they live in S3, and a local disk can lose or change a file without anybody opening it. Every upload now records the file's SHA-256 with its metadata (`attachment.sha256`). The scrub (`internal/scrub`) re-reads the files, local and S3 alike, and compares them with the recorded checksum and size:

- **nightly** (02:20 UTC) a rolling sample: the next files in storage-key order after a cursor (`deskdb.attachment_scrub_state`), within 5000 files, 4 GiB and 90 minutes, then the cursor goes on; at the last key it starts over. The files already known to be bad are looked at again first;
- **monthly** (the first, 03:40 UTC) every file.

Files stored before checksums were recorded have none and are checked for presence and size. A thumbnail is checked for presence. A missing or changed file raises the critical alert **`attachments.scrub_failed`** (listing the first files) and counts in `deskdb_attachment_scrub_failures_total` (once when a file starts to fail). A sample clears the alert when the files check out again, for example restored from a backup; a full pass rebuilds the list (a file that is no longer referenced drops out then). If the storage cannot be read ten times in a row, the run stops with an error and reports no file: the storage is down, not the files.

## Point-in-time recovery

With the shipped compose file and the all-in-one image, PostgreSQL also archives its write-ahead log, and the app ships it, with a weekly physical base backup, to the same targets as the dumps, encrypted with the recovery key. `deskdb restore --to '<time>'` then restores the whole cluster to any moment covered by the archive, usually to within a minute. `deskdb restore --list-points` shows the reachable ranges. The dumps stay: they are portable across PostgreSQL versions and restore single bases. [PITR.md](PITR.md) describes setup, restore and monitoring.

## Go API

```go
e := &backup.Engine{Pool: pool, DataDir: dir, Backend: "local", Version: version,
	Tools: &pgtools.Tools{DatabaseURL: url}} // pg_dump and pg_restore, see INSTALL.md
res, err := e.Backup(ctx, w, backup.Instance())      // or backup.OneBase(baseID)
plan, err := e.Preflight(ctx, archiveFile, opts)      // checks only
out, err := e.Restore(ctx, archiveFile, opts)         // opts.Plan skips the second check
```

A base-scoped archive (`backup.OneBase`) holds `pg_dump --schema=<the base's schema>`, its attachment files, and the rows of the `deskdb` tables that belong to the base (`bases`, `tables`, `fields`, `views`, `links`, `record_history`, `record_comments`, grants, automations and their runs, webhooks, and the base's running field conversions), which pg_dump cannot filter by base, so the engine copies them itself with the filters of `internal/backup/scope.go`. Accounts, sessions, queues and logs are left out. Every `deskdb` table must be classified in `scope.go` (`baseFilters` or `instanceOnly`); a base backup fails on an unclassified table, so a new migration cannot add base data that snapshots would drop.

Restoring a base archive works on a running instance, in **one transaction** of the engine's own. pg_restore does not connect to the database: it prints the SQL of each section of the dump (`pg_restore -f - --section=pre-data|data|post-data --no-owner --no-privileges`), and the engine runs it in that transaction. The tables (pre-data) come first, then their rows (each `COPY ... FROM stdin` block of the data section is streamed with `COPY` and its row count checked against the trailer), then the base's `deskdb` rows and files, then constraints, indexes and triggers (post-data), then the steps below. The script's session settings become transaction-local (`SET LOCAL`), its timeouts are left out, and the `\restrict` lines are skipped.

- `RestoreOptions{TargetSchema: "b_copy"}` creates the schema under a new name with its data, constraints, indexes, triggers and sequences, and touches nothing else. Snapshots build on this.
- With `Metadata: true` the base's `deskdb` rows are inserted as well, with the original ids. They must not exist yet and the workspace and users they refer to must. This restores a deleted base, or a base after its schema was lost. When `TargetSchema` differs, `bases.schema_name` is updated.
- The target schema must not exist. The schema's name is replaced in the SQL of the dump wherever it stands as a whole name, bare or quoted (a base schema's name is a random token, so it does not occur otherwise); the rows are never rewritten for it, so a cell that holds the name keeps it.
- A field conversion that ran when the archive was written does not come back: its trigger and half-filled column, which the dump holds, are dropped in the transaction, and the field keeps its old type.

- `RestoreOptions{Replace: true}` restores a base over itself in one transaction, keeping ids, members, share links and history; `RestoreOptions{Fork: &ForkOptions{Workspace: ...}, TargetSchema: ...}` restores it as a new base with new ids. `PostLoad` runs inside the transaction and `Progress` reports rows. [SNAPSHOTS.md](SNAPSHOTS.md) describes both.

## Limits

- A dump restores to the moment of an archive. To reach a moment in between, use [point-in-time recovery](#point-in-time-recovery) (compose and all-in-one out of the box; a self-managed external PostgreSQL with `DESKDB_PITR_SPOOL` too, see [PITR.md](PITR.md#external-postgresql); not a managed database service).
- Archives are signed (hybrid Ed25519 and ML-DSA-65, see [Signed archives](#signed-archives)) when the instance has a signing key; one written before signing existed, or before `deskdb maintain` made the key, is not, and `restore` warns about it. Checksums alone find damage, not tampering. Whether an archive came from your instance is proved only by comparing its signing key with the kit, which `restore --kit` and `backup verify --kit` do.
- Attachment objects in S3 are not in the archive.
- [App databases](#app-databases) have limits of their own.
- Restore needs the archive as a seekable file. A base restore reads it once per section of the dump.
- Backup, restore and snapshots need `pg_dump` and `pg_restore` of the server's major version or newer ([INSTALL.md](INSTALL.md)). An archive written by a newer pg_dump may need an equally new pg_restore.
- The restore target is an empty database; merging into a live instance exists only for base archives.
- For a base archive, `deskdb` tables whose foreign keys form a cycle between two tables cannot be ordered; the backup fails with a message. (Self-references are fine.)
- Roles, tablespaces and settings of the database itself (`ALTER DATABASE ... SET`) are not covered: pg_dump of one database does not dump them.
- A restore drill needs a server with room for a second copy of the database and a role that may create databases; where either is missing it is skipped and says so. It proves that the newest archive restores on this server's PostgreSQL, not that every older one does.
- The tests restore into databases named after the test database with a suffix (`_r1` ...). They create them when the role may; otherwise create them by hand.
