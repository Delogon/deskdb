#!/usr/bin/env bash
# Runs every fuzz target for the same time each. Usage: scripts/fuzz.sh [fuzztime]
# (default 20s). CI runs it as a smoke test in the server job; the nightly
# workflow runs it for much longer (docs/SECURITY.md). A new fuzz target goes
# on the list below, and the check at the end fails when one is missing.
set -euo pipefail
cd "$(dirname "$0")/.."

fuzztime="${1:-20s}"

# package:target
targets=(
  "./internal/formulas:FuzzCompile"
  "./internal/db/sqlbuilder:FuzzBuilder"
  "./internal/records:FuzzCompileQuery"
  "./internal/transfer:FuzzParseCSV"
  "./internal/backup:FuzzVerifyArchive"
  "./internal/backup/crypt:FuzzEncryptedArchive"
  "./internal/oauth:FuzzParseAuthorize"
  "./internal/oauth:FuzzParseTokenRequest"
  "./internal/oauth:FuzzRedirectAllowed"
  "./internal/oauth:FuzzCheckMetadata"
)

# Every Fuzz function in the repository must be listed.
status=0
while IFS= read -r found; do
  pkg="./$(dirname "${found%%:*}")"
  name="$(sed -n 's/^func \(Fuzz[A-Za-z0-9_]*\)(.*/\1/p' <<<"${found#*:}")"
  listed=0
  for t in "${targets[@]}"; do
    [ "$t" = "$pkg:$name" ] && listed=1
  done
  if [ "$listed" = 0 ]; then
    echo "::error::$pkg:$name is a fuzz target that scripts/fuzz.sh does not run"
    status=1
  fi
done < <(grep -rn --include='*_test.go' '^func Fuzz' internal cmd | sed 's/^\([^:]*\):[0-9]*:/\1:/')
[ "$status" = 0 ] || exit 1

for t in "${targets[@]}"; do
  pkg="${t%%:*}"
  name="${t##*:}"
  echo "=== fuzz $name ($pkg) for $fuzztime"
  go test -run '^$' -fuzz "^${name}\$" -fuzztime "$fuzztime" "$pkg"
done
