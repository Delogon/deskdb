#!/usr/bin/env bash
# End-to-end test of point-in-time recovery (M5-S12, docs/PITR.md) with the shipped files.
#
# compose (deploy/compose.yml, postgres:19-alpine and the app image):
#   1. start, migrate, serve; the first base backup is taken and verified by itself;
#   2. chaos: SIGKILL the app and then PostgreSQL while WAL is written and shipped; the chain must
#      stay unbroken (no gap, every segment shipped);
#   3. make an app database (docs/POSTGRES.md), so after the base backup; write mark 1, take the
#      moment T, write mark 2, let the WAL be shipped;
#   4. destroy PostgreSQL's data volume (a lost disk), start a new empty one;
#   5. `deskdb restore --to T --kit` (planned from the archive listing alone: the catalogue is
#      gone), restore-apply.sh in the postgres container, start: mark 1 is there, mark 2 is not,
#      in the app database too, the server runs on a new timeline and the app is healthy again.
# all-in-one (the aio image): the same writes, then maintenance mode, `deskdb restore --to T`,
#   a normal start applies the stage; mark 1 only.
#
# Usage: pitr-e2e.sh <app-image> <aio-image>
set -euo pipefail
app_image="${1:?usage: pitr-e2e.sh <app-image> <aio-image>}"
aio_image="${2:?usage: pitr-e2e.sh <app-image> <aio-image>}"
deploy_dir="$(cd "$(dirname "$0")/.." && pwd)"
work="$(mktemp -d)"
P="deskdb-pitr-e2e-$$"
aio="$P-aio"

say() { printf '\n=== %s\n' "$*"; }
die() {
	printf 'FAILED: %s\n' "$*" >&2
	exit 1
}
# wait_until <seconds> <what> <command...>
wait_until() {
	local limit="$1" what="$2" i=0
	shift 2
	until "$@" >/dev/null 2>&1; do
		i=$((i + 1))
		[ "$i" -le "$limit" ] || die "timed out after ${limit}s waiting for: $what"
		sleep 1
	done
	echo "ok after ${i}s: $what"
}
pw() { head -c 12 /dev/urandom | od -An -tx1 | tr -d ' \n'; }

export POSTGRES_PASSWORD DESKDB_APP_PASSWORD DESKDB_OWNER_PASSWORD DESKDB_REPLICATION_PASSWORD DESKDB_SECRET_KEY
POSTGRES_PASSWORD=$(pw)
DESKDB_APP_PASSWORD=$(pw)
DESKDB_OWNER_PASSWORD=$(pw)
DESKDB_REPLICATION_PASSWORD=$(pw)
DESKDB_SECRET_KEY=$(docker run --rm "$app_image" secret-key)
export DESKDB_IMAGE="$app_image" DESKDB_PUBLIC_ORIGIN=http://localhost:18090
export DESKDB_PORT=127.0.0.1:18090 DESKDB_METRICS_PORT=127.0.0.1:19091
# A short archive_timeout keeps the test quick; a pi profile keeps memory small.
export POSTGRES_ARCHIVE_TIMEOUT=5s DESKDB_PROFILE=pi POSTGRES_MEM_LIMIT=1g

dc() { docker compose -p "$P" -f "$deploy_dir/compose.yml" "$@"; }
# SQL as the bootstrap superuser over the postgres container's socket (checks only).
sql() { dc exec -T postgres psql -XAtq -v ON_ERROR_STOP=1 -U deskdb -d deskdb -c "$1"; }
is() { [ "$(sql "$2" 2>/dev/null)" = "$1" ]; }
# The same in the app database that step 3 makes.
appsql() { dc exec -T postgres psql -XAtq -v ON_ERROR_STOP=1 -U deskdb -d app_e2e -c "$1"; }
healthy() { dc exec -T deskdb /deskdb healthcheck; }

cleanup() {
	local rc=$?
	if [ "$rc" != 0 ]; then
		echo "--- logs (failure)"
		dc logs --tail=200 2>&1 || true
		docker logs --tail=200 "$aio" 2>&1 || true
	fi
	dc down -v --remove-orphans >/dev/null 2>&1 || true
	docker rm -f "$aio" >/dev/null 2>&1 || true
	docker volume rm -f "$aio-data" >/dev/null 2>&1 || true
	rm -rf "$work"
}
trap cleanup EXIT

# Write some WAL and switch to the next segment, so that archive_timeout need not be waited for.
churn() {
	sql "insert into public.churn (pad) select repeat(md5(g::text), 20) from generate_series(1, ${1:-2000}) g; select pg_switch_wal()" >/dev/null
}
# The newest finished segment is shipped and the spool holds no WAL.
shipped_up_to_now() {
	local seg
	seg=$(sql "select pg_walfile_name(pg_switch_wal())")
	wait_until 120 "archived $seg" is t "select coalesce(last_archived_wal >= '$seg', false) from pg_stat_archiver"
	wait_until 120 "shipped $seg" is t "select exists (select from deskdb.pitr_segments where name >= '$seg' and shipped_at is not null)"
}

