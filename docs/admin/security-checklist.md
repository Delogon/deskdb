# Security checklist for operators

This is the list to go through when you install DeskDB, and again every few months. [SECURITY.md](../SECURITY.md) explains how the software is built and tested. This page is what you must do yourself. Most items also show up in the **setup scorecard** of the admin panel, and `deskdb doctor` checks many of them from the command line.

## Before you open it to the network

- [ ] **HTTPS.** Serve DeskDB only through a reverse proxy with a valid certificate. `DESKDB_PUBLIC_ORIGIN` starts with `https://`. See [Reverse proxies](reverse-proxy.md).
- [ ] **Trusted proxies.** `DESKDB_TRUSTED_PROXIES` names exactly your proxy, never a whole internet range.
- [ ] **Bind to localhost.** The default address is `127.0.0.1:8080`. Open the port to the network only if you must. Docker: publish with `127.0.0.1:8080:8080`.
- [ ] **PostgreSQL is private.** It listens on a private network or a socket, has a strong password, and is reachable only from DeskDB and your admin host. The all-in-one image has no network listener for it.
- [ ] **Secret key set.** `DESKDB_SECRET_KEY` or `DESKDB_SECRET_KEY_FILE` exists (create one with `deskdb secret-key`). A copy is stored outside the server, in a password manager or a vault. Confirm this in the scorecard.
- [ ] **Secrets are not in the repository.** Put `DESKDB_DATABASE_URL`, `DESKDB_SECRET_KEY`, SMTP, S3 and SSO secrets in a root-only env file (`/etc/deskdb/deskdb.env`, mode 0640 or stricter), Docker secrets, or your orchestrator's secret store. Use `_FILE` variants where they exist.
- [ ] **Metrics are not public.** `/metrics` is on `DESKDB_METRICS_ADDR` or needs `DESKDB_METRICS_TOKEN`. It is not routed through the public proxy.
- [ ] **Verify downloads.** Check the signature of the binary or image you install ([INSTALL.md](../INSTALL.md#verify-what-you-download)). Pin images by digest for production.
- [ ] **Run unprivileged.** Use the supplied systemd unit or compose files. They run as a non-root user with a read-only filesystem where possible.

## Accounts and sign-in

- [ ] **Registration.** It is **Closed**, or **Domains** with a short list, not **Open**. The scorecard fails an open instance. People join by invitation.
- [ ] **Admins have a second factor.** Every instance admin has an authenticator app or a passkey. At least two admins exist, or a tested e-mail recovery path.
- [ ] **Require two-factor** in workspaces with sensitive data (workspace owners: **Members**, **Require two-factor authentication**).
- [ ] **Single sign-on.** If you use it, `DESKDB_SSO_LINK_BY_EMAIL` stays off unless you trust the provider's e-mail addresses as much as a password. With a proxy sign-in, `DESKDB_PROXY_AUTH_NETWORKS` lists only the proxy, and the proxy strips the identity headers from incoming requests. See [SSO.md](../SSO.md).
- [ ] **Session lengths** (`DESKDB_SESSION_IDLE`, `DESKDB_SESSION_ABSOLUTE`) suit your risk. The defaults are 14 and 90 days.
- [ ] **Remove people who left.** Disable the account in **Users**. That ends sessions and revokes API tokens. Also remove them from workspaces.

## Data and outgoing calls

- [ ] **Outbound allow-list.** `DESKDB_OUTBOUND_ALLOWED_NETWORKS` is empty unless you need webhooks or automations to reach your own network. If you set it, list only the networks you need. See [Outbound requests](../SECURITY.md#outbound-requests).
- [ ] **Attachment types.** The defaults block types that browsers would run (HTML, SVG, scripts). Do not remove them from `DESKDB_ATTACHMENT_BLOCKED_TYPES`.
- [ ] **Storage.** Attachment and backup directories are owned by the DeskDB user, mode 0700. S3 buckets are private, with a user that can only reach its own bucket. Backups go in a bucket of their own.
- [ ] **Quotas.** Set quotas (**Admin**, **Quotas**) if people outside your team can sign up.
- [ ] **Retention.** Decide how long to keep the audit log (`DESKDB_AUDIT_RETENTION`, default one year) and record history (`DESKDB_HISTORY_RETENTION`, default forever) to match your rules, including privacy law.

## Keeping it healthy

- [ ] **Backups** are scheduled, encrypted if they leave the machine, and restored in a test. See the [backup checklist](backup-checklist.md).
- [ ] **Updates.** Subscribe to GitHub release notifications and security advisories for the repository. Apply patch releases of the latest minor version soon. Older versions get no fixes ([supported versions](../SECURITY.md#supported-versions)). Upgrade with [UPGRADING.md](../UPGRADING.md).
- [ ] **Host and database updates.** Update the operating system, Docker and PostgreSQL. The images are rebuilt on every Go security release, so pull them regularly.
- [ ] **Monitoring.** Alerts exist for `/readyz`, dead jobs, stale backups and 5xx errors. See [Monitoring](README.md#monitoring).
- [ ] **Audit log reviewed.** Someone looks at sign-ins, role changes, exports, published links and admin actions from time to time (**Audit log**, filter, **Export CSV**). See [AUDIT.md](../AUDIT.md).
- [ ] **Scorecard green.** Open **Admin** after every change. `deskdb doctor` in a deployment script fails the deploy when a check fails.
- [ ] **Tokens.** Ask people to revoke API tokens they no longer use. Tokens expire (up to one year).

## If something goes wrong

1. **A password or token leaked.** Disable the account in **Users** (this revokes its tokens) or revoke the token. Reset the person's second factor only after they prove who they are.
2. **The secret key leaked.** Treat every stored secret as exposed: rotate SMTP, S3, backup and webhook secrets, and set up authenticator apps again. Change the key and store the new one safely.
3. **A database or backup archive leaked.** An archive holds password hashes, session data and API token hashes, and its attachments. An unencrypted archive is as sensitive as the database. Force password resets and revoke tokens, and move to encrypted backups.
4. **A vulnerability in DeskDB.** Report it privately through GitHub (the **Security** tab, **Report a vulnerability**). Do not open a public issue. See [Reporting a vulnerability](../SECURITY.md#reporting-a-vulnerability).

DeskDB sends no telemetry. Nobody at the project can see your instance.
