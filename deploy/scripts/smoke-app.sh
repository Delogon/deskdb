#!/bin/sh
# Smoke test of the app image (the one compose.yml runs) with a PostgreSQL container: the image's
# /data must be writable by its non-root user in a fresh named volume, with a read-only root
# filesystem. Checks /readyz (its storage check creates /data/attachments), then writes a backup
# into /data with `deskdb backup`, which runs pg_dump from the image. Without a writable /data both
# fail. Before that it checks that the image's pg_dump and pg_restore load all their libraries and
# are at least as new as the server.
# M5-S14: the link to PostgreSQL is TLS 1.3 with the hybrid key exchange group, as compose.yml sets
# it up: this script makes the certificate with the image's `pg-tls-init`, starts PostgreSQL with the
# same flags and pg_hba.conf, connects with sslmode=verify-full, and asserts what can be observed:
# pg_stat_ssl (ssl, TLS version, cipher) for the app's sessions and for a running pg_dump, and the
# negotiated group of the server with `openssl s_client` where the PostgreSQL image has the openssl
# command. The group of a session is not in pg_stat_ssl (see docs/OPERATIONS.md).
# Last, the network endpoint (docs/POSTGRES.md): compose.yml with compose.postgres-port.yml, a read
# login connecting over TLS 1.3 from outside the compose network, and the rejection of plain text
# and of DeskDB's own roles from there.
# Usage: smoke-app.sh <image>
set -eu
image="${1:?usage: smoke-app.sh <image>}"
suffix="$$"
net="deskdb-app-smoke-$suffix"
pg="$net-pg"
app="$net-app"
maint="$net-maintain"
vol="$net-data"
port="${SMOKE_PORT:-18081}"
pgimage="${SMOKE_POSTGRES_IMAGE:-postgres:19-alpine}"
# The bootstrap superuser only creates the roles (deploy/postgres-init); the server connects as
# deskdb_app and the maintenance process (and migrate, backup) as deskdb_owner, as compose.yml does.
app_url="postgres://deskdb_app:smoke-app@postgres:5432/deskdb?sslmode=verify-full&sslrootcert=/pgtls/ca.crt"
owner_url="postgres://deskdb_owner:smoke-owner@postgres:5432/deskdb?sslmode=verify-full&sslrootcert=/pgtls/ca.crt"
deploy_dir="$(cd "$(dirname "$0")/.." && pwd)"
init_dir="$deploy_dir/postgres-init"
hba_file="$deploy_dir/postgres-conf/pg_hba.conf"
tlsvol="$net-tls"
endpoint="$net-endpoint" # the compose project of the network endpoint check
pgport="${SMOKE_POSTGRES_PORT:-15432}"

# compose.yml with the port overlay, as an operator runs it.
endpoint_compose() {
	DESKDB_IMAGE="$image" DESKDB_PUBLIC_ORIGIN="http://localhost:$port" DESKDB_POSTGRES_PORT="$pgport" \
		POSTGRES_PASSWORD=smoke DESKDB_APP_PASSWORD=smoke-app DESKDB_OWNER_PASSWORD=smoke-owner \
		docker compose -p "$endpoint" -f "$deploy_dir/compose.yml" -f "$deploy_dir/compose.postgres-port.yml" "$@"
}

