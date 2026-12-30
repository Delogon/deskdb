# Architecture

Status: decided, updated 26 November 2026.

The brief these decisions answer: reliable, secure and as light on resources as possible; at home on a Raspberry Pi or mini PC, credible in an enterprise; small to medium workloads; single node; lightweight and modular; integrate only true open source, otherwise build it; never copy code.

## 1. The shape

```
Browser ── HTTPS ──▶ reverse proxy (the user's: Caddy, Traefik, Nginx Proxy Manager)
                           │
                           ▼
                ┌──────────────────────────┐          ┌─────────────────────────────┐
                │ deskdb (one Go binary)   │          │ PostgreSQL 18 or newer      │
                │  • static React app      │          │  • our metadata             │
                │  • REST API + OpenAPI    │  TCP     │  • one schema per base      │
                │  • WebSocket (realtime)  │ ───────▶ │  • outbox, jobs, sessions,  │
                │  • background jobs       │          │    audit log, history       │
                │  • files (disk or S3)    │          └─────────────────────────────┘
                └──────────────────────────┘
```

A default install is two processes: the app and Postgres. An S3-compatible store for attachments is optional.

## 2. Decisions

### D0 — Licence: AGPL-3.0

**Choice.** The project is licensed under AGPL-3.0. One edition, OSI-approved.

**Why.** It keeps a single open edition viable against someone offering a closed fork as a service, and it still allows paid hosting and support. Apache-2.0 is easier for some enterprises to approve, but it permits a closed fork. Every dependency is on the permissive allow-list of section 4, so all of them are compatible with either licence.

### D1 — Backend: Go

**Choice.** Go for the whole server. Version 1.27.

**Why, against the criteria**

- **Security.** Go is memory-safe. The standard library already covers routing, cross-origin request protection, structured logging, cryptography and JSON, so the server needs few third-party dependencies. A small dependency tree is a small supply-chain target, which mattered in 2026: malicious Go modules and npm packages were published, and the Trivy GitHub Action's tags were repointed at impostor commits.
- **Efficiency.** Go compiles to a static binary and cross-compiles to arm64 and armv7 by setting environment variables. That matters for a product that must run on a Pi.
- **Reliability and fit.** What we need is available, actively maintained and permissively licensed in Go: the Postgres driver (`pgx`), a WebSocket library, WebAuthn, a WebAssembly runtime for sandboxing, and an OpenAPI framework.
- **Maintainability.** A simple language with fast builds keeps the code easy to review, for people and for contributors.

**Trade-off.** Rust would use less memory and CPU for the app process and rules out data races at compile time. It costs a much larger dependency tree, a second-tier armv7 target, slower builds and a smaller pool of contributors. The app process is a minor share of the total footprint because Postgres dominates, so Go's advantages elsewhere win. Rust stays an option for an isolated piece if one is ever needed, for example a collaboration sidecar.

### D2 — Frontend: React and TypeScript as a static single-page app

**Choice.** React 19, TypeScript 7, built with Vite 8, routed with TanStack Router. No server-side rendering: the Go binary embeds the built files.

**Why**

- **Efficiency and security.** The server does no JavaScript work per request. There is no Node on the server to run, patch or protect.
- **Ecosystem.** React has the largest pool of maintained libraries and contributors, and every building block below supports React 19. Vue and Svelte are equally capable, but shallower here.
- **One contract.** The Go server generates an OpenAPI document. The TypeScript client, types and validators are generated from it (see section 5).

**Trade-off.** The first load ships the app, so routes are split into separate chunks. Search engine indexing is irrelevant behind sign-in.

### D3 — The grid: we build it

The grid is the heart of the product, and no permissively licensed grid qualifies (checked 25 November 2026):

| Grid | Why not |
|---|---|
| Glide Data Grid (MIT) | No commits since January 2026. Stable release dates from February 2024. Declares support only up to React 18. Requires `lodash`, `marked` and a carousel library. |
| AG Grid Community (MIT) | Range selection and clipboard operations are Enterprise-only. |
| Handsontable | Proprietary, and its licence forbids building competing software. |
| RevoGrid (MIT core) | Small community. Its React wrapper is 11 minor versions behind the core. Has a paid Pro tier. |
| Univer (Apache-2.0) | A full spreadsheet engine: heavy for a grid of records. |
| react-data-grid (MIT) | Permanently labelled beta. |

**Choice.** Our own grid package on TanStack Table 9 and TanStack Virtual 3 (both MIT, both active, both support React 19). It renders real DOM cells and virtualises rows and columns, so only what is visible exists in the page.

**What that buys**

- Full control of the experience, which is the product's main differentiator.
- Accessible by construction: real cells, roving focus, standard grid roles, and the browser's find-in-page works.
- Styled with the same Tailwind theme as everything else.
- Each field type's cell is a plain React component, which is where the field-type registry plugs in.
- No dependency risk at the core.

**Cost and mitigation.** This is the largest single frontend item. A spike at the start proves it against the performance budget in section 7 before we invest further. If it cannot meet the budget, RevoGrid becomes a dependency behind the same grid interface.

### D4 — PostgreSQL is the only datastore

- Every base is a Postgres schema. Every table is a real table, stored under a neutral id (`t_<16 hex>`, columns `f_<16 hex>`) so that the PostgreSQL catalog, which every database role can read, says nothing about what the data is. What people call things lives in `deskdb.tables.name` and `deskdb.fields.name`.
- Our own metadata lives in a separate internal schema.
- PostgreSQL 18 is the minimum: it introduced native `uuidv7()` and virtual generated columns, which we use.

**Why not SQLite as a second engine.** One engine means one code path. Postgres brings full-text search, JSON, arrays, generated columns and extensions for vectors and geometry: it is the "powerful existing project" this product stands on. A second engine doubles the SQL dialects, data types and schema logic. Offline or desktop use is a separate backlog item.

**Why no other services** (Redis, Elasticsearch, a separate auth server). Each one is another process to run, secure, upgrade and back up. At this scale everything fits in Postgres. Self-hosted Supabase is the counter-example: 11 services, and its own README says the default configuration is not secure for production.

## 3. Building blocks

Licences were checked against LICENSE files and registry metadata on 25 November 2026.

**Shipped in the server binary**

