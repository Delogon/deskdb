#!/bin/sh
# Entrypoint of the postgres service in deploy/compose.yml (M5-S12): runs as root before the
# official image's entrypoint. The WAL spool is a named volume shared with the app container, and
# a new named volume belongs to root. Make it postgres's (uid 70), group 65532 (the app's user),
# mode 2770: PostgreSQL writes, DeskDB reads and deletes, new files inherit the group.
set -eu
spool=/wal-spool
mkdir -p "$spool"
chown 70:65532 "$spool"
chmod 2770 "$spool"
# The include file of pg_hba.conf (docs/POSTGRES.md): deskdb-maintain (65532) writes it into this
# volume, PostgreSQL only reads it.
hba=/etc/deskdb/pg_hba.d
mkdir -p "$hba"
chown 65532:65532 "$hba"
chmod 0755 "$hba"
exec docker-entrypoint.sh "$@"
