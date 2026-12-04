# Upgrading DeskDB

An upgrade is two separate steps: replace the binary or image, then migrate the database. `deskdb serve` never changes the schema on its own unless you ask it to (`DESKDB_AUTO_MIGRATE`).

## The short version

```sh
# 1. back up (migrate offers to do it for you) and read the release notes
# 2. replace the binary or pull the new image
deskdb migrate          # lists what will change, checks, offers a backup, applies
deskdb serve
```

## `deskdb migrate`

It does, in order:

1. **Lists the pending migrations.**
2. **Runs pre-flight checks** and stops, changing nothing, if one fails:
   - PostgreSQL is a supported version;
   - the database role may create and alter objects;
   - no other process holds the migration lock (another `migrate` or a starting server);
   - the database is not newer than this binary: a migration or a data layout this build does not know is refused with a message to upgrade DeskDB, never to downgrade the data;
   - there is free disk for the backup (about the size of the database) where the backup goes.
3. **Offers a backup first** (an existing database only; a new one has nothing to protect). The archive is the one of [`deskdb backup`](BACKUP.md).
4. Applies the migrations, each in its own transaction, then brings the data layout up to date.

| Flag | Effect |
| --- | --- |
| `--backup=PATH` | Write the pre-upgrade backup to `PATH`. Asks only whether to apply. |
| `--no-backup` | Do not take a backup. |
| `--yes` | Do not ask. Takes a backup to `$DESKDB_DATA_DIR/backups/deskdb-pre-upgrade-<time>.tar.gz` (the last five are kept) unless `--backup` or `--no-backup` is given. |
| `--dry-run` | Runs the pending migrations in one transaction and rolls it back. Checks run, no backup is written, nothing changes. |

Without `--yes` the command asks on standard input. With no terminal (a systemd unit, a CI job) it refuses and tells you to pass `--yes`. If the migration fails, the message names the backup to restore with `deskdb restore --force-replace`.

## `deskdb serve` and pending migrations

By default the server refuses to start while migrations are pending and prints the command to run. With `DESKDB_AUTO_MIGRATE=true` it migrates itself first, backing up an existing database exactly like `migrate --yes`. The default is `false`; the all-in-one image sets it to `true` (its entrypoint runs `deskdb migrate --yes` before starting the server). With a systemd unit the unit runs `migrate --yes` before each start.

A running server holds a lock that makes `deskdb restore` refuse (see [BACKUP.md](BACKUP.md)).

## Data layout version

The migration number says which schema the database has. The **data layout version** (`deskdb.instance_meta`, `layout_version`, currently 1) says how stored data is laid out where a SQL migration cannot convert it: a file layout, a serialised format. It is part of every backup and snapshot. `migrate` and `restore` bring an older layout up to the build's; a newer layout is refused. A release that needs a data conversion raises `db.LayoutVersion` and adds a step in `internal/db/layout.go`.

## Compatibility promises

- Within a major version, migrations only move forward; there is no downgrade. To go back, restore the pre-upgrade backup with the older binary.
- The HTTP API follows the policy in [API.md](API.md#versioning): `/api/v1` changes additively.

## How this is tested

`TestUpgradeFromM3Layout` (internal/integration) builds a database at the last release's layout (migrations up to 0027, with seed data), runs the upgrade (pre-flight, backup, migrations, layout), then starts the application on it and runs smoke checks: the old data is still there, and a base, a table and records can be created and read. CI runs it as its own step, and `scripts/check-openapi-compat.sh` guards the API. At each release, move the fixture's migration (`m3Migration` in `internal/integration/upgrade_test.go`) to the last migration of the previous release.
