# Contributing to DeskDB

Thank you for helping. DeskDB is an open-source database with a spreadsheet-style grid, written in Go and React on top of PostgreSQL. This page tells you how to set up, test, and send a change that we can merge quickly.

By taking part you agree to the [Code of Conduct](CODE_OF_CONDUCT.md). Who maintains DeskDB, and how somebody gets more access, is in [GOVERNANCE.md](GOVERNANCE.md). To report a security problem, do not open an issue. Follow [docs/SECURITY.md](docs/SECURITY.md#reporting-a-vulnerability).

## Before you start

- For a bug, search the [issues](https://github.com/Delogon/deskdb/issues) first, then [open a new one](https://github.com/Delogon/deskdb/issues/new). Include the version, what you did, what you expected and what happened.
- For a feature, open an issue before you write much code. Issues are also the place to discuss a change you have in mind. We prefer small, focused changes over large ones.
- Read [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md), especially section 4 (dependency policy), section 5 (core design) and section 6 (security baseline).

## Set up

You need Go 1.27, Node 26 with pnpm, Docker (for the development PostgreSQL), and `make`.

```sh
make deps     # Go modules and pnpm packages
make dev      # starts PostgreSQL 19 in Docker, builds the server, migrates, runs API and web app
```

`make dev` runs the API on `127.0.0.1:8096` and the web app on `http://localhost:5173`. The first time, the server log prints a setup token. Open the web app, go to `/setup` and create an admin. `make help` lists every target. Defaults live in `scripts/env.sh`. Put local overrides in a `.env` file, which git ignores.

If you do not want Docker, point `DESKDB_DATABASE_URL` at your own PostgreSQL 18 or later.

## Tests

| What | Command |
|---|---|
| Before you push: what CI checks most often fails on | `make precheck` |
| The same without the integration tests (a few minutes) | `make precheck-quick` |
| Everything | `make test` |
| Go tests, with the race detector | `make test-server` |
| Web unit tests (Vitest) | `make test-web` |
| End to end (Playwright) | `make e2e` |
| All linters | `make lint` |
| The docs check | `scripts/check-docs.sh` |

**The database for tests.** Go integration tests need a real PostgreSQL 18 or later. Run `make db-test` once. It creates an empty `deskdb_test` database next to the development one. Tests read `DESKDB_TEST_DATABASE_URL` (set by `scripts/env.sh`) and never touch the development database. Without the variable, the integration tests skip themselves, so a plain `go test ./...` still runs the unit tests. The URL must be a superuser's (the bootstrap connection): the tests create the three database roles of [INSTALL.md](docs/INSTALL.md#database-roles) on the server, migrate as `deskdb_owner` and run the whole suite as `deskdb_app`, like production. The roles are shared by every test database of the server; never drop them.

Each test binary works in a database of its own, `deskdb_test_p_<pid>`, copied from a migrated template `deskdb_test_tpl` (`internal/testutil`), so `go test ./...` runs the database packages side by side. The role in `DESKDB_TEST_DATABASE_URL` therefore needs the right to create databases. The copies of finished runs are dropped by the next run. `DESKDB_TEST_SHARD=2/4` runs only the second quarter of the database tests, split by test name; CI splits `internal/integration` across four jobs this way, and `make test-server` (`scripts/test-go.sh`) runs four shards side by side, which is several times faster than one `go test ./...` because those tests mostly wait on the database.

**Working locally.** While you iterate, run only what you changed:

```sh
go test -count=1 ./internal/records/...
go test -count=1 -run TestImport ./internal/integration
cd web && pnpm vitest run src/components/Grid.test.tsx
```

**Before you push, run `make precheck`.** It runs what CI most often fails on, in one go, and lists every failing step at the end: the web lint, type check, translations check (untranslated JSX text) and unit tests; golangci-lint; migration numbering, the OpenAPI document and API compatibility; the docs check; actionlint when workflows changed; and all Go tests with the race detector. `make precheck-quick` leaves out `internal/integration`. `make precheck ARGS=--e2e` adds the Playwright suite, and `ARGS=--container` builds both images and runs their smoke tests (Docker). CI also runs the fuzz smoke run, the security scans and CodeQL, which precheck does not. If you use another PostgreSQL than CI (version 19), say so in the pull request when a failure could depend on it.

CI skips the integration tests, fuzzing, the end-to-end suite, the web job and the images for a pull request that only changes documentation (`docs/`, Markdown files, `LICENSE`; see `scripts/ci-changes.sh`).

**What to test.** New functionality comes with automated tests in the same pull request, and a change without them is not merged unless the pull request says why a test is not practical. Every acceptance criterion of an issue gets a test where it is practical. Integration tests live in `internal/integration` and use the helpers of `harness_test.go`. They exercise the real HTTP API against a real database, as a browser would. Web tests use Vitest and Testing Library. Test what a person sees and does, not internal details. A bug fix starts with a test that fails.

## Code and documentation

- **Go.** Standard library first. Run `gofmt`. `make lint-server` (golangci-lint with its standard linters, among them `go vet`, staticcheck and errcheck) must pass. Errors are returned, not logged and swallowed. Every route checks authorisation through the matrix in `internal/authz` (see [docs/PERMISSIONS.md](docs/PERMISSIONS.md)).
- **SQL.** Never build SQL by joining strings. Names go through `internal/db/sqlbuilder`. See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#5-core-design).
- **Web.** TypeScript, formatted and linted by Biome (`pnpm format` fixes). Every user-visible string goes into both the English and German catalogues in `web/src/lib/i18n.tsx`. Keep the app keyboard-operable and accessible ([docs/ACCESSIBILITY.md](docs/ACCESSIBILITY.md)).
- **API.** `api/openapi.json` and the TypeScript client are generated. Never edit them by hand. Run `make gen-api` after an API change and commit the result. CI fails if the document is stale. Inside `/api/v1` only additive changes are allowed ([docs/API.md](docs/API.md#versioning)). A breaking change needs the pull request label `breaking-api-change` and a reason.
- **Configuration.** A new `DESKDB_*` variable goes into `internal/kernel`, and gets a description in `scripts/configdoc/main.go`. Then run `go run ./scripts/configdoc` to regenerate [docs/admin/configuration.md](docs/admin/configuration.md). The docs check fails if you forget.
- **Documentation.** Write for the reader, in plain, short sentences. User-facing behaviour is documented in `docs/guide/`, operator topics in `docs/admin/`. Run `scripts/check-docs.sh`: it checks that relative links and anchors resolve, that the generated configuration reference is current, and that every `DESKDB_*` variable in the Go code is in it. [docs/README.md](docs/README.md) is the index.
- **Audit.** Actions that change something people care about are written to the audit log and listed in [docs/AUDIT.md](docs/AUDIT.md).

### Previewing the documentation site

`docs/` is also published as a website at <https://delogon.github.io/deskdb/>, built by `site/` (Astro and Starlight) from the same Markdown files. Write the docs for GitHub as usual, with relative `.md` links; the site rewrites them. To preview your change:

```sh
pnpm install
pnpm --filter @deskdb/docs-site dev      # http://localhost:4321/deskdb/
pnpm --filter @deskdb/docs-site build    # the same build as CI
pnpm --filter @deskdb/docs-site check    # fails on a broken link or anchor in the built pages
```

A page added to `docs/` appears in the sidebar by its folder (`guide/`, `agents/`, `admin/`, `releases/`). A new page at the top level of `docs/` needs an entry in `site/astro.config.mjs`.

## Dependencies

The policy is in [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#4-dependency-policy). In short:

1. Prefer the standard library. Every addition is questioned.
2. A dependency must be truly open source with a licence on the allow-list (MIT, BSD-2, BSD-3, ISC, Apache-2.0, PostgreSQL). Nothing source-available, no GPL or AGPL in our repository or image.
3. No copied or vendored source from other projects.
4. It needs a release in the last twelve months and a maintainer with a track record.
5. Say in the pull request, in one line, why it is needed. CI checks licences, known vulnerabilities and lockfiles. Commit lockfiles (`go.sum`, `pnpm-lock.yaml`).

## Database migrations

Migrations are SQL files in `migrations/`, named `NNNN_short_name.sql`, with a four-digit number. They are embedded in the binary and only move forward. Rules:

- Take the next number after the highest on `main`, or a number from the range your milestone reserved. CI (`scripts/check-migrations.sh`) fails if a new migration reuses a number that exists on the target branch, or is not above the highest migration of the latest release. A lower number than the target branch's highest is allowed: the runner applies it after the higher ones and logs a warning.
- Never edit a migration that was released. The restore checks the checksums of migrations. Add a new one.
- Make them safe for a live database: add before you remove, backfill in batches, keep each migration in one transaction.
- Test them. The upgrade test (`TestUpgrade`) starts from an older layout and runs the smoke checks. See [docs/UPGRADING.md](docs/UPGRADING.md).
- Backup and restore must keep working. See [docs/BACKUP.md](docs/BACKUP.md).

Some shared files (application wiring, the audit catalogue, the translation catalogues and similar) carry marker comments such as `// M6-A07` or `<!-- M6-A07 -->`: work items that are built in parallel each add their lines only under their own marker, so that their branches merge without conflicts. Leave the markers in place.

## Commits and pull requests

- **Branch** from `main`. One topic per branch.
- **Commit messages** use the form `type(scope): summary`, in the imperative, with the issue number where there is one, for example `feat(m4): scheduled backups (#83)` or `fix(web): keep field modal state when the table refetches`. Types: `feat`, `fix`, `docs`, `test`, `refactor`, `chore`, `ci`. Explain *why* in the body when it is not obvious. Keep generated files in the commit that changes their source.
- **Do not commit** build output, `.env` files, secrets, or the `deskdb` binary. Stage files by name.
- **Pull requests** describe what changed and why, link the issue (`Closes #123`), and say how you tested and which tests you added. Keep them small enough to review in one sitting. Screenshots help for UI changes. CI must be green.
- **Review.** Expect questions. Reply, push fixes as new commits, and we squash or merge when it is ready.
- **Licence.** DeskDB is released under the GNU Affero General Public License v3 ([LICENSE](LICENSE)). By contributing you agree that your work is released under it.

## Releases

Maintainers cut releases from version tags. How, and how artifacts are signed, is in [docs/INSTALL.md](docs/INSTALL.md#releasing-maintainers).
