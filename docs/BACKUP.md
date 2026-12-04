# Backup and restore

`deskdb backup` writes one archive of a whole installation. `deskdb restore` loads it into an empty database. The engine is the package `internal/backup`; scheduled backups, S3 targets, the admin view, snapshots and safe upgrades build on it.

The archive is written by the DeskDB binary itself. It does not call `pg_dump`, because the container image has no other binaries.

## Commands

```
deskdb backup [--output <file>|-] [--base <base id>]
deskdb restore [--yes] [--force-replace] [--skip-attachments]
               [--target-schema <name>] [--with-metadata]
               [--passphrase-file <file>] <archive>
```

Both read the usual `DESKDB_*` configuration (`DESKDB_DATABASE_URL`, `DESKDB_DATA_DIR`, the attachment settings).

`backup` writes `deskdb-backup-<UTC time>.tar.gz` in the current directory by default. `--output -` streams the archive to standard output. A file is written under a temporary name and renamed when the backup is complete, so a failed backup never leaves a plausible archive behind. It runs beside a live server. A summary goes to standard error.

`restore` needs a file, not standard input, because it reads the archive twice: once to check it, once to load it.

## What the archive holds

| Part | How |
| --- | --- |
| `deskdb` schema | Row data only, one `COPY ... TO STDOUT` per table, in an order that respects foreign keys. The DDL is not dumped: migrations define it. `schema_migrations` is not dumped either. |
| Base schemas (`b_*`) | DDL read from the catalog, then row data. |
| Attachments, local backend | Every file under `DESKDB_DATA_DIR/attachments`, including files only the trash still refers to. |
| Attachments, S3 backend | `attachments-s3.json`: bucket, endpoint, region and the object keys that rows refer to. **The objects are not in the archive.** Back the bucket up with the means of the storage provider (versioning, replication). |

