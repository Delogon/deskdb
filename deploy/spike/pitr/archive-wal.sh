#!/bin/sh
# PostgreSQL archive_command for the PITR spike (M5-S12): copy one finished WAL file into the
# spool directory that the DeskDB app container ships from. POSIX sh, runs with the busybox of
# postgres:19-alpine and with GNU coreutils.
#
#   archive_command = '/path/archive-wal.sh %p %f /wal-spool 1048576'
#
# Arguments: %p (path of the WAL file, relative to the data directory, which is the current
# directory), %f (its file name), the spool directory, and the spool cap in KiB (0: no cap).
#
# Guarantees (PostgreSQL's archive_command contract):
#   - exit 0 only when the file is in the spool under its name and on disk (fsync of the file,
#     then of the directory);
#   - never overwrite: a name that exists is success when the bytes are identical (a re-archive
#     after a crash) and failure otherwise;
#   - a copy interrupted at any point leaves only a ".partial.*" file, never a file under the
#     segment's own name; the name appears atomically with a hard link (link(2) fails when the
#     name exists, so even two archivers at once cannot overwrite).
#
# Backpressure (deliberate chain break): when the file PAUSED exists in the spool (the app writes
# it when the disk guard is at warning) or the spool holds more than the cap, a WAL segment is not
# copied: its name is appended to DROPPED (fsynced) and the command exits 0, so that PostgreSQL
# recycles the segment instead of filling pg_wal. Timeline history files are small and needed for
# every later restore, so they are always copied.
#
# Spike only: if the file SLOW exists in the spool, the command sleeps that many seconds after
# the copy and before the link, so that a test can kill it in the middle.
set -u

src="${1:?usage: archive-wal.sh %p %f <spool> [cap-kib]}"
name="${2:?missing %f}"
spool="${3:?missing spool directory}"
cap_kib="${4:-0}"

log() { printf 'archive-wal: %s\n' "$*" >&2; }

case "$name" in
'' | .* | */*)
	log "refusing file name '$name'"
	exit 1
	;;
esac

dst="$spool/$name"

# A re-archive of a file that is already in the spool: success only if the bytes are identical.
if [ -e "$dst" ]; then
	if cmp -s "$src" "$dst"; then
		exit 0
	fi
	log "$dst exists with different content; not overwriting"
	exit 1
fi

case "$name" in
*.history | *.backup) segment=0 ;;
*) segment=1 ;;
esac

if [ "$segment" = 1 ]; then
	reason=""
	if [ -e "$spool/PAUSED" ]; then
		reason="paused"
	elif [ "$cap_kib" -gt 0 ]; then
		used=$(du -sk "$spool" | cut -f1)
		if [ "$used" -ge "$cap_kib" ]; then
			reason="spool full (${used} KiB of ${cap_kib} KiB)"
		fi
	fi
	if [ -n "$reason" ]; then
		printf '%s %s %s\n' "$name" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$reason" >>"$spool/DROPPED" || exit 1
		# PostgreSQL's umask makes new files 0600; the shipper (the spool's group) must read it.
		chmod 0640 "$spool/DROPPED" && sync "$spool/DROPPED" || exit 1
		log "dropped $name: $reason (the WAL chain is broken until the next base backup)"
		exit 0
	fi
fi

tmp="$spool/.partial.$name.$$"
if ! cp "$src" "$tmp"; then
	rm -f "$tmp"
	exit 1
fi
# The shipper in the app container reads (group) and deletes (group write on the directory).
if ! chmod 0640 "$tmp" || ! sync "$tmp"; then
	rm -f "$tmp"
	exit 1
fi

if [ -f "$spool/SLOW" ]; then
	sleep "$(cat "$spool/SLOW")"
fi

if ! ln "$tmp" "$dst" 2>/dev/null; then
	rm -f "$tmp"
	if [ -e "$dst" ] && cmp -s "$src" "$dst"; then
		exit 0
	fi
	log "could not link $dst"
	exit 1
fi
rm -f "$tmp"
# The new name (and the removal of the temporary one) must survive a power cut.
sync "$spool" || exit 1
exit 0
