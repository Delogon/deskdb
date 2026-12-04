# History and trash

DeskDB is built so that a slip is not a disaster. Most things can be undone, and deleting only moves things to the trash.

## Undo right away

In the grid, **Undo record change** and **Redo record change** (`Ctrl+Z`, `Ctrl+Shift+Z`) work on your own recent edits, even after you saved them. If something you did cannot be undone this way, look in the history or the trash below.

## History of a record

Open a record. Its **History** lists every change, newest first:

- who changed it, when, and how: normally in the app, or **via the API**, **via an import**, **via an automation** or **via a form**;
- which fields changed, with the value **Before** and **After**;
- created, deleted and restored events, linked and unlinked records, and comments.

Choose **Show older changes** to see more. If a value was changed by mistake, the history shows the old value, and you can type it back.

History is kept forever unless your administrator set a limit (`DESKDB_HISTORY_RETENTION`). The history of a record in the trash stays with it.

For who did what in a whole workspace, owners and admins have the **Audit log**: filter by person, kind of action and date, and **Export CSV**. See [Audit log](../AUDIT.md).

## Trash

When you delete a base, a table, a field, a view or a record, DeskDB moves it to the trash. Nothing is gone yet. The trash button in the header opens the trash of the workspace. The **Base overview** shows the trash of one base.

For each item you can:

- **Restore**: put it back, with its records and history. Editors, admins and owners may do this.
- **Delete permanently**: remove it for good. Only admins and owners may do this. It cannot be undone.

Good to know:

- A trashed field is hidden from the views, but its data is kept until you delete it permanently. Restoring brings the data back.
- Records you delete in the grid go to the trash too (**Records moved to trash**).
- Permanently deleting a base also removes its [snapshots](snapshots.md).
- The trash is not a backup. For a copy of a whole base at a point in time, take a [snapshot](snapshots.md). For the whole instance, your administrator runs [backups](../BACKUP.md).
