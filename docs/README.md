# DeskDB documentation

Read these docs as a website: https://delogon.github.io/deskdb/

## I use DeskDB

The [user guide](guide/README.md) is task-oriented and written for people without technical knowledge.

- [Getting started](guide/getting-started.md)
- [Tables and fields](guide/tables-and-fields.md)
- [Views](guide/views.md)
- [Using the grid with the keyboard](guide/grid-keyboard.md)
- [Links, lookups and formulas](guide/links-and-lookups.md)
- Pages: [build a page by hand](guide/pages.md) or [with your AI agent](guide/pages-with-ai.md).
- [Suggestions](guide/suggestions.md): the changes DeskDB proposes from your data.
- [Personal data](guide/personal-data.md)
- [Forms](guide/forms.md)
- [Comments and notifications](guide/comments-and-notifications.md)
- [History and trash](guide/history-and-trash.md)
- [Import and export](guide/import-and-export.md)
- [Sharing](guide/sharing.md)
- [Snapshots](guide/snapshots.md)
- [Automations](guide/automations.md)
- [API tokens](guide/api-tokens.md)
- [Use DeskDB's PostgreSQL from another app](guide/postgres-from-another-app.md): Grafana or Metabase with a read connection, your own program with an app database.
- [AI agents](guide/agents.md): what an agent may do, start read-only, review and undo.
- [What DeskDB does by itself](guide/automatic.md): indexes, large-table mode, partitions, summaries and suggestions: where to see them, how to turn them off, and what always needs a click.
- Big tables and readings: [table health](guide/table-health.md), [large tables](guide/large-tables.md), [time series tables](guide/time-series-tables.md), [adding readings in bulk](guide/ingest.md), [retention and summary tables](guide/retention-and-summaries.md), [converting a table](guide/converting-a-table.md), [search by meaning](guide/search-by-meaning.md), [charts](guide/charts.md), [hierarchies and networks](guide/hierarchies-and-networks.md).

## I run DeskDB

The [admin guide](admin/README.md) is the map. It links these pages.

| Topic | Page |
|---|---|
| Install | [INSTALL.md](INSTALL.md) |
| Every setting | [Configuration reference](admin/configuration.md) (generated) |
| Sizing | [PROFILES.md](PROFILES.md) |
| HTTPS and proxies | [Reverse proxies](admin/reverse-proxy.md) |
| Sign-in | [SSO.md](SSO.md), [TWO_FACTOR.md](TWO_FACTOR.md), [INVITATIONS.md](INVITATIONS.md) |
| E-mail | [E-mail](admin/email.md), [JOBS.md](JOBS.md) |
| Admin panel and scorecard | [ADMIN.md](ADMIN.md), [OPERATIONS.md](OPERATIONS.md) |
| Big tables, time series, pgvector | [OPERATIONS.md](OPERATIONS.md#big-tables-and-time-series), [What DeskDB does by itself](guide/automatic.md), [SCALE.md](SCALE.md) |
| Backups | [BACKUP.md](BACKUP.md), [backup checklist](admin/backup-checklist.md) |
| Upgrades | [UPGRADING.md](UPGRADING.md) |
| PostgreSQL for other programs: app databases, read connections, the network port | [POSTGRES.md](POSTGRES.md) |
| Security | [What is protected](admin/protection.md), [SECURITY.md](SECURITY.md), [threat model](THREAT_MODEL.md), [security checklist](admin/security-checklist.md) |
| AI agents | [MCP.md](MCP.md), [OAUTH.md](OAUTH.md) (hosted apps), [SQL.md](SQL.md) (read-only SQL), [AI.md](AI.md), [a public HTTPS address](admin/public-address.md) |
| Audit log | [AUDIT.md](AUDIT.md) |
| Permissions | [PERMISSIONS.md](PERMISSIONS.md) |

## I build on DeskDB

- [API getting started](api/getting-started.md): token, paging, filters, errors, rate limits, realtime, webhooks.
- [API.md](API.md): the rules for every endpoint, versioning and the realtime protocol.
- The generated OpenAPI document is [`api/openapi.json`](../api/openapi.json). Every server also serves it at `/api/openapi.json` and an interactive reference at `/reference`.
- [PAGES.md](PAGES.md): the pages of a base, their document, checks and versions.
- [WEBHOOKS.md](WEBHOOKS.md), [AUTOMATIONS.md](AUTOMATIONS.md), [formulas.md](formulas.md).
- Connect an agent: [one page per client](agents/README.md) (Claude Code, Claude Desktop, claude.ai, ChatGPT, VS Code, Cursor, Gemini CLI, Open WebUI, LM Studio, n8n), the [Agent Skill](../skills/deskdb/SKILL.md) for coding agents, and [`llms.txt`](../internal/webui/llms.txt), the map for language models that every server serves at `/llms.txt`.
- AI agents and tools: [MCP.md](MCP.md) (the MCP endpoint, generated tool reference [mcp-tools.md](mcp-tools.md)), [OAUTH.md](OAUTH.md) (the OAuth server for hosted apps), [SQL.md](SQL.md) (read-only SQL for agents), [CLI.md](CLI.md) (the `deskdb` command-line client), [AI.md](AI.md) (the AI provider for DeskDB's own AI features).

## I work on DeskDB

[CONTRIBUTING.md](../CONTRIBUTING.md), [GOVERNANCE.md](../GOVERNANCE.md) and [CODE_OF_CONDUCT.md](../CODE_OF_CONDUCT.md). Design notes:

- [ARCHITECTURE.md](ARCHITECTURE.md): stack, dependency policy, core design, security baseline, budgets.
- [DEPENDENCIES.md](DEPENDENCIES.md), [TABLES.md](TABLES.md), [LINKS.md](LINKS.md), [FORMS.md](FORMS.md), [TEMPLATES.md](TEMPLATES.md), [COMMENTS.md](COMMENTS.md), [NOTIFICATIONS.md](NOTIFICATIONS.md), [SNAPSHOTS.md](SNAPSHOTS.md), [ACCESSIBILITY.md](ACCESSIBILITY.md).
- [SCALE.md](SCALE.md): the scale test rig (large generated bases, the measurement harness) and its results.

## Keeping the docs honest

`scripts/check-docs.sh` runs in CI. It fails when a relative link or anchor does not resolve, when [the configuration reference](admin/configuration.md) is not what `go run ./scripts/configdoc` produces, or when a `DESKDB_*` variable in the Go code is missing from it.