Each is added when the feature that needs it lands, not before.

| Concern | Building block | Licence |
|---|---|---|
| Postgres driver | `pgx` v5 | MIT |
| API framework and OpenAPI 3.1 | Huma v2, on the standard `net/http` router | MIT |
| WebSocket | `coder/websocket` | ISC |
| OpenID Connect | `coreos/go-oidc` v3 | Apache-2.0 |
| OAuth 2 | `golang.org/x/oauth2` | BSD-3 |
| Passkeys | `go-webauthn` | BSD-3 |
| One-time codes | standard library (RFC 6238); QR codes by `boombuler/barcode` | BSD-3, MIT |
| Password hashing | `golang.org/x/crypto` (Argon2id) | BSD-3 |
| SMTP | `go-mail` | MIT |
| S3-compatible storage | `aws-sdk-go-v2` | Apache-2.0 |
| SFTP backup target | `github.com/pkg/sftp` with `golang.org/x/crypto/ssh` (M5-S07; WebDAV needs no library, `golang.org/x/net/webdav` is used by tests only) | BSD-2, BSD-3 |
| Excel files | `excelize` | BSD-3 |
| Image resizing | standard library, `golang.org/x/image` | BSD-3 |
| Metrics | `prometheus/client_golang` | Apache-2.0 |
| Token prompt without echo in the command-line client (M6) | `golang.org/x/term` | BSD-3 |

**Shipped in the web app**

| Concern | Building block | Licence |
|---|---|---|
| UI runtime | React 19 | MIT |
| Build | Vite 8, TypeScript 7 | MIT, Apache-2.0 |
| Routing and URL state | TanStack Router | MIT |
| Server cache | TanStack Query | MIT |
| Grid model and virtualisation | TanStack Table 9, TanStack Virtual 3 | MIT |
| Forms | TanStack Form | MIT |
| Styling | Tailwind CSS 4 | MIT |
| Accessible primitives | Base UI | MIT |
| Icons | `lucide-react` | ISC |
| Rich text | Tiptap 3 | MIT |
| HTML sanitising | DOMPurify | MPL-2.0 or Apache-2.0 |
| Validation | Zod 4 | MIT |
| API client | generated by `@hey-api/openapi-ts` | MIT |
| API reference UI | Scalar API Reference | MIT |
| Dates | `date-fns` 4, `@date-fns/tz` | MIT |

**We write ourselves, with no dependency**

