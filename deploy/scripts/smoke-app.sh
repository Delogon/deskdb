#!/bin/sh
# Smoke test of the app image (the one compose.yml runs) with a PostgreSQL container: the image's
# /data must be writable by its non-root user in a fresh named volume, with a read-only root
# filesystem. Checks /readyz (its storage check creates /data/attachments), then writes a backup
# into /data with `deskdb backup`. Without a writable /data both fail.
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
url="postgres://deskdb:smoke@$pg:5432/deskdb?sslmode=disable"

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
	"$pgimage" >/dev/null

echo "waiting for postgres"
i=0
until docker exec "$pg" pg_isready -q -U deskdb -d deskdb >/dev/null 2>&1; do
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
		-e DESKDB_DATABASE_URL="$url" -e DESKDB_DATA_DIR=/data \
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
