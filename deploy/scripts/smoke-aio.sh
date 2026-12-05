#!/bin/sh
# Smoke test of the all-in-one image: it starts, prints the setup token, passes /readyz, has no
# TCP listener for PostgreSQL, runs with the pi profile settings, and stops cleanly on SIGTERM.
# Prints the idle memory.
#
# Usage: smoke-aio.sh <image> [--fallback]
#   --fallback  forces the entrypoint's built-in fallback settings (AIO_FORCE_FALLBACK_PROFILE=1)
#               instead of `deskdb config --postgres`, and checks that they are applied.
set -eu
image="${1:?usage: smoke-aio.sh <image> [--fallback]}"
fallback=0
[ "${2:-}" = "--fallback" ] && fallback=1
name="deskdb-aio-smoke-$$"
port="${SMOKE_PORT:-18080}"

cleanup() {
	docker rm -f "$name" >/dev/null 2>&1 || true
	docker volume rm -f "$name-data" >/dev/null 2>&1 || true
}
trap cleanup EXIT

docker volume create "$name-data" >/dev/null
# The recommended hardening: read-only root, no capabilities, tmpfs for /tmp and the socket.
docker run -d --name "$name" \
	--read-only --cap-drop ALL --security-opt no-new-privileges:true \
	--tmpfs /tmp:rw,noexec,nosuid,size=64m \
	--tmpfs /run/postgresql:rw,nosuid,uid=70,gid=70,mode=0700 \
	-v "$name-data:/data" \
	-e DESKDB_PUBLIC_ORIGIN="http://localhost:$port" \
	-e AIO_FORCE_FALLBACK_PROFILE="$([ "$fallback" = 1 ] && echo 1 || echo 0)" \
	-p "127.0.0.1:$port:8080" "$image" >/dev/null

echo "waiting for /readyz"
i=0
until curl -fsS "http://127.0.0.1:$port/readyz" >/dev/null 2>&1; do
	i=$((i + 1))
	if [ "$i" -gt 90 ] || [ "$(docker inspect -f '{{.State.Running}}' "$name")" != true ]; then
		echo "/readyz did not pass" >&2
		docker logs "$name" >&2
		exit 1
	fi
	sleep 1
done
echo "/readyz passed after ${i}s"

docker logs "$name" 2>&1 | grep -q 'no admin account yet' || {
	echo "the setup token was not printed on first start" >&2
	docker logs "$name" >&2
	exit 1
}
echo "setup token printed"

if docker exec "$name" sh -c 'netstat -ltn 2>/dev/null | grep -q ":5432 "'; then
	echo "PostgreSQL listens on TCP port 5432" >&2
	exit 1
fi
echo "PostgreSQL has no TCP listener"

# The profile settings reached PostgreSQL: the same values whichever path produced them.
pgshow() { docker exec "$name" psql -h /run/postgresql -U deskdb -d deskdb -tAc "SHOW $1" | tr -d '[:space:]'; }
for pair in max_connections=20 shared_buffers=32MB checkpoint_timeout=15min; do
	got=$(pgshow "${pair%%=*}")
	[ "$got" = "${pair#*=}" ] || {
		echo "${pair%%=*} is $got, want ${pair#*=}" >&2
		docker logs "$name" >&2
		exit 1
	}
done
wal=$(pgshow wal_compression)
case "$wal" in
off | "") echo "wal_compression is '$wal', want a compression method" >&2 && exit 1 ;;
esac
echo "profile settings applied (wal_compression=$wal)"
if [ "$fallback" = 1 ]; then
	docker logs "$name" 2>&1 | grep -q 'built-in fallback PostgreSQL settings' || {
		echo "the fallback path was not taken" >&2
		docker logs "$name" >&2
		exit 1
	}
	# The fallback sets wal_compression=on. Since PostgreSQL 19, "on" means the first of zstd, lz4
	# and pglz that the build has, so any method is right here (off was refused above).
	echo "fallback settings in use"
elif docker logs "$name" 2>&1 | grep -q 'built-in fallback PostgreSQL settings'; then
	echo "deskdb config --postgres failed and the fallback was used" >&2
	docker logs "$name" >&2
	exit 1
fi

sleep 10 # let the start-up work settle before measuring
mem=$(docker stats --no-stream --format '{{.MemUsage}}' "$name")
echo "idle memory (whole container): $mem"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
	echo "- all-in-one idle memory: $mem" >>"$GITHUB_STEP_SUMMARY"
fi

start=$(date +%s)
docker stop -t 30 "$name" >/dev/null
code=$(docker inspect -f '{{.State.ExitCode}}' "$name")
echo "stopped in $(($(date +%s) - start))s with exit code $code"
[ "$code" = 0 ] || {
	docker logs "$name" >&2
	echo "unclean shutdown" >&2
	exit 1
}
docker logs "$name" 2>&1 | grep -q 'stopping postgres' || {
	echo "PostgreSQL was not stopped by the entrypoint" >&2
	exit 1
}
echo "smoke test passed"
