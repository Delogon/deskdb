# DeskDB

DeskDB is an open-source database with a spreadsheet-style grid. It is an alternative to Airtable, NocoDB and Baserow. Everything is in one open edition: permissions, audit log, single sign-on and automations are not behind a paywall.

It is one small Go program plus PostgreSQL. No Redis, no Node on the server. It runs on a Raspberry Pi.

## What you get

- **Real databases.** Every base is a real PostgreSQL schema and every table a real table. Your data stays readable with any Postgres tool.
- **A fast grid** with keyboard-first editing, copy and paste from spreadsheets, filters, sorts, groups and colours.
- **Nine views** on the same data: grid, kanban, calendar, gallery, form, list, chart, tree and network. Charts group by minute to year in your time zone; trees and networks follow links, with a table alternative for each.
- **Relations and formulas:** linked records, lookups, rollups and formulas that are calculated in the database.
- **Big tables and readings:** time series tables for meters, sensors and logs, batch ingest of thousands of readings a request (more than 20,000 readings a second on a standard installation, measured: [docs/SCALE.md](docs/SCALE.md)), retention that drops old partitions, summary tables that outlive them, large-table mode with estimated counts and word search, automatic indexes, and table health. [What DeskDB does by itself](docs/guide/automatic.md) lists every automatic step and what always needs a click.
- **Search by meaning:** with pgvector and an AI provider of your choice, find records that are about what you type, alone or merged with word search. Off until someone turns it on, field by field.
- **Teamwork:** live updates, comments with mentions, history, trash, notifications, snapshots of a base.
- **Control:** five roles, per-table and per-field permissions, invitations, two-factor authentication and passkeys, single sign-on (OpenID Connect, Google, Microsoft, GitHub, trusted proxy), and an audit log.
- **Automation and API:** a REST API with tokens, signed webhooks, realtime events and a visual automation builder.
- **Import and export:** CSV, Excel and JSON, and templates.
- **Operations:** scheduled and encrypted backups, safe upgrades, an admin panel with a setup scorecard, Prometheus metrics, and no telemetry.

## Try it

The quickest way is the all-in-one image, which holds DeskDB and PostgreSQL:

```sh
docker run -d --name deskdb --restart unless-stopped --init \
  -p 127.0.0.1:8080:8080 \
  -v deskdb_data:/data \
  -e DESKDB_PUBLIC_ORIGIN=http://localhost:8080 \
  ghcr.io/delogon/deskdb-aio:latest

docker logs deskdb 2>&1 | grep 'no admin account'   # the setup token
```

Open <http://localhost:8080/setup>, enter the token and create the first admin account. For a real installation (Docker Compose, binary with systemd, HTTPS behind a reverse proxy) see [docs/INSTALL.md](docs/INSTALL.md). Releases and images are signed, and the install guide shows how to verify them.

## Documentation

All documentation is indexed in [docs/README.md](docs/README.md).

| You are | Start with |
|---|---|
| A **user** | [User guide](docs/guide/README.md) |
| An **admin** running a server | [Admin guide](docs/admin/README.md), [install](docs/INSTALL.md), [configuration reference](docs/admin/configuration.md) |
| A **developer** using the API | [API getting started](docs/api/getting-started.md), then the interactive reference at `/reference` on your server |
| A **contributor** | [CONTRIBUTING.md](CONTRIBUTING.md) and [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) |

Security: [docs/SECURITY.md](docs/SECURITY.md) and the [operator's checklist](docs/admin/security-checklist.md). To report a vulnerability use GitHub private reporting, as described there. Backups: [docs/BACKUP.md](docs/BACKUP.md) and the [backup checklist](docs/admin/backup-checklist.md).

## Requirements

- PostgreSQL 18 or later (the images ship 19).
- 1 GB of memory is enough for a small team on the `pi` profile ([docs/PROFILES.md](docs/PROFILES.md)). The binary is static and runs on Linux (amd64, arm64, armv7), macOS and Windows.

## Stability

From 1.0 the API under `/api/v1` only grows: no removed paths, fields or values, and CI checks it on every change. Migrations only move forward, and `deskdb migrate` offers a backup first. See [docs/API.md](docs/API.md#versioning) and [docs/UPGRADING.md](docs/UPGRADING.md).

## Develop

```sh
make deps && make dev
```

[CONTRIBUTING.md](CONTRIBUTING.md) explains the setup, the tests and how to send a change. Please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

## Licence

DeskDB is licensed under the GNU Affero General Public License v3.0. See [LICENSE](LICENSE). Its dependencies use licences from an allow-list of permissive licences, checked in CI ([docs/DEPENDENCIES.md](docs/DEPENDENCIES.md), [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md#4-dependency-policy)).
