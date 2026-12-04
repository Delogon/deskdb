#!/usr/bin/env bash
# Documentation checks (see CONTRIBUTING.md): the generated configuration
# reference is current, relative links and anchors resolve, and every DESKDB_*
# variable in the Go code is in the reference. Run from anywhere.
set -euo pipefail
cd "$(dirname "$0")/.."
go run ./scripts/configdoc -check
go run ./scripts/checkdocs
