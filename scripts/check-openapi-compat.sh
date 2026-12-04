#!/usr/bin/env bash
# Fails when api/openapi.json breaks API clients compared with a baseline
# (removed paths, fields or enum values, newly required inputs; see
# scripts/openapicompat and docs/API.md, "Versioning").
#
# Baseline, in this order:
#   1. $OPENAPI_BASELINE_REF if set (any git ref);
#   2. the newest release tag (v*), which is what the policy means by "the last
#      release": /api/v1 is stable from 1.0;
#   3. while no release exists, the pull request's base branch (the first
#      argument, default origin/main), so that the API cannot break unnoticed
#      before the first tag.
#
# Override: OPENAPI_ALLOW_BREAKING=1 (CI sets it when the pull request carries
# the label "breaking-api-change") reports the breaking changes but passes.
#
# Usage: scripts/check-openapi-compat.sh [base-ref]
set -euo pipefail

fallback="${1:-origin/main}"
ref="${OPENAPI_BASELINE_REF:-}"
if [ -z "$ref" ]; then
  ref=$(git describe --tags --abbrev=0 --match 'v[0-9]*' 2>/dev/null || true)
fi
if [ -z "$ref" ]; then
  ref="$fallback"
  echo "no release tag yet: comparing api/openapi.json with $ref"
else
  echo "comparing api/openapi.json with $ref"
fi

old=$(mktemp)
trap 'rm -f "$old"' EXIT
if ! git show "$ref:api/openapi.json" >"$old" 2>/dev/null; then
  echo "$ref has no api/openapi.json: nothing to compare with"
  exit 0
fi

flags=()
if [ "${OPENAPI_ALLOW_BREAKING:-}" = "1" ]; then
  flags+=(--allow-breaking)
fi
go run ./scripts/openapicompat "${flags[@]}" "$old" api/openapi.json
