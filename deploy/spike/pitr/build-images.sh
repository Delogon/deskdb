#!/usr/bin/env bash
# Builds the images the spike needs, from deploy/Dockerfile:
#   deskdb:base        the app image as shipped (pg_dump, pg_restore)
#   deskdb:pitr2       the app image with pg_basebackup and pg_verifybackup added
#   deskdb:pitr3       the same plus pg_waldump (pg_verifybackup runs it to check the WAL)
#   deskdb-aio:spike   the all-in-one image as shipped
# The two variants are deploy/Dockerfile with a longer program list in the pgclient stage, made
# here with sed, so that they are exactly what the product change would build.
# Usage: build-images.sh
set -euo pipefail
# shellcheck source-path=SCRIPTDIR source=lib.sh
. "$(dirname "$0")/lib.sh"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

variant() {
	local out="$1"
	shift
	local list="/usr/local/bin/pg_dump /usr/local/bin/pg_restore" checks="" p
	for p in "$@"; do
		list="$list /usr/local/bin/$p"
		checks="$checks\\n    chroot /pgclient /usr/local/bin/$p --version; \\\\"
	done
	sed -e "s#for bin in /usr/local/bin/pg_dump /usr/local/bin/pg_restore; do#for bin in $list; do#" \
		-e "s#^\(    chroot /pgclient /usr/local/bin/pg_restore --version; \\\\\)\$#\1$checks#" \
		"$ROOT/deploy/Dockerfile" >"$out"
	grep -q "for bin in $list; do" "$out" || die "the program list of deploy/Dockerfile was not found: update build-images.sh"
	for p in "$@"; do
		grep -q "chroot /pgclient /usr/local/bin/$p --version" "$out" || die "version check for $p not added"
	done
}

variant "$work/Dockerfile.pitr2" pg_basebackup pg_verifybackup
variant "$work/Dockerfile.pitr3" pg_basebackup pg_verifybackup pg_waldump
note "variant pgclient stage (pitr3):"
sed -n '/^FROM postgres.* AS pgclient/,/^FROM alpine/p' "$work/Dockerfile.pitr3" | grep -n 'for bin in\|chroot'

# deploy/Dockerfile gives BUILDPLATFORM a default (linux/amd64) for the legacy builder; with the
# docker driver that default wins over the real platform, so name it.
case "$ARCH" in
x86_64) platform=linux/amd64 ;;
aarch64 | arm64) platform=linux/arm64 ;;
*) die "unknown architecture $ARCH" ;;
esac

build() {
	local tag="$1" file="$2" target="$3" t
	t=$(now)
	say "building $tag ($target)"
	docker buildx build --load --progress=plain --build-arg BUILDPLATFORM="$platform" -f "$file" --target "$target" -t "$tag" "$ROOT" 2>&1 | tail -n 25
	result build "f" "$tag built in $(elapsed "$t") s"
}

build deskdb:base "$ROOT/deploy/Dockerfile" runtime
build deskdb-aio:spike "$ROOT/deploy/Dockerfile" aio
build deskdb:pitr2 "$work/Dockerfile.pitr2" runtime
build deskdb:pitr3 "$work/Dockerfile.pitr3" runtime
