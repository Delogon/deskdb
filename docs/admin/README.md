# DeskDB admin guide

This guide is for the person who installs and runs DeskDB. It is the map: each topic is short here and links to the reference page that holds the detail. Where no reference page existed, this guide fills the gap.

DeskDB is one small program plus PostgreSQL. You decide where it runs, who may sign in, and how it is backed up.

## Your first day

1. [Install](#install) DeskDB.
2. Open `/setup` on your public address, enter the setup token from the server log, and create the first admin account. Turn on two-factor authentication for it.
3. Open **Admin** in the header. The first page is the [setup scorecard](#the-admin-panel-and-the-scorecard). Work through it until it is green.
4. Set up [backups](#backups-and-restore) and test a restore.
5. Read [What is protected](protection.md), then the [security checklist](security-checklist.md) and the [backup checklist](backup-checklist.md).

## Install

Pick one path. All of them run the same program.

| Path | Best for |
|---|---|
| All-in-one image | Home lab, one container. |
| Docker Compose | Most installs. |
| Binary and systemd | A server without containers. |
| Build from source | Development. |

Details, commands and how to verify what you download: [INSTALL.md](../INSTALL.md). You need PostgreSQL 18 or later (the images ship 19). A Raspberry Pi with 1 GB of memory is enough for a small team. See [Profiles](#profiles).

## Configuration

DeskDB is configured with `DESKDB_*` environment variables. Only the database URL and, in production, the public address are required. The complete list, with defaults, is the [configuration reference](configuration.md). It is generated from the code, so it is always current.

Useful commands:

```sh
deskdb config          # print the effective configuration; secrets are masked
deskdb doctor          # check the setup; exits non-zero when a check fails
deskdb secret-key      # print a new key for DESKDB_SECRET_KEY
```

Some settings can also be changed in the admin panel (registration, quotas, mail, backups). A variable always wins over the panel and locks that setting there.

**The secret key.** `DESKDB_SECRET_KEY` (or `DESKDB_SECRET_KEY_FILE`) seals secrets that are stored in the database: webhook signing secrets, authenticator-app secrets, mail and backup credentials. Set it before you use those features, and keep a copy outside the server. If you lose it, those secrets cannot be read, and people must set up their authenticator apps again. When you set none, the server makes one in `DESKDB_DATA_DIR/secret.key` at the first start (`/data/secret.key` in the all-in-one image). The key is in the recovery kit; save the kit off the server.

## Profiles

`DESKDB_PROFILE` sizes the server for the host: `pi` (1 GB), `mini` (2 to 4 GB) or `standard` (8 GB and up). It sets the database pool, background workers and rate limits. `deskdb config --postgres` prints matching PostgreSQL settings. See [PROFILES.md](../PROFILES.md).

## Reverse proxies and HTTPS

DeskDB serves plain HTTP. Put a proxy in front for HTTPS and set `DESKDB_PUBLIC_ORIGIN` to the `https` address and `DESKDB_TRUSTED_PROXIES` to the proxy's address. Copy-and-paste setups for Caddy, Traefik, Nginx Proxy Manager and nginx, and a troubleshooting list: [Reverse proxies](reverse-proxy.md).

## Sign-in: SSO and two-factor

- Passwords are the default. Registration is closed unless you open it (admin panel, **Registration**). People can always join by invitation. See [Instance administration](../ADMIN.md#registration) and [Invitations](../INVITATIONS.md).
- Single sign-on: Google, Microsoft, GitHub, any OpenID Connect provider, or a trusted reverse proxy such as Authelia or Authentik. Setup, redirect addresses and the rules for linking accounts: [SSO.md](../SSO.md).
- Two-factor authentication with an authenticator app or passkeys. Workspace owners can require it. As admin you can reset a person's second factor in **Users**. See [TWO_FACTOR.md](../TWO_FACTOR.md).

## E-mail

DeskDB sends mail for invitations, password resets, notification digests, automations and backup failures. Without it all of these still work in the app, but nobody gets a mail. Set it up in [E-mail](email.md).

## The admin panel and the scorecard

Open **Admin** in the header (instance admins only). Sections:

| Section | What it does |
|---|---|
| **Setup scorecard** | A checklist of what still needs attention, such as HTTPS, backups, mail and second factors. `deskdb doctor` prints it too. |
| **Users** | Search accounts, disable and re-enable, reset a second factor, send a password reset, make and remove admins. |
| **Workspaces** | Each workspace with its owner, members, bases, records and attachment use. |
| **Registration** | Closed, open, or limited to e-mail domains. |
| **Quotas** | Limits for bases and attachment storage per workspace. |
| **Jobs** | Background jobs: failed and dead ones can be retried or discarded. |
| **E-mail** | SMTP settings and a test message. |
| **Storage** | Database and attachment sizes, the biggest bases. |
| **Table health** | The largest tables, findings that need attention, and the running index builds and other heavy jobs, with cancel. |
| **Extensions** | Whether pgvector is installed, its version, and the SQL a database administrator runs where DeskDB may not create it. |
| **Backups** | Schedule, target, encryption, history, download and "Back up now". |
| **System** | Version, profile, uptime, log levels and the effective configuration. |

Details: [Instance administration](../ADMIN.md), [Operations](../OPERATIONS.md). For big tables, time series tables and pgvector read [the operations chapter](../OPERATIONS.md#big-tables-and-time-series) and [what DeskDB does by itself](../guide/automatic.md). The last enabled admin cannot be disabled or lose admin, so you cannot lock yourself out. Every change in the panel is written to the [audit log](../AUDIT.md).

## Backups and restore

`deskdb backup` writes one archive of the whole installation, and `deskdb restore` loads it into an empty database. Scheduled backups, S3 targets and encryption are set up in the admin panel or with `DESKDB_BACKUP_*` variables. A backup you have never restored is not a backup, so practice a restore. Read [BACKUP.md](../BACKUP.md) and follow the [backup checklist](backup-checklist.md).

Users can also take [snapshots](../guide/snapshots.md) of single bases. These protect against mistakes in a base. They do not replace instance backups.

## Upgrades

An upgrade replaces the program and then migrates the database:

```sh
deskdb migrate     # shows what changes, runs checks, offers a backup, applies
deskdb serve
```

Updates inside a major version never remove API fields, and migrations only move forward. Read the release notes first. See [UPGRADING.md](../UPGRADING.md). The all-in-one image sets `DESKDB_AUTO_MIGRATE`, so it migrates itself after a backup.

## Monitoring

- `GET /healthz` says the process runs. `GET /readyz` also checks the database, migrations, jobs and storage, and answers 503 when one fails. Use it for container and load balancer probes.
- `GET /metrics` serves Prometheus metrics. Put it on its own address (`DESKDB_METRICS_ADDR`) or protect it with `DESKDB_METRICS_TOKEN`.
- Alerts worth having: a dead job (`deskdb_jobs{state="dead"} > 0`), a stale `deskdb_backup_last_success_timestamp_seconds`, a growing `deskdb_outbox_oldest_pending_age_seconds`, and a rising 5xx rate.
- Logs are JSON lines (`DESKDB_LOG_FORMAT=text` for people), read with `docker logs` or `journalctl`. `deskdb loglevel debug` changes the level of a running server without a restart.
- On a stop, the server finishes running requests within `DESKDB_SHUTDOWN_TIMEOUT`. Set your orchestrator's stop timeout above it.

The metric list, the health checks and shutdown are in [OPERATIONS.md](../OPERATIONS.md). DeskDB sends no telemetry. The only optional outgoing check is the release check, which is off until you turn it on in the scorecard.

## AI agents

The MCP endpoint, hosted apps (OAuth) and read-only SQL are all off until you turn them on, and each is a separate switch. **Admin > AI and agents** holds them; [MCP.md](../MCP.md) is the reference, [OAUTH.md](../OAUTH.md) and [SQL.md](../SQL.md) cover the other two. claude.ai and ChatGPT need a public HTTPS address of your server: [what that takes and exposes](public-address.md), then the guides for [claude.ai](../agents/claude-ai.md) and [ChatGPT](../agents/chatgpt.md). If nobody needs agents, leave it all off. What an agent can reach and what leaves the server is in [What is protected](protection.md#5-ai-agents-and-ai-features).

## Security

[What is protected](protection.md) lists what DeskDB does by default, what needs one step from you and what is not possible yet. The [security checklist](security-checklist.md) is the operator's list. The design and its tests are in [SECURITY.md](../SECURITY.md). To report a vulnerability, use GitHub private reporting, as described there.

## Where to look when

| I want to | Read |
|---|---|
| Install | [INSTALL.md](../INSTALL.md) |
| Change a setting | [Configuration reference](configuration.md) |
| Use less memory | [PROFILES.md](../PROFILES.md) |
| Put it behind HTTPS | [Reverse proxies](reverse-proxy.md) |
| Give it a public address for claude.ai or ChatGPT | [Public address](public-address.md) |
| Let AI agents in, and know what they can reach | [MCP.md](../MCP.md), [OAUTH.md](../OAUTH.md), [SQL.md](../SQL.md), [What is protected](protection.md#5-ai-agents-and-ai-features) |
| Add Google, Microsoft, GitHub, OIDC | [SSO.md](../SSO.md) |
| Send mail | [E-mail](email.md) |
| Know what is protected | [What is protected](protection.md) |
| Back up and restore | [BACKUP.md](../BACKUP.md), [backup checklist](backup-checklist.md) |
| Upgrade | [UPGRADING.md](../UPGRADING.md) |
| See who did what | [AUDIT.md](../AUDIT.md) |
| Understand roles | [PERMISSIONS.md](../PERMISSIONS.md) |
| Run a background job again | [JOBS.md](../JOBS.md) |
| Know what the API promises | [API.md](../API.md) |
| Understand the design | [ARCHITECTURE.md](../ARCHITECTURE.md) |
