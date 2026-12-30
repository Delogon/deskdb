#!/bin/sh
# Entrypoint of the all-in-one image (deskdb-aio): PostgreSQL and DeskDB in one container.
#
#   1. Initialise the cluster on first start (one data volume, /data).
#   2. Run PostgreSQL on a Unix socket only: no TCP listener at all, unless the operator sets
#      DESKDB_POSTGRES_PORT (docs/POSTGRES.md). Local connections use scram-sha-256; the file that
#      says so is made at every start in the socket directory (pg_hba.conf of the cluster is not
#      used).
#   3. Create the database if it is missing (every start, not only after initdb).
#   4. First start of this version (a new cluster, or an install from before the database roles):
#      the bootstrap superuser, which has no password and is trusted on the private socket until this
#      step ends, runs `deskdb migrate --yes`. It creates the roles deskdb_owner, deskdb_bases and
#      deskdb_app with random passwords, hands the database to them and writes their connection URLs
#      to /data/roles.env (mode 0600). From then on nothing connects as the superuser, and the
#      socket is closed to it.
#   5. Run `deskdb migrate --yes` (backup first), as deskdb_owner, then `deskdb maintain` as
#      deskdb_owner (the jobs that need the owner: restore drill, audit retention and anchor, collation
#      rebuild) and `deskdb serve` as deskdb_app (which prints the setup token to the log). serve gets
#      no owner URL (M5 review S1): it is removed from its environment here and in the wrapper.
#      Users: this script runs as root, only to prepare /data and to start the processes. PostgreSQL
#      runs as uid 70 (postgres) with an empty environment; serve, maintain and every `deskdb`
#      command run as uid 65532 (group 70, which may use the socket and the WAL spool). The app
#      cannot read the cluster in /data/pg or change the socket's pg_hba.conf, and PostgreSQL cannot
#      read roles.env or the secret key. serve and maintain still share a uid: serve's environment
#      holds no owner credentials, and maintain is non-dumpable, so its environment and memory are
#      closed to serve, but a flaw that runs code in serve can read /data/roles.env
#      (docs/admin/protection.md). Started as another user (docker run --user 70:70) everything
#      runs as that one user, as before this split.
#   M5-S12, point-in-time recovery (docs/PITR.md): PostgreSQL archives its WAL into /data/wal-spool
#      and `deskdb serve` ships it to the backup targets. The role of the weekly base backup
#      (deskdb_replication) is created here with a random password, kept in /data/replication.env.
#      A restore that `deskdb restore --to` staged is applied before PostgreSQL starts.
#   6. On SIGTERM or SIGINT stop the app and maintain first, then PostgreSQL (fast shutdown), and wait.
#      If serve or PostgreSQL dies, stop the rest and exit non-zero. If maintain dies, it is started
#      again after 30 seconds; serving goes on.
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
DB_USER=deskdb # the bootstrap superuser; it never runs the app
DB_NAME=deskdb
ROLES_ENV="$DATA/roles.env"
# M5-S12: the WAL spool, and the replication role's connection URL (apart from roles.env, whose
# presence means "the roles exist").
SPOOL="$DATA/wal-spool"
REPLICATION_ENV="$DATA/replication.env"
SPOOL_CAP_KIB="${AIO_WAL_SPOOL_CAP_KIB:-524288}"
# The app pauses archiving at 75% of its own cap; keep it equal to the archive command's.
export DESKDB_PITR_SPOOL_CAP_BYTES="${DESKDB_PITR_SPOOL_CAP_BYTES:-$((SPOOL_CAP_KIB * 1024))}"
HBA_FILE="$SOCKET_DIR/pg_hba.conf"
PROFILE="${DESKDB_PROFILE:-pi}"
PG_UID=70
APP_UID=65532
GROUP=70 # the postgres group: the app is in it, for the socket and the WAL spool
# The network endpoint (docs/POSTGRES.md), off unless a port is set: the certificates, and the
# pg_hba include file that `deskdb maintain` writes.
PG_PORT="${DESKDB_POSTGRES_PORT:-}"
TLS_DIR="$DATA/pgtls"
HBA_DIR="$DATA/pg_hba.d"
HBA_INCLUDE="$HBA_DIR/pgconn.conf"
# Written once deskdb_owner has what the database logins need (see pgconn_sql).
# A new grant gets a new number, so that an existing install runs them again.
PGCONN_GRANTS="$DATA/pgconn.grants.2"

