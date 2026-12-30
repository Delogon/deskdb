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

# The rights on functions are per database: they must be changed in DeskDB's.
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
ALTER ROLE deskdb_owner CREATEROLE;
GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO deskdb_owner;
-- Each login gets a limit on the disk its queries may use for temporary files.
GRANT SET ON PARAMETER temp_file_limit TO deskdb_owner;
-- The check reads the rules of pg_hba.conf for the setup scorecard. Read-only.
GRANT SELECT ON pg_catalog.pg_hba_file_rules TO deskdb_owner;
GRANT EXECUTE ON FUNCTION pg_catalog.pg_hba_file_rules() TO deskdb_owner;
-- By default every role may store large objects.
REVOKE EXECUTE ON FUNCTION lo_creat(integer), lo_create(oid), lo_from_bytea(oid, bytea),
	lo_put(oid, bigint, bytea), lowrite(integer, bytea) FROM PUBLIC;
-- And write messages into the WAL. The arguments differ between PostgreSQL versions.
DO $$ DECLARE f regprocedure; BEGIN
	FOR f IN SELECT oid FROM pg_proc WHERE proname = 'pg_logical_emit_message' AND pronamespace = 'pg_catalog'::regnamespace LOOP
		EXECUTE format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', f);
	END LOOP;
END $$;
SQL