Migrations runner, SQL builder, formula parser and compiler, job queue, session store, permission checks, realtime hub, rate limiting, command palette, the grid, CSV handling, configuration, translations (typed catalogues on the browser's `Intl` APIs).

These are small, and they are exactly the parts where a bug would cost the most. Owning them keeps the dependency count low and the code fully understood.

**Optional, installed by the user, never bundled**

PostgREST (MIT) for a PostgREST-compatible API, Meilisearch (MIT) for typo-tolerant search, restic (BSD-2) for encrypted backups. Copyleft software is allowed here too, as a separate process or Postgres extension: PostGIS (GPL-2.0+) for geometry, `pgvector` (PostgreSQL licence) for embeddings, `pg_duckdb` (MIT) for heavy analytics. None of it is linked into our code or shipped in our image.

**Development and CI only** (not distributed)

`golangci-lint` (GPL-3.0), `staticcheck`, `govulncheck`, `go-licenses` (Apache-2.0), Biome (MIT or Apache-2.0), Vitest (MIT), Playwright (Apache-2.0), MSW (MIT), Testing Library (MIT), Trivy, osv-scanner, Syft and cosign (Apache-2.0), gitleaks, zizmor, actionlint, GoReleaser (MIT).

## 4. Dependency policy

1. **Allow-list for anything shipped or linked:** MIT, BSD-2, BSD-3, ISC, Apache-2.0, the PostgreSQL licence. MPL-2.0 only for isolated files.
2. **Never allowed:** anything that is not OSI-approved (Sustainable Use License, BSL, FSL, "source-available", commercial "community" editions), and GPL or AGPL code inside our repository or image.
3. **Copyleft only as a separate process** or Postgres extension that the user installs.
4. **No copied or vendored source.** Frameworks arrive as dependencies. If nothing qualifies, we write the feature. Component libraries that work by copying source into the repository are not used; our components sit directly on Base UI.
5. **Each dependency needs** a release in the last twelve months, a maintainer with a track record, and a one-line reason in the pull request. A script and `go-licenses` enforce the allow-list in CI.
6. **Standard library first.** Every addition is questioned.
7. **Supply chain.** Committed lockfiles. A release cooldown of at least three days. Dependency build scripts denied unless allow-listed. Go's checksum database on. CI actions pinned to full commit SHAs. Scanners run in a job without secrets. Dependabot proposes updates only after a cooldown, pnpm refuses releases younger than three days and packages whose publishing trust has dropped, and OpenSSF Scorecard and CodeQL run on a schedule.

## 5. Core design

### 5.1 A modular monolith

One Go module and one web app, split by capability. Modules never touch each other's tables and talk only through exported interfaces and events.

```
cmd/deskdb/          entry point: serve, migrate, setup, healthcheck, backup, restore
internal/
  kernel/               IDs, errors, configuration, logging, event bus
  db/                   connection pool, migrations, transactions, SQL builder
  httpx/                middleware, problem details, rate limiting
  auth/  authz/         identity, sessions, roles and checks (docs/PERMISSIONS.md)
  workspaces/  bases/   organisation
  tables/               tables, fields, schema changes
  records/              query engine
  pages/                pages: the document, its checks and versions, the data of blocks; blocks/ one kind of block each, templates/ the built-in pages (docs/PAGES.md)
  views/  formulas/  shares/
  outbox/  realtime/    change events and WebSocket hub
  jobs/  storage/  mail/  audit/  admin/
  notifications/        inbox, digests and preferences (docs/NOTIFICATIONS.md)
  mcp/                  the MCP endpoint /mcp: server, result builder, one file per tool (docs/MCP.md)
  oauth/                the OAuth 2.1 server for hosted apps: clients, requests, tokens, consent API (docs/OAUTH.md)
  sqlaccess/            read-only SQL for agents: the role, the views, the statement runner (docs/SQL.md)
  pgconn/               PostgreSQL logins for people and apps: the roles, their jobs and the self-check (INSTALL.md, Roles for Postgres connections)
  ai/  ai/nl/           the provider layer, redaction and personal data guard (docs/AI.md); filter and formula from a sentence
  history/              record history and change sets (grouped, undoable agent changes)
  naming/               names users choose, and the random ids tables and columns are stored under
  tablehealth/  advisor/  partition/  pgext/  traverse/   table health findings, managed indexes, partitions, extensions, link walks (section 5.10)
  timeseries/           ids, buckets, ingest, retention, summaries and conversion of time series tables
  largetable/  embeddings/  detect/   large-table mode, vectors for search by meaning, suggestions about the shape of data
  cli/                  the deskdb command-line client (docs/CLI.md); `deskdb mcp` is its bridge for local MCP clients
  evalagent/            the agent evaluation runner (tests and `make eval-agents`; not in the release binary)
migrations/             embedded SQL
web/                    React app
packages/grid/          our grid
deploy/                 Dockerfile, compose files, systemd unit
```

Extension points are registries: field types, view types, storage backends, sign-in providers, automation triggers and actions, page blocks, import sources. Optional modules such as S3 storage or OpenID Connect are inert until configured.

### 5.2 How a base is stored

- Each base gets a schema named `b_<id>`. Each table is a real table. Each table is named `t_<16 random hex digits>` and each field column `f_<16 random hex digits>` (package `internal/naming`); the labels people see are never used as storage names. System columns (`id`, `created_at`, `created_by`, `updated_at`, `updated_by`) keep their names.
- Field identifiers in the API stay stable. The mapping to column names is `deskdb.fields.physical_name` and `deskdb.tables.physical_name`; renaming a table or a field changes only the label in `deskdb`, never PostgreSQL. Data layout 2 (`internal/db/layout_step2.go`) converts databases and base archives that still have readable names.
- Every record has an `id` (UUIDv7), `created_at`, `created_by`, `updated_at` and `updated_by`.
- Deleting a field or table marks it deleted and hides it. The physical drop happens when the trash is purged, which makes undo possible.

### 5.3 Schema changes

A schema change and the matching metadata change run in one transaction, and Postgres can roll back DDL, so a crash never leaves a half-applied change. An advisory lock serialises changes per base.

A type change that can rewrite values safely is instant. One that cannot runs in three steps: add the new column, backfill it in batches as a background job, then remove the old column after the trash period. The old column can be restored until then. Below `DESKDB_BACKFILL_THRESHOLD` rows (default 10,000) the rewrite stays one transaction. Above it, the new column is added in a short transaction, a job backfills it in batches while a trigger logs concurrent writes, and a second short transaction swaps the column in and moves the old one to the field trash. Progress is readable through the API and pushed over realtime, and the person can cancel until the swap. [`TABLES.md`](TABLES.md) section 8 has the details.

### 5.4 Query engine and formulas

- Filters, sorts and groups arrive as structured JSON and compile to SQL.
- Formulas get our own parser and a typed tree, compiled to a SQL expression. Postgres evaluates them, so they sort, filter and aggregate on the server and never run row by row in the app. A formula that reads a lookup or a rollup is the exception: Postgres evaluates it for the page in one query after the linked records were read, so it can be shown and rolled up but not sorted or filtered. The language, the supported functions and their null, date and evaluation-error semantics are in [`docs/formulas.md`](formulas.md).
- Three rules make generated SQL safe: column names never come from the client, only from our own metadata, and are always quoted; values are always parameters; sort targets come from a fixed map.
- A number never passes through a float. It arrives as written, is compared and stored as written, and leaves as written. A client that decodes JSON numbers into floating point loses digits past about sixteen significant ones; ours does not.
- Pages are cursors on the time-ordered `id`.

### 5.5 Change events

Every write also inserts an event into an outbox table, in the same transaction. A trigger notifies the relay, which is delivered only when the transaction commits, so an event is never announced before it exists or for a change that was rolled back. The relay also looks at the outbox every five seconds, so an event without a notification is only late. The relay reads the outbox and feeds the WebSocket hub, and later automations, webhooks and record history. An event is removed only after it was handed on, so a crash costs a repeat, never a loss, and handlers treat a repeat as harmless.

The hub is in memory. Postgres is the source of truth, so nothing is lost across a restart; a client that reconnects fetches fresh data first, because what was sent while it was away is gone. If PostgreSQL drops its connection, the relay starts again with increasing pauses instead of waiting for the app to restart.

#### Record history

Every write to a record also stores one row in `deskdb.record_history`, in the same transaction as the write: create, update, delete, restore, link and unlink (and `comment`, with no changes, when someone comments on the record; see COMMENTS.md), with the actor, the time, the source (web, API, import, automation or form) and, for each field it changed, the value before and after. The history is written next to the change rather than by the relay, because a history that could miss a write, or arrive after the record was read again, would not be one. The relay still tells the record drawer that something changed, and the drawer fetches the history again.

- **What is followed:** every field a person or a client sets, files and links included. Computed and system fields follow from those and are left out. A write that leaves every value as it was leaves no entry.
- **How it is captured:** an update or delete reads, and locks, the values it is about to change, makes the change, reads them again and stores the difference. A create stores the values it was validated with, so it reads nothing back. Deleting a record also records an unlink on each record that linked to it.
- **Renames and type changes:** a change names its field by id, so it shows the field's current name. It keeps the field's type at the time, the select options it named and the table a link pointed at, so an old value reads the way it was written after the field is converted.
- **Trash:** while a record is in the trash its history stays where it is, so a restore brings both back. Purging the record purges its history; purging a table, or a base, takes the history of all its records with it (a trigger on `deskdb.tables`).
- **Reading:** `GET /api/v1/tables/{tableId}/records/{recordId}/history` pages newest first and checks `workspace.read`. It shows only fields the caller can see, which today is every live field; granular permissions narrow that set in one place, `records.visibleFields`.
- **Retention:** `DESKDB_HISTORY_RETENTION` (for example `8760h`) prunes older entries once an hour, at most 10,000 rows per statement. Unset or `0` keeps history forever.
- **Partitions (M7):** the table is partitioned by `created_at`, a month per partition by default (instance setting `history.partition_width`; [`OPERATIONS.md`](OPERATIONS.md#partitions)). The primary key is `(created_at, id)`; ids stay unique and keep growing, so readers that go by id (the drawer, changes, undo) work unchanged. Retention drops the partitions that lie wholly before the cutoff (audit event `history.partitions.dropped`) and deletes only inside the one partition the cutoff crosses. The runtime role does not own the table: two owner-defined functions (`deskdb.history_partition_ensure`, `deskdb.history_partition_drop_before`, migration 0082) make and drop its partitions, and a write that finds no partition for its month makes it and tries once more, so history never depends on the maintenance process.

**The outbox is not partitioned, on purpose.** Its rows are deleted once they are handed on, so it stays small; partitioning it would only add partitions for backups to lock. Do not partition it for symmetry with the history.

**Cost on a large import.** The table has no foreign keys, and entries go in with `COPY`: with the two foreign keys a first version had, checking them for each row tripled the cost of writing the history. Measured on a 100,000-row import (four fields; PostgreSQL 19 in Docker on the same machine; `DESKDB_HISTORY_IMPORT_ROWS=100000 go test ./internal/integration -run TestImportOverheadOfHistory -v`, six runs with history, three without):

| | Import time |
| --- | --- |
| Without history | 3.0 to 3.2 s |
| With history | 4.1 to 4.7 s |

That is about 10 to 15 µs per row, roughly 40% more, and about 60 MB of history (table and indexes) for 100,000 rows of four short fields.

### 5.6 Identity and access

- **Signing in:** email and password (Argon2id), OpenID Connect (any provider, plus Google and Microsoft), GitHub, passkeys, one-time codes, or a trusted reverse proxy. [`SSO.md`](SSO.md) describes providers, account linking and the proxy.
- **Two-factor authentication:** an authenticator app (TOTP, secret in the secrets store), passkeys, and hashed single-use recovery codes. Every first factor asks for the second; a passkey alone counts as both. Sessions record how they were made, sensitive actions need a sign-in within 15 minutes, and owners can require two factors in a workspace. See [`TWO_FACTOR.md`](TWO_FACTOR.md).
- **Sessions:** opaque 256-bit tokens stored hashed in Postgres, in a `__Host-` cookie with `Secure`, `HttpOnly` and `SameSite=Lax`, rotated at sign-in.
- **API tokens:** personal access tokens in their own table (`deskdb.api_tokens`), hashed, granted per workspace and optionally per base by capability group (`read`, `records`, `schema`, `delete`, `manage`, and `personal`, which holds no action and decides whether personal fields come back in clear), expiring and revocable. Over `/mcp` a grant never carries `manage`. Apps that connect through the OAuth server (`internal/oauth`, docs/OAUTH.md) hold tokens of the same table with kind `oauth`, audience-bound to `/mcp`, expiring and revocable. A token is sent only as `Authorization: Bearer`, never authenticates the web app, and never does more than its owner's current role allows. See [`API.md`](API.md).
- **Cross-site request protection:** Go's built-in cross-origin protection plus `SameSite`. WebSockets authenticate with a short-lived ticket, never a token in a URL.
- **Authorization:** one service, default deny, an explicit check on every request from workspace down to field. Every endpoint has allow and deny tests. An identifier supplied by the client is only a lookup key, never proof of access.
- **Row-level rules** will compile to predicates in the same query engine.

### 5.7 Files

Local directory by default, S3-compatible storage optional. Names are generated by the server. The type comes from the file's bytes, not its name. Images are re-encoded for thumbnails. Downloads go through a signed, expiring URL with `nosniff` and a sandboxing Content Security Policy (section 6), and anything that is not an image, audio, video or PDF file is forced to download. Serving files from a separate origin (`DESKDB_ATTACHMENT_ORIGIN`) is not built: previews rely on the session cookie, which another origin does not have, so it needs a ticket-only route first. Until then the sandbox policy and forced downloads keep files from running script in the app's origin.

With `DESKDB_ATTACHMENT_BACKEND=local`, files live under `DESKDB_DATA_DIR/attachments`. With `DESKDB_ATTACHMENT_BACKEND=s3`, set `DESKDB_S3_BUCKET` to an existing bucket. Use `DESKDB_S3_ENDPOINT` for a custom S3-compatible endpoint and `DESKDB_S3_REGION` to set its region. The AWS SDK uses its standard credential chain. The service needs permission to put, read, and delete objects in the bucket.

`DESKDB_ATTACHMENT_MAX_BYTES` defaults to 25 MiB. `DESKDB_ATTACHMENT_ALLOWED_TYPES` and `DESKDB_ATTACHMENT_BLOCKED_TYPES` accept comma-separated MIME types and wildcards such as `image/*`. The block list takes precedence. The AWS SDK adds S3 support, and `golang.org/x/image` decodes WebP and resizes thumbnails without an external process.

### 5.8 Background jobs

A jobs table with `FOR UPDATE SKIP LOCKED`, retries with backoff and a dead-letter state. That is enough on a single node and needs no broker. If it ever becomes the bottleneck, River (MPL-2.0) is the drop-in alternative.

The queue lives in `internal/jobs` and outbound email in `internal/mail`, which sends every message through the queue. [`JOBS.md`](JOBS.md) describes the states, recurring schedules, shutdown, metrics and the mail settings (`DESKDB_SMTP_*`, `DESKDB_JOB_WORKERS`). Notifications (`internal/notifications`) e-mail their digests through both; [`NOTIFICATIONS.md`](NOTIFICATIONS.md) describes how other modules send one.

### 5.9 Configuration

Environment variables only, validated at start with clear messages. A `config` command prints the effective configuration with secrets masked.

### 5.10 Storage kinds, big tables and the read path (M7)

M7 makes tables of tens of millions of records work on a Raspberry Pi. The pieces below are in code; the people's version is [What DeskDB does by itself](guide/automatic.md), and the operator's is [OPERATIONS.md](OPERATIONS.md#big-tables-and-time-series).

**Storage kinds.** A table has a `Storage` (`tables.Storage`; columns `storage_kind` and its settings in `deskdb.tables`, migration 0084) with a kind, fixed when the table is made except by a conversion:

| Kind | What it is |
|---|---|
| `standard` | An ordinary table of one heap, with the id a UUIDv7 made at insert. Every table before M7. |
| `time_series` | A table partitioned by time. It has a required time field and up to eight series fields, no links, auto numbers or unique fields, and, unless chosen, no record history. A reference field may point from it at an ordinary table. Its records keep exact times. |
| `summary` | A read-only table DeskDB keeps from a time series: one record per time bucket and series. Only the refresh job writes to it (`tables.WithSummaryWriter(ctx)` carries the right; every other write path is refused). |

A table is a *large table* once its estimated records pass `storage.large_rows`. That is a mode, not a kind: counts become estimates (`countKind`), lists page by keyset with a timeout, groups are bounded, export streams, bulk edits run as jobs (`internal/largetable`), and search goes through a full-text index.

**The id scheme of a time series table.** The id of a record is a UUIDv7 whose 48-bit timestamp is the record's time in milliseconds, with the 74 random bits of the rest (`internal/timeseries/ids.go`). PostgreSQL orders `uuid` bytewise, so id order is time order, and the table is range-partitioned on `id`: a filter on the time compiles to a range on the id as well, and a read of one span touches only its partitions. The time column keeps microseconds; the id carries milliseconds. With **dedupe** the random bits are a hash of the series values, so one time and one series give one id and a repeated batch overwrites. The time of a record is part of its identity, so it cannot be edited. Converting a standard table re-keys every record (SQL function `deskdb.convert_ts_id`) and moves comments, history, trash and undo with it ([converting a table](guide/converting-a-table.md)).

**The partitioning engine** (`internal/partition`). Range partitions on a timestamp column or a UUIDv7 column, with explicit bounds, named `<parent>_p<yyyymmdd>` and never listed as tables in DeskDB's metadata. They are made ahead by the daily job `partition.maintain` and, on a write that finds none, on the spot; they are never a DEFAULT partition. Old partitions are dropped whole (`DropBefore`), parents are analysed (autovacuum does not), row estimates sum the partitions, and an index on a parent is built partition by partition. A parent has at most `storage.max_partitions` partitions, because `pg_dump` locks each one ([OPERATIONS.md](OPERATIONS.md#the-lock-budget)). The record history uses the same engine through owner-defined functions, since the server role does not own it.

**The heavy lane** (`internal/jobs/heavy.go`, `App.Heavy`). Index builds, embedding backfills, summary refreshes, table conversions and partition work on user tables run one at a time per instance, never in a request: an advisory lock spans `serve` and `maintain`, the disk is checked before and during, the lane pauses for backups, and each job has a row in `deskdb.heavy_jobs` for progress and cancel. A heavy job is resumable or leaves nothing behind, and no tool of the MCP endpoint can start one. A new kind of heavy work registers a kind name and calls `Runner.Heavy` from an ordinary job.

**Managed indexes** (`internal/advisor`, table `deskdb.managed_indexes`). The index advisor records which sorts and filters views and API calls use (names and kinds of conditions, never values), checks the planner's statistics, and builds an index when it would help: a B-tree for sorts and filters, a GIN full-text index per text field of a large table (`to_tsvector('simple', ...)`), and an HNSW index on a vector side table. Each is built with `CREATE INDEX CONCURRENTLY` in the heavy lane, named without labels, recorded with its reason, dropped when unused for 30 days or when its field goes, and not part of a backup (it is proposed again after a restore). `storage.auto_index` and the base's own switch decide whether proposals are built without a click.

**Side tables** (`internal/embeddings`). A field that is searchable by meaning keeps its vectors in a side table of the base schema, `<t_hex>__emb_<n>`, with the record's `id` and a `halfvec` (or `vector` before pgvector 0.7) from the extension in the schema `deskdb_ext`. A side table has no foreign key (purging a table drops it without cascading) and is not a table in DeskDB's metadata: no list, view, export, SQL view or MCP answer shows it. It is part of a base's backup and of a duplicated base; a restore onto a server without pgvector leaves it out and pauses the fields, and orphans are swept hourly.

**How a new read path stays inside `tables.Access`.** Every path that reads records, whether a view, a chart, a summary, a search, a walk along links or a tool, goes through the `records` and `search` services (or `traverse`), and those apply `tables.Access` of the requester: hidden tables and fields, and the handling of personal data (`Table.WithReduced()`, small groups hidden below `records.MinGroupSize`). A new path therefore does three things:

1. Takes the `tables.Access` of the actor and the field set it yields (`visibleFields`), and builds its SQL only from those fields' `physical_name`, never from a label or from a name the client sent.
2. Never reads a base schema directly. The one exception is statistics from PostgreSQL's catalogue (sizes, row estimates, null fractions, distinct counts), which never include values: no `most_common_vals`, no histogram bounds.
3. Leaves out what the actor may not read in full: a field hidden from the role, and personal data the actor sees reduced or not at all, never takes part in a ranking, a bucket or a vector the actor receives.

A write path does the same on the other side: it goes through `tables.authorize` with a write action, which also refuses a table with a write block (`tables.Service.CheckWritable`, migration 0088), or it calls `CheckWritable` itself.

### 5.11 PostgreSQL roles

| Role | Login | What it may do |
|---|---|---|
| `deskdb_owner` | yes | Owns DeskDB's database and the `deskdb` schema. May create databases and roles. Used by `deskdb maintain` and the commands that change the schema, never by `deskdb serve`. |
| `deskdb_bases` | no | Owns every base schema. DDL on base tables runs as this role. |
| `deskdb_app` | yes | The server. Reads and writes rows; member of `deskdb_bases`. |
| `deskdb_sql` | yes | Read-only SQL for agents: the SQL views and nothing else ([SQL.md](SQL.md)). |
| `deskdb_replication` | yes | `pg_basebackup` of point-in-time recovery ([PITR.md](PITR.md)). |
| `deskdb_c_…` | yes | One read connection: the views of its own schema. |
| `deskdb_a_…` | yes | Owns one app database. No access to DeskDB's database. |
| `deskdb_t_…` | yes | One backup, restore or drill of one app database. Dropped afterwards. |

The first three are described in [INSTALL.md](INSTALL.md#database-roles), the last three in [Roles for Postgres connections](INSTALL.md#roles-for-postgres-connections).

## 6. Security baseline

Each item is a test or a CI check. They follow OWASP ASVS 5.0, the API Security Top 10 and the relevant OWASP Cheat Sheets.

| Area | Baseline |
|---|---|
| First run | No default credentials. A single-use setup token is printed to the log, and setup closes once an admin exists. |
| Registration | Closed by default. Owners and admins invite people by email or link; invitation tokens are single-use (email) or limited, expire, and are stored as SHA-256 hashes ([`INVITATIONS.md`](INVITATIONS.md)). |
| Cookies and sessions | As in 5.6. Lifetime is configurable. |
| Cross-site requests | Built-in Go protection, `SameSite`, no state changes on `GET`. |
| Headers | Content Security Policy without `unsafe-inline` for scripts and styles on every page: the app, share-link pages and the not-built page (their one stylesheet is allowed by its SHA-256 hash). The app's React and library styles are set through the CSSOM (`element.style`), which the policy allows; only style attributes and `<style>` elements in markup are blocked, and Playwright fails the core flows on any `securitypolicyviolation`. Also `nosniff`, `frame-ancestors`, no referrer leak, and HSTS only when the public origin is `https`. The one exception is the API reference page (`/reference`): Scalar still writes style attributes and `<style>` elements into the markup (checked against Scalar 1.86 in Chromium), so that page allows inline styles, never inline scripts, and connects only to its own origin. Every policy carries `report-uri /csp-report`; that endpoint is rate limited (10 burst, 30 a minute per client address), takes at most 8 KiB and logs each violation at warn level, storing nothing. |
| WebSocket | Authenticated by a single-use ticket that lives 30 seconds and belongs to one session, sent as the first message; never a token in a URL. The handshake's `Origin` must be on the allow-list. An origin includes its scheme, so a page over plain `http` cannot connect when the public origin is `https`: that is how `wss` only is enforced behind a reverse proxy that terminates TLS. Membership is checked when a client subscribes and again, with the session, every 30 seconds, so signing out or losing access ends a connection. One client message is at most 4 KiB, and a connection accepts 10 messages a second, 50 subscriptions and a place among 10 per session. An API token buys a ticket the same way, with the token in the `Authorization` header; its connection follows tables only, receives record values filtered by the owner's table and field permissions, holds a place among 5 per token, and is checked again (token, membership, rules) whenever permissions or members change and every 30 seconds ([`API.md`](API.md#realtime)). The server caps connections per profile, pings clients to notice silent drops, and disconnects anyone who falls behind rather than dropping an event. |
| SQL | The three rules in 5.4. Fuzz tests on the builder and the formula compiler. The app connects as `deskdb_app`, a role with no superuser rights, no access to host files or programs and no right to change DeskDB's own tables; `deskdb_owner` migrates, backs up and restores; base schemas belong to the group role `deskdb_bases` (`INSTALL.md`, Database roles). `deskdb serve` never holds the owner's credentials: it refuses `DESKDB_OWNER_DATABASE_URL`, and the jobs that need the owner (restore drill, audit retention and signed anchor, collation rebuild) run in a second process, `deskdb maintain`, which claims only those kinds from the shared job table (`OPERATIONS.md`, The maintenance process). Compose runs it in its own container; the all-in-one image runs it as a second process of the server's uid (65532; PostgreSQL runs as 70), which keeps a flaw that runs code in the server from the cluster but not from the owner's URL (`admin/protection.md`). Held by `TestTheRuntimeRoleCannotReachTheHostOrChangeTheSchema`, `TestEveryObjectInABaseSchemaBelongsToDeskdbBases`, `TestServeRefusesTheOwnerURL`, `TestServeLeavesTheOwnerJobsToMaintain` and the scorecard row "The database role has least privilege", which also warns while no maintenance process runs. |
| Tenant isolation | Membership checked on every request. Cross-tenant objects return 404. |
| Uploads | Type allow-list, magic bytes, size limits, re-encoded images. Stored files are served with `Content-Security-Policy: sandbox; default-src 'none'` (plus `img-src 'self'` or `media-src 'self'` for an inline image or media file), `nosniff`, `Cross-Origin-Resource-Policy: same-origin` and `Cache-Control: private, no-store`. Only an allow-list of image, audio, video and PDF types is shown inline; everything else, SVG and HTML included, is an `attachment`. A PDF is shown without the sandbox, because the browser's PDF viewer does not run inside one; it can load nothing. |
| Outbound requests | Protection against server-side request forgery: resolve, then connect to the validated address, no redirects. A configurable allow-list admits private ranges for home labs (`DESKDB_OUTBOUND_ALLOWED_NETWORKS`). Every call that a user can aim (webhooks and automation URL actions) goes through `internal/outbound`. Single sign-on is the exception: its endpoints are set by the operator and often run on the local network, so it uses a plain client with a time limit (docs/SSO.md). |
| Passwords | Argon2id with 64 MiB of memory, 2 iterations, 1 lane. Minimum length 12, no composition rules. |
| Secrets at rest | Encrypted with XChaCha20-Poly1305, which needs no hardware AES support and so suits older Pis, by `internal/secrets` under `DESKDB_SECRET_KEY` or `DESKDB_SECRET_KEY_FILE`. Values carry their key version for later rotation; the server refuses to start when stored secrets exist and the key is missing or wrong. When no key is given the server makes one in `DESKDB_DATA_DIR/secret.key` (mode 0600) at its first start (`TestLoadOrCreateMakesTheKeyOnceWithMode0600`, `TestLoadOrCreateLeavesConfiguredKeysAlone`, `TestLoadOrCreateFailsClosedWhenTheDirectoryIsNotWritable`). The recovery key and kit: `TestTheKitIsShownUntilItIsConfirmed`, `TestTheRecoveryKeyIsNotReadableFromABackupWithoutTheSecretKey`. |
| Reverse proxy | `X-Forwarded-*` trusted only from configured networks. Absolute URLs built from a configured public origin. |
| Audit log | Append-only, structured, never contains tokens or session identifiers. Written in the transaction of the change it records; owners and admins filter and export it; `DESKDB_AUDIT_RETENTION` (default one year) prunes it daily. Catalogue in [`AUDIT.md`](AUDIT.md). Every row is hash-chained to the one before it and a daily anchor of the head, signed with Ed25519 and ML-DSA-65, is kept in the database, in every backup and in the alert channels: a changed, removed or reordered row is found and named (`TestAuditChainDetectsUpdateDeleteAndReorder`, `TestAuditChainRuntimeRoleCannotChangeRows`, `TestAuditChainPruningKeepsItVerifiable`, `TestAuditAnchorsAreSignedAndTheCheckVerifiesThem`). This is evidence, not prevention: see "What it does not do" in `AUDIT.md`. |
| Admin accounts | An instance admin needs an authenticator app or a passkey before anything else (the setup creates it with the first admin), admin sessions end after 12 idle hours, changing sign-in security or granting admin needs a recent sign-in, and passwords on the common list are refused. `TestAnAdminWithoutASecondFactorCanOnlyEnrol`, `TestSetupCannotFinishWithoutAFactor`, `TestAnAdminSessionEndsAfterTheIdleTimeout`, `TestMoreAdminActionsNeedARecentSignIn`, `TestCommonPasswordsAreRefusedWithTheirOwnProblemType`. |
| Backups | On and encrypted by default (`recovery_key`), signed with Ed25519 and ML-DSA-65, read back from every target after each run, restored into a scratch database weekly, attachments re-read by a scrub; off and unencrypted are allowed but fail the scorecard. `TestAFreshInstanceBacksUpDailyWithTheRecoveryKey`, `TestSwitchingBackupsOffOrEncryptionOffIsRespectedAndFailsTheScorecard`, `TestRestoreDrillNeedsOnlyTheArchiveAndTheKit`, `TestBackupSignatureIsHybridAndBothMustVerify`, `TestEveryBackupIsReadBackFromEachTargetAndRecorded`, `TestTheDrillRestoresTheNewestBackupAndTheScorecardAndMetricsSeeIt`, `TestTheScrubFindsMissingAndChangedAttachmentFiles`; off-site targets: the conformance tests in `internal/backup/targets` and `TestARunWritesToEveryTargetAndRecordsEachOutcome`. |
| Point-in-time recovery | PostgreSQL archives its WAL and the app ships it, gzip-compressed and encrypted with the recovery key, with a weekly base backup (compose and all-in-one). `internal/pitr` tests, `cmd/deskdb/restore_pitr_test.go`, `TestPITRCheck` and CI's `deploy/scripts/pitr-e2e.sh`, which restores to a moment. |
| Transport | Every link that leaves the process is verified and encrypted unless an explicit setting says otherwise: a remote database needs `sslmode=verify-full`, mail `starttls` or `tls`, S3 and WebDAV targets `https`, SFTP a pinned host key. The compose database link is TLS 1.3 with the hybrid group `X25519MLKEM768`. `TestConfigRefusesRemoteDatabaseWithoutVerifyFull`, `TestPlaintextNeedsAnExplicitSetting`, `internal/tlsguard` (`TestTLSPolicy`), `internal/tlsserve` for the built-in HTTPS, and CI's `deploy/scripts/smoke-app.sh`. |
| Post-quantum | Hybrid key exchange is offered on every outbound TLS connection and what was negotiated is recorded and shown; "require hybrid" refuses a classical one. Not claimed where the other side decides: see SECURITY.md. `TestRecordsHybridAndClassical`, `TestRequireHybridFailsClosed`, `TestDatabaseRequireHybridSetting`, `TestHybridSignature`. |
| Disk | Warning, then read-only mode before the disk is full, with a reserve that an admin can release. `TestTheInstanceGoesReadOnlyBelowCriticalAndBackAboveWarning`, `TestEveryWriteRouteRefusesInReadOnlyMode`, `TestReleasingTheBallastIsAnAdminActionAndAudited`. |
| Alerts | Instance alerts are kept and shown in the app without an SMTP server. `TestTheAlertBannerReachesAdminsLiveAndOnlyAdmins`, `TestAlertsAreNotifiedOncePerKeyChannelAndDay`. |
| Database health | The scorecard reads data checksums, collation versions, wraparound, open transactions, replication slots, the connection's TLS and the clocks; new clusters use the built-in `C.UTF-8` collation and user-visible sorts name their collation. `scorecard_checks_database_test.go`, `TestWorkspaceSortLocale`, `TestCollationReindexStartsAJob`. |
| AI agents | The MCP endpoint and OAuth are off until an admin turns them on; a token or an approved app is a grant of capabilities that is never wider than its owner's current role and never carries `manage` over `/mcp`; every agent write is a change set with a dry run and an undo; record content is marked as data in every result; read-only SQL runs as its own role on generated views and a failing self-check switches it off. What this does not stop is in [`admin/protection.md`](admin/protection.md#5-ai-agents-and-ai-features). |
| Telemetry | None. |
| Requests | Timeouts and size limits everywhere, including outbound calls. Errors as RFC 9457, no stack traces to clients. |
| Supply chain | Section 4, item 7. Go and Alpine security updates come with the next release. |

What is protected by default, what needs one step from the operator and what is not possible yet is listed for operators in [`admin/protection.md`](admin/protection.md).

**Deliberate deviations from OWASP guidance**, both configurable: session idle timeouts are longer than the suggested 15 to 30 minutes, because constant re-authentication ruins a team tool; and private network ranges can be allow-listed for outbound requests, because home-lab users legitimately call services on their own network.

## 7. Resource budget

**Measured at the end of M6 (2026-12-06, x86-64, Go 1.27.4, `-trimpath -ldflags="-s -w"`):** the binary of the wave 3 integration branch (50e3cc0) is 46.84 MB with an empty web build (wave 3 added about 0.64 MB; the embedded web app adds about 1.7 MB, so about 48.5 MB with it). The budget in the table below is now 58 MB (it was 52 MB when this was measured); the 48 MB that M6 first aimed for no longer holds. CI measured idle memory at 48.4 to 48.8 MB for the whole of M6, which is why the budget became 49 MB; the per-item figures (the MCP server cost about 0.2 MB, with the endpoint on or off the same within noise) are in [MCP.md](MCP.md#the-decision-hand-written-not-the-official-sdk), and `scripts/check-idle-memory.sh` is the check. The base itself read about 47 MB on a shared machine, so the headroom is small. Next steps to recover room are in [MCP.md](MCP.md#what-the-binary-is-made-of-and-three-ways-to-shrink-it).

**The older targets.** At the end of M3 (2026-12-04, x86-64, no Pi yet) the binary was 40.5 MB, an idle server about 38 MB resident, and the largest route about 232 kB gzipped. Nothing has been measured on a Pi yet. Each becomes a CI check once the component exists, and the Pi figures need a pass on real hardware.

| Component | Budget |
|---|---|
| App process, idle | 57 MB resident memory or less (raised from 45 MB in M6: 47 MB for the agent features, 49 MB for the OAuth server and read-only SQL; 54 MB in M7 wave 2 for the data shapes features, measured at 51.9 MB; 57 MB in M7 wave 3, measured at 55.4 MB in CI) |
| Postgres with the `pi` profile | 150 MB resident memory or less |
| Default install, total | 250 MB resident memory or less, not counting files |
| Binary with the embedded web app | 58 MB or less (raised from 45 MB in M5 for post-quantum signing and point-in-time recovery, to 52 MB in M7 wave 1 and to 55 MB in M7 wave 2 for the data shapes features, and to 58 MB in M8 for pages and PostgreSQL logins) (web assets are embedded gzip-compressed) |
| Container image | 40 MB or less, compressed, including the PostgreSQL 19 client programs for backups (checked in CI on every pull request) |
| All-in-one image (`deskdb-aio`) | No budget: it carries PostgreSQL 19. Size and idle memory are recorded in each CI run's summary (`deploy/scripts/check-image-size.sh`, `smoke-aio.sh`); first figures to be entered here from the first run on a runner. Idle memory is bound by the two lines above: app 57 MB plus Postgres 150 MB |
| Web app, first load | 350 kB or less, gzipped, split by route |
| Grid, on a 2020-class laptop | Smooth scrolling with 100,000 rows and 100 columns, and fewer than 2,000 cells in the page |
| Scale | Tens of concurrent users, up to a few million rows per table, served in pages from the server |

The budgets add up to about 250 MB, which leaves room on a 1 GB machine. A 512 MB machine should be possible once the operating system's own use is accounted for, but that is untested.

## 8. Deployment

- **Binary.** `deskdb serve`, `maintain` (the owner role's jobs, next to `serve`), `migrate`, `setup`, `healthcheck`, `backup`, `restore`, `config`, `version`. Serving and migrating are separate commands, so an upgrade is an explicit step with a backup prompt and pre-flight checks.
- **Image.** Alpine, pinned by digest (the same release as `postgres:19-alpine`) and brought up to date with `apk upgrade` at build time, so Alpine security fixes do not wait for a rebuilt upstream image; non-root (65532), read-only root filesystem, all capabilities dropped, no new privileges, `/tmp` in memory. Builds for amd64, arm64 and armv7. It is no longer distroless: backups run `pg_dump` and `pg_restore` ([`BACKUP.md`](BACKUP.md)), which need the C library and a few shared libraries (libpq, OpenSSL, Kerberos, LDAP, zstd, lz4, zlib). The Dockerfile copies the two programs from the `postgres:19-alpine` stage together with exactly the libraries `ldd` reports for them, and proves in the build that the copy is complete. The 40 MB compressed budget still holds and is checked in CI. Binary installs need the PostgreSQL 19 client instead ([`INSTALL.md`](INSTALL.md)).
- **Compose.** App plus Postgres 19, with volumes, health checks and restart rules, and a second app container, `deskdb-maintain`, the only one with the owner role's URL.
- **Reverse proxy.** The user's choice. We document Caddy, Traefik and Nginx Proxy Manager.
- **Profiles.** `PROFILE=pi`, `mini` or `standard` sets the connection pool, worker count and the suggested Postgres settings.
- **All-in-one image** (`deskdb-aio`): the app and Postgres 19 in one container for home labs. Built on the official `postgres:19-alpine` image with the static binary and a small shell entrypoint (`deploy/aio-entrypoint.sh`) that initialises the cluster on first start, runs Postgres on a Unix socket only, migrates, runs `deskdb maintain` and `deskdb serve` (without the owner URL), and on SIGTERM stops both and then Postgres. One volume, `pi` profile by default.
- **Releases.** `release.yml` on a version tag: GoReleaser binaries (linux amd64/arm64/armv7, darwin and windows amd64/arm64) with checksums, multi-arch images on GHCR, Syft SBOMs, build provenance and keyless cosign signatures. Install paths are in [`INSTALL.md`](INSTALL.md).
- **systemd.** Two hardened units with `DynamicUser` and `ProtectSystem=strict` ship in `deploy/systemd/`: `deskdb.service` serves, `deskdb-maintain.service` migrates and runs the owner's jobs with its own env file.

## 9. Engineering workflow

**Local.** `make dev` starts Postgres, the API and the web app. `make test`, `make lint` and `make build` run exactly what CI runs.

**Every change must pass**

- Server: `go vet`, `staticcheck`, `errcheck`, CodeQL, unit and integration tests against a real Postgres with the race detector on, fuzz smoke runs, `govulncheck`, the licence check.
- Web: Biome, type check, unit tests, end-to-end tests for the sign-in and grid flows, licence and vulnerability checks.
- Supply chain: secrets scan, workflow linting, pinned actions, no scanner job with secrets.

**Releases.** Trunk-based with squash merges. A tag builds binaries and multi-arch images, attaches an SBOM and build provenance, signs them, and publishes an immutable release. Versions follow semantic versioning.

**This machine.** Its Docker command line has neither the `compose` nor the `buildx` plugin. Local development therefore starts Postgres with plain `docker run`, and the image is verified with the legacy builder or Podman. Users with the plugins get the compose file.

## 10. Open decisions

| Decision | Status | Recommendation |
|---|---|---|
| Repository host and organisation | Decided | `github.com/Delogon/deskdb`. |
| Product name | Decided | DeskDB. |
| Default session lifetime | Yours | 14 days sliding, 90 days absolute, configurable down to minutes. |
| Resource numbers on a Pi | Pending | Need a pass on real hardware. |

