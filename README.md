<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/logo-dark.svg">
    <img src="docs/assets/logo.svg" alt="DeskDB" width="96" height="96">
  </picture>
</p>
<h1 align="center">DeskDB</h1>
<p align="center"><strong>The open-source database with a spreadsheet grid. One Go binary, one PostgreSQL, nothing behind a paywall.</strong></p>
<p align="center">
  <a href="https://github.com/Delogon/deskdb/actions/workflows/ci.yml"><img src="https://github.com/Delogon/deskdb/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI"></a>
  <a href="https://github.com/Delogon/deskdb/releases"><img src="https://img.shields.io/github/v/release/Delogon/deskdb?include_prereleases&sort=semver&style=flat" alt="Latest release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/licence-AGPL--3.0-blue?style=flat" alt="Licence: AGPL-3.0"></a>
  <a href="https://scorecard.dev/viewer/?uri=github.com/Delogon/deskdb"><img src="https://api.scorecard.dev/projects/github.com/Delogon/deskdb/badge" alt="OpenSSF Scorecard"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/Delogon/deskdb?style=flat" alt="Go version"></a>
</p>
<p align="center">
  <a href="#quick-start">Quick start</a> ·
  <a href="#features">Features</a> ·
  <a href="#documentation">Documentation</a> ·
  <a href="#development">Contributing</a>
</p>

DeskDB is an open-source alternative to Airtable, NocoDB and Baserow. You get a spreadsheet-style grid on top of real PostgreSQL tables. Everything is in one open edition: permissions, audit log, single sign-on and automations are not behind a paywall.

It is one small Go program plus PostgreSQL. No Redis, no Node on the server. It runs on a Raspberry Pi, and it sends no telemetry.

## Why DeskDB

- **Your data stays yours.** Every base is a real PostgreSQL schema and every table a real table. Any Postgres tool can read your data.
- **One open edition.** No paid tier, no locked features.
- **Small and self-hostable.** One static binary and PostgreSQL. The `pi` profile fits a 1 GB host.
- **Safe by default.** Encrypted backups, a recovery kit and least-privilege database roles work from the first start, with no configuration.

## Features

### Spreadsheet grid and views

- **A fast grid** with keyboard-first editing, copy and paste from spreadsheets, filters, sorts, groups and colours. [Grid keyboard guide](docs/guide/grid-keyboard.md)
- **Nine views** on the same data: grid, kanban, calendar, gallery, form, list, chart, tree and network. Each tree and network has a table alternative. [Views](docs/guide/views.md)
- **Relations and formulas:** linked records, lookups, rollups and formulas calculated in the database. [Links and lookups](docs/guide/links-and-lookups.md), [formulas](docs/formulas.md)
- **Pages** that put lists, boards, charts, totals, forms and buttons together, built [by hand](docs/guide/pages.md) or [by your AI agent](docs/guide/pages-with-ai.md).
- **Suggestions** from your data, such as a link between tables or a page that fits them. Nothing changes until you apply one. [Suggestions](docs/guide/suggestions.md)
- **Import and export** as CSV, Excel and JSON, plus templates. [Import and export](docs/guide/import-and-export.md), [templates](docs/TEMPLATES.md)

### Safe by default

