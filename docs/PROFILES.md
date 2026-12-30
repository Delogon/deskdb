# Resource profiles

`DESKDB_PROFILE` (`pi`, `mini` or `standard`, default `standard`) sizes the server and its PostgreSQL to the host. The server sets its own limits from the profile; `deskdb config --postgres` prints matching PostgreSQL settings.

## Server limits

| | `pi` | `mini` | `standard` |
| --- | --- | --- | --- |
| Designed for | 1 GB host (Raspberry Pi) | 2-4 GB host (mini PC, small VPS) | 8 GB or more |
| Server idle memory budget | 57 MB resident | 100 MB (not enforced) | 250 MB (not enforced) |
| PostgreSQL memory budget | 150 MB resident | 600 MB | 3 GB |
| Database pool size | 5 | 10 | 20 |
| Background job workers (`DESKDB_JOB_WORKERS` overrides) | 1 | 2 | 4 |
| Argon2 concurrency (password hashes at once) | 1 | 2 | 4 |
| Realtime WebSocket connections | 200 | 500 | 1000 |
| Import batch size (rows per call to the record service; the import is still one transaction) | 500 | 1000 | 5000 |
| Requests per minute per address | 240 | 600 | 1200 |
| API requests per minute per user | 240 | 600 | 1200 |
| API requests per minute per token | 120 | 300 | 600 |
| Sign-in attempts per minute | 5 | 10 | 20 |

The values live in `internal/kernel/config.go`. The server logs the active profile and these limits at start, and warns when the connected PostgreSQL has `max_connections` (minus `superuser_reserved_connections`) below the pool size plus 5 connections of headroom for migrations, backups (`pg_dump` opens its own connection) and an administrator's `psql`.

CI starts the server with `DESKDB_PROFILE=pi` and fails when its idle resident memory (`VmRSS`) is above 57 MB (`scripts/check-idle-memory.sh`). The budget was 45 MB until M6, then 47 MB for the agent features, then 49 MB for the OAuth server and read-only SQL, then 54 MB in M7 wave 2 for the data shapes features, then 57 MB in M7 wave 3 (ingest, summaries, conversion, search by meaning).

## PostgreSQL settings

`deskdb config --postgres` prints the settings of the active profile as a `postgresql.conf` snippet (`--format=conf`, the default) or as `-c name=value` arguments for the `postgres` command, one per line (`--format=flags`):

```sh
DESKDB_PROFILE=pi deskdb config --postgres                 # postgresql.conf snippet
DESKDB_PROFILE=pi deskdb config --postgres --format=flags  # -c shared_buffers=32MB ...
```

The command needs `DESKDB_DATABASE_URL` and `DESKDB_PUBLIC_ORIGIN` like every other command, because it reads the same configuration.

| Setting | `pi` | `mini` | `standard` |
| --- | --- | --- | --- |
| `shared_buffers` | 32MB | 256MB | 2GB |
| `work_mem` | 2MB | 4MB | 16MB |
| `maintenance_work_mem` | 16MB | 64MB | 512MB |
| `effective_cache_size` | 256MB | 1GB | 6GB |
| `max_connections` | 60 | 80 | 100 |
| `max_locks_per_transaction` | 128 | 128 | server default (64) |
| `max_wal_size` | 256MB | 1GB | 4GB |
| `min_wal_size` | 64MB | 128MB | 512MB |
| `wal_buffers` | 1MB | 8MB | 16MB |
| `autovacuum` | on | on | on |
| `autovacuum_max_workers` | 2 | 3 | 3 |
| `autovacuum_work_mem` | 16MB | 64MB | 256MB |
| `autovacuum_naptime` | 2min | 1min | 1min |
| `checkpoint_timeout` | 15min | server default (5min) | server default (5min) |
| `wal_compression` | best method of the server build (see below) | same | same |

How the values were chosen, following the PostgreSQL documentation on resource consumption:

- `shared_buffers` is about a quarter of the memory given to PostgreSQL (the common starting point), and 32 MB on `pi` so buffers, a few backends and autovacuum stay inside 150 MB.
- `work_mem` is allocated per sort or hash node per connection, so it stays small where connections are few and memory scarce.
- `effective_cache_size` is only a planner hint (about half to three quarters of the host memory, including the operating system cache); it allocates nothing.
- `max_connections` covers the pools of the server and of `deskdb maintain`, with room for `deskdb migrate`, backups and the logins of other programs ([POSTGRES.md](POSTGRES.md#how-many-connections)). A connection nobody uses costs a few kilobytes.
- `max_locks_per_transaction` sizes PostgreSQL's lock table, which holds that many slots per connection (`max_connections`). A restore and the restore drill run in one transaction and lock every table, index and partition they create: up to about 1,700 for a database with a time series of several years (docs/SCALE.md, "Locks"). 128 gives 7,680 slots on `pi` and 10,240 on `mini`; with too few, PostgreSQL refuses the restore with "out of shared memory". A slot costs a few hundred bytes of shared memory (about 2 MB on `pi`). `standard` keeps the default: 100 connections give 6,400 slots. Changing it needs a restart of PostgreSQL.
- `max_wal_size` keeps checkpoints rare without letting WAL fill a small SD card or disk.
- Autovacuum stays on in every profile; the work memory and worker count shrink on `pi`.
- `checkpoint_timeout` is 15 minutes on `pi` (the server default is 5). Every checkpoint is followed by full-page writes of the pages touched next, so fewer checkpoints mean less WAL and less wear on an SD card. The price is a longer crash recovery after a power cut (up to a few minutes of WAL replay on a Pi, bounded by `max_wal_size`, which still triggers a checkpoint when 256 MB of WAL have piled up). Larger hosts keep the default.
- `wal_compression` compresses the full-page images in the WAL, which cuts WAL volume (and so disk writes and the size of the WAL archive) for a little CPU. PostgreSQL offers `pglz` (always built in), `lz4` and `zstd` (only when the build was made with them). `deskdb config --postgres` connects to the server in `DESKDB_DATABASE_URL`, reads the values the build accepts (`pg_settings.enumvals`) and picks `zstd`, then `lz4`, then `pglz`.
  - **No server to ask.** When the server cannot be reached (it is not started yet, or this is another host), the command prints `wal_compression = on` and says so on stderr; since PostgreSQL 19, `on` means the first of `zstd`, `lz4` and `pglz` that the build has (before 19 it meant `pglz`). Choose the method yourself with `--wal-compression=auto|on|off|pglz|lz4|zstd`; an unsupported method makes PostgreSQL refuse to start, so only name one your build supports (`SELECT enumvals FROM pg_settings WHERE name = 'wal_compression'`).
  - **The all-in-one image** asks how PostgreSQL was built (`pg_config --configure`, before the server starts) and passes `--wal-compression=zstd`, `lz4` or `on` accordingly.
- PostgreSQL 19 no longer has `io_workers`; no profile sets it.

## Container memory limits

The compose files set a memory limit on each container as a ceiling, not as a target: the budgets in the table at the top are what DeskDB aims to use at idle and in normal work, and the ceiling adds headroom for peaks and for `pg_dump` and `pg_restore`, which run inside the app container during backups, snapshots and restores. A ceiling equal to the budget would turn the first large backup into an out-of-memory kill.

| Container | Variable | `pi` | `mini` | `standard` |
|---|---|---|---|---|
| `postgres` (`deploy/compose.yml`) | `POSTGRES_MEM_LIMIT` | 256m | 1g | 4g (default) |
| `deskdb` (`deploy/compose.yml`) | `DESKDB_MEM_LIMIT` | 256m | 512m | 1g (default) |
| all-in-one (`deploy/compose.aio.yml`) | `DESKDB_MEM_LIMIT` | 512m (default) | 1g | 4g |

When you change `DESKDB_PROFILE`, set the limits from this table and print matching PostgreSQL settings as described below so that `shared_buffers` fits. If a container is OOM-killed (`docker inspect` shows `OOMKilled`), raise its limit. A limit above the memory of the host is not a limit.

## Out-of-memory preference

On Linux the server raises its own `oom_score_adj` to 500 at start (a higher value it already has is kept), so that when the host runs out of memory the kernel kills the app, which restarts in seconds and loses nothing, before the PostgreSQL postmaster, whose death means crash recovery. It is logged once at info level. Where the file cannot be written (a read-only `/proc`, a sandbox) nothing is changed and nothing fails. Other systems have no such setting. In the all-in-one image PostgreSQL is started by the entrypoint, not by the server, so it keeps its own score.

## Filesystems

`deskdb doctor` and the setup scorecard warn ("Data lives on a local filesystem") when `DESKDB_DATA_DIR`, or the PostgreSQL data directory (read with `SHOW data_directory`, which needs a role allowed to read settings, and only when that path exists on the same host), is on NFS, CIFS/SMB, FUSE or 9p. These do not give PostgreSQL the locking and `fsync` guarantees it relies on, and a stalled mount freezes the database. The check reads the filesystem type with `statfs` and runs on Linux only; elsewhere it is skipped.

## Compose and the all-in-one image

- **All-in-one image.** The entrypoint runs `deskdb config --postgres --format=flags` for the active profile (`pi` by default) and passes the result to `postgres` as `-c name=value` options. It writes no `postgresql.conf`. `AIO_POSTGRES_ARGS` appends more options. If the command fails, the entrypoint falls back to a built-in copy of the `pi` settings (with `wal_compression=on`), whatever the profile; a unit test keeps that copy equal to `deskdb config --postgres` for `pi`, and `AIO_FORCE_FALLBACK_PROFILE=1` takes that path on purpose (CI starts the image both ways, `deploy/scripts/smoke-aio.sh <image> [--fallback]`).
- **Compose.** `deploy/compose.yml` starts the stock `postgres:19-alpine` image with its own defaults. To tune it, print the settings with `DESKDB_PROFILE=<profile> deskdb config --postgres --format=flags` and paste them as `command: ["postgres", "-c", "...", ...]`; a commented example sits in the file. `--format=conf` prints the same settings for a `postgresql.conf`, which suits a PostgreSQL you run yourself.