log() { printf 'aio: %s\n' "$*"; }

# Started as root (the default): PostgreSQL and the app get their own users. Started as another
# user, both run as that user and nothing is switched (the single-user mode).
if [ "$(id -u)" = 0 ]; then
	SPLIT=1
	AS_PG="gosu $PG_UID:$GROUP"
else
	SPLIT=0
	AS_PG=""
fi
# PostgreSQL and its client programs run with an empty environment: no database URL, password or
# secret key of the app reaches the postgres processes. The `deskdb` wrapper switches to the app
# user by itself.
# (The server itself is started without this function, so that $! is its pid and not a subshell's.)
as_pg() {
	# shellcheck disable=SC2086  # AS_PG is a command and its argument, or nothing
	env -i PATH="$PATH" LANG="${LANG:-C.UTF-8}" ${TZ:+TZ="$TZ"} $AS_PG "$@"
}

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
max_connections=60
max_locks_per_transaction=128
max_wal_size=256MB
min_wal_size=64MB
wal_buffers=1MB
autovacuum=on
autovacuum_max_workers=2
autovacuum_work_mem=16MB
autovacuum_naptime=2min
checkpoint_timeout=15min
archive_timeout=5min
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
# image fixes (they come last so they win): no TCP listener, a private socket, and no bind
# parameters in the statement log (docs/SQL.md, "Logging").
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
		"-c" "unix_socket_permissions=0770" \
		"-c" "log_min_messages=warning" \
		"-c" "log_parameter_max_length=0" \
		"-c" "log_parameter_max_length_on_error=0"
}

# --- preflight --------------------------------------------------------------

if [ -z "${DESKDB_PUBLIC_ORIGIN:-}" ]; then
	log "DESKDB_PUBLIC_ORIGIN is required, for example https://db.example.org" >&2
	exit 64
fi
if [ -n "$PG_PORT" ]; then
	case "$PG_PORT" in
	*[!0-9]* | 0* | ??????*) PG_PORT_OK=0 ;;
	*) if [ "$PG_PORT" -le 65535 ]; then PG_PORT_OK=1; else PG_PORT_OK=0; fi ;;
	esac
	if [ "$PG_PORT_OK" = 0 ]; then
		log "DESKDB_POSTGRES_PORT must be a port number from 1 to 65535, not '$PG_PORT'" >&2
		exit 64
	fi
	if [ -n "${DESKDB_POSTGRES_TLS_CERT:-}" ] && [ -z "${DESKDB_POSTGRES_TLS_KEY:-}" ] ||
		[ -z "${DESKDB_POSTGRES_TLS_CERT:-}" ] && [ -n "${DESKDB_POSTGRES_TLS_KEY:-}" ]; then
		log "set both DESKDB_POSTGRES_TLS_CERT and DESKDB_POSTGRES_TLS_KEY, or neither" >&2
		exit 64
	fi
