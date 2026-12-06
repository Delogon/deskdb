#!/bin/sh
# Applies a point-in-time restore that `deskdb restore --to` staged (M5-S12, docs/PITR.md).
# PostgreSQL must be stopped. In compose it runs in the postgres service's container, as root:
#
#   docker compose -f deploy/compose.yml stop postgres
#   docker compose -f deploy/compose.yml run --rm --entrypoint /deskdb/restore-apply.sh postgres
#   docker compose -f deploy/compose.yml up -d
#
# The all-in-one entrypoint runs it itself (as root, or as uid 70 in its single-user mode) before
# PostgreSQL starts.
#
# On a plain host the scripts can be anywhere: the restore_command it writes points at
# restore-wal.sh in the directory of this script (compose and the image: /deskdb), or at
# DESKDB_RESTORE_WAL when that is set. The path must be absolute, readable and executable by the
# user PostgreSQL runs as, and must not contain a single quote. PGDATA and DESKDB_PITR_SPOOL
# (the spool the app stages in) are read from the environment.
#
# It keeps the current data directory beside the new one ($PGDATA.before-restore-<time>), unpacks
# the base backup, and writes the recovery settings: replay the staged WAL up to the moment, then
# promote to a new timeline. Without a moment (no change was committed after it) all staged WAL
# is replayed, which is the state at that moment. The staging directory stays until the restored
# server runs on its own; DeskDB removes it then.
set -eu
: "${PGDATA:?PGDATA is not set}"
SPOOL="${DESKDB_PITR_SPOOL:-/wal-spool}"
STAGE="$SPOOL/restore"
RESTORE_WAL="${DESKDB_RESTORE_WAL:-$(cd "$(dirname "$0")" && pwd)/restore-wal.sh}"
case "$RESTORE_WAL" in
/*) ;;
*) printf 'restore-apply: DESKDB_RESTORE_WAL must be an absolute path, got %s\n' "$RESTORE_WAL" >&2; exit 1 ;;
esac
case "$RESTORE_WAL" in
*"'"*) printf 'restore-apply: the path of restore-wal.sh must not contain a single quote\n' >&2; exit 1 ;;
esac
log() { printf 'restore-apply: %s\n' "$*"; }

if [ ! -f "$STAGE/READY" ]; then
	log "nothing staged in $STAGE: run deskdb restore --to '<time>' first" >&2
	exit 1
fi
if [ -f "$PGDATA/postmaster.pid" ] && pid=$(head -n 1 "$PGDATA/postmaster.pid") && kill -0 "$pid" 2>/dev/null; then
	log "PostgreSQL is running (pid $pid): stop it first" >&2
	exit 1
fi
TARGET_TIME=""
TARGET_TIMELINE=""
# shellcheck disable=SC1091  # written by deskdb restore --to
. "$STAGE/restore.env"

stamp=$(date -u +%Y%m%dT%H%M%SZ)
old=""
if [ -e "$PGDATA" ]; then
	old="$PGDATA.before-restore-$stamp"
	mv "$PGDATA" "$old"
	log "the current data directory is kept as $old; remove it once the restore is checked"
fi
# WAL in the spool that was not shipped belongs to the cluster being replaced (a later moment on
# the old timeline, or a new empty cluster): it must not be shipped as this cluster's. It goes
# with the old data directory, or away when there is none.
for f in "$SPOOL"/* "$SPOOL"/.dropped-* "$SPOOL"/.partial.*; do
	[ -f "$f" ] || continue
	if [ -n "${old:-}" ]; then
		mkdir -p "$old/unshipped-wal"
		mv "$f" "$old/unshipped-wal/"
	else
		rm -f "$f"
	fi
done
mkdir -p "$PGDATA"
chmod 0700 "$PGDATA"
tar -xzf "$STAGE/base/base.tar.gz" -C "$PGDATA"
tar -xzf "$STAGE/base/pg_wal.tar.gz" -C "$PGDATA/pg_wal"
rm -f "$PGDATA/postmaster.pid" "$PGDATA/recovery.signal" "$PGDATA/standby.signal"
# Settings a restore before this one may have left in postgresql.auto.conf.
auto="$PGDATA/postgresql.auto.conf"
if [ -f "$auto" ]; then
	sed -i -e '/^restore_command/d' -e '/^recovery_target/d' "$auto"
fi
{
	printf '# deskdb restore --to (%s)\n' "$stamp"
	printf "restore_command = '%s %%f %%p %s/wal'\n" "$RESTORE_WAL" "$STAGE"
	printf "recovery_target_timeline = 'current'\n"
	if [ -n "$TARGET_TIME" ]; then
		printf "recovery_target_time = '%s'\n" "$TARGET_TIME"
		printf "recovery_target_inclusive = on\n"
		printf "recovery_target_action = 'promote'\n"
	fi
} >>"$auto"
touch "$PGDATA/recovery.signal"
if [ "$(id -u)" = 0 ]; then
	chown -R postgres:postgres "$PGDATA"
fi
mv "$STAGE/READY" "$STAGE/APPLIED"
log "staged restore applied (target '${TARGET_TIME:-end of the archived WAL}', timeline ${TARGET_TIMELINE:-?}); start PostgreSQL to replay it"
