#!/usr/bin/env bash
# Runs, on your machine, the CI checks that most often fail, so that a push
# rarely comes back red. Every step runs even when an earlier one fails; the
# summary at the end lists what failed and how long each step took.
#
#   scripts/precheck.sh            lint, generated files, docs, web, all Go tests
#   scripts/precheck.sh --quick    the same without internal/integration (minutes)
#   scripts/precheck.sh --e2e      also the Playwright suite (needs the browsers)
#   scripts/precheck.sh --container  also build the images and run their smoke tests (Docker)
#
# Go tests that need PostgreSQL use DESKDB_TEST_DATABASE_URL (scripts/env.sh
# sets it; `make db-test` creates the database). Without a reachable database
# they skip themselves, and the summary says so. CI runs PostgreSQL 19.
#
# Not covered here: CodeQL, the dependency review, the image vulnerability
# scan and the scanners of the security job. Read their CI results.
set -uo pipefail
cd "$(dirname "$0")/.." || exit 1
# shellcheck source=scripts/env.sh
. ./scripts/env.sh
# Tools run with `go run pkg@version` build with this module's Go toolchain,
# not with an older Go installed on the machine.
GOTOOLCHAIN="$(go env GOVERSION)"
export GOTOOLCHAIN

quick=0 e2e=0 container=0
for arg in "$@"; do
  case "$arg" in
    --quick) quick=1 ;;
    --e2e) e2e=1 ;;
    --container) container=1 ;;
    -h|--help) sed -n '2,17p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    *) echo "unknown option: $arg (see --help)" >&2; exit 2 ;;
  esac
done

failed=()
summary=()
step() {
  local name="$1"; shift
  local start=$SECONDS
  printf '\n\033[1m== %s\033[0m\n' "$name"
  if "$@"; then
    summary+=("$(printf 'ok    %4ss  %s' $((SECONDS - start)) "$name")")
  else
    summary+=("$(printf 'FAIL  %4ss  %s' $((SECONDS - start)) "$name")")
    failed+=("$name")
  fi
}
# warn_step is a step whose failure is reported but does not fail precheck.
warn_step() {
  local name="$1"; shift
  local start=$SECONDS
  printf '\n\033[1m== %s\033[0m\n' "$name"
  if "$@"; then
    summary+=("$(printf 'ok    %4ss  %s' $((SECONDS - start)) "$name")")
  else
    summary+=("$(printf 'WARN  %4ss  %s (CI fails unless the PR has the breaking-api-change label)' $((SECONDS - start)) "$name")")
  fi
}

base="origin/main"
git fetch --quiet origin main 2>/dev/null || echo "note: could not fetch origin/main; comparing with the local copy" >&2

db_note=""
if [ -n "${DESKDB_TEST_DATABASE_URL:-}" ] && command -v pg_isready >/dev/null 2>&1 &&
  ! pg_isready -q -d "$DESKDB_TEST_DATABASE_URL" 2>/dev/null; then
  db_note="PostgreSQL at DESKDB_TEST_DATABASE_URL is not reachable: database tests were skipped (make db-test)"
fi

# Web first: it is fast and the generated client feeds the type check.
if [ ! -d node_modules ] || [ pnpm-lock.yaml -nt node_modules/.modules.yaml ]; then
  step "pnpm install" pnpm install --frozen-lockfile --ignore-scripts
fi
step "Web: generate the API client" pnpm gen:api
step "Web: Biome lint and format" pnpm lint
step "Web: TypeScript" pnpm typecheck
step "Web: translations (untranslated JSX text, locale parity)" pnpm i18n:lint
step "Web: unit tests" pnpm test
step "Web: licence allow-list" sh -c 'node --test scripts/check-web-licenses.test.mjs && node scripts/check-web-licenses.mjs'

step "Go: migrations numbered above main's" scripts/check-migrations.sh "$base"
step "Go: lint (golangci-lint)" make lint-server
# scripts/env.sh sets a public origin for development; CI generates without one.
step "Go: OpenAPI document is up to date (else: make gen-api)" sh -c \
  'env -u DESKDB_PUBLIC_ORIGIN go run ./cmd/deskdb openapi -o /dev/stdout | diff -u api/openapi.json -'
# A breaking change is allowed before v1, with the breaking-api-change label on
# the pull request, so this one only warns.
warn_step "Go: API compatibility with the last release" scripts/check-openapi-compat.sh "$base"
step "Docs check" scripts/check-docs.sh
if ! git diff --quiet "$base" -- .github/; then
  step "Workflows (actionlint)" go run github.com/rhysd/actionlint/cmd/actionlint@914e7df21a07ef503a81201c76d2b11c789d3fca
fi

if [ "$quick" = 1 ]; then
  # shellcheck disable=SC2046 # one argument per package
  step "Go: tests without internal/integration (race detector)" \
    go test -race -count=1 -timeout 30m $(go list ./... | grep -v '/internal/integration$')
else
  step "Go: all tests (race detector; integration in 4 shards side by side)" scripts/test-go.sh 4
fi

if [ "$e2e" = 1 ]; then
  step "End-to-end (Playwright, binary size budget)" ./scripts/e2e.sh
fi
if [ "$container" = 1 ]; then
  step "Container: main image" make image
  step "Container: main image smoke test" deploy/scripts/smoke-app.sh deskdb:dev
  step "Container: all-in-one image" docker build -f deploy/Dockerfile --target aio -t deskdb-aio:dev .
  step "Container: all-in-one smoke test" deploy/scripts/smoke-aio.sh deskdb-aio:dev
  step "Container: all-in-one smoke test, fallback settings" deploy/scripts/smoke-aio.sh deskdb-aio:dev --fallback
fi

printf '\n\033[1m== Summary\033[0m\n'
printf '%s\n' "${summary[@]}"
[ -n "$db_note" ] && printf '\nnote: %s\n' "$db_note"
if [ "${#failed[@]}" -gt 0 ]; then
  printf '\n%s step(s) failed.\n' "${#failed[@]}"
  exit 1
fi
printf '\nAll checks passed. CI also runs the fuzz smoke run, the security scans and CodeQL.\n'
