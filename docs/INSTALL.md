# Installing DeskDB

Pick one path. All of them run the same binary, which serves the web app and the API on one port (8080 by default) and needs PostgreSQL 18 or later (the images ship 19). Backups and snapshots run `pg_dump` and `pg_restore`: the images carry them, and a [binary install](#binary-and-systemd) needs the PostgreSQL 19 client.

| Path | Best for | Database |
|---|---|---|
| [All-in-one image](#all-in-one-image) | Home lab, one container | Inside the container |
| [Docker Compose](#docker-compose) | Most installs | Separate PostgreSQL container |
| [Binary and systemd](#binary-and-systemd) | A server without containers | Your own PostgreSQL |
| [Build from source](#build-from-source) | Development | Your own PostgreSQL |

Before you start, decide the **public origin**: the address people type, for example `https://db.example.org`. It is required in production (`DESKDB_PUBLIC_ORIGIN`). DeskDB serves plain HTTP; put a [reverse proxy](#reverse-proxy-with-https) in front for HTTPS. Behind one, set `DESKDB_TRUSTED_PROXIES` to the proxy's address or network, so that `X-Forwarded-*` headers are believed only from there.

## Verify what you download

Releases are built by GitHub Actions from a version tag and signed without a long-lived key. You need [cosign](https://docs.sigstore.dev/cosign/installation/) 2.4 or later. The same commands are in every release's notes.

```sh
ID='^https://github.com/Delogon/deskdb/\.github/workflows/release\.yml@refs/tags/'
ISSUER=https://token.actions.githubusercontent.com

# Binaries: verify the checksum file, then the archive against it.
cosign verify-blob checksums.txt --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp "$ID" --certificate-oidc-issuer "$ISSUER"
sha256sum --ignore-missing -c checksums.txt

# Images (deskdb and deskdb-aio): signature, provenance and SBOM.
cosign verify ghcr.io/delogon/deskdb:1.0.0 \
  --certificate-identity-regexp "$ID" --certificate-oidc-issuer "$ISSUER"
gh attestation verify oci://ghcr.io/delogon/deskdb:1.0.0 --repo Delogon/deskdb
cosign verify-attestation --type spdxjson ghcr.io/delogon/deskdb:1.0.0 \
  --certificate-identity-regexp "$ID" --certificate-oidc-issuer "$ISSUER"
```

Each release also attaches an SPDX SBOM per archive and per image. For a stricter setup, pin an image by the digest you verified (`ghcr.io/delogon/deskdb@sha256:...`).

## All-in-one image

`ghcr.io/delogon/deskdb-aio` runs DeskDB and PostgreSQL 19 in one container with one data volume, `/data`. PostgreSQL has no network listener, only a Unix socket inside the container. The default profile is `pi`, which keeps memory small (see [PROFILES.md](PROFILES.md)). Images exist for amd64, arm64 and armv7.

```sh
docker run -d --name deskdb --restart unless-stopped --init --stop-timeout 40 \
  --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER \
  --cap-add KILL --cap-add SETGID --cap-add SETUID \
  -p 127.0.0.1:8080:8080 \
  -v deskdb_data:/data \
  -e DESKDB_PUBLIC_ORIGIN=http://localhost:8080 \
  ghcr.io/delogon/deskdb-aio:latest

docker logs deskdb 2>&1 | grep 'no admin account'   # the setup token, printed on first start
```

Open `/setup` on the public origin and enter the token to create the first admin. If you lose it, run `docker exec deskdb deskdb setup`.

Or use the hardened compose file, which also makes the root filesystem read-only:

```sh
export DESKDB_PUBLIC_ORIGIN=https://db.example.org
docker compose -f deploy/compose.aio.yml up -d
```

- **Data.** `/data/pg` is the PostgreSQL cluster, `/data/files` the attachments, `/data/secret.key` the key for stored secrets, generated on first start. Back up the whole volume; losing `secret.key` makes stored secrets unreadable. To bring your own key set `DESKDB_SECRET_KEY` (or point `DESKDB_SECRET_KEY_FILE` at a file; never both, the server refuses that). Without either, `deskdb` inside the container reads `/data/secret.key` by itself, so `docker exec deskdb deskdb setup`, `doctor`, `config` and the other commands work with or without `DESKDB_SECRET_KEY`. A custom `DESKDB_SECRET_KEY_FILE` must be given to `docker exec` too (`-e DESKDB_SECRET_KEY_FILE=...`).
- **Users.** The entrypoint starts as root, prepares `/data` and runs PostgreSQL as uid 70 (the `postgres` user of the official image) and DeskDB as uid 65532 in group 70, so that a flaw in the server cannot read the cluster. It needs the capabilities CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID and SETUID (the `docker run` line above drops all others; Docker's default set includes them), and it refuses to start without them; the processes it starts keep none. It sets the owners in `/data` at every start, so a bind mount needs no `chown`. Files you point DeskDB at, such as a TLS certificate, must be readable by uid 65532 or group 70. Started with `--user 70:70` instead, everything runs as that one user, as before; a volume that a root start has prepared must first be given back to it (`chown -R 70:70`).
- **Read-only root.** Mount a tmpfs at `/run/postgresql` (uid 70, gid 70, mode 0750) and at `/tmp`, as `compose.aio.yml` does.
- **Processes.** Besides PostgreSQL the container runs `deskdb serve`, which connects as `deskdb_app` and gets no owner URL, and `deskdb maintain`, which has the owner role's URL and runs the jobs that need it ([OPERATIONS.md](OPERATIONS.md#the-maintenance-process)). `docker exec <container> deskdb ...` runs as uid 65532 too. serve and maintain share their user, so this split does not keep a flaw that runs code in the server from the owner's URL; see [admin/protection.md](admin/protection.md).
- **Stopping.** On SIGTERM the entrypoint stops DeskDB first, then PostgreSQL with a fast shutdown, and exits 0. Give `docker stop` 30 seconds or more (`--stop-timeout 40` above, `stop_grace_period: 40s` in `compose.aio.yml`); the 10 seconds of Docker's default are too short and would kill a running job.
- **Upgrading.** Pull the new image and recreate the container; the entrypoint runs `deskdb migrate --yes` at every start, which backs up an existing database first to `/data/files/backups` (the last five are kept). See [`UPGRADING.md`](UPGRADING.md).
- **Maintenance mode.** With `AIO_MODE=maintenance` the container starts PostgreSQL only: DeskDB does not migrate or serve, so `docker exec <container> deskdb migrate` and `deskdb restore` can run (a running server would hold the lock that makes `restore` refuse). Use it for `DESKDB_AUTO_MIGRATE=false` upgrades and for restoring a backup; then remove the variable and restart. See [`UPGRADING.md`](UPGRADING.md) and [`BACKUP.md`](BACKUP.md#restore-in-the-all-in-one-image).
- **Tuning.** `DESKDB_PROFILE=mini` or `standard` selects another profile; `AIO_POSTGRES_ARGS="-c name=value ..."` appends PostgreSQL options. Profile settings come from `deskdb config --postgres --format=flags`.
- **Limits.** One container means one failure domain and no separate database upgrades. For more than a few users, or if you want to move the database to another host, use Docker Compose.

## Search by meaning: pgvector

Search by meaning needs the PostgreSQL extension [pgvector](https://github.com/pgvector/pgvector) (version 0.8.0 or newer). DeskDB does not need it for anything else: without it everything works, text search included, and the admin panel's Extensions page says why search by meaning is off. DeskDB creates the extension by itself, in its own schema `deskdb_ext`, when the server has it and the setting `extensions.vector` is `auto` (the default); nothing else to configure. Where its database role may not create it, the Extensions page shows the SQL line for a database administrator.

- **All-in-one image.** pgvector is built into `ghcr.io/delogon/deskdb-aio`. Nothing to do.
- **Docker Compose.** The default stays the official `postgres:19-alpine`, which has no pgvector. To switch, change the `image:` line of the `postgres` service in `deploy/compose.yml` (the comment there shows it) to an image that includes pgvector and restart. `deploy/Dockerfile` builds one from the official image, with the same user and data volume: `docker build -f deploy/Dockerfile --target postgres-pgvector -t deskdb-postgres:19 .`. DeskDB creates the extension at the next start; nothing else to do. The pgvector project's own image, `pgvector/pgvector:pg19-trixie`, is Debian-based with another uid for the postgres user (999, not 70), which is why it does not go in with a one-line change; use it with a new database volume, uid 999 in the two places the comment names, and run `postgres-init/30-deskdb-pgvector.sh` (or the SQL line of the Extensions page) once, because pgvector is not a trusted extension and the owner role is no superuser.
- **A server you run yourself or a managed service.** Install the package or enable the extension as [OPERATIONS.md](OPERATIONS.md#postgresql-extensions) describes.

## Database roles

DeskDB uses three PostgreSQL roles, so that a flaw in the server that reaches SQL cannot read files of the database host, run programs there or change DeskDB's own tables:

| Role | Login | What it is for |
|---|---|---|
| `deskdb_owner` | yes | Owns the database and the `deskdb` schema. `deskdb maintain` (the restore drill, audit retention and anchor, the collation rebuild, the PostgreSQL logins), `migrate`, `backup` and `restore` connect as it (`DESKDB_OWNER_DATABASE_URL`). May create databases, which the restore drill needs, and roles, for the [logins of people and apps](#roles-for-postgres-connections). `deskdb serve` never gets this URL: it refuses to start with it ([OPERATIONS.md](OPERATIONS.md#the-maintenance-process)). |
| `deskdb_bases` | no | A group role that owns every base schema (`b_*`) and the tables in it. Nobody logs in as it. |
| `deskdb_app` | yes | What `deskdb serve` connects as (`DESKDB_DATABASE_URL`). It owns nothing and is a member of `deskdb_bases`, so it creates, alters and drops base schemas and tables as before. On the `deskdb` schema it may read and write rows, not change tables, and not write the migration log. |

None of the three is a superuser, has `REPLICATION` or `BYPASSRLS`, or is a member of `pg_read_server_files`, `pg_write_server_files` or `pg_execute_server_program`. Only `deskdb_owner` has `CREATEROLE`; the scorecard fails when another one of DeskDB's roles does. `public` and the database allow nobody to create objects except `deskdb_owner` and `deskdb_bases`, each role's `search_path` is `deskdb, pg_catalog`, and the database sets `statement_timeout` (10 minutes), `lock_timeout` (1 minute) and `idle_in_transaction_session_timeout` (5 minutes) for every client. The privileges are set by `deskdb.sync_roles()` (migration 0047), which `deskdb migrate` and `deskdb restore` run again.

**You do not need to do this** with the all-in-one image (it creates the roles and keeps their passwords in `/data/roles.env`, mode 0600) or the compose file (an init script creates them from `DESKDB_APP_PASSWORD` and `DESKDB_OWNER_PASSWORD`). Two more cases:

**An existing install that connects as a superuser** (every M4 setup): run `deskdb migrate` with the superuser URL in `DESKDB_DATABASE_URL`. It sees the superuser, creates the roles with random passwords, hands the database to them (the database and the `deskdb` schema to `deskdb_owner`, base schemas to `deskdb_bases`), runs the migrations as `deskdb_owner` and prints the two URLs once:

```
DESKDB_DATABASE_URL=postgres://deskdb_app:...@host/deskdb
DESKDB_OWNER_DATABASE_URL=postgres://deskdb_owner:...@host/deskdb
```

Put `DESKDB_DATABASE_URL` in the server's configuration and `DESKDB_OWNER_DATABASE_URL` in that of `deskdb maintain` only (never both in the server's: `deskdb serve` refuses to start with the owner URL), and restart both. `--credentials-file=PATH` writes them to a file (mode 0600) instead. Until you change `DESKDB_DATABASE_URL`, `deskdb serve` still runs as the superuser and the setup scorecard row "The database role has least privilege" fails; the server does not refuse to start, because on an external database the operator decides.

**An external or managed PostgreSQL** (no superuser): ask your administrator, or run as a role that may create roles and databases, once:

```sql
CREATE ROLE deskdb_owner LOGIN CREATEDB CREATEROLE PASSWORD 'change-me-owner';
CREATE ROLE deskdb_bases NOLOGIN;
CREATE ROLE deskdb_app LOGIN PASSWORD 'change-me-app';
GRANT deskdb_bases TO deskdb_owner, deskdb_app;
ALTER ROLE deskdb_owner SET search_path = deskdb, pg_catalog;
ALTER ROLE deskdb_bases SET search_path = deskdb, pg_catalog;
ALTER ROLE deskdb_app SET search_path = deskdb, pg_catalog;
-- Managed services: the creating role must be a member of deskdb_owner first.
-- GRANT deskdb_owner TO <your admin role>;
CREATE DATABASE deskdb OWNER deskdb_owner;
```

`CREATEROLE` is only for [PostgreSQL connections](#roles-for-postgres-connections). Where your service does not let you give it, leave it out: everything else works.

Then set `DESKDB_DATABASE_URL` to `deskdb_app` for `deskdb serve`, and `DESKDB_OWNER_DATABASE_URL` to `deskdb_owner` for `deskdb maintain` and the commands that change the schema, and run `deskdb migrate` and `deskdb restore` with the latter: these two commands need only `DESKDB_OWNER_DATABASE_URL` (when `DESKDB_DATABASE_URL` is not set they use the owner URL for both; `migrate` and `restore` never connect as the runtime role). `restore` checks before it reads the archive that its connection may create schemas, and stops naming `DESKDB_OWNER_DATABASE_URL` when it may not. With compose run them in the `deskdb-maintain` service. An existing database that another role owns is handed over by the superuser conversion above, or by `REASSIGN OWNED BY old_role TO deskdb_owner` followed by `deskdb migrate` (which moves the base schemas to `deskdb_bases`).

**One role only.** DeskDB still works when only `DESKDB_DATABASE_URL` is set and the role is not a superuser: `migrate`, `backup`, `restore` and `serve` all use it, `serve` runs the owner's jobs itself (no `deskdb maintain` needed), and the scorecard row warns that one role does everything. A superuser or a role with `pg_execute_server_program` is reported as failing.

Passwords of the two login roles are only used for network connections; with a Unix socket and `peer` or `scram-sha-256` authentication the role is the connecting user. Rotate a password with `ALTER ROLE deskdb_app PASSWORD '...'` and the matching URL.

## Roles for Postgres connections

DeskDB can hand out PostgreSQL logins of their own: read connections to a base, and owners of app databases. Each one is a PostgreSQL role that DeskDB makes, watches and drops. The setting `pgconn.enabled` ([ADMIN.md](ADMIN.md#settings)) is off by default, and until it is on no such role is made.

| Role | What it is |
|---|---|
| `deskdb_c_<12 characters>` | A read connection. It reads the views in its own schema `c_<the same 12 characters>` and nothing else. |
| `deskdb_a_<12 characters>` | The owner of one app database `app_<name>`. It cannot connect to DeskDB's own database. |
| `deskdb_t_<12 characters>` | The login of one backup, restore or restore drill of an app database. It can do what the owner of that database can, for 13 hours at most, and is dropped at the end. For some minutes there can also be one that takes back what the owner of an app database granted to a login that is being removed. |

**Who makes them.** Only `deskdb maintain`, as `deskdb_owner`, which needs `CREATEROLE` for it. PostgreSQL lets such a role manage only the roles it made itself, and it cannot give them `SUPERUSER`, `REPLICATION` or `BYPASSRLS`. `deskdb serve` only writes down what is wanted. `deskdb migrate` with a superuser connection sets this up. On an install whose `deskdb_owner` does not have the right yet, DeskDB says that connections are not available. A superuser runs this once:

```sql
ALTER ROLE deskdb_owner CREATEROLE;
-- In DeskDB's database, if maintain writes the include file of pg_hba.conf (POSTGRES.md).
GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO deskdb_owner;
-- Optional: lets DeskDB limit the temporary files of each login: 64 MB for a
-- read connection, 4 GB or more for an app database (POSTGRES.md).
GRANT SET ON PARAMETER temp_file_limit TO deskdb_owner;
-- Optional, in DeskDB's database: lets the check read the rules of pg_hba.conf,
-- for the scorecard row about the endpoint. Read-only. If your rules hold a
-- password (LDAP or RADIUS options), the role can then read it.
GRANT SELECT ON pg_catalog.pg_hba_file_rules TO deskdb_owner;
GRANT EXECUTE ON FUNCTION pg_catalog.pg_hba_file_rules() TO deskdb_owner;
-- Optional, in DeskDB's database: functions that PostgreSQL lets every role
-- call and that write (POSTGRES.md, "What a read connection can still do").
REVOKE EXECUTE ON FUNCTION lo_creat(integer), lo_create(oid), lo_from_bytea(oid, bytea),
  lo_put(oid, bigint, bytea), lowrite(integer, bytea) FROM PUBLIC;
-- The same for messages in the write-ahead log. Its arguments differ between
-- PostgreSQL versions, so the statements are built here.
SELECT format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', oid::regprocedure)
FROM pg_proc WHERE proname = 'pg_logical_emit_message' AND pronamespace = 'pg_catalog'::regnamespace \gexec
```

An install with one role for everything cannot use the feature.

**What changes in your database.** With the first login, DeskDB takes `CONNECT` and `TEMPORARY` on its database from `PUBLIC`, because every login would have them otherwise. DeskDB's own roles keep theirs. A role of your own that connects to this database, such as one for monitoring, then needs `GRANT CONNECT ON DATABASE deskdb TO <role>;`. The databases `postgres` and `template1` belong to the superuser and stay open to every role that `pg_hba.conf` lets in, so let the logins reach only their own database there.

**Passwords.** A password is 32 random bytes, made by the server and shown once. PostgreSQL gets only its SCRAM verifier, so the password is in no log, table, job or backup. A new password ends the open sessions, also when `deskdb maintain` stops in between: it ends them when it runs again. A login can change its own password with `ALTER ROLE`, as every PostgreSQL role can.

**The check.** When the maintenance process starts and every five minutes it compares every login with this design, from PostgreSQL's catalog: attributes, memberships, every object the role owns or has rights on in any database, and what `PUBLIC` may do. A login that has more than it should is switched off, its sessions end, and the alert `pgconn.logins` says what was found. The same happens to a role with one of the two prefixes that DeskDB does not know. A read login whose owner's account is closed is switched off too. A read login that takes PostgreSQL's advisory locks is switched off as well (`locks`), and a transaction of a read login that is open for more than five minutes is ended, because both can hold up DeskDB. Every 15 seconds DeskDB also looks at [the queue for NOTIFY](POSTGRES.md#the-queue-for-notify). A role that DeskDB may not change, because a superuser made it, is named in the alert: switch it off with `ALTER ROLE <role> NOLOGIN;`. After you took the extra right back, enable the login again; it is checked before it opens.

**After a restore.** Roles belong to the PostgreSQL server and are not in a DeskDB backup. After a restore on another server DeskDB makes the missing roles again, switched off and without a password. Set a new password to use a connection again. A copy restored next to the live database on the same server leaves the live logins alone.

## Database connection security

A database on another machine is reached over TLS with the server verified, or DeskDB does not start.

- **Local is free.** A Unix socket, `localhost` and loopback addresses (`127.0.0.1`, `::1`) need nothing: the traffic never leaves the machine. The test is on the text of the host in the URL; no DNS lookup is made.
- **Everything else needs `sslmode=verify-full`** (encrypted, certificate chain and host name checked), usually with `sslrootcert=/path/to/ca.crt`, in both `DESKDB_DATABASE_URL` and `DESKDB_OWNER_DATABASE_URL`. A compose service name such as `postgres` is not local, a private LAN address is not local, and neither is a VPN address. Otherwise `deskdb serve`, `migrate`, `doctor` and the other commands stop at start with an error that names the setting.
- **The way out is explicit:** `DESKDB_DATABASE_INSECURE_TLS=allow` accepts a remote database without `verify-full`. It does not hide anything: the scorecard row "Database connection is verified" keeps warning (private network) or failing (public network) while the URL is below `verify-full`.

`deploy/compose.yml` does this for you. The `pg-tls-init` service (`deskdb pg-tls-init`) makes a private CA and a server certificate for the host name `postgres` in the `pg_tls` volume on the first start; PostgreSQL runs with `ssl=on`, `ssl_min_protocol_version=TLSv1.3` and `ssl_groups=X25519MLKEM768`, the hybrid post-quantum key exchange, as its only group; `pg_hba.conf` accepts network connections only with TLS and a password; the app mounts the volume read-only and connects with `sslmode=verify-full&sslrootcert=/pgtls/ca.crt`. Both ends of that link are DeskDB's (Go's TLS and the `pg_dump` and `pg_restore` of the image offer the group by default), so the group is required, not offered. The certificates last ten years and are made again 30 days before the end, or when the host names change (`DESKDB_PG_TLS_HOSTS=postgres,10.0.0.5` adds names for other machines that connect). To accept a classical fallback for a client that cannot do the hybrid group, set `DESKDB_PG_SSL_GROUPS=X25519MLKEM768:X25519`. How the group is checked, and what cannot be observed, is in [OPERATIONS.md](OPERATIONS.md#the-database-link-tls-and-the-hybrid-group).

The all-in-one image uses a Unix socket inside the container and has no network listener, so it has no database TLS.

Other links follow the same rule. E-mail needs `starttls` or implicit `tls` unless `DESKDB_SMTP_TLS=none` (or the admin setting "none") says otherwise in so many words ([e-mail](admin/email.md)). An S3 or WebDAV backup target needs `https://`, except for a loopback host or a host on a network of `DESKDB_OUTBOUND_ALLOWED_NETWORKS` ([BACKUP.md](BACKUP.md)).

## Docker Compose

`deploy/compose.yml` runs the app image and `postgres:19-alpine` with volumes, health checks and restart rules. The app image runs twice: `deskdb` serves and connects as `deskdb_app`; `deskdb-maintain` is the only container with the owner role's URL and runs the jobs that need it ([OPERATIONS.md](OPERATIONS.md#the-maintenance-process)). Commands that change the schema or restore run in `deskdb-maintain`. The app container has a 30 second `stop_grace_period`, above `DESKDB_SHUTDOWN_TIMEOUT`, so that running jobs are handed back; keep it above that setting if you raise it. The image's `/data` belongs to uid 65532, which is also the compose `user`; a bind mount at `/data` must be owned by that uid.

1. Set the required variables (a `.env` file next to the compose file works):
   ```sh
   export POSTGRES_PASSWORD="$(openssl rand -hex 24)"
   export DESKDB_APP_PASSWORD="$(openssl rand -hex 24)"
   export DESKDB_OWNER_PASSWORD="$(openssl rand -hex 24)"
   export DESKDB_REPLICATION_PASSWORD="$(openssl rand -hex 24)"
   export DESKDB_PUBLIC_ORIGIN=https://db.example.org
   export DESKDB_SECRET_KEY="$(docker run --rm ghcr.io/delogon/deskdb:latest secret-key)"   # keep it safe
   export DESKDB_IMAGE=ghcr.io/delogon/deskdb:latest
   ```
   The three role passwords are required (compose refuses to start without the first two). `DESKDB_APP_PASSWORD` and `DESKDB_OWNER_PASSWORD` are the passwords of the roles the database creates on its first start ([Database roles](#database-roles)); `DESKDB_REPLICATION_PASSWORD` is the one of the role that takes the weekly base backup, without which WAL is archived but no restorable point-in-time chain exists ([PITR.md](PITR.md)). Passwords are pasted into `postgres://` URLs, so use only URL-safe characters (hex, as above, is). They are read only when the database is created: put them in the `.env` file too, and keep them, because later `compose` commands need the same values. An install that already has a database volume: see [UPGRADING.md](UPGRADING.md#database-roles-m5).
2. Apply migrations, start, and read the setup token:
   ```sh
   docker compose -f deploy/compose.yml run --rm deskdb-maintain migrate
   docker compose -f deploy/compose.yml up -d
   docker compose -f deploy/compose.yml exec deskdb /deskdb setup
   ```

The app container is non-root with a read-only root filesystem, no capabilities and `no-new-privileges`. It is Alpine-based and carries `pg_dump` and `pg_restore` of PostgreSQL 19, which backups use. The ports bind to `127.0.0.1` by default; change `DESKDB_PORT` only if you do not use a reverse proxy on the same host. To tune PostgreSQL for your profile, paste the output of `deskdb config --postgres --format=flags` into the `command` of the `postgres` service after the TLS flags that are there (the commented line in the file shows the form); without those flags the app cannot connect, see [Database connection security](#database-connection-security).

To **upgrade**: pull the new image, run `migrate` in `deskdb-maintain` (it offers a backup), then `up -d` again. See [`UPGRADING.md`](UPGRADING.md).

## Reverse proxy with HTTPS

(No proxy? DeskDB can [serve HTTPS itself](#https-without-a-reverse-proxy).)

Each example is a compose overlay that adds the proxy, keeps DeskDB's own ports on localhost, fixes the compose network so that `DESKDB_TRUSTED_PROXIES` is exact, and works with WebSockets (`/api/v1/realtime`). DeskDB only accepts a WebSocket handshake whose `Origin` matches `DESKDB_PUBLIC_ORIGIN`, so the public origin must be the `https` address people use.

| Proxy | Command | Notes |
|---|---|---|
| Caddy | `docker compose -f deploy/compose.yml -f deploy/compose.caddy.yml up -d` | Automatic certificates. Needs `DESKDB_DOMAIN`. The simplest option. |
| Traefik | `docker compose -f deploy/compose.yml -f deploy/compose.traefik.yml up -d` | Needs `DESKDB_DOMAIN` and `ACME_EMAIL`. Mounts the Docker socket read-only. |
| Nginx Proxy Manager | `docker compose -f deploy/compose.yml -f deploy/compose.npm.yml up -d` | Configure the host in the web UI on port 81; **turn Websockets Support on**. |

For the all-in-one image, run the proxy container on the same Docker network and forward to `deskdb:8080`, and set `DESKDB_TRUSTED_PROXIES` to that network. Any other proxy works if it forwards `Host`, `X-Forwarded-For` and `X-Forwarded-Proto` and passes the `Upgrade` and `Connection` headers (nginx: `proxy_http_version 1.1; proxy_set_header Upgrade $http_upgrade; proxy_set_header Connection "upgrade";`).

## HTTPS without a reverse proxy

With no proxy at hand, DeskDB can serve HTTPS itself and get its own certificate from Let's Encrypt. The overlay `deploy/compose.https.yml` turns it on (`DESKDB_TLS=auto`), publishes ports 80 (redirect) and 443 (HTTPS) and needs `DESKDB_DOMAIN`, a DNS record for it and port 443 reachable from the internet:

```sh
export DESKDB_DOMAIN=db.example.org
export DESKDB_PUBLIC_ORIGIN=https://$DESKDB_DOMAIN
docker compose -f deploy/compose.yml -f deploy/compose.https.yml up -d
```

A certificate from your own files works too (`DESKDB_TLS=file`). Details, the all-in-one image, renewal alerts and security settings are in [`admin/reverse-proxy.md`](admin/reverse-proxy.md#without-a-reverse-proxy). A reverse proxy remains the recommended setup when you already run one.

## Binary and systemd

Download the archive for your platform from the release page: Linux (amd64, arm64, armv7), macOS and Windows (amd64, arm64). The binary is static and contains the web app. Each release also has `deskdb-cli` archives (Linux, macOS, Windows): the command-line client alone, without the server, for a laptop ([CLI.md](CLI.md)). You need your own PostgreSQL 18 or later with an empty database and a user that owns it, and the **PostgreSQL 19 client programs** (`pg_dump` and `pg_restore`) on the same machine.

Backups, snapshots and the backup that `deskdb migrate` offers run `pg_dump` and `pg_restore`; the binary does not contain them. Their major version must be at least the server's, and DeskDB checks that at `deskdb migrate`, at the start of `deskdb backup` and `deskdb restore`, before each scheduled backup, and in the admin panel (System section and the "Backup tools" row of the setup scorecard). Without them backups fail with a message that says what is missing.

Install the client from the PostgreSQL project's own apt repository (PGDG), which has version 19 for current Debian and Ubuntu releases:

```sh
sudo apt-get install -y curl ca-certificates
sudo install -d /usr/share/postgresql-common/pgdg
sudo curl -o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc --fail https://www.postgresql.org/media/keys/ACCC4CF8.asc
. /etc/os-release
echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt $VERSION_CODENAME-pgdg main" | sudo tee /etc/apt/sources.list.d/pgdg.list
sudo apt-get update && sudo apt-get install -y postgresql-client-19
```

The programs are then in `/usr/lib/postgresql/19/bin`. `/usr/bin/pg_dump` is a wrapper that may choose another installed version, so point DeskDB at the real programs in `/etc/deskdb/deskdb.env`:

```sh
DESKDB_PG_DUMP=/usr/lib/postgresql/19/bin/pg_dump
DESKDB_PG_RESTORE=/usr/lib/postgresql/19/bin/pg_restore
```

Without these two settings DeskDB looks for `pg_dump` and `pg_restore` in the `PATH` of the process. On other systems install the client of your PostgreSQL 19 distribution (Fedora and RHEL: `postgresql19`, the PGDG repository; Alpine: `postgresql19-client`; macOS: `brew install postgresql@19`) and set the two variables to the full paths. Check the result with `deskdb backup --output /tmp/test.tar.gz`.

```sh
tar -xzf deskdb_1.0.0_linux_amd64.tar.gz
sudo install -m 0755 deskdb /usr/local/bin/deskdb
sudo install -d /etc/deskdb
sudo install -m 0640 deploy/systemd/deskdb.env.example /etc/deskdb/deskdb.env      # edit it
sudo install -m 0640 deploy/systemd/maintain.env.example /etc/deskdb/maintain.env  # the owner URL
sudo install -m 0644 deploy/systemd/deskdb.service deploy/systemd/deskdb-maintain.service /etc/systemd/system/
sudo systemctl daemon-reload && sudo systemctl enable --now deskdb-maintain deskdb
sudo journalctl -u deskdb | grep 'no admin account'   # the setup token
```

The unit runs as a transient user (`DynamicUser=yes`) with `ProtectSystem=strict`, `NoNewPrivileges=yes`, a private `/tmp`, a system-call filter and no capabilities; its only writable place is the state directory `/var/lib/deskdb`. `deskdb-maintain.service` is the same with the owner role's URL from `/etc/deskdb/maintain.env`: it runs `deskdb migrate` before each start and then `deskdb maintain`; `deskdb.service` starts after it and serves without that URL. Both units use the user name `deskdb`, so they share the dynamic user and the state directory. Settings live in `/etc/deskdb/deskdb.env` (both units) and `/etc/deskdb/maintain.env` (the maintenance unit only), which hold secrets, so keep them root-only.

## Build from source

You need Go 1.27, Node 26 with pnpm, and PostgreSQL 18 or later. To run backups or the backup tests you also need `pg_dump` and `pg_restore` of the server's major version or newer (see [Binary and systemd](#binary-and-systemd)); the tests that need them skip when the programs are missing.

```sh
sh deploy/scripts/prepare-web.sh         # build the web app and embed it
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o deskdb ./cmd/deskdb
docker build -f deploy/Dockerfile -t deskdb:dev .                 # app image
docker build -f deploy/Dockerfile --target aio -t deskdb-aio:dev .  # all-in-one image
```

## Commands

`deskdb serve`, `maintain`, `migrate`, `setup`, `healthcheck`, `config` (`config --postgres` prints PostgreSQL settings for the profile), `secret-key`, `backup`, `restore`, `loglevel`, `doctor`, `openapi`, `version`. Serving and migrating are separate; the all-in-one image and the systemd maintenance unit run `migrate` for you at every start. `deskdb config` prints the effective configuration with secrets masked.

## Releasing (maintainers)

Push a tag such as `v1.0.0`. `.github/workflows/release.yml` runs a vulnerability scan, builds the binaries with GoReleaser (`.goreleaser.yaml`), builds and pushes both images for amd64, arm64 and armv7, adds SBOMs, provenance and cosign signatures, and publishes the release when everything succeeded. The release text is `docs/releases/<tag>.md` (for example `docs/releases/v0.0.2.md`) when that file exists in the tagged commit, followed by the verification steps; without it GoReleaser lists the commits since the previous tag. A release is a draft until the last job, so it never appears half-finished. The web app is built in its own job with a read-only token and no signing identity, and handed to the GoReleaser job as an artifact, so no front-end tooling runs where the release is signed. GoReleaser, `govulncheck` and `go-licenses` are pinned to exact versions, and the base images in `deploy/Dockerfile` by `@sha256` digest; Dependabot (`.github/dependabot.yml`) proposes updates. To run GoReleaser locally, run `sh deploy/scripts/prepare-web.sh` first. Pull requests build both images without pushing, check the 40 MB compressed budget for the main image and smoke-test the all-in-one image (`deploy/scripts/`).