The `deskdb` schema includes sessions, secret key check values, password hashes and API token hashes. Treat an archive like the database itself: it is not encrypted unless scheduled backups encrypt it (see [Encrypted archives](#encrypted-archives)). `DESKDB_SECRET_KEY` is not in the archive, and the restored instance cannot read sealed secrets (webhook secrets, TOTP secrets) without the same key.

### Format (version 1)

A gzip-compressed tar stream. Entries, in order:

1. `manifest.json`: `kind`, `format` (1), `deskdbVersion`, `migrationVersion` and the applied `migrations` with their checksums, the data `layoutVersion` ([UPGRADING.md](UPGRADING.md#data-layout-version)), `serverVersionNum`, `createdAt`, `scope`, the exported `snapshot` id, the `tables` of the `deskdb` schema in load order with their columns, the base `schemas`, the `attachmentBackend` and `notes`.
2. `schema/<schema>.json`, one per base schema: tables with columns (type from `format_type`, default, identity, generated expression, collation, `NOT NULL`), constraints (`pg_get_constraintdef`), indexes (`pg_get_indexdef`) and triggers (`pg_get_triggerdef`).
3. `data/<schema>/<table>/<NNNNNN>.copy`: the `COPY` text-format stream of a table, cut into chunks of about 4 MiB. Concatenating a table's chunks gives the whole stream.
4. `attachments/<workspace id>/<file id>[.png]` (local backend), or `attachments-s3.json`.
5. `trailer.json`: for each entry above its size, SHA-256 and, for data chunks, row count; the row count of each table; the value of every sequence owned by a column; attachment keys that rows referenced but storage did not have.

Checksums cannot be known before an entry is streamed, so the manifest cannot carry them. The trailer does, and a reader verifies every entry against it. An archive without a trailer is incomplete and is refused.

## Consistency and memory

The backup opens one connection and one `REPEATABLE READ`, read-only transaction. Everything in the database part is read in it, so writes during the backup never produce a torn archive: every table is seen as of the same instant. The snapshot is exported with `pg_export_snapshot()` and its id is recorded in the manifest; one connection is enough today, the export is what a parallel dump would use. Sequences are not versioned; they are read at the end and are never behind the rows.

Rewriting a table (`ALTER COLUMN ... TYPE`, which DeskDB does for some field changes, or `TRUNCATE`) is not MVCC-safe: a snapshot older than the rewrite sees the table empty. So, like `pg_dump`, the backup takes `ACCESS SHARE` locks on every table it dumps right after the snapshot (for a base archive only that base's tables and the `deskdb` tables in scope), waiting at most 30 seconds (`Engine.LockTimeout`) so that it fails rather than queueing behind a schema change. It then compares each table's storage file (`pg_class.relfilenode` in the snapshot against `pg_relation_filenode`) and again after each table's `COPY`; a table that was rewritten or dropped between the snapshot and the lock stops the backup with an error, and the next attempt succeeds. While a backup runs, a schema change that rewrites a table it holds waits for the backup to finish.

A table is streamed from `COPY`, cut into chunks and written out. Memory use is about one chunk, whatever the size of the table. Attachment files are streamed from disk. Nothing is spooled to a temporary file, except that `--output <file>` writes beside its target.

The transaction stays open while the database part is written, so a slow output delays vacuum of dead rows for that time. Attachment files are copied after the transaction ends.

Because the files are read after the snapshot ends, a file can be gone by then (a trash purge deleted it meanwhile). The backup lists, in the snapshot, every file that rows refer to (attachment cells and comment attachments) and records each one it did not find in the trailer's `missingFiles`, for the whole instance as for one base. A run with missing files still succeeds; a scheduled run shows them in its warning, `deskdb backup` prints them, and a restore's plan warns about them. Local uploads are written under a temporary name (`.upload-…`) and renamed into place when complete; the backup skips those names, so it never archives half a file.

## Base schemas: what is supported

Backup describes each base schema from the catalog and **fails instead of leaving something out**. Supported are exactly the objects DeskDB creates: ordinary tables with columns (defaults, identity, generated columns, collations); primary key, unique, check, foreign key and exclusion constraints; indexes; enabled triggers; the sequences of identity columns. The backup stops with an `unsupported object` error for anything else in a base schema: views, materialized views, functions, user-defined types, rules, policies and row-level security, extended statistics, comments, privileges, unlogged or partitioned or inherited tables, storage parameters, custom tablespaces, standalone sequences, disabled triggers, identity sequences with non-default options. A database with a schema DeskDB did not create, or with tables in `public`, is refused for a whole-instance backup.

Outside DeskDB's own schemas, DeskDB creates nothing: no roles, no extensions, no event triggers. The manifest lists extensions and event triggers of the source in `notes` and a restore prints them as warnings; they are not restored. Table ownership and grants are not part of the archive: restored objects belong to the restoring role.

## Restore

`restore` checks everything before it touches the database:

- the whole archive is read and every checksum verified, and the trailer must be complete;
- the format version is known (1);
- the archive's migration version is not newer than this binary, and its migrations have the same checksums as the binary's;
- the target PostgreSQL is supported (`MinServerVersionNum`) and its major version is not older than the source's;
- the target database is empty. A database that is migrated but holds no user, workspace or base counts as empty. Otherwise `--force-replace` is required, and it drops the `deskdb` schema and all `b_*` schemas. A database with schemas DeskDB did not create is never restored into;
- no server is running against the target (see below);
- the attachment directory has enough free space for the files.

It then prints what it will do and asks for `yes`, unless `--yes` is given.

The database part is **one transaction**: drop (with `--force-replace`), run the migrations up to the archive's version, load the `deskdb` data, create the base schemas and tables, load their data, then create constraints, indexes and triggers (after the data, which is faster), reset sequences, commit. If anything fails nothing is changed. Newer migrations of the binary run after the commit, each in its own transaction as `deskdb migrate` does; if one fails the data is restored and `deskdb migrate` can be run again. Triggers of `deskdb` tables (queue notification, link rules, history cleanup) are disabled while archive rows load, so restored rows are inserted as they were. Attachment files are written during the transaction; a failed restore can leave unreferenced files behind, never missing ones.

`--skip-attachments` restores the database only. A restore of files into an S3-backed instance is not supported; use `--skip-attachments` and upload the files of `attachments/` yourself.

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

## Scheduled backups

Status: M4, issue #83. Code: `internal/backup/schedule*.go`, `internal/backup/targets`, the admin API in `internal/admin/ops_backups.go` and the **Backups** section of the admin panel.

An instance admin sets up scheduled backups in the admin panel (Backups) or with environment variables. A run is a job (`backups.run`) that streams a whole-instance archive to the target, verifies it, records it and prunes by retention. Nothing is written to a local temporary file for an S3 target: the archive is cut into multipart parts of 16 MiB that are uploaded as they are produced, so memory use is one part. (The part size doubles every 2000 parts, so an archive can grow to about a terabyte within S3's 10000-part limit.)

### Settings

Every setting is an instance setting (changes are audited as `admin.setting_update`) and can be forced by an environment variable, which then shows as locked in the panel and cannot be changed there. A value that does not fit stops the server at start.

| Setting | Variable | Default | |
|---|---|---|---|
| `backup.schedule` | `DESKDB_BACKUP_SCHEDULE` | empty (off) | Five-field cron in UTC, `@daily`, `@weekly`, `@every 6h`. Changing it counts from now: it never runs at once and never makes up the past. |
| `backup.target` | `DESKDB_BACKUP_TARGET` | `local` | `local` or `s3`. |
| `backup.local_dir` | `DESKDB_BACKUP_DIR` | `DESKDB_DATA_DIR/backups` | Absolute path. Created with mode 0700; archives are 0600. |
| `backup.s3_bucket`, `_endpoint`, `_region`, `_prefix` | `DESKDB_BACKUP_S3_BUCKET`, `_ENDPOINT`, `_REGION`, `_PREFIX` | | An S3-compatible bucket of its own, not the attachment bucket. Without an endpoint it is AWS. The prefix is a folder in the bucket. |
| (secret) S3 access key id and secret access key | `DESKDB_BACKUP_S3_ACCESS_KEY_ID`, `DESKDB_BACKUP_S3_SECRET_ACCESS_KEY` | | Stored sealed with `DESKDB_SECRET_KEY` (`deskdb.backup_secrets`), never shown again. Both empty uses the AWS default credential chain of the server. |
| `backup.keep_last`, `keep_daily`, `keep_weekly`, `keep_monthly` | `DESKDB_BACKUP_KEEP_LAST`, `_DAILY`, `_WEEKLY`, `_MONTHLY` | 7, 0, 0, 0 | Retention, see below. |
| `backup.encryption` | `DESKDB_BACKUP_ENCRYPTION` | `none` | `none`, `passphrase` or `instance_key`. |
| (secret) passphrase | `DESKDB_BACKUP_PASSPHRASE` | | For `passphrase`. Stored sealed like the S3 credentials. |

Storing a secret needs a secret key on the server (`DESKDB_SECRET_KEY`); without one only the plain settings can be saved and the environment variables are the way to give credentials. Audit events: `admin.setting_update` for settings, `admin.backup_secret_update` for secrets (never the value), `admin.backup_run` and `admin.backup_download` ([AUDIT.md](AUDIT.md)).

### A run

1. "Back up now" (or the one-minute tick `backups.tick`, which starts a run when the schedule is due, safely in any number of processes) records a run in `deskdb.backup_runs` and enqueues the job. One run at a time: a click while a run is active is refused with 409, and a scheduled slot that falls while one runs is skipped.
2. The job writes `deskdb-backup-<UTC time>-<run id>.tar.gz` (`.enc` added when encrypted) to the target: the engine's archive, optionally encrypted, counted and hashed on the way.
3. Verification before the run counts as done. Local: the file is read back and its size and SHA-256 compared with what was written, then renamed into place; a failed backup never leaves a plausible archive. S3: every part is sent with its SHA-256; after completing the upload the object is asked for its size and its composite SHA-256 checksum, both compared with what was sent, and a mismatch deletes the object. A storage service that returns no checksum is accepted on size alone and the run says so in its warning.
4. The run records start, end, size, SHA-256, target, location, encryption, attempts and the error. `RecordBackupSuccess` and `RecordBackupFailure` update the metrics of [OPERATIONS.md](OPERATIONS.md).
5. Retention prunes.

A failed attempt is retried (3 attempts, 2 minutes doubling), the run showing "failed, will retry". Settings that cannot work (no bucket, a missing passphrase) fail at once without retries. When the last attempt fails, the run is `failed`, the failure metric counts it, and **every enabled instance admin gets an e-mail** (template `backup_failed`). The failed run, with its error, stays in the history. A run whose job was lost (a crash that used up the attempts) is closed as interrupted after a day.

**Deviation: no in-app notification.** The notification centre's inbox is per workspace (`notifications.workspace_id`, visibility by workspace role), and an instance-wide alert has no workspace to live in. The failure is e-mailed to admins (SMTP configured, see [JOBS.md](JOBS.md)), shown in the panel's history and counted by `deskdb_backup_failures_total`.

### Retention

After every successful run, archives that no rule keeps are deleted from the target. The newest `keep_last` are kept; plus the newest archive of each of the last `keep_daily` days, `keep_weekly` ISO weeks and `keep_monthly` months that have one (UTC). An archive that any rule keeps is kept, and the newest archive is always kept. All four zero keeps everything. Only archives recorded as runs are touched, and only those in the current directory or bucket, so other files are never deleted. Archives found missing from the target (compared with its listing) are marked missing and do not count as kept backups. A failure to prune does not fail the run; it is shown as the run's warning.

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

With `backup.encryption` set, the archive is encrypted as a stream before it leaves the server, so nothing readable reaches the target. The format is an XChaCha20-Poly1305 chunked stream (`internal/backup/encrypt.go`):

```
"DESKDBENC" 0x01        magic and format version
uint16 (big endian)     length of the header
header                  JSON: mode, chunk size, nonce prefix and the key source
chunk*                  each: ciphertext of up to 64 KiB + 16 byte Poly1305 tag
```

Chunk `n` is sealed with the nonce `noncePrefix (16 bytes) || n (8 bytes)` and the additional data `SHA-256(magic, length, header) || final`. The last chunk carries `final = 1`. So a flipped bit, a stream cut short (even at a chunk boundary), swapped or dropped chunks and chunks of another archive all fail to decrypt. Memory use is one chunk.

The header records where the key comes from:

- `passphrase`: Argon2id (time 3, memory 64 MiB, 4 threads, 16 byte salt, all in the header; a reader refuses parameters beyond 16 passes, 1 GiB or 16 threads) derives the 256-bit key from the passphrase.
- `instance_key`: a random 256-bit key for this archive, sealed with the instance's secret key by `internal/secrets` (context `deskdb.backup_archive`) and kept in the header. Decrypting needs the `DESKDB_SECRET_KEY` (any version still in the keyring) of the instance that wrote it.

**Lose the key or the passphrase and the archive is unreadable.** Keep a copy of the passphrase, and of `DESKDB_SECRET_KEY`, outside the server.

`deskdb restore` recognises an encrypted archive by its magic bytes. For a passphrase archive it reads the passphrase from `--passphrase-file` (a trailing newline is ignored), else `DESKDB_BACKUP_PASSPHRASE`, else asks (the input is hidden where `stty` exists; when stdin is not a terminal, use the file). For an instance-key archive it needs `DESKDB_SECRET_KEY` or `DESKDB_SECRET_KEY_FILE` in the environment. Because restore reads the archive twice, the decrypted archive goes to a temporary file under `DESKDB_DATA_DIR` that is removed afterwards: have as much free space as the plain archive. A wrong key, a damaged or an incomplete archive is refused before the database is touched.

## Go API

```go
e := &backup.Engine{Pool: pool, DataDir: dir, Backend: "local", Version: version}
res, err := e.Backup(ctx, w, backup.Instance())      // or backup.OneBase(baseID)
plan, err := e.Preflight(ctx, archiveFile, opts)      // checks only
out, err := e.Restore(ctx, archiveFile, opts)         // opts.Plan skips the second check
```

A base-scoped archive (`backup.OneBase`) holds the base's schema, its attachment files, and the rows of the `deskdb` tables that belong to the base (`bases`, `tables`, `fields`, `views`, `links`, `record_history`, `record_comments`, grants, automations and their runs, webhooks). Accounts, sessions, queues and logs are left out. Every `deskdb` table must be classified in `internal/backup/scope.go` (`baseFilters` or `instanceOnly`); a base backup fails on an unclassified table, so a new migration cannot add base data that snapshots would drop.

Restoring a base archive works on a running instance:

- `RestoreOptions{TargetSchema: "b_copy"}` creates the schema under a new name with its data, constraints, indexes, triggers and sequences, and touches nothing else. Snapshots build on this.
- With `Metadata: true` the base's `deskdb` rows are inserted as well, with the original ids. They must not exist yet and the workspace and users they refer to must. This restores a deleted base, or a base after its schema was lost. When `TargetSchema` differs, `bases.schema_name` is updated.
- The target schema must not exist. Index, trigger and foreign key definitions are rewritten to the new schema name; a definition that mentions another schema by name is not rewritten.

- `RestoreOptions{Replace: true}` restores a base over itself in one transaction, keeping ids, members, share links and history; `RestoreOptions{Fork: &ForkOptions{Workspace: ...}, TargetSchema: ...}` restores it as a new base with new ids. `PostLoad` runs inside the transaction and `Progress` reports rows. [SNAPSHOTS.md](SNAPSHOTS.md) describes both.

## Limits

- `deskdb backup` writes plain archives; only scheduled backups can encrypt. Not signed. Checksums find damage, not tampering (an encrypted archive does detect it).
- Attachment objects in S3 are not in the archive.
- Restore needs the archive as a seekable file.
- The restore target is an empty database; merging into a live instance exists only for base archives.
- `deskdb` tables whose foreign keys form a cycle between two tables cannot be ordered; backup fails with a message. (Self-references are fine.)
- Large objects, publications, subscriptions and anything else outside the `deskdb` and base schemas are not covered.
- The tests restore into databases named after the test database with a suffix (`_r1` ...). They create them when the role may; otherwise create them by hand.
