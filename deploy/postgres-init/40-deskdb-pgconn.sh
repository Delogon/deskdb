#!/bin/sh
# Gives deskdb_owner what the database logins for other programs need (docs/POSTGRES.md): the
# right to create roles, and to reload PostgreSQL's configuration after `deskdb maintain` has
# written the include file of pg_hba.conf. Runs on the first start of the PostgreSQL container, as
# the bootstrap superuser, after 10-deskdb-roles.sh.
#
# An existing install runs it once by hand:
#   docker compose -f deploy/compose.yml up -d postgres
#   docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/40-deskdb-pgconn.sh
# Safe to run again.
set -eu

# The grant on the function is per database: it must be given in DeskDB's.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
ALTER ROLE deskdb_owner CREATEROLE;
GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO deskdb_owner;
SQL
