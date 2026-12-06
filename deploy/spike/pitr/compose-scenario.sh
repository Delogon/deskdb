#!/usr/bin/env bash
# shellcheck disable=SC2016  # single-quoted commands run in the containers, where they expand
# PITR spike (M5-S12) with the shipped compose file: deploy/compose.yml plus compose.pitr.yml,
# postgres:19-alpine and the app image with pg_basebackup and pg_verifybackup (deskdb:pitr3 from
# build-images.sh). Points:
#   (a) archive_command into a spool shared with the app container (no-overwrite, fsync, perms)
#   (b) pg_basebackup over a replication connection from the app container; what pg_hba.conf needs
#   (c) pg_verifybackup on the result (formats, compression, WAL parsing, a damaged copy)
#   (e) kill during base backup (client, server) and during archiving (command, server)
#   (d) destroy the data directory, restore to a time between two known writes, compare
#   (backpressure) PAUSED drops segments; a restore across the gap fails; a new chain works
# Usage: compose-scenario.sh
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

P=pitrspike
S=compose
work="$(mktemp -d)"
pw() { head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

export POSTGRES_PASSWORD DESKDB_APP_PASSWORD DESKDB_OWNER_PASSWORD DESKDB_REPLICATION_PASSWORD
POSTGRES_PASSWORD=$(pw)
DESKDB_APP_PASSWORD=$(pw)
DESKDB_OWNER_PASSWORD=$(pw)
DESKDB_REPLICATION_PASSWORD=$(pw)
export DESKDB_PUBLIC_ORIGIN=http://localhost:18080 DESKDB_PORT=127.0.0.1:18080 DESKDB_METRICS_PORT=127.0.0.1:19090
export DESKDB_IMAGE="${PITR_APP_IMAGE:-deskdb:pitr3}" PITR_INITDB_DIR="$work/initdb" PITR_ARCHIVE_TIMEOUT=60

# The init scripts: the product's role script and the spike's replication script.
mkdir -p "$PITR_INITDB_DIR"
cp "$ROOT/deploy/postgres-init/"* "$SPIKE_DIR/initdb/"* "$PITR_INITDB_DIR/"
chmod 0755 "$PITR_INITDB_DIR"/*

dc() { docker compose -p "$P" -f "$ROOT/deploy/compose.yml" -f "$SPIKE_DIR/compose.pitr.yml" "$@"; }
# SQL as the bootstrap superuser over the postgres container's socket (setup and checks only).
sql() { dc exec -T postgres psql -XAtq -v ON_ERROR_STOP=1 -U deskdb -d deskdb -c "$1"; }
sql_is() { [ "$(sql "$2" 2>/dev/null)" = "$1" ]; }
app() { dc exec -T deskdb sh -c "$1"; }
pg_ready() { dc exec -T postgres pg_isready -q -h 127.0.0.1 -U deskdb -d deskdb; }
pg_container() { dc ps -q postgres; }

cleanup() {
	local rc=$?
	if [ "$rc" != 0 ]; then
		note "logs (failure)"
		dc logs --tail=150 2>&1 || true
	fi
	dc down -v --remove-orphans >/dev/null 2>&1 || true
	docker rm -f pitr-gap pitr-chain2 >/dev/null 2>&1 || true
	docker volume rm -f pitr-gap pitr-chain2 >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

# switch_wal: make sure there is WAL to switch away from, switch, print the finished file's name.
switch_wal() {
	sql "insert into public.pitr_ticks default values" >/dev/null
	sql "select pg_walfile_name(pg_switch_wal())"
}
archived() { sql_is t "select coalesce(last_archived_wal >= '$1', false) from pg_stat_archiver"; }
in_spool() { app "test -e /wal-spool/$1"; }
ship() { dc exec -T deskdb sh -s /wal-spool /data/pitr/archive <"$SPIKE_DIR/ship-sim.sh"; }
# basebackup <dir> [options...]: a base backup from the app container, timed.
basebackup() {
	local dir="$1"
	shift
	local t
	t=$(now)
	app "rm -rf /data/pitr/$dir && pg_basebackup -d \"\$PITR_REPLICATION_URL\" -D /data/pitr/$dir -c fast -l $dir $*"
	BB_SECONDS=$(elapsed "$t")
	BB_KIB=$(app "du -sk /data/pitr/$dir | cut -f1")
}

# --- start --------------------------------------------------------------------------------
say "compose: start postgres ($PG_IMAGE) with the archive settings"
docker compose version
dc up -d --no-build postgres
wait_until 120 "postgres over TCP" pg_ready
PGDATA_DIR=$(sql "show data_directory")
result $S a "settings: archive_mode=$(sql 'show archive_mode'), wal_level=$(sql 'show wal_level'), archive_timeout=$(sql 'show archive_timeout'), archive_command='$(sql 'show archive_command')', data_directory=$PGDATA_DIR, server $(sql 'show server_version')"
result $S a "spool volume in the postgres container: $(dc exec -T postgres stat -c '%u:%g mode %a' /wal-spool)"
note "pg_hba.conf of the postgres container (comments removed)"
dc exec -T postgres sh -c 'grep -v "^#" "$PGDATA/pg_hba.conf" | grep -v "^[[:space:]]*$"'
result $S b "pg_hba.conf as the image writes it, plus the init script's line: $(dc exec -T postgres sh -c 'grep -v "^#" "$PGDATA/pg_hba.conf" | grep -v "^[[:space:]]*$" | tr -s " \t" " " | paste -sd ";" -')"

say "compose: migrate and start the app"
dc run --rm --no-deps deskdb migrate --yes >"$work/migrate.log" 2>&1 || {
	cat "$work/migrate.log"
	die "migrate"
}
dc up -d --no-build deskdb
wait_until 120 "app healthcheck" dc exec -T deskdb /deskdb healthcheck
result $S a "app container user: $(app 'id'); sees the spool as: $(app 'stat -c "%u:%g mode %a" /wal-spool')"

sql "create table public.pitr_ticks (id bigserial primary key, at timestamptz default clock_timestamp())"
sql "create table public.pitr_marks (id int primary key, v text, at timestamptz default clock_timestamp())"

# --- (a) archiving ---------------------------------------------------------------------------
say "(a) archive_command into the shared spool"
t=$(now)
seg=$(switch_wal)
wait_until 60 "archived $seg" archived "$seg"
lat=$(elapsed "$t")
app "ls -ln /wal-spool"
result $S a "finished segment $seg archived $lat s after pg_switch_wal; in the app container: $(app "stat -c '%n %u:%g mode %a %s bytes' /wal-spool/$seg")"
# The replication role may switch WAL itself (granted by the init script).
repl_switch=$(dc exec -T -e PGPASSWORD="$DESKDB_REPLICATION_PASSWORD" postgres psql -XAtq -h 127.0.0.1 -U deskdb_replication -d deskdb -c "select pg_walfile_name(pg_switch_wal())" 2>&1 || true)
result $S a "pg_switch_wal() as deskdb_replication: $repl_switch"
out=$(ship)
result $S a "app container shipped the spool ($out): read, copied with checksum check, deleted; spool now: $(app 'ls -A /wal-spool | tr "\n" " "')"

# --- (b) base backup ------------------------------------------------------------------------
say "(b) pg_basebackup from the app container"
sql "create table public.filler as select g, md5(g::text) || repeat('x', 100) as pad from generate_series(1, 800000) g"
result $S b "database size $(sql "select pg_size_pretty(pg_database_size('deskdb'))"), cluster size $(sql "select pg_size_pretty(sum(pg_database_size(datname))) from pg_database")"

out=$(dc exec -T -e SU_URL="postgres://deskdb:$POSTGRES_PASSWORD@postgres:5432/deskdb?sslmode=disable" deskdb sh -c 'pg_basebackup -d "$SU_URL" -D /data/pitr/denied -Ft -X none 2>&1; echo "exit $?"' || true)
result $S b "replication as the superuser from the app container, stock pg_hba.conf lines only: $(tr '\n' ' ' <<<"$out")"
out=$(dc exec -T -e APP_URL="postgres://deskdb_app:$DESKDB_APP_PASSWORD@postgres:5432/deskdb?sslmode=disable" deskdb sh -c 'pg_basebackup -d "$APP_URL" -D /data/pitr/denied -Ft -X none 2>&1; echo "exit $?"' || true)
result $S b "replication as deskdb_app: $(tr '\n' ' ' <<<"$out")"

basebackup base1 -Ft -X stream
result $S b "tar, -X stream, uncompressed (deskdb_replication, hba 'samenet'): $BB_SECONDS s, $BB_KIB KiB: $(app 'ls -l /data/pitr/base1 | tail -n +2 | awk "{print \$NF\"=\"\$5}" | tr "\n" " "')"
basebackup base1-plain -Fp -X stream
result $S b "plain, -X stream: $BB_SECONDS s, $BB_KIB KiB"
basebackup base1-gzip -Ft -X stream --compress=client-gzip:1
result $S b "tar, client-gzip:1: $BB_SECONDS s, $BB_KIB KiB"
if basebackup base1-zstd -Ft -X stream --compress=client-zstd:3; then
	result $S b "tar, client-zstd:3: $BB_SECONDS s, $BB_KIB KiB"
else
	result $S b "tar, client-zstd:3: not supported by this build"
fi
if basebackup base1-szstd -Ft -X stream --compress=server-zstd:3; then
	result $S b "tar, server-zstd:3: $BB_SECONDS s, $BB_KIB KiB"
else
	result $S b "tar, server-zstd:3: not supported"
fi

# --- (c) verification -----------------------------------------------------------------------
say "(c) pg_verifybackup"
verify() {
	local dir="$1" t out rc
	shift
	t=$(now)
	out=$(app "pg_verifybackup $* /data/pitr/$dir 2>&1") && rc=0 || rc=$?
	printf '%s\n' "$out" | tail -n 5
	VERIFY="exit $rc in $(elapsed "$t") s: $(tail -n 2 <<<"$out" | tr '\n' ' ' | cut -c1-300)"
}
for d in base1 base1-plain base1-gzip base1-zstd base1-szstd; do
	verify "$d"
	result $S c "pg_verifybackup $d (WAL parsed with pg_waldump): $VERIFY"
done
verify base1 -n
result $S c "pg_verifybackup -n base1 (no WAL parsing): $VERIFY"
out=$(docker run --rm -v "${P}_app_data:/data:ro" --entrypoint /usr/local/bin/pg_verifybackup deskdb:pitr2 /data/pitr/base1 2>&1 | tail -n 3 | tr '\n' ' ' || true)
result $S c "pg_verifybackup base1 in the image WITHOUT pg_waldump (pitr2): $out"
out=$(docker run --rm -v "${P}_app_data:/data:ro" --entrypoint /usr/local/bin/pg_verifybackup deskdb:pitr2 -n /data/pitr/base1 2>&1 | tail -n 2 | tr '\n' ' ' || true)
result $S c "same image with -n: $out"
app "rm -rf /data/pitr/corrupt && cp -r /data/pitr/base1 /data/pitr/corrupt && s=\$(stat -c %s /data/pitr/corrupt/base.tar) && dd if=/dev/urandom of=/data/pitr/corrupt/base.tar bs=1 count=64 seek=\$((s / 2)) conv=notrunc 2>/dev/null"
verify corrupt
result $S c "64 random bytes written into the middle of base.tar: $VERIFY"
app "rm -rf /data/pitr/corrupt /data/pitr/base1-plain /data/pitr/base1-gzip /data/pitr/base1-zstd /data/pitr/base1-szstd /data/pitr/denied"

# --- (e) kill during base backup --------------------------------------------------------------
say "(e) kill the pg_basebackup client in the middle"
( app 'rm -rf /data/pitr/bbkill; exec pg_basebackup -d "$PITR_REPLICATION_URL" -D /data/pitr/bbkill -Ft -X stream -c fast --max-rate=4M' >"$work/bbkill.log" 2>&1 ) &
bg=$!
wait_until 30 "base backup running" sql_is 1 "select count(*) from pg_stat_progress_basebackup"
sleep 4
progress=$(sql "select phase || ' ' || pg_size_pretty(backup_streamed) || ' of ' || pg_size_pretty(backup_total) from pg_stat_progress_basebackup")
app 'pkill -KILL -x pg_basebackup || true'
wait "$bg" && rc=0 || rc=$?
sleep 2
result $S e "pg_basebackup SIGKILLed at '$progress' (exit $rc); left in the target: $(app 'ls -l /data/pitr/bbkill | tail -n +2 | awk "{print \$NF\"=\"\$5}" | tr "\n" " "')"
result $S e "server after the client kill: walsenders=$(sql 'select count(*) from pg_stat_replication'), replication slots=$(sql 'select count(*) from pg_replication_slots'), base backups in progress=$(sql 'select count(*) from pg_stat_progress_basebackup')"
verify bbkill
result $S e "pg_verifybackup on the leftover: $VERIFY"
basebackup bbafter -Ft -X stream
verify bbafter
result $S e "next base backup after the kill: $BB_SECONDS s; verify $VERIFY"
app "rm -rf /data/pitr/bbkill /data/pitr/bbafter"

say "(e) kill the server in the middle of a base backup"
( app 'rm -rf /data/pitr/bbsrv; exec pg_basebackup -d "$PITR_REPLICATION_URL" -D /data/pitr/bbsrv -Ft -X stream -c fast --max-rate=4M' >"$work/bbsrv.log" 2>&1 ) &
bg=$!
wait_until 30 "base backup running" sql_is 1 "select count(*) from pg_stat_progress_basebackup"
sleep 4
docker kill "$(pg_container)" >/dev/null
wait "$bg" && rc=0 || rc=$?
result $S e "server SIGKILLed during a base backup: client exit $rc: $(tail -n 2 "$work/bbsrv.log" | tr '\n' ' ')"
result $S e "left in the target: $(app 'ls -l /data/pitr/bbsrv | tail -n +2 | awk "{print \$NF\"=\"\$5}" | tr "\n" " "')"
t=$(now)
dc start postgres
wait_until 120 "postgres after the kill" pg_ready
result $S e "server back after $(elapsed "$t") s (crash recovery): walsenders=$(sql 'select count(*) from pg_stat_replication'), slots=$(sql 'select count(*) from pg_replication_slots'), backups in progress=$(sql 'select count(*) from pg_stat_progress_basebackup'); log: $(dc logs postgres 2>&1 | grep -E 'was interrupted|not properly shut down|redo done' | tail -n 3 | sed 's/^[^|]*| //' | tr '\n' ' ')"
app "rm -rf /data/pitr/bbsrv"

# --- (e) kill during archiving ----------------------------------------------------------------
say "(e) kill the archive_command in the middle"
app 'echo 20 > /wal-spool/SLOW'
seg=$(switch_wal)
wait_until 30 "partial copy of $seg" app "ls -A /wal-spool | grep -q '^\.partial\.$seg'"
dc exec -T postgres pkill -KILL -f archive-wal.sh || true
sleep 2
left=$(app 'ls -A /wal-spool | tr "\n" " "')
stat=$(sql "select 'archived=' || archived_count || ' last=' || coalesce(last_archived_wal, '-') || ' failed=' || failed_count || ' last_failed=' || coalesce(last_failed_wal, '-') from pg_stat_archiver")
ready=$(dc exec -T postgres sh -c "ls \"\$PGDATA/pg_wal/archive_status\" | grep '^$seg' || true")
result $S e "archive_command SIGKILLed during the copy of $seg: spool holds: $left; pg_stat_archiver: $stat; archive_status: $ready"
app 'rm -f /wal-spool/SLOW'
t=$(now)
wait_until 90 "$seg in the spool after the retry" in_spool "$seg"
result $S e "PostgreSQL retried by itself: $seg in the spool $(elapsed "$t") s after SLOW was removed; spool: $(app 'ls -A /wal-spool | tr "\n" " "'); log: $(dc logs postgres 2>&1 | grep -E 'archive command|archiver process' | tail -n 2 | sed 's/^[^|]*| //' | tr '\n' ' ' | cut -c1-400)"

say "(e) kill the server in the middle of archiving"
app 'echo 20 > /wal-spool/SLOW'
seg=$(switch_wal)
wait_until 30 "partial copy of $seg" app "ls -A /wal-spool | grep -q '^\.partial\.$seg'"
docker kill "$(pg_container)" >/dev/null
left=$(app 'ls -A /wal-spool | tr "\n" " "')
app 'rm -f /wal-spool/SLOW'
t=$(now)
dc start postgres
wait_until 120 "postgres after the kill" pg_ready
wait_until 90 "$seg in the spool after restart" in_spool "$seg"
result $S e "server SIGKILLed while copying $seg: spool held: $left; after restart $seg was archived again within $(elapsed "$t") s (archive_status .ready survived)"
partials=$(app 'ls -A /wal-spool | grep -c "^\.partial\." || true')
app 'rm -f /wal-spool/.partial.*'
result $S e "stale .partial files left by the kills: $partials, deleted by the app container user: $(app 'ls -A /wal-spool | grep -c "^\.partial\." || true') left"

# --- (d) point-in-time restore ----------------------------------------------------------------
say "(d) two known writes, destroy the data directory, restore to a time between them"
sql "insert into public.pitr_marks (id, v) values (1, 'A')"
before_marks=$(sql "select md5(string_agg(id || ':' || v, ',' order by id)) from public.pitr_marks")
before_filler=$(sql "select count(*) || '/' || sum(hashtext(g::text || pad)::bigint) from public.filler")
T=$(sql "select clock_timestamp()")
sleep 2
sql "insert into public.pitr_marks (id, v) values (2, 'B')"
sql "update public.filler set pad = 'changed after T' where g <= 1000"
after_marks=$(sql "select md5(string_agg(id || ':' || v, ',' order by id)) from public.pitr_marks")
last=$(switch_wal)
wait_until 60 "archived $last" archived "$last"
ship >/dev/null
names=$(app 'ls /data/pitr/archive | tr "\n" " "')
start=$(tr ' ' '\n' <<<"$names" | grep '\.backup$' | head -n1 | cut -c1-24)
seglist=$(tr ' ' '\n' <<<"$names" | grep -E '^[0-9A-F]{24}$' | tr '\n' ' ')
# shellcheck disable=SC2086  # one argument per name
if check_chain "$start" "$last" $seglist; then chain="complete"; else chain="GAPS"; fi
result $S d "WAL chain from base1's start $start to $last in the archive: $chain"

dc stop deskdb postgres >/dev/null
dc rm -f postgres >/dev/null
docker volume rm "${P}_postgres_data" >/dev/null
result $S d "data volume ${P}_postgres_data destroyed; T=$T"
t=$(now)
docker run --rm -v "${P}_postgres_data:/var/lib/postgresql" -v "${P}_app_data:/src:ro" -v "${P}_wal_spool:/wal-spool" \
	-v "$SPIKE_DIR:/spike:ro" -e PGDATA="$PGDATA_DIR" -e BASE=/src/pitr/base1 -e ARCHIVE=/src/pitr/archive \
	-e STAGE=/wal-spool/restore -e TARGET="$T" --entrypoint /bin/sh "$PG_IMAGE" /spike/restore-prepare.sh
dc up -d --no-build postgres
wait_until 180 "restored server" pg_ready
wait_until 180 "promotion" sql_is f "select pg_is_in_recovery()"
dur=$(elapsed "$t")
after_restore_marks=$(sql "select md5(string_agg(id || ':' || v, ',' order by id)) from public.pitr_marks")
after_restore_filler=$(sql "select count(*) || '/' || sum(hashtext(g::text || pad)::bigint) from public.filler")
rows=$(sql "select string_agg(id || '=' || v, ',' order by id) from public.pitr_marks")
log=$(dc logs postgres 2>&1 | grep -E 'starting point-in-time|recovery stopping|selected new timeline|archive recovery complete' | sed 's/^[^|]*| //' | tr '\n' ' ')
if [ "$after_restore_marks" = "$before_marks" ] && [ "$after_restore_filler" = "$before_filler" ] && [ "$after_restore_marks" != "$after_marks" ]; then
	verdict="MATCH (rows at T: $rows; A present, B absent; filler identical to T: $before_filler)"
else
	verdict="MISMATCH marks $after_restore_marks vs $before_marks, filler $after_restore_filler vs $before_filler"
fi
result $S d "restored to T in $dur s (unpack, replay, promote): $verdict"
result $S d "server log: $log"
result $S d "timeline after promotion: $(sql 'select timeline_id from pg_control_checkpoint()')"
[[ "$verdict" == MATCH* ]] || die "restore did not match"
dc up -d --no-build deskdb
wait_until 120 "app on the restored database" dc exec -T deskdb /deskdb healthcheck
result $S d "app healthy on the restored database"

# --- backpressure ---------------------------------------------------------------------------
say "backpressure: deliberate chain break"
# The staging directory belongs to postgres (restore-prepare.sh); the app cannot delete it.
dc exec -T postgres rm -rf /wal-spool/restore
basebackup base2 -Ft -X stream
result $S backpressure "base2 (timeline 2) taken in $BB_SECONDS s"
sql "insert into public.pitr_marks (id, v) values (3, 'C')"
c_at=$(sql "select at from public.pitr_marks where id = 3")
seg=$(switch_wal)
wait_until 60 "archived $seg" archived "$seg"
app 'touch /wal-spool/PAUSED'
sql "insert into public.pitr_marks (id, v) values (4, 'D (dropped)')"
segd=$(switch_wal)
wait_until 60 "archive_command done for $segd" archived "$segd"
result $S backpressure "PAUSED: $segd reported archived to PostgreSQL but not copied (in spool: $(in_spool "$segd" && echo yes || echo no)); DROPPED (read by the app): $(app 'cat /wal-spool/DROPPED' | tr '\n' ' '); pg_stat_archiver failed_count=$(sql 'select failed_count from pg_stat_archiver'); .ready files left=$(dc exec -T postgres sh -c 'ls "$PGDATA/pg_wal/archive_status" | grep -c "\.ready$" || true')"
app 'rm -f /wal-spool/PAUSED'
sql "insert into public.pitr_marks (id, v) values (5, 'E')"
T3=$(sql "select clock_timestamp()")
sleep 1
seg=$(switch_wal)
wait_until 60 "archived $seg" archived "$seg"
basebackup base3 -Ft -X stream
b3_end=$(sql "select clock_timestamp()")
result $S backpressure "unrecoverable window: from the last commit before the dropped segment ($c_at) to the end of the next base backup ($b3_end)"
sql "insert into public.pitr_marks (id, v) values (7, 'F')"
T4=$(sql "select clock_timestamp()")
sleep 2
sql "insert into public.pitr_marks (id, v) values (8, 'G')"
seg=$(switch_wal)
wait_until 60 "archived $seg" archived "$seg"
ship >/dev/null

# standalone <name> <base> <target>: restore into a new volume and run PostgreSQL in its own
# container until it promotes or exits. Prints the outcome.
standalone() {
	local name="$1" base="$2" target="$3" i state
	docker volume create "$name" >/dev/null
	docker run --rm -v "$name:/var/lib/postgresql" -v "${P}_app_data:/src:ro" -v "${P}_wal_spool:/wal-spool" \
		-v "$SPIKE_DIR:/spike:ro" -e PGDATA="$PGDATA_DIR" -e BASE="/src/pitr/$base" -e ARCHIVE=/src/pitr/archive \
		-e STAGE="/wal-spool/restore-$name" -e TARGET="$target" --entrypoint /bin/sh "$PG_IMAGE" /spike/restore-prepare.sh >/dev/null
	docker run -d --name "$name" -v "$name:/var/lib/postgresql" -v "${P}_wal_spool:/wal-spool" -e PGDATA="$PGDATA_DIR" "$PG_IMAGE" >/dev/null
	for ((i = 0; i < 120; i++)); do
		state=$(docker inspect -f '{{.State.Status}}' "$name")
		if [ "$state" = exited ]; then
			echo "exited with $(docker inspect -f '{{.State.ExitCode}}' "$name"): $(docker logs "$name" 2>&1 | grep -E 'FATAL|could not|recovery ended|redo done|consistent' | tail -n 4 | tr '\n' ' ')"
			return 0
		fi
		if [ "$(docker exec "$name" psql -XAtq -U deskdb -d deskdb -c 'select pg_is_in_recovery()' 2>/dev/null)" = f ]; then
			echo "promoted; rows: $(docker exec "$name" psql -XAtq -U deskdb -d deskdb -c "select string_agg(id || '=' || v, ',' order by id) from public.pitr_marks")"
			return 0
		fi
		sleep 1
	done
	echo "neither promoted nor exited in 120 s: $(docker logs "$name" 2>&1 | tail -n 3 | tr '\n' ' ')"
}
result $S backpressure "restore from base2 to T3=$T3 (after the gap): $(standalone pitr-gap base2 "$T3")"
result $S backpressure "restore from base3 (the new chain) to T4=$T4: $(standalone pitr-chain2 base3 "$T4")"

# --- WAL compression -----------------------------------------------------------------------
say "segment compression (what the shipper would upload)"
mkdir -p "$work/seg"
app_id=$(dc ps -q deskdb)
# Two full segments written by the filler load (timeline 1) and the last four, forced by
# pg_switch_wal() with little in them (timeline 2). "trimmed" is the size without the zero bytes at
# the end, which a forced switch leaves.
for f in $(app 'ls /data/pitr/archive | grep -E "^00000001[0-9A-F]{16}$" | sed -n "8p;9p"; ls /data/pitr/archive | grep -E "^[0-9A-F]{24}$" | tail -n 4'); do
	docker cp -q "$app_id:/data/pitr/archive/$f" "$work/seg/$f"
	trimmed=$(python3 -c 'import sys; d=open(sys.argv[1],"rb").read(); print(len(d.rstrip(b"\0")))' "$work/seg/$f")
	line="raw=$(stat -c %s "$work/seg/$f") trimmed=$trimmed gzip-1=$(gzip -1c "$work/seg/$f" | wc -c) gzip-6=$(gzip -6c "$work/seg/$f" | wc -c)"
	if command -v zstd >/dev/null; then
		line="$line zstd-1=$(zstd -q -1 -c "$work/seg/$f" | wc -c) zstd-3=$(zstd -q -3 -c "$work/seg/$f" | wc -c) zstd-19=$(zstd -q -19 -c "$work/seg/$f" | wc -c)"
	fi
	result $S compression "$f: $line"
done
say "compose scenario done"
