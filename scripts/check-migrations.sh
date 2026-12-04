#!/usr/bin/env bash
# Fails when a pull request adds a migration whose number is not higher than
# every migration on the base branch: such a file would be applied after
# higher ones on databases that already have them (or collide with another
# branch's number). Usage: check-migrations.sh [base-ref]   (default origin/main)
set -euo pipefail
base="${1:-origin/main}"
max=$(git ls-tree --name-only "$base" migrations/ | sed -n 's|^migrations/0*\([0-9]\+\)_.*\.sql$|\1|p' | sort -n | tail -1)
status=0
while read -r file; do
  [ -z "$file" ] && continue
  n=$(basename "$file" | sed -n 's|^0*\([0-9]\+\)_.*|\1|p')
  if [ "$n" -le "$max" ]; then
    echo "::error file=$file::migration $n is not higher than the highest on $base ($max); renumber it"
    status=1
  fi
done < <(git diff --name-only --diff-filter=A "$base"...HEAD -- 'migrations/*.sql')
exit $status
