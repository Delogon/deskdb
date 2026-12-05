# Audit log

Status: milestone M3, issue #52. The audit log is an append-only record of
who did what to the security-relevant parts of deskdb: sign-ins, members,
schema, sharing, exports, deletions and tokens. Record history
([`ARCHITECTURE.md`](ARCHITECTURE.md) §5) keeps the values of individual
record writes; the audit log keeps that a write happened.

## Reading it

Owners and admins of a workspace read its log (`audit.read`, see
[`PERMISSIONS.md`](PERMISSIONS.md)) with the **Audit log** button in the workspace header,
or through the API:

| Endpoint | |
|---|---|
| `GET /api/v1/workspaces/{id}/audit` | A page of events, newest first. |
| `GET /api/v1/workspaces/{id}/audit/export` | The same filters as CSV, newest first. |

Both take the same filters, all optional:

| Parameter | |
|---|---|
| `actor` | The id of the user who caused the event. |
| `action` | One action, such as `member.role_change`, or a group ending in a dot, such as `field.`. |
| `objectType`, `objectId` | What the event is about, such as `table` and its id. |
| `from`, `to` | A time range in RFC 3339; `from` is inclusive, `to` exclusive. |

The list takes `limit` (1 to 200, default 50) and `cursor`, the `nextCursor`
of the previous page. An export holds at most 100,000 events; a larger range
is refused rather than cut, so narrow it by time and export it in parts. The
CSV has the columns `id, time, action, actor_id, actor_name, actor_email,
object_type, object_id, ip, user_agent, details` (details as JSON), starts
with a UTF-8 byte order mark, and prefixes cells that start with `=`, `+`,
`-` or `@` with `'` so spreadsheets do not run them as formulas. **Every
export is itself an `audit.export` event**, recorded in the transaction that
reads the events.

