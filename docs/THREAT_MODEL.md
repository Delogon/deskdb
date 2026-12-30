# Threat model

What DeskDB protects, who might attack it, where they could get in, and what stops them. It covers the software and the way it is built and released. Last reviewed in December 2026.

The rules themselves are in the [security baseline](ARCHITECTURE.md#6-security-baseline), and [SECURITY.md](SECURITY.md#what-the-baseline-is-made-of) names the test behind each one. [What is protected](admin/protection.md) explains it for people who run a server.

## What is worth protecting

1. **Records and attachments**, including fields marked as personal data.
2. **Credentials:** password hashes, sessions, API and OAuth tokens, and the stored secrets of webhooks, mail and backup targets.
3. **Keys:** the secret key, the recovery key, and the signing keys of backups and the audit log.
4. **Backups**, which hold all of the above.
5. **The audit log**, as evidence of who did what.
6. **The host and the network around it**, which often is somebody's home or office.
7. **Releases and images**, because everybody who installs DeskDB trusts them.

## Who acts on the system

| Actor | Trust |
|---|---|
| Operator of the server | Full. They hold the disk, the database and the keys. |
| Instance admin | Runs the instance through the app. Needs a second factor. |
| Workspace member | May do what their role and the table and field permissions allow. |
| Visitor of a shared view or a public form | Has a link, sometimes a password. Sees one view or sends one form. |
| Agent or program with a token | Never more than its grant, and never more than its owner may do now. |
| Program with a PostgreSQL login | Reads its own views, or owns its own app database. |
| Other servers (identity provider, webhook receiver, mail, S3, AI provider) | Chosen by the operator or a member. Their answers are not trusted. |
| Anybody on the network | None. |

## Where they could get in

The boundaries are between the browser and the server, the server and PostgreSQL, the server and other servers, and the source code and a release.

| Entry point | Open by default | Main controls |
|---|---|---|
| Web app and REST API | Yes | An explicit permission check on every request, denied by default |
| Sign-in, invitations and setup | Yes; registration is closed | Argon2id, rate limits, second factor, single-use tokens |
| WebSocket | Yes | Origin check, ticket that lives 30 seconds, membership checked again every 30 seconds |
| Shared views and public forms | No, a member creates them | Unguessable link, optional password for views, only the chosen fields |
| Uploads, imports and pasted content | Yes, for members | Type and size limits, files served in a sandbox, fuzzed parsers |
| Formulas, filters and sorts | Yes, for members | One query builder, bound values, fuzz tests |
| MCP, OAuth and SQL for agents | No, an admin turns them on | Grants per capability, read-only SQL role, dry run and undo |
| PostgreSQL logins | No, an admin turns them on | One role per login, own views only, TLS over the network |
| Webhooks and automations (outgoing) | No, a member creates them | Private addresses refused, no redirects |
| Backup archives given to a restore | Command line only | Encryption and signature checked, restored without owner rights in drills |
| Pull requests, dependencies and CI | Yes, the repository is public | Rules on `main`, read-only tokens for forks, pinned actions, scans |

## The threats that matter most

The rating combines how likely an attempt is and how much harm it would do.

| Threat | Rating | What stops it | What remains |
|---|---|---|---|
| A member or token reads another workspace, or a hidden table or field | High | One authorisation service. Tests try every route with every role, and a stranger gets 404. | A new way to read data that forgets a field rule. The route tests catch a missing route, not every wrong value. |
| SQL injection through names, filters or formulas | High | Names go through one builder, values are always bound. The server's database role cannot change DeskDB's own tables or reach the host. | A flaw in the builder, limited by that role. |
| Stolen password or session | High | Second factor (required for instance admins), common passwords refused, hashed sessions, a recent sign-in for sensitive actions | Members without a second factor, unless the workspace requires one. |
| Script in a record, file or shared page runs in somebody's browser | High | Strict Content Security Policy, sandboxed files, HTML in comments cleaned before it is shown | The API reference page allows inline styles, never inline scripts. |
| An agent is talked into misusing its access by text in a record | High | Off by default, narrow grants, no managing over MCP, personal data hidden, undo | Not solvable today. An agent can do whatever its grant allows. See [the limits](admin/protection.md#the-limits-of-the-defences-against-prompt-injection). |
| A malicious dependency or build step reaches a release | High | Waiting time for new versions, lockfiles, pinned actions, dependency review, signed releases with provenance | A compromise that nobody notices within the waiting time. |
| The server is made to call internal addresses | Medium | One guarded client that checks the resolved address and follows no redirects | Networks the operator allows on purpose. |
| Lost, stolen or changed backups | Medium | Encrypted and signed by default, read back after each run, weekly restore test | Without an off-site target, a lost disk takes the backups with it. |
| Data or the audit log is changed behind DeskDB's back | Medium | Separate database roles, chained and signed audit rows | Whoever owns the database can change it. The chain shows it afterwards, if an anchor is kept elsewhere. |
| Overload or a full disk | Medium | Rate limits, time and size limits, read-only mode before the disk is full | A large attack on the network needs protection in front of DeskDB. |

## What it does not cover

- An attacker who already controls the host, the database owner role or the operator's account.
- A server published without HTTPS. The setup scorecard warns about it.
- What an AI provider or another connected service does with data it was sent.
- Physical access to a disk that is not encrypted.

## Keeping it current

A change that adds an entry point, a kind of credential, a new outgoing connection or a new role updates this page in the same pull request. The whole page is reviewed before every minor or major release. A confirmed vulnerability is checked against it: if the threat was missing or rated too low, the page changes with the fix.
