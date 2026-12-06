#!/bin/sh
# Starts the server with DESKDB_PROFILE=pi and fails when its idle resident
# memory is over the 49 MB budget of docs/PROFILES.md (#81).
#
# Needs a built binary (make build) and DESKDB_TEST_DATABASE_URL pointing at a
# database the server may migrate. The budget can be overridden with
# IDLE_RSS_BUDGET_KB for experiments.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

bin="${1:-bin/deskdb}"
budget_kb="${IDLE_RSS_BUDGET_KB:-50176}"
addr="${DESKDB_IDLE_ADDR:-127.0.0.1:8096}"
: "${DESKDB_TEST_DATABASE_URL:?set DESKDB_TEST_DATABASE_URL}"

# The server refuses DESKDB_ settings it does not know; pass only its own.
export DESKDB_ENV="development"
export DESKDB_PROFILE="pi"
export DESKDB_ADDR="$addr"
export DESKDB_PUBLIC_ORIGIN="http://localhost:${addr##*:}"
export DESKDB_DATABASE_URL="$DESKDB_TEST_DATABASE_URL"
export DESKDB_LOG_FORMAT="text"
unset DESKDB_IDLE_ADDR DESKDB_TEST_DATABASE_URL

"$bin" migrate --yes --no-backup >/dev/null

log="$(mktemp "${TMPDIR:-/tmp}/deskdb-idle.XXXXXX")"
"$bin" serve >"$log" 2>&1 &
pid=$!
cleanup() {
  kill "$pid" 2>/dev/null || true
  wait "$pid" 2>/dev/null || true
  rm -f "$log"
}
trap cleanup EXIT

i=0
until "$bin" healthcheck >/dev/null 2>&1; do
  i=$((i + 1))
  if [ "$i" -gt 30 ]; then
    echo "server did not become healthy" >&2
    cat "$log" >&2
    exit 1
  fi
  sleep 1
done

# Let start-up allocations settle and the garbage collector run, then take the
# highest of a few samples.
sleep 10
peak=0
for _ in 1 2 3 4 5; do
  rss=$(awk '/^VmRSS:/ {print $2}' "/proc/$pid/status")
  [ "$rss" -gt "$peak" ] && peak="$rss"
  sleep 1
done

echo "idle resident memory, profile pi: ${peak} kB (budget ${budget_kb} kB)"
if [ "$peak" -gt "$budget_kb" ]; then
  echo "idle resident memory is over the budget" >&2
  exit 1
fi
