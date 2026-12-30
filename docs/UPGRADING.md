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
   - there is free disk for the backup where the backup goes: the size of the database plus, with local attachment storage, the whole attachment directory (attachments and stored snapshots, which the backup copies as they are), plus a margin of a tenth (at least 64 MB).
3. **Asks whether to apply**, then **offers a backup**, which is taken before anything changes (an existing database only; a new one has nothing to protect). The archive is the one of [`deskdb backup`](BACKUP.md), encrypted the same way (`.enc`): with the recovery key, or with the instance's secret key when the database is older than the recovery key (the upgrade from M4). `--backup=PATH` writes to exactly that name. Restore it with `deskdb restore`, with the same secret key or the recovery kit.
4. Applies the migrations, each in its own transaction, then brings the data layout up to date.

| Flag | Effect |
| --- | --- |
| `--backup=PATH` | Write the pre-upgrade backup to `PATH`. Asks only whether to apply. |
| `--no-backup` | Do not take a backup. |
| `--yes` | Do not ask. Takes a backup to `$DESKDB_DATA_DIR/backups/deskdb-pre-upgrade-<time>.tar.gz.enc` (the last five are kept) unless `--backup` or `--no-backup` is given. |
| `--dry-run` | Runs the pending migrations in one transaction and rolls it back. Checks run, no backup is written, nothing changes. |

Without `--yes` the command asks on standard input. With no terminal (a systemd unit, a CI job) it refuses and tells you to pass `--yes`. If the migration fails, the message names the backup to restore with `deskdb restore --force-replace`.

## `deskdb serve` and pending migrations

By default the server refuses to start while migrations are pending and prints the command to run. With `DESKDB_AUTO_MIGRATE=true` the database is migrated first, after a backup exactly like `migrate --yes`: by `deskdb maintain`, which connects as the owner, when the variable is in its environment; by the server itself only in a single-role setup, because `deskdb_app` may not change the schema (the server then says so and names the two ways). The default is `false`; the all-in-one image sets it to `true` (its entrypoint runs `deskdb migrate --yes` before starting the two processes). With systemd the maintenance unit runs `migrate --yes` before each start, and the server starts after it.

A running server, and a running `deskdb maintain`, hold a lock that makes `deskdb restore` refuse (see [BACKUP.md](BACKUP.md)).

**All-in-one image.** With `DESKDB_AUTO_MIGRATE=false` and pending migrations the server exits and the container restarts in a loop, with PostgreSQL stopped, so `docker exec` has nothing to talk to. Start the container with `AIO_MODE=maintenance` instead: it runs PostgreSQL only. Then `docker exec <container> deskdb migrate` works; afterwards remove `AIO_MODE` and recreate the container.

## Data layout version

The migration number says which schema the database has. The **data layout version** (`deskdb.instance_meta`, `layout_version`, currently 3) says how stored data is laid out where a SQL migration cannot convert it: a file layout, a serialised format. Every archive records it in its manifest (`layoutVersion`; archives written before it was recorded count as layout 1), whole-instance backups and base snapshots alike. An archive of a newer layout than the build's is refused before anything is restored.

- `migrate`, and `restore` of a whole-instance archive, bring the database up to the build's layout after the migrations.
- A snapshot restore or fork (and any other restore of a base archive) loads the base's rows into a database that is already at the build's schema and layout. The newer migrations do not run again for those rows; instead the layout steps from the archive's layout up to the build's run on that one base, inside the restore transaction.

Layout 2 stores base tables and columns under random ids (`t_<hex>`, `f_<hex>`) instead of names derived from labels, and renames the primary key index to match; the step is idempotent and also converts base archives and snapshots written at layout 1 as they are restored or forked.

Layout 3 renames what PostgreSQL named after a table and its columns when they were created and does not rename with them: identity sequences, unique, check, foreign key and not-null constraints with their indexes, other indexes and triggers. Each gets the name PostgreSQL would derive from the id names (`t_<hex>_f_<hex>_seq`, `t_<hex>_f_<hex>_key`, ...). Names DeskDB chooses itself (`db_uniq_<field id>`, managed indexes `di_<hash>`, the `touch_updated` and `conv_<id>` triggers) are kept. Like step 2 it is idempotent and also runs on base archives and snapshots written at layout 1 or 2 as they are restored or forked.

A release that needs a data conversion raises `db.LayoutVersion` and adds a step in `internal/db/layout.go`. A step gets a `LayoutScope`: the whole database, or one base (its id and schema) for a base restore, and must handle both. A SQL migration that rewrites stored data (for example JSON in `fields.options` or `views.config`) only converts the live database; when old snapshots must be converted too, the conversion belongs in a layout step.

## Changes that need action

These changes can silently break dashboards, alerts or scripts. Check them before you upgrade from M3.

