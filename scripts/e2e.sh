#!/bin/sh
# Builds the single binary with the embedded web app, starts it against the
# test database, and runs the Playwright end-to-end tests.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
. "${ROOT}/scripts/env.sh"
cd "$ROOT"

E2E_ADDR="${DATENBANK_E2E_ADDR:-127.0.0.1:8097}"
export DATENBANK_ENV="development"
export DATENBANK_ADDR="${E2E_ADDR}"
export DATENBANK_PUBLIC_ORIGIN="http://${E2E_ADDR}"
export DATENBANK_DATABASE_URL="${DATENBANK_TEST_DATABASE_URL}"
export E2E_BASE_URL="${DATENBANK_PUBLIC_ORIGIN}"

make db-test
make build

./bin/datenbank migrate

SERVER_PID=""
cleanup() {
  trap '' INT TERM EXIT
  [ -n "$SERVER_PID" ] && kill "$SERVER_PID" 2>/dev/null || true
  wait 2>/dev/null || true
}
trap cleanup INT TERM EXIT

./bin/datenbank serve &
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

pnpm e2e
