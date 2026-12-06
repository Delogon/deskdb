#!/usr/bin/env bash
# Fails when a pull request adds a migration that
#   - reuses a number that already exists on the base branch (two files with
#     one number make the schema ambiguous), or
#   - is not above the highest migration of the latest release tag (a
#     released database must never receive a migration numbered below what it
#     already has from that release).
# Numbers between the release's highest and the base branch's highest are
# allowed: milestones reserve ranges and their waves merge in any order. The
# runner applies such a migration after higher ones and logs a warning.
# Usage: check-migrations.sh [base-ref]   (default origin/main)
set -euo pipefail
base="${1:-origin/main}"

numbers() { sed -n 's|^migrations/0*\([0-9]\+\)_.*\.sql$|\1|p'; }

on_base=$(git ls-tree --name-only "$base" migrations/ | numbers | sort -n)
release=$(git describe --tags --abbrev=0 --match 'v[0-9]*' "$base" 2>/dev/null || true)
floor=0
if [ -n "$release" ]; then
  floor=$(git ls-tree --name-only "$release" migrations/ | numbers | sort -n | tail -1)
  floor=${floor:-0}
fi

status=0
while read -r file; do
  [ -z "$file" ] && continue
  n=$(basename "$file" | sed -n 's|^0*\([0-9]\+\)_.*|\1|p')
  if grep -qx "$n" <<<"$on_base"; then
    echo "::error file=$file::migration number $n already exists on $base; take a free number from your reserved range"
    status=1
  fi
  if [ "$n" -le "$floor" ]; then
    echo "::error file=$file::migration $n is not above the highest migration of release $release ($floor); renumber it"
    status=1
  fi
done < <(git diff --name-only --diff-filter=A "$base"...HEAD -- 'migrations/*.sql')
exit $status
