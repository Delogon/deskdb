# Point-in-time recovery

Status: **built** (M5-S12). The first part of this page is for operators: what PITR does, how to turn it on, how to restore and what to watch. The second part keeps what the spike measured and the design that the implementation follows. [Deviations from the design](#deviations-from-the-design) lists where the code differs from it, and why.

## What it is for

Today's backups ([BACKUP.md](BACKUP.md)) are logical dumps, by default once a day. A disk that fails in the evening loses the day's work. Point-in-time recovery (PITR) closes that gap to minutes:

- PostgreSQL hands every finished 16 MiB file of its write-ahead log (WAL) to an **archive command**, which copies it into a **spool** directory.
- The DeskDB app **ships** the files from the spool: it compresses them, encrypts them with the recovery key and uploads them to every backup target, then deletes them from the spool.
- Once a week the app takes a **base backup**, a physical copy of the whole cluster, with `pg_basebackup`. It checks it with `pg_verifybackup`, then encrypts and ships it like the WAL files.
- `deskdb restore --to '<time>'` fetches the newest base backup taken before that time and the WAL after it, and PostgreSQL replays the WAL up to that moment.

A base backup with all the WAL files after it is a **chain**. A restore can reach any moment inside a chain, from the end of its base backup up to the last shipped WAL file. A chain runs on through the WAL of the next chain, so a restore can always start from an older base backup as long as no WAL is missing.

The dump backups stay. They are portable across PostgreSQL versions and machines, they restore one base, and the weekly restore drill tests them. PITR adds a small recovery point. It restores the whole cluster, on the same PostgreSQL major version only.

PITR covers every database of the cluster, so [app databases](POSTGRES.md#app-databases) are in it without any setting, also one made after the last base backup. A restore brings back all of them, with their logins and passwords, as they were at that moment. It cannot bring back one alone. For that, use a dump ([BACKUP.md](BACKUP.md#app-databases)).

## Turning it on

PITR runs when the app can see the spool (`DESKDB_PITR_SPOOL`). The shipped compose file and the all-in-one image set everything up.

| | Compose (`deploy/compose.yml`) | All-in-one image |
|---|---|---|
| Archiving | `archive_mode=on`, `archive_command=/deskdb/archive-wal.sh …`, `archive_timeout=1min` (override with `POSTGRES_ARCHIVE_TIMEOUT`) in the postgres service's `command:` | the entrypoint passes the same flags; `archive_timeout` is `5min` on `pi`, `1min` otherwise |
| Spool | named volume `wal_spool`, at `/wal-spool` in both containers; cap `POSTGRES_WAL_SPOOL_CAP_KIB` (default 2 GiB) | `/data/wal-spool`; cap `AIO_WAL_SPOOL_CAP_KIB` (default 512 MiB) |
| Replication role for base backups | set `DESKDB_REPLICATION_PASSWORD` in `.env` before the first start; the init script `20-deskdb-replication.sh` creates `deskdb_replication` | created by the entrypoint with a random password, kept in `/data/replication.env` (0600) |
| Targets | the targets of the dump backups (below) | the same |

The app needs no setting of its own beyond `DESKDB_PITR_SPOOL` and `DESKDB_REPLICATION_DATABASE_URL`, which the compose file and the all-in-one image set. The other settings are in the [configuration reference](admin/configuration.md): `DESKDB_PITR_SPOOL_CAP_BYTES` (the app's spool cap, default 512 MiB on `pi` and 2 GiB otherwise, at most 5% of the volume) and `DESKDB_PITR_LOCAL_CAP_BYTES` (the local-only archive, default 2 GiB on `pi` and 10 GiB otherwise, at most 10% of the volume). `pitr.keep_chains` in the settings store says how many chains retention keeps (default 2, that is 7 to 14 days of time travel).

**Where the objects go.** Every off-site target of the dump backups gets every WAL file and base backup, as does the primary target when it is S3. When the only target is this server's backup directory, PITR runs in **local-only mode**: objects go to `<backup dir>/pitr/`, within the local cap. That protects against mistakes, not against losing the disk, and the scorecard says so. With off-site targets the primary local directory is not used: it gets nothing new, and retention still prunes what it holds.

A restore reads one target, so a target needs a base backup of its own, not only the WAL. When a target holds no verified base backup of the current timeline (the first off-site target replacing the local-only directory, a target added later, a primary target switched from local to S3), the app starts a base backup at once (trigger `new_target`). Until it has verified, the admin panel shows that target without a window, and the scorecard row warns.

**After an upgrade from M4.**
- *Compose:* take the new `compose.yml`, set `DESKDB_REPLICATION_PASSWORD` in `.env` and run `docker compose -f deploy/compose.yml up -d`. Archiving starts with the restart. The init script does not run again on an existing volume, so create the role once by hand:

  ```sh
  docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/20-deskdb-replication.sh
  ```

  Until then WAL is shipped but no base backup is taken, and the scorecard row says so with this command.
- *All-in-one:* nothing to do. The next start creates the role, turns archiving on and takes the first base backup.

The app raises the notice `pitr.enabled` once, when the first WAL file is shipped, and takes the first base backup at once.

### External PostgreSQL

A binary install or a managed database has no `DESKDB_PITR_SPOOL` by default: DeskDB then does not archive. The scorecard row only reads `archive_mode` and `pg_stat_archiver` and reports whether someone else's archiving works. For a **managed service** use the provider's PITR. With a **self-managed PostgreSQL 18 or later on the same host as `deskdb`** you can use DeskDB's shipper. You need `deskdb` and PostgreSQL on the same machine (or a shared filesystem), because the spool is a directory both read.

1. **Install the scripts** where the `postgres` operating system user can run them, for example `/opt/deskdb/pg-scripts/` (`deploy/postgres-scripts/archive-wal.sh`, `restore-wal.sh`, `restore-apply.sh`; mode 0755, POSIX `sh`, no other dependency).
2. **Make the spool**, for example `/var/lib/deskdb/wal-spool`, owned by `postgres` and readable and writable by the group of the user `deskdb` runs as: `install -d -o postgres -g deskdb -m 2770 /var/lib/deskdb/wal-spool`. PostgreSQL writes the files, the app reads and deletes them.
3. **Turn archiving on** in `postgresql.conf` (a restart, because of `archive_mode`):

   ```
   wal_level = replica
   archive_mode = on
   archive_timeout = 1min
   archive_command = '/opt/deskdb/pg-scripts/archive-wal.sh %p %f /var/lib/deskdb/wal-spool 2097152'
   ```

   The four arguments are `%p` (the file's path), `%f` (its name), the spool directory and the spool's hard cap in KiB (2097152 is 2 GiB; 0 means none), see [Archive command](#archive-command).
4. **Create the replication role** for the base backup, as a superuser, with a password of your own:

   ```sql
   CREATE ROLE deskdb_replication LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE
     NOBYPASSRLS NOINHERIT CONNECTION LIMIT 3 PASSWORD 'change-me-replication';
   GRANT EXECUTE ON FUNCTION pg_catalog.pg_switch_wal() TO deskdb_replication;
   GRANT pg_read_all_settings TO deskdb_app;
   ```

   `pg_read_all_settings` lets the app's role read PostgreSQL's data directory setting, so that the disk guard can watch that volume. Without it PITR runs, but the guard does not see that disk.
5. **Allow it in `pg_hba.conf`** (before any broader `host` line that would match first), then `SELECT pg_reload_conf();`. Use `hostssl` and your server's address range when the connection crosses a network:

   ```
   host  replication  deskdb_replication  127.0.0.1/32  scram-sha-256
   ```
6. **Point the app at it** (in `deskdb.env`, and `maintain.env`, which must see the same spool): `DESKDB_PITR_SPOOL=/var/lib/deskdb/wal-spool` and `DESKDB_REPLICATION_DATABASE_URL=postgres://deskdb_replication:change-me-replication@127.0.0.1:5432/deskdb`. Restart `deskdb serve`. The first base backup starts at once.
7. **Check PostgreSQL's client tools.** The base backup is verified with `pg_verifybackup`, which reads the tar format only from **PostgreSQL 18** on. The `pg_basebackup` and `pg_verifybackup` that DeskDB runs (found next to the `pg_dump` of `DESKDB_PG_DUMP`, else in `PATH`, with `pg_waldump` in the same directory) must be version 18 or later. With an older client every base backup fails its verification, none is ever recorded, WAL is shipped but a restore has nothing to start from, and the scorecard row warns.

**Applying a staged restore outside containers.** `deskdb restore --to '<time>' --kit <kit>` stages the restore in `<spool>/restore` and never touches PostgreSQL's files (run it with the same `DESKDB_PITR_SPOOL`, and the owner's URL if the database is reachable; see [Restoring to a moment](#restoring-to-a-moment)). To apply it, with `deskdb serve` and `deskdb maintain` stopped:

```sh
systemctl stop postgresql
sudo -u postgres env PGDATA=/var/lib/postgresql/18/main DESKDB_PITR_SPOOL=/var/lib/deskdb/wal-spool \
  /opt/deskdb/pg-scripts/restore-apply.sh
systemctl start postgresql    # replays the WAL to the moment, then promotes
```

`restore-apply.sh` needs `PGDATA` and `DESKDB_PITR_SPOOL`, runs as the user that owns the data directory (or as root, which then hands it to `postgres`), and keeps the old directory as `<PGDATA>.before-restore-<time>`. It writes a `restore_command` that points at `restore-wal.sh` **in the directory of the script itself**, so the scripts can live anywhere (compose and the images: `/deskdb`). Set `DESKDB_RESTORE_WAL` to the absolute path of `restore-wal.sh` to use another copy; the path must not contain a single quote, and the user PostgreSQL runs as must be able to execute it. If the server's own configuration files live outside `PGDATA` (Debian's `/etc/postgresql/...`), they are not part of the base backup: put back the same `archive_command` and settings, and start with the same service. Start `deskdb serve` afterwards; it takes a new base backup on the new timeline.

## Restoring to a moment

The app must be stopped, as for every restore. PostgreSQL keeps running while the restore is staged: the off-site targets and their credentials are in the database, so the command reads them from there. With the database unreachable it searches only the primary target the environment names (`DESKDB_BACKUP_TARGET`, `DESKDB_BACKUP_DIR`), says so, and `--from <dir>` reads a copy of a target's objects.

1. **See what can be restored.** `deskdb restore --list-points` lists the reachable ranges per target, in UTC. It reads only the target's listing, so it works after the database is gone.
2. **Stage.** `deskdb restore --to '2026-03-04 09:12:00' --kit ./deskdb-recovery-kit.txt`. A time without a zone is UTC; RFC 3339 with an offset works too. The command picks the target that reaches furthest (`--target <name>` chooses one, `--from <dir>` reads a copied directory, `--system-id` picks the cluster when a target holds more than one). It downloads the base backup and the WAL, decrypts and checks them, runs `pg_verifybackup`, and stages them in `<spool>/restore`. A time outside every range is refused with the nearest reachable moments. With `--kit`, the kit's secret key is installed when this server uses another automatic key and the database is unused, as for a dump restore ([BACKUP.md](BACKUP.md#restoring-with-the-recovery-kit)).
3. **Apply.**
   - *Compose:*

     ```sh
     docker compose -f deploy/compose.yml stop deskdb deskdb-maintain
     docker compose -f deploy/compose.yml run --rm deskdb restore --to '…' --kit /path/in/container/kit.txt
     docker compose -f deploy/compose.yml stop postgres
     docker compose -f deploy/compose.yml run --rm --entrypoint /deskdb/restore-apply.sh postgres
     docker compose -f deploy/compose.yml up -d
     ```
   - *All-in-one:* start the container with `AIO_MODE=maintenance` (PostgreSQL only, as for a dump restore, see [BACKUP.md](BACKUP.md#restore-in-the-all-in-one-image)), run `docker exec <container> deskdb restore --to '…' --yes`, then start the container normally. The entrypoint applies the stage before PostgreSQL starts, and the app waits until recovery has ended.

   The apply step keeps the old data directory as `<PGDATA>.before-restore-<time>`; remove it once the restore is checked. WAL files still in the spool that were never shipped are moved into it (`unshipped-wal/`).
4. **After.** PostgreSQL replays to the moment, promotes and starts a new timeline. The app takes a new base backup at once. The archives of the old timeline stay until retention prunes them.

**After a recovery key rotation** (`deskdb kit rotate`), new WAL is encrypted with the new key, while the base backups before it carry the old one. The app starts a base backup at once (trigger `key_rotated`), so that a restore to a moment after that backup needs only the new kit. A restore to a moment between the rotation and the end of that backup, or to any moment before the rotation, needs the old kit too: give `--kit` (or `--recovery-key-file`) once for each, for example `--kit kit-2026-02.txt --kit kit-2026-03.txt`. Keep the old kit until the chains from before the rotation have been pruned (`pitr.keep_chains` weeks).

## Watching it

The admin panel's **Backups** section shows the recoverable ranges, the archive lag, the spool, the last base backup with its verification, every target with the span a restore from that target alone reaches, and the restore command for a chosen moment. The ranges are those some configured target reaches on its own. The scorecard row **Point-in-time recovery** (id `pitr`) passes when archiving works, the lag is small, a verified base backup is under 8 days old and an off-site target alone holds a verified base backup and every WAL file shipped since. It warns for local-only mode, an off-site target without such a chain (`offsite_incomplete`), an open gap, a missing replication role or an old base backup, and fails when archiving fails, the lag is over an hour, a base backup did not verify or none verified for 14 days.

Alerts and metrics are listed in [OPERATIONS.md](OPERATIONS.md#alerts).

**Backpressure.** When the spool passes 75% of its cap, or the disk guard warns for the spool's or PostgreSQL's volume, the app writes `PAUSED` and the archive command drops WAL instead of filling the disk. That breaks the chain: the alert `pitr.chain_broken` names the window that cannot be restored. When the pressure is gone the app resumes and takes a base backup, which starts a new chain and closes the window. The archive command's own cap does the same while the app is down.

## Background: what the spike measured

Both runners are GitHub-hosted: `ubuntu-latest` (x86_64) and `ubuntu-24.04-arm` (aarch64). The image is `postgres:19-alpine` (PostgreSQL 19.0, Alpine 3.24), as pinned in `deploy/Dockerfile`. The app images are built from `deploy/Dockerfile`, and the compose stack is `deploy/compose.yml` with the override `deploy/spike/pitr/compose.pitr.yml`. The all-in-one image is used as shipped: the steps its entrypoint would take are done from outside.

The test database for compose holds 144 MB (an 800,000-row filler table), and the cluster holds 166 MB. The all-in-one test database holds 61 MB.

### (a) archive_command into a spool shared with the app

| | x86_64 | aarch64 |
|---|---|---|
| Contract of `archive-wal.sh` under busybox (14 checks: copy, identical bytes, mode 0640 and group, no partial file left, identical re-archive exits 0, different bytes under an existing name exit 1 with the file unchanged, a name with a slash refused, `PAUSED` drops and records, history files kept while paused, `DROPPED` readable by the app's group, cap drops and records, under-cap copy) | all pass | all pass |
| System calls of one run (strace of busybox) | 2 × `fsync` (the file, then the directory), 1 × `link` | the same |
| Compose: spool volume as the postgres container sees it | `70:65532` mode `2770` | the same |
| Compose: the app container (uid 65532, read-only root) sees a segment as | `70:65532` mode `640`, 16 MiB, readable; the app deleted it after a checked copy | the same |
| Compose: segment in the spool after `pg_switch_wal()` | 0.21 s | 0.28 s |
| All-in-one: segment in `/data/wal-spool` after `pg_switch_wal()` | 0.16 s | 1.22 s |
| `pg_switch_wal()` as `deskdb_replication` (with the `GRANT EXECUTE`) | works | works |

`archive_timeout` was 1 min in compose and 5 min in the all-in-one image, set as in the design below.

### (b) pg_basebackup over a replication connection from the app container

| | x86_64 | aarch64 |
|---|---|---|
| Compose, stock `pg_hba.conf`: replication as the bootstrap superuser from the app container | refused: `no pg_hba.conf entry for replication connection from host "172.18.0.3", user "deskdb"` | the same |
| Compose: replication as `deskdb_app` | refused the same way | the same |
| Compose, with `host replication deskdb_replication samenet scram-sha-256`: tar, `-X stream`, uncompressed | 1.45 s, 184 MiB (`base.tar` 168 MiB, `pg_wal.tar` 16 MiB, manifest 231 KiB) | 1.53 s, the same sizes |
| plain format | 0.89 s, 183 MiB | 1.17 s |
| tar, `--compress=client-gzip:1` | 1.00 s, **28.4 MiB** | 1.18 s, 28.4 MiB |
| tar, `client-zstd:3` | 0.64 s, 40.5 MiB | 1.21 s |
| tar, `server-zstd:3` | 0.60 s, 40.5 MiB | 1.20 s |
| All-in-one, entrypoint's `pg_hba` (`local all all scram-sha-256`) | refused: `no pg_hba.conf entry for replication connection from host "[local]"` | the same |
| All-in-one, with `local replication deskdb_replication scram-sha-256` added, tar, `-X stream` | 0.27 s, 101 MiB | 0.84 s |
| All-in-one: creating the role in single-user mode (`postgres --single`, server stopped, no password needed) | 0.20 s | 0.25 s |

The stock `postgres` image writes `host all all all scram-sha-256` for databases, but allows replication only from inside the container (`local replication all trust`, `127.0.0.1/32`, `::1/128`). `all` in the database column does not cover replication. `samenet` matched the compose network on both architectures.

### (c) pg_verifybackup

| | x86_64 | aarch64 |
|---|---|---|
| tar, plain, client-gzip, client-zstd and server-zstd backups, WAL parsed (`pg_waldump`) | all `backup successfully verified`, 0.10 to 0.39 s | the same, 0.11 to 0.35 s |
| `-n` (no WAL parsing) | verified | verified |
| image without `pg_waldump` | `program "pg_waldump" is needed by pg_verifybackup but was not found`; with `-n` it verifies | the same |
| 64 random bytes written into the middle of `base.tar` | exit 1: `checksum mismatch for file "base/16384/18156" in archive "base.tar"` | the same |
| All-in-one: tar backup | verified, 0.06 s | verified, 0.06 s |

PostgreSQL 19's `pg_verifybackup` reads tar backups, compressed (gzip, zstd) or not, including the WAL in `pg_wal.tar`. It parses that WAL by running `pg_waldump`, which must sit in the same directory. **The app image needs `pg_waldump` as well**, or the WAL inside the backup goes unchecked.

### (d) restore to a time between two known writes

Compose: write row A, record `T = clock_timestamp()`, wait 2 s, write row B and change 1,000 filler rows. Then ship, stop, **delete the PostgreSQL volume**, unpack the base backup, stage the shipped WAL, set `recovery_target_time = T`, and start the stock compose service.

| | x86_64 | aarch64 |
|---|---|---|
| WAL chain from the base backup's start to the last segment (checked by name, gaps would be listed) | complete (`…0D` to `…1F`) | complete |
| Time from the start of the unpack to promotion (two runs) | 4.85 s, 7.61 s | 5.07 s, 5.12 s |
| Result | **match**: rows at T = `1=A`; B absent; filler identical to T (`800000/-1824071392737`) | **match**, the same values |
| Server log | `starting point-in-time recovery to …`, `recovery stopping before commit of transaction 752`, `selected new timeline ID: 2`, `archive recovery complete` | the same |
| The app afterwards | healthy on the restored database | healthy |
| All-in-one (data directory deleted, restore by a helper container, private server until promotion, then the normal entrypoint) | **match** (row A present, B absent, filler identical) in 3.76 s; the container then started normally (entrypoint migrate and serve) on the restored cluster | **match**, 2.98 s; started normally |

### (e) kill during base backup and during archiving

| Case | What is left | Recovers? |
|---|---|---|
| `pg_basebackup` SIGKILLed at 21 MB of 168 MB (compose; the same in the all-in-one image) | a partial `base.tar` (22 MB) and `pg_wal.tar` (16 MB; 117 MB on aarch64, where the WAL streaming child lived longer), **no `backup_manifest`**. `pg_verifybackup` refuses it (`could not open file "…/backup_manifest"`). On the server: no walsender, no replication slot (the temporary slot is gone), no backup in progress (`aborting backup due to backend exiting before pg_backup_stop was called`) | yes: the next base backup ran and verified (0.57 s / 1.38 s) |
| PostgreSQL SIGKILLed during a base backup (compose) | nothing: the client fails (`exit 1`) and removes its directory itself | yes: crash recovery in 1.29 s / 0.25 s; no slot, no walsender, no backup in progress |
| archive command SIGKILLed in the middle of a copy | `.partial.<segment>.<pid>`; the segment's name is absent; `archive_status/<segment>.ready` stays. The archiver itself exits (`archive command was terminated by signal 9`) and is restarted; **`pg_stat_archiver.failed_count` stays 0** | yes: PostgreSQL retried by itself; the segment was in the spool 6.5 s after the delay was removed |
| PostgreSQL (compose) or the whole all-in-one container SIGKILLed in the middle of a copy | the same `.partial.*` file; the `.ready` file survives the crash | yes: after the restart the segment was archived within about 1.3 s; the chain was complete afterwards, and the restore in (d) replayed through both kills |
| leftover `.partial.*` files | 2 per run (one per kill) | the app container's user can delete them (group write on the spool) |

### Backpressure: deliberate chain break

Measured in compose, on the restored cluster (timeline 2): base backup *base2*, write C, then `PAUSED`, write D and switch, then remove `PAUSED`, write E and record T3, then base backup *base3*, write F and record T4, then write G.

| | x86_64 | aarch64 |
|---|---|---|
| The segment holding D, while `PAUSED` | not in the spool; PostgreSQL counted it as archived (`failed_count` 0, no `.ready` file left) | the same |
| `DROPPED`, as the app container reads it | `000000020000000000000023 2026-12-06T00:30:06Z paused` | `000000020000000000000021 2026-12-06T00:30:05Z paused` |
| Restore from *base2* to T3 (after the gap) | PostgreSQL replays to the gap, then stops: `FATAL: recovery ended before configured recovery target was reached` (exit 1) | the same |
| Restore from *base3* (the new chain) to T4 | promoted; rows `A, C, D, E, F`. D is in the data because base3 was taken after it; G is not | the same |
| The window that could not be reached | from C's commit (the last before the dropped segment) to the end of base3: 5.5 s and 6.0 s in two runs | 3.9 s and 4.0 s |

The first run showed that `DROPPED` was created with mode 0600 (PostgreSQL's umask), so the app could not read it. The archive command now sets 0640, and the semantics test checks that.

### (f) image size

`deploy/scripts/check-image-size.sh` (the gzip-compressed `docker save`, as in CI), budget 40,000,000 bytes. The figures move by a few KB from run to run:

| Image | x86_64 | aarch64 |
|---|---|---|
| `deskdb` as shipped (`pg_dump`, `pg_restore`) | 28,194,070 | 27,041,321 |
| + `pg_basebackup`, `pg_verifybackup` | 28,369,178 (+175,108) | 27,201,778 (+160,457) |
| + `pg_waldump` as well | **28,463,389 (+269,319)** | **27,296,228 (+254,907)** |
| room left under the budget with all three | 11,536,611 | 12,703,772 |
| `deskdb-aio` (no budget; it has every PostgreSQL program already) | 139,703,330 | 132,386,607 |

The three programs are 225 KB, 177 KB and 202 KB on x86_64 (237, 229 and 231 KB on aarch64). They add **no library**: they load the same libpq, OpenSSL, zstd, lz4 and zlib as `pg_dump`. Adding them is one line in the `pgclient` stage of `deploy/Dockerfile`.

### WAL file compression

What the shipper would upload per 16 MiB file (compose, both architectures within a few bytes of each other):

| File | Without the zero tail | gzip -1 | gzip -6 | zstd -1 | zstd -3 |
|---|---|---|---|---|---|
| Full segment of a bulk load (random md5 text) | 16 MiB | 3.67 MB | 3.39 MB | 2.76 MB | 3.14 MB |
| Segment ended by `pg_switch_wal()` / `archive_timeout`, little written | 320 B to 4.7 KB | 73 to 75 KB | 16.5 to 17.9 KB | 0.75 to 2.0 KB | 0.71 to 1.9 KB |

A forced switch leaves the rest of the file as zeros. Deflate cannot compress better than about 1:1000, so gzip leaves 17 to 75 KB of zeros per file. With `archive_timeout = 1min` on an idle but not silent server, that is 24 MB (gzip -6) to 105 MB (gzip -1) a day per target, against about 2 MB with zstd.

## Design (as decided before the build)

### Overview

```
 PostgreSQL ──archive_command──▶ spool (raw segments, capped)
                                    │  app: shipper (every few seconds)
                                    ▼
             compress ─▶ encrypt (recovery key) ─▶ upload to every target ─▶ read back, verify ─▶ delete from spool
                                    │
 weekly: pg_basebackup (deskdb_replication) ─▶ pg_verifybackup ─▶ encrypt ─▶ upload ─▶ catalogue
```

The catalogue in the database (migration 0053) records every shipped file and base backup, every chain and every gap. The admin panel, the metrics, the scorecard and `deskdb restore --to` read it. The restore also works without it, from a target's listing alone, because after a disk loss the catalogue is gone too.

### Archive command

Shipped as `deploy/postgres-scripts/archive-wal.sh`. In compose it is mounted read-only into the stock postgres container. The all-in-one image has it at `/usr/local/bin/deskdb-archive-wal`. It is written in POSIX `sh`, because compose runs a stock `postgres:19-alpine` that has no DeskDB binary. The same script serves both modes, so there is one implementation and one test. The spike's `deploy/spike/pitr/archive-wal.sh` is that script.

```
archive_command = '/deskdb/archive-wal.sh %p %f /wal-spool <cap KiB>'
```

- **Exit 0 only when the file is in the spool, durable, under its name.** The script copies to `.partial.<name>.<pid>`, sets mode 0640, fsyncs the file, `link`s it to the final name (atomic, and it fails if the name exists, so two archivers can never overwrite each other), removes the temporary name and fsyncs the directory.
- **No overwrite.** A name that exists is success when the bytes are identical (PostgreSQL archives a file again after a crash) and failure otherwise.
- **History and `.backup` files are always copied**, even under backpressure. They are tiny, and every later restore needs the history files.
- **Backpressure.** A WAL segment is *dropped* when `PAUSED` exists in the spool or the spool is over the cap. Its name, the time and the reason are appended to `DROPPED` (fsynced), and the script exits 0, so PostgreSQL recycles the segment instead of filling `pg_wal`. The cap in the command line is the hard backstop for when the app is not running. The app pauses earlier (below).
- A killed run leaves only `.partial.*`. PostgreSQL retries the segment because its `.ready` file stays. The shipper deletes `.partial.*` files older than 10 minutes.

### Spool

| | compose | all-in-one |
|---|---|---|
| Where | named volume `wal_spool`, at `/wal-spool` in both containers | `/data/wal-spool` (the one data volume) |
| Owner, mode | `70:65532`, `2770` (setgid): postgres writes, the app's group reads and deletes, and new files get the app's group. A small entrypoint wrapper (`deploy/postgres-scripts/entrypoint.sh`, as `postgres-entry.sh` in the spike) sets this as root, then runs the image's own entrypoint. A new named volume is owned by root, so this step is needed | `70:70`, `2770` (setgid), set by the entrypoint as root: postgres writes, the app (uid 65532 in group 70) reads and deletes. In the single-user mode (`--user 70:70`) `0700` |
| Cap (raw segments, the command-line backstop) | 2 GiB (128 segments), at most 5% of the volume | `pi`: 512 MiB (32 segments); otherwise 2 GiB; at most 5% of the volume |
| App pauses (`PAUSED`) | at 75% of the cap, or when the disk guard (S08) is at warning for the spool's volume or PostgreSQL's | the same |
| Restore staging | `/wal-spool/restore/` (readable by postgres; the postgres side removes it, because the app cannot delete postgres-owned files there) | `/data/wal-spool/restore/` |

### Segment naming, compression, encryption

Every object goes to the same targets as the dump backups (S07), with the same contract: a temporary name, size and SHA-256 compared before the final name appears, no overwrite, and retention that deletes only names it recorded. Target names are flat (`[A-Za-z0-9._-]`):

| Object | Name |
|---|---|
| WAL segment | `deskdb-wal-<system id>-<24 hex WAL name>.gz.enc` |
| Timeline history | `deskdb-wal-<system id>-<8 hex>.history.gz.enc` |
| Base backup, one per file | `deskdb-base-<system id>-<UTC yyyymmddThhmmssZ>-<file>.enc`, where file is `base.tar.gz`, `pg_wal.tar.gz` or `backup_manifest` |

`<system id>` is the cluster's `system_identifier` from `pg_control_system()`. A restored cluster keeps it, and its new timeline keeps the names apart. A cluster made from scratch on the same target gets a new id, so two clusters never mix.

- **Compression** (as designed: zstd. As built: gzip, see [Deviations](#deviations-from-the-design), item 1): zstd at its fastest level (`github.com/klauspost/compress/zstd`, `SpeedFastest`). That module is already compiled into the binary: `prometheus/client_golang`'s `promhttp` uses it. Using it directly adds a `require` line, not a new dependency. It is 20% smaller than gzip on full segments and 10 to 40 times smaller on forced-switch segments (measured above). **Fallback**, if the maintainer prefers the standard library: strip the zero tail before gzip -6, record the original size, and pad again on restore. The trimmed sizes above show that this gets within a few KB of zstd. Base backups are compressed by `pg_basebackup --compress=client-gzip:1`, which `pg_verifybackup` checks as they are and busybox `tar -xzf` unpacks during a restore.
- **Encryption:** the existing `DESKDBENC` 0x02 stream (`internal/backup/crypt/encrypt.go`) in `recovery_key` mode. Each object gets its own random key, wrapped by the recovery key, so a restore needs only the recovery kit. When backups are configured with `encryption = none`, PITR objects are not encrypted either, and the scorecard says so.
- **Checksums:** the catalogue keeps the SHA-256 of the *plaintext* segment, as PostgreSQL wrote it, and of every stored object. A segment that PostgreSQL archives again after a crash has the same plaintext checksum. The shipper then drops the spool copy without uploading it again: an encrypted object differs on every upload, so the target's copy cannot be compared byte by byte.

### Shipper

The shipper is a goroutine of `deskdb serve`, started only when the spool directory is visible (`DESKDB_PITR_SPOOL`, set by the compose file and the all-in-one entrypoint).

1. Every 5 s, or sooner when woken, list the spool. Take segments in name order, oldest first.
2. For each segment, stream it through gzip and encryption to **every enabled target at once**, as a dump backup run does. Each target commits with its size and SHA-256 check. Record the copies.
3. **Delete from the spool only when every enabled target has a verified copy.** A target that fails keeps the segment in the spool, and the shipper retries with backoff (10 s up to 5 min). The archive lag grows, and at the cap the chain breaks (below), so a dead target cannot fill the disk.
4. **Local-only mode** (no target but this server's backup directory): segments and base backups go to `<backup dir>/pitr/`, within a size cap (`pi` 2 GiB, otherwise 10 GiB, at most 10% of the volume). When the cap is reached, the oldest whole chain is pruned. The newest chain is never pruned: if the newest chain alone would pass the cap, the next base backup is taken early, which starts a new chain and lets the old one go. This still gives "time travel" on the same disk, but no protection from losing that disk. The scorecard says so.
5. Read `DROPPED`, record the gap (below), then truncate the file.
6. Memory: one 64 KiB encryption chunk plus gzip's window, and one segment's worth of state per target. No segment is read whole into memory.

### Weekly base backup and chains

- **When:** Sundays at 03:10 UTC, before the restore drill at 04:30. Also right after a chain break, after a restore, after the first start with archiving on, and when the local-only cap needs a new chain. One at a time (advisory lock), and the job has the priority of backups.
- **How:** `pg_basebackup -d $DESKDB_REPLICATION_DATABASE_URL -D <backup dir>/pitr/.partial-<id> -Ft -X stream --compress=client-gzip:1 -c fast -l deskdb-<id>`. Next, `pg_verifybackup` runs on the directory, with WAL parsing. The directory is then renamed to `<id>`, and each file is encrypted, shipped and verified like a segment. The local copy is deleted unless the mode is local-only. A run first checks that the volume has room for the compressed copy (the database size × 0.3, as measured, plus 1 GiB), and is skipped with a visible reason otherwise. On start, `.partial-*` directories are deleted: a killed `pg_basebackup` leaves files but no manifest.
- **Chain:** a verified base backup starts a chain. Its first WAL file (from the `.backup` history file, or the manifest's `WAL-Ranges`) is where the chain needs segments from.
- **Retention:** keep the newest `pitr.keep_chains` chains (default 2, so 7 to 14 days of time travel). Never delete a chain whose base backup is the only verified one. Pruning deletes the base backup's objects and every segment older than the oldest kept chain's first segment, only names the catalogue recorded, on every target.

### Deliberate chain break under backpressure

Availability wins over the recovery point. When the spool passes 75% of its cap, or the disk guard is at warning for the spool's or PostgreSQL's volume, the app writes `PAUSED`. Then:

1. The archive command drops segments instead of copying them, and PostgreSQL recycles them. `pg_wal` stays small, and PostgreSQL never stops for a full disk because of archiving. In the spike, PostgreSQL saw the segment as archived and `failed_count` stayed 0.
2. The shipper records a **gap** with the first and last dropped names and raises the warning alert **`pitr.chain_broken`**, which names the window that cannot be restored: **from** the archive time of the last segment shipped before the first dropped one (the last moment a restore can reach in the old chain) **until** the end of the next verified base backup (the first moment the new chain reaches).
3. When the pressure is gone (spool under 50% of the cap and the disk guard back to ok), the app removes `PAUSED` and starts a base backup at once. When it verifies, the gap gets its end time, and the alert clears and shows the final window, for example: "Changes between 14:02 and 14:31 UTC on 3 March cannot be restored to a point in time. Restores before 14:02 (from the older backup) and after 14:31 work."
4. If the app is down, the command-line cap does the same without the app. The gap is found from `DROPPED` at the next start.

### Restore: `deskdb restore --to '<time>'`

```
deskdb restore --to '2026-03-03 14:20:00+01' [--kit <file> | --recovery-key-file <file>] [--target <name>] [--yes]
deskdb restore --list-points            # pre-flight only: the reachable ranges
```

The app must be stopped, as for every restore; PostgreSQL runs while the restore is staged (see [Restoring to a moment](#restoring-to-a-moment)). Steps:

1. **Pre-flight.** List the targets (the catalogue too, when the database is still readable) and build the chains from the object names: base backups, segments, history files and gaps. Print the reachable ranges per timeline, for example `2026-02-23 03:11 → 2026-03-03 14:02`, `2026-03-03 14:31 → 2026-03-04 09:12 (latest)`. Refuse a time outside them, naming the nearest reachable moments. This matters: PostgreSQL itself fails late, with `FATAL: recovery ended before configured recovery target was reached`, after unpacking and replaying.
2. **Fetch and verify.** Download the newest base backup that ends before the time, and the segments from its first one to the first segment archived after the time (plus every history file). Decrypt with the recovery key and check each SHA-256 against the catalogue or the trailer. Run `pg_verifybackup` on the base backup.
3. **Apply.** Move the old data directory aside to `pg.before-restore-<time>`; do not delete it until the admin removes it. Unpack, stage the WAL, and write `restore_command`, `recovery_target_time` and `recovery_target_action = 'promote'` into `postgresql.auto.conf`, after removing those left by an earlier restore (the base backup carries them). Then touch `recovery.signal`.
   - **All-in-one:** `deskdb restore --to` does all of it in one step, from a stopped container (`docker compose run --rm deskdb deskdb restore --to …`). It then starts PostgreSQL privately on the socket, waits for promotion, checks the database, removes the recovery settings and stops it. Measured in the spike. *Built differently* (deviation 10): the command only stages, in maintenance mode, and the entrypoint applies the stage at the next normal start.
   - **Compose:** the app container cannot write PostgreSQL's volume. `deskdb restore --to` writes everything into `/wal-spool/restore/` (the unpacked base backup is too big for the spool on small installs, so the base backup's three files are decrypted there and unpacked by the next step). Then the admin runs `docker compose run --rm --entrypoint /deskdb/restore-apply.sh postgres`, which does the move, unpack and settings as root in the postgres container, and then `docker compose up -d`. The app checks for promotion at its start and removes the staging directory. Measured in the spike with `restore-prepare.sh`: 5 to 8 s for a 166 MB cluster.
4. **After.** The cluster runs on a new timeline. The first start triggers a base backup (a new chain), and the shipper keeps shipping on the new timeline. Archives of the old timeline after the restore point stay until retention prunes them.

The admin panel's Backups section shows the **recoverable window** (from the oldest kept chain's start to the last shipped segment, with gaps), the **archive lag**, the last base backup with its verification, and the restore command for a chosen time. It does not run a restore: that stays a CLI step with the server stopped.

### archive_timeout

`archive_timeout = 5min` on `pi`, `1min` otherwise, added to the profile settings in `internal/kernel/postgres_profile.go`, so that `deskdb config --postgres` and the all-in-one entrypoint carry it. A forced switch hands over a full 16 MiB file, but its unused tail compresses away (see the compression numbers). PostgreSQL does not switch when no WAL was written since the last switch. On a busy server, files fill before the timeout anyway. At worst this is 1,440 objects a day per target (288 on `pi`).

### Settings that turn it on

| | Where |
|---|---|
| `wal_level = replica` | the default; checked at start |
| `archive_mode = on` | all-in-one: entrypoint flags from the first start. Compose: the shipped `compose.yml` `command:`. Needs a restart, so an existing install turns it on at its next restart, and the app shows a notice once ("Point-in-time recovery is now on; the first base backup runs now") |
| `archive_command` | as above (reloadable) |
| `archive_timeout` | profile settings |
| `DESKDB_PITR_SPOOL` | `/wal-spool` (compose), `/data/wal-spool` (all-in-one) |
| `DESKDB_REPLICATION_DATABASE_URL` | the `deskdb_replication` connection, used only by the base backup step. The app refuses unknown `DESKDB_*` variables, so this setting must exist in `internal/kernel` before any deploy file sets it (found by the spike) |

### Database role and pg_hba.conf

None of S09's roles may replicate, and they must not: `serve` should never hold `REPLICATION`. A fourth role exists for base backups only:

```sql
CREATE ROLE deskdb_replication LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE
  NOBYPASSRLS NOINHERIT CONNECTION LIMIT 3 PASSWORD '…';
GRANT EXECUTE ON FUNCTION pg_catalog.pg_switch_wal() TO deskdb_replication;  -- "ship now" before a base backup and at shutdown
```

It is not a member of any DeskDB role and owns nothing. `REPLICATION` lets it read every file of the cluster through `pg_basebackup`, so its password is as sensitive as the owner's. The app process holds it, but only the base backup step uses it, and `serve`'s pool never does. In the all-in-one image the app runs as the same Unix user as PostgreSQL and can read the data directory anyway, so the role adds nothing there that the app could not do already.

| | Compose | All-in-one |
|---|---|---|
| Create the role | a new init script `deploy/postgres-init/20-deskdb-replication.sh`, from `DESKDB_REPLICATION_PASSWORD` (runs on the first start) | the entrypoint, with the server stopped, in **single-user mode** (`postgres --single`, which needs no password: 0.2 s measured) when `/data/roles.env` has no `DESKDB_REPLICATION_DATABASE_URL`. The password is random and stored in `roles.env` (0600). This also covers existing installs, without opening the socket to the superuser |
| pg_hba.conf | the same init script appends `host replication deskdb_replication samenet scram-sha-256` to `$PGDATA/pg_hba.conf` | `write_hba` writes a second line, `local replication deskdb_replication scram-sha-256` |
| Existing install | the init script does not run again. Set `DESKDB_REPLICATION_PASSWORD` in `.env`, run `docker compose -f deploy/compose.yml up -d`, then run it once by hand: `docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/20-deskdb-replication.sh`. The product version ends with `SELECT pg_reload_conf()`. Until then the scorecard row warns and names that command. WAL archiving works without the role; base backups do not | automatic at the next start |

`samenet` admits any address on the container's networks. For a compose file that puts PostgreSQL on a shared network, the init script takes `DESKDB_REPLICATION_NETWORK` (a CIDR) instead.

### Catalogue (migration 0053)

```sql
-- A base backup and the WAL after it. Ends when a gap breaks it or a newer chain supersedes it.
CREATE TABLE deskdb.pitr_chains (
    id                uuid PRIMARY KEY DEFAULT uuidv7(),
    system_identifier text NOT NULL,          -- pg_control_system(), as text (numeric(20) in PG)
    timeline          integer NOT NULL,
    first_segment     text NOT NULL,          -- 24 hex characters
    started_at        timestamptz NOT NULL,   -- end of its base backup: the earliest reachable moment
    last_segment      text,                   -- last contiguous shipped segment
    last_segment_at   timestamptz,            -- its archive time: the latest reachable moment
    status            text NOT NULL CHECK (status IN ('open', 'broken', 'closed', 'pruned')),
    created_at        timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE deskdb.pitr_base_backups (
    id               uuid PRIMARY KEY DEFAULT uuidv7(),
    chain_id         uuid REFERENCES deskdb.pitr_chains (id) ON DELETE SET NULL,
    label            text NOT NULL,
    timeline         integer NOT NULL,
    start_lsn        pg_lsn, stop_lsn pg_lsn,
    start_segment    text,
    started_at       timestamptz NOT NULL, finished_at timestamptz,
    size_bytes       bigint,                -- compressed, before encryption
    verify           text NOT NULL DEFAULT 'pending' CHECK (verify IN ('pending', 'ok', 'failed')),
    verify_error     text,
    recovery_key_id  text,                  -- the key that wrapped its objects, as backup_runs has it
    status           text NOT NULL CHECK (status IN ('running', 'done', 'failed', 'skipped', 'pruned')),
    reason           text                   -- why it failed or was skipped, for people
);

CREATE TABLE deskdb.pitr_segments (
    name             text NOT NULL,         -- WAL file name (segment, .history, .partial, .backup)
    system_identifier text NOT NULL,
    timeline         integer NOT NULL,
    segno            bigint,                -- null for history files
    archived_at      timestamptz NOT NULL,  -- the spool file's mtime
    plain_size       bigint NOT NULL,
    plain_sha256     text NOT NULL,
    shipped_at       timestamptz,           -- every enabled target has a verified copy
    PRIMARY KEY (system_identifier, name)
);

-- One row per object per target, for segments and base backup files alike.
CREATE TABLE deskdb.pitr_objects (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    target_id       uuid REFERENCES deskdb.backup_targets (id) ON DELETE CASCADE,  -- null: the primary target
    object_name     text NOT NULL,
    segment_name    text, base_backup_id uuid REFERENCES deskdb.pitr_base_backups (id) ON DELETE CASCADE,
    size_bytes      bigint NOT NULL,
    sha256          text NOT NULL,          -- of the stored (encrypted) bytes
    verified_at     timestamptz NOT NULL,
    deleted_at      timestamptz             -- pruned
);
CREATE INDEX pitr_objects_segment_idx ON deskdb.pitr_objects (segment_name);

CREATE TABLE deskdb.pitr_gaps (
    id              uuid PRIMARY KEY DEFAULT uuidv7(),
    first_dropped   text NOT NULL, last_dropped text NOT NULL,
    reason          text NOT NULL,          -- 'paused: disk guard warning', 'spool full (…)'
    unrecoverable_from  timestamptz NOT NULL,  -- archive time of the last segment shipped before it
    unrecoverable_until timestamptz,           -- end of the next verified base backup; null while open
    created_at      timestamptz NOT NULL DEFAULT now()
);
```

The settings (`pitr.enabled`, `pitr.keep_chains`, `pitr.local_cap_bytes`, `pitr.base_backup_schedule`) live in the existing settings store, like `backup.*`. The tables are written by the shipper and the base backup job (`deskdb_app` gets the default grants), and read by the admin API, metrics and scorecard.

### Metrics, alerts, scorecard

| Metric | Meaning |
|---|---|
| `deskdb_pitr_archive_lag_seconds` | age of the oldest segment still in the spool (0 when empty): how much would be lost with the disk now |
| `deskdb_pitr_spool_bytes` | bytes in the spool |
| `deskdb_pitr_last_shipped_timestamp_seconds` | archive time of the newest segment with a verified copy everywhere |
| `deskdb_pitr_last_base_backup_timestamp_seconds` | end of the newest verified base backup |
| `deskdb_pitr_recoverable_since_timestamp_seconds` | the earliest reachable moment |
| `deskdb_pitr_segments_dropped_total`, `deskdb_pitr_ship_failures_total` | counters |

Alerts, using the existing alerts module:
- **`pitr.chain_broken`** (warning): carries the window.
- **`pitr.archive_failing`** (critical): lag over 30 min, or no new spool file for 3 × `archive_timeout` while `pg_stat_archiver` shows WAL being written. Note that **`failed_count` does not count a killed archive command** (measured), and the statistics reset after a crash, so the lag is the signal and the counter is a hint.
- **`pitr.base_backup_failed`** (critical): a base backup or its verification failed. Cleared by the next verified one.

Scorecard row **Point-in-time recovery** (`scorecard_checks_pitr.go`, id `pitr`):
- **Pass:** archiving on, chain open, lag under 3 × `archive_timeout` + 5 min, last base backup verified within 8 days, and an off-site target has the chain.
- **Warning:** local-only mode ("protects against mistakes, not against losing this disk"), a gap whose window is still open, the replication role missing (with the command), or external PostgreSQL (below).
- **Failing:** archiving failing, lag over 1 h, base backup verification failed, or no verified base backup for 14 days.

### External PostgreSQL: status only

With `DESKDB_PITR_SPOOL` unset (a plain binary install, a managed database), DeskDB does not archive or take base backups. The scorecard row reads `SHOW archive_mode`, `SHOW archive_command` and `pg_stat_archiver` (readable by every role) and reports:
- archiving off: a warning, linking to this page;
- archiving on but failing (`last_failed_time` newer than `last_archived_time`): failing;
- archiving on and working: pass, with "managed outside DeskDB".

[External PostgreSQL](#external-postgresql) above gives the procedure for a self-managed server that wants DeskDB's shipper. For managed services use the provider's PITR.

## Deviations from the design

The design above is kept as it was decided. The implementation differs here:

1. **gzip instead of zstd.** Using `klauspost/compress/zstd` directly pulled more of the module into the binary than `promhttp` does (+0.5 MB more than gzip), and the binary is over its size budget. WAL files are compressed with the standard library's gzip and stored **without their zero tail** (the fallback named under *Segment naming*): the shipper uploads a segment up to its last non-zero byte, the catalogue keeps the checksum of the full 16 MiB file, and the restore pads every file back to 16 MiB. Objects are named `….gz` / `….gz.enc`.
2. **No `pitr_chains` table.** Chains are derived from verified base backups, shipped segments and gaps every time they are needed, by the same code that plans a restore from a target's listing. A stored chain would have to be kept in step with both. `pitr_state` holds what the shipper remembers between starts (pause, the "enabled" notice, the last out-of-schedule base backup request).
3. **Settings.** Caps and URLs are `DESKDB_*` environment settings (`internal/kernel/pitr_config.go`), as for the rest of the deploy. Only `pitr.keep_chains` is in the settings store. The base backup schedule is fixed (Sundays 03:10 UTC); PITR is on whenever a spool is configured.
4. **All-in-one role password.** The replication URL is kept in `/data/replication.env`, not in `roles.env`, so that S09's role setup is untouched.
5. **Compose pg_hba.conf.** The shipped `pg_hba.conf` has `hostssl replication deskdb_replication` lines next to the S14 TLS lines instead of `samenet`, so replication goes over TLS like every other connection.
6. **Local target with off-site targets.** When off-site targets exist, the primary local directory gets no PITR objects: the off-site copies are the point, and the local directory shares the disk. Its old objects keep the target key `primary` and are pruned from `<backup dir>/pitr/` as their chains age out. The primary target has the key `primary-s3` when it is S3, so the two are never confused.
7. **Object names of base backups** carry the start segment (`deskdb-base-<system id>-<end>-<start segment>-<file>`), so that a restore can plan a chain from the listing alone.
8. **`pg_read_all_settings`** is granted to `deskdb_app` (risk 8 below), by the init scripts and the all-in-one entrypoint.
9. **Chains per target.** The catalogue's `pitr_objects` say which target holds which base backup and WAL file. The panel, the scorecard and the request for a base backup (`new_target`) judge each target on its own, because `deskdb restore --to` reads one target.
10. **The all-in-one restore is two steps too.** `deskdb restore --to` stages in every setup; it never starts PostgreSQL itself. In the all-in-one image it runs in maintenance mode (`AIO_MODE=maintenance`, PostgreSQL running, so the configured targets can be read), and the entrypoint applies the stage with `restore-apply.sh` at the next normal start, then waits for promotion before it starts the app ([Restoring to a moment](#restoring-to-a-moment)).

## Limits and open risks

1. **The archive command is a shell script.** It is small and tested under busybox in CI (`deploy/scripts/archive-semantics.sh`). It depends on busybox's `sync FILE`, `ln`, `cmp` and `du` behaving as today.
2. **Same disk in the all-in-one image.** The spool, the data directory and the local-only archive share one volume. Local-only mode is time travel, not disaster recovery.
3. **Existing compose installs need one manual command** to create the replication role (above).
4. **Restoring in compose is two steps** (stage in the app container, apply in the postgres container). The app cannot write PostgreSQL's volume, and should not be able to.
5. **Base backups need local room** for one compressed copy, about 0.17 × the cluster's size on the spike's data.
6. **`pg_stat_archiver` is not a reliable failure signal.** Monitoring uses the spool's age and the catalogue.
7. **Physical backups are tied to the PostgreSQL major version.** A major upgrade needs a new chain. The logical dump stays the long-term archive.
8. **After a restore** the catalogue is the one of the restored moment (after `restore --to`, and after a logical restore of a nightly archive into the same cluster): objects shipped after that moment are on the targets but not in it. Retention therefore also reads each target's listing and deletes this cluster's objects that the catalogue does not know once they are older than the oldest kept base backup (with an hour's margin). Timeline history files and other clusters' objects are never deleted this way. Until then the unrecorded objects do not count toward the local cap.
9. **The compose app starts while the database recovers.** After `restore-apply.sh` the app's first connections can fail until PostgreSQL has promoted; the container restarts until then.
