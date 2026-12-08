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

## Undo a change

A change is everything one request wrote: an import, a bulk edit, a bulk delete, or what an agent with an access token did in one call. In a record's **History**, an entry that is part of a change of several records says **Part of a change of N records**. Choose it to open the change: who made it, when, how many records, and what each record looked like before and after.

If you may, choose **Undo this change**. Created records go to the trash, deleted records come back with their links, and changed values get their old value back.

- DeskDB only puts back a value that nobody changed since. A record that was edited afterwards is left as it is and listed with the reason. When that happens nothing is undone, and **Undo the rest** undoes the other records.
- You undo your own changes. Admins and owners undo any change in the workspace, also what an automation did. A change made with an access token is undone by that token, or by an admin.
- Undoing an undo does the change again.
- An undo of more than 5,000 records runs in the background; the page updates until it is done.
- When the history is older than your administrator's retention, or a record was deleted for good from the trash, that record cannot be put back.

Before an access token makes its first change to a base in a day, and before a change of more than 1,000 records, DeskDB takes a **Safety copy before a bulk change** in the base's snapshots, so even a change that cannot be undone can be recovered. See [Snapshots](../SNAPSHOTS.md).

## Trash

When you delete a base, a table, a field, a view or a record, DeskDB moves it to the trash. Nothing is gone yet. **Trash** in the header's **Workspace menu** opens the trash of the workspace. The **Base overview** shows the trash of one base.

For each item you can:

- **Restore**: put it back, with its records and history. Editors, admins and owners may do this.
- **Delete permanently**: remove it for good. Only admins and owners may do this. It cannot be undone.

Good to know:

- A trashed field is hidden from the views, but its data is kept until you delete it permanently. Restoring brings the data back.
- Records you delete in the grid go to the trash too (**Records moved to trash**).
- Permanently deleting a base also removes its [snapshots](snapshots.md).
- The trash is not a backup. For a copy of a whole base at a point in time, take a [snapshot](snapshots.md). For the whole instance, your administrator runs [backups](../BACKUP.md).
