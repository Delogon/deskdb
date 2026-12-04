# Backup and restore

`deskdb backup` writes one archive of a whole installation. `deskdb restore` loads it into an empty database. The engine is the package `internal/backup`; scheduled backups, S3 targets, the admin view, snapshots and safe upgrades build on it.

The archive is written by the DeskDB binary itself. It does not call `pg_dump`, because the container image has no other binaries.

## Commands

```
deskdb backup [--output <file>|-] [--base <base id>]
deskdb restore [--yes] [--force-replace] [--skip-attachments]
               [--target-schema <name>] [--with-metadata] <archive>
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

The `deskdb` schema includes sessions, secret key check values, password hashes and API token hashes. Treat an archive like the database itself: it is not encrypted. `DESKDB_SECRET_KEY` is not in the archive, and the restored instance cannot read sealed secrets (webhook secrets, TOTP secrets) without the same key.

### Format (version 1)

A gzip-compressed tar stream. Entries, in order:

1. `manifest.json`: `kind`, `format` (1), `deskdbVersion`, `migrationVersion` and the applied `migrations` with their checksums, `serverVersionNum`, `createdAt`, `scope`, the exported `snapshot` id, the `tables` of the `deskdb` schema in load order with their columns, the base `schemas`, the `attachmentBackend` and `notes`.
2. `schema/<schema>.json`, one per base schema: tables with columns (type from `format_type`, default, identity, generated expression, collation, `NOT NULL`), constraints (`pg_get_constraintdef`), indexes (`pg_get_indexdef`) and triggers (`pg_get_triggerdef`).
3. `data/<schema>/<table>/<NNNNNN>.copy`: the `COPY` text-format stream of a table, cut into chunks of about 4 MiB. Concatenating a table's chunks gives the whole stream.
4. `attachments/<workspace id>/<file id>[.png]` (local backend), or `attachments-s3.json`.
5. `trailer.json`: for each entry above its size, SHA-256 and, for data chunks, row count; the row count of each table; the value of every sequence owned by a column; attachment keys that rows referenced but storage did not have.

Checksums cannot be known before an entry is streamed, so the manifest cannot carry them. The trailer does, and a reader verifies every entry against it. An archive without a trailer is incomplete and is refused.

## Consistency and memory

The backup opens one connection and one `REPEATABLE READ`, read-only transaction. Everything in the database part is read in it, so writes during the backup never produce a torn archive: every table is seen as of the same instant. The snapshot is exported with `pg_export_snapshot()` and its id is recorded in the manifest; one connection is enough today, the export is what a parallel dump would use. Sequences are not versioned; they are read at the end and are never behind the rows.

A table is streamed from `COPY`, cut into chunks and written out. Memory use is about one chunk, whatever the size of the table. Attachment files are streamed from disk. Nothing is spooled to a temporary file, except that `--output <file>` writes beside its target.

The transaction stays open while the database part is written, so a slow output delays vacuum of dead rows for that time. Attachment files are copied after the transaction ends.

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

## Limits

- Not encrypted, not signed. Checksums find damage, not tampering.
- Attachment objects in S3 are not in the archive.
- Restore needs the archive as a seekable file.
- The restore target is an empty database; merging into a live instance exists only for base archives.
- `deskdb` tables whose foreign keys form a cycle between two tables cannot be ordered; backup fails with a message. (Self-references are fine.)
- Large objects, publications, subscriptions and anything else outside the `deskdb` and base schemas are not covered.
- The tests restore into databases named after the test database with a suffix (`_r1` ...). They create them when the role may; otherwise create them by hand.
