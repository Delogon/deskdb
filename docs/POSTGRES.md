# PostgreSQL for other programs

DeskDB runs on PostgreSQL, and other programs can use that server too. They sign in with **database logins** that DeskDB makes and owns:

- `deskdb_a_…`: the login of one app database (`app_…`). It reaches that database and nothing else.
- `deskdb_c_…`: a read connection to a base. It reaches DeskDB's own database, where it can read only its own views.

This page describes the **endpoint**: how a program reaches PostgreSQL over the network, and which connections are accepted. For step-by-step examples with Grafana, Metabase and your own program, see [Use DeskDB's PostgreSQL from another app](guide/postgres-from-another-app.md).

## In the web app

- **A base → Postgres access** (in the base's header, and under *Base actions*): your read connections, a new one, a new password, revoking, and what each one can see. A workspace owner sees every member's.
- **Administration → App databases**: the app databases, and the card **Postgres endpoint** with the switch `pgconn.enabled` and the host name that connection strings show. Each database can be switched off, restored from a backup or deleted there. One that is [missing on the server](BACKUP.md#restore-with-the-instance) can also be started empty.

A password is shown once, with the connection string, the CA certificate and examples for psql, `DATABASE_URL`, psycopg and node-postgres. While it shows, `Escape` does not close the dialog. **Switch off logins** on the admin page first asks, and says how many read connections and app databases it shuts out.

## App databases

An app database is a database of its own on DeskDB's PostgreSQL, for a program that wants its own tables, migrations or ORM. An instance admin makes and drops them under **Administration → App databases**, or with the API under `/api/v1/admin/app-databases`. The setting `pgconn.enabled` must be on, and the [logins](INSTALL.md#roles-for-postgres-connections) must be available.

You give a name (`shop`: lower-case letters, digits and `_`), and if you like a note and a size limit. DeskDB makes the database `app_shop` and the role `deskdb_a_…` that owns it, and shows the password and the connection string once. `pgconn.appdb_max` says how many there may be.

The login may create schemas, tables and functions in its database, and the **trusted extensions** of the server, which the list shows. It cannot create roles or databases, cannot connect to DeskDB's database or to another app database, and cannot create untrusted extensions such as `dblink` or `postgres_fdw`. pgvector is not trusted, so the login cannot create it.

A new database has `statement_timeout` 10 minutes, `lock_timeout` 1 minute and `idle_in_transaction_session_timeout` 5 minutes as its defaults. Its owner may change them.

**What the owner cannot keep.** A backup, a restore and the drop need to get into the database. So before each of them, and every five minutes, DeskDB takes back `ALLOW_CONNECTIONS false`, `CONNECTION LIMIT` and `IS_TEMPLATE true` on the database, and a `CONNECT` right that the owner took from itself. The number of sessions is limited at the login, by the admin. Rights in the database that its owner grants to other logins are taken back when such a login is removed.

**Temporary files.** Large sorts and `CREATE INDEX` write temporary files. One session may use as much as the size limit of the database allows, or as the database holds now if that is more: at least 4 GB, or 16 GB without a size limit, in doubling steps up to 1 TB. The owner cannot change it. If an index build fails with `temporary file size exceeds temp_file_limit`, raise the size limit; new sessions have the new value after some seconds. This needs the [right to set `temp_file_limit`](INSTALL.md#roles-for-postgres-connections); without it there is no limit of DeskDB's.

**The size limit is advisory.** PostgreSQL has no quota per database. Every five minutes DeskDB measures each database:

- above the limit, it raises the alert `pgconn.appdb_size`;
- above 110 % of it, it sets `default_transaction_read_only = on` for the database and ends its sessions, until the database is no larger than the limit or the limit is raised. To delete data meanwhile, run `SET default_transaction_read_only = off;` in one session.

The same happens to every app database when the [disk guard](OPERATIONS.md#disk-full) reaches its warning line, before DeskDB itself stops taking changes. These are defaults: a program that sets `default_transaction_read_only = off` itself can still write.

**The server is shared.** The login can use processor time, disk and the write-ahead log like any program on the server. It can also use the server's one [queue for NOTIFY](#the-queue-for-notify), which DeskDB watches.

**Dropping** takes two steps. Switching a database off stops the login and ends its sessions. The database is kept for 7 days, and you can restore it. Then DeskDB drops it. You can also drop it at once; you type its name for that. DeskDB writes a [last backup](BACKUP.md#the-last-backup-before-a-drop) first. While that fails, the database stays, and the page offers to delete it without one.

**Backups.** Every backup of DeskDB holds the app databases too, and one is backed up a last time before it is dropped. You can restore one alone. [BACKUP.md](BACKUP.md#app-databases) describes it. After a restore of DeskDB on another server the databases are back with it; set a new password for each login.

## How many connections

Each login has a limit of sessions: 3 for a read connection and 10 for an app database by default. A member can have ten read connections for each base. All limits together must fit into what `max_connections` leaves after DeskDB's own needs: the pools of the server and of `deskdb maintain`, three more sessions (server lock, read-only SQL, the dump of a backup) and the connections PostgreSQL reserves for superusers. Replication connections have their own limit (`max_wal_senders`) and are not counted. Making a connection, switching one on again or raising a limit that does not fit is refused, and the message has the numbers. Switched-off connections do not count.

The settings DeskDB suggests for the `pi` profile (`max_connections` 60) leave room for about 30 sessions, for example an app database and six read connections. For more, raise `max_connections`:

- **All-in-one:** `-e AIO_POSTGRES_ARGS="-c max_connections=100"`.
- **Compose:** add `-c max_connections=…` to the `command` of the `postgres` service.
- **Your own server:** set it in `postgresql.conf` and restart PostgreSQL.

## Monitoring

Every five minutes `deskdb maintain` notes which logins have a session ("last seen"). A session shorter than that can be missed. It also measures the app databases; **Admin > Table health** lists them with size, limit and growth, never their contents.

[Metrics](OPERATIONS.md#metrics): `deskdb_pg_connections_open` and `deskdb_app_database_bytes`.

The setup scorecard has four rows:

| Row | Fails or warns when |
|---|---|
| Postgres endpoint accepts only TLS 1.3 and SCRAM | `ssl` is off, `ssl_min_protocol_version` is not `TLSv1.3`, or a line of `pg_hba.conf` lets a login in without TLS or SCRAM. |
| Outside logins have only their own rights | The check of the logins found more than the design. |
| App databases are inside their size limits | One is above its limit, read-only, or was not measured lately. |
| Unused Postgres connections | One was not seen for 90 days. |

To check the lines of `pg_hba.conf`, `deskdb_owner` needs the right to read them. The all-in-one image and the compose init scripts grant it; [INSTALL.md](INSTALL.md#roles-for-postgres-connections) has the statements. Without it the row says "not checked". An existing compose install runs `40-deskdb-pgconn.sh` again, as [below](#what-deskdbs-owner-role-needs).

## The default: nothing is on the network

Without the settings below, the compose file keeps PostgreSQL on its internal network and the all-in-one image listens on a Unix socket only. Nothing changes until you turn the endpoint on.

## What is accepted over the port

- Database logins only. DeskDB's own roles (`deskdb_app`, `deskdb_owner`, `deskdb_replication`, `deskdb_sql`) and the superuser are refused.
- TLS 1.3 only. A connection without TLS is refused.
- A password, checked with SCRAM-SHA-256.
- Only the listed pairs: each app login on its own database, and the read connections on DeskDB's database.

PostgreSQL uses the key exchange group `X25519MLKEM768` (hybrid post-quantum) only. A program needs a TLS library that has it, such as OpenSSL 3.5 or newer. Many drivers do not have it yet. To accept them too, set `DESKDB_PG_SSL_GROUPS=X25519MLKEM768:X25519`. DeskDB's own connections still use the hybrid group.

A database login is still a password that reaches your server. Publish the port only where you need it, and prefer a VPN or a firewall rule to an open port on the internet.

## Turn it on: compose

```sh
export DESKDB_PG_TLS_HOSTS=db.example.org   # the name programs connect to
export DESKDB_POSTGRES_BIND=0.0.0.0         # leave unset to accept this machine only
docker compose -f deploy/compose.yml -f deploy/compose.postgres-port.yml up -d
```

| Variable | Default | Meaning |
|---|---|---|
| `DESKDB_POSTGRES_PORT` | `5432` | Port on the host. Connection strings show it. |
| `DESKDB_POSTGRES_BIND` | `127.0.0.1` | Address of the host that the port is bound to. |
| `DESKDB_PG_TLS_HOSTS` | `postgres` | Names and addresses for the certificate, comma-separated. `localhost` and `127.0.0.1` are added by the overlay. |

Use the same `-f` files in every later `docker compose` command. The overlay needs Docker Compose 2.24.4 or newer.

The overlay puts PostgreSQL on two networks of its own: an internal one for DeskDB, and one with the fixed subnet `172.30.97.0/28` that the published port arrives on. `pg_hba.conf` refuses DeskDB's roles on that subnet. If your host already uses it, change it in the overlay **and** in `deploy/postgres-conf/pg_hba.conf`. Do not publish the port with a `ports:` line of your own: without the second network, a connection through it looks like one from DeskDB.

With the overlay, your own containers reach PostgreSQL through the published port, not through the compose network. A port bound to `127.0.0.1` cannot be reached from a container.

## Turn it on: the all-in-one image

Set the port and publish it under the same number:

```sh
docker run … -e DESKDB_POSTGRES_PORT=5432 -p 127.0.0.1:5432:5432 ghcr.io/delogon/deskdb-aio
```

With `deploy/compose.aio.yml`, set `DESKDB_POSTGRES_PORT` in `.env` and uncomment the port line.

| Variable | Meaning |
|---|---|
| `DESKDB_POSTGRES_PORT` | Makes PostgreSQL listen on the network, on this port. |
| `DESKDB_PG_TLS_HOSTS` | More names for the certificate. `localhost`, `127.0.0.1` and the host of `DESKDB_PUBLIC_ORIGIN` are always in it. |
| `DESKDB_POSTGRES_TLS_CERT`, `DESKDB_POSTGRES_TLS_KEY` | Your own certificate chain and key, as files in the container (for example under `/data`). They are read at each start. |
| `DESKDB_PG_SSL_GROUPS` | As above. |

## Read connections

A member who can read a base can make a read connection to it, for a spreadsheet, a report or a notebook. It gets a name and, if wanted, an expiry. The answer has the connection string with the password. It is shown once. A member can have ten connections for each base.

Making one, and setting a new password, need a recent sign-in. An API token or an agent can do neither. A member sees and revokes their own connections. A workspace owner sees and revokes all of them, but cannot set a new password for someone else's.

### What it shows

The connection reads the views of its own schema, `c_…`, which is its search path. There is one view for each table the member can read, with the names and columns of [read-only SQL](SQL.md). `GET /api/v1/pg-connections/{id}/describe` lists the views, their columns, and what was left out and why.

- Fields and tables that a rule hides from the member are not there, and the description does not name them.
- Records in the trash, computed fields and links to tables that are not shown are not there.
- Personal data is not there. A workspace owner can include it in a connection of their own. It is shown only while that member may also see it in DeskDB.
- Nothing can be written.

### When something changes

| Change | What the connection sees |
|---|---|
| Something is taken away: a rule hides it, it is marked as personal data, it goes to the trash, the member gets another role | The next statement fails with `DeskDB: the base or your access to it has changed, and the views are being built again. Try again in a few seconds`. The new views follow after about one or two seconds. |
| The member leaves the workspace, or their account is closed | The next statement fails. The login is switched off and its sessions end after about one or two seconds. |
| The connection is revoked | The same. The role and its views are dropped. |
| It expires | The next statement fails, and PostgreSQL refuses the password. Open sessions end within about a minute. |
| Something is added or renamed | The old views work until the new ones are there, after about one or two seconds. |

Every view checks the state of its connection itself. So what was taken away is closed as soon as the change is saved, also when the maintenance process is busy or stopped. Two limits:

- A statement that is already running finishes. A transaction with `REPEATABLE READ` or `SERIALIZABLE` keeps what it saw at its start until DeskDB ends its session to build the views, which takes some seconds.
- When `deskdb maintain` does not run, nothing is built or switched off. The connection stays closed by its views until it runs again.

A base in the trash has no views. They come back with the base. A connection that was switched off does not come back by itself. Its member sets a new password. One that expired is made again.

When a workspace starts to require two factors, connections made in a session without them are switched off.

A program that keeps prepared statements can get PostgreSQL's error `cached plan must not change result type` once after a change. Connect again.

DeskDB ends a session that is in the way when it builds the views or changes a table, such as when a field is added. A change waits for the table for two seconds at a time, so that others can go on using it, and says after about 30 seconds that the table is in use. When `deskdb maintain` does not run, nobody ends the session, and such a change can fail. Keep transactions short.

A restore over a base, and a restore of the whole instance, build the views again. Before you restore the instance, close the programs that are connected: DeskDB is stopped then and cannot end their sessions, and an open transaction makes the restore wait.

### What a read connection can still do

- **See names in PostgreSQL's catalog.** Every role can read it. It holds the names of schemas, tables and columns, and the definitions of the views of other connections and of read-only SQL. These contain names of tables and fields of other bases and names of select options, but no records. Give connections only to people who may know these names.
- **Use the server.** Its settings limit time, memory and the number of sessions, but a login can lift some of them. DeskDB ends its transactions after five minutes.
- **Notify.** Every role may use `LISTEN` and `NOTIFY`, in their one [queue](#the-queue-for-notify) for the whole server.
- **Make large objects**, on a server where no superuser closed that. PostgreSQL lets every role call `lo_create`, `lo_from_bytea` and similar functions, and only a superuser can take that away. `deskdb migrate` with a superuser connection does it in DeskDB's database, and [INSTALL.md](INSTALL.md#roles-for-postgres-connections) has the statement for you to run. Without it, a login can store data, but it reads nothing more. The check every five minutes finds the object and switches the login off.
- **Write into the write-ahead log** with `pg_logical_emit_message`, on a server where no superuser closed that either. It leaves no object, so the check does not see it. The images take this function away; for your own PostgreSQL the statement is in [INSTALL.md](INSTALL.md#roles-for-postgres-connections).

## The queue for NOTIFY

PostgreSQL has one queue for `NOTIFY` for the whole server, and no right that closes it. Taking `pg_notify()` away does not help, because the statement `NOTIFY` does not need it. The queue keeps what a listening session has not read yet, and a session does not read while it is in a transaction. So a session that listens and keeps a transaction open, while another one notifies all the time, fills the queue. In a full queue, every transaction that notifies fails, and DeskDB's own changes do that. To keep writing, DeskDB leaves its own notifications out once the queue is a quarter full; events are then delivered up to five seconds later.

`deskdb maintain` reads every 15 seconds how full the queue is. From 10 % on it does this:

1. It ends the sessions of database logins that are notifying at that moment.
2. It ends the sessions of database logins with a transaction older than 15 seconds, one login after the other, until the queue is below 10 %. DeskDB cannot see which session listens, so this can end a long transaction that has nothing to do with it.
3. It raises the alert `pgconn.notify_queue`, which names the logins. The alert goes after an hour below 10 %.

The logins stay on. If one comes back with it, switch it off. Programs that use `LISTEN` should do it on a connection of their own, outside a transaction.

DeskDB ends only sessions of its database logins. If another program on the server holds the queue, the alert stays, and is critical. `SELECT pg_notification_queue_usage()` shows how full it is, from 0 to 1, and PostgreSQL's log names the process that holds it once the queue is half full.

## The certificate

A program should connect with `sslmode=verify-full`, which checks the certificate and the name. DeskDB makes its own certificate authority (CA), so give the program the CA certificate. The web app offers it for download where a password is shown and on the endpoint card (`GET /api/v1/postgres/ca`, for members of a workspace and admins). It reads the file that `DESKDB_POSTGRES_CA_FILE` names, which the compose overlay and the all-in-one image set; only the certificates in it are served. Without compose or the image you can also take it from the volume:

```sh
docker compose -f deploy/compose.yml exec postgres cat /pgtls/ca.crt > deskdb-ca.crt
docker exec <container> cat /data/pgtls/ca.crt > deskdb-ca.crt   # all-in-one
```

```sh
psql "host=db.example.org port=5432 dbname=app_shop user=deskdb_a_… sslmode=verify-full sslrootcert=deskdb-ca.crt"
```

With your own certificate (all-in-one), use the CA that signed it. DeskDB offers no download then, unless you set `DESKDB_POSTGRES_CA_FILE` to that CA's file.

## The rules and the include file

`pg_hba.conf` is read from the top, and the first matching line decides:

1. DeskDB's own roles, from the socket (all-in-one) or from the containers' network (compose).
2. `include_if_exists`: the file `pg_hba.d/pgconn.conf`, which `deskdb maintain` writes and then reloads.
3. `host all all all reject`.

The include file has one line per app database and one for the read connections:

```
hostssl app_shop deskdb_a_abcdefghij23 all scram-sha-256
hostssl deskdb /^deskdb_c_ all scram-sha-256
```

Do not edit it: it is written again. PostgreSQL keeps the old rules when a new file has an error, and says so in its log.

## What DeskDB's owner role needs

`deskdb_owner` needs `CREATEROLE`, to make the logins, and `EXECUTE` on `pg_reload_conf()`, to apply the include file.

- **All-in-one:** the image grants both itself.
- **Compose, new install:** the init scripts grant both.
- **Compose, existing install:** run this once:

  ```sh
  docker compose -f deploy/compose.yml up -d postgres
  docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/40-deskdb-pgconn.sh
  ```

## Binary, systemd and external PostgreSQL

DeskDB does not change the configuration of a server it did not set up. Do these steps yourself.

1. As a superuser, in DeskDB's database:

   ```sql
   ALTER ROLE deskdb_owner CREATEROLE;
   GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO deskdb_owner;
   ```

   [INSTALL.md](INSTALL.md#roles-for-postgres-connections) lists more statements that are optional: a limit on temporary files, the check of `pg_hba.conf`, and closing functions that write.

2. In `postgresql.conf`, then restart PostgreSQL:

   ```
   listen_addresses = '*'
   ssl = on
   ssl_cert_file = '/path/to/server.crt'
   ssl_key_file = '/path/to/server.key'
   ssl_min_protocol_version = 'TLSv1.3'
   ssl_groups = 'X25519MLKEM768'        # PostgreSQL 18 or newer
   ```

3. In `pg_hba.conf`, keep your lines for DeskDB's own roles limited to the addresses DeskDB connects from. After them add one line for each app database and one for the read connections, then reload:

   ```
   hostssl app_shop deskdb_a_abcdefghij23 all scram-sha-256
   hostssl deskdb   /^deskdb_c_           all scram-sha-256
   host    all      all                   all reject
   ```

   Backups and restores of app databases sign in with short-lived logins, `deskdb_t_…`. Let them in from the addresses DeskDB connects from (here `192.0.2.10`), above the `reject` line:

   ```
   hostssl all      /^deskdb_t_           192.0.2.10/32 scram-sha-256
   ```

   Lines after `reject` never match, so put it last. On a server that others use, keep their lines above it too. A new app database needs a new line.

`deskdb maintain` can write these lines itself when it runs on the PostgreSQL machine: add `include_if_exists /path/to/pgconn.conf` where the lines belong and set `DESKDB_PGCONN_HBA_FILE=/path/to/pgconn.conf` for it. It must be able to write that directory, and PostgreSQL must be able to read the file. The systemd unit of this repository may only write its own state directory.

A managed service may not offer `pg_hba.conf`, or may not give `CREATEROLE`. Then use the service's own access rules, or leave database logins off.
