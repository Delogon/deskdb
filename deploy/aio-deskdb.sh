#!/bin/sh
# `deskdb` inside the all-in-one image. The master key lives in /data/secret.key unless the
# operator provides DESKDB_SECRET_KEY, and the config rejects both being set. The image therefore
# cannot set the file variable itself: this wrapper adds it for `docker exec <container> deskdb ...`.
if [ -z "${DESKDB_SECRET_KEY:-}" ] && [ -z "${DESKDB_SECRET_KEY_FILE:-}" ]; then
	DESKDB_SECRET_KEY_FILE=/data/secret.key
	export DESKDB_SECRET_KEY_FILE
fi
# The database roles (M5-S09): the entrypoint writes their connection URLs to /data/roles.env
# (mode 0600) on the first start. `deskdb serve` uses deskdb_app's and never gets deskdb_owner's
# (M5 review S1: it refuses it); maintain, migrate, backup and restore use deskdb_owner's. Before that
# file exists (maintenance mode on an install from before the roles) the bootstrap superuser
# connects, and `deskdb migrate` creates the roles and the file.
if [ -s /data/roles.env ]; then
	set -a
	. /data/roles.env
	set +a
	case "${1:-}" in
	# doctor reports what the server sees, which has no owner URL.
	serve | doctor) unset DESKDB_OWNER_DATABASE_URL ;;
	esac
else
	DESKDB_DATABASE_URL="postgres://deskdb@/deskdb?host=/run/postgresql&sslmode=disable"
	export DESKDB_DATABASE_URL
	if [ "${1:-}" = migrate ]; then
		set -- "$@" --credentials-file=/data/roles.env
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
