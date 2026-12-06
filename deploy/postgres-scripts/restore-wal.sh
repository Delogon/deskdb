#!/bin/sh
# restore_command of a point-in-time restore (M5-S12, docs/PITR.md):
#
#   restore_command = '/deskdb/restore-wal.sh %f %p <stage>/wal'
#
# `deskdb restore --to` staged the WAL segments without their zero tail (a segment that
# archive_timeout closed early is mostly zeros); this copies one back and pads it to 16 MiB.
# A file that is not staged is the normal end of the archive: exit 1, which PostgreSQL expects.
set -u
name="${1:?usage: restore-wal.sh %f %p <dir>}"
dst="${2:?missing %p}"
dir="${3:?missing the staged WAL directory}"
src="$dir/$name"
[ -f "$src" ] || exit 1
cp "$src" "$dst" || exit 1
case "$name" in
*.history | *.backup | *.partial) exit 0 ;;
esac
# 16 MiB = 16777216 bytes. dd with count=0 extends the file without writing.
dd if=/dev/null of="$dst" bs=1 seek=16777216 count=0 2>/dev/null || exit 1
exit 0
