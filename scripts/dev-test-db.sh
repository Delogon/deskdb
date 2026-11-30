#!/bin/sh
# Creates the empty database that integration tests use, if it does not exist.
# Tests never touch the development database.
set -eu

. "$(dirname "$0")/env.sh"

PG_CONTAINER="${PG_CONTAINER:-datenbank-postgres}"
TEST_DB="${PG_DATABASE}_test"

if ! docker ps -q --filter "name=^${PG_CONTAINER}$" | grep -q .; then
  echo "PostgreSQL is not running; run \`make db-up\` first" >&2
  exit 1
fi

exists="$(docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -tAc \
  "SELECT 1 FROM pg_database WHERE datname = '${TEST_DB}'")"
if [ "$exists" = "1" ]; then
  echo "Test database ${TEST_DB} already exists"
else
  docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -qc \
    "CREATE DATABASE \"${TEST_DB}\""
  echo "Test database ${TEST_DB} created"
fi
