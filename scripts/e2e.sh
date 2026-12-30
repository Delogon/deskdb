#!/bin/sh
# Builds the single binary with the embedded web app, starts it against a fresh
# test database, extracts the first-run setup token printed by the server, and
# runs the Playwright end-to-end tests.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
. "${ROOT}/scripts/env.sh"
cd "$ROOT"

E2E_ADDR="${DESKDB_E2E_ADDR:-127.0.0.1:8097}"
# The server refuses any DESKDB_ setting it does not know, so this one must
# not reach it.
unset DESKDB_E2E_ADDR
export DESKDB_ENV="development"
export DESKDB_ADDR="${E2E_ADDR}"
export DESKDB_LOG_FORMAT="text"
# Browsers take a domain, not an IP address, as the relying party of a
# passkey, so the browser reaches the server by the name localhost.
export DESKDB_PUBLIC_ORIGIN="http://localhost:${E2E_ADDR##*:}"
export DESKDB_DATABASE_URL="${DESKDB_TEST_DATABASE_URL}"
export E2E_BASE_URL="${DESKDB_PUBLIC_ORIGIN}"

# The team flow signs in a member through single sign-on, which needs an
# identity provider. internal/testutil/e2eidp serves the test provider of the
# Go tests and signs in the member named here.
IDP_ADDR="${DESKDB_E2E_IDP_ADDR:-127.0.0.1:8098}"
unset DESKDB_E2E_IDP_ADDR
export E2E_IDP_EMAIL="grace@example.org"
export E2E_IDP_NAME="Grace Hopper"
export DESKDB_OIDC_ISSUER="http://${IDP_ADDR}"
export DESKDB_OIDC_CLIENT_ID="deskdb-test"
export DESKDB_OIDC_CLIENT_SECRET="test-secret"
export DESKDB_OIDC_NAME="Test IdP"
# Authenticator apps need a secret key to store their seeds with. This one is
# for the throwaway test database only.
export DESKDB_SECRET_KEY="e2e00e2e00e2e00e2e00e2e00e2e00e2e00e2e00e2e00e2e00e2e00e2e00e2e0"
# The automation flow calls a receiver the test starts on the loopback
# address, which the outbound guard refuses unless it is allowed.
export DESKDB_OUTBOUND_ALLOWED_NETWORKS="127.0.0.0/8"
export E2E_RECEIVER_PORT="${DESKDB_E2E_RECEIVER_PORT:-8099}"
unset DESKDB_E2E_RECEIVER_PORT

if [ -z "${CI:-}" ] && [ -z "${E2E_SKIP_DB_SETUP:-}" ]; then
  make db-up
  PG_CONTAINER="${PG_CONTAINER:-deskdb-postgres}"
  TEST_DB="${PG_DATABASE}_test"
  docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -qc \
    "DROP DATABASE IF EXISTS \"${TEST_DB}\" WITH (FORCE)"
  docker exec "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -qc \
    "CREATE DATABASE \"${TEST_DB}\""
fi

# A second mode for the tests of Postgres access (web/e2e/pg-access.spec.ts),
# which need the separate roles and `deskdb maintain`.
E2E_PG_OWNER_URL=""
if [ -n "${E2E_PGCONN:-}" ]; then
  . "${ROOT}/scripts/e2e-pgconn.sh"
fi

if [ -z "${E2E_SKIP_BUILD:-}" ]; then
  make build
fi

go build -o ./bin/e2eidp ./internal/testutil/e2eidp
if [ -n "$E2E_PG_OWNER_URL" ]; then
  DESKDB_OWNER_DATABASE_URL="$E2E_PG_OWNER_URL" ./bin/deskdb migrate --yes --no-backup
else
  ./bin/deskdb migrate --yes --no-backup
fi

SERVER_LOG="$(mktemp "${TMPDIR:-/tmp}/deskdb-e2e-server.XXXXXX")"
SERVER_PID=""
IDP_PID=""
MAINTAIN_PID=""
cleanup() {
  status=$?
  trap '' INT TERM EXIT
  [ -n "$SERVER_PID" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "$IDP_PID" ] && kill "$IDP_PID" 2>/dev/null || true
  [ -n "$MAINTAIN_PID" ] && kill "$MAINTAIN_PID" 2>/dev/null || true
  wait 2>/dev/null || true
  if [ "$status" -ne 0 ] && [ -f "$SERVER_LOG" ]; then
    echo "--- deskdb server log ---" >&2
    cat "$SERVER_LOG" >&2
  fi
  rm -f "$SERVER_LOG"
  exit "$status"
}
trap cleanup INT TERM EXIT

./bin/e2eidp -addr "$IDP_ADDR" -email "$E2E_IDP_EMAIL" -name "$E2E_IDP_NAME" \
  -redirect "${DESKDB_PUBLIC_ORIGIN}/api/v1/auth/sso/oidc/callback" >/dev/null 2>&1 &
IDP_PID=$!

./bin/deskdb serve >"$SERVER_LOG" 2>&1 &
SERVER_PID=$!

i=0
until ./bin/deskdb healthcheck >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -gt 30 ]; then
    echo "DeskDB server did not become healthy in time" >&2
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

if [ -n "$E2E_PG_OWNER_URL" ]; then
  # Its messages go to the server's log, which is shown when the run fails.
  DESKDB_OWNER_DATABASE_URL="$E2E_PG_OWNER_URL" ./bin/deskdb maintain >>"$SERVER_LOG" 2>&1 &
  MAINTAIN_PID=$!
fi

export E2E_SETUP_TOKEN="$SETUP_TOKEN"
pnpm e2e "$@"
