# Security checklist for operators

This is the list to go through when you install DeskDB, and again every few months. It holds only what is still manual. What DeskDB does without being asked (secret key, encrypted nightly backups, least-privilege database roles, a second factor for admins, TLS for the database, alerts in the app) is in [What is protected](protection.md), and [SECURITY.md](../SECURITY.md) explains how it is tested. Most items below also show up in the **setup scorecard** of the admin panel, and `deskdb doctor` checks many of them from the command line.

## Before you open it to the network

- [ ] **HTTPS.** Serve DeskDB only over HTTPS: a reverse proxy with a valid certificate ([Reverse proxies](reverse-proxy.md)), or the built-in `DESKDB_TLS` (a public name with `auto`, your own certificate files with `file`, which also suits a LAN without a public name). `DESKDB_PUBLIC_ORIGIN` starts with `https://`.
- [ ] **Trusted proxies.** `DESKDB_TRUSTED_PROXIES` names exactly your proxy, never a whole internet range.
- [ ] **Bind to localhost.** The default address is `127.0.0.1:8080`. Open the port to the network only if you must. Docker: publish with `127.0.0.1:8080:8080`.
- [ ] **PostgreSQL is private.** Your own or a managed PostgreSQL listens on a private network, is reachable only from DeskDB and your admin host, and is reached with `sslmode=verify-full`. The compose file and the all-in-one image already do this.
- [ ] **The host disk is encrypted** (LUKS, BitLocker, FileVault or the cloud volume's encryption). DeskDB cannot see this.
- [ ] **The recovery kit is saved off the server.** See the [backup checklist](backup-checklist.md#the-recovery-kit).
- [ ] **Secrets are not in the repository.** Put `DESKDB_DATABASE_URL`, `DESKDB_SECRET_KEY`, SMTP, S3 and SSO secrets in a root-only env file (`/etc/deskdb/deskdb.env`, mode 0640 or stricter), Docker secrets, or your orchestrator's secret store, and `DESKDB_OWNER_DATABASE_URL` only where `deskdb maintain` reads it (`/etc/deskdb/maintain.env`, the `deskdb-maintain` service): the server refuses to start with it. Use `_FILE` variants where they exist.
- [ ] **Metrics are not public.** `/metrics` is on `DESKDB_METRICS_ADDR` or needs `DESKDB_METRICS_TOKEN`. It is not routed through the public proxy.
- [ ] **Verify downloads.** Check the signature of the binary or image you install ([INSTALL.md](../INSTALL.md#verify-what-you-download)). Pin images by digest for production.
- [ ] **Run unprivileged.** Use the supplied systemd unit or compose files. They run as a non-root user with a read-only filesystem where possible.

## Accounts and sign-in

- [ ] **Registration.** It is **Closed**, or **Domains** with a short list, not **Open**. The scorecard fails an open instance. People join by invitation.
- [ ] **At least two admins**, or a tested e-mail recovery path. (A second factor is required of admins by default.)
- [ ] **Require two-factor** in workspaces with sensitive data (workspace owners: **Members**, **Require two-factor authentication**).
- [ ] **Single sign-on.** If you use it, `DESKDB_SSO_LINK_BY_EMAIL` stays off unless you trust the provider's e-mail addresses as much as a password. With a proxy sign-in, `DESKDB_PROXY_AUTH_NETWORKS` lists only the proxy, and the proxy strips the identity headers from incoming requests. See [SSO.md](../SSO.md).
- [ ] **Session lengths** (`DESKDB_SESSION_IDLE`, `DESKDB_SESSION_ABSOLUTE`) suit your risk. The defaults are 14 and 90 days.
- [ ] **Remove people who left.** Disable the account in **Users**. That ends sessions and revokes API tokens. Also remove them from workspaces.

## Data and outgoing calls

- [ ] **Outbound allow-list.** `DESKDB_OUTBOUND_ALLOWED_NETWORKS` is empty unless you need webhooks or automations to reach your own network. If you set it, list only the networks you need. See [Outbound requests](../SECURITY.md#outbound-requests).
- [ ] **Attachment types.** The defaults block types that browsers would run (HTML, SVG, scripts). Do not remove them from `DESKDB_ATTACHMENT_BLOCKED_TYPES`.
- [ ] **Storage.** The data directory is on a local disk, not a network share. S3 attachment buckets are private, with a user that can only reach its own bucket.
- [ ] **Quotas.** Set quotas (**Admin**, **Quotas**) if people outside your team can sign up.
- [ ] **Retention.** Decide how long to keep the audit log (`DESKDB_AUDIT_RETENTION`, default one year) and record history (`DESKDB_HISTORY_RETENTION`, default forever) to match your rules, including privacy law.
- [ ] **Audit anchors.** Keep some outside the server (an alert channel that leaves it, or a head noted from `deskdb audit verify`), so a rewritten log can be found ([AUDIT.md](../AUDIT.md#anchors)).

## AI agents

Skip this list if **Admin > AI and agents** has everything off, which is the default.

- [ ] **MCP is on only if someone needs it**, and **Hosted AI apps (OAuth)** only if claude.ai, ChatGPT or another cloud app must connect. OAuth needs a public `https` address ([Public address](public-address.md)); do not open one for it unless you mean to.
- [ ] **Agents start read-only, on one base.** Tokens and approved apps get **Add and change records**, **Delete and restore** and **Change tables and fields** only for a job that needs it, and **See personal data** only with a provider you may send that data to. The scorecard rows "No token with manage is used through the AI agent endpoint", "Tokens that change tables or delete are in use" and "Tokens that may see personal data are in use" say which are in use.
- [ ] **Look at who is connected.** **Admin > AI and agents** lists the apps that asked to connect; remove and block the ones you do not know. People see theirs under **Account > Connected apps**.
- [ ] **SQL for agents is off** unless a base needs it. If you set it up, the scorecard row "The SQL role can only read the SQL views" is green, and you have read what an agent can still see in the catalog ([SQL.md](../SQL.md#what-an-agent-can-still-see)).
- [ ] **A reverse proxy passes the original `Host` header** to `/mcp`, and `DESKDB_EXTRA_ORIGINS` lists only what you need.
- [ ] **A provider for DeskDB's own AI features** is a host you may send field names and the person's sentence to (and record values, if you allowed samples or personal data). [AI.md](../AI.md#what-leaves-the-instance).
- [ ] **Audit log:** filter by channel `mcp` now and then; changes by agents show the token and `via`.

## Keeping it healthy

- [ ] **Backups** have an off-site target and a tested restore. See the [backup checklist](backup-checklist.md).
- [ ] **Updates.** Subscribe to GitHub release notifications and security advisories for the repository. Apply patch releases of the latest minor version soon. Older versions get no fixes ([supported versions](../SECURITY.md#supported-versions)). Upgrade with [UPGRADING.md](../UPGRADING.md).
- [ ] **Host and database updates.** Update the operating system, Docker and PostgreSQL. New DeskDB images carry the Go and Alpine updates that were out when they were built, so pull them regularly.
- [ ] **Someone sees the alerts.** The banner in the app reaches only admins who open it; add an alert channel (e-mail, webhook or push URL) so that a failed backup or a full disk reaches you. See [Monitoring](README.md#monitoring).
- [ ] **Audit log reviewed.** Someone looks at sign-ins, role changes, exports, published links and admin actions from time to time (**Audit log**, filter, **Export CSV**), and runs **Check integrity**. See [AUDIT.md](../AUDIT.md).
- [ ] **Scorecard green.** Open **Admin** after every change. `deskdb doctor` in a deployment script fails the deploy when a check fails.
- [ ] **Tokens.** Ask people to revoke API tokens they no longer use and to disconnect apps they no longer use. Tokens and connections expire (up to one year).

## If something goes wrong

1. **A password or token leaked.** Disable the account in **Users** (this revokes its tokens) or revoke the token. Reset the person's second factor only after they prove who they are.
2. **The secret key leaked.** Treat every stored secret as exposed: rotate SMTP, S3, backup and webhook secrets, and set up authenticator apps again. Change the key and store the new one safely.
3. **A database or backup archive leaked.** An archive holds password hashes, session data and API token hashes, and its attachments. An unencrypted archive is as sensitive as the database. Force password resets and revoke tokens. An archive that was encrypted with the recovery key stays closed to anyone without the kit; if the kit leaked too, run `deskdb kit rotate`.
4. **A vulnerability in DeskDB.** Report it privately through GitHub (the **Security** tab, **Report a vulnerability**). Do not open a public issue. See [Reporting a vulnerability](../SECURITY.md#reporting-a-vulnerability).

DeskDB sends no telemetry. Nobody at the project can see your instance.
