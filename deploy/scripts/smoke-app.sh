#!/bin/sh
# Smoke test of the app image (the one compose.yml runs) with a PostgreSQL container: the image's
# /data must be writable by its non-root user in a fresh named volume, with a read-only root
# filesystem. Checks /readyz (its storage check creates /data/attachments), then writes a backup
# into /data with `deskdb backup`, which runs pg_dump from the image. Without a writable /data both
# fail. Before that it checks that the image's pg_dump and pg_restore load all their libraries and
# are at least as new as the server.
# Usage: smoke-app.sh <image>
set -eu
image="${1:?usage: smoke-app.sh <image>}"
suffix="$$"
net="deskdb-app-smoke-$suffix"
pg="$net-pg"
app="$net-app"
vol="$net-data"
port="${SMOKE_PORT:-18081}"
pgimage="${SMOKE_POSTGRES_IMAGE:-postgres:19-alpine}"
# The bootstrap superuser only creates the roles (deploy/postgres-init); the app connects as
# deskdb_app and deskdb_owner, as compose.yml does.
app_url="postgres://deskdb_app:smoke-app@$pg:5432/deskdb?sslmode=disable"
owner_url="postgres://deskdb_owner:smoke-owner@$pg:5432/deskdb?sslmode=disable"
init_dir="$(cd "$(dirname "$0")/.." && pwd)/postgres-init"

cleanup() {
	docker rm -f "$app" "$pg" >/dev/null 2>&1 || true
	docker volume rm -f "$vol" >/dev/null 2>&1 || true
	docker network rm "$net" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker network create "$net" >/dev/null
docker volume create "$vol" >/dev/null
docker run -d --name "$pg" --network "$net" \
	-e POSTGRES_USER=deskdb -e POSTGRES_PASSWORD=smoke -e POSTGRES_DB=deskdb \
	-e DESKDB_APP_PASSWORD=smoke-app -e DESKDB_OWNER_PASSWORD=smoke-owner \
	-e POSTGRES_INITDB_ARGS="--locale-provider=builtin --builtin-locale=C.UTF-8" \
	-v "$init_dir:/docker-entrypoint-initdb.d:ro" \
	"$pgimage" >/dev/null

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

# The same restrictions as compose.yml.
run_app() {
	docker run --network "$net" --user 65532:65532 --read-only --cap-drop ALL \
		--security-opt no-new-privileges:true --tmpfs /tmp:rw,noexec,nosuid,size=64m \
		-v "$vol:/data" \
		-e DESKDB_ENV=production -e DESKDB_PROFILE=standard \
		-e DESKDB_PUBLIC_ORIGIN="http://localhost:$port" \
		-e DESKDB_DATABASE_URL="$app_url" -e DESKDB_OWNER_DATABASE_URL="$owner_url" -e DESKDB_DATA_DIR=/data \
		"$@"
}

echo "migrating (fresh database)"
run_app --rm "$image" migrate --yes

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

echo "checking the roles"
# (the bootstrap superuser reads every session; the image trusts its local socket)
supers=$(docker exec "$pg" psql -U deskdb -d deskdb -Atc "SELECT count(*) FROM pg_stat_activity a JOIN pg_roles r ON r.rolname = a.usename WHERE a.application_name = 'deskdb' AND r.rolsuper")
users=$(docker exec "$pg" psql -U deskdb -d deskdb -Atc "SELECT string_agg(DISTINCT usename, ',') FROM pg_stat_activity WHERE application_name = 'deskdb'")
[ "$supers" = 0 ] && case "$users" in *deskdb_app*) true ;; *) false ;; esac || {
	echo "the server must connect as deskdb_app and never as a superuser (sessions: '$users', superusers: $supers)" >&2
	exit 1
}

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
run_app --rm "$image" backup --output /data/smoke-backup.tar.gz || {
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
echo "app image smoke test passed"
