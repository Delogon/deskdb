# Default environment for local development and tests.
# Scripts source this file; a `.env` file in the repository root overrides it.
# Never put production secrets in `.env` (it is ignored by git).

_DESKDB_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

export DESKDB_ENV="${DESKDB_ENV:-development}"
export DESKDB_ADDR="${DESKDB_ADDR:-127.0.0.1:8096}"
export DESKDB_PROFILE="${DESKDB_PROFILE:-standard}"
export DESKDB_LOG_FORMAT="${DESKDB_LOG_FORMAT:-text}"
export DESKDB_DATA_DIR="${DESKDB_DATA_DIR:-${_DESKDB_ROOT}/tmp/data}"

# Development ports avoid the usual 5432 and 8080, which are often taken.
export PG_PORT="${PG_PORT:-5440}"
export PG_USER="${PG_USER:-deskdb}"
export PG_PASSWORD="${PG_PASSWORD:-deskdb}"
export PG_DATABASE="${PG_DATABASE:-deskdb}"

export DESKDB_DATABASE_URL="${DESKDB_DATABASE_URL:-postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${PG_DATABASE}?sslmode=disable}"
export DESKDB_TEST_DATABASE_URL="${DESKDB_TEST_DATABASE_URL:-postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${PG_DATABASE}_test?sslmode=disable}"

# The Vite dev server serves the app; it proxies /api to DESKDB_ADDR.
export DESKDB_PUBLIC_ORIGIN="${DESKDB_PUBLIC_ORIGIN:-http://localhost:5173}"
export VITE_API_PROXY="${VITE_API_PROXY:-http://${DESKDB_ADDR}}"

# Local overrides.
if [ -f "${_DESKDB_ROOT}/.env" ]; then
  . "${_DESKDB_ROOT}/.env"
fi

unset _DESKDB_ROOT