# --- compose ----------------------------------------------------------------------------------
say "compose: start, migrate, serve"
dc up -d --no-build postgres
wait_until 120 "postgres healthy" dc exec -T postgres pg_isready -q -h 127.0.0.1 -U deskdb -d deskdb
is on "show archive_mode" || die "archive_mode is not on"
dc run --rm --no-deps deskdb-maintain migrate --yes >"$work/migrate.log" 2>&1 || {
	cat "$work/migrate.log"
	die "migrate"
}
dc up -d --no-build deskdb deskdb-maintain
wait_until 120 "app healthy" healthy
sql "create table public.churn (id bigserial primary key, pad text); create table public.marks (id int primary key, at timestamptz default clock_timestamp())"
is t "select pg_has_role('deskdb_app', 'pg_read_all_settings', 'USAGE')" || die "deskdb_app lacks pg_read_all_settings"
is t "select exists (select from pg_roles where rolname = 'deskdb_replication' and rolreplication)" || die "no replication role"

say "compose: the first base backup is taken and verified by itself"
churn
wait_until 300 "a verified base backup" is t "select exists (select from deskdb.pitr_base_backups where status = 'done' and verify = 'ok')"
sql "select label, reason_started, start_segment, size_bytes from deskdb.pitr_base_backups"
dc exec -T deskdb /deskdb kit show >"$work/kit.txt"
chmod 0755 "$work" && chmod 0644 "$work/kit.txt" # the app container runs as uid 65532
grep -q 'deskdb-rk1-' "$work/kit.txt" || die "no recovery key in the kit"

say "compose: chaos (SIGKILL the app, then PostgreSQL, while WAL is written and shipped)"
for _ in 1 2 3; do churn 5000; done
docker kill -s KILL "$(dc ps -q deskdb)" >/dev/null
for _ in 1 2 3; do churn 5000; done
dc up -d --no-build deskdb
for _ in 1 2; do churn 5000; done
docker kill -s KILL "$(dc ps -q postgres)" >/dev/null
dc up -d --no-build postgres
wait_until 120 "postgres back after SIGKILL" dc exec -T postgres pg_isready -q -h 127.0.0.1 -U deskdb -d deskdb
wait_until 120 "app healthy" healthy
churn 5000
shipped_up_to_now
is 0 "select count(*) from deskdb.pitr_gaps" || die "a gap was recorded: $(sql 'select * from deskdb.pitr_gaps')"
# Every segment from the base backup's start to the newest shipped one is there.
missing=$(sql "with b as (select ('x' || substr(start_segment, 9, 8))::bit(32)::bigint * 256 + ('x' || substr(start_segment, 17, 8))::bit(32)::bigint as first
	from deskdb.pitr_base_backups where verify = 'ok' order by finished_at limit 1),
	s as (select segno from deskdb.pitr_segments where shipped_at is not null and timeline = 1 and segno is not null)
	select count(*) from generate_series((select first from b), (select max(segno) from s)) g where g not in (select segno from s)")
[ "$missing" = 0 ] || die "$missing segments are missing from the chain"
echo "chain unbroken after the kills"

say "compose: an app database, made after the base backup"
# What the admin API writes, but an hour old: the check at the start of the maintenance process
# queues the work for a login that waits so long. Nobody signs in as it, so any verifier will do.
app_role=deskdb_a_pitretoetest
sql "insert into deskdb.pg_logins (id, kind, role_name, database_name, conn_limit, pending_verifier, created_at, updated_at)
	values ('00000000-0000-4000-8000-000000000001', 'app', '$app_role', 'app_e2e', 5,
		'SCRAM-SHA-256\$4096:' || encode(substr(sha256('salt'), 1, 16), 'base64') || '\$' || encode(sha256('a'), 'base64') || ':' || encode(sha256('b'), 'base64'),
		now() - interval '1 hour', now() - interval '1 hour');
	insert into deskdb.app_databases (id, slug, login_id) values ('00000000-0000-4000-8000-000000000002', 'e2e', '00000000-0000-4000-8000-000000000001')"
dc restart deskdb-maintain
wait_until 120 "the app database made" is active "select state from deskdb.pg_logins where role_name = '$app_role'"
appsql "create table marks (id int primary key)"

say "compose: mark 1, the moment T, mark 2"
sql "insert into public.marks (id) values (1)"
appsql "insert into marks values (1)"
sleep 2
T=$(sql "select to_char(clock_timestamp() at time zone 'UTC', 'YYYY-MM-DD HH24:MI:SS.US')")
sleep 2
sql "insert into public.marks (id) values (2)"
appsql "insert into marks values (2)"
churn
shipped_up_to_now
sysid=$(sql "select system_identifier from pg_control_system()")
echo "T = $T UTC, cluster $sysid"
dc exec -T deskdb /deskdb restore --list-points

say "compose: lose PostgreSQL's disk"
dc rm -sf deskdb deskdb-maintain postgres >/dev/null
docker volume rm "${P}_postgres_data" >/dev/null
dc up -d --no-build postgres
wait_until 120 "a new, empty postgres" dc exec -T postgres pg_isready -q -h 127.0.0.1 -U deskdb -d deskdb
is f "select exists (select from pg_tables where tablename = 'marks')" || die "the data volume was not lost"

