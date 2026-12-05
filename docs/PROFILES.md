# Resource profiles

`DESKDB_PROFILE` (`pi`, `mini` or `standard`, default `standard`) sizes the server and its PostgreSQL to the host. The server sets its own limits from the profile; `deskdb config --postgres` prints matching PostgreSQL settings.

## Server limits

| | `pi` | `mini` | `standard` |
| --- | --- | --- | --- |
| Designed for | 1 GB host (Raspberry Pi) | 2-4 GB host (mini PC, small VPS) | 8 GB or more |
| Server idle memory budget | 45 MB resident | 100 MB (not enforced) | 250 MB (not enforced) |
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

CI starts the server with `DESKDB_PROFILE=pi` and fails when its idle resident memory (`VmRSS`) is above 45 MB (`scripts/check-idle-memory.sh`).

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
| `max_connections` | 20 | 40 | 100 |
| `max_wal_size` | 256MB | 1GB | 4GB |
| `min_wal_size` | 64MB | 128MB | 512MB |
| `wal_buffers` | 1MB | 8MB | 16MB |
| `autovacuum` | on | on | on |
| `autovacuum_max_workers` | 2 | 3 | 3 |
| `autovacuum_work_mem` | 16MB | 64MB | 256MB |
| `autovacuum_naptime` | 2min | 1min | 1min |

How the values were chosen, following the PostgreSQL documentation on resource consumption:

- `shared_buffers` is about a quarter of the memory given to PostgreSQL (the common starting point), and 32 MB on `pi` so buffers, a few backends and autovacuum stay inside 150 MB.
- `work_mem` is allocated per sort or hash node per connection, so it stays small where connections are few and memory scarce.
- `effective_cache_size` is only a planner hint (about half to three quarters of the host memory, including the operating system cache); it allocates nothing.
- `max_connections` covers the pool, the job workers' connections and headroom, with room for `deskdb migrate` and backups.
- `max_wal_size` keeps checkpoints rare without letting WAL fill a small SD card or disk.
- Autovacuum stays on in every profile; the work memory and worker count shrink on `pi`.

## Compose and the all-in-one image

- **All-in-one image.** The entrypoint runs `deskdb config --postgres --format=flags` for the active profile (`pi` by default) and passes the result to `postgres` as `-c name=value` options. It writes no `postgresql.conf`. `AIO_POSTGRES_ARGS` appends more options.
- **Compose.** `deploy/compose.yml` starts the stock `postgres:19-alpine` image with its own defaults. To tune it, print the settings with `DESKDB_PROFILE=<profile> deskdb config --postgres --format=flags` and paste them as `command: ["postgres", "-c", "...", ...]`; a commented example sits in the file. `--format=conf` prints the same settings for a `postgresql.conf`, which suits a PostgreSQL you run yourself.
