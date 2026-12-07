# Read-only SQL for agents

A workspace owner can open a base to read-only SQL. An AI agent that reaches the base with an API token can then
answer questions the other MCP tools cannot, such as joins across tables, window functions or grouping by an
expression, with the tool `deskdb_run_sql`. People never need this; the web app and the REST API do not run SQL.

SQL is off for every base until an owner opens it, and off on the whole instance until an administrator sets it up.

## Setting it up (administrators)

Statements run as a PostgreSQL login role of their own, `deskdb_sql`, never as the server's role. Without that role
and `DESKDB_SQL_DATABASE_URL`, SQL is unavailable: the base settings and `deskdb_describe_base` say so, and the
switch cannot be turned on.

- **The compose file** (`deploy/compose.yml`): set `DESKDB_SQL_PASSWORD` in `.env` before the first start of the
  `postgres` service; its init script creates the role, and the `deskdb` service gets the URL. For a cluster that
  already exists, run the init script again by hand
  (`docker compose exec postgres sh /docker-entrypoint-initdb.d/10-deskdb-roles.sh`). Without the password the URL
  has an empty password, which counts as not set.
- **The all-in-one image** creates the role on its first start and keeps the URL in `/data/roles.env`. An
  all-in-one install from before M6 has no superuser access any more, so it stays without SQL.
- **An install that was converted from a superuser** (`deskdb migrate` with a superuser URL, see
  [INSTALL.md](INSTALL.md#database-roles)) gets the role with a random password. The conversion prints
  `DESKDB_SQL_DATABASE_URL` once (or writes it to the credentials file). Set it for `deskdb serve`.
- **Otherwise**, a superuser or a role with `CREATEROLE` creates it once:

```sql
CREATE ROLE deskdb_sql LOGIN PASSWORD 'change-me-sql'
  NOSUPERUSER NOCREATEDB NOCREATEROLE NOINHERIT NOREPLICATION NOBYPASSRLS CONNECTION LIMIT 2;
ALTER ROLE deskdb_sql SET search_path = pg_catalog;
ALTER ROLE deskdb_sql SET default_transaction_read_only = 'on';
ALTER ROLE deskdb_sql SET statement_timeout = '15s';
ALTER ROLE deskdb_sql SET idle_in_transaction_session_timeout = '30s';
ALTER ROLE deskdb_sql SET temp_file_limit = '64MB';
ALTER ROLE deskdb_sql SET work_mem = '4MB';
```

  Then run `deskdb migrate` with `DESKDB_OWNER_DATABASE_URL`: it leaves the role `CONNECT` on the database and
  nothing else, and takes `TEMPORARY` on the database from `PUBLIC`. Set
  `DESKDB_SQL_DATABASE_URL=postgres://deskdb_sql:change-me-sql@host/deskdb` for `deskdb serve`. The URL must name the
  same database as `DESKDB_DATABASE_URL`, and follows the same TLS rules.

Do not grant the role anything else, and do not make it a member of a role. The server checks this (below).

## The self-check

At startup, every five minutes when SQL is used, and every time an owner opens a base, the server checks from
PostgreSQL's catalog that `deskdb_sql` can do nothing but read the SQL views. The check is positive: it looks at every
privilege the role has, so a grant made by a hosting provider or by hand is found too. It fails when the role:

- is missing, is a superuser or has `CREATEDB`, `CREATEROLE`, `INHERIT`, `REPLICATION` or `BYPASSRLS`, cannot log in,
  or has a connection limit other than 1 or 2;
- lacks one of the settings above, or has another value;
- is a member of any role (including `pg_read_all_data` and other predefined roles);
- may create objects or temporary tables in the database, or create objects in any schema;
- may use a schema other than `pg_catalog`, `information_schema` and the SQL view schemas;
- may read or change any table, view, sequence or foreign table outside the SQL views, or change a SQL view;
- could open connections as another role, because `dblink` or `postgres_fdw` is installed;
- could read `pg_stat_statements`, which shows the text of earlier statements;
- may call a `SECURITY DEFINER` function outside `pg_catalog`;
- could read every large object, because `lo_compat_privileges` is on.

While it fails, SQL is unavailable on the whole instance, `deskdb_run_sql` is not offered, and the scorecard row
"The SQL role can only read the SQL views" is failing and names the first failed check.

## Opening a base (workspace owners)

Open the base, choose **SQL for agents** in its header and open it. Only workspace owners see the button and may
switch it (`PUT /api/v1/bases/{baseId}/sql-access`, which also needs a recent sign-in). Both directions are in the
audit log (`base.sql_access_update`). Closing a base drops its views at once.

What an agent with a token for the base gets:

- **One view per table** in the schema `sql_<the base schema's suffix>`, named after the table as people see it.
  Names longer than 63 bytes are cut, and duplicates get ` (2)`, ` (3)` and so on. `deskdb_describe_base` lists the
  views, their columns and the schema.
- **Columns** `id`, `created_at` and `updated_at`, then one per field, named after the field:
  text, URL, e-mail and phone as `text`; numbers as numbers; rating, autonumber, checkbox, date and date with time as
  their PostgreSQL types; a single select as the option's name; a multiple select as an array of names in order;
  attachments as an array of file names; a collaborator and created by / last modified by as the user's id; a link
  as an array of the linked records' ids in order; a reference field of a time series as the id of the record it
  points at. A time-series table is one view like any other: its partitions, and the side tables of search by
  meaning, are not views and cannot be read.
- **Left out**: computed fields (formula, lookup and rollup), personal data unless the option below is on (fields and tables marked as personal
  data, see [PERMISSIONS.md](PERMISSIONS.md)), and links to a table that is not shown. `deskdb_describe_base` names
  each one left out and why, except a personal field the token's owner may not know of (as in the rest of the
  description): those are only counted (`personalLeftOut`). A workspace owner can choose "personal data in SQL" for a base (`personalData` in
  `PUT /api/v1/bases/{baseId}/sql-access`, off by default, audited): the views then hold personal fields in clear, and
  SQL is offered only to a token with the capability `personal` whose owner may see personal data.
- Records in the trash are not in the views, and renames, new fields and new tables show up before the next
  statement: the views are rebuilt when the base's tables or fields have changed.

SQL is **not** offered for a base, even when it is open, to a token whose owner is narrowed in it by table or field
rules: SQL cannot apply those rules. Such an agent uses `deskdb_query_records` and `deskdb_aggregate`.

## What an agent can still see

PostgreSQL lets every role read its system catalog. An agent with SQL on any base can therefore see, besides the views
of the bases it may use:

- the names of the SQL views and their columns, which are the names of tables and fields, of **other bases on the
  instance that are open to SQL** (it cannot read their rows);
- the names of DeskDB's own tables and of the storage tables of every base (`b_*` schemas, whose table and column
  names are generated ids), and approximate row counts of all of them (`reltuples` in `pg_class`);
