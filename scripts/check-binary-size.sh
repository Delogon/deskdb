#!/bin/sh
# Fail when the binary is over the budget in docs/ARCHITECTURE.md §7 (55 MB).
set -eu
bin="${1:-bin/deskdb}"
limit=55000000
size=$(wc -c < "$bin")
echo "binary size: $size bytes (budget $limit)"
if [ "$size" -gt "$limit" ]; then
	echo "binary is over the 55 MB budget" >&2
	exit 1
fi