- **Backups on and encrypted** from the first start, with a read-back check of each archive and a weekly restore drill. [Backup and restore](docs/BACKUP.md)
- **Recovery kit:** the secret key, the recovery key and the restore steps in one file, confirmed during setup.
- **Point-in-time recovery** to the minute, with WAL archiving that the Docker images set up for you. [PITR](docs/PITR.md)
- **Least-privilege database roles:** the server does not run as a superuser. [What is protected](docs/admin/protection.md)
- **Tamper-evident audit log**, with a hash chain and signed anchors. [Audit log](docs/AUDIT.md)
- **Transport security and post-quantum status** documented honestly: hybrid key exchange where the other side supports it, and a table of where it is not. [Security](docs/SECURITY.md)
- **Disk-full guard:** the instance goes read-only before the disk runs out.
- **Signed releases and images** with provenance and SBOMs. [Verify what you download](docs/INSTALL.md#verify-what-you-download)

### AI native

- **MCP server** so assistants can work with your bases through an API token, never with more rights than the token and its owner have. Off until an admin turns it on. [MCP](docs/MCP.md)
- **Agent-safe tokens** with grants per workspace and capability groups. [API tokens](docs/guide/api-tokens.md)
- **Dry run and undo:** an agent can preview a write, and every change it makes can be undone. [Agents](docs/guide/agents.md)
- **OAuth for agents:** hosted apps such as claude.ai and ChatGPT connect without a copied token. [OAuth](docs/OAUTH.md), [client guides](docs/agents/README.md)
- **Read-only SQL for agents,** opened per base by an owner. [SQL](docs/SQL.md)
- **Command-line client** for scripts and coding agents. [CLI](docs/CLI.md)
- **Filters and formulas from a sentence,** using an AI provider of your choice, including a model on your own network. [AI provider](docs/AI.md)
- **Personal-data flag:** values of personal fields are not sent to a model unless the workspace allows it. [Personal data](docs/guide/personal-data.md)
- **Off until turned on.** With no provider set, DeskDB makes no AI request.

### Data shapes and scale

- **Time series tables** for meters, sensors and logs. [Time series](docs/guide/time-series-tables.md)
- **Batch ingest** of thousands of readings a request: more than 20,000 readings a second on a standard installation, measured. [Ingest](docs/guide/ingest.md), [SCALE.md](docs/SCALE.md)
- **Retention and summary tables:** drop old partitions, keep the summaries. [Retention](docs/guide/retention-and-summaries.md)
- **Large-table mode** with estimated counts and word search. [Large tables](docs/guide/large-tables.md)
- **Search by meaning** with pgvector, alone or merged with word search. Off until turned on, field by field. [Search by meaning](docs/guide/search-by-meaning.md)
- **Hierarchy and network views** that follow links. [Hierarchies and networks](docs/guide/hierarchies-and-networks.md)
- **Automatic indexes and table health,** with a list of what DeskDB does by itself and what always needs a click. [What DeskDB does by itself](docs/guide/automatic.md), [table health](docs/guide/table-health.md)

### Teamwork and control

- **Roles and permissions:** five roles, per-table and per-field permissions, invitations. [Permissions](docs/PERMISSIONS.md)
- **Single sign-on:** OpenID Connect, Google, Microsoft, GitHub and trusted proxy. [SSO](docs/SSO.md)
- **Two-factor authentication and passkeys.** [Two-factor](docs/TWO_FACTOR.md)
- **Audit log** of who did what. [Audit log](docs/AUDIT.md)
- **Comments with mentions, history, trash, notifications and snapshots.** [Comments](docs/guide/comments-and-notifications.md)
- **Live updates** across everyone who has the table open.
- **Database logins:** read connections for Grafana or Metabase, and app databases for your own programs, on the same PostgreSQL. Off until turned on. [Use it from another app](docs/guide/postgres-from-another-app.md)

### Automation and API

- **REST API** with tokens, and an interactive reference at `/reference` on your server. [API getting started](docs/api/getting-started.md)
- **Signed webhooks** and **realtime events.** [Webhooks](docs/WEBHOOKS.md)
- **Visual automation builder.** [Automations](docs/AUTOMATIONS.md)

### Operations

- **Admin panel** with a setup scorecard. [Admin](docs/ADMIN.md)
- **Prometheus metrics.** [Operations](docs/OPERATIONS.md)
- **Resource profiles** (`pi`, `mini`, `standard`). [Profiles](docs/PROFILES.md)
- **Safe upgrades:** `deskdb migrate` offers a backup first. [Upgrading](docs/UPGRADING.md)

## Quick start

The quickest way is the all-in-one image, which holds DeskDB and PostgreSQL:

```sh
docker run -d --name deskdb --restart unless-stopped --init \
  -p 127.0.0.1:8080:8080 \
  -v deskdb_data:/data \
  -e DESKDB_PUBLIC_ORIGIN=http://localhost:8080 \
  ghcr.io/delogon/deskdb-aio:latest

docker logs deskdb 2>&1 | grep 'no admin account'   # the setup token
```

Open <http://localhost:8080/setup>, enter the token and create the first admin account.

### Other ways to install

- **Docker Compose** with a separate PostgreSQL container, for most installs.
- **Binary and systemd** on a server without containers.
- **HTTPS behind a reverse proxy.**

All of them are in [docs/INSTALL.md](docs/INSTALL.md). Releases and images are signed, and the install guide shows how to verify them.

## Documentation

All documentation is indexed in [docs/README.md](docs/README.md).

| You are | Start with |
|---|---|
| A **user** | [User guide](docs/guide/README.md) |
| An **admin** running a server | [Admin guide](docs/admin/README.md), [install](docs/INSTALL.md), [configuration reference](docs/admin/configuration.md) |
| A **developer** using the API | [API getting started](docs/api/getting-started.md), then the interactive reference at `/reference` on your server |
| A **contributor** | [CONTRIBUTING.md](CONTRIBUTING.md) and [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |

Backups: [docs/BACKUP.md](docs/BACKUP.md) and the [backup checklist](docs/admin/backup-checklist.md).

## Requirements

- PostgreSQL 18 or later (the images ship 19).
- 1 GB of memory is enough for a small team on the `pi` profile ([docs/PROFILES.md](docs/PROFILES.md)).
- The binary is static and runs on Linux (amd64, arm64, armv7), macOS and Windows.

## Stability

DeskDB is young and not yet at 1.0, so the API, configuration and data formats can still change between releases. From 1.0 the API under `/api/v1` only grows: no removed paths, fields or values, and CI checks it on every change. Migrations only move forward, and `deskdb migrate` offers a backup first. See [docs/API.md](docs/API.md#versioning) and [docs/UPGRADING.md](docs/UPGRADING.md).

## Development

```sh
make deps && make dev
```

Found a bug, or have an idea? [Open an issue](https://github.com/Delogon/deskdb/issues), in English. [CONTRIBUTING.md](CONTRIBUTING.md) explains the setup, the tests and how to send a change. See [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) for the design. Please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Security

Report a vulnerability privately with GitHub private reporting, not in a public issue. [docs/SECURITY.md](docs/SECURITY.md) explains how and what to expect. Operators: see the [security checklist](docs/admin/security-checklist.md).

## Licence

DeskDB is licensed under the GNU Affero General Public License v3.0. See [LICENSE](LICENSE). Its dependencies use licences from an allow-list of permissive licences, checked in CI ([docs/DEPENDENCIES.md](docs/DEPENDENCIES.md), [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#4-dependency-policy)).