fi
if [ "$SPLIT" = 1 ]; then
	# What root needs here, and nothing more: CHOWN, DAC_OVERRIDE and FOWNER to prepare /data,
	# KILL to signal the processes of the other users, SETGID and SETUID to switch to them. The
	# processes it starts have no capability at all. Bits: CHOWN 0, DAC_OVERRIDE 1, FOWNER 3,
	# KILL 5, SETGID 6, SETUID 7.
	need=$((0x01 | 0x02 | 0x08 | 0x20 | 0x40 | 0x80))
	eff=$(awk '/^CapEff:/ { print $2 }' /proc/self/status)
	if [ $((0x${eff:-0} & need)) != "$need" ]; then
		log "the container runs as root without the capabilities it needs to run PostgreSQL and DeskDB as separate users:" >&2
		log "add CHOWN, DAC_OVERRIDE, FOWNER, KILL, SETGID and SETUID (docker run --cap-add ..., compose cap_add)," >&2
		log "or start it as --user 70:70 to run everything as one user (docs/INSTALL.md)" >&2
		exit 77
	fi
	if [ ! -d "$SOCKET_DIR" ] || ! touch "$SOCKET_DIR/.probe" 2>/dev/null; then
		log "$SOCKET_DIR must be writable (with a read-only root filesystem mount a tmpfs there)" >&2
		exit 73
	fi
	rm -f "$SOCKET_DIR/.probe"
	if ! touch "$DATA/.probe" 2>/dev/null; then
		log "$DATA is not writable: mount a writable volume there" >&2
		exit 73
	fi
	rm -f "$DATA/.probe"
	# Ownership. /data: root, the group may pass (neither user can create or rename entries in it,
	# so neither can swap the other's files). The cluster and the socket directory belong to
	# postgres; the socket directory is open to the group, which may connect but not write there.
	# The app's files, its secrets and the WAL spool (shared: PostgreSQL writes, the app reads and
	# deletes) belong to the app or the group. An install from before this split (all uid 70) is
	# converted here, once.
	chown "0:$GROUP" "$DATA"
	chmod 0750 "$DATA"
	chown "$PG_UID:$GROUP" "$SOCKET_DIR"
	chmod 0750 "$SOCKET_DIR"
	mkdir -p "$DATA/files"
	if [ "$(stat -c %u "$DATA/files")" != "$APP_UID" ]; then
		log "giving $DATA/files to uid $APP_UID"
		chown -R "$APP_UID:$GROUP" "$DATA/files"
	fi
	chmod 0700 "$DATA/files"
	if [ -e "$PGDATA" ] && [ "$(stat -c %u "$PGDATA")" != "$PG_UID" ]; then
		chown -R "$PG_UID:$GROUP" "$PGDATA"
	fi
else
	if [ ! -w "$DATA" ]; then
		log "$DATA is not writable by uid $(id -u): mount a volume there that this user can write" >&2
		exit 73
	fi
	if [ ! -d "$SOCKET_DIR" ] || [ ! -w "$SOCKET_DIR" ]; then
		log "$SOCKET_DIR must be writable (with a read-only root filesystem mount a tmpfs there)" >&2
		exit 73
	fi
	log "running as uid $(id -u): PostgreSQL and DeskDB share this user (start the container as root to separate them)"
	mkdir -p "$DATA/files"
fi

