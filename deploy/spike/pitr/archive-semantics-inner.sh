#!/bin/sh
# shellcheck disable=SC2015  # ok() always succeeds, so "a && ok || bad" is if-then-else here
# Runs inside postgres:19-alpine (busybox), as root: the archive_command contract of
# archive-wal.sh, file by file, without a server. Called by archive-semantics.sh.
set -eu
A=/spike/archive-wal.sh
S=/tmp/spool
mkdir -p "$S" /tmp/src
chown postgres:65532 "$S"
chmod 2770 "$S"
cd /tmp/src
head -c 16777216 /dev/urandom >seg1
head -c 16777216 /dev/urandom >seg2
printf '1\t0/3000000\tno recovery target specified\n' >hist
# The official image switches users with gosu or su-exec, depending on its version.
if command -v gosu >/dev/null; then AS=gosu; elif command -v su-exec >/dev/null; then AS=su-exec; else
	echo "FAIL neither gosu nor su-exec in the image"
	exit 1
fi
echo "switching to uid 70 with $AS"
run() { "$AS" postgres "$A" "$@"; }
ok() { echo "PASS $*"; }
bad() {
	echo "FAIL $*"
	exit 1
}

run seg1 000000010000000000000001 "$S" 0 && ok "copy exits 0" || bad "copy"
cmp -s seg1 "$S/000000010000000000000001" && ok "copy is identical" || bad "copy content"
st=$(stat -c '%a %u %g' "$S/000000010000000000000001")
[ "$st" = "640 70 65532" ] && ok "file mode, owner, group: $st (setgid spool gives the app's group)" || bad "mode $st"
[ -z "$(find "$S" -name '.partial.*')" ] && ok "no .partial file left" || bad "partial left"

run seg1 000000010000000000000001 "$S" 0 && ok "re-archive of identical bytes exits 0" || bad "re-archive identical"
if run seg2 000000010000000000000001 "$S" 0 2>/tmp/err; then bad "overwrite allowed"; fi
cmp -s seg1 "$S/000000010000000000000001" && ok "different bytes under an existing name: exit 1, file unchanged ($(cat /tmp/err))" || bad "file changed"
if run seg1 ../evil "$S" 0 2>/dev/null; then bad "path accepted"; fi
ok "a name with a slash is refused"

touch "$S/PAUSED"
run seg2 000000010000000000000002 "$S" 0 && ok "paused: exit 0" || bad "paused exit"
[ ! -e "$S/000000010000000000000002" ] && grep -q '^000000010000000000000002 .* paused$' "$S/DROPPED" && ok "paused: segment dropped and recorded in DROPPED: $(tail -n1 "$S/DROPPED")" || bad "paused drop"
run hist 00000002.history "$S" 0 && [ -e "$S/00000002.history" ] && ok "paused: a timeline history file is still copied" || bad "history"
[ "$(stat -c '%a %g' "$S/DROPPED")" = "640 65532" ] && ok "DROPPED is readable by the app's group (640, gid 65532)" || bad "DROPPED mode $(stat -c '%a %g' "$S/DROPPED")"
rm "$S/PAUSED"

used=$(du -sk "$S" | cut -f1)
run seg2 000000010000000000000003 "$S" "$used" && [ ! -e "$S/000000010000000000000003" ] && grep -q '^000000010000000000000003 .*spool full' "$S/DROPPED" && ok "cap reached ($used KiB): dropped: $(tail -n1 "$S/DROPPED")" || bad "cap"
run seg2 000000010000000000000004 "$S" $((used + 20000)) && [ -e "$S/000000010000000000000004" ] && ok "under the cap: copied" || bad "under cap"

# fsync: the file before the link, the directory after it (strace of the busybox applets).
apk add --no-cache strace >/dev/null 2>&1 || {
	echo "SKIP strace not installable"
	exit 0
}
cp seg1 /tmp/src/seg5
strace -f -qq -e trace=fsync,fdatasync,sync,syncfs,link,linkat,rename,renameat,renameat2 -o /tmp/strace.out \
	"$AS" postgres "$A" /tmp/src/seg5 000000010000000000000005 "$S" 0
echo "--- strace (fsync, link, rename) of one archive_command run:"
cat /tmp/strace.out
fsyncs=$(grep -c 'fsync(' /tmp/strace.out || true)
links=$(grep -c 'link' /tmp/strace.out || true)
renames=$(grep -c 'rename' /tmp/strace.out || true)
[ "$fsyncs" -ge 2 ] && [ "$links" -ge 1 ] && ok "fsync calls: $fsyncs, link calls: $links, rename calls: $renames" || bad "fsync proof: $fsyncs fsyncs"
