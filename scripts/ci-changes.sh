#!/bin/sh
# Prints code=true unless every file a pull request changes is documentation
# (docs/, Markdown files, LICENSE). CI skips the integration tests, fuzzing,
# end-to-end tests, the web job and the container images for such pull
# requests; lint, the docs check, the Go package tests (some read docs/) and the
# security scans still run. Pushes to main always run everything.
#
# Usage: scripts/ci-changes.sh BASE HEAD   (in CI: the merge commit's parents)
set -eu
base="$1"
head="$2"

if [ -z "$base" ] || ! git rev-parse --verify --quiet "$base^{commit}" >/dev/null; then
  echo "code=true"
  exit 0
fi

code=false
for f in $(git diff --name-only "$base" "$head"); do
  case "$f" in
    docs/*|*.md|LICENSE) ;;
    *) code=true; echo "code change: $f" >&2; break ;;
  esac
done
echo "code=$code"
