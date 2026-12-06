#!/bin/sh
# Starts, stops and inspects the development PostgreSQL 19 container.
#
# Uses plain `docker run` so it also works where the compose plugin is missing.
# The data lives in the named volume `deskdb-postgres-data`.
set -eu

PG_CONTAINER="${PG_CONTAINER:-deskdb-postgres}"
PG_IMAGE="${PG_IMAGE:-postgres:19-alpine}"
# 5440 avoids the usual 5432, which other projects on the machine often use.
PG_PORT="${PG_PORT:-5440}"
PG_USER="${PG_USER:-deskdb}"
PG_PASSWORD="${PG_PASSWORD:-deskdb}"
PG_DATABASE="${PG_DATABASE:-deskdb}"
PG_VOLUME="deskdb-postgres-data"

# PostgreSQL 18 and newer keep the cluster in /var/lib/postgresql.
PGDATA_DIR="/var/lib/postgresql"

container_id() {
  docker ps -aq --filter "name=^${PG_CONTAINER}$"
}

is_running() {
  [ -n "$(docker ps -q --filter "name=^${PG_CONTAINER}$")" ]
}

wait_ready() {
  i=0
  until docker exec "$PG_CONTAINER" pg_isready -h 127.0.0.1 -U "$PG_USER" -d "$PG_DATABASE" >/dev/null 2>&1; do
    i=$((i + 1))
    if [ "$i" -gt 60 ]; then
      echo "PostgreSQL did not become ready within 60s" >&2
      exit 1
    fi
    sleep 1
  done
}

up() {
  if is_running; then
    wait_ready
    echo "PostgreSQL is running on 127.0.0.1:${PG_PORT}"
    return
  fi
  if [ -n "$(container_id)" ]; then
    docker start "$PG_CONTAINER" >/dev/null
    wait_ready
    echo "PostgreSQL is running on 127.0.0.1:${PG_PORT}"
    return
  fi
  docker run -d \
    --name "$PG_CONTAINER" \
    --restart unless-stopped \
    -e POSTGRES_USER="$PG_USER" \
    -e POSTGRES_PASSWORD="$PG_PASSWORD" \
    -e POSTGRES_DB="$PG_DATABASE" \
    -p "127.0.0.1:${PG_PORT}:5432" \
    -v "${PG_VOLUME}:${PGDATA_DIR}" \
    --health-cmd "pg_isready -h 127.0.0.1 -U ${PG_USER} -d ${PG_DATABASE}" \
    --health-interval 2s \
    --health-timeout 2s \
    --health-retries 30 \
    "$PG_IMAGE" >/dev/null
  wait_ready
  echo "PostgreSQL ${PG_IMAGE} is running on 127.0.0.1:${PG_PORT}"
}

down() {
  if [ -n "$(container_id)" ]; then
    docker stop "$PG_CONTAINER" >/dev/null
    echo "PostgreSQL stopped (data is kept)"
  else
    echo "PostgreSQL container does not exist"
  fi
}

reset() {
  down
  docker rm "$PG_CONTAINER" >/dev/null 2>&1 || true
  docker volume rm "$PG_VOLUME" >/dev/null 2>&1 || true
  echo "PostgreSQL container and volume removed"
}

status() {
  if is_running; then
    echo "PostgreSQL is running"
  else
    echo "PostgreSQL is not running"
    exit 1
  fi
}

psql() {
  if ! is_running; then
    echo "PostgreSQL is not running; run \`make db-up\` first" >&2
    exit 1
  fi
  shift
  if [ "$#" -gt 0 ]; then
    docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_DATABASE" -c "$*"
  else
    docker exec -it "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_DATABASE"
  fi
}

case "${1:-}" in
  up) up ;;
  down) down ;;
  reset) reset ;;
  status) status ;;
  psql) psql "$@" ;;
  *)
    echo "Usage: $0 {up|down|reset|status|psql [SQL]}" >&2
    exit 2
    ;;
esac
