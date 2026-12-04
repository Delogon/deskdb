#!/bin/sh
# Compress the embedded web build in place: every file becomes <name>.gz.
# internal/webui serves the compressed bytes as they are to clients that accept
# gzip and decompresses them for the rest. Usage: compress-web.sh <dist dir>
set -eu
dir="${1:?usage: compress-web.sh <dist dir>}"
find "$dir" -type f ! -name '.keep' ! -name '*.gz' | while IFS= read -r f; do
	gzip -9n -f "$f"
done
