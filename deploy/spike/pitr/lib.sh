#!/usr/bin/env bash
# Shared helpers of the PITR spike scripts (M5-S12). Sourced, not run.
# shellcheck disable=SC2034  # variables are used by the scripts that source this file

SPIKE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ROOT="$(cd "$SPIKE_DIR/../../.." && pwd)"
ARCH="$(uname -m)"
PG_IMAGE="${PITR_PG_IMAGE:-postgres:19-alpine}"
RESULTS="${PITR_RESULTS:-$ROOT/pitr-results-$ARCH.txt}"

say() { printf '\n=== %s\n' "$*"; }
note() { printf -- '--- %s\n' "$*"; }
die() {
	printf 'FAILED: %s\n' "$*" >&2
	exit 1
}

# result <scenario> <point> <text>: one measured answer. Printed, kept in $RESULTS and added to
# the job summary.
result() {
	local line="[$ARCH] $1 ($2): $3"
	printf 'RESULT %s\n' "$line"
	printf '%s\n' "$line" >>"$RESULTS"
	if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
		# shellcheck disable=SC2016  # the backticks are Markdown
		printf -- '- `%s` %s (%s): %s\n' "$ARCH" "$1" "$2" "$3" >>"$GITHUB_STEP_SUMMARY"
	fi
}

# now: seconds since the epoch with microseconds.
now() { printf '%s' "$EPOCHREALTIME"; }
# elapsed <start>: seconds since start, two decimals.
elapsed() { awk -v a="$1" -v b="$EPOCHREALTIME" 'BEGIN { printf "%.2f", b - a }'; }

# wait_until <seconds> <description> <command...>: retry every second.
wait_until() {
	local limit="$1" what="$2" i=0
	shift 2
	until "$@" >/dev/null 2>&1; do
		i=$((i + 1))
		[ "$i" -le "$limit" ] || die "timed out after ${limit}s waiting for: $what"
		sleep 1
	done
}

# segno <walfile>: the segment number of a WAL file name (16 MB segments), for gap checks.
segno() {
	local n="$1"
	echo $((16#${n:8:8} * 256 + 16#${n:16:8}))
}

# check_chain <first> <last> <names...>: every segment of timeline 1 from first to last is among
# the names. Prints the missing ones and fails when there are any.
check_chain() {
	local first last missing=0 s name tli="${1:0:8}"
	first=$(segno "$1")
	last=$(segno "$2")
	shift 2
	local have=" $* "
	for ((s = first; s <= last; s++)); do
		name=$(printf '%s%08X%08X' "$tli" $((s / 256)) $((s % 256)))
		case "$have" in
		*" $name "*) ;;
		*)
			echo "missing $name"
			missing=$((missing + 1))
			;;
		esac
	done
	[ "$missing" = 0 ]
}