cleanup() {
	endpoint_compose down -v --remove-orphans >/dev/null 2>&1 || true
	docker rm -f "$app" "$maint" "$pg" >/dev/null 2>&1 || true
	docker rm -f "$net-dump" >/dev/null 2>&1 || true
	docker volume rm -f "$vol" "$tlsvol" >/dev/null 2>&1 || true
	docker network rm "$net" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker network create "$net" >/dev/null
docker volume create "$vol" >/dev/null
docker volume create "$tlsvol" >/dev/null

echo "making the PostgreSQL certificate (pg-tls-init, as compose.yml runs it)"
tls_init() {
	docker run --rm --user 0:0 --read-only --cap-drop ALL --cap-add CHOWN \
		--security-opt no-new-privileges:true -v "$tlsvol:/pgtls" "$image" \
		pg-tls-init --dir /pgtls --hosts postgres --owner-uid 70
}
tls_init
# A second run must leave the certificates alone (compose runs the step on every `up`).
tls_init | grep -q 'are current' || {
	echo "pg-tls-init changed current certificates on a second run" >&2
	exit 1
}

docker run -d --name "$pg" --network "$net" --network-alias postgres \
	-e POSTGRES_USER=deskdb -e POSTGRES_PASSWORD=smoke -e POSTGRES_DB=deskdb \
	-e DESKDB_APP_PASSWORD=smoke-app -e DESKDB_OWNER_PASSWORD=smoke-owner \
	-e POSTGRES_INITDB_ARGS="--locale-provider=builtin --builtin-locale=C.UTF-8" \
	-v "$init_dir:/docker-entrypoint-initdb.d:ro" \
	-v "$hba_file:/etc/deskdb/pg_hba.conf:ro" -v "$tlsvol:/pgtls:ro" \
	"$pgimage" postgres -c ssl=on -c ssl_cert_file=/pgtls/server.crt -c ssl_key_file=/pgtls/server.key \
	-c ssl_min_protocol_version=TLSv1.3 -c "ssl_groups=${SMOKE_SSL_GROUPS:-X25519MLKEM768}" \
	-c hba_file=/etc/deskdb/pg_hba.conf >/dev/null

echo "waiting for postgres"
i=0
# Over TCP, not the Unix socket: during its first start the image runs a temporary server for the
# init scripts that listens on the socket only, then stops it. A socket check can pass against that
# temporary server and the app then finds nothing listening.
until docker exec "$pg" pg_isready -q -h 127.0.0.1 -U deskdb -d deskdb >/dev/null 2>&1; do
	i=$((i + 1))
	[ "$i" -le 60 ] || {
		echo "postgres did not become ready" >&2
		docker logs "$pg" >&2
		exit 1
	}
	sleep 1
done

# The same restrictions as compose.yml. The host name in the URLs is the service name, so the
# container's name is $pg and the alias "postgres" is what the certificate says.
run_app() {
	docker run --network "$net" --user 65532:65532 --read-only --cap-drop ALL \
		--security-opt no-new-privileges:true --tmpfs /tmp:rw,noexec,nosuid,size=64m \
		-v "$vol:/data" -v "$tlsvol:/pgtls:ro" \
		-e DESKDB_ENV=production -e DESKDB_PROFILE=standard \
		-e DESKDB_PUBLIC_ORIGIN="http://localhost:$port" \
		-e DESKDB_DATABASE_URL="$app_url" -e DESKDB_DATA_DIR=/data \
		"$@"
}
# The owner role's URL, which only the maintenance process and the commands get (M5 review S1).
run_owner() { run_app -e DESKDB_OWNER_DATABASE_URL="$owner_url" "$@"; }

echo "migrating (fresh database)"
run_owner --rm "$image" migrate --yes

echo "checking that serve refuses the owner URL"
if out=$(run_owner --rm "$image" serve 2>&1); then
	echo "serve started with DESKDB_OWNER_DATABASE_URL" >&2
	exit 1
fi
case "$out" in *DESKDB_OWNER_DATABASE_URL*) true ;; *) echo "serve failed for another reason: $out" >&2 && exit 1 ;; esac

run_app -d --name "$app" -e DESKDB_ADDR=0.0.0.0:8080 -p "127.0.0.1:$port:8080" "$image" serve >/dev/null

echo "waiting for /readyz"
i=0
until curl -fsS "http://127.0.0.1:$port/readyz" >/dev/null 2>&1; do
	i=$((i + 1))
	if [ "$i" -gt 60 ] || [ "$(docker inspect -f '{{.State.Running}}' "$app")" != true ]; then
		echo "/readyz did not pass (is /data writable by uid 65532?)" >&2
		curl -sS "http://127.0.0.1:$port/readyz" >&2 || true
		docker logs "$app" >&2
		exit 1
	fi
	sleep 1
done
echo "/readyz passed after ${i}s"

echo "starting deskdb maintain (the owner's jobs)"
run_owner -d --name "$maint" "$image" maintain >/dev/null
i=0
until [ "$(docker exec "$pg" psql -U deskdb -d deskdb -Atc "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'deskdb' AND usename = 'deskdb_owner'")" -ge 1 ]; do
	i=$((i + 1))
	if [ "$i" -gt 30 ] || [ "$(docker inspect -f '{{.State.Running}}' "$maint")" != true ]; then
		echo "deskdb maintain did not connect as deskdb_owner" >&2
		docker logs "$maint" >&2
		exit 1
	fi
	sleep 1
done
echo "deskdb maintain runs as deskdb_owner"

echo "checking the roles"
# (the bootstrap superuser reads every session; the image trusts its local socket)
supers=$(docker exec "$pg" psql -U deskdb -d deskdb -Atc "SELECT count(*) FROM pg_stat_activity a JOIN pg_roles r ON r.rolname = a.usename WHERE a.application_name = 'deskdb' AND r.rolsuper")
users=$(docker exec "$pg" psql -U deskdb -d deskdb -Atc "SELECT string_agg(DISTINCT usename, ',') FROM pg_stat_activity WHERE application_name = 'deskdb'")
[ "$supers" = 0 ] && case "$users" in *deskdb_app*) true ;; *) false ;; esac || {
	echo "the server must connect as deskdb_app and never as a superuser (sessions: '$users', superusers: $supers)" >&2
	exit 1
}

