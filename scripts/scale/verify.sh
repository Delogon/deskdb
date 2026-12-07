#!/usr/bin/env bash
# M7 scale verification in one command (docs/SCALE.md, "Verification of M7").
# Runs scripts/scale/run.sh for every shape, size and profile asked for, checks
# each run against the bounds of the profile (bounds-standard.txt, bounds-pi.txt),
# prints the results at the end and exits 1 when a bound is missed or an
# operation failed.
#
# On a fresh machine (Linux, Go, PostgreSQL 16 or newer with its client programs,
# optionally pgvector for the search by meaning):
#
#   scripts/scale/verify.sh --level here       # 1 million records, every shape, both profiles
#   scripts/scale/verify.sh --level full       # the verified sizes (see below): days, 400 GB of disk
#   scripts/scale/verify.sh --level nightly    # what CI runs: 1 million, standard profile
#
# Levels (--level):
#   nightly   standard profile; orders, readings, organisation, articles, telemetry,
#             events at 1,000,000 records                       (about 40 minutes on 4 cores)
#   here      both profiles; the same shapes at 1,000,000        (about 1.5 hours)
#   full      standard: telemetry 100,000,000, orders 10,000,000, the others 1,000,000;
#             pi: telemetry 10,000,000, orders 1,000,000, the others 1,000,000.
#             Days of run time at 100 million and about 10 times the table in free disk; a quiet machine; for the
#             pi profile run it on the hardware (a Raspberry Pi 5, 8 GB, with an SSD).
# Or choose yourself: --profiles standard,pi --shapes orders,telemetry --sizes 1000000
#
# Options (the rest goes to run.sh):
#   --out DIR          reports and logs                          (default scale-verify)
#   --work DIR         scratch space                             (default a temporary directory)
#   --pg-url URL, --pg-bin DIR, --port N, --seed N, --repeats N
#                      as in run.sh. Without --pg-url every run starts its own
#                      PostgreSQL with the profile's settings (and, for pi, 256 MB
#                      control groups when the host allows them): use this for real numbers.
#   --limits FILE      check against FILE instead of the bounds of the profile (the
#                      nightly job uses nightly-limits.txt, a few times the bounds)
#   --meaning-max N    search by meaning only up to N records of the articles shape
#                      (default 200000: the fake model's backfill is the slow part)
#   --keep-going       go on after a run that missed a bound (default: yes; the exit code tells)
#   --dry-run          print the runs and what each is expected to take, and stop
#
# Expected durations: --dry-run prints them (measured at 1,000,000 records on the machine
# of docs/SCALE.md; larger sizes are the linear guess, a quiet machine, no other jobs).
set -uo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
here="$root/scripts/scale"
level=""
profiles=""
shapes=""
sizes=""
out="$root/scale-verify"
work=""
meaning_max=200000
limits_override=""
dry=0
passthrough=()

while [ $# -gt 0 ]; do
  case "$1" in
    --level) level="$2"; shift 2 ;;
    --profiles) profiles="$2"; shift 2 ;;
    --shapes) shapes="$2"; shift 2 ;;
    --sizes) sizes="$2"; shift 2 ;;
    --out) out="$2"; shift 2 ;;
    --work) work="$2"; shift 2 ;;
    --limits) limits_override="$2"; shift 2 ;;
    --meaning-max) meaning_max="$2"; shift 2 ;;
    --pg-url|--pg-bin|--port|--seed|--repeats|--partition-width|--ingest-records|--embed-dims|--large-rows) passthrough+=("$1" "$2"); shift 2 ;;
    --keep-going) shift ;;
    --dry-run) dry=1; shift ;;
    -h|--help) sed -n '2,/^set -uo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $1 (see --help)" >&2; exit 2 ;;
  esac
done

all_shapes="orders readings organisation articles telemetry events"

# plan: lines "profile shape size"
plan=()
add() { plan+=("$1 $2 $3"); }
case "${level:-}" in
  nightly) for s in $all_shapes; do add standard "$s" 1000000; done ;;
  here) for p in standard pi; do for s in $all_shapes; do add "$p" "$s" 1000000; done; done ;;
  full)
    for s in readings organisation articles events; do add standard "$s" 1000000; done
    add standard orders 10000000; add standard telemetry 100000000
    for s in $all_shapes; do add pi "$s" 1000000; done
    add pi telemetry 10000000
    ;;
  "")
    [ -n "$profiles$shapes$sizes" ] || { echo "give --level (nightly, here, full) or --profiles, --shapes and --sizes (see --help)" >&2; exit 2; }
    for p in $(echo "${profiles:-standard}" | tr , ' '); do
      for s in $(echo "${shapes:-$all_shapes}" | tr , ' '); do
        for n in $(echo "${sizes:-1000000}" | tr , ' '); do add "$p" "$s" "$n"; done
      done
    done ;;
  *) echo "--level is nightly, here or full" >&2; exit 2 ;;
esac

