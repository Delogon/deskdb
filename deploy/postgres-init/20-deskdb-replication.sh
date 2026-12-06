#!/bin/sh
# Creates the role that takes the base backups of point-in-time recovery (M5-S12, docs/PITR.md),
# on the first start of the PostgreSQL container, as the bootstrap superuser, like
# 10-deskdb-roles.sh. It also lets deskdb_app read the server's settings (pg_read_all_settings),
# so that the disk guard can watch PostgreSQL's volume.
#
# An existing install runs it once by hand (docs/UPGRADING.md), after setting
# DESKDB_REPLICATION_PASSWORD:
#   docker compose -f deploy/compose.yml up -d postgres
#   docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/20-deskdb-replication.sh
# Safe to run again: it sets the password and changes nothing else.
set -eu

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
GRANT pg_read_all_settings TO deskdb_app;
SQL

if [ -z "${DESKDB_REPLICATION_PASSWORD:-}" ]; then
	echo "20-deskdb-replication: DESKDB_REPLICATION_PASSWORD is not set; no base backups until it is (docs/PITR.md)" >&2
	exit 0
fi

# The password goes in as a psql variable, quoted by psql (:'name'), never spliced into the text.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
	-v repl_pw="$DESKDB_REPLICATION_PASSWORD" <<'SQL'
SELECT 'CREATE ROLE deskdb_replication LOGIN REPLICATION' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_replication') \gexec
-- Only what a base backup needs: REPLICATION, no superuser, no membership in DeskDB's roles, no
-- object of its own. Three connections: pg_basebackup --wal-method=stream uses two.
ALTER ROLE deskdb_replication LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT CONNECTION LIMIT 3 PASSWORD :'repl_pw';
SQL
