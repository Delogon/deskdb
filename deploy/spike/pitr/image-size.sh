#!/usr/bin/env bash
# Spike point (f): the size of the app image with pg_basebackup and pg_verifybackup (and
# pg_waldump) added, against the 40 MB compressed budget (docs/ARCHITECTURE.md section 7,
# measured with deploy/scripts/check-image-size.sh as CI does). Needs build-images.sh first.
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

budget=40000000
size_of() {
	# check-image-size.sh prints "<image>: <bytes> bytes compressed (budget N)"; it fails over the
	# budget, which is a measurement here, not a reason to stop.
	local out
	out=$("$ROOT/deploy/scripts/check-image-size.sh" "$1" "$2" 2>&1 || true)
	printf '%s\n' "$out" >&2
	sed -n 's/.*: \([0-9]*\) bytes compressed.*/\1/p' <<<"$out" | head -n1
}
unpacked() { docker image inspect -f '{{.Size}}' "$1"; }

say "image sizes"
base=$(size_of deskdb:base "$budget")
p2=$(size_of deskdb:pitr2 "$budget")
p3=$(size_of deskdb:pitr3 "$budget")
aio=$(size_of deskdb-aio:spike 1000000000)

verdict() { if [ "$1" -le "$budget" ]; then echo "within budget, $((budget - $1)) bytes left"; else echo "OVER budget by $(($1 - budget)) bytes"; fi; }
result image-size f "deskdb:base (as shipped) $base bytes compressed, $(unpacked deskdb:base) unpacked; $(verdict "$base")"
result image-size f "deskdb:pitr2 (+pg_basebackup, pg_verifybackup) $p2 bytes compressed (+$((p2 - base))), $(unpacked deskdb:pitr2) unpacked; $(verdict "$p2")"
result image-size f "deskdb:pitr3 (+pg_waldump too) $p3 bytes compressed (+$((p3 - base))), $(unpacked deskdb:pitr3) unpacked; $(verdict "$p3")"
result image-size f "deskdb-aio:spike $aio bytes compressed, $(unpacked deskdb-aio:spike) unpacked (no budget; it already carries every PostgreSQL program)"

note "programs and libraries added (files in pitr3 that are not in base)"
list() { docker run --rm --entrypoint /bin/sh "$1" -c 'find / -xdev -type f \( -path "/usr/local/*" -o -path "/usr/lib/*" -o -path "/lib/*" \) -exec stat -c "%n %s" {} + 2>/dev/null || true' | sort; }
list deskdb:base >/tmp/files-base
list deskdb:pitr3 >/tmp/files-pitr3
added=$(comm -13 /tmp/files-base /tmp/files-pitr3)
printf '%s\n' "$added"
result image-size f "files added by the variant: $(awk '{ printf "%s%s=%s", (NR > 1 ? ", " : ""), $1, $2 }' <<<"$added")"
docker run --rm --entrypoint /usr/local/bin/pg_basebackup deskdb:pitr3 --version
docker run --rm --entrypoint /usr/local/bin/pg_verifybackup deskdb:pitr3 --version
docker run --rm --entrypoint /usr/local/bin/pg_waldump deskdb:pitr3 --version
result image-size f "client programs in the variant: $(docker run --rm --entrypoint /usr/local/bin/pg_basebackup deskdb:pitr3 --version)"
