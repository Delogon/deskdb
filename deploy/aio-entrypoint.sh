#!/bin/sh
# Entrypoint of the all-in-one image (deskdb-aio): PostgreSQL and DeskDB in one container.
#
#   1. Initialise the cluster on first start (one data volume, /data).
#   2. Run PostgreSQL on a Unix socket only: no TCP listener at all.
#   3. Create the database if it is missing (every start, not only after initdb).
#   4. Run `deskdb migrate --yes` (backup first), then `deskdb serve` (which prints the setup token to the log).
#   5. On SIGTERM or SIGINT stop the app first, then PostgreSQL (fast shutdown), and wait.
#      If either process dies, stop the other and exit non-zero.
#
# AIO_MODE=maintenance starts PostgreSQL only, without migrating or serving, so that
# `docker exec <container> deskdb migrate|restore` can run (docs/UPGRADING.md, docs/BACKUP.md).
#
# Configuration is the usual DESKDB_* variables; DESKDB_PUBLIC_ORIGIN is required. The database
# URL is set here and cannot be overridden. AIO_POSTGRES_ARGS adds postgres command-line options.
set -eu

DATA=/data
PGDATA="${PGDATA:-$DATA/pg}"
SOCKET_DIR=/run/postgresql
DB_USER=deskdb
DB_NAME=deskdb
PROFILE="${DESKDB_PROFILE:-pi}"

log() { printf 'aio: %s\n' "$*"; }

# ---------------------------------------------------------------------------
# PostgreSQL settings per profile.
#
# The source of truth is `deskdb config --postgres --format=flags` (docs/PROFILES.md): it prints
# `-c name=value` for the active profile. The built-in set below is only the FALLBACK for when
# that command fails. It is a copy of the `pi` profile and must stay equal to it (a Go test,
# TestAIOEntrypointFallbackEqualsPiProfile, compares the two); it names no setting that
# PostgreSQL 19 removed (io_workers is gone). Whatever the profile, the fallback uses the pi
# values, the smallest ones. AIO_FORCE_FALLBACK_PROFILE=1 takes this path on purpose (smoke test).
# ---------------------------------------------------------------------------
fallback_settings() {
	cat <<'SETTINGS'
shared_buffers=32MB
work_mem=2MB
maintenance_work_mem=16MB
effective_cache_size=256MB
max_connections=20
max_wal_size=256MB
min_wal_size=64MB
wal_buffers=1MB
autovacuum=on
autovacuum_max_workers=2
autovacuum_work_mem=16MB
autovacuum_naptime=2min
checkpoint_timeout=15min
wal_compression=on
SETTINGS
}

# The best wal_compression method this PostgreSQL build supports. The server is not running yet,
# so ask how it was built; "on" (pglz) is valid everywhere.
wal_compression_method() {
	conf=""
	if command -v pg_config >/dev/null 2>&1; then
		conf=$(pg_config --configure 2>/dev/null || true)
	fi
	case "$conf" in
	*--with-zstd*) echo zstd ;;
	*--with-lz4*) echo lz4 ;;
	*) echo on ;;
	esac
}

# Print the postgres arguments, one per line. Profile settings first, then the settings that the
# image fixes (they come last so they win): no TCP listener, a private socket.
pg_args() {
	if [ "${AIO_FORCE_FALLBACK_PROFILE:-}" != 1 ] &&
		flags=$(/usr/local/bin/deskdb config --postgres --format=flags --wal-compression="$(wal_compression_method)" 2>/dev/null) &&
		[ -n "$flags" ]; then
		printf '%s\n' "$flags"
	else
		log "using the built-in fallback PostgreSQL settings (the pi profile)" >&2
		fallback_settings | while IFS= read -r line; do
			[ -n "$line" ] && printf '%s\n%s\n' "-c" "$line"
		done
	fi
	printf '%s\n' "-c" "listen_addresses=" \
		"-c" "unix_socket_directories=$SOCKET_DIR" \
		"-c" "unix_socket_permissions=0700" \
		"-c" "log_min_messages=warning"
}

# --- preflight --------------------------------------------------------------

if [ -z "${DESKDB_PUBLIC_ORIGIN:-}" ]; then
	log "DESKDB_PUBLIC_ORIGIN is required, for example https://db.example.org" >&2
	exit 64
fi
if [ ! -w "$DATA" ]; then
	log "$DATA is not writable by uid $(id -u): mount a volume there that this user can write" >&2
	exit 73
fi
if [ ! -d "$SOCKET_DIR" ] || [ ! -w "$SOCKET_DIR" ]; then
	log "$SOCKET_DIR must be writable (with a read-only root filesystem mount a tmpfs there)" >&2
	exit 73
fi
mkdir -p "$DATA/files"

# The master key for stored secrets lives on the data volume unless the operator provides one
# (the `deskdb` wrapper of the image defaults DESKDB_SECRET_KEY_FILE to /data/secret.key when
# neither variable is set, so that `docker exec` works too; DESKDB_SECRET_KEY takes its place).
if [ -z "${DESKDB_SECRET_KEY:-}" ]; then
	DESKDB_SECRET_KEY_FILE="${DESKDB_SECRET_KEY_FILE:-$DATA/secret.key}"
	if [ ! -s "$DESKDB_SECRET_KEY_FILE" ]; then
		log "generating the secret key at $DESKDB_SECRET_KEY_FILE"
		(umask 077 && /usr/local/bin/deskdb secret-key >"$DESKDB_SECRET_KEY_FILE")
	fi
	export DESKDB_SECRET_KEY_FILE
else
	unset DESKDB_SECRET_KEY_FILE # the two settings exclude each other; the key in the environment wins
fi

