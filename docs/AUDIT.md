# Audit log

Status: milestone M3, issue #52. The audit log is an append-only record of
who did what to the security-relevant parts of deskdb: sign-ins, members,
schema, sharing, exports, deletions and tokens. Record history
([`ARCHITECTURE.md`](ARCHITECTURE.md) §5) keeps the values of individual
record writes; the audit log keeps that a write happened.

## Reading it

Owners and admins of a workspace read its log (`audit.read`, see
[`PERMISSIONS.md`](PERMISSIONS.md)) with **Audit log** in the header's workspace menu,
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
| `api_token.create` | api_token | `name`, `kind`, `grants` (per workspace: `workspaceId`, `baseIds` when limited, `capabilities`), `expiresAt`. Never the secret. |
| `api_token.revoke` | api_token | `name`, `grants`. |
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
| `workspace.time_zone_update` | workspace | `from`, `to`: the IANA time zone the workspace's days begin and end in. |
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
| `trash.restore` | the restored kind | `label`, except for a record and for what only one person sees, such as a draft page. |
| `trash.purge` | the purged kind | `label`, with the same exceptions. |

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

<!-- M7-D01 -->

### Table health (M7-D01)

Recorded when a person with the schema right acts on the table health view of a base ([`guide/table-health.md`](guide/table-health.md)). Workspace events. The details name a kind of finding and fields, never a value.

| Action | Object | Details |
|---|---|---|
| `table.health.applied` | table | `baseId`, `kind` (such as `index.missing`), `action` (what the click did), `fieldIds`: the action of a finding was applied. |
| `table.health.dismissed` | table | `baseId`, `kind`, `severity`: a finding kind was dismissed for the table. It shows again when its severity rises. For a [suggestion](guide/suggestions.md), `baseId`, `kind`, `how` (`later`, `never`, `restore`) and `fieldIds`: hidden for a while or for good, or shown again. |
| `table.health.job_cancel` | base | `jobId`, `kind` (such as `index.build`), `tableId` when the job belongs to a table: a person asked a running heavy job to stop. |
| `admin.heavy_job_cancel` | job | `kind`, `baseId` and `tableId` when the job has them: an instance administrator asked a running heavy job to stop from the admin area. Instance event. |

<!-- M7-D02 -->

Automatic indexes ([`guide/automatic-indexes.md`](guide/automatic-indexes.md)). Workspace events; the actor is empty when DeskDB did it by itself.

| Action | Object | Details |
|---|---|---|
| `index.managed.created` | table | `index` (the generated name, never a label), `kind`, `fieldIds`, `reason` (the view or the queries it serves), `bytes`, `by` (`system` or `member`): an index was built. |
| `index.managed.dropped` | table | `index`, `kind`, `fieldIds`, `why` (requested, unused for 30 days, field changed, a person), `bytes`, `by`: an index DeskDB had built was dropped. |
| `index.auto.updated` | base | `enabled` (`true`, `false`, or `null` for the instance setting): the switch for automatic indexes of one base was changed. |

<!-- M7-D03 -->

### Record history partitions (M7-D03)