| Change | Before | After |
| --- | --- | --- |
| `deskdb_http_requests_total` has a `status_class` label instead of `status` | `deskdb_http_requests_total{status=~"5.."}` | `deskdb_http_requests_total{status_class="5xx"}` (also `2xx`, `3xx`, `4xx`). An alert on the old label matches nothing after the upgrade. |
| `deskdb_jobs` has a `kind` label | `deskdb_jobs{state="dead"}` | `sum by (state) (deskdb_jobs{state="dead"})`. Without the `sum by (state)`, a panel shows one series per kind. |
| Shutdown timing (`DESKDB_SHUTDOWN_DELAY`, default `5s`) | The listeners closed at once. | `/readyz` fails for up to 5 s (part of `DESKDB_SHUTDOWN_TIMEOUT`) before they close. Orchestrator stop timeouts must stay above `DESKDB_SHUTDOWN_TIMEOUT`; the shipped compose files and unit do. |
| All-in-one image: `deskdb` is a wrapper, and `DESKDB_SECRET_KEY_FILE` is no longer set in the image | `DESKDB_SECRET_KEY` together with the image default made `docker exec ... deskdb <cmd>` fail. | Both ways of giving the key work. A container that set `DESKDB_SECRET_KEY_FILE` itself keeps working. |
| Instance admins need a second factor (M5-S11) | An admin signed in with the password alone. | At the next request an admin without an authenticator app or a passkey sees only the enrolment page; the API answers 403 `second-factor-enrolment-required` until one is set up, also for an API token the admin made before (it works again once a factor is set up). Admin sessions also end after 12 idle hours, and new passwords on the common-password list are refused. Turn the requirement off in Admin, Sign-in security, if another system asks for the factor; `deskdb admin reset-2fa <email>` is the way back. |
| API tokens are per base and by capability (M6) | A token had `read` or `write` access to whole workspaces. | Migration 0060 **deletes every existing API token**: scripts get 401 until you make new ones in *API tokens*, with the capabilities they need (`read`, `records`, `schema`, `delete`, `manage`) and, if you like, only some bases. A script that deleted records or changed the schema needs `delete` or `schema`; one that managed webhooks, members or automations needs `manage`. Sessions and all data stay. See [API.md](API.md#grants-and-capabilities). |

## Database roles (M5)

From M5 the server connects as a least-privilege role instead of a PostgreSQL superuser (see [INSTALL.md](INSTALL.md#database-roles)). What an M4 install sees:

- **Nothing breaks at the upgrade of a single-container or systemd install.** An M4 install that connects as a superuser keeps starting. `deskdb serve` runs as it until you change `DESKDB_DATABASE_URL`, and the setup scorecard row "The database role has least privilege" fails (the server does not refuse to start: on an external database the operator decides).
- **`deskdb migrate` converts it.** Run with the superuser URL, it creates `deskdb_owner`, `deskdb_bases` and `deskdb_app`, hands the database to them (the database and the `deskdb` schema to `deskdb_owner`, base schemas and their tables to `deskdb_bases`), applies the migrations as `deskdb_owner` (migration 0047 sets the grants) and prints the two connection URLs once. Put them in `DESKDB_DATABASE_URL` (`deskdb_app`) and `DESKDB_OWNER_DATABASE_URL` (`deskdb_owner`). The data is not touched. To choose the passwords yourself set `DESKDB_APP_PASSWORD` and `DESKDB_OWNER_PASSWORD` for that run.
- **All-in-one image.** The first start of the new image does it by itself: it migrates as above (an existing database is backed up first, even with `DESKDB_AUTO_MIGRATE=false`, because the roles need migration 0047), writes the URLs to `/data/roles.env` (mode 0600, part of the volume) and from then on closes the local socket to the superuser. The PostgreSQL socket asks for a password now (it trusted every local connection before).
- **Compose.** The new `deploy/compose.yml` needs two more variables, `DESKDB_APP_PASSWORD` and `DESKDB_OWNER_PASSWORD`, and a mount of `deploy/postgres-init`, and it points the `deskdb` service at the roles `deskdb_app` and `deskdb_owner`. An M4 volume has neither role, and an existing PostgreSQL volume does not run init scripts. So the order is fixed: take the new compose files, set the passwords in `.env`, convert the database once with the old superuser URL, and only then run `up -d`. Starting the new stack before the conversion leaves `deskdb` restarting with `role "deskdb_app" does not exist`.

  1. Set the passwords (hex is safe, they are pasted into URLs): `export DESKDB_APP_PASSWORD="$(openssl rand -hex 24)" DESKDB_OWNER_PASSWORD="$(openssl rand -hex 24)"`, and keep them in `.env`.
  2. Convert, with the superuser URL in the `deskdb` service (which has no owner URL):
     ```sh
     docker compose -f deploy/compose.yml run --rm \
       -e DESKDB_DATABASE_URL="postgres://deskdb:$POSTGRES_PASSWORD@postgres:5432/deskdb?sslmode=verify-full&sslrootcert=/pgtls/ca.crt" \
       -e DESKDB_APP_PASSWORD -e DESKDB_OWNER_PASSWORD deskdb migrate
     ```
  3. Start the stack: `docker compose -f deploy/compose.yml up -d`.

  The `deskdb` service then connects as `deskdb_app`, and `deskdb-maintain` as `deskdb_owner` (see "The maintenance process" below); `POSTGRES_PASSWORD` stays the bootstrap superuser's and nothing else uses it. The same three steps are the whole compose upgrade, including the transport and point-in-time recovery changes below.
- **systemd.** Put `DESKDB_OWNER_DATABASE_URL` in `/etc/deskdb/maintain.env`, not in `/etc/deskdb/deskdb.env`, and install the maintenance unit: see "The maintenance process" below.
- **Backups are unchanged.** Archives written before and after the change restore into either setup. A restore by `deskdb restore` runs as the owner and hands base schemas to `deskdb_bases` afterwards. Scheduled backups and snapshots run inside the server, as `deskdb_app`.
- **The database now sets default timeouts** for every client (`statement_timeout` 10 minutes, `lock_timeout` 1 minute, `idle_in_transaction_session_timeout` 5 minutes), and `public` no longer allows anybody to create objects. Other tools that use the database may notice.

## The maintenance process

From this release `deskdb serve` does not hold the owner role's URL and **refuses to start** when `DESKDB_OWNER_DATABASE_URL` is in its environment. The jobs that need the owner (the weekly restore drill, audit retention and the signed audit anchor, the collation rebuild) run in a second process, `deskdb maintain` ([OPERATIONS.md](OPERATIONS.md#the-maintenance-process)). What an install upgraded from an earlier M5 build does:

- **Compose.** Take the new `deploy/compose.yml`: the `deskdb` service lost the owner URL and a `deskdb-maintain` service has it (and the runtime role's URL, for the restore drill). `docker compose -f deploy/compose.yml up -d` starts both. Run migrations, restores and `kit rotate` in the new service from now on: `docker compose -f deploy/compose.yml run --rm deskdb-maintain migrate`. If your own override or `.env` gives `DESKDB_OWNER_DATABASE_URL` to the `deskdb` service, remove it there, or the server stops at start with a message that names the variable. Settings that these jobs use (`DESKDB_SECRET_KEY`, `DESKDB_AUDIT_RETENTION`, any `DESKDB_BACKUP_*` you added) must be the same in both services.
- **All-in-one image.** Nothing to do: the entrypoint starts `deskdb maintain` with the owner URL and `deskdb serve` without it. Both run as uid 65532, PostgreSQL as uid 70; see [admin/protection.md](admin/protection.md) for what that means. An image from before that split ran everything as uid 70; the new entrypoint starts as root and gives each user its files at the first start. A `docker run` with `--cap-drop ALL` must add `--cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add KILL --cap-add SETGID --cap-add SETUID` (take the new `compose.aio.yml`, which has them), or the container stops with a message that names them.
- **systemd.** The old unit put the owner URL into the shared `/etc/deskdb/deskdb.env`, which the server now refuses:
  1. Move the line `DESKDB_OWNER_DATABASE_URL=...` from `/etc/deskdb/deskdb.env` into a new `/etc/deskdb/maintain.env` (`sudo install -m 0640 -o root -g root deploy/systemd/maintain.env.example /etc/deskdb/maintain.env`, then edit it).
  2. Install both units: `sudo install -m 0644 deploy/systemd/deskdb.service deploy/systemd/deskdb-maintain.service /etc/systemd/system/` (the server's unit no longer migrates; the maintenance unit does, before it starts).
  3. `sudo systemctl daemon-reload && sudo systemctl enable --now deskdb-maintain && sudo systemctl restart deskdb`.
- **Own setups** (another supervisor, Kubernetes): run `deskdb maintain` next to the server, with `DESKDB_OWNER_DATABASE_URL`, the runtime role's `DESKDB_DATABASE_URL` (the restore drill restores archives as that role) and the server's other settings (the secret key, `DESKDB_AUDIT_RETENTION`, `DESKDB_BACKUP_*`, `DESKDB_DATA_DIR` when backups are stored there), and remove the owner URL from the server. Without a maintenance process nothing breaks at once: the jobs wait, and the scorecard row "The database role has least privilege" warns and an alert goes out after 10 minutes.
- **A single-role setup** (no `DESKDB_OWNER_DATABASE_URL`, the server's role owns the tables) changes nothing: the server runs these jobs itself.

## PostgreSQL logins

DeskDB can hand out PostgreSQL logins ([INSTALL.md](INSTALL.md#roles-for-postgres-connections)). The feature is off, and nothing changes until an admin turns it on. It needs `deskdb_owner` to have `CREATEROLE`, which a new install and a conversion by `deskdb migrate` with a superuser URL give it. On any other existing install a superuser gives it once, if you want the feature:

- **Compose.** Take the new compose files and `deploy/postgres-init`, then run:

  ```sh
  docker compose -f deploy/compose.yml up -d postgres
  docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/40-deskdb-pgconn.sh
  ```

- **All-in-one image.** Nothing to do.
- **Other setups.** See [POSTGRES.md](POSTGRES.md#binary-systemd-and-external-postgresql).

Over the network port, DeskDB's own roles and the superuser are now accepted only from the containers' networks (compose) or the socket (all-in-one). The port is for database logins. Anything else that reached PostgreSQL as one of these roles from another network is refused ([POSTGRES.md](POSTGRES.md#what-is-accepted-over-the-port)).

## Transport security (M5)

What an M4 install sees (see [INSTALL.md](INSTALL.md#database-connection-security)):

- **Compose.** After the conversion of "Database roles" above (run it first), `docker compose pull && docker compose up -d` is the rest of the upgrade. The new `pg-tls-init` service makes the CA and certificate in a new `pg_tls` volume (existing data directories are not touched; the TLS settings are command-line flags and a mounted `pg_hba.conf`, not changes to the data directory). PostgreSQL restarts with TLS 1.3 and the app connects with `sslmode=verify-full`. If you replaced the `command` of the `postgres` service (profile tuning), add the TLS flags of `compose.yml` to it, or the app cannot connect. Your own compose file or `.env` with a `postgres://` URL to the `postgres` service and `sslmode=disable` is refused at start with a message that names the setting; add `sslmode=verify-full&sslrootcert=/pgtls/ca.crt` and the `pg_tls` mount, or set `DESKDB_DATABASE_INSECURE_TLS=allow`.
- **Remote and managed databases.** A URL whose host is not on the same machine and whose `sslmode` is below `verify-full` is refused at start (`DESKDB_DATABASE_URL` and `DESKDB_OWNER_DATABASE_URL`). Either switch to `verify-full` (with `sslrootcert` where the server's CA is not a public one) or set `DESKDB_DATABASE_INSECURE_TLS=allow`; the scorecard row keeps warning either way.
- **systemd** with a database on `127.0.0.1` or a socket: nothing changes.
- **All-in-one image:** nothing changes.
- **E-mail:** the default was and is `starttls`; a setting of `none` keeps working as it is explicit.
- **Backup targets:** an S3 endpoint or WebDAV URL with `http://` to a host that is neither loopback nor on `DESKDB_OUTBOUND_ALLOWED_NETWORKS` is refused when the target is saved, and a stored one fails its next run with that error. Switch it to `https://` or add the network to the allow-list.

## Point-in-time recovery (M5)

What an M4 install sees (see [PITR.md](PITR.md#turning-it-on)):

- **Compose.** Take the new `compose.yml` and `postgres-scripts/`. PostgreSQL restarts with WAL archiving into the new `wal_spool` volume, and the app ships it to the backup targets. To get base backups, and so a restorable chain, set `DESKDB_REPLICATION_PASSWORD` in `.env` before the conversion of "Database roles" above, run `docker compose -f deploy/compose.yml up -d` after it, then create the replication role once (the init scripts do not run again on an existing volume):

  ```sh
  docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/20-deskdb-replication.sh
  ```

  Until then the scorecard row **Point-in-time recovery** warns and names this command. The script also grants `pg_read_all_settings` to `deskdb_app`, so that the disk guard can see PostgreSQL's data directory. If you replaced the `command` of the `postgres` service, add the archive flags of `compose.yml` to it.
- **All-in-one image:** nothing to do. The next start creates the replication role, turns archiving on and takes the first base backup.
- **systemd and external databases:** nothing changes. The scorecard row reports whether the server's own WAL archiving works.

## Compatibility promises

- Within a major version, migrations only move forward; there is no downgrade. To go back, restore the pre-upgrade backup with the older binary.
- The HTTP API follows the policy in [API.md](API.md#versioning): `/api/v1` changes additively.

## How this is tested

`TestUpgradeFromM3Layout` (internal/integration) builds a database at the last release's layout (migrations up to 0027, with seed data), runs the upgrade (pre-flight, backup, migrations, layout), then starts the application on it and runs smoke checks: the old data is still there, and a base, a table and records can be created and read. CI runs it as its own step, and `scripts/check-openapi-compat.sh` guards the API. At each release, move the fixture's migration (`m3Migration` in `internal/integration/upgrade_test.go`) to the last migration of the previous release.
