# Instance administration

Status: milestone M4, issue #77. The admin panel (`/admin`) is where an
instance admin runs the instance: accounts, workspaces, who may register and
how much a workspace may hold. Later M4 issues add backups, operations and the
setup scorecard as further sections.

The sidebar groups the sections under headings: Overview (setup scorecard,
alerts), People (users, workspaces, registration, quotas, sign-in security),
Data safety (backups, encryption, storage, disk, table health), AI (agents, AI
provider) and System (e-mail, jobs, extensions, system). A section a module
adds that is in no group appears under System. On a phone the headings are
left out and the sections scroll sideways.

## Who is an admin

An instance admin is a user with `users.is_admin`. The account made by setup is
one. Admins grant and revoke admin in **Users**. The last enabled admin cannot
lose admin or be disabled, so the instance always has someone who can run it.

Every route under `/api/v1/admin` goes through one check (`admin.Operation`
and `admin.Guard` in `internal/admin`): a signed-in instance admin using a
session. Everybody else, including an admin's API token, gets **404**, never
403, and before the request body is read, so the panel's existence is not
confirmed. A caller who is not signed in gets the usual 401.

## Settings

Settings live in `deskdb.instance_settings` (key and JSON value). Each is
declared in code with a type, a default and validation (`internal/settings`);
reads go through a short cache that every write clears. An environment
variable keeps precedence: the API lists such a setting as `locked`, with the
variable's name, and refuses to change it.

