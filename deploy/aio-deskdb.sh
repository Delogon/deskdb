#!/bin/sh
# `deskdb` inside the all-in-one image. The master key lives in /data/secret.key unless the
# operator provides DESKDB_SECRET_KEY, and the config rejects both being set. The image therefore
# cannot set the file variable itself: this wrapper adds it for `docker exec <container> deskdb ...`.
#
# Every deskdb command runs as the app user, uid 65532 in group 70 (the entrypoint's step 5): run as
# root (the entrypoint, the health check, `docker exec`), the wrapper switches to it first. The one
# file it cannot write there is /data/roles.env (/data belongs to root), so the first `deskdb
# migrate`, which creates the database roles, writes their URLs to a directory of the app's and root
# moves the file into place.
APP_USER=65532:70
ROLES_ENV=/data/roles.env
if [ "$(id -u)" = 0 ]; then
	if [ "${1:-}" = migrate ] && [ ! -s "$ROLES_ENV" ]; then
		dir=$(mktemp -d /data/files/.credentials.XXXXXX) || exit 1
		chown "$APP_USER" "$dir"
		chmod 0700 "$dir"
		gosu "$APP_USER" "$0" "$@" --credentials-file="$dir/roles.env"
		rc=$?
		if [ -s "$dir/roles.env" ]; then
			(umask 077 && cat "$dir/roles.env" >"$ROLES_ENV.tmp") &&
				chown "$APP_USER" "$ROLES_ENV.tmp" &&
				mv -f "$ROLES_ENV.tmp" "$ROLES_ENV" &&
				echo "deskdb: moved the connection URLs to $ROLES_ENV" >&2 || rc=1
		fi
		rm -rf "$dir"
		exit "$rc"
	fi
	exec gosu "$APP_USER" "$0" "$@"
fi
if [ -z "${DESKDB_SECRET_KEY:-}" ] && [ -z "${DESKDB_SECRET_KEY_FILE:-}" ]; then
	DESKDB_SECRET_KEY_FILE=/data/secret.key
	export DESKDB_SECRET_KEY_FILE
fi
# The database roles (M5-S09): the entrypoint writes their connection URLs to /data/roles.env
# (mode 0600) on the first start. `deskdb serve` uses deskdb_app's and never gets deskdb_owner's
# (M5 review S1: it refuses it); maintain, migrate, backup and restore use deskdb_owner's. Before that
# file exists (maintenance mode on an install from before the roles) the bootstrap superuser
# connects, and `deskdb migrate` creates the roles and the file.
if [ -s "$ROLES_ENV" ]; then
	set -a
	# shellcheck disable=SC1090  # written by `deskdb migrate --credentials-file`
	. "$ROLES_ENV"
	set +a
	case "${1:-}" in
	# doctor reports what the server sees, which has no owner URL.
	serve | doctor) unset DESKDB_OWNER_DATABASE_URL ;;
	esac
else
	DESKDB_DATABASE_URL="postgres://deskdb@/deskdb?host=/run/postgresql&sslmode=disable"
	export DESKDB_DATABASE_URL
	# Run as root, the wrapper has already given a file of its own (above).
	if [ "${1:-}" = migrate ]; then
		case " $* " in
		*" --credentials-file"* | *" -credentials-file"*) ;;
		*) set -- "$@" --credentials-file="$ROLES_ENV" ;;
		esac
	fi
fi
# M5-S12: point-in-time recovery. The spool the entrypoint archives into (`deskdb restore --to`
# stages there), and the replication role's URL, which the entrypoint writes on the first start.
DESKDB_PITR_SPOOL="${DESKDB_PITR_SPOOL:-/data/wal-spool}"
export DESKDB_PITR_SPOOL
if [ -s /data/replication.env ]; then
	set -a
	. /data/replication.env
	set +a
fi
exec /usr/local/bin/deskdb.real "$@"
