# Sourced by scripts/e2e.sh with E2E_PGCONN set: the separate database roles and
# the database that Postgres access needs (docs/POSTGRES.md). The roles are made
# by the scripts of the compose file, so this is the setup an install has.
#
# DESKDB_TEST_DATABASE_URL must be a superuser's. It gets a database of its own,
# deskdb_e2e_pg, next to the one it names. The roles deskdb_app and deskdb_owner
# belong to the whole server: their passwords are set (E2E_PG_APP_PASSWORD and
# E2E_PG_OWNER_PASSWORD), so use a throwaway server.

E2E_PG_DB="${E2E_PG_DATABASE:-deskdb_e2e_pg}"
unset E2E_PG_DATABASE
APP_PW="${E2E_PG_APP_PASSWORD:-deskdb-e2e-app}"
OWNER_PW="${E2E_PG_OWNER_PASSWORD:-deskdb-e2e-owner}"
unset E2E_PG_APP_PASSWORD E2E_PG_OWNER_PASSWORD

url_part() {
  node -e 'const u = new URL(process.argv[1]); console.log(decodeURIComponent(u[process.argv[2]]))' \
    "$DESKDB_TEST_DATABASE_URL" "$1"
}
PGHOST="$(url_part hostname)"
PGPORT="$(url_part port)"
PGPORT="${PGPORT:-5432}"
PGPASSWORD="$(url_part password)"
POSTGRES_USER="$(url_part username)"
export PGHOST PGPORT PGPASSWORD POSTGRES_USER

psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d postgres -q \
  -c "DROP DATABASE IF EXISTS \"$E2E_PG_DB\" WITH (FORCE)" -c "CREATE DATABASE \"$E2E_PG_DB\""
for script in 10-deskdb-roles.sh 40-deskdb-pgconn.sh; do
  POSTGRES_DB="$E2E_PG_DB" DESKDB_APP_PASSWORD="$APP_PW" DESKDB_OWNER_PASSWORD="$OWNER_PW" \
    sh "${ROOT}/deploy/postgres-init/$script" >/dev/null
done
unset PGPASSWORD PGHOST PGPORT

role_url() {
  node -e 'const u = new URL(process.argv[1]); u.username = process.argv[2]; u.password = process.argv[3];
    u.pathname = "/" + process.argv[4]; console.log(u.href)' \
    "$DESKDB_TEST_DATABASE_URL" "$1" "$2" "$E2E_PG_DB"
}
DESKDB_DATABASE_URL="$(role_url deskdb_app "$APP_PW")"
export DESKDB_DATABASE_URL
E2E_PG_OWNER_URL="$(role_url deskdb_owner "$OWNER_PW")"
# Where the test reaches PostgreSQL with the logins that DeskDB hands out.
E2E_PG_SERVER="$(node -e 'const u = new URL(process.argv[1]); console.log(u.hostname + ":" + (u.port || 5432))' "$DESKDB_TEST_DATABASE_URL")"
export E2E_PG_SERVER
