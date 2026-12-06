#!/bin/sh
# The archive_command contract of deploy/postgres-scripts/archive-wal.sh (M5-S12, docs/PITR.md),
# without a server, under the busybox of the PostgreSQL image: copy, mode and group, no
# overwrite, identical re-archive, refused names, PAUSED and cap drops recorded in DROPPED,
# history files always kept, the restore staging directory not counted. Also restore-wal.sh pads a
# trimmed segment back to 16 MiB.
#
# Usage: archive-semantics.sh [postgres-image]   (default postgres:19-alpine)
set -eu
image="${1:-postgres:19-alpine}"
here="$(cd "$(dirname "$0")" && pwd)"
scripts="$here/../postgres-scripts"

docker run --rm -i -v "$scripts:/deskdb:ro" --entrypoint /bin/sh "$image" -s <<'INNER'
# shellcheck disable=SC2015  # ok() always succeeds, so "a && ok || bad" is if-then-else here
set -eu
A=/deskdb/archive-wal.sh
S=/tmp/spool
mkdir -p "$S" /tmp/src
chown postgres:65532 "$S"
chmod 2770 "$S"
cd /tmp/src
head -c 16777216 /dev/urandom >seg1
head -c 16777216 /dev/urandom >seg2
printf '1\t0/3000000\tno recovery target specified\n' >hist
if command -v gosu >/dev/null; then AS=gosu; elif command -v su-exec >/dev/null; then AS=su-exec; else
	echo "FAIL neither gosu nor su-exec in the image"
	exit 1
fi
run() { "$AS" postgres "$A" "$@"; }
ok() { echo "PASS $*"; }
bad() {
	echo "FAIL $*"
	exit 1
}

run seg1 000000010000000000000001 "$S" 0 && ok "copy exits 0" || bad "copy"
cmp -s seg1 "$S/000000010000000000000001" && ok "copy is identical" || bad "copy content"
st=$(stat -c '%a %u %g' "$S/000000010000000000000001")
[ "$st" = "640 70 65532" ] && ok "mode, owner, group: $st" || bad "mode $st"
[ -z "$(find "$S" -name '.partial.*')" ] && ok "no .partial file left" || bad "partial left"
run seg1 000000010000000000000001 "$S" 0 && ok "re-archive of identical bytes exits 0" || bad "re-archive identical"
if run seg2 000000010000000000000001 "$S" 0 2>/dev/null; then bad "overwrite allowed"; fi
cmp -s seg1 "$S/000000010000000000000001" && ok "different bytes under an existing name: refused, file unchanged" || bad "file changed"
if run seg1 ../evil "$S" 0 2>/dev/null; then bad "path accepted"; fi
ok "a name with a slash is refused"

touch "$S/PAUSED"
run seg2 000000010000000000000002 "$S" 0 && ok "paused: exit 0" || bad "paused exit"
[ ! -e "$S/000000010000000000000002" ] && grep -q '^000000010000000000000002 .* paused$' "$S/DROPPED" && ok "paused: dropped and recorded" || bad "paused drop"
run hist 00000002.history "$S" 0 && [ -e "$S/00000002.history" ] && ok "paused: a history file is still copied" || bad "history"
[ "$(stat -c '%a %g' "$S/DROPPED")" = "640 65532" ] && ok "DROPPED is readable by the app's group" || bad "DROPPED mode"
rm "$S/PAUSED"

used=$(du -sk "$S" | cut -f1)
run seg2 000000010000000000000003 "$S" "$used" && [ ! -e "$S/000000010000000000000003" ] && grep -q '^000000010000000000000003 .*spool full' "$S/DROPPED" && ok "cap reached: dropped" || bad "cap"
run seg2 000000010000000000000004 "$S" $((used + 20000)) && [ -e "$S/000000010000000000000004" ] && ok "under the cap: copied" || bad "under cap"
# A staged restore in the spool does not count against the cap.
mkdir -p "$S/restore" && head -c 50000000 /dev/zero >"$S/restore/big"
used=$(du -sk "$S" | cut -f1)
run seg1 000000010000000000000005 "$S" $((used - 30000)) && [ -e "$S/000000010000000000000005" ] && ok "the restore staging directory is not counted" || bad "restore counted"

# restore-wal.sh: a trimmed segment comes back at 16 MiB, a missing one is exit 1.
mkdir -p /tmp/stage /tmp/pgwal
head -c 1000 seg1 >/tmp/stage/000000010000000000000009
/deskdb/restore-wal.sh 000000010000000000000009 /tmp/pgwal/RECOVERYXLOG /tmp/stage || bad "restore-wal exit"
X=/tmp/pgwal/RECOVERYXLOG
[ "$(stat -c %s "$X")" = 16777216 ] && [ "$(head -c 1000 "$X" | md5sum)" = "$(head -c 1000 seg1 | md5sum)" ] &&
	[ "$(tail -c +1001 "$X" | tr -d '\000' | wc -c)" = 0 ] && ok "restore-wal.sh pads a trimmed segment with zeros" || bad "restore-wal pad"
cp hist /tmp/stage/00000002.history
/deskdb/restore-wal.sh 00000002.history /tmp/pgwal/RECOVERYHISTORY /tmp/stage && cmp -s hist /tmp/pgwal/RECOVERYHISTORY && ok "restore-wal.sh copies a history file as it is" || bad "restore-wal history"
if /deskdb/restore-wal.sh 00000001000000000000000A /tmp/pgwal/X /tmp/stage; then bad "a missing file was found"; fi
ok "restore-wal.sh: a file that is not staged is exit 1"
echo "archive semantics: all checks passed"
INNER
