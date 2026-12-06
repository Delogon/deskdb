#!/usr/bin/env bash
# Spike point (a), without a server: the archive_command contract of archive-wal.sh under the
# busybox of postgres:19-alpine (no-overwrite, fsync, partial files, PAUSED, cap), with an strace
# of the system calls. Usage: archive-semantics.sh
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

say "archive_command semantics in $PG_IMAGE"
out=$(docker run --rm -v "$SPIKE_DIR:/spike:ro" --entrypoint /bin/sh "$PG_IMAGE" /spike/archive-semantics-inner.sh 2>&1) || {
	printf '%s\n' "$out"
	die "archive semantics"
}
printf '%s\n' "$out"
pass=$(grep -c '^PASS' <<<"$out" || true)
fs=$(grep -o 'fsync calls: [0-9]*, link calls: [0-9]*, rename calls: [0-9]*' <<<"$out" || echo "strace skipped")
result semantics a "archive-wal.sh under busybox: $pass checks passed (no-overwrite, identical re-archive, refused names, PAUSED and cap drops recorded, history files kept); $fs"