Recorded by the daily history retention when it drops whole partitions of the record history
([`OPERATIONS.md`](OPERATIONS.md#partitions)). Instance event, written in the transaction that drops them.

| Action | Object | Details |
|---|---|---|
| `history.partitions.dropped` | record_history | `cutoff` (entries before it are past the retention), `partitions` (each with `name`, `from`, `to` and `entries`), `entries` (their sum). Never a value of an entry. |

<!-- M7-D05 -->

<!-- M7-D06 -->

### PostgreSQL extensions (M7-D06)

Recorded by the maintenance process (no actor: the system) when it creates or updates pgvector
([`OPERATIONS.md`](OPERATIONS.md), "PostgreSQL extensions"). Instance events.

| Action | Object | Details |
|---|---|---|
| `extension.created` | extension | `name`, `version`, `schema`: the extension was created in `deskdb_ext` because it was available and the setting `extensions.vector` is `auto`. |
| `extension.updated` | extension | `name`, `from`, `version`: `ALTER EXTENSION ... UPDATE` after the server's files became newer. |

<!-- M7-D07 -->

<!-- M7-D08 -->

### Large tables (M7-D08)

Recorded for the settings and jobs of large-table mode ([`guide/large-tables.md`](guide/large-tables.md)). Workspace events. Never a value of a record.

| Action | Object | Details |
|---|---|---|
| `table.history_keep.set` | table | `baseId`, `days` (`null` when the table follows the instance's retention again): the number of days a table keeps its change history was set. Undo and the record history end where the history ends. |
| `records.bulk.started` | table | `baseId`, `kind` (`update` or `delete`), `fieldIds` (of an edit), `records` (how many match, at most the cap), `changeId`: an edit or delete of every record matching a filter was queued. It runs in batches under that one change set. |
| `records.bulk.finished` | table | `baseId`, `kind`, `state` (`done`, `failed` or `cancelled`), `records` (changed), `changeId`: the job ended. The records it changed stay one change that can be undone. |

### Time series tables (M7-D07)

Recorded next to `table.create` when the new table is a time series
([`guide/time-series-tables.md`](guide/time-series-tables.md)).

| Action | Object | Details |
|---|---|---|
| `table.storage.created` | table | `kind`, `timeFieldId`, `seriesFieldIds`, `partitionWidth`, `historyPerRecord`, `dedupe`: a time series table was created. |

<!-- M7-D12 -->

### Search by meaning (M7-D12)

Recorded when a field is made searchable by meaning or stops being so, and when the vectors of a field are
complete ([`guide/search-by-meaning.md`](guide/search-by-meaning.md)). Workspace events. Never a value of the
field: only ids, the model, counts and the reason.

| Action | Object | Details |
|---|---|---|
| `embedding.enabled` | field | `tableId`, `model`, `dimensions`, `personal` (the field is personal data and the extra confirmation was given), `modelChange` (the field is embedded again with the instance's new model). |
| `embedding.disabled` | field | `tableId`, `model`, `reason` (`switched off`, `field deleted`, `field type changed`, `personal data`), `by` (`member` or `system`). |
| `embedding.backfill.finished` | field | `tableId`, `model`, `records`, `vectors`, `characters`, `tokens` (estimated from the characters), `cost` (US dollars, where the model's price is known), `modelChange`. Recorded by the system. |

<!-- M7-D13 -->

<!-- M7-D14 -->

### Retention and summary tables (M7-D14)

Retention removes old partitions of a time series table for good, and a summary table keeps per-bucket values
of one ([`guide/retention-and-summaries.md`](guide/retention-and-summaries.md)). Workspace events; never a value of a record.

| Action | Object | Details |
|---|---|---|
| `table.retention.set` | table | `baseId`, `days` (`null`: keep forever), `previousDays`, `estimatedRecords` and `from`, `to` (what the first run removes, estimated): a person set or changed the retention of a time series after typing its name. |
| `table.retention.dropped` | table | `baseId`, `days`, `cutoff`, `records` (counted before the drop), `from`, `to`, `partitions` (their names). Recorded by the system in the transaction that drops the partitions, before the drop: the drop only happens together with this entry. |
| `table.summary.created` | table | `baseId`, `sourceId`, `bucket`, `series` (field ids), `values` (field ids and aggregates): a summary table was defined. |
| `table.summary.deleted` | table | `baseId`, `sourceId`: a summary table was deleted (moved to the trash). |

<!-- M7-D15 -->

### Table conversion (M7-D15)

| Action | Object | Details |
|---|---|---|
| `table.conversion.started` | table | `conversionId`, `direction` (`to_time_series` or `to_standard`), `timeFieldId`, `width`, `seriesFieldIds`, `records`. Recorded when a person confirms by typing the table's name. |
| `table.converted` | table | `conversionId`, `direction`, `records`, `oldPhysical` and `newPhysical` (storage names), `timeFieldId`, `width`, `rekeyed` (counts of comments, notifications, history entries and trash entries given the new record ids). Recorded by the job in the swap; the actor is the person who started it. The mapping of old to new ids is not recorded. |
| `table.conversion.cancelled` | table | `conversionId`, `direction`, `phase`, `copied`, and `reason` when the job ended it (a failed step, a verification that did not match, an interrupted job). Recorded with the person who cancelled, or by the system. |

<!-- M6-A01 -->

<!-- M6-A02 -->

### Change sets (M6-A02)

| Action | Object | Details |
|---|---|---|
| `changes.undo` | base | `changeId` (the change that was reversed), `undoId` (the undo, itself a change), `undone` (records), `conflicts` (records left as they were). The records the undo wrote have their own `records.*` events. |


<!-- M6-A03 -->

<!-- M6-A05 -->

### AI provider (M6)

The provider's endpoint, models, budget and redaction switch are instance settings and are recorded as
`admin.setting_update` (the API key is not a setting). See [`AI.md`](AI.md).

| Action | Object | Details |
|---|---|---|
| `admin.ai_key_update` | setting | `cleared`: the stored API key was replaced or removed. Never the key. |
| `workspace.ai_update` | workspace | `enabled` (the new state) and `changed`: an owner turned AI features on or off for the workspace. |
| `workspace.ai_budget_update` | workspace | `from` and `to`: the workspace's own monthly token budget (0: none, the instance's applies). |

<!-- M6-A08 -->

<!-- M6-A09 -->

<!-- M6-A10 -->

<!-- M6-A13 -->

### OAuth apps (M6-A13)

Recorded by the OAuth authorization server ([`OAUTH.md`](OAUTH.md)). Instance events. A token or a
code is never recorded, only what was decided about it. Ending reasons are `disconnected` (the
person), `client_blocked` (an admin), `revoked_by_app`, `expired`, `token_revoked` (the person's
access ended: account disabled, membership removed, token revoked), `oauth_off`, `code_replay` and
`refresh_replay`.

| Action | Object | Details |
|---|---|---|
| `oauth.client_register` | oauth_client | `registration` (`metadata` or `dynamic`), `name`, and `metadataHost` (the host of the client's metadata document) or `redirectHosts`: an app became known to the instance. |
| `oauth.client_block` | oauth_client | `name`, `registration`, `connectionsEnded`: an admin removed an app; it can no longer connect. |
| `oauth.connection_approve` | oauth_client | `client`, `registration`, `redirectHost`, `grants`, `expiresInDays`: the person allowed an app access. |
| `oauth.connection_deny` | oauth_client | `client`, `registration`, `redirectHost`: the person declined. |
| `oauth.connection_refresh` | oauth_connection | `first`: the app used its refresh token for the first time (later refreshes are not recorded). |
| `oauth.connection_revoke` | oauth_connection | `client`, `reason`, `user`: a connection ended and its tokens were revoked. The actor is the person or admin who ended it, none for the server. |
| `oauth.replay_detected` | oauth_client or oauth_connection | `kind` (`authorization_code` or `refresh_token`), `connectionEnded`: a used code or an old refresh token came back. The connection it belongs to is ended. |

<!-- M6-A14 -->

<!-- M6-A15 -->

### Read-only SQL for agents (M6-A15)

See [`SQL.md`](SQL.md). Both entries are in the workspace's log; a statement also carries the token id and `via`
like every other call made with a token.

| Action | Object | Details |
|---|---|---|
| `base.sql_access_update` | base | `enabled`: a workspace owner opened the base to read-only SQL for agents, or closed it. Recorded only when the state changes. |
| `sql.statement` | base | `statement` (the agent's text, cut at 2,000 characters), `baseId`, `rows` (rows returned), `durationMs`, `outcome` (`ok`, `truncated`, `error`, `timeout` or `busy`) and, for a statement PostgreSQL refused, `sqlstate`. Every statement that got as far as running is recorded, refused or not; a statement that cannot be recorded is not answered. The text is the agent's own and may hold values it searched for. |

<!-- M6-A16 -->

<!-- M6-A19 -->

### Personal data (M6-A19)

See [`PERMISSIONS.md`](PERMISSIONS.md), "Personal data". No entry holds a value of a field, old or new: details name
fields, tables, members and counts only.

| Action | Object | Details |
|---|---|---|
| `personal.flag_set` | field or table | `name`, `baseId`, and for a field `tableId`: it was marked as personal data. `hiddenFrom` counts the members who stopped seeing it. |
| `personal.flag_remove` | field or table | `name`, `baseId`: the mark was taken off. |
| `personal.not_personal_set` | field | `name`, `baseId`: an owner or admin marked a computed field that reads personal data as "not personal data" on purpose. |
| `personal.not_personal_clear` | field | `name`, `baseId`: the field follows what it reads again. |
| `personal.permission_give` | user | `baseId` when it is a base setting (else the whole workspace): the member may see personal data. |
| `personal.permission_take` | user | `baseId` as above: the member may no longer see personal data. |
| `personal.export` | base or table | `kind` (`export`, `template`), `fields`: someone with the permission exported or made a template that holds personal fields. |
| `personal.payload_set` | automation or webhook | `include` (the new state): the payloads of the automation or webhook carry personal fields, or no longer do. |


<!-- M6-A20 -->

| Action | Object | Details |
|---|---|---|
| `personal.handling_set` | field | `name`, `baseId`, `tableId`, `handling` (`hidden`, `masked`, `pseudonym`): what members without the permission get of the personal field changed. No value. |

<!-- M6-A21 -->

| `workspace.ai_personal_update` | workspace | `enabled` (the new state), `host` (the provider's host), `local` (whether it is on a private network); `reason` is `provider_changed` when the switch went off because the instance's provider changed. An owner allowed or stopped personal data going to the AI provider. |

<!-- PC01 -->

### PostgreSQL logins

What the maintenance process does to PostgreSQL logins by itself ([INSTALL.md](INSTALL.md#roles-for-postgres-connections)). No entry holds a password or its verifier.

| Action | Object | Details |
|---|---|---|
| `pg_login.disable` | PostgreSQL login | `role`, `kind` (`read`, `app`), `reason` (`check_failed`, `owner_inactive`), `findings`: the check found the role with more or less than its design, or its owner's account closed, and switched it off. |
| `pg_login.recreate` | PostgreSQL login | `role`, `kind`: the role was missing, as after a restore, and was made again, disabled and without a password. |

<!-- PC03 -->

Read connections to a base ([POSTGRES.md](POSTGRES.md#read-connections)). These entries are in the workspace's log. No entry holds a password. What a program reads over a connection is not recorded.

| Action | Object | Details |
|---|---|---|
| `pg_connection.create` | read connection | `name`, `baseId`, `userId` (whose it is), `personalData` and, when it has one, `expiresAt`: a member made a read connection to a base. |
| `pg_connection.rotate` | read connection | as above: the member set a new password. The old one stopped working. |
| `pg_connection.revoke` | read connection | as above: the member or a workspace owner revoked it. |
| `pg_connection.disable` | read connection | `name`, `baseId`, `userId`, `reason` (`no_access`, `two_factor`, `owner_inactive`, `expired`): DeskDB switched it off, because the member may not read the base any more or its time is over. |

<!-- PC04 -->

### App databases

What an instance admin does to [app databases](POSTGRES.md#app-databases). The object is the app database; `name` and `database` are in the details.

| Action | Object | Details |
|---|---|---|
| `app_database.create` | app database | `sizeLimitBytes`, `connectionLimit`. |
| `app_database.rotate` | app database | A new password. |
| `app_database.update` | app database | The note changed. |
| `app_database.limit_change` | app database | The new `sizeLimitBytes` or `connectionLimit`. |
| `app_database.disable` | app database | Switched off, to be deleted after seven days. |
| `app_database.restore` | app database | Kept after all, or its login switched on again. |
| `app_database.drop` | app database | The drop was asked for. `finalBackup`: whether a last backup is made first. No actor: the seven days were over. A second entry with `finalBackup` false says that an admin later gave up the last backup of a drop that waited for it. |
| `app_database.restore_backup` | app database | Its content is to be replaced from a backup: `backupId`, `archive`. |
| `app_database.start_empty` | app database | A missing database was given up, and an empty one is made. |

<!-- M8-P01 -->

### Pages

Pages of a base ([PAGES.md](PAGES.md)). No entry holds the text of a block.

| Action | Object | Details |
|---|---|---|
| `page.create` | page | The name of a draft is left out of this event and the ones below: only its creator sees a draft. `name`, `baseId`, `access`, `blocks` (how many). |
| `page.update` | page | `name`, `baseId`, `changed` (`name`, `icon`, `document`), `version`; also for an undo. For a new order of a base's pages the object is the base, with `changed` (`order`) and `pages` (how many). |
| `page.delete` | page | `name`, `baseId`: moved to the trash. Restoring it from there is `trash.restore`, deleting it for good `trash.purge`. |
| `page.restore` | page | `name`, `baseId`, `restored` (the version put back), `version` (the new one). |
| `page.access_update` | page | `name`, `baseId`, `from`, `to` (`base`, `draft`, or `roles:` and the roles). |

<!-- M8-P04 -->

| Action | Object | Details |
|---|---|---|
| `page.button_press` | page | `name`, `baseId`, `blockId`, `action` (`run_automation`), `automationId`, `runId`: somebody pressed a button. No record and no values. |

<!-- M8-P11 -->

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

## Tamper evidence (M5-S13)

Every audit row is chained to the one before it, so that a row that is changed, removed or moved is
found, and the first such row is named. This is *evidence*, not prevention: someone with the owner
role of the database (or its superuser) can still change rows, but not without a check failing, unless
they also rewrite every later row, the anchors and the copies of the anchors kept elsewhere (see
"What it does not do").

### The chain

`deskdb.audit_events` has three more columns: `seq`, `prev_hash` and `hash`. `seq` is the position in the
chain: 1, 2, 3 and so on, without gaps, in the order the rows committed (it is not the `id`, which can have
gaps from rolled-back changes). A row is chained when its transaction commits, by a deferred constraint
trigger, under one advisory lock that is held for the commit only; concurrent writers therefore queue
briefly at commit and never fork the chain, and the lock is never held while a change still takes row locks,
so audit writes cannot cause deadlocks. Whatever a client writes into the three columns is ignored.

**Canonical encoding (version 1)** of the hash, so that an outside verifier can reproduce it:

```
hash = SHA-256( "deskdb-audit-v1"            # 15 ASCII bytes
              || prev_hash                   # 32 bytes; 32 zero bytes for seq 1
              || F(seq) || F(id) || F(created_at) || F(workspace_id) || F(actor_id)
              || F(action) || F(object_type) || F(object_id) || F(ip) || F(user_agent) || F(details) )
```

`F(v)` is one byte `0x00` when `v` is NULL; otherwise `0x01`, the length of the value's UTF-8 bytes as an
unsigned 64-bit big-endian integer, and the bytes. The values are text: `seq` and `id` in decimal;
`created_at` as the whole number of microseconds since 1970-01-01 00:00:00 UTC in decimal; the two uuids in
lower-case hyphenated form (NULL when empty); `details` as PostgreSQL's text form of the jsonb value
(`details::text`: keys sorted by length then bytes, `": "` and `", "` separators); the rest as stored.
`prev_hash` of a row is the `hash` of the row with the previous `seq`. The reference implementation is
`auditchain.RowHash` in Go and `deskdb.audit_row_hash` in SQL (migration 0051); both are tested against each other.

### Anchors

Once a day (job `audit.anchor`, schedule `audit-anchor`, 00:10 UTC) the head of the chain is written to
`deskdb.audit_anchors`: `head_seq`, `head_hash`, `row_count` (rows stored at the time) and the time. The
same anchor goes to the alert channels that leave the server (the webhook and the push URL, when set up) as
an info notice with the key `audit.anchor`: it is not an alarm, shows no banner and sends no e-mail. Every
backup manifest also carries the head at the time of the backup (`auditAnchor`: `headSeq`, `headHash`,
`rows`, `at`), for instance and base archives alike. Keep some of these outside the server: the check
compares the log with the anchors it finds in the database, and a copy kept elsewhere is what an attacker
with database access cannot also rewrite. `deskdb audit verify --anchor SEQ:HASH` compares the log with a head you noted from a
manifest or a message.

Anchors and pruning markers have nullable `signature` and `signature_alg` columns. Since M5-S15 the server
installs the instance's hybrid signer (`Chain.SetSigner`, `internal/pqsign`): new anchors and pruning markers
are signed with Ed25519 and ML-DSA-65 together (`signature_alg` is `ed25519+ml-dsa-65`, the signature a JSON
document with a version, the key id and one part per algorithm), the daily job signs the ones that are still
unsigned, and `deskdb audit verify` checks every signature: both algorithms must verify, so rewriting an
anchor takes both private keys, which are sealed with the secret key. Anchors made before the upgrade are
signed at the next run, which proves nothing about their past; the copies kept elsewhere do.

### Checking it

- `deskdb audit verify [--json] [--anchor SEQ:HASH]` (reads the database; exit status 1 when broken).
- `POST /api/v1/admin/audit/verify` (instance admins) and `POST /api/v1/workspaces/{id}/audit/verify`
  (`audit.read`), and the **Check integrity** button of the audit log in the web app. The chain covers the
  whole instance; the answer names a row by `seq` and `id` and shows none of its content. A check reads the whole
  log, so the workspace route reuses one result for ten minutes, whoever asks, and shows the counts and the head
  (`rowsChecked`, `headSeq`, `headHash`, ...) to instance admins only. The admin button and the command always scan.

The answer is `ok`, `pending` or `broken`. `broken` names the first broken row (`seq`, `id`) and a `code`:

| Code | Meaning |
|---|---|
| `content_changed` | The row's content does not match its hash: it was updated. |
| `link_broken` | The row's `prev_hash` is not the hash of the row before it: rows were swapped, reordered or replaced. |
| `gap` | Rows between this one and the one before were deleted (this is the first row after the hole). |
| `start_missing` | The oldest rows are gone and no pruning marker explains it. |
| `hash_missing` | A row lost its hash although newer rows have one. |
| `anchor_mismatch` | The row at an anchor's position is not the row the anchor recorded. |
| `tail_missing` | The newest rows an anchor recorded are gone (`seq` is the first missing position). |
| `bad_signature`, `marker_mismatch` | A signature is invalid; a pruning marker does not match the row or anchor it stands for. |

Updates, deletes in the middle and reorders are found from the rows alone. Deleting the *newest* rows leaves a
shorter, valid chain, so only an anchor (or a manifest, or a note) can reveal it.

### Existing rows (backfill)

An install upgraded from M4 has rows without a chain. Migration 0051 chains the first 10,000 right away; the job
`audit.backfill` (queued at start when rows are left, and checked every six hours) chains the rest in batches,
oldest `id` first, under the same lock. While rows wait, new events wait behind them (they are chained in `id`
order, after the old ones), so the chain is valid once the backfill finishes. The check treats it as
`pending`: valid as far as it is chained, with the number of rows still waiting; a row that lost its hash after
newer rows got theirs is `hash_missing`. The backfill trusts the old rows as they are: it cannot show they were
not changed before the upgrade. Measured: about 0.16 ms per row (100,000 rows in 16 s) and 0.2 s to check them.

### Retention and the pruning marker

Retention (`DESKDB_AUDIT_RETENTION`, above) removes the oldest rows of the chain, and only a run of them from its
start, up to the first row that is still within the retention, and never the newest row. It does so with
`deskdb.audit_prune(cutoff, batch)`, which in the same transaction writes a row to `deskdb.audit_prunes`: the
position and the **hash of the last pruned row**, the number of rows and the cutoff. The oldest row left has that hash as its
`prev_hash`, so the chain verifies from the marker on; anchors older than the marker are matched against it.

The runtime role cannot delete audit rows, and since migration 0054 it cannot call `deskdb.audit_prune` either: the
function is the owner's. The retention job (`audit.prune`) therefore runs in `deskdb maintain`, the process that holds
`DESKDB_OWNER_DATABASE_URL` (compose runs it in the `deskdb-maintain` container, the all-in-one image and the systemd
units start it next to the server; see [`OPERATIONS.md`](OPERATIONS.md#the-maintenance-process)). `deskdb serve` has no
owner URL in any shipped setup, refuses to start with one, and leaves the job queued for the maintenance process. The
function refuses a cutoff less than 23 hours old (the shortest retention is 24 hours) and always leaves a marker.
Without the three database roles (a single-role setup, see [`INSTALL.md`](INSTALL.md)) nothing can be revoked, and
the server runs the job itself on its own connection. With the roles but no maintenance process running, nothing is
pruned and the scorecard row "The database role has least privilege" warns.

The integrity check compares every marker with the configured retention: a marker whose cutoff is later than
`pruned_at` minus the retention (and any marker at all while the retention is `0`) is reported as `marker_mismatch`
("removed by hand"). Raising the retention or turning it off after events were pruned makes the older markers
show up this way; that is the intended answer to "the log was cut shorter than the setting says".

### Privileges

`deskdb_app` has `INSERT` and `SELECT` on `audit_events` (no `UPDATE`, `DELETE`, `TRUNCATE`) and only `SELECT` on
`audit_anchors` and `audit_prunes`; those two are written by the `SECURITY DEFINER` functions `audit_anchor_now`,
`audit_prune` and `audit_set_signature`. The last two are executable by the owner only (migration 0054): the retention
job and the daily anchor with its signatures (`audit.anchor`) run in `deskdb maintain` on the owner connection, so a
leaked runtime role can neither remove history nor put a bad signature on an unsigned anchor. The runtime role also
only reads `deskdb.signing_keys`: the instance's signing key is created through the owner connection (by `deskdb
maintain` at its start, or by `deskdb kit` and `deskdb backup`, which connect as the owner), because
archive trust is decided by that table. Until the key exists, `serve` starts, says so, and writes backups unsigned;
it reads the key when it first signs after that, without a restart.
`deskdb.sync_audit_grants()`, called by `sync_roles()`, keeps the grants after every migration and restore. Without the roles (a single-role setup) these grants cannot apply, and the
scorecard says so.

### What it does not do

Someone who can run SQL as the owner or a superuser can rebuild the whole chain after changing a row, and rewrite
the anchors table; that is found only by an anchor that is kept elsewhere (a manifest copy, a webhook receiver), or
once anchors are signed (M5-S15). A change made before the backfill is not found. The check reads the whole log:
run it off peak on very large logs (one check runs at a time). Rows whose `created_at` is older than their
neighbours (a clock set back) delay pruning until the rows in front of them age out.

### Job kinds

`audit.backfill` (schedule `audit-backfill`, every six hours) and `audit.anchor` (schedule `audit-anchor`, daily).
`audit.prune` is described under Retention. Backups classify `audit_anchors` and `audit_prunes` as instance-only tables.
