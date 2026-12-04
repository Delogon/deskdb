# Instance administration

Status: milestone M4, issue #77. The admin panel (`/admin`) is where an
instance admin runs the instance: accounts, workspaces, who may register and
how much a workspace may hold. Later M4 issues add backups, operations and the
setup scorecard as further sections.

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
| `quota.default_bases` | | Bases per workspace without its own limit. 0 is unlimited. |
| `quota.default_attachment_bytes` | | Attachment storage per workspace without its own limit. 0 is unlimited. |

A module adds a setting with `settings.Store.Define`; the settings endpoints
validate and audit it with no further code.

## Users

List with search and paging, each with workspaces and last sign-in. An admin
can:

- **Disable and re-enable** an account. Disabling ends its sessions and
  revokes its API tokens (re-enabling does not bring tokens back). Data stays.
- **Reset the second factor**: removes the authenticator app, passkeys and
  recovery codes, for someone who lost them.
- **Send a password reset**: mails a one-time link (valid 24 hours) through the
  mail queue. The person chooses a new password at `/reset-password`; all of
  their sessions end. The link is never shown to the admin.

## Workspaces and quotas

**Workspaces** lists each workspace with its owner, member count, bases,
records and attachment bytes. Usage is computed from the data, so it stays
right whatever removes data.

**Quotas** limit bases and attachment storage. A workspace's own limit wins over
the instance default; `-1` makes a workspace unlimited. Creating a base or
uploading a file past a limit fails with a `403` problem of type
`urn:deskdb:problem:quota-exceeded` and a message that names the limit. A
limit only stops growth: existing data is never removed, and lowering a limit
below the current use removes nothing. Restoring a base from the trash and
duplicating tables are not counted against the limits.

## Registration

| Mode | Sign-up with a password | First sign-in with a provider (SSO) |
|---|---|---|
| `closed` | Refused. Invitations still work. | Refused unless invited. |
| `open` | Allowed at `/sign-up` (`POST /api/v1/auth/sign-up`). | Allowed. |
| `domains` | Refused: the address would be unverified. | Allowed for a verified address in a listed domain. |

Invitations admit people in every mode (docs/INVITATIONS.md). The first account
is always made by setup.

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

Jobs, E-mail, Storage, System and the runtime log levels are described in [`OPERATIONS.md`](OPERATIONS.md).