echo "checking the TLS of the database link"
sql() { docker exec "$pg" psql -U deskdb -d deskdb -Atc "$1"; }
sessions=$(sql "SELECT count(*) FROM pg_stat_activity a JOIN pg_stat_ssl s USING (pid) WHERE a.application_name = 'deskdb'")
notls=$(sql "SELECT count(*) FROM pg_stat_activity a LEFT JOIN pg_stat_ssl s USING (pid) WHERE a.application_name = 'deskdb' AND NOT coalesce(s.ssl, false)")
versions=$(sql "SELECT string_agg(DISTINCT s.version, ',') FROM pg_stat_activity a JOIN pg_stat_ssl s USING (pid) WHERE a.application_name = 'deskdb'")
echo "app sessions: $sessions, without TLS: $notls, protocol: $versions"
sql "SELECT a.usename, s.ssl, s.version, s.cipher, s.bits FROM pg_stat_activity a JOIN pg_stat_ssl s USING (pid) WHERE a.application_name = 'deskdb'"
[ "$sessions" -ge 1 ] && [ "$notls" = 0 ] && [ "$versions" = TLSv1.3 ] || {
	echo "every connection of the app must use TLSv1.3 (pg_stat_ssl)" >&2
	exit 1
}
echo "columns of pg_stat_ssl in this PostgreSQL: $(sql "SELECT string_agg(attname, ',' ORDER BY attnum) FROM pg_attribute WHERE attrelid = 'pg_stat_ssl'::regclass AND attnum > 0")"
# The negotiated group is not a pg_stat_ssl column (as of PostgreSQL 18; the list above shows it for
# this server). It is observed on the wire with openssl, if the PostgreSQL image has the command.
if docker exec "$pg" sh -c 'command -v openssl' >/dev/null 2>&1; then
	docker exec "$pg" sh -c 'openssl version'
	out=$(docker exec "$pg" sh -c 'echo | openssl s_client -starttls postgres -connect 127.0.0.1:5432 -tls1_3 -groups X25519MLKEM768 2>&1' || true)
	echo "$out" | grep -E 'Protocol|Negotiated TLS1.3 group|Server Temp Key|Peer Temp Key' || true
	echo "$out" | grep -q 'Negotiated TLS1.3 group: X25519MLKEM768' || {
		echo "the server did not negotiate X25519MLKEM768" >&2
		echo "$out" >&2
		exit 1
	}
	if docker exec "$pg" sh -c 'echo | openssl s_client -starttls postgres -connect 127.0.0.1:5432 -tls1_2 2>&1' | grep -q 'BEGIN CERTIFICATE'; then
		echo "the server accepted TLS 1.2" >&2
		exit 1
	fi
	echo "X25519MLKEM768 negotiated, TLS 1.2 refused (openssl s_client in the PostgreSQL image)"
else
	echo "NOTE: no openssl command in $pgimage; the negotiated group is not observed in this run"
fi

echo "checking that pg_dump negotiates TLS 1.3 (a session held open by a lock)"
docker exec -d "$pg" psql -U deskdb -d deskdb -c "BEGIN; LOCK TABLE deskdb.schema_migrations IN ACCESS EXCLUSIVE MODE; SELECT pg_sleep(20); COMMIT;"
sleep 2
docker run -d --name "$net-dump" --network "$net" --user 65532:65532 -v "$tlsvol:/pgtls:ro" --entrypoint pg_dump "$image" \
	--schema-only -f /dev/null "postgres://deskdb_owner:smoke-owner@postgres:5432/deskdb?sslmode=verify-full&sslrootcert=/pgtls/ca.crt" >/dev/null
i=0
dump=""
until [ -n "$dump" ]; do
	dump=$(sql "SELECT s.ssl || ' ' || s.version || ' ' || s.cipher FROM pg_stat_activity a JOIN pg_stat_ssl s USING (pid) WHERE a.application_name = 'pg_dump'")
	i=$((i + 1))
	[ "$i" -le 15 ] || { echo "no pg_dump session seen" >&2; docker logs "$net-dump" >&2; exit 1; }
	[ -n "$dump" ] || sleep 1
done
echo "pg_dump session: $dump"
case "$dump" in "true TLSv1.3 "*) true ;; *) echo "pg_dump must use TLSv1.3" >&2; exit 1 ;; esac

echo "checking that a connection without TLS is refused"
if docker run --rm --network "$net" --entrypoint psql "$pgimage" "postgres://deskdb_app:smoke-app@postgres:5432/deskdb?sslmode=disable" -c 'SELECT 1' >/dev/null 2>&1; then
	echo "PostgreSQL accepted a connection without TLS" >&2
	exit 1
fi

