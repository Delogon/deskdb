#!/bin/sh
# Installs the PostgreSQL 19 client programs (pg_dump, pg_restore) from the PostgreSQL project's
# apt repository (PGDG) on a CI runner, so that the backup tests can run them. The server of the
# tests is postgres:19-alpine; pg_dump must be at least as new as the server.
#
# The programs are installed under /usr/lib/postgresql/19/bin. That directory goes on PATH for the
# later steps of the job, and DESKDB_PG_DUMP and DESKDB_PG_RESTORE name the programs, because
# /usr/bin/pg_dump is a wrapper that may pick another installed version (runners ship 16).
# Usage: scripts/ci-install-pg-client.sh   (needs sudo; GITHUB_ENV and GITHUB_PATH set by Actions)
set -eu

major=19
bin="/usr/lib/postgresql/$major/bin"

sudo install -d /usr/share/postgresql-common/pgdg
sudo curl --fail --silent --show-error --location \
	-o /usr/share/postgresql-common/pgdg/apt.postgresql.org.asc \
	https://www.postgresql.org/media/keys/ACCC4CF8.asc
codename=$(. /etc/os-release && echo "$VERSION_CODENAME")
echo "deb [signed-by=/usr/share/postgresql-common/pgdg/apt.postgresql.org.asc] https://apt.postgresql.org/pub/repos/apt $codename-pgdg main" |
	sudo tee /etc/apt/sources.list.d/pgdg.list >/dev/null
# The runner image also lists Microsoft's package repository, which these jobs do not use; when it
# is down (403s from packages.microsoft.com), apt-get update fails the whole job. Drop it first.
sudo rm -f /etc/apt/sources.list.d/microsoft*
sudo apt-get update -qq
sudo apt-get install -y -qq --no-install-recommends "postgresql-client-$major"

"$bin/pg_dump" --version
"$bin/pg_restore" --version

if [ -n "${GITHUB_PATH:-}" ]; then
	echo "$bin" >>"$GITHUB_PATH"
fi
if [ -n "${GITHUB_ENV:-}" ]; then
	{
		echo "DESKDB_PG_DUMP=$bin/pg_dump"
		echo "DESKDB_PG_RESTORE=$bin/pg_restore"
	} >>"$GITHUB_ENV"
fi
