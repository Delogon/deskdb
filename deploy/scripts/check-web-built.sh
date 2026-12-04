#!/bin/sh
# GoReleaser's before hook: the web app must already be built and compressed into
# internal/webui/dist (the release workflow does that in an unprivileged job and downloads the
# result; locally run `sh deploy/scripts/prepare-web.sh` first). This script runs no web tooling.
set -eu
cd "$(dirname "$0")/../.."
if [ -z "$(find internal/webui/dist -type f ! -name '.keep' | head -n 1)" ]; then
	echo "internal/webui/dist is empty: build the web app first (sh deploy/scripts/prepare-web.sh)" >&2
	exit 1
fi
