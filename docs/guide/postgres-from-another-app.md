# Use DeskDB's PostgreSQL from another app

DeskDB runs on PostgreSQL, and another program can use that server too. There are two ways:

| You want to | Use | The program can |
|---|---|---|
| Show the data of a base in a dashboard or report, for example with Grafana or Metabase | A **read connection** | Read what you may read in that base. It writes nothing. |
| Run a program that keeps its own data and makes its own tables | An **app database** | Do what it likes in a database of its own. It sees nothing of DeskDB. |

## Before you start

An admin does this once. [PostgreSQL for other programs](../POSTGRES.md) has the steps for each kind of install.

1. **Switch the logins on:** **Administration → App databases**, card **Postgres endpoint**.
2. **Open the network port.** Without this step PostgreSQL is not reachable from other machines.
3. **Set the host name** on the same card. The connection strings show it.

Then keep three things at hand, which DeskDB shows when you make a connection:

- the **connection string**. It holds the password, which is shown only once,
- the **CA certificate**. Save it as `deskdb-ca.crt`,
- the host, port, database and user, which are the parts of the connection string:
  `postgresql://USER:PASSWORD@HOST:PORT/DATABASE?sslmode=verify-full`

DeskDB accepts TLS 1.3 only, and by default only the hybrid post-quantum key exchange `X25519MLKEM768`. Many programs cannot do that yet. If a program fails with a TLS handshake error, an admin sets `DESKDB_PG_SSL_GROUPS=X25519MLKEM768:X25519` ([what is accepted](../POSTGRES.md#what-is-accepted-over-the-port)).

In the examples, replace `db.example.org`, the user, the database and the password with yours.

## Show a base in Grafana or Metabase

### Make the read connection

Open the base and choose **Postgres access** in its header (or under **Base actions**). Give the connection a name, such as `Grafana`, and create it. You may have to confirm your sign-in first.

The connection has one **view** for each table you may read. The view has the name of the table, and its columns have the names of the fields. **What it can see** lists them. Hidden fields, personal data (unless a workspace owner included it), formulas, lookups and rollups are not there ([details](../POSTGRES.md#what-it-shows)).

Try it with `psql` first:

```sh
psql "host=db.example.org port=5432 dbname=deskdb user=deskdb_c_xxxxxxxxxxxx sslmode=verify-full sslrootcert=deskdb-ca.crt"
```

`psql` asks for the password. `\dv` lists the views. Names with capital letters or spaces need double quotes. For a table `Orders` with the fields `Amount`, `Payment` (a single select) and `Ordered on`:

```sql
SELECT "Payment", count(*) AS orders, sum("Amount") AS amount
FROM "Orders"
GROUP BY "Payment"
ORDER BY "Payment";
```

A single select is the name of its option.

### Grafana

Add a data source of the type **PostgreSQL**:

| Grafana field | Value |
|---|---|
| Host URL | `db.example.org:5432` |
| Database name | the database of the connection string |
| Username, Password | from the connection string |
| TLS/SSL Mode | `verify-full` |
| TLS/SSL Method | **Certificate content**, with the text of `deskdb-ca.crt` as the root certificate |
| Max open connections | `3` |

A read connection allows 3 sessions at once unless your admin changed that, so keep Grafana's pool at that size. Write panel queries in SQL (**Code** mode), for example:

```sql
SELECT "Ordered on" AS "time", sum("Amount") AS amount
FROM "Orders"
WHERE $__timeFilter("Ordered on")
GROUP BY 1
ORDER BY 1;
```

### Metabase

Add a database of the type **PostgreSQL** with the host, port, database name, user and password of the connection string. Turn on **Use a secure connection (SSL)**, choose the SSL mode `verify-full` and give it `deskdb-ca.crt` as the server root certificate.

Metabase opens more sessions than a read connection allows by default. Set `MB_JDBC_DATA_WAREHOUSE_MAX_CONNECTION_POOL_SIZE=3` for Metabase.

### What to expect

- A statement is stopped after 15 seconds (5 seconds on the `pi` profile). Keep questions small, or let the tool cache results.
- When a table, a field or your rights change, the views are built again. A query in that moment fails with a message that starts `DeskDB:` and says that the views are being built again. Run it again.
- The connection ends when you revoke it, when it expires, or when you lose access to the base.
- Everybody who can use the dashboard sees what **you** see through this connection. Make it with an account that sees only what the dashboard may show.

## Give an app its own database

For a program with its own tables, migrations or ORM, an instance admin opens **Administration → App databases**, enters a name such as `shop` and chooses **Create database**. DeskDB makes the database `app_shop` and a user that owns it, and shows the connection string once.

Keep the connection string where the program keeps its secrets, usually in an environment variable:

```sh
export DATABASE_URL='postgresql://deskdb_a_xxxxxxxxxx:PASSWORD@db.example.org:5432/app_shop?sslmode=verify-full&sslrootcert=deskdb-ca.crt'
```

### Migrations

Your migration tool connects with that string and makes its tables. With plain SQL files and `psql`:

```sh
cat > 001_items.sql <<'SQL'
CREATE TABLE IF NOT EXISTS items (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  name text NOT NULL,
  added_at timestamptz NOT NULL DEFAULT now()
);
SQL
psql "$DATABASE_URL" -v ON_ERROR_STOP=1 --single-transaction -f 001_items.sql
```

### Python (psycopg)

```python
import os

import psycopg

with psycopg.connect(os.environ["DATABASE_URL"]) as conn:
    conn.execute("INSERT INTO items (name) VALUES (%s)", ("from Python",))
    print(conn.execute("SELECT count(*) FROM items").fetchone()[0])
```

### Node (pg)

```js
import pg from 'pg'

const client = new pg.Client({ connectionString: process.env.DATABASE_URL })
await client.connect()
await client.query('INSERT INTO items (name) VALUES ($1)', ['from Node'])
console.log((await client.query('SELECT count(*) FROM items')).rows[0].count)
await client.end()
```

### What the app can and cannot do

- It can create schemas, tables, functions and the **trusted extensions** that the App databases page lists, such as `pgcrypto` and `citext`.
- It cannot create roles or databases. A tool that wants a second database, for tests or as a "shadow" database for migrations, needs another app database or a server of its own.
- It may have 10 sessions at once unless your admin changed that. Set the pool of the program no larger.
- A size limit is advisory. Far above it, the database stops taking writes ([app databases](../POSTGRES.md#app-databases)).
- Building an index or sorting a large table may use temporary files of 4 GB or more for each session, depending on the size limit ([temporary files](../POSTGRES.md#app-databases)).
- `ALTER DATABASE … CONNECTION LIMIT`, `ALLOW_CONNECTIONS` and `IS_TEMPLATE` do not last: DeskDB sets them back, because backups need to get in.
- It is in DeskDB's backups. An admin can [restore it alone](../BACKUP.md#restore-one).

## When it does not connect

| What you see | What to check |
|---|---|
| Connection refused, or a timeout | The port is not open or not published, or a firewall is in the way. |
| `no pg_hba.conf entry` or `rejects connection` | The connection is not encrypted, the database does not belong to the user, or the login is not listed yet. Wait a few seconds after making it. |
| `password authentication failed` | The password is wrong, the connection expired, or a new password was set. |
| A TLS handshake error | The program lacks the key exchange above. |
| `certificate verify failed` | Use the CA certificate of this server, and a host name that is in its certificate (`DESKDB_PG_TLS_HOSTS`). |
| `too many connections for role` | Make the program's pool smaller. |
| `temporary file size exceeds temp_file_limit` | For an app database, ask the admin for a larger size limit, then connect again. A read connection has 64 MB: ask for less data at once. |
