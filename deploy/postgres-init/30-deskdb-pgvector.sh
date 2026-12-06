#!/bin/sh
# Creates the extension pgvector (search by meaning, M7-D06, docs/OPERATIONS.md "PostgreSQL
# extensions") in the schema deskdb_ext, on the first start of the PostgreSQL container, as the
# bootstrap superuser, like 10-deskdb-roles.sh. pgvector is not a trusted extension: DeskDB's owner
# role may not create it, so with the upstream pgvector image (pgvector/pgvector) this script, or the
# SQL line that the admin panel's Extensions page shows, is the one step that makes it available.
# (The image of the `postgres-pgvector` target in deploy/Dockerfile marks it trusted, and DeskDB
# creates it by itself.)
#
# Nothing happens, and nothing fails, when the server has no pgvector files (the official image):
# DeskDB works without it, only search by meaning stays off.
#
# An existing install runs it once by hand, after switching the image:
#   docker compose -f deploy/compose.yml up -d postgres
#   docker compose -f deploy/compose.yml exec postgres sh /docker-entrypoint-initdb.d/30-deskdb-pgvector.sh
# Safe to run again; it changes nothing that exists. After a pgvector upgrade run it with
# DESKDB_PGVECTOR_UPDATE=1 to also run ALTER EXTENSION vector UPDATE.
set -eu

has=$(psql -X -At --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" \
	-c "SELECT count(*) FROM pg_available_extensions WHERE name = 'vector'")
if [ "$has" != 1 ]; then
	echo "30-deskdb-pgvector: this PostgreSQL has no pgvector; skipping (search by meaning stays off)" >&2
	exit 0
fi

psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
CREATE SCHEMA IF NOT EXISTS deskdb_ext;
CREATE EXTENSION IF NOT EXISTS vector SCHEMA deskdb_ext;
-- The application role only uses the extension; DeskDB's maintenance process (the owner role)
-- repeats this grant when the role exists later.
SELECT 'GRANT USAGE ON SCHEMA deskdb_ext TO deskdb_app' WHERE EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_app') \gexec
SQL

if [ "${DESKDB_PGVECTOR_UPDATE:-}" = 1 ]; then
	psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" -c "ALTER EXTENSION vector UPDATE"
fi
