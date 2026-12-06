#!/bin/sh
# Stand-in for the app's WAL shipper (M5-S12 spike), run inside the app container: moves every
# finished file from the spool to an archive directory (the "target"): copy to a temporary name,
# fsync, link under the final name (never overwriting), compare SHA-256, and only then delete it
# from the spool. Proves that the app container's user can read and delete what PostgreSQL wrote.
# Usage: ship-sim.sh <spool> <archive-dir>
set -eu
spool="$1"
dest="$2"
mkdir -p "$dest"
shipped=0
for f in "$spool"/*; do
	[ -f "$f" ] || continue
	name=$(basename "$f")
	case "$name" in
	PAUSED | DROPPED | SLOW) continue ;;
	esac
	sum=$(sha256sum "$f" | cut -d' ' -f1)
	if [ -e "$dest/$name" ]; then
		# Already shipped (PostgreSQL archived it again after a crash): drop the spool copy only if
		# the bytes are the same.
		[ "$(sha256sum "$dest/$name" | cut -d' ' -f1)" = "$sum" ] || {
			echo "ship: $name differs from the shipped copy" >&2
			exit 1
		}
	else
		cp "$f" "$dest/.partial.$name"
		sync "$dest/.partial.$name"
		ln "$dest/.partial.$name" "$dest/$name"
		rm "$dest/.partial.$name"
		sync "$dest"
		[ "$(sha256sum "$dest/$name" | cut -d' ' -f1)" = "$sum" ] || {
			echo "ship: checksum mismatch for $name" >&2
			exit 1
		}
	fi
	rm "$f"
	shipped=$((shipped + 1))
done
sync "$spool"
echo "shipped $shipped"
