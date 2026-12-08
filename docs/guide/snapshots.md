# Snapshots

A snapshot is a copy of one base at one moment: its tables, fields, views, records and attachment files. You can go back to it later, or make a new base from it. Owners and admins of the workspace can use snapshots.

Take one before you do something big: an import, a type change of a field with many values, a clean-up. It is also good practice before inviting many people to edit.

## Take a snapshot

On the **Base overview** open **Base actions** and choose **Snapshots**, give the snapshot a name, and choose **Take snapshot**. It runs in the background and shows its progress. When it is ready, it appears in the list with its **Size**, the person who made it (**By**) and its kind:

- **Manual**: you made it.
- **Daily**: made automatically.
- **Before a restore**: made by DeskDB just before a restore, as a safety net.

## Daily snapshots

Under **Automatic snapshots** turn on **Take a snapshot every day** and choose how many **Daily snapshots to keep**. DeskDB deletes older daily snapshots by itself. Manual snapshots and snapshots before a restore are never deleted automatically.

## Restore a base

Choose **Restore** on a snapshot, then **Restore the base**. Be careful: this replaces the tables, fields, views and records of the base with those of the snapshot. Changes made after the snapshot are lost.

What DeskDB does to keep you safe:

1. It first takes a snapshot of the current state, kind **Before a restore**. The message **The state before the restore was saved as "…"** names it. Restore that snapshot to undo the restore. If this safety snapshot fails, nothing is restored.
2. While the restore runs, the base refuses edits.
3. If something goes wrong, nothing changes.

Kept as they are: the base name and icon, its members and roles, automations, record history, comments, webhooks and, where they still apply, permission rules and shared links. A shared link whose view is gone is switched off.

## Fork: a new base from a snapshot

Choose **Fork**, then the **Name of the new base** and the **Workspace**, and **Create base**. You get a new, separate base. Your old base is untouched. Use it to try something risky, or to start a new project from an old state.

The new base has no explicit members, so the roles of its workspace apply. Published links, comments, history and webhooks are not copied. Automations are copied but switched off. Check them before you turn them on.

## Delete a snapshot

**Delete** removes a snapshot for good. This does not touch the base.

## Space

Snapshots use the workspace's storage quota, like attachments. If there is no room, taking one fails with a message and nothing is kept. Delete old snapshots to free space. Ask an administrator if the limit is too low. See [Quotas](../ADMIN.md#workspaces-and-quotas).

## Snapshots are not backups of the server

They live in the same storage as your attachments, and your administrator's [backups](../BACKUP.md) include them. They protect against mistakes in a base. They do not replace backups against a lost server. For technical details see [Base snapshots](../SNAPSHOTS.md).
