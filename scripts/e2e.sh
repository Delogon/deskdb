#!/bin/sh
# Builds the single binary with the embedded web app, starts it against a fresh
# test database, extracts the first-run setup token printed by the server, and
# runs the Playwright end-to-end tests.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
. "${ROOT}/scripts/env.sh"
cd "$ROOT"

E2E_ADDR="${DATENBANK_E2E_ADDR:-127.0.0.1:8097}"
export DATENBANK_ENV="development"
export DATENBANK_ADDR="${E2E_ADDR}"
export DATENBANK_LOG_FORMAT="text"
export DATENBANK_PUBLIC_ORIGIN="http://${E2E_ADDR}"
export DATENBANK_DATABASE_URL="${DATENBANK_TEST_DATABASE_URL}"
export E2E_BASE_URL="${DATENBANK_PUBLIC_ORIGIN}"

if [ -z "${CI:-}" ] && [ -z "${E2E_SKIP_DB_SETUP:-}" ]; then
  make db-up
  PG_CONTAINER="${PG_CONTAINER:-datenbank-postgres}"
  TEST_DB="${PG_DATABASE}_test"
  docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -qc \
    "DROP DATABASE IF EXISTS \"${TEST_DB}\" WITH (FORCE)"
  docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -qc \
    "CREATE DATABASE \"${TEST_DB}\""
fi

if [ -z "${E2E_SKIP_BUILD:-}" ]; then
  make build
fi

./bin/datenbank migrate

SERVER_LOG="$(mktemp "${TMPDIR:-/tmp}/datenbank-e2e-server.XXXXXX.log")"
SERVER_PID=""
cleanup() {
  status=$?
  trap '' INT TERM EXIT
  [ -n "$SERVER_PID" ] && kill "$SERVER_PID" 2>/dev/null || true
  wait 2>/dev/null || true
  if [ "$status" -ne 0 ] && [ -f "$SERVER_LOG" ]; then
    echo "--- datenbank server log ---" >&2
    cat "$SERVER_LOG" >&2
  fi
  rm -f "$SERVER_LOG"
  exit "$status"
}
trap cleanup INT TERM EXIT

./bin/datenbank serve >"$SERVER_LOG" 2>&1 &
SERVER_PID=$!

i=0
until ./bin/datenbank healthcheck >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -gt 30 ]; then
    echo "Datenbank server did not become healthy in time" >&2
    exit 1
  fi
  sleep 1
done

SETUP_TOKEN=""
i=0
while [ "$i" -lt 20 ]; do
  SETUP_TOKEN="$(sed -n 's/.*token=\([^[:space:]]*\).*/\1/p' "$SERVER_LOG" | head -n 1)"
  if [ -n "$SETUP_TOKEN" ]; then
    break
  fi
  i=$((i + 1))
  sleep 0.5
done

if [ -z "$SETUP_TOKEN" ]; then
  echo "Could not find first-run setup token in server log" >&2
  exit 1
fi

export E2E_SETUP_TOKEN="$SETUP_TOKEN"
pnpm e2e