| Setting | Environment variable | |
|---|---|---|
| `registration.mode` | `DESKDB_REGISTRATION` | `closed` (default), `open` or `domains`. |
| `registration.domains` | `DESKDB_SSO_ALLOWED_DOMAINS` | E-mail domains for `domains` mode. Setting the variable also locks the mode to `domains`, as before the panel existed. |
| `extensions.vector` | | `auto` (default): the maintenance process creates pgvector, in the schema `deskdb_ext`, when the server has it. `off`: never. [PostgreSQL extensions](OPERATIONS.md#postgresql-extensions). |
| `storage.large_rows` | | Estimated records from which a table runs in large-table mode: 1,000,000 on `standard`, 500,000 on `mini`, 250,000 on `pi`. A table enters the mode at 95 % of the value and leaves it below 90 %, so an estimate that moves a little does not switch it on and off. [Table health](guide/table-health.md). |
| `storage.auto_index` | | On (default): DeskDB builds the indexes the views and API calls of a table need, one at a time. A base can turn it off for itself. [Automatic indexes](guide/automatic-indexes.md). |
| `storage.max_indexes_per_table` | | Indexes DeskDB may build on one table, 6 by default. |
| `traverse.max_depth`, `traverse.max_nodes` | | Limits of tree and network questions: 6 links deep and 2,000 records by default. [Hierarchies and networks](guide/hierarchies-and-networks.md). |
| `pgconn.enabled` | | Off by default. Whether people may get PostgreSQL logins of their own. Switched off again, no login is made or brought back; the ones that exist keep working until they are disabled. [Roles for Postgres connections](INSTALL.md#roles-for-postgres-connections). |
| `pgconn.read_connection_limit`, `pgconn.appdb_connection_limit` | | Sessions one read connection (3) or the login of an app database (10) may have open at once. They apply to logins made from then on. |
| `pgconn.appdb_max` | | App databases of the instance: 5, or 2 on `pi`. 0 is unlimited. |
| `pgconn.public_host`, `pgconn.public_port`, `pgconn.sslmode_hint` | | What connection strings show: the host other machines reach PostgreSQL at (empty), the port (5432) and the `sslmode` (`verify-full`). They open nothing by themselves. `DESKDB_POSTGRES_PORT`, when set, fixes the port. |
| `quota.default_bases` | | Bases per workspace without its own limit. 0 is unlimited. |
| `quota.default_attachment_bytes` | | Attachment storage per workspace without its own limit. 0 is unlimited. |
| `security.admin_second_factor` | | On (default): an instance admin without a second factor can only set one up. [Sign-in security](#sign-in-security-m5-s11). |
| `security.admin_session_idle_hours` | | Hours of inactivity after which an instance admin's session ends. 12 by default. |
| `security.breached_password_check` | | Off by default. Checks new passwords against known breaches. |
| `security.contact` | | A security contact. While set, `/.well-known/security.txt` is served. |
| `security.preferred_languages` | | Languages for the `Preferred-Languages` line of security.txt. |
| `quota.workspaces_per_user` | | Workspaces one person may own. 0 (default) is unlimited. Every new workspace starts with the default quotas, so with open registration this is what keeps one sign-up from multiplying them. |
| `verify.restore_drill` | | The weekly restore drill of the newest backup (default on, see [BACKUP.md](BACKUP.md#verification-and-drills)). |

The e-mail (`mail.*`) and backup (`backup.*`) settings are not part of this
list: `PATCH /admin/settings` refuses them and does not list them, because they
are checked together (a mail host with its password, a backup encryption with
its passphrase). Change them in the E-mail and Backups sections
(`PUT /admin/email`, `PUT /admin/backups/settings`). When the mail host, port
or user changes, the stored SMTP password is not carried over: enter it again,
or the request is refused. The same holds for the S3 keys of the backups when
the S3 endpoint changes: they are removed unless sent again, so a stored secret
only ever goes to the server it was entered for.

A module adds a setting with `settings.Store.Define`; the settings endpoints
validate and audit it with no further code.

## Users

List with search and paging, each with workspaces and last sign-in. An admin
can:

- **Disable and re-enable** an account. Disabling ends its sessions and
  revokes its API tokens (re-enabling does not bring tokens back). Data stays.
- **Reset the second factor**: removes the authenticator app, passkeys and
  recovery codes, for someone who lost them. It needs a sign-in within the
  last 15 minutes. When nobody else can do it, `deskdb admin reset-2fa <email>`
  on the server does (see [Sign-in security](#sign-in-security-m5-s11)).
- **Grant or revoke admin**, which also needs a recent sign-in.
- **Send a password reset**: mails a one-time link (valid 24 hours) through the
  mail queue. The person chooses a new password at `/reset-password`; all of
  their sessions end. The link is never shown to the admin. Disabling an
  account deletes its unused reset links, so enabling it again does not bring
  an old link back.

## Workspaces and quotas

**Workspaces** lists each workspace with its owner, member count, bases,
records and attachment bytes. Usage is computed from the data, so it stays
right whatever removes data.

**Quotas** limit bases and attachment storage. A workspace's own limit wins over
the instance default; `-1` makes a workspace unlimited. Creating a base or
uploading a file past a limit fails with a `403` problem of type
`urn:deskdb:problem:quota-exceeded` and a message that names the limit. A
limit only stops growth: existing data is never removed, and lowering a limit
below the current use removes nothing. Restoring a base from the trash counts
against the base limit like a new base, and duplicating a table or a field
with its records counts the copied files against the attachment limit. While
a workspace has an attachment limit, its uploads are checked one at a time, so
parallel uploads cannot together go past it.

## Registration

| Mode | Sign-up with a password | First sign-in with a provider (SSO) |
|---|---|---|
| `closed` | Refused. Invitations still work. | Refused unless invited. |
| `open` | Allowed at `/sign-up`, with a confirmed e-mail address (below). | Allowed. |
| `domains` | Refused: the address would be unverified. | Allowed for a verified address in a listed domain. |

Invitations admit people in every mode (docs/INVITATIONS.md). The first account
is always made by setup.

**A password sign-up proves its address.** `POST /api/v1/auth/sign-up` creates
no account. It records a pending sign-up (with the password only as an
argon2id hash) and mails a link to the address; the account is created when the
person opens `/verify-sign-up` from that link and confirms. The link is single
use, valid 24 hours, and stored only as a hash. A new request for the same
address replaces the earlier one, an address gets a few confirmation mails and
then one every half hour, and the answer is the same whether or not the address
already has an account. Nobody is signed in by confirming: they sign in with
the password they chose. A pending sign-up never blocks an invitation to the
same address. Without an SMTP server, open password sign-up is refused with a
message (the sign-up page says so, and `passwordSignUp` in
`GET /auth/registration` is false); sign-in with a provider still follows the
mode. Accounts record whether their address was proved (`users.email_verified`):
setup, invitations, providers and confirmed sign-ups prove it, and a provider or
the trusted proxy links to an existing account by e-mail only when it is proved.

Mail bodies are sealed in the job queue when the server has a secret key, and
removed from the job when it ends (see OPERATIONS.md), so a reset or
confirmation link is not left in the database as text.

## Sign-in security (M5-S11)

The **Sign-in security** section holds the sign-in defaults of instance admins.
Changing any of its settings needs a sign-in within the last 15 minutes.

- **Second factor for admins.** An instance admin must have an authenticator
  app or a passkey. The first-run setup enrols one for the first admin before
  it shows the recovery kit: account, second factor (recovery codes are shown
  once), recovery kit. An account that becomes an admin later, and an admin
  of an upgraded instance, enrols at the next request. The check is on the
  server: until a factor exists, the session can read itself, enrol a factor,
  confirm who it is and sign out, and every other route answers 403 with the
  problem type `urn:deskdb:problem:second-factor-enrolment-required`. Turn the
  requirement off (`security.admin_second_factor`) only when another system,
  such as the single sign-on provider, already asks for a second factor.
- **Lost factors.** Another admin can reset them in Users. On a server where
  nobody else can, run `deskdb admin reset-2fa <email>`. The command talks to
  the running server over the control socket in the data directory, which only
  the server's own user can open (like `deskdb kit show`). It removes the
  account's factors and recovery codes and ends its sessions; the person signs
  in with the password and enrols again. The reset is in the audit log as
  `admin.user.reset_factors` with `via: cli` and no actor.
- **Idle timeout.** An instance admin's session ends after 12 hours without
  activity (`security.admin_session_idle_hours`), whatever `DESKDB_SESSION_IDLE`
  allows other people.
- **Recent sign-in.** Changing where backups go (target, directory, bucket,
  endpoint, credentials, passphrase or encryption), showing the recovery kit in
  the panel, granting or revoking admin, resetting someone's factors and
  changing a `security.*` setting need a sign-in within the last 15 minutes.
  Otherwise the server answers 403 `reauthentication-required` and the panel
  asks the admin to confirm.
- **Passwords.** Every password that is set (setup, sign-up, invitation, reset)
  is checked against a built-in list of 29,951 common passwords of at least 12
  characters, in any capitalisation. The list is the part of the million most
  used passwords of the SecLists collection (MIT licence) that the length rule
  lets through; it is embedded compressed (160 KB, about 0.3% of the 55 MB
  binary budget) and rebuilt with `scripts/gen-common-passwords.mjs`. A refused
  password is 422 with the problem type `urn:deskdb:problem:common-password`;
  the web app shows the message in its language. **Breached-password check**
  (off by default): the first five characters of the SHA-1 hash of the new
  password go to the Pwned Passwords range service (k-anonymity, padded
  answers) through the guarded outbound client; an answer that lists the rest
  of the hash refuses the password (`breached-password`). When the service
  cannot be reached the password is accepted and the log says so.
- **security.txt.** While a security contact (an e-mail address or an
  `https://` link) is set, the server answers `GET /.well-known/security.txt`
  with `Contact`, `Expires` (180 days from today, made for each request) and,
  if set, `Preferred-Languages`, as RFC 9116 asks. Without a contact the path
  is 404.

## Adding a section to the panel

Add one file, `web/src/pages/admin/sections/<Name>Section.tsx`, that exports
`section` (see `registry.ts` for the shape); the registry finds it by its file
name. Register the section's API routes with `admin.Operation` and
`admin.Guard`, add the i18n label in both languages, and its audit events to
the catalogue ([`AUDIT.md`](AUDIT.md)).

## Audit

Every change an admin makes is an `admin.*` audit event (see
[`AUDIT.md`](AUDIT.md)).

## Operations sections (#86)

Jobs, E-mail, Storage, System and the runtime log levels are described in [`OPERATIONS.md`](OPERATIONS.md). The Encryption section (M5-S15) is described there under "Post-quantum status".

## Setup scorecard (#88)

The first section of the panel, and the landing page of `/admin`, lists what
still needs attention: one row per check with its status (pass, warning,
failing, or skipped when the check does not apply), why it matters, and a link
or the exact setting that fixes it. Failing checks come first, then warnings;
passed and skipped checks are folded behind a "Show N passed or skipped"
button (a skipped check that offers an action stays in view). `deskdb doctor` prints the same rows on
the command line and exits non-zero when a check is failing, so it can sit in
a deployment script. It reads the database and the environment of the process
it runs in and calls out to nothing; the check for HTTPS requests is skipped
there, because only the running server sees requests.

| Check | Fails or warns when |
| --- | --- |
| Public address uses HTTPS | The public origin is plain HTTP (a warning for localhost). HSTS and Secure cookies follow from an HTTPS origin. |
| Requests really arrive over HTTPS | Every request since start arrived as plain HTTP although the origin is HTTPS: the proxy is not in `DESKDB_TRUSTED_PROXIES`, or does not send `X-Forwarded-Proto`. The server counts the scheme of requests as it sees them after proxy handling (in memory, reset at start); health probes are not counted. |
| Backups are scheduled and recent | No schedule, or no successful backup in the last 2 days. |
| Recovery kit saved (id `secret_key`) | Failing until an admin has downloaded the recovery kit and typed its check code; again after `deskdb kit rotate`. The row opens the kit; see [backup-checklist](admin/backup-checklist.md#the-recovery-kit). |
| E-mail works | No SMTP server, no test message yet, a failed last test, or the host changed since the last good test. The result of the last test (E-mail section) is stored. |
| Registration is not open to everyone | Mode `open` (failing; the row also says when `quota.workspaces_per_user` is unlimited, so one sign-up can create any number of workspaces); mode `domains` with an empty list (warning). |
| At least two admins or a recovery path | One admin and no tested e-mail (a password reset by e-mail is the recovery path). |
| Admins have a second factor | An active admin has neither a confirmed authenticator app nor a passkey. |
| PostgreSQL is supported and sized | The version is below the minimum (failing), or `max_connections` minus reserved is below the database pool plus 5 (warning; `deskdb config --postgres` suggests values). |
| Data checksums are on, No checksum failures, Collation versions match, Transaction ID age is safe, No long-open or abandoned transactions, No inactive replication slots, Database connection is verified, Database and app clocks agree | Eight rows (M5-S02) that look after the data's safety; see "Database health checks" in [`OPERATIONS.md`](OPERATIONS.md). |
| No dead jobs older than a day | A dead job finished more than a day ago. |
| Disk space for data and backups | The disk of the data directory, or of a local backup directory, has less than 10% free. |
| Outbound connections use a post-quantum hybrid key exchange (id `post_quantum_transport`, M5-S15) | A destination was last seen with a classical key exchange, or a connection was refused in the last day because "require hybrid" is on. Skipped until a connection has been seen. The Encryption section lists every destination; see [`OPERATIONS.md`](OPERATIONS.md#post-quantum-status). |
| Server is the latest release | Skipped unless update checks are on. |

Update checks are off by default and DeskDB sends no telemetry. Turn them on
from the scorecard (setting `scorecard.update_check`, audited like any
setting) and the server asks the GitHub releases API
(`https://api.github.com/repos/Delogon/deskdb/releases/latest`) once a day,
through the guarded outbound client, and keeps the tag it got. Nothing about
the instance is sent. A failed look-up is shown on the row and retried after
an hour. A development build never claims to be outdated.

Admins are told by e-mail when a check turns failing, at most once a day per
check (the notification inbox is per workspace, so an instance-wide alert
uses e-mail, like a failed backup). A check that stays failing does not send
more; one that recovers and fails again within a day waits for the day to pass.
The server evaluates the scorecard every 10 minutes for this; the state is kept
in `deskdb.instance_settings` under `scorecard.state.*`, so there is no new table.

The alert banner above every page is shown to instance admins only. For the
scorecard alert it names the first failing check ("Setup check failing: Data
checksums are off") and counts the others ("and 1 more"), taken from the check
list the alert carries; the Alerts section of the admin panel lists them all.
Alert text there is shown as a list of the checks, with `code` spans in code
style; the app builds the elements itself and never inserts markup from an alert.

A module adds its own check with `Scorecard.Add` on the registry returned by
`Ops.Scorecard()` (id, title, why, where to fix it, and a function that reads
the database or configuration and returns a status and a sentence). The web
app shows a check it does not know with the title and reason the server sent;
the built-in checks have German titles and reasons. The finding sentence
itself (`detail`) is English, because it carries the numbers and names found.
