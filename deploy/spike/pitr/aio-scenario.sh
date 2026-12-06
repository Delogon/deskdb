#!/usr/bin/env bash
# shellcheck disable=SC2016  # single-quoted commands run in the container, where they expand
# PITR spike (M5-S12) with the all-in-one image (deskdb-aio:spike, built from deploy/Dockerfile as
# shipped). The image is not changed: the steps the entrypoint would take are done from outside,
# with the container stopped (archive settings in postgresql.conf, the replication role created
# in single-user mode, its URL in /data/pitr-replication.env; the app refuses DESKDB_* variables it does
# not know, so the spike cannot add one to /data/roles.env) or with docker exec (the pg_hba line, which the
# entrypoint writes into the socket directory at every start). Points (a) to (e) as in
# compose-scenario.sh. Usage: aio-scenario.sh
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

S=aio
C=pitr-aio
V=pitr-aio-data
IMG="${PITR_AIO_IMAGE:-deskdb-aio:spike}"
work="$(mktemp -d)"
pw() { head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

cleanup() {
	local rc=$?
	if [ "$rc" != 0 ]; then
		note "logs (failure)"
		docker logs --tail=150 "$C" 2>&1 || true
	fi
	docker rm -f "$C" >/dev/null 2>&1 || true
	docker volume rm -f "$V" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

start_aio() {
	if docker inspect "$C" >/dev/null 2>&1; then
		docker start "$C" >/dev/null
	else
		# The same restrictions as compose.aio.yml and smoke-aio.sh.
		docker run -d --name "$C" --init \
			--read-only --cap-drop ALL --security-opt no-new-privileges:true \
			--tmpfs /tmp:rw,noexec,nosuid,size=64m \
			--tmpfs /run/postgresql:rw,nosuid,uid=70,gid=70,mode=0700 \
			-v "$V:/data" -v "$SPIKE_DIR:/deskdb-pitr:ro" \
			-e DESKDB_PUBLIC_ORIGIN=http://localhost:18081 \
			-p 127.0.0.1:18081:8080 "$IMG" >/dev/null
	fi
	wait_until 180 "all-in-one healthcheck" docker exec "$C" deskdb healthcheck
}
# The pg_hba line the entrypoint would write (its file lives in the tmpfs socket directory).
allow_replication() {
	docker exec "$C" sh -c 'printf "local replication deskdb_replication scram-sha-256\n" >>/run/postgresql/pg_hba.conf && pg_ctl reload -D /data/pg >/dev/null'
}
# A shell in a throwaway container on the same volume, as the container's user (uid 70).
helper() { docker run --rm -u 70:70 -v "$V:/data" -v "$SPIKE_DIR:/deskdb-pitr:ro" "$@" --entrypoint /bin/sh "$IMG" -euc "$HELPER"; }
in_c() { docker exec "$C" sh -c "$1"; }
# SQL as deskdb_owner, and as deskdb_replication (pg_switch_wal, pg_stat_archiver).
osql() { docker exec -e Q="$1" "$C" sh -c '. /data/roles.env; psql "$DESKDB_OWNER_DATABASE_URL" -XAtq -v ON_ERROR_STOP=1 -c "$Q"'; }
rsql() { docker exec -e Q="$1" "$C" sh -c '. /data/pitr-replication.env; psql "$PITR_REPLICATION_URL" -XAtq -v ON_ERROR_STOP=1 -c "$Q"'; }
rsql_is() { [ "$(rsql "$2" 2>/dev/null)" = "$1" ]; }
osql_is() { [ "$(osql "$2" 2>/dev/null)" = "$1" ]; }
switch_wal() {
	osql "insert into public.pitr_ticks default values" >/dev/null
	rsql "select pg_walfile_name(pg_switch_wal())"
}
archived() { rsql_is t "select coalesce(last_archived_wal >= '$1', false) from pg_stat_archiver"; }
in_spool() { in_c "test -e /data/wal-spool/$1"; }
ship() { docker exec -i "$C" sh -s /data/wal-spool /data/pitr/archive <"$SPIKE_DIR/ship-sim.sh"; }
basebackup() {
	local dir="$1" t
	shift
	t=$(now)
	in_c ". /data/pitr-replication.env; rm -rf /data/pitr/$dir && pg_basebackup -d \"\$PITR_REPLICATION_URL\" -D /data/pitr/$dir -c fast -l $dir $*"
	BB_SECONDS=$(elapsed "$t")
	BB_KIB=$(in_c "du -sk /data/pitr/$dir | cut -f1")
}
verify() {
	local dir="$1" t out rc
	shift
	t=$(now)
	out=$(in_c "pg_verifybackup $* /data/pitr/$dir 2>&1") && rc=0 || rc=$?
	printf '%s\n' "$out" | tail -n 5
	VERIFY="exit $rc in $(elapsed "$t") s: $(tail -n 2 <<<"$out" | tr '\n' ' ' | cut -c1-300)"
}

# --- first start, then the setup the entrypoint would do ------------------------------------------
say "aio: first start ($IMG)"
docker volume create "$V" >/dev/null
start_aio
result $S f "programs in the image: $(in_c 'for p in pg_basebackup pg_verifybackup pg_waldump; do command -v $p >/dev/null && printf "%s " $p; done') ($(in_c 'pg_basebackup --version'))"
docker stop "$C" >/dev/null

say "aio: archive settings and the replication role (container stopped)"
repl=$(pw)
t=$(now)
HELPER="
mkdir -p /data/wal-spool /data/pitr
chmod 0700 /data/wal-spool
cat >>/data/pg/postgresql.conf <<'EOF'
archive_mode = on
archive_command = '/deskdb-pitr/archive-wal.sh %p %f /data/wal-spool 0'
archive_timeout = 300
EOF
postgres --single -D /data/pg deskdb >/tmp/single.log 2>&1 <<'SQL' || { cat /tmp/single.log; exit 1; }
CREATE ROLE deskdb_replication LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT CONNECTION LIMIT 3 PASSWORD '$repl';
GRANT EXECUTE ON FUNCTION pg_catalog.pg_switch_wal() TO deskdb_replication;
SQL
grep -i error /tmp/single.log && exit 1
printf \"PITR_REPLICATION_URL='postgres://deskdb_replication:%s@/deskdb?host=/run/postgresql&sslmode=disable'\n\" '$repl' >/data/pitr-replication.env
"
helper
result $S b "replication role created in single-user mode (postgres --single, no server, no superuser password) in $(elapsed "$t") s"

start_aio
result $S a "settings: archive_mode=$(rsql 'show archive_mode'), wal_level=$(rsql 'show wal_level'), archive_timeout=$(rsql 'show archive_timeout'), server $(rsql 'show server_version')"
out=$(in_c '. /data/pitr-replication.env; pg_basebackup -d "$PITR_REPLICATION_URL" -D /data/pitr/denied -Ft -X none 2>&1; echo "exit $?"' || true)
result $S b "pg_hba as the entrypoint writes it ($(in_c 'grep -v "^#" /run/postgresql/pg_hba.conf | tr "\n" ";"')): $(tr '\n' ' ' <<<"$out")"
allow_replication
result $S b "with 'local replication deskdb_replication scram-sha-256' added: $(in_c 'grep -v "^#" /run/postgresql/pg_hba.conf | tr "\n" ";"')"

osql "create table public.pitr_ticks (id bigserial primary key, at timestamptz default clock_timestamp())"
osql "create table public.pitr_marks (id int primary key, v text, at timestamptz default clock_timestamp())"

# --- (a) -------------------------------------------------------------------------------------
say "(a) archive_command into /data/wal-spool"
t=$(now)
seg=$(switch_wal)
wait_until 60 "archived $seg" archived "$seg"
result $S a "$seg archived $(elapsed "$t") s after pg_switch_wal: $(in_c "stat -c '%n %u:%g mode %a %s bytes' /data/wal-spool/$seg")"
result $S a "the app's user ships it: $(ship)"

# --- (b), (c) -----------------------------------------------------------------------------------
say "(b) pg_basebackup over the socket, (c) pg_verifybackup"
osql "create table public.filler as select g, md5(g::text) || repeat('x', 100) as pad from generate_series(1, 300000) g"
result $S b "database size $(osql "select pg_size_pretty(pg_database_size('deskdb'))")"
basebackup base1 -Ft -X stream
result $S b "tar, -X stream: $BB_SECONDS s, $BB_KIB KiB"
verify base1
result $S c "pg_verifybackup base1: $VERIFY"

# --- (e) ---------------------------------------------------------------------------------------
say "(e) kill pg_basebackup in the middle"
( in_c '. /data/pitr-replication.env; rm -rf /data/pitr/bbkill; exec pg_basebackup -d "$PITR_REPLICATION_URL" -D /data/pitr/bbkill -Ft -X stream -c fast --max-rate=2M' >"$work/bbkill.log" 2>&1 ) &
bg=$!
wait_until 30 "base backup running" rsql_is 1 "select count(*) from pg_stat_progress_basebackup"
sleep 3
in_c 'pkill -KILL -x pg_basebackup || true'
wait "$bg" && rc=0 || rc=$?
sleep 2
result $S e "pg_basebackup SIGKILLed (exit $rc): left $(in_c 'ls -l /data/pitr/bbkill | tail -n +2 | awk "{print \$NF\"=\"\$5}" | tr "\n" " "'); server: walsenders=$(rsql 'select count(*) from pg_stat_replication'), slots=$(rsql 'select count(*) from pg_replication_slots'), in progress=$(rsql 'select count(*) from pg_stat_progress_basebackup')"
in_c 'rm -rf /data/pitr/bbkill'

say "(e) kill the archive_command, then the whole container, in the middle of a copy"
in_c 'echo 20 > /data/wal-spool/SLOW'
seg=$(switch_wal)
wait_until 30 "partial copy of $seg" in_c "ls -A /data/wal-spool | grep -q '^\.partial\.$seg'"
docker exec "$C" pkill -KILL -f archive-wal.sh || true
sleep 2
result $S e "archive_command SIGKILLed during $seg: spool holds $(in_c 'ls -A /data/wal-spool | tr "\n" " "'); archiver: $(rsql "select 'failed=' || failed_count || ' last_failed=' || coalesce(last_failed_wal, '-') from pg_stat_archiver")"
in_c 'rm -f /data/wal-spool/SLOW'
wait_until 90 "$seg after the retry" in_spool "$seg"
result $S e "retried by PostgreSQL: $seg in the spool"

in_c 'echo 20 > /data/wal-spool/SLOW'
seg=$(switch_wal)
wait_until 30 "partial copy of $seg" in_c "ls -A /data/wal-spool | grep -q '^\.partial\.$seg'"
docker kill "$C" >/dev/null
HELPER='ls -A /data/wal-spool | tr "\n" " "; rm -f /data/wal-spool/SLOW'
left=$(helper)
t=$(now)
start_aio
allow_replication
wait_until 90 "$seg after restart" in_spool "$seg"
result $S e "container SIGKILLed while copying $seg: spool held $left; after restart (crash recovery) archived within $(elapsed "$t") s"
in_c 'rm -f /data/wal-spool/.partial.*'

# --- (d) ---------------------------------------------------------------------------------------
say "(d) restore to a time between two writes"
osql "insert into public.pitr_marks (id, v) values (1, 'A')"
before=$(osql "select md5(string_agg(id || ':' || v, ',' order by id)) from public.pitr_marks")
before_filler=$(osql "select count(*) || '/' || sum(hashtext(g::text || pad)::bigint) from public.filler")
T=$(osql "select clock_timestamp()")
sleep 2
osql "insert into public.pitr_marks (id, v) values (2, 'B')"
osql "update public.filler set pad = 'changed after T' where g <= 1000"
last=$(switch_wal)
wait_until 60 "archived $last" archived "$last"
ship >/dev/null
docker stop "$C" >/dev/null
t=$(now)
HELPER='
rm -rf /data/pg
PGDATA=/data/pg BASE=/data/pitr/base1 ARCHIVE=/data/pitr/archive STAGE=/data/wal-spool/restore sh /deskdb-pitr/restore-prepare.sh
mkdir -p /tmp/s
pg_ctl -D /data/pg -l /tmp/pg.log -w -t 180 -o "-c listen_addresses= -c unix_socket_directories=/tmp/s" start >/dev/null
. /data/roles.env
url=$(printf "%s" "$DESKDB_OWNER_DATABASE_URL" | sed "s#host=/run/postgresql#host=/tmp/s#")
i=0
until [ "$(psql "$url" -XAtq -c "select pg_is_in_recovery()")" = f ]; do i=$((i + 1)); [ $i -lt 180 ] || exit 1; sleep 1; done
echo "marks=$(psql "$url" -XAtq -c "select md5(string_agg(id || '"':'"' || v, '"','"' order by id)) from public.pitr_marks")"
echo "filler=$(psql "$url" -XAtq -c "select count(*) || '"'/'"' || sum(hashtext(g::text || pad)::bigint) from public.filler")"
echo "rows=$(psql "$url" -XAtq -c "select string_agg(id || '"'='"' || v, '"','"' order by id) from public.pitr_marks")"
echo "log=$(grep -E "starting point-in-time|recovery stopping|selected new timeline" /tmp/pg.log | tr "\n" " ")"
pg_ctl -D /data/pg -m fast -w stop >/dev/null
'
out=$(helper -e TARGET="$T")
dur=$(elapsed "$t")
printf '%s\n' "$out"
marks=$(sed -n 's/^marks=//p' <<<"$out")
filler=$(sed -n 's/^filler=//p' <<<"$out")
if [ "$marks" = "$before" ] && [ "$filler" = "$before_filler" ]; then verdict=MATCH; else verdict="MISMATCH ($marks vs $before, $filler vs $before_filler)"; fi
result $S d "data directory deleted, restored to T=$T in $dur s: $verdict; $(grep '^rows=' <<<"$out"); $(grep '^log=' <<<"$out")"
[ "$verdict" = MATCH ] || die "restore did not match"
start_aio
result $S d "all-in-one container healthy on the restored cluster (entrypoint migrate and serve); rows as owner: $(osql "select string_agg(id || '=' || v, ',' order by id) from public.pitr_marks")"
say "aio scenario done"