say "compose: deskdb restore --to '$T'"
dc run --rm --no-deps -v "$work:/kit:ro" deskdb restore --to "$T" --kit /kit/kit.txt --system-id "$sysid" --yes
dc stop postgres
dc run --rm --no-deps --entrypoint /deskdb/restore-apply.sh postgres
dc up -d --no-build postgres
wait_until 300 "recovery finished" is f "select pg_is_in_recovery()"
got=$(sql "select string_agg(id::text, ',' order by id) from public.marks")
[ "$got" = 1 ] || die "marks after the restore: '$got', want '1'"
got=$(appsql "select string_agg(id::text, ',' order by id) from marks")
[ "$got" = 1 ] || die "marks in the app database after the restore: '$got', want '1'"
[ "$(sql "select pg_get_userbyid(datdba) from pg_database where datname = 'app_e2e'")" = "$app_role" ] || die "the app database lost its owner"
tl=$(sql "select timeline_id from pg_control_checkpoint()")
[ "$tl" -gt 1 ] || die "the restored server is still on timeline $tl"
echo "restored: marks = $got, timeline $tl"
dc up -d --no-build deskdb deskdb-maintain
wait_until 120 "app healthy after the restore" healthy
# The new timeline gets its own base backup, and the staging directory goes.
wait_until 300 "a base backup on the new timeline" is t "select exists (select from deskdb.pitr_base_backups where verify = 'ok' and timeline = $tl)"
wait_until 60 "the staging directory removed" dc exec -T deskdb sh -c '! test -e /wal-spool/restore'
dc down -v --remove-orphans >/dev/null 2>&1

# --- all-in-one -------------------------------------------------------------------------------
say "all-in-one: start"
docker volume create "$aio-data" >/dev/null
aio_run() {
	docker run -d --name "$aio" --read-only --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add KILL --cap-add SETGID --cap-add SETUID \
		--security-opt no-new-privileges:true \
		--tmpfs /tmp:rw,noexec,nosuid,size=64m --tmpfs /run/postgresql:rw,nosuid,uid=70,gid=70,mode=0750 \
		-v "$aio-data:/data" -e DESKDB_PUBLIC_ORIGIN=http://localhost:18091 \
		-e AIO_POSTGRES_ARGS="-c archive_timeout=5s" "$@" "$aio_image" >/dev/null
}
asql() { docker exec "$aio" sh -c '. /data/roles.env && psql "$DESKDB_OWNER_DATABASE_URL" -XAtq -v ON_ERROR_STOP=1 -c "$1"' sh "$1"; }
# aapp <sql>: the same in the database app_e2e.
aapp() { docker exec "$aio" sh -c '. /data/roles.env && psql "$DESKDB_OWNER_DATABASE_URL" -XAtq -v ON_ERROR_STOP=1 -c "\connect app_e2e" -c "$1"' sh "$1"; }
ais() { [ "$(asql "$2" 2>/dev/null)" = "$1" ]; }
aio_healthy() { docker exec "$aio" /usr/local/bin/deskdb healthcheck; }
aio_run
wait_until 180 "aio healthy" aio_healthy
ais on "show archive_mode" || die "aio: archive_mode is not on"
asql "create table public.marks (id int primary key)"
wait_until 300 "aio: a verified base backup" ais t "select exists (select from deskdb.pitr_base_backups where status = 'done' and verify = 'ok')"
asql "create database app_e2e" # after the base backup; as good as one that DeskDB makes
aapp "create table public.marks (id int primary key)"
asql "insert into public.marks values (1)"
aapp "insert into public.marks values (1)"
sleep 2
T=$(asql "select to_char(clock_timestamp() at time zone 'UTC', 'YYYY-MM-DD HH24:MI:SS.US')")
sleep 2
aapp "insert into public.marks values (2)"
seg=$(asql "insert into public.marks values (2); select pg_walfile_name(pg_current_wal_insert_lsn())" | tail -n 1)
# archive_timeout (5 s) finishes the segment; the shipper takes it from there.
wait_until 120 "aio: $seg shipped" ais t "select exists (select from deskdb.pitr_segments where name >= '$seg' and shipped_at is not null)"

say "all-in-one: maintenance mode, deskdb restore --to '$T', normal start"
docker rm -f "$aio" >/dev/null
aio_run -e AIO_MODE=maintenance
wait_until 120 "aio postgres up" docker exec "$aio" pg_isready -q -h /run/postgresql
docker exec "$aio" deskdb restore --to "$T" --yes
docker rm -f "$aio" >/dev/null
aio_run
wait_until 300 "aio healthy after the restore" aio_healthy
got=$(asql "select string_agg(id::text, ',' order by id) from public.marks")
[ "$got" = 1 ] || die "aio: marks after the restore: '$got', want '1'"
got=$(aapp "select string_agg(id::text, ',' order by id) from public.marks")
[ "$got" = 1 ] || die "aio: marks in the app database after the restore: '$got', want '1'"
echo "all-in-one restored: marks = $got"
say "point-in-time recovery end to end: passed"
