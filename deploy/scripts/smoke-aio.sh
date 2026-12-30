#!/bin/sh
# Smoke test of the all-in-one image: it starts, prints the setup token, passes /readyz, has no
# TCP listener for PostgreSQL, runs with the pi profile settings, connects as the least-privilege
# roles (never a superuser, no trusted socket), and stops cleanly on SIGTERM.
# Prints the idle memory. Without --fallback it then checks the network endpoint in a second
# container (DESKDB_POSTGRES_PORT, docs/POSTGRES.md), and that a start grants deskdb_owner again
# what database logins need when a cluster lacks it.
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
net="$name-endpoint"
pgport="${SMOKE_POSTGRES_PORT:-15433}"
tmp=$(mktemp -d)

cleanup() {
	docker rm -f "$name" "$net" >/dev/null 2>&1 || true
	docker volume rm -f "$name-data" "$net-data" >/dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

docker volume create "$name-data" >/dev/null
# The recommended hardening: read-only root, only the capabilities the entrypoint needs to start
# PostgreSQL and DeskDB as separate users, tmpfs for /tmp and the socket.
docker run -d --name "$name" \
	--read-only --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add KILL --cap-add SETGID --cap-add SETUID --security-opt no-new-privileges:true \
	--tmpfs /tmp:rw,noexec,nosuid,size=64m \
	--tmpfs /run/postgresql:rw,nosuid,uid=70,gid=70,mode=0750 \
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
# psql connects as deskdb_owner with the URL the entrypoint stored in /data/roles.env.
pgsql() { docker exec "$name" sh -c '. /data/roles.env && psql "$DESKDB_OWNER_DATABASE_URL" -tAc "$1"' sh "$1"; }
pgshow() { pgsql "SHOW $1" | tr -d '[:space:]'; }
for pair in max_connections=20 shared_buffers=32MB checkpoint_timeout=15min; do
	got=$(pgshow "${pair%%=*}")
	[ "$got" = "${pair#*=}" ] || {
		echo "${pair%%=*} is $got, want ${pair#*=}" >&2
		docker logs "$name" >&2
		exit 1
	}
done
# The roles (M5-S09): the server runs as deskdb_app, no role is a superuser, and the socket
# asks for a password (no trust line in the file that PostgreSQL reads).
docker exec "$name" test "$(docker exec "$name" stat -c %a /data/roles.env)" = 600 || {
	echo "/data/roles.env is not mode 0600" >&2
	exit 1
}
# Each role sees its own sessions only, so ask as deskdb_app: the server's pool is its sessions.
appsql() { docker exec "$name" sh -c '. /data/roles.env && psql "$DESKDB_DATABASE_URL" -tAc "$1"' sh "$1"; }
[ "$(appsql "SELECT current_user || ',' || rolsuper::text FROM pg_roles WHERE rolname = current_user")" = "deskdb_app,false" ] || {
	echo "the app role is not deskdb_app, or is a superuser" >&2
	exit 1
}
sessions=$(appsql "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'deskdb' AND usename = 'deskdb_app'")
[ "$sessions" -ge 1 ] || {
	echo "the server holds no session as deskdb_app" >&2
	exit 1
}
if docker exec "$name" psql -h /run/postgresql -U deskdb -d postgres -w -c 'SELECT 1' >/dev/null 2>&1; then
	echo "the bootstrap superuser can still connect" >&2
	exit 1
fi
hba=$(docker exec "$name" cat /run/postgresql/pg_hba.conf)
case "$hba" in
*trust*) echo "pg_hba allows trust: $hba" >&2 && exit 1 ;;
esac
echo "database roles in use (deskdb_app sessions: $sessions; no trust, superuser locked)"
# M5 review S1: serve has no owner URL in its environment, and deskdb maintain runs as deskdb_owner.
# Read as the app's own user: root in the container has no CAP_SYS_PTRACE.
serve_env=$(docker exec -u 65532:70 "$name" sh -c 'for p in /proc/[0-9]*; do
	if tr "\0" " " <"$p/cmdline" 2>/dev/null | grep -q "deskdb.real serve"; then tr "\0" "\n" <"$p/environ"; fi
done')
case "$serve_env" in
"") echo "no serve process found" >&2 && exit 1 ;;
*DESKDB_OWNER_DATABASE_URL*) echo "serve holds DESKDB_OWNER_DATABASE_URL" >&2 && exit 1 ;;
esac
docker exec "$name" sh -c 'for p in /proc/[0-9]*; do tr "\0" " " <"$p/cmdline" 2>/dev/null; echo; done' | grep -q "deskdb.real maintain" || {
	echo "deskdb maintain does not run" >&2
	docker logs "$name" >&2
	exit 1
}
[ "$(pgsql "SELECT count(*) > 0 FROM pg_stat_activity WHERE application_name = 'deskdb' AND usename = 'deskdb_owner'")" = t ] || {
	echo "deskdb maintain holds no session as deskdb_owner" >&2
	exit 1
}
echo "serve has no owner URL; deskdb maintain runs as deskdb_owner"
# PostgreSQL and DeskDB run as separate users: postgres as 70, serve and maintain as 65532 (in
# group 70), and none of them keeps a capability. The app cannot read the cluster or rewrite the
# socket's pg_hba.conf; PostgreSQL cannot read the app's secrets and holds none in its environment.
procs=$(docker exec "$name" sh -c 'for p in /proc/[0-9]*; do
	c=$(tr "\0" " " <"$p/cmdline" 2>/dev/null) || continue
	[ -n "$c" ] || continue
	printf "%s|%s|%s\n" "$(awk "/^Uid:/ { print \$2 }" "$p/status")" "$(awk "/^CapEff:/ { print \$2 }" "$p/status")" "$c"
done')
check_uid() {
	line=$(printf '%s\n' "$procs" | grep -m1 "$1") || { echo "no process matches $1" >&2 && exit 1; }
	case "$line" in
	"$2|0000000000000000|"*) ;;
	*) echo "want uid $2 and no capabilities for $1, got: $line" >&2 && exit 1 ;;
	esac
}
check_uid "deskdb.real serve" 65532
check_uid "deskdb.real maintain" 65532
check_uid "postgres -D" 70
check_uid "postgres: .*checkpointer" 70
if docker exec -u 65532:70 "$name" ls /data/pg >/dev/null 2>&1; then
	echo "the app user can read the cluster in /data/pg" >&2
	exit 1
