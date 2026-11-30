#!/bin/sh
# Development mode: builds the server, applies migrations, then runs the API
# and the Vite dev server together. Restart it to pick up Go changes.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
. "${ROOT}/scripts/env.sh"
cd "$ROOT"

if ! docker ps -q --filter 'name=^datenbank-postgres$' | grep -q .; then
  echo "PostgreSQL is not running; run \`make db-up\` first" >&2
  exit 1
fi

mkdir -p bin
go build -o bin/datenbank ./cmd/datenbank

API_PID=""
WEB_PID=""

shutdown() {
  trap '' INT TERM EXIT
  [ -n "$WEB_PID" ] && kill "$WEB_PID" 2>/dev/null
  [ -n "$API_PID" ] && kill "$API_PID" 2>/dev/null
  wait 2>/dev/null
  exit 0
}
trap shutdown INT TERM EXIT

( ./bin/datenbank migrate && exec ./bin/datenbank serve ) &
API_PID=$!

pnpm --filter @datenbank/web dev &
WEB_PID=$!

echo
echo "  Web app  http://localhost:5173"
echo "  API      http://${DATENBANK_ADDR}/api"
echo

wait
