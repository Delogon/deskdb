#!/usr/bin/env bash
# Runs every Go test with the race detector, fast: internal/integration, which
# waits on the database and the network far more than it computes, runs as
# several shards side by side (DESKDB_TEST_SHARD, internal/testutil), next to
# the other packages. Each shard has its own database. Prints the output of
# what failed and exits non-zero then.
#
# Usage: scripts/test-go.sh [shards]   (default 4; extra go test flags in GOTESTFLAGS)
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1

shards="${1:-4}"
out="$(mktemp -d "${TMPDIR:-/tmp}/deskdb-test-go.XXXXXX")"
trap 'rm -rf "$out"' EXIT

# Build the test binaries once, so that the parallel runs below do not all
# compile the same packages.
# shellcheck disable=SC2086 # GOTESTFLAGS is a list of flags
go test -race -count=1 ${GOTESTFLAGS:-} -run '^$' ./... >"$out/build.log" 2>&1 || {
  cat "$out/build.log"
  exit 1
}

pids=()
names=()
# shellcheck disable=SC2046,SC2086 # one argument per package; flags
go test -race -count=1 -timeout 30m ${GOTESTFLAGS:-} $(go list ./... | grep -v '/internal/integration$') \
  >"$out/packages.log" 2>&1 &
pids+=($!)
names+=(packages)
for i in $(seq 1 "$shards"); do
  # shellcheck disable=SC2086
  DESKDB_TEST_SHARD="$i/$shards" go test -race -count=1 -timeout 30m ${GOTESTFLAGS:-} ./internal/integration \
    >"$out/integration-$i.log" 2>&1 &
  pids+=($!)
  names+=("integration-$i")
done

status=0
for k in "${!pids[@]}"; do
  if wait "${pids[$k]}"; then
    echo "ok    ${names[$k]}"
  else
    status=1
    echo "FAIL  ${names[$k]}"
  fi
done
for k in "${!pids[@]}"; do
  log="$out/${names[$k]}.log"
  if grep -qE '^(FAIL|--- FAIL|panic:)' "$log"; then
    printf '\n--- %s ---\n' "${names[$k]}"
    grep -v -E '^(ok|\?) ' "$log"
  fi
done
exit "$status"
