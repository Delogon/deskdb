#!/bin/sh
# Regenerates api/openapi.json from the Go server and rebuilds the TypeScript
# client under web/src/lib/api/generated/.
set -eu

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

go run ./cmd/deskdb openapi -o api/openapi.json
go run ./cmd/deskdb mcp-tools --markdown -o docs/mcp-tools.md
go run ./scripts/pageblocks
pnpm gen:api