echo "checking pg_dump and pg_restore in the image"
for prog in pg_dump pg_restore; do
	if docker run --rm --entrypoint ldd "$image" "/usr/local/bin/$prog" | grep -q 'not found'; then
		echo "$prog in the image is missing a shared library" >&2
		docker run --rm --entrypoint ldd "$image" "/usr/local/bin/$prog" >&2
		exit 1
	fi
	docker run --rm --user 65532:65532 --read-only --entrypoint "$prog" "$image" --version
done
client_major=$(docker run --rm --entrypoint pg_dump "$image" --version | sed -n 's/^pg_dump (PostgreSQL) \([0-9][0-9]*\).*/\1/p')
server_num=$(docker exec "$pg" psql -U deskdb -d deskdb -Atc 'SHOW server_version_num')
server_major=$((server_num / 10000))
[ -n "$client_major" ] && [ "$client_major" -ge "$server_major" ] || {
	echo "pg_dump in the image is version '$client_major', older than the server ($server_major)" >&2
	exit 1
}

echo "writing a backup into /data (what scheduled backups and the pre-upgrade backup do)"
run_owner --rm "$image" backup --output /data/smoke-backup.tar.gz || {
	echo "the backup failed: is /data writable by uid 65532?" >&2
	exit 1
}

docker stop -t 30 "$app" >/dev/null
code=$(docker inspect -f '{{.State.ExitCode}}' "$app")
[ "$code" = 0 ] || {
	docker logs "$app" >&2
	echo "unclean shutdown (exit code $code)" >&2
	exit 1
}
docker stop -t 30 "$maint" >/dev/null
code=$(docker inspect -f '{{.State.ExitCode}}' "$maint")
[ "$code" = 0 ] || {
	docker logs "$maint" >&2
	echo "unclean shutdown of deskdb maintain (exit code $code)" >&2
	exit 1
}
echo "checking the network endpoint (compose.postgres-port.yml)"
endpoint_compose run --rm -T deskdb-maintain migrate --yes || {
	echo "migrating with the port overlay failed" >&2
	endpoint_compose logs postgres >&2
	exit 1
}
# A read login, made as `deskdb maintain` makes one: by deskdb_owner, which then writes the include
# file (from the maintenance container) and reloads PostgreSQL.
as_owner() {
	endpoint_compose exec -T postgres psql -v ON_ERROR_STOP=1 -Atc "$1" \
		"host=127.0.0.1 dbname=deskdb user=deskdb_owner password=smoke-owner sslmode=require"
}
as_owner "CREATE ROLE deskdb_c_smokeread234 LOGIN PASSWORD 'smoke-read'" >/dev/null
as_owner "GRANT CONNECT ON DATABASE deskdb TO deskdb_c_smokeread234" >/dev/null
endpoint_compose run --rm -T --no-deps --entrypoint sh deskdb-maintain \
	-c 'printf "hostssl deskdb /^deskdb_c_ all scram-sha-256\n" >/pghba/pgconn.conf'
[ "$(as_owner 'SELECT pg_reload_conf()')" = t ] || {
	echo "deskdb_owner cannot reload the configuration" >&2
	exit 1
}
sleep 1

# The host's network is outside the compose networks: what arrives there comes through the port.
outside() { # user password extra-connection-options
	docker run --rm --network host -v "${endpoint}_pg_tls:/pgtls:ro" --entrypoint psql "$pgimage" -Atc \
		'SELECT version FROM pg_stat_ssl WHERE pid = pg_backend_pid()' \
		"host=127.0.0.1 port=$pgport dbname=deskdb user=$1 password=$2 sslrootcert=/pgtls/ca.crt $3" 2>&1
}
got=$(outside deskdb_c_smokeread234 smoke-read sslmode=verify-full) && [ "$got" = TLSv1.3 ] || {
	echo "a read login cannot connect over TLS 1.3 from outside: $got" >&2
	endpoint_compose logs postgres >&2
	exit 1
}
refused() { # what, then the arguments of outside
	what="$1"
	shift
	if got=$(outside "$@"); then
		echo "PostgreSQL accepted $what from outside" >&2
		exit 1
	fi
	case "$got" in
	*"pg_hba.conf rejects"*) ;;
	*) echo "$what was refused for another reason: $got" >&2 && exit 1 ;;
	esac
}
refused "a connection without TLS" deskdb_c_smokeread234 smoke-read sslmode=disable
refused "deskdb_app" deskdb_app smoke-app sslmode=verify-full
refused "deskdb_owner" deskdb_owner smoke-owner sslmode=verify-full
refused "the superuser" deskdb smoke sslmode=verify-full
if outside deskdb_c_smokeread234 smoke-read "sslmode=require ssl_max_protocol_version=TLSv1.2" >/dev/null; then
	echo "PostgreSQL accepted TLS 1.2 from outside" >&2
	exit 1
fi
echo "network endpoint: the read login connects with TLS 1.3; plain text, TLS 1.2 and DeskDB's roles are refused"

echo "app image smoke test passed"
