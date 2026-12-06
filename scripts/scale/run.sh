#!/usr/bin/env bash
# The scale rig in one command (docs/SCALE.md): builds a development binary,
# starts a throw-away PostgreSQL cluster and a server with the limits of a
# profile, generates a table of the chosen size, runs the measurement harness
# against the server through its HTTP API, compares parallel and serial
# pg_dump / pg_restore of the result, and writes the numbers as Markdown and
# JSON.
#
# Usage: scripts/scale/run.sh [options]
#   --shape S         orders, readings, organisation, articles or all   (default orders)
#   --records N[,N]   records of the main table, one run per size       (default 100000)
#   --profile P       standard or pi: the server's DESKDB_PROFILE, the PostgreSQL
#                     settings of `deskdb config --postgres`, and for pi the
#                     memory limits of the compose files (256 MB each)   (default standard)
#   --out DIR         where the reports go                               (default scale-results)
#   --work DIR        scratch space for the clusters (needs about 10 times the
#                     size of the table in free disk)                    (default a temp dir)
#   --pg-bin DIR      the PostgreSQL programs (initdb, pg_ctl, pg_dump...)
#                     (default: the newest /usr/lib/postgresql/*/bin, else PATH)
#   --pg-url URL      use an existing PostgreSQL server instead of starting one: the
#                     URL of a superuser without database name, for example
#                     postgres://deskdb:deskdb@127.0.0.1:5432. The PostgreSQL
#                     settings of the profile are then not applied (a note says so);
#                     the nightly CI job uses this with a service container
#   --limits FILE     fail (exit 1) when an operation's median is above its limit
#                     in FILE (lines "operation-prefix milliseconds"; see
#                     scripts/scale/nightly-limits.txt) or an operation failed
#   --seed N          generator seed                                     (default 1)
#   --port N          first TCP port to use; N is PostgreSQL, N+1 the server (default 5451)
#   --repeats N       runs of a fast operation                           (default 7)
#   --skip LIST       operations to skip (name prefixes, comma separated; see the report)
#   --no-dump-test    skip the pg_dump -j / pg_restore -j comparison
#   --keep            keep the scratch space
#
# The 10 million baseline of docs/SCALE.md is one command:
#   scripts/scale/run.sh --shape all --records 10000000 --profile standard
# (and again with --profile pi). It needs a quiet machine and a few hours.
#
# Run as an ordinary user. As root the script starts PostgreSQL as the user
# `postgres` (runuser), because PostgreSQL refuses to run as root.
#
# Environment: GOFLAGS, GOTOOLCHAIN and the like go to `go build`. DESKDB_SCALE_NICE
# can hold a `nice` priority for the generator.
set -euo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
shape=orders
records=100000
profile=standard
out="$root/scale-results"
work=""
pg_bin=""
seed=1
pg_url=""
limits_file=""
port=5451
repeats=7
skip=""
dump_test=1
keep=0

while [ $# -gt 0 ]; do
  case "$1" in
    --shape) shape="$2"; shift 2 ;;
    --records) records="$2"; shift 2 ;;
    --profile) profile="$2"; shift 2 ;;
    --out) out="$2"; shift 2 ;;
    --work) work="$2"; shift 2 ;;
    --pg-bin) pg_bin="$2"; shift 2 ;;
    --seed) seed="$2"; shift 2 ;;
    --pg-url) pg_url="$2"; shift 2 ;;
    --limits) limits_file="$2"; shift 2 ;;
    --port) port="$2"; shift 2 ;;
    --repeats) repeats="$2"; shift 2 ;;
    --skip) skip="$2"; shift 2 ;;
    --no-dump-test) dump_test=0; shift ;;
    --keep) keep=1; shift ;;
    -h|--help) sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option $1 (see --help)" >&2; exit 2 ;;
  esac
done

case "$profile" in standard|pi) ;; *) echo "--profile is standard or pi" >&2; exit 2 ;; esac
[ "$shape" = all ] && shape="orders readings organisation articles"

