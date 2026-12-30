# Base snapshots

A snapshot is a point-in-time copy of one base. Owners and admins of the base's workspace can take one, restore the base from one, or fork a new base from one (`snapshots.manage`, see [PERMISSIONS.md](PERMISSIONS.md); editors, commenters and viewers cannot even list them). The code is `internal/snapshots`; the archive is the base scope of the backup engine ([BACKUP.md](BACKUP.md)).

## Storage and quota

A snapshot is a base-scoped archive (a `pg_dump` of the base's schema, its rows in the `deskdb` tables, its attachment files; taking, restoring and forking need `pg_dump` and `pg_restore`, see [BACKUP.md](BACKUP.md)) written to the attachment storage under `snapshots/<workspace id>/<snapshot id>.tar.gz`: beside the attachments in the local backend's directory, or in the S3 bucket. `deskdb.base_snapshots` is the catalogue (name, kind, size, author). The bytes of ready snapshots count toward the workspace's attachment limit (`internal/quota`); a snapshot that does not fit fails with the quota message and is not kept. Whole-instance backups include the archives (they are files of the attachment directory).

With the S3 backend an archive holds the object keys of the base's attachments, not the objects (as for any backup, see BACKUP.md). A restore keeps using the live objects; a fork copies them to keys of its own in S3 after the new base exists. If an object was deleted since the snapshot, it is missing after a restore.

Kinds: `manual`, `daily` (per base, `deskdb.snapshot_settings`: on or off and how many to keep; taken at 03:15 UTC by the job `snapshots.daily`, older ones beyond the count are deleted and audited) and `pre_restore`. The count is of ready snapshots only. A base that already has a ready daily snapshot from the current UTC day is skipped, so a rerun of the job takes no second one. When one base's daily snapshot fails (over quota, for example), the failure is logged, audited as `snapshot.daily_failed` in the base's workspace and shown as a failed snapshot in its list (only the latest failed daily attempt is kept); the job itself still succeeds, so the other bases are not snapshotted again by a retry. Pre-restore snapshots are kept until someone deletes them.

Kind `safety` (M6-A02): taken by DeskDB itself before a write made with an API token, when the base has no snapshot younger than 24 hours, and before a single change of more than 1,000 records made with a token (not again within 60 seconds, nor while an earlier safety snapshot of the base is still being written). At most one safety snapshot is written at a time on the `pi` profile and two on the others; a write that finds no free place within 10 seconds is refused like one whose snapshot cannot be taken. The write waits, at most 10 seconds, until the snapshot's read point is fixed; the archive is then written in the background. A base keeps its three newest ready safety snapshots; older ones, and failed ones, are removed. When it cannot be taken, a REST write goes on with a `DeskDB-Warning` header and a write through `/mcp` is refused. See [API.md](API.md) "Change sets and undo".

Snapshots go with the base: when the trash is emptied for a base, its archives are deleted (`bases.OnPurge`).

## Jobs and progress

Taking, restoring and forking run as jobs (`snapshots.take`, `snapshots.restore`, `snapshots.fork`, one attempt each, one at a time per process). The row of `deskdb.snapshot_runs` is the progress (`state`, `phase`, `percent`, `error`, and for a restore the id of the safety snapshot, for a fork the new base). The endpoints answer `202` with the run; `GET /snapshot-runs/{id}` and `GET /bases/{id}/snapshot-runs` report it. The UI polls once a second while a run is active.

## Restore

1. A snapshot of the current state is taken (`pre_restore`, "Before restoring ..."). If that fails, nothing is restored. Restoring that snapshot undoes the restore.
2. The base is marked (`bases.restore_started_at`). From then on, any request that locks one of the base's tables (writes, schema changes, reads that take the schema lock) is refused with `409 This base is being restored from a snapshot ...`. A marker older than an hour is ignored, so a crashed job cannot block a base for good.
3. One transaction (`backup.RestoreOptions{Replace: true}`): the rows of the base that must survive are saved (share links, form links, table and field access rules, comments, webhooks), the base's tables (with fields, views and links by cascade) and pages are deleted, the old schema is dropped, and the snapshot's schema, tables, fields, views, pages (with their versions), links and records are loaded **with their original ids** (the SQL that pg_restore prints for the schema's dump runs in this transaction, see [BACKUP.md](BACKUP.md#go-api)). The saved rows go back where the table, field or view they belong to exists in the snapshot; others are dropped, so a share link whose view is gone is disabled. A failure rolls everything back.
4. In the same transaction every record gets a history entry `restore`, the marker is cleared, `snapshot.restore` is audited, and the outbox tells realtime clients to reload the base, its tables, views and pages (`permissions.changed`, `base.changed`, `page.changed`, `schema.changed`, `views.changed`).

Kept as they are: the base row (id, name, icon), members and base roles, automations (and their runs), record history, comments, webhooks, table and field access rules (those that still apply), share links (those that still apply). Replaced: tables, fields, views, pages, links between records, records, attachment files (written under their old keys). Trash entries of the base's tables, fields, views, pages and records are removed: they refer to rows that were replaced.

A table, field or view that was in the trash when the snapshot was taken comes back in the trash with a new trash entry (restore and fork alike), so it can be restored or purged; its trash period starts again. The entry names who deleted it, or, when that account is gone, whoever ran the restore.

A field conversion that runs while a snapshot is taken is not part of what a restore or fork gives back: the dump holds the conversion's half-filled column and the trigger that tracks writes for it, and the restore drops both in its transaction (it finds them through the base's `field_conversions` rows, which the archive holds but never loads), so the base has the field with its old type and values. A conversion that is running during a restore is lost with the field it converts.

A snapshot taken before an upgrade can be restored or forked after it: its manifest records the migration and the data layout it was written at, the base's rows are loaded into the current schema, and the layout steps between its layout and the build's run on that base in the restore transaction ([UPGRADING.md](UPGRADING.md#data-layout-version)). A snapshot from a newer layout (written by a newer DeskDB) is refused.

Known limit: records that were in the trash of the base before a restore lose their trash entries, since they refer to rows that were replaced.

## Fork

`POST /snapshots/{id}/fork` creates a new base in the same or another workspace in which the actor may create bases (`schema.edit`; the workspace's base quota applies). The new base gets new ids for everything: base, tables, fields, views, pages, records, attachment files. A page of the copy names the copy's own tables, fields, views, automations, pages and records. It has no explicit members or permission rules, so the roles of the new workspace apply and the workspace owners own it; shared links, form links, comments, history and webhooks are not copied, automations are copied switched off, personal views and draft pages of other people are dropped. Links between records, formulas, lookups, view and form configuration and attachments are copied.

Automations lose their secrets in the copy: secret header values and the webhook trigger's URL and signing secret are sealed for, or unique to, the source automation, so the fork loads them empty (`secrets` and `hook_token_hash` are NULL). **Set secret headers again** before turning a copied automation on (a run that reaches a secret header without a value fails the step with a message saying so), and a copied webhook trigger gets a **new URL and signing secret** when it is turned on or saved; senders must be given the new URL. The source automation keeps its URL.

### Why not the template export?

`internal/bases` already exports a base as a template and imports it with new ids. Fork does not reuse it:

- The template reads the live base, not a snapshot. Importing a snapshot would first need the snapshot's metadata in `deskdb`, which is what the restore does and which a second base cannot share (the ids are the same).
- A template leaves out attachment files, computed values, personal views and everything a later migration adds; each needs special code in the importer. Fork must copy attachments and be correct for tables that a future migration adds.
- The template importer rebuilds the DDL through the services. That is robust for a template, but it is a second implementation of every invariant (unique index names derive from field ids, formula columns from formula ids).

Instead the fork restores the snapshot's archive and renames ids in flight (`internal/backup/fork.go`): the `id` columns of the archive's `deskdb` rows and the file ids of the attachments are collected in one pass, and each record gets its new id as the rows of the base's tables load (before the `deskdb` rows that refer to records, such as links). Every occurrence of a collected id, in a column, inside JSON (formula and view configuration, attachment lists, link values), or in a name derived from it (`db_uniq_<id>`, `formula_<id>`), is replaced in the SQL of the schema's dump and in the `deskdb` metadata rows, and the schema's name is replaced in that SQL by the fork's. In the rows of the base's own tables only the `id` column and the columns of field types that hold ids (attachment, collaborator) are rewritten: text, long text and every other value column is copied **untouched**, so a cell in which someone typed a record or workspace id, or the name of the base's schema, keeps exactly what was typed. Ids of users and the workspace are not collected, so they stay (the workspace id is replaced explicitly for a fork into another workspace). It is generic: a new column or option is copied without code. The cost is that an id that is stored in a form the pass does not recognise (neither dashed nor 32 hex digits) would keep pointing at the source; none exists today, and the integration test checks formulas, unique indexes, links and files of a fork.

New ids keep the first eight bytes of the old id, which carry the UUIDv7 timestamp, so records keep their order.

## API

| Endpoint | |
|---|---|
| `GET /bases/{baseId}/snapshots` | List, newest first. |
| `POST /bases/{baseId}/snapshots` `{name}` | Take one. `202` with the run. |
| `POST /snapshots/{id}/restore` | Restore the base. `202` with the run. |
| `POST /snapshots/{id}/fork` `{workspaceId?, name?}` | Fork. `202` with the run; the new base is `resultBaseId`. |
| `DELETE /snapshots/{id}` | Delete one (not while a job uses it). |
| `GET /snapshot-runs/{id}`, `GET /bases/{baseId}/snapshot-runs` | Progress. |
| `GET/PUT /bases/{baseId}/snapshot-settings` | `{daily, retention}`. |

Audit events: `snapshot.take`, `snapshot.restore`, `snapshot.fork`, `snapshot.delete`, `snapshot.daily_failed` ([AUDIT.md](AUDIT.md)).
