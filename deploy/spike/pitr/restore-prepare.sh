#!/bin/sh
# Prepares a point-in-time restore (M5-S12 spike), as `deskdb restore --to` would: unpack a base
# backup into an empty data directory, stage the shipped WAL where PostgreSQL's restore_command
# finds it, and write the recovery settings. Runs inside a container of the PostgreSQL image (as
# root for compose, as uid 70 for the all-in-one image).
#
# Environment: PGDATA (empty or missing), BASE (directory with base.tar, pg_wal.tar and
# backup_manifest), ARCHIVE (directory of shipped WAL files), STAGE (directory that PostgreSQL can
# read), TARGET (recovery_target_time; empty: replay all WAL there is).
set -eu
: "${PGDATA:?}" "${BASE:?}" "${ARCHIVE:?}" "${STAGE:?}"
if [ -e "$PGDATA/PG_VERSION" ]; then
	echo "restore-prepare: $PGDATA holds a cluster; refusing" >&2
	exit 1
fi
mkdir -p "$PGDATA"
chmod 0700 "$PGDATA"
tar -xf "$BASE/base.tar" -C "$PGDATA"
tar -xf "$BASE/pg_wal.tar" -C "$PGDATA/pg_wal"
rm -rf "$STAGE"
mkdir -p "$STAGE"
cp "$ARCHIVE"/* "$STAGE"/
if [ "$(id -u)" = 0 ]; then
	chown -R postgres:postgres "$PGDATA" "$STAGE"
fi
# Settings a restore before this one may have left in the backup's postgresql.auto.conf.
sed -i -e '/^restore_command/d' -e '/^recovery_target/d' "$PGDATA/postgresql.auto.conf"
{
	printf "restore_command = 'cp %s/%%f %%p'\n" "$STAGE"
	if [ -n "${TARGET:-}" ]; then
		printf "recovery_target_time = '%s'\n" "$TARGET"
		printf "recovery_target_action = 'promote'\n"
	fi
} >>"$PGDATA/postgresql.auto.conf"
touch "$PGDATA/recovery.signal"
echo "restore-prepare: $(du -sk "$PGDATA" | cut -f1) KiB unpacked, $(find "$STAGE" -type f | wc -l) WAL files staged, target '${TARGET:-end of WAL}'"