if [ -z "$pg_bin" ]; then
  pg_bin="$(ls -d /usr/lib/postgresql/*/bin 2>/dev/null | sort -V | tail -1 || true)"
  [ -z "$pg_bin" ] && pg_bin="$(dirname "$(command -v initdb || true)")"
fi
tools="psql pg_dump pg_restore"
[ -z "$pg_url" ] && tools="$tools initdb pg_ctl"
for tool in $tools; do
  [ -x "$pg_bin/$tool" ] || { echo "$pg_bin/$tool not found: pass --pg-bin" >&2; exit 2; }
done

mkdir -p "$out"
out="$(cd "$out" && pwd)"
own_work=0
if [ -z "$work" ]; then
  work="$(mktemp -d "${TMPDIR:-/tmp}/deskdb-scale.XXXXXX")"
  own_work=1
else
  mkdir -p "$work"
  work="$(cd "$work" && pwd)"
fi

pgrun=()
if [ "$(id -u)" = 0 ]; then
  command -v runuser >/dev/null || { echo "running as root needs runuser" >&2; exit 2; }
  pgrun=(runuser -u postgres --)
  chmod 755 "$work"
  # The postgres user must be able to reach the work directory.
  d="$work"; while [ "$d" != / ]; do chmod o+x "$d" 2>/dev/null || true; d="$(dirname "$d")"; done
fi

say() { printf '%s %s\n' "$(date +%H:%M:%S)" "$*" >&2; }

bin="$work/deskdb"
say "building the development binary (go build -tags dev)"
(cd "$root" && go build -tags dev -trimpath -o "$bin" ./cmd/deskdb)

pg_pid_dir=""
server_pid=""
pidfile=""
stopfile=""
cgroups=()

cleanup() {
  set +e
  if [ -n "$server_pid" ]; then
    touch "$stopfile" 2>/dev/null
    [ -s "$pidfile" ] && kill "$(cat "$pidfile")" 2>/dev/null
    wait "$server_pid" 2>/dev/null
  fi
  if [ -n "$pg_pid_dir" ]; then "${pgrun[@]}" "$pg_bin/pg_ctl" -D "$pg_pid_dir" -m fast -w stop >/dev/null 2>&1; fi
  for cg in "${cgroups[@]}"; do rmdir "$cg" 2>/dev/null; done
  if [ "$keep" = 0 ] && [ "$own_work" = 1 ]; then rm -rf "$work"; fi
}
trap cleanup EXIT

# limited_cgroup NAME BYTES: makes a memory-limited control group and prints
# its directory, or prints nothing when this host does not let us (not root, no
# cgroup file system, a container without write access).
limited_cgroup() {
  local name="$1" bytes="$2" dir
  if [ -f /sys/fs/cgroup/cgroup.controllers ]; then # cgroup v2
    dir="/sys/fs/cgroup/deskdb-scale-$name"
    mkdir -p "$dir" 2>/dev/null || return 0
    echo +memory > /sys/fs/cgroup/cgroup.subtree_control 2>/dev/null || true
    echo "$bytes" > "$dir/memory.max" 2>/dev/null || { rmdir "$dir" 2>/dev/null; return 0; }
    echo max > "$dir/memory.swap.max" 2>/dev/null || true
    echo "$dir"
  elif [ -d /sys/fs/cgroup/memory ]; then # cgroup v1
    dir="/sys/fs/cgroup/memory/deskdb-scale-$name"
    mkdir -p "$dir" 2>/dev/null || return 0
    echo "$bytes" > "$dir/memory.limit_in_bytes" 2>/dev/null || { rmdir "$dir" 2>/dev/null; return 0; }
    echo "$dir"
  fi
}

# join_cgroup DIR: moves the calling shell into the group (called in a subshell
# that then execs the program).
join_cgroup() {
  local dir="$1"
  [ -z "$dir" ] && return 0
  if [ -f "$dir/cgroup.procs" ] && [ -f /sys/fs/cgroup/cgroup.controllers ]; then echo $$ > "$dir/cgroup.procs"; else echo $$ > "$dir/tasks"; fi
}