# The network endpoint: the server certificate, and the directory of the include file.
# $SOCKET_DIR/.s.PGSQL.5432 is what every local client opens (their URLs name no port); with
# another port PostgreSQL names its socket after that one, and a link keeps the usual name.
if [ -L "$SOCKET_DIR/.s.PGSQL.5432" ]; then rm -f "$SOCKET_DIR/.s.PGSQL.5432"; fi
if [ -n "$PG_PORT" ]; then
	if [ "$PG_PORT" != 5432 ]; then
		rm -f "$SOCKET_DIR/.s.PGSQL.5432"
		ln -s ".s.PGSQL.$PG_PORT" "$SOCKET_DIR/.s.PGSQL.5432"
	fi

	mkdir -p "$HBA_DIR" "$TLS_DIR"
	chmod 0750 "$HBA_DIR"
	chmod 0755 "$TLS_DIR"
	# maintain (the app's user) writes the file, PostgreSQL (in the group) reads it.
	[ "$SPLIT" = 0 ] || chown "$APP_UID:$GROUP" "$HBA_DIR"
	DESKDB_PGCONN_HBA_FILE="$HBA_INCLUDE"
	export DESKDB_PGCONN_HBA_FILE

	if [ -n "${DESKDB_POSTGRES_TLS_CERT:-}" ]; then
		# The operator's certificate, copied so that PostgreSQL's user can read the key.
		TLS_CERT="$TLS_DIR/custom.crt"
		TLS_KEY="$TLS_DIR/custom.key"
		for pair in "$DESKDB_POSTGRES_TLS_CERT:$TLS_CERT" "$DESKDB_POSTGRES_TLS_KEY:$TLS_KEY"; do
			from="${pair%:*}"
			to="${pair##*:}"
			if ! (umask 077 && cat "$from" >"$to.tmp"); then
				log "cannot read $from (DESKDB_POSTGRES_TLS_CERT and _KEY are files in the container)" >&2
				exit 66
			fi
			[ "$SPLIT" = 0 ] || chown "$PG_UID:$GROUP" "$to.tmp"
			mv -f "$to.tmp" "$to"
		done
		chmod 0644 "$TLS_CERT"
	else
		# Our own CA and a certificate for this machine's names, as pg-tls-init makes for compose.
		host="${DESKDB_PUBLIC_ORIGIN#*://}"
		host="${host%%/*}"
		case "$host" in
		\[*)
			host="${host#?}"
			host="${host%%]*}"
			;;
		*) host="${host%%:*}" ;;
		esac
		owner=-1
		[ "$SPLIT" = 0 ] || owner=$PG_UID
		if ! /usr/local/bin/deskdb.real pg-tls-init --dir "$TLS_DIR" --owner-uid "$owner" \
			--hosts "localhost,127.0.0.1,$host,${DESKDB_PG_TLS_HOSTS:-}"; then
			log "making the certificate of the PostgreSQL port failed" >&2
			exit 1
		fi
		TLS_CERT="$TLS_DIR/server.crt"
		TLS_KEY="$TLS_DIR/server.key"
		# What the app offers for download.
		DESKDB_POSTGRES_CA_FILE="$TLS_DIR/ca.crt"
		export DESKDB_POSTGRES_CA_FILE
	fi
fi

# The files of the app user: its secrets. Written by this script (root), read by the app only.
own_app_file() {
	if [ "$SPLIT" = 1 ] && [ -e "$1" ]; then
		chown "$APP_UID:$GROUP" "$1"
		chmod 0600 "$1"
	fi
}

