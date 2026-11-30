# Default environment for local development and tests.
# Scripts source this file; a `.env` file in the repository root overrides it.
# Never put production secrets in `.env` (it is ignored by git).

_DATENBANK_ROOT="$(cd "$(dirname "$0")/.." && pwd)"

export DATENBANK_ENV="${DATENBANK_ENV:-development}"
export DATENBANK_ADDR="${DATENBANK_ADDR:-127.0.0.1:8096}"
export DATENBANK_PROFILE="${DATENBANK_PROFILE:-standard}"
export DATENBANK_LOG_FORMAT="${DATENBANK_LOG_FORMAT:-text}"
export DATENBANK_DATA_DIR="${DATENBANK_DATA_DIR:-${_DATENBANK_ROOT}/tmp/data}"

# Development ports avoid the usual 5432 and 8080, which are often taken.
export PG_PORT="${PG_PORT:-5440}"
export PG_USER="${PG_USER:-datenbank}"
export PG_PASSWORD="${PG_PASSWORD:-datenbank}"
export PG_DATABASE="${PG_DATABASE:-datenbank}"

export DATENBANK_DATABASE_URL="${DATENBANK_DATABASE_URL:-postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${PG_DATABASE}?sslmode=disable}"
export DATENBANK_TEST_DATABASE_URL="${DATENBANK_TEST_DATABASE_URL:-postgres://${PG_USER}:${PG_PASSWORD}@127.0.0.1:${PG_PORT}/${PG_DATABASE}_test?sslmode=disable}"

# The Vite dev server serves the app; it proxies /api to DATENBANK_ADDR.
export DATENBANK_PUBLIC_ORIGIN="${DATENBANK_PUBLIC_ORIGIN:-http://localhost:5173}"
export VITE_API_PROXY="${VITE_API_PROXY:-http://${DATENBANK_ADDR}}"

# Local overrides.
if [ -f "${_DATENBANK_ROOT}/.env" ]; then
  . "${_DATENBANK_ROOT}/.env"
fi

unset _DATENBANK_ROOT