failed=0
for sh in $shape; do
  for n in ${records//,/ }; do
    tag="$profile-$sh-$n"
    say "=== $tag"
    cluster="$work/pg-$tag"
    rm -rf "$cluster"
    mkdir -p "$cluster"
    [ "$(id -u)" = 0 ] && chown postgres "$cluster"
    flags=""
    pgport="$port"
    srvport=$((port + 1))
    [ -z "$pg_url" ] && pg_pid_dir="$cluster"

    if [ -z "$pg_url" ]; then
      "${pgrun[@]}" "$pg_bin/initdb" -D "$cluster" -U deskdb --auth=trust -E UTF8 --locale=C.UTF-8 >/dev/null

      # The profile's PostgreSQL settings, as `deskdb config --postgres` prints them.
      flags="$(DESKDB_PROFILE="$profile" DESKDB_ENV=development DESKDB_PUBLIC_ORIGIN="http://127.0.0.1:$srvport" \
        DESKDB_DATABASE_URL="postgres://deskdb@127.0.0.1:$pgport/deskdb?sslmode=disable" \
        "$bin" config --postgres --format=flags --wal-compression=on 2>/dev/null || true)"
      pgopts="-p $pgport -k $cluster -c listen_addresses=127.0.0.1"
      while IFS= read -r line; do [ -n "$line" ] && pgopts+=" $line"; done <<<"$flags"
      pg_cg=""
      if [ "$profile" = pi ]; then pg_cg="$(limited_cgroup "pg-$tag" $((256 * 1024 * 1024)))"; [ -n "$pg_cg" ] && cgroups+=("$pg_cg"); fi
      if [ -n "$pg_cg" ]; then
        ( join_cgroup "$pg_cg"; exec "${pgrun[@]}" "$pg_bin/pg_ctl" -D "$cluster" -o "$pgopts" -l "$cluster/log" -w start ) >/dev/null
      else
        "${pgrun[@]}" "$pg_bin/pg_ctl" -D "$cluster" -o "$pgopts" -l "$cluster/log" -w start >/dev/null
      fi
      super="postgres://deskdb@127.0.0.1:$pgport"
      pgnote="profile $profile settings: ${flags//$'\n'/ }"
      [ "$profile" = pi ] && [ -z "$pg_cg" ] && pgnote="$pgnote (no memory limit: this host does not allow a control group)"
    else
      super="${pg_url%/}"
      pg_pid_dir=""
      pgnote="an existing server: the profile's PostgreSQL settings and memory limit are not applied to it"
    fi
    pgv="$("$pg_bin/psql" "$super/postgres?sslmode=disable" -Atc 'show server_version')"
    say "PostgreSQL $pgv; $pgnote"

    pgnum="$("$pg_bin/psql" "$super/postgres?sslmode=disable" -Atc 'show server_version_num')"
    if [ "$pgnum" -lt 180000 ]; then
      # DeskDB needs PostgreSQL 18 (uuidv7 is built in). On an older server, for
      # local trials only, a polyfill in template1 gives every new database the function.
      say "PostgreSQL older than 18: adding a uuidv7() polyfill to template1 (a local trial, not a supported setup)"
      "$pg_bin/psql" "$super/template1?sslmode=disable" -qc "CREATE OR REPLACE FUNCTION pg_catalog.uuidv7() RETURNS uuid LANGUAGE sql VOLATILE AS \$\$SELECT encode(set_bit(set_bit(overlay(uuid_send(gen_random_uuid()) placing substring(int8send(floor(extract(epoch from clock_timestamp())*1000)::bigint) from 3) from 1 for 6),52,1),53,1),'hex')::uuid\$\$"
    fi
    "$pg_bin/psql" "$super/postgres?sslmode=disable" -qc "DROP DATABASE IF EXISTS deskdb WITH (FORCE)" -c "CREATE DATABASE deskdb"
    data="$work/data-$tag"
    mkdir -p "$data"
    env_common=(
      DESKDB_ENV=development DESKDB_PROFILE="$profile" DESKDB_LOG_FORMAT=text
      DESKDB_PUBLIC_ORIGIN="http://127.0.0.1:$srvport" DESKDB_ADDR="127.0.0.1:$srvport"
      DESKDB_DATA_DIR="$data" DESKDB_PG_DUMP="$pg_bin/pg_dump" DESKDB_PG_RESTORE="$pg_bin/pg_restore"
    )
    say "migrating (the superuser connection becomes the two database roles)"
    env "${env_common[@]}" DESKDB_DATABASE_URL="$super/deskdb?sslmode=disable" \
      "$bin" migrate --yes --no-backup --credentials-file="$work/creds-$tag" >/dev/null
    # shellcheck disable=SC1090
    . "$work/creds-$tag"
    app_url="$DESKDB_DATABASE_URL"
    owner_url="$DESKDB_OWNER_DATABASE_URL"

    say "generating $n $sh records"
    manifest="$work/manifest-$tag.json"
    # shellcheck disable=SC2086
    ${DESKDB_SCALE_NICE:+nice -n $DESKDB_SCALE_NICE} env "${env_common[@]}" DESKDB_DATABASE_URL="$app_url" DESKDB_OWNER_DATABASE_URL="$owner_url" \
      "$bin" dev seed-large --shape "$sh" --records "$n" --seed "$seed" --out "$manifest" | tee "$out/$tag-seed.txt"

    srv_cg=""
    if [ "$profile" = pi ]; then srv_cg="$(limited_cgroup "srv-$tag" $((256 * 1024 * 1024)))"; [ -n "$srv_cg" ] && cgroups+=("$srv_cg"); fi
    limits="no hard memory limit"
    [ "$profile" = pi ] && limits="no hard memory limit (this host does not allow a control group; only the profile's own settings apply)"
    [ -n "$srv_cg" ] && limits="PostgreSQL and server each in a 256 MB control group"
    say "starting the server (profile $profile; $limits)"
    # A supervisor starts the server again when it dies, as the restart policy of
    # a container does: a server killed for memory shows in the report as a
    # failed operation, and the run goes on.
    pidfile="$work/server-$tag.pid"
    stopfile="$work/server-$tag.stop"
    rm -f "$stopfile"
    (
      join_cgroup "$srv_cg"
      while [ ! -e "$stopfile" ]; do
        env "${env_common[@]}" DESKDB_DATABASE_URL="$app_url" "$bin" serve >>"$work/server-$tag.log" 2>&1 &
        echo $! >"$pidfile"
        wait $! || true
        sleep 1
      done
    ) &
    server_pid=$!
    stop_server() {
      touch "$stopfile"
      [ -s "$pidfile" ] && kill "$(cat "$pidfile")" 2>/dev/null
      wait "$server_pid" 2>/dev/null
      server_pid=""
    }
    for _ in $(seq 1 120); do
      env "${env_common[@]}" "$bin" healthcheck >/dev/null 2>&1 && break
      kill -0 "$server_pid" 2>/dev/null || { tail -20 "$work/server-$tag.log" >&2; echo "the server did not start" >&2; exit 1; }
      sleep 1
    done

    restore_url="$(printf '%s' "$owner_url" | sed 's#/deskdb\([?]\|$\)#/deskdb_restore\1#')"
    cpu="$(grep -m1 'model name' /proc/cpuinfo 2>/dev/null | sed 's/.*: //' || true)"
    say "measuring"
    skipopt=()
    [ -n "$skip" ] && skipopt=(--skip "$skip")
    env "${env_common[@]}" "$bin" dev scale-run --manifest "$manifest" --url "http://127.0.0.1:$srvport" \
      --pid-file "$pidfile" --repeats "$repeats" "${skipopt[@]}" \
      --restore-bin "$bin" --restore-url "$restore_url" --restore-admin-url "$super/postgres?sslmode=disable" \
      --info "profile=$profile;limits=$limits;postgresql=$pgv ($pgnote);cpu=$cpu;generated at=$(grep -o '"recordsPerSecond": [0-9.]*' "$manifest" | head -1 | sed 's/.*: //') records and links per second" \
      ${limits_file:+--limits "$limits_file"} \
      --json "$out/$tag.json" --md "$out/$tag.md" || { failed=1; say "the harness reported an error; the report holds what ran"; }
    cat "$out/$tag.md"

    stop_server

    if [ "$dump_test" = 1 ]; then
      say "pg_dump and pg_restore, serial and parallel"
      dumpdir="$work/dump-$tag"
      rm -rf "$dumpdir"
      mkdir -p "$dumpdir"
      [ "$(id -u)" = 0 ] && chown postgres "$dumpdir"
      jobs="$(nproc)"
      [ "$jobs" -gt 4 ] && jobs=4
      t() { local s e; s=$(date +%s.%N); "$@" >/dev/null 2>&1; local rc=$?; e=$(date +%s.%N); awk -v s="$s" -v e="$e" 'BEGIN { printf "%.1f", e - s }'; return $rc; }
      pgsu=("${pgrun[@]}")
      d1="$(t "${pgsu[@]}" "$pg_bin/pg_dump" -Fc -f "$dumpdir/serial.dump" "$super/deskdb?sslmode=disable" || true)"
      d2="$(t "${pgsu[@]}" "$pg_bin/pg_dump" -Fd -j "$jobs" -f "$dumpdir/parallel.dir" "$super/deskdb?sslmode=disable" || true)"
      "$pg_bin/psql" "$super/postgres?sslmode=disable" -qc "DROP DATABASE IF EXISTS scale_r1 WITH (FORCE)" -c "DROP DATABASE IF EXISTS scale_r2 WITH (FORCE)" -c "CREATE DATABASE scale_r1" -c "CREATE DATABASE scale_r2"
      r1="$(t "${pgsu[@]}" "$pg_bin/pg_restore" -d "$super/scale_r1?sslmode=disable" -j 1 "$dumpdir/serial.dump" || true)"
      r2="$(t "${pgsu[@]}" "$pg_bin/pg_restore" -d "$super/scale_r2?sslmode=disable" -j "$jobs" "$dumpdir/parallel.dir" || true)"
      size="$(du -sk "$dumpdir/serial.dump" | cut -f1)"
      {
        echo "### pg_dump and pg_restore, $tag"
        echo
        echo "| Step | Seconds |"
        echo "| --- | ---: |"
        echo "| pg_dump -Fc (serial), archive $((size / 1024)) MB | $d1 |"
        echo "| pg_dump -Fd -j $jobs (parallel) | $d2 |"
        echo "| pg_restore -j 1 | $r1 |"
        echo "| pg_restore -j $jobs | $r2 |"
        echo
        echo "(whole database, plain tools, no DeskDB involved; $jobs jobs; the table dominates the time)"
      } | tee "$out/$tag-dump.md"
      rm -rf "$dumpdir"
    fi

    "$pg_bin/psql" "$super/postgres?sslmode=disable" -qc "DROP DATABASE IF EXISTS scale_r1 WITH (FORCE)" -c "DROP DATABASE IF EXISTS scale_r2 WITH (FORCE)" -c "DROP DATABASE IF EXISTS deskdb_restore WITH (FORCE)" >/dev/null 2>&1 || true
    if [ -z "$pg_url" ]; then
      "${pgrun[@]}" "$pg_bin/pg_ctl" -D "$cluster" -m fast -w stop >/dev/null 2>&1 || true
      pg_pid_dir=""
    fi
    rm -rf "$cluster" "$data"
  done
done
say "done: reports in $out"
exit "$failed"