# The master key for stored secrets lives on the data volume unless the operator provides one
# (the `deskdb` wrapper of the image defaults DESKDB_SECRET_KEY_FILE to /data/secret.key when
# neither variable is set, so that `docker exec` works too; DESKDB_SECRET_KEY takes its place).
if [ -z "${DESKDB_SECRET_KEY:-}" ]; then
	DESKDB_SECRET_KEY_FILE="${DESKDB_SECRET_KEY_FILE:-$DATA/secret.key}"
	if [ ! -s "$DESKDB_SECRET_KEY_FILE" ]; then
		log "generating the secret key at $DESKDB_SECRET_KEY_FILE"
		(umask 077 && /usr/local/bin/deskdb secret-key >"$DESKDB_SECRET_KEY_FILE")
	fi
	case "$DESKDB_SECRET_KEY_FILE" in "$DATA"/*) own_app_file "$DESKDB_SECRET_KEY_FILE" ;; esac
	export DESKDB_SECRET_KEY_FILE
else
	unset DESKDB_SECRET_KEY_FILE # the two settings exclude each other; the key in the environment wins
fi

# The app commands (including `config --postgres`) read this environment. Until the roles exist
# (the first start of this version) the URL is the bootstrap superuser's, which the socket trusts
# during that step only; roles.env replaces it with deskdb_app's (and adds deskdb_owner's).
load_roles() {
	if [ -s "$ROLES_ENV" ]; then
		set -a
		# shellcheck disable=SC1090  # written by `deskdb migrate --credentials-file`
		. "$ROLES_ENV"
		set +a
		return 0
	fi
	return 1
}
BOOTSTRAP_URL="postgres://$DB_USER@/$DB_NAME?host=$SOCKET_DIR&sslmode=disable"
DESKDB_DATABASE_URL="$BOOTSTRAP_URL"
unset DESKDB_OWNER_DATABASE_URL
own_app_file "$ROLES_ENV"
own_app_file "$REPLICATION_ENV"
if load_roles; then HAVE_ROLES=1; else HAVE_ROLES=0; fi
DESKDB_ENV="${DESKDB_ENV:-production}"
DESKDB_DATA_DIR="$DATA/files"
DESKDB_PROFILE="$PROFILE"
# The all-in-one image migrates itself, after a backup (docs/UPGRADING.md).
DESKDB_AUTO_MIGRATE="${DESKDB_AUTO_MIGRATE:-true}"
export DESKDB_DATABASE_URL DESKDB_ENV DESKDB_DATA_DIR DESKDB_PROFILE DESKDB_AUTO_MIGRATE

# M5-S12: point-in-time recovery. PostgreSQL archives into the spool and the app (in its group)
# reads and deletes there, and stages restores; new entries take the group (setgid).
mkdir -p "$SPOOL"
if [ "$SPLIT" = 1 ]; then
	chown "$PG_UID:$GROUP" "$SPOOL"
	chmod -R g+rwX "$SPOOL"
	# As the owner: root, outside the group, would lose the setgid bit without CAP_FSETID.
	as_pg chmod 2770 "$SPOOL"
else
	chmod 0700 "$SPOOL"
fi
DESKDB_PITR_SPOOL="$SPOOL"
export DESKDB_PITR_SPOOL
load_replication() {
	if [ -s "$REPLICATION_ENV" ]; then
		set -a
		# shellcheck disable=SC1090  # written below
		. "$REPLICATION_ENV"
		set +a
	fi
}
load_replication

# --- first start: initialise the cluster -------------------------------------

if [ ! -s "$PGDATA/PG_VERSION" ]; then
	log "initialising a new PostgreSQL cluster in $PGDATA"
	# Local socket only. The superuser has no password: the entrypoint reaches it through the
	# bootstrap file below, only until the database roles exist, and nothing else can.
	# A cluster directory that does not exist yet is built under a temporary name and renamed, so
	# that a killed initdb cannot leave a half-built cluster that the next start takes for a real one.
	if [ ! -e "$PGDATA" ]; then
		INIT_DIR="$PGDATA.init"
		rm -rf "$INIT_DIR"
		mkdir -p "$INIT_DIR"
		chmod 0700 "$INIT_DIR"
		[ "$SPLIT" = 0 ] || chown "$PG_UID:$GROUP" "$INIT_DIR"
		as_pg initdb -D "$INIT_DIR" -U "$DB_USER" --encoding=UTF8 --locale-provider=builtin --builtin-locale=C.UTF-8 \
			--auth-local=scram-sha-256 --auth-host=reject >/dev/null
		mv "$INIT_DIR" "$PGDATA"
	else
		chmod 0700 "$PGDATA"
		[ "$SPLIT" = 0 ] || chown "$PG_UID:$GROUP" "$PGDATA"
		as_pg initdb -D "$PGDATA" -U "$DB_USER" --encoding=UTF8 --locale-provider=builtin --builtin-locale=C.UTF-8 \
			--auth-local=scram-sha-256 --auth-host=reject >/dev/null
	fi
fi

# --- point-in-time recovery (M5-S12) ---------------------------------------------

# A restore that `deskdb restore --to` staged in maintenance mode: apply it before PostgreSQL
# starts (the current data directory is kept beside the new one).
RESTORED=0
if [ -f "$SPOOL/restore/READY" ]; then
	log "applying the staged point-in-time restore"
	PGDATA="$PGDATA" DESKDB_PITR_SPOOL="$SPOOL" /deskdb/restore-apply.sh
	RESTORED=1
fi

# The replication role of the base backups, on an install whose roles exist: created in
# single-user mode, because nothing may connect as the superuser any more. A new install gets it
# in the bootstrap phase below. Also lets deskdb_app read data_directory (the disk guard).
single_user() {
	as_pg postgres --single -D "$PGDATA" -c "hba_file=$HBA_FILE" -c archive_mode=off "$DB_NAME" >/dev/null
}
make_replication_password() {
	head -c 24 /dev/urandom | base64 | tr -d '/+=\n'
}
write_replication_env() {
	(umask 077 && printf "DESKDB_REPLICATION_DATABASE_URL='postgres://deskdb_replication:%s@/%s?host=%s&sslmode=disable'\n" \
		"$1" "$DB_NAME" "$SOCKET_DIR" >"$REPLICATION_ENV")
	own_app_file "$REPLICATION_ENV"
}
replication_sql() {
	printf '%s\n' \
		"DO \$\$ BEGIN IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_replication') THEN CREATE ROLE deskdb_replication LOGIN REPLICATION; END IF; END \$\$;" \
		"ALTER ROLE deskdb_replication LOGIN REPLICATION NOSUPERUSER NOCREATEDB NOCREATEROLE NOBYPASSRLS NOINHERIT CONNECTION LIMIT 3 PASSWORD '$1';" \
		"GRANT pg_read_all_settings TO deskdb_app;"
}
# What database logins for other programs need of deskdb_owner (docs/POSTGRES.md): CREATEROLE,
# EXECUTE on pg_reload_conf() to apply the include file of pg_hba.conf, and SET on temp_file_limit
# to cap the logins' temporary files; and no large objects for everybody. Only a superuser can do
# this, so like the replication role: single-user mode on an existing install, the bootstrap
# phase on a new one. One statement per line (single-user mode ends a statement at the newline).
pgconn_sql() {
	printf '%s\n' \
		"DO \$\$ BEGIN IF EXISTS (SELECT FROM pg_roles WHERE rolname = 'deskdb_owner' AND NOT rolcreaterole) THEN ALTER ROLE deskdb_owner CREATEROLE; END IF; END \$\$;" \
		"GRANT EXECUTE ON FUNCTION pg_catalog.pg_reload_conf() TO deskdb_owner;" \
		"GRANT SET ON PARAMETER temp_file_limit TO deskdb_owner;" \
		"GRANT SELECT ON pg_catalog.pg_hba_file_rules TO deskdb_owner;" \
		"GRANT EXECUTE ON FUNCTION pg_catalog.pg_hba_file_rules() TO deskdb_owner;" \
		"REVOKE EXECUTE ON FUNCTION lo_creat(integer), lo_create(oid), lo_from_bytea(oid, bytea), lo_put(oid, bigint, bytea), lowrite(integer, bytea) FROM PUBLIC;" \
		"DO \$\$ DECLARE f regprocedure; BEGIN FOR f IN SELECT oid FROM pg_proc WHERE proname = 'pg_logical_emit_message' AND pronamespace = 'pg_catalog'::regnamespace LOOP EXECUTE format('REVOKE EXECUTE ON FUNCTION %s FROM PUBLIC', f); END LOOP; END \$\$;"
}
mark_pgconn_grants() {
	: >"$PGCONN_GRANTS"
}
# A point-in-time restore may bring back a cluster from before the grants.
[ "$RESTORED" = 0 ] || rm -f "$PGCONN_GRANTS"
if [ "$HAVE_ROLES" = 1 ] && [ ! -e "$PGCONN_GRANTS" ]; then
	log "granting deskdb_owner what database logins need"
	# Single-user mode exits 0 after a failed statement, so its messages are read.
	if out=$(pgconn_sql | single_user 2>&1) && ! printf '%s\n' "$out" | grep -q 'ERROR:'; then
		mark_pgconn_grants
	else
		printf '%s\n' "$out" >&2
		log "the grants failed; database logins are unavailable until a start succeeds" >&2
	fi
fi

if [ "$HAVE_ROLES" = 1 ] && [ ! -s "$REPLICATION_ENV" ]; then
	log "creating the replication role of point-in-time recovery (deskdb_replication)"
	pw=$(make_replication_password)
	if replication_sql "$pw" | single_user; then
		write_replication_env "$pw"
		load_replication
	else
		log "creating deskdb_replication failed; WAL is archived, but no base backup is taken" >&2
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
	fi
	if [ -n "${MAINT_PID:-}" ] && kill -0 "$MAINT_PID" 2>/dev/null; then
		log "stopping deskdb maintain"
		kill -TERM "$MAINT_PID" 2>/dev/null || true
	fi
	if [ -n "$APP_PID" ]; then wait "$APP_PID" 2>/dev/null || true; fi
	if [ -n "${MAINT_PID:-}" ]; then wait "$MAINT_PID" 2>/dev/null || true; fi
	if [ -n "$PG_PID" ] && kill -0 "$PG_PID" 2>/dev/null; then
		log "stopping postgres"
		# SIGINT is PostgreSQL's fast shutdown: disconnect clients, checkpoint, exit.
		kill -INT "$PG_PID" 2>/dev/null || true
		wait "$PG_PID" 2>/dev/null || true
	fi
}
on_signal() { STOPPING=1; }
trap on_signal TERM INT

# Who may connect. Over the private socket: everybody with a password. The bootstrap phase of a
# start that has no roles yet trusts the socket instead, which only this container's users can
# open, until `deskdb migrate` has created the roles.
#
# Over the network, only with DESKDB_POSTGRES_PORT: TLS and a password, and only the logins that
# `deskdb maintain` lists in its include file. DeskDB's own roles (every role that is not a
# deskdb_a_ or deskdb_c_ login, the superuser too) are rejected before that file is read.
hba_network() {
	[ -n "$PG_PORT" ] || return 0
	printf '%s\n' \
		'hostnossl all all all reject' \
		'hostnossl replication all all reject' \
		'host all "/^(?!deskdb_[ac]_)" all reject' \
		'host replication all all reject' \
		"include_if_exists $HBA_INCLUDE" \
		'host all all all reject'
}
write_hba() {
	(umask 077 && {
		printf '# written by the entrypoint at every start\nlocal all all %s\nlocal replication deskdb_replication scram-sha-256\n' "$1"
		hba_network
	} >"$HBA_FILE")
	[ "$SPLIT" = 0 ] || chown "$PG_UID:$GROUP" "$HBA_FILE"
}
if [ "$HAVE_ROLES" = 1 ]; then write_hba scram-sha-256; else write_hba trust; fi

# shellcheck disable=SC2046  # the arguments are single words by construction
set -- $(pg_args | tr '\n' ' ')
# The network endpoint: these come after the settings of pg_args, so they win.
if [ -n "$PG_PORT" ]; then
	set -- "$@" -c "listen_addresses=*" -c "port=$PG_PORT" -c ssl=on \
		-c "ssl_cert_file=$TLS_CERT" -c "ssl_key_file=$TLS_KEY" \
		-c ssl_min_protocol_version=TLSv1.3 -c "ssl_groups=${DESKDB_PG_SSL_GROUPS:-X25519MLKEM768}"
	log "PostgreSQL also listens on the network, port $PG_PORT (TLS 1.3, database logins only)"
fi
# The archive settings (M5-S12) come apart from pg_args: archive_command has spaces.
# shellcheck disable=SC2086  # AIO_POSTGRES_ARGS is a space-separated option list; AS_PG see as_pg
env -i PATH="$PATH" LANG="${LANG:-C.UTF-8}" ${TZ:+TZ="$TZ"} $AS_PG postgres -D "$PGDATA" -c "hba_file=$HBA_FILE" "$@" -c archive_mode=on \
	-c "archive_command=/deskdb/archive-wal.sh %p %f $SPOOL $SPOOL_CAP_KIB" ${AIO_POSTGRES_ARGS:-} &
PG_PID=$!

log "waiting for postgres"
tries=0
until as_pg pg_isready -q -h "$SOCKET_DIR" -U "$DB_USER" -d postgres; do
	if ! kill -0 "$PG_PID" 2>/dev/null; then
		log "postgres exited during start" >&2
		exit 1
	fi
	if [ "$STOPPING" = 1 ]; then
		stop_all
		exit 0
	fi
	tries=$((tries + 1))
	if [ "$tries" -gt 120 ] && [ "$RESTORED" = 0 ]; then
		log "postgres did not become ready in 60 seconds" >&2
		stop_all
		exit 1
	fi
	sleep 0.5
done

# Whether the database exists is asked of the server, not guessed from the cluster directory: a
# first start that was interrupted after initdb must not leave a container that restarts forever.
if [ "$HAVE_ROLES" = 0 ]; then
	if ! as_pg psql -h "$SOCKET_DIR" -U "$DB_USER" -d postgres -tAc "SELECT 1 FROM pg_database WHERE datname = '$DB_NAME'" | grep -q 1; then
		log "creating the database $DB_NAME"
		as_pg createdb -h "$SOCKET_DIR" -U "$DB_USER" "$DB_NAME"
	fi

	# The roles: created by the migration, as the superuser of the bootstrap phase. An install from
	# before the roles (superuser, trusted socket) is converted by the same step. A new database
	# is migrated here too; an existing one is backed up first, as `deskdb migrate --yes` does.
	log "creating the database roles (deskdb_owner, deskdb_bases, deskdb_app)"
	# The wrapper writes the new URLs to $ROLES_ENV (it adds --credentials-file).
	if ! /usr/local/bin/deskdb migrate --yes; then
		log "creating the database roles failed" >&2
		stop_all
		exit 1
	fi
	if ! load_roles; then
		log "the database roles were not recorded in $ROLES_ENV" >&2
		stop_all
		exit 1
	fi
	if pgconn_sql | as_pg psql -q -v ON_ERROR_STOP=1 -h "$SOCKET_DIR" -U "$DB_USER" -d "$DB_NAME" >/dev/null; then
		mark_pgconn_grants
	else
		log "the grants for database logins failed; the next start tries again" >&2
	fi
	# M5-S12: the replication role of the base backups, while the superuser may still connect.
	if [ ! -s "$REPLICATION_ENV" ]; then
		pw=$(make_replication_password)
		if replication_sql "$pw" | as_pg psql -q -v ON_ERROR_STOP=1 -h "$SOCKET_DIR" -U "$DB_USER" -d "$DB_NAME" >/dev/null; then
			write_replication_env "$pw"
			load_replication
		else
			log "creating deskdb_replication failed; WAL is archived, but no base backup is taken" >&2
		fi
	fi
	# From here on nothing connects as the superuser: scram-sha-256, and it has no password.
	write_hba scram-sha-256
	kill -HUP "$PG_PID"
fi

# A restore replays the archived WAL first; the app starts once the server has left recovery.
if [ "$RESTORED" = 1 ] && [ "$HAVE_ROLES" = 1 ]; then
	log "replaying the archived WAL of the restore"
	until [ "$(as_pg psql "$DESKDB_OWNER_DATABASE_URL" -tAc 'SELECT pg_is_in_recovery()' 2>/dev/null)" = f ]; do
		if ! kill -0 "$PG_PID" 2>/dev/null; then
			log "postgres exited during the restore; see its log above" >&2
			exit 1
		fi
		if [ "$STOPPING" = 1 ]; then
			stop_all
			exit 0
		fi
		sleep 1
	done
	log "the restore is complete; the server runs on a new timeline"
fi

# The maintenance process (M5 review S1): the only one with the owner URL besides this script.
MAINT_PID=""
MAINT_RESTART_AT=""
start_maintain() {
	/usr/local/bin/deskdb maintain &
	MAINT_PID=$!
	MAINT_RESTART_AT=""
}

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

	start_maintain
	# serve holds deskdb_app's URL only: `deskdb serve` refuses the owner's, and the wrapper drops it
	# again after reading roles.env.
	env -u DESKDB_OWNER_DATABASE_URL /usr/local/bin/deskdb serve &
	APP_PID=$!
}

# maintain is restarted when it exits, after a pause; the scorecard warns while it is gone.
watch_maintain() {
	if [ -z "$MAINT_PID" ] || kill -0 "$MAINT_PID" 2>/dev/null; then
		return 0
	fi
	now=$(date +%s)
	if [ -z "$MAINT_RESTART_AT" ]; then
		wait "$MAINT_PID" 2>/dev/null || true
		log "deskdb maintain exited; starting it again in 30 seconds" >&2
		MAINT_RESTART_AT=$((now + 30))
	elif [ "$now" -ge "$MAINT_RESTART_AT" ]; then
		log "starting deskdb maintain again"
		start_maintain
	fi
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
	watch_maintain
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