# The app commands (including `config --postgres`) read this environment.
DESKDB_DATABASE_URL="postgres://$DB_USER@/$DB_NAME?host=$SOCKET_DIR&sslmode=disable"
DESKDB_ENV="${DESKDB_ENV:-production}"
DESKDB_DATA_DIR="$DATA/files"
DESKDB_PROFILE="$PROFILE"
# The all-in-one image migrates itself, after a backup (docs/UPGRADING.md).
DESKDB_AUTO_MIGRATE="${DESKDB_AUTO_MIGRATE:-true}"
export DESKDB_DATABASE_URL DESKDB_ENV DESKDB_DATA_DIR DESKDB_PROFILE DESKDB_AUTO_MIGRATE

# --- first start: initialise the cluster -------------------------------------

if [ ! -s "$PGDATA/PG_VERSION" ]; then
	log "initialising a new PostgreSQL cluster in $PGDATA"
	# Local socket only; no password because the socket directory is private to this user.
	# A cluster directory that does not exist yet is built under a temporary name and renamed, so
	# that a killed initdb cannot leave a half-built cluster that the next start takes for a real one.
	if [ ! -e "$PGDATA" ]; then
		INIT_DIR="$PGDATA.init"
		rm -rf "$INIT_DIR"
		mkdir -p "$INIT_DIR"
		chmod 0700 "$INIT_DIR"
		initdb -D "$INIT_DIR" -U "$DB_USER" --encoding=UTF8 --auth-local=trust --auth-host=reject >/dev/null
		mv "$INIT_DIR" "$PGDATA"
	else
		chmod 0700 "$PGDATA"
		initdb -D "$PGDATA" -U "$DB_USER" --encoding=UTF8 --auth-local=trust --auth-host=reject >/dev/null
	fi
fi

# --- processes -----------------------------------------------------------------

PG_PID=""
APP_PID=""
STOPPING=0

stop_all() {
	STOPPING=1
	if [ -n "$APP_PID" ] && kill -0 "$APP_PID" 2>/dev/null; then
		log "stopping deskdb"
		kill -TERM "$APP_PID" 2>/dev/null || true
		wait "$APP_PID" 2>/dev/null || true
	fi
	if [ -n "$PG_PID" ] && kill -0 "$PG_PID" 2>/dev/null; then
		log "stopping postgres"
		# SIGINT is PostgreSQL's fast shutdown: disconnect clients, checkpoint, exit.
		kill -INT "$PG_PID" 2>/dev/null || true
		wait "$PG_PID" 2>/dev/null || true
	fi
}
on_signal() { STOPPING=1; }
trap on_signal TERM INT

# shellcheck disable=SC2046  # the arguments are single words by construction
set -- $(pg_args | tr '\n' ' ')
# shellcheck disable=SC2086  # AIO_POSTGRES_ARGS is a space-separated option list
postgres -D "$PGDATA" "$@" ${AIO_POSTGRES_ARGS:-} &
PG_PID=$!

log "waiting for postgres"
tries=0
until pg_isready -q -h "$SOCKET_DIR" -U "$DB_USER" -d postgres; do
	if ! kill -0 "$PG_PID" 2>/dev/null; then
		log "postgres exited during start" >&2
		exit 1
	fi
	if [ "$STOPPING" = 1 ]; then
		stop_all
		exit 0
	fi
	tries=$((tries + 1))
	if [ "$tries" -gt 120 ]; then
		log "postgres did not become ready in 60 seconds" >&2
		stop_all
		exit 1
	fi
	sleep 0.5
done

# Whether the database exists is asked of the server, not guessed from the cluster directory: a
# first start that was interrupted after initdb must not leave a container that restarts forever.
if ! psql -h "$SOCKET_DIR" -U "$DB_USER" -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '$DB_NAME'" | grep -q 1; then
	log "creating the database $DB_NAME"
	createdb -h "$SOCKET_DIR" -U "$DB_USER" "$DB_NAME"
fi

start_app() {
	# --yes: nobody is there to answer. An existing database is backed up first, to
	# $DESKDB_DATA_DIR/backups (the last five are kept); a new one is not. With
	# DESKDB_AUTO_MIGRATE=false the step is skipped and `deskdb serve` refuses to start
	# until the operator runs `docker exec <container> deskdb migrate`.
	if [ "$DESKDB_AUTO_MIGRATE" = true ] || [ "$DESKDB_AUTO_MIGRATE" = 1 ]; then
		log "applying migrations"
		if ! /usr/local/bin/deskdb migrate --yes; then
			log "migration failed" >&2
			stop_all
			exit 1
		fi
	fi

	/usr/local/bin/deskdb serve &
	APP_PID=$!
}

if [ "${AIO_MODE:-}" = maintenance ]; then
	log "maintenance mode: PostgreSQL only; deskdb is not started"
	log "run: docker exec <container> deskdb migrate | deskdb restore ...; then remove AIO_MODE and restart"
else
	start_app
fi

# Wait until a signal arrives or either process exits (the app only when it was started).
# `sleep & wait` lets a trap fire at once.
while [ "$STOPPING" = 0 ] && kill -0 "$PG_PID" 2>/dev/null && { [ -z "$APP_PID" ] || kill -0 "$APP_PID" 2>/dev/null; }; do
	sleep 1 &
	wait $! 2>/dev/null || true
done

if [ "$STOPPING" = 1 ]; then
	log "received a stop signal"
	stop_all
	exit 0
fi

log "a process exited unexpectedly" >&2
if [ "$DESKDB_AUTO_MIGRATE" != true ] && [ "$DESKDB_AUTO_MIGRATE" != 1 ]; then
	log "if migrations are pending, start with AIO_MODE=maintenance and run: docker exec <container> deskdb migrate" >&2
fi
stop_all
exit 1