Members without `audit.read` get 403, non-members 404. An API token needs a
`write` scope to read the log of its workspace (and its owner must be allowed
to). An action made with an API token has `via: "api_token"` and `viaId` (the
token's id, never its secret) in its details.

**Instance events** (scope *instance* below), such as sign-ins and API
tokens, belong to an account rather than a workspace. They are kept for the
admin panel (M4) and are not shown in any workspace's log.

## Retention

`DESKDB_AUDIT_RETENTION` sets how long events are kept: a duration of at
least `24h`, such as `8760h`, or `0` to keep them forever. The default is one
year (`8760h`) on a new installation. An instance upgraded from M2 with audit
events already in its log keeps them forever until `DESKDB_AUDIT_RETENTION` is
set (the server says so in its log at start). The recurring job `audit.prune` (schedule `audit-retention`,
daily at 03:17 UTC, see [`JOBS.md`](JOBS.md)) removes older events in batches
of 10,000; with `0` it finishes as `skipped`. Retention applies to the whole
instance, instance events included.

## What an event holds

| Column | |
|---|---|
| `action` | One of the actions below. |
| `workspace_id` | The workspace, for workspace events. |
| `actor_id` | The user. Empty for an anonymous form response and for work the server does itself. |
| `object_type`, `object_id` | What the event is about. |
| `ip`, `user_agent` | Of the request, as the server saw it behind trusted proxies. |
| `details` | A small JSON object, described per action. |
| `created_at` | When it happened. |

**Never in an event:** passwords, API token secrets, session ids or cookies,
share link and form tokens, SSO client secrets, encryption keys, or record
values. `audit.Record` drops detail keys that name a token, secret, password,
session, cookie, hash or credential and masks strings that look like an API
token, but callers must not rely on that.

## Catalogue

### Instance

| Action | Object | Details |
|---|---|---|
| `auth.setup` | user | The first account and workspace were created (carries the workspace id). |
| `auth.sign_in` | user | `method` (`password`, `sso:<provider>`, `sso:proxy`, `passkey`, or a first and second factor such as `password+totp`), `result`: `success`, or `second_factor_required` when the first factor was right and the account's second factor is asked for next. |
| `auth.sign_in_failed` | user, when known | `method`, `reason` (`invalid_credentials`, `rate_limited`, `registration_closed`, `invalid_state`, `untrusted_proxy`, `mfa_invalid`, …), `email` as typed. A wrong second factor has reason `mfa_invalid`, the factor tried as `method` (`totp`, `recovery_code`, `passkey`) and the cause in `detail` (`invalid_code`, `invalid_recovery_code`, `invalid_passkey`, `passkey_clone_warning`, …). |
| `auth.sign_up` | user | An account was created through single sign-on: `method`, `email`. |
| `auth.sign_out` | user | The user ended a session. |
| `auth.identity_link` | identity | `provider`, `email`, `proof`. |
| `auth.identity_unlink` | identity | `provider`, `email`. |
| `api_token.create` | api_token | `name`, `scopes`, `expiresAt`. Never the secret. |
| `api_token.revoke` | api_token | |
| `secrets.key_add` | secret_key | A new encryption key version was first used: `version`. Never the key. |
| `auth.factor_add` | user | A second factor was added: `kind` (`totp`, `passkey`), and `recoveryCodesIssued` when it was the first. |
| `auth.factor_remove` | user | A second factor was removed: `kind`, and `lastFactor` when none is left. |
| `auth.recovery_codes_replace` | user | New recovery codes replaced the old ones. Never the codes. |
| `auth.reauthenticate` | user | The user confirmed who they are before a sensitive action: `method`, `result` (`success` or `refused`), and for a refusal the `reason`. |

### Workspace and members

| Action | Object | Details |
|---|---|---|
| `workspace.create` | workspace | |
| `workspace.rename` | workspace | `name`. |
| `workspace.security_update` | workspace | `requireTwoFactor`, and `changed` (false when an owner saved the setting it already had). |
| `workspace.sort_locale_update` | workspace | `from`, `to`: the language tag the workspace's text is sorted in. |
| `member.role_change` | user | `from`, `to`. |
| `member.remove` | user | `role` the member had. |
| `member.leave` | user | `role` the member had. |
| `invitation.create` | invitation | An email invitation or a link was made: `kind`, `role`; `email`, or `maxUses` and `expiresAt`. Never the token. |
| `invitation.request` | invitation | A link sent an email invitation; no actor. `kind`, `email`, `role`, `link` (the link's id). |
| `invitation.resend` | invitation | An email invitation was sent again with a new token: `kind`, `email`, `role`. |
| `invitation.revoke` | invitation | `kind`, `role`; `email`, or the link's `uses`. |
| `invitation.accept` | invitation | Someone joined through it: `kind`, `role`, `email` for an email invitation, `alreadyMember` when they were in already. |

### Schema

| Action | Object | Details |
|---|---|---|
| `base.create` | base | `template` when made from a starter template. |
| `base.import` | base | Made from a template document: `tables`, `records`. |
| `base.update` | base | What changed. |
| `base.trash` | base | `name`. |
| `table.create` | table | `name`. |
| `table.rename` | table | `name`. |
| `table.reorder` | base | |
| `table.duplicate` | table | The copy, and what it was copied from. |
| `table.trash` | table | `name`. |
| `field.create`, `field.update`, `field.convert`, `field.add_option`, `field.merge_options`, `field.duplicate`, `field.trash` | field | `name`, `type`. |
| `field.convert_start`, `field.convert_cancel`, `field.convert_fail` (#79) | field | `name`, `type` (the target type); `field.convert_fail` adds `reason`. A background conversion finishes with `field.convert`. |
| `field.reorder` | table | `name` of the table. |
| `view.create`, `view.update`, `view.duplicate`, `view.trash` | view | `name`, `kind`, `personal`, `tableId`; `changed` for an update, `from` for a duplicate. |
| `view.reorder` | table | `personal`. |

### Permissions

| Action | Object | Details |
|---|---|---|
| `permission.base_role` | user | `role` in the base (`workspace` when the base role was removed), `baseId`. |
| `permission.table` | table | The table's rules per role (`table`), the number of field rules (`fields`), `baseId`. |

### Sharing

| Action | Object | Details |
|---|---|---|
| `share_link.publish` | view | `protected` (has a password), `embedOrigins`. Never the link. |
| `share_link.revoke` | view | |
| `form.publish` | view | `requireSignIn`, `responseCap`. Never the link. |
| `form.revoke` | view | |

### Records, imports and exports

| Action | Object | Details |
|---|---|---|
| `records.create`, `records.update`, `records.delete` | table | `count`. Values are in record history. A public form response has no actor. |
| `records.attachments` | table | A file was added to or removed from a record: `count`. |
| `records.import` | table | `mode`, `file`, `created`, `updated`, `deleted`, `skipped`, `createdFields`. |
| `records.export` | table | `format`, `records`, `fields`, `viewId`. |
| `comment.create` | comment | Someone commented on a record: `tableId`, `recordId`, `mentions` (how many). Never the text. |
| `comment.update` | comment | `tableId`, `recordId`, `change`: `body`, `attachment_add` or `attachment_remove`. |
| `comment.delete` | comment | `tableId`, `recordId`, `byAuthor` (false when an admin removed someone else's comment). |
| `base.export` | base | A template export: `includeRecords`, `tables`. |
| `snapshot.take` | base | A snapshot was taken: `snapshotId`, `name`, `kind` (`manual`, `daily`, `pre_restore`), `bytes`. |
| `snapshot.restore` | base | The base was restored from a snapshot: `snapshotId`, `name`, `safetySnapshotId`, `droppedShareLinks`. |
| `snapshot.fork` | base | A new base was created from a snapshot, object is the new base: `snapshotId`, `sourceBaseId`, `name`. |
| `snapshot.daily_failed` | base | The daily snapshot of the base failed, without an actor: `snapshotId`, `error`. The other bases' daily snapshots are not affected. |
| `snapshot.delete` | base | A snapshot was deleted, by a person or by the retention count: `snapshotId`, `name`, `reason`. |
| `audit.export` | workspace | The filter and the number of `events`. |

### Trash

| Action | Object | Details |
|---|---|---|
| `trash.restore` | the restored kind | `label`, except for a record. |
| `trash.purge` | the purged kind | `label`, except for a record. |

### Webhooks

See [WEBHOOKS.md](WEBHOOKS.md). Never the signing secret, and of the URL only
its `host`, since a path or query may hold a token.

| Action | Object | Details |
|---|---|---|
| `webhook.create` | webhook | `baseId`, `name`, `host`, `events`, `enabled`. |
| `webhook.update` | webhook | `baseId` and what changed: `name`, `host`, `events`, `tableId`, `enabled`, `payloadTemplate`. |
| `webhook.delete` | webhook | `baseId`, `name`, `host`. |
| `webhook.secret_rotate` | webhook | `baseId`. |
| `webhook.redeliver` | webhook | `baseId`, `deliveryId`. |
| `webhook.disable` | webhook | The server turned a webhook off, without an actor: `baseId`, `reason`. |

### Automations

| Action | Object | Details |
|---|---|---|
| `automation.create`, `automation.update`, `automation.delete` | automation | `name`, `baseId`, `trigger` (the trigger type). An update is a change of the name, trigger, conditions, actions or loop limit. |
| `automation.enable`, `automation.disable` | automation | The same. Turning an automation on with a change records both an update and an enable. |
| `automation.test` | automation | The same, and `runId`: someone started a test run from the builder. The run acts as them. |
| `automation.webhook_rotate` | automation | The same: the webhook trigger got a new URL and signing secret. Neither is recorded. |

Records written by a run are audited as `records.*`, with the automation's
owner as the actor; see [`AUTOMATIONS.md`](AUTOMATIONS.md).

### Instance administration (#77)

Recorded by the admin panel ([`ADMIN.md`](ADMIN.md)); the actor is the instance admin. These
are instance events, except the quota change, which also shows in the workspace's log.

| Action | Object | Details |
|---|---|---|
| `admin.setting_update` | setting | `key`, `from` (when it was stored before), `to`. One event per setting changed. |
| `admin.user_grant_admin`, `admin.user_revoke_admin` | user | `email`. |
| `admin.user_disable`, `admin.user_enable` | user | `email`. Disabling also ended the user's sessions and revoked their API tokens. |
| `admin.user_reset_factors` | user | `email`, and how many `totp`, `passkeys` and `recoveryCodes` were removed. |
| `admin.user_password_reset` | user | `email`: a password-reset link was mailed. Never the link. |
| `admin.workspace_quota_update` | workspace | `maxBases`, `maxAttachmentBytes` as stored (absent: inherits the default; -1: unlimited). |
| `auth.password_reset` | user | The person chose a new password with a link; their sessions ended. |

### Operations (#86)

Recorded by the admin panel's operations sections ([`OPERATIONS.md`](OPERATIONS.md)) and by
`deskdb loglevel`. Instance events. E-mail settings other than the password are changed through
`admin.setting_update` (the password is never in an event).

| Action | Object | Details |
|---|---|---|
| `admin.log_level_change` | instance | `global` (the new global level, when changed), `modules` (module to level; an empty level means the module follows the global one again), and `via` (`admin` or `cli`). |
| `admin.collation_reindex` | job | An admin started the rebuild of the indexes whose collation version changed (scorecard, "Collation versions match"). |
| `admin.job_retry`, `admin.job_discard` | job | `kind`: a failed or dead job was put back in the queue, or removed. |
| `admin.email_password_update` | setting | `cleared`: the stored SMTP password was replaced or removed. Never the password. |
| `admin.email_test` | setting | `to`, `ok` and, when it failed, `error`: the admin sent a test message. |

### Backups (#83)

Recorded by the admin panel's Backups section ([`BACKUP.md`](BACKUP.md)). Instance events. The
plain backup settings are changed through `admin.setting_update`.

| Action | Object | Details |
|---|---|---|
| `admin.backup_secret_update` | setting | `name` (`s3_access_key_id`, `s3_secret_access_key` or `passphrase`) and `cleared`. Never the value. |
| `admin.backup_run` | backup | `runId`: an admin started a backup with "Back up now". |
| `admin.backup_download` | backup | `runId` and `name`: an admin downloaded a local archive. |

### Recovery kit (M5-S03)

Recorded when the recovery kit is shown, confirmed or replaced ([`admin/backup-checklist.md`](admin/backup-checklist.md)).
Instance events. The actor is empty when the command line did it. Never the secret key, the
recovery key or the check code; the key id is a one-way identifier.

| Action | Object | Details |
|---|---|---|
| `recovery.kit_show` | recovery_kit | `keyId`, `via` (`admin` or `cli`): the kit with its keys was shown. |
| `recovery.kit_confirm` | recovery_kit | `keyId`: the admin typed the check code and so confirmed the kit is saved. |
| `recovery.key_rotate` | recovery_kit | `keyId` of the new key, `via`: a new recovery key was made; the kit is unconfirmed again. |

### Alerts (M5-S05)

Recorded by the admin panel's Alerts section ([`OPERATIONS.md`](OPERATIONS.md#alerts)). Instance events.

| Action | Object | Details |
|---|---|---|
| `admin.alert_acknowledge` | alert | `key`: an admin acknowledged an open alert. |
| `admin.alert_channels_update` | setting | `changed`: which of `email`, `webhook`, `webhookSecret`, `ntfy`, `heartbeat` and `language` were changed. Never a URL or a secret. |

### Disk-full guard (M5-S08)

Recorded when the ballast file is released ([`OPERATIONS.md`](OPERATIONS.md#disk-full)). Instance event.

| Action | Object | Details |
|---|---|---|
| `admin.ballast_release` | ballast | `freedBytes`, `via` (`admin` or `cli`): the ballast file was deleted to give a full disk room to breathe. |

Password sign-ups (registration open) record `auth.sign_up` with `method` `password` when the
person confirms their address with the mailed link, which is when the account is created.

### Reserved

These names are reserved for M3 features built in parallel. They are in the
catalogue (`internal/audit/catalogue.go`) so each feature records under an
agreed name; nothing records them yet.

| Action | Scope | For |
|---|---|---|
| `permission.field` | workspace | Granular permissions (#47): a change of one field's rules alone. Field rules are saved with their table today and recorded as `permission.table`. |

Reordering, renaming a personal view and the like are recorded too: they are
cheap, and a log with gaps is harder to trust.

## For developers

Record an event in the transaction that makes the change:

```go
err := audit.Record(ctx, tx, audit.Entry{
    WorkspaceID: &workspaceID,
    ActorID:     &actor.UserID,
    Action:      audit.WebhookCreate,
    ObjectType:  "webhook",
    ObjectID:    hook.ID.String(),
    Details:     map[string]any{"name": hook.Name, "url": hook.URL},
})
```

- Use a constant from `internal/audit/catalogue.go`. An action that is not in
  the catalogue is an error, and so is a workspace event without a
  workspace. A new action goes in the catalogue and in this page;
  `TestTheCatalogueIsDocumented` checks that every catalogued action is here.
- The request's client address and user agent are filled in from `ctx`.
- If the event cannot be written, return the error: the change is rolled
  back with it. `TestEveryCataloguedActionIsRecorded` drives every endpoint of
  the role matrix, checks its event, then makes that event's write fail and
  expects the request to fail. A new endpoint goes into `auditedBy` or
  `auditReadOnly` in `internal/integration/audit_test.go`.
- An export or other read that is audited records its event before the data
  leaves the server.
- A refused sign-in is recorded in its own transaction, and a failure to
  record it is logged rather than returned, so the answer does not change.

### Off-site backup targets (M5-S07)

Recorded by the Backups section when the list of further backup targets changes or a target is
tested ([`BACKUP.md`](BACKUP.md)). Instance events. Never a password, a key or a URL with credentials.

| Action | Object | Details |
|---|---|---|
| `admin.backup_target_create` | backup_target | `name` and `kind` (`local`, `s3`, `sftp` or `webdav`) of the new target. |
| `admin.backup_target_update` | backup_target | `name`, `kind`, `enabled` and `secretsChanged`: the names of the secret fields that were replaced or cleared. |
| `admin.backup_target_delete` | backup_target | `name` and `kind`. Archives already on the target are not touched. |
| `admin.backup_target_test` | backup_target | `kind`, `ok` and, when it failed, `step` (`connect`, `write`, `read` or `delete`). The admin pressed "Test". |
