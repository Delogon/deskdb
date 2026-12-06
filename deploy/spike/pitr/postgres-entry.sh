#!/bin/sh
# Entrypoint wrapper of the postgres service in the PITR spike (compose.pitr.yml). Runs as root
# before the official image's entrypoint: the WAL spool is a named volume shared with the app
# container, and a new named volume is owned by root. Make it postgres's (uid 70), group 65532 (the
# app's user), mode 2770: postgres writes, the app reads and deletes, files inherit the group.
set -eu
spool=/wal-spool
mkdir -p "$spool"
chown 70:65532 "$spool"
chmod 2770 "$spool"
exec docker-entrypoint.sh "$@"
