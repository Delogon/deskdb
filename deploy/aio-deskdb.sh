#!/bin/sh
# `deskdb` inside the all-in-one image. The master key lives in /data/secret.key unless the
# operator provides DESKDB_SECRET_KEY, and the config rejects both being set. The image therefore
# cannot set the file variable itself: this wrapper adds it for `docker exec <container> deskdb ...`.
if [ -z "${DESKDB_SECRET_KEY:-}" ] && [ -z "${DESKDB_SECRET_KEY_FILE:-}" ]; then
	DESKDB_SECRET_KEY_FILE=/data/secret.key
	export DESKDB_SECRET_KEY_FILE
fi
exec /usr/local/bin/deskdb.real "$@"