- the names of roles and databases, and the server's version and settings that every role may read.

It cannot read a row of anything but the views of the base the statement runs for. Open a base only if these names
and counts are acceptable to show to the agent.

## How a statement runs

1. The server checks the token (read access to the base, not narrowed), that the base is open, and that the
   self-check passes.
2. It brings the base's views up to date.
3. It writes a lease: the process id of its single `deskdb_sql` connection and the base. The views return rows
   only while a lease for their base and that very connection exists, so a statement that names another base's views
   reads nothing, and no other session of `deskdb_sql` reads anything.
4. On that connection: a read-only transaction, a statement timeout of 5 seconds on the `pi` profile and 10 seconds
   otherwise, a lock timeout of 1 second, the base's view schema as the search path; then the agent's text, sent with
   the extended protocol, which refuses more than one statement.
5. At most 500 rows (or `max_rows`) and at most the MCP answer size are returned; the answer says where it was cut.
6. The transaction is rolled back and the session reset. After an error, a timeout or a cut, the connection is
   closed instead. The lease is removed in every case.

The server keeps one `deskdb_sql` connection: statements run one after another, and a statement that waits more than
5 seconds for it is answered "busy, try again".

Every statement that runs is in the audit log (`sql.statement`): its text cut at 2,000 characters, the base, the token,
rows, duration and outcome ([AUDIT.md](AUDIT.md)).

## Logging

DeskDB binds some values as statement parameters, among them the per-field keys behind pseudonym codes (a record query,
filter or summary that reads a pseudonym field passes that field's key) and, for every query, the values people
typed. PostgreSQL writes bind parameters to its log when `log_statement = all` or `log_min_duration_statement` is on
and `log_parameter_max_length` is not 0 (its default is unlimited). Whoever can read that log can then compute the
codes offline and reverse them by dictionary (e-mail addresses, phone numbers), and reads the personal values in
clear. A default install logs neither, but an operator who turns on statement logging should also run

```sql
ALTER SYSTEM SET log_parameter_max_length = 0;
ALTER SYSTEM SET log_parameter_max_length_on_error = 0;
SELECT pg_reload_conf();
```

The compose files and the all-in-one image start PostgreSQL with both settings at 0. With your own PostgreSQL server, set
them yourself.

## Tested attacks

`internal/integration/sql_attacks_test.go` runs each of these as the agent and checks that it fails or reads nothing:
writes and DDL, `COPY`, `CREATE TEMP`, `SELECT … INTO`; `SET ROLE`, `SET SESSION AUTHORIZATION`, `set_config('role', …)`,
`SET TRANSACTION READ WRITE` and the same inside `DO`; `query_to_xml` and other indirection; reading `deskdb.*`, base
tables, `pg_authid` and `pg_shadow`; another base's views without a lease, with a lease for another base, from a
second session of the role and with an expired lease; `pg_sleep`, huge cross joins and recursive queries; advisory
locks, `LISTEN` and `NOTIFY`, `pg_terminate_backend` of the server's own connections, `lo_import` and `pg_read_file`;
the query text of other sessions in `pg_stat_activity`; and two statements in one call.
`internal/integration/sql_access_test.go` grants the role something extra in several ways and checks the self-check
fails each time.
