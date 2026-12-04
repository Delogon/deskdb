#!/bin/sh
# Build the web app and place it, gzip-compressed, where the Go binary embeds it.
# Used by GoReleaser's before hook; the Dockerfile does the same in its own stages.
set -eu
cd "$(dirname "$0")/../.."
pnpm install --frozen-lockfile --ignore-scripts
pnpm gen:api
pnpm -r build
find internal/webui/dist -mindepth 1 ! -name '.keep' -delete
cp -R web/dist/. internal/webui/dist/
sh scripts/compress-web.sh internal/webui/dist