fi
if docker exec -u 65532:70 "$name" sh -c ': >>/run/postgresql/pg_hba.conf' 2>/dev/null; then
	echo "the app user can write the socket's pg_hba.conf" >&2
	exit 1
fi
for f in /data/roles.env /data/secret.key /data/replication.env; do
	if docker exec -u 70:70 "$name" cat "$f" >/dev/null 2>&1; then
		echo "the postgres user can read $f" >&2
		exit 1
	fi
done
pg_env=$(docker exec -u 70:70 "$name" sh -c 'for p in /proc/[0-9]*; do
	if tr "\0" " " <"$p/cmdline" 2>/dev/null | grep -q "^postgres -D"; then tr "\0" "\n" <"$p/environ"; fi
done')
case "$pg_env" in
"") echo "no postmaster process found" >&2 && exit 1 ;;
*DESKDB_*) echo "postgres holds DeskDB settings in its environment" >&2 && exit 1 ;;
esac
echo "PostgreSQL runs as uid 70 and DeskDB as uid 65532, without capabilities"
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
docker logs "$name" 2>&1 | grep -q 'stopping deskdb maintain' || {
	echo "deskdb maintain was not stopped by the entrypoint" >&2
	exit 1
}
docker logs "$name" 2>&1 | grep -q 'stopping postgres' || {
	echo "PostgreSQL was not stopped by the entrypoint" >&2
	exit 1
}
if [ "$fallback" = 0 ]; then
	echo "checking the network endpoint (DESKDB_POSTGRES_PORT)"
	docker volume create "$net-data" >/dev/null
	docker run -d --name "$net" \
		--read-only --cap-drop ALL --cap-add CHOWN --cap-add DAC_OVERRIDE --cap-add FOWNER --cap-add KILL --cap-add SETGID --cap-add SETUID --security-opt no-new-privileges:true \
		--tmpfs /tmp:rw,noexec,nosuid,size=64m \
		--tmpfs /run/postgresql:rw,nosuid,uid=70,gid=70,mode=0750 \
		-v "$net-data:/data" \
		-e DESKDB_PUBLIC_ORIGIN="http://localhost:$port" -e DESKDB_POSTGRES_PORT="$pgport" \
		-p "127.0.0.1:$port:8080" -p "127.0.0.1:$pgport:$pgport" "$image" >/dev/null
	wait_ready() {
		i=0
		until curl -fsS "http://127.0.0.1:$port/readyz" >/dev/null 2>&1; do
			i=$((i + 1))
			if [ "$i" -gt 90 ] || [ "$(docker inspect -f '{{.State.Running}}' "$net")" != true ]; then
				echo "/readyz did not pass with DESKDB_POSTGRES_PORT" >&2
				docker logs "$net" >&2
				exit 1
			fi
			sleep 1
		done
	}
	wait_ready
	as_owner() { docker exec "$net" sh -c '. /data/roles.env && psql "$DESKDB_OWNER_DATABASE_URL" -v ON_ERROR_STOP=1 -tAc "$1"' sh "$1"; }
	as_owner "CREATE ROLE deskdb_c_smokeread234 LOGIN PASSWORD 'smoke-read'" >/dev/null
	as_owner "GRANT CONNECT ON DATABASE deskdb TO deskdb_c_smokeread234" >/dev/null
	# As `deskdb maintain` (uid 65532) writes it.
	docker exec -u 65532:70 "$net" sh -c 'printf "hostssl deskdb /^deskdb_c_ all scram-sha-256\n" >"$1"' sh /data/pg_hba.d/pgconn.conf
	[ "$(as_owner 'SELECT pg_reload_conf()')" = t ] || {
		echo "deskdb_owner cannot reload the configuration" >&2
		exit 1
	}
	sleep 1
	docker exec "$net" cat /data/pgtls/ca.crt >"$tmp/ca.crt"
	chmod 0755 "$tmp"
	chmod 0644 "$tmp/ca.crt"
	outside() { # user password sslmode
		docker run --rm --network host -v "$tmp/ca.crt:/ca.crt:ro" --entrypoint psql "$image" -Atc \
			'SELECT version FROM pg_stat_ssl WHERE pid = pg_backend_pid()' \
			"host=127.0.0.1 port=$pgport dbname=deskdb user=$1 password=$2 sslrootcert=/ca.crt sslmode=$3" 2>&1
	}
	got=$(outside deskdb_c_smokeread234 smoke-read verify-full) && [ "$got" = TLSv1.3 ] || {
		echo "a read login cannot connect over TLS 1.3: $got" >&2
		docker logs "$net" >&2
		exit 1
	}
	app_pw=$(docker exec "$net" sh -c '. /data/roles.env && echo "$DESKDB_DATABASE_URL"' | sed 's#.*deskdb_app:\([^@]*\)@.*#\1#')
	for attempt in "deskdb_c_smokeread234 smoke-read disable" "deskdb_app $app_pw verify-full"; do
		# shellcheck disable=SC2086  # three words: user, password, sslmode
		if got=$(outside $attempt); then
			echo "PostgreSQL accepted '${attempt%% *}' (sslmode ${attempt##* }) over the network" >&2
			exit 1
		fi
		case "$got" in
		*"pg_hba.conf rejects"*) ;;
		*) echo "${attempt%% *} was refused for another reason: $got" >&2 && exit 1 ;;
		esac
	done
	echo "network endpoint: the read login connects with TLS 1.3; plain text and deskdb_app are refused"

	# A cluster from before database logins: the next start grants again, in single-user mode.
	docker stop -t 30 "$net" >/dev/null
	echo "ALTER ROLE deskdb_owner NOCREATEROLE; REVOKE EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() FROM deskdb_owner; REVOKE SET ON PARAMETER temp_file_limit FROM deskdb_owner; GRANT EXECUTE ON FUNCTION lo_create(oid) TO PUBLIC;" |
		docker run --rm -i --user 70:70 -v "$net-data:/data" --entrypoint postgres "$image" --single -D /data/pg deskdb >/dev/null
	docker run --rm --user 0:0 -v "$net-data:/data" --entrypoint rm "$image" /data/pgconn.grants.2
	docker start "$net" >/dev/null
	wait_ready
	[ "$(as_owner "SELECT rolcreaterole AND has_function_privilege('pg_reload_conf()', 'execute') AND has_parameter_privilege('temp_file_limit', 'set') AND NOT has_function_privilege('lo_create(oid)', 'execute') FROM pg_roles WHERE rolname = current_user")" = t ] || {
		echo "the start did not grant deskdb_owner again" >&2
		docker logs "$net" >&2
		exit 1
	}
	echo "a start grants deskdb_owner what database logins need"
fi
echo "smoke test passed"
