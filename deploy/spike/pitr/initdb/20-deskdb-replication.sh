#!/bin/sh
# Spike of the init script that the product would add to deploy/postgres-init (M5-S12): the role
# that takes base backups, and the pg_hba.conf line that lets it connect from the app container.
# Runs once, on the first start, as the bootstrap superuser, like 10-deskdb-roles.sh.
set -eu
: "${DESKDB_REPLICATION_PASSWORD:?set DESKDB_REPLICATION_PASSWORD}"

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
	-v repl_pw="$DESKDB_REPLICATION_PASSWORD" <<'SQL'
SELECT 'CREATE ROLE deskdb_replication LOGIN REPLICATION' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_replication') \gexec
-- Only what a base backup needs: REPLICATION, no superuser, no membership in DeskDB's roles, no
-- object of its own. Three connections: pg_basebackup -X stream uses two.
ALTER ROLE deskdb_replication LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT CONNECTION LIMIT 3 PASSWORD :'repl_pw';
-- "Ship what is there now" (before a base backup, at shutdown, in tests) switches the WAL file.
GRANT EXECUTE ON FUNCTION pg_catalog.pg_switch_wal() TO deskdb_replication;
SQL

# The official image's pg_hba.conf allows replication only from the container itself
# (127.0.0.1, ::1, the socket); `host all all all` does not cover replication. Allow this one
# role, with a password, from the networks the container is attached to (the compose network).
hba="$PGDATA/pg_hba.conf"
if ! grep -q '^host[[:space:]]\+replication[[:space:]]\+deskdb_replication' "$hba"; then
	printf '\n# DeskDB base backups (pg_basebackup from the app container)\nhost replication deskdb_replication samenet scram-sha-256\n' >>"$hba"
fi
