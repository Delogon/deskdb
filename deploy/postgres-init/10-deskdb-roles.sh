#!/bin/sh
# Creates DeskDB's database roles on the first start of the PostgreSQL container (M5-S09,
# docs/INSTALL.md "Database roles"). The official image runs every script in
# /docker-entrypoint-initdb.d once, as the bootstrap superuser (POSTGRES_USER), against POSTGRES_DB.
# The superuser is used for nothing else: DeskDB connects as deskdb_app (`serve`) and
# deskdb_owner (`migrate`, `backup`, `restore`).
#
# Needs DESKDB_APP_PASSWORD and DESKDB_OWNER_PASSWORD in the environment of the postgres service.
# Safe to run again by hand (`docker compose exec postgres sh /docker-entrypoint-initdb.d/10-deskdb-roles.sh`):
# it sets the passwords and changes nothing else.
set -eu

: "${DESKDB_APP_PASSWORD:?set DESKDB_APP_PASSWORD}"
: "${DESKDB_OWNER_PASSWORD:?set DESKDB_OWNER_PASSWORD}"

# The passwords go in as psql variables, quoted by psql (:'name'), never spliced into the text.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
	-v app_pw="$DESKDB_APP_PASSWORD" -v owner_pw="$DESKDB_OWNER_PASSWORD" -v db="$POSTGRES_DB" <<'SQL'
SELECT 'CREATE ROLE deskdb_owner LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_owner') \gexec
SELECT 'CREATE ROLE deskdb_bases NOLOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_bases') \gexec
SELECT 'CREATE ROLE deskdb_app LOGIN' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_app') \gexec

ALTER ROLE deskdb_owner LOGIN CREATEDB NOSUPERUSER NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT PASSWORD :'owner_pw';
ALTER ROLE deskdb_bases NOLOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT;
ALTER ROLE deskdb_app LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS INHERIT PASSWORD :'app_pw';
GRANT deskdb_bases TO deskdb_owner;
GRANT deskdb_bases TO deskdb_app;
ALTER ROLE deskdb_owner SET search_path = deskdb, pg_catalog;
ALTER ROLE deskdb_bases SET search_path = deskdb, pg_catalog;
ALTER ROLE deskdb_app SET search_path = deskdb, pg_catalog;
-- M5-S12: the disk guard reads data_directory, which needs this read-only role.
GRANT pg_read_all_settings TO deskdb_app;

-- The database belongs to the owner. The grants (who may create what, the timeouts) are set by
-- migration 0047 when `deskdb migrate` runs as deskdb_owner.
ALTER DATABASE :"db" OWNER TO deskdb_owner;
SQL