# Minutes a run of one million records took on the machine of docs/SCALE.md (4
# shared cores, 16 GB, a PostgreSQL on the same machine, other jobs running); a run
# of N records is taken to need N/1,000,000 times as long, which held within a
# factor of two at 10 million (telemetry 25 minutes, orders 12 without restore and
# drill) and is a guess beyond. The pi profile is slower in the ingest (its rate
# limit) and in the index builds.
expect_minutes() {
  case "$2:$1" in
    standard:orders) echo 5 ;; standard:readings) echo 4 ;; standard:organisation) echo 7 ;;
    standard:articles) echo 14 ;; standard:telemetry) echo 3 ;; standard:events) echo 4 ;;
    pi:orders) echo 5 ;; pi:readings) echo 4 ;; pi:organisation) echo 8 ;;
    pi:articles) echo 16 ;; pi:telemetry) echo 10 ;; pi:events) echo 4 ;;
    *) echo 30 ;;
  esac
}

human() { local m=$1; if [ "$m" -ge 120 ]; then echo "$((m / 60)) h $((m % 60)) min"; else echo "$m min"; fi; }

total=0
echo "Runs planned:"
printf '  %-9s %-13s %12s  %s\n' profile shape records "expected"
for line in "${plan[@]}"; do
  read -r p s n <<<"$line"
  m=$(( $(expect_minutes "$s" "$p") * n / 1000000 ))
  [ "$m" -lt 1 ] && m=1
  total=$((total + m))
  printf '  %-9s %-13s %12s  %s\n' "$p" "$s" "$n" "$(human "$m")"
done
echo "  total about $(human "$total") (a quiet machine; double it when others use it)"
[ "$dry" = 1 ] && exit 0

command -v go >/dev/null || { echo "Go is needed (go.mod names the version)" >&2; exit 2; }
mkdir -p "$out"; out="$(cd "$out" && pwd)"
[ -n "$work" ] && { mkdir -p "$work"; work="$(cd "$work" && pwd)"; }

# The server of every run is a release build (the idle memory of the pi profile is
# the budget of the release; the development binary that makes the data is about
# 2 MB larger). The web app is not embedded: it is read from memory only when asked for.
release="$out/deskdb-release"
echo "building the release binary for the server"
(cd "$root" && CGO_ENABLED=0 go build -trimpath -ldflags '-s -w' -o "$release" ./cmd/deskdb) || { echo "the build failed" >&2; exit 2; }

fails=0
summary="$out/summary.md"
{
  echo "# Scale verification"
  echo
  echo "Started $(date -u +%Y-%m-%dT%H:%MZ) on $(uname -srm), $(nproc) CPUs, $(awk '/MemTotal/ {printf "%d MB", $2/1024}' /proc/meminfo)."
  echo
  echo "| Profile | Shape | Records | Minutes | Result |"
  echo "| --- | --- | ---: | ---: | --- |"
} > "$summary"

i=0
for line in "${plan[@]}"; do
  read -r p s n <<<"$line"
  i=$((i + 1))
  tag="$p-$s-$n"
  bounds="$out/$tag-bounds.txt"
  if [ -n "$limits_override" ]; then
    cat "$limits_override" > "$bounds"
  else
    cat "$here/bounds-$p.txt" > "$bounds"
    if [ "$s" = orders ] && [ "$n" = 1000000 ]; then cat "$here/bounds-orders-1m.txt" >> "$bounds"; fi
  fi
  extra=()
  [ -n "$work" ] && extra+=(--work "$work")
  [ "$s" = articles ] && extra+=(--meaning-max "$meaning_max")
  # A table of the verified size is in large-table mode (docs/LARGE-TABLES.md): the
  # row estimate of a table of exactly one million records can fall just under
  # storage.large_rows (one million), so the setting is 90 % of the size.
  if [ "$n" -le 1000000 ]; then extra+=(--large-rows "$((n * 9 / 10))"); fi
  echo "== [$i/${#plan[@]}] $tag: $(date +%H:%M:%S), load $(cut -d' ' -f1-3 /proc/loadavg 2>/dev/null)"
  start=$SECONDS
  "$here/run.sh" --shape "$s" --records "$n" --profile "$p" --limits "$bounds" --out "$out/$tag" \
    --db-name "deskdb_scale_${p}_${s}" --server-bin "$release" "${passthrough[@]}" "${extra[@]}" > "$out/$tag.log" 2>&1
  code=$?
  mins=$(( (SECONDS - start + 59) / 60 ))
  if [ "$code" = 0 ]; then
    result=ok
  else
    result="missed or failed (exit $code)"; fails=$((fails + 1))
  fi
  printf '| %s | %s | %s | %s | %s |\n' "$p" "$s" "$n" "$mins" "$result" >> "$summary"
  echo "   $result in $mins min"
  grep -E "above the limit|below the lowest|: (failed|error)" "$out/$tag.log" | sed 's/^/   /' | head -20
done

echo
cat "$summary"
echo
echo "Reports (Markdown and JSON per run) and logs: $out"
[ "$fails" = 0 ] || { echo "$fails run(s) missed a bound or failed: see the logs and docs/SCALE.md, section Findings"; exit 1; }
