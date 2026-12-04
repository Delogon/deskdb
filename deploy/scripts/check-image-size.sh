#!/bin/sh
# Fail when an image is over its compressed size budget (docs/ARCHITECTURE.md section 7).
# Usage: check-image-size.sh <image> [limit-bytes]   (default 40 MB, the main image's budget)
#
# The figure is the gzip-compressed `docker save` tarball, an upper bound close to what a
# registry stores. Pass a very large limit to only report the size (the all-in-one image).
set -eu
image="${1:?usage: check-image-size.sh <image> [limit-bytes]}"
limit="${2:-40000000}"
size=$(docker save "$image" | gzip -6 | wc -c)
echo "$image: $size bytes compressed (budget $limit)"
if [ -n "${GITHUB_STEP_SUMMARY:-}" ]; then
	echo "- \`$image\`: $size bytes compressed, $(docker image inspect -f '{{.Size}}' "$image") bytes unpacked" >>"$GITHUB_STEP_SUMMARY"
fi
if [ "$size" -gt "$limit" ]; then
	echo "$image is over its compressed size budget" >&2
	exit 1
fi
