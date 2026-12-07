# Converting a table

A standard table can become a [time series](time-series-tables.md), and a time series can become a standard table again. **Convert table** in the table's menu does it, for an administrator of the workspace (an API token needs the schema, delete and manage capabilities), and only while no rule or personal data handling hides anything of the base from them. DeskDB never converts a table by itself: [Table health](table-health.md) only proposes it.

## When to convert

Convert a table to a time series when it keeps readings: many new records over time, almost never changed afterwards, and lists that filter or sort by their time. Table health proposes it when a table is large (or will be within 90 days at its growth), has a date and time field that every record fills, at least 95 percent of its changes are new records, and most of its lists filter or sort by that field.

Convert a time series back when you need what it cannot do: links to its records, lookups, unique fields, or changing a record's time.

## What the dialog shows first

Before anything happens, the dialog checks the table and lists:

- **What must change first.** A time series has no link, lookup, rollup or auto number fields and no unique fields, and no other table may link to its records. Every record needs a time between 1970 and the future window, also the records in the trash. Search by meaning must be off. Fields in the trash count too: empty them from the trash. A standard table has no reference fields, and a time series with [summary tables](retention-and-summaries.md) (also in the trash) is not converted back.
- **What changes.** Under the list, in words, as described below.
- **What it needs.** The records, the span of their times and how many partitions that makes (one per day, week, month or year; the dialog proposes a width), the disk space it needs next to what is free, and how long it takes.

You choose the time field, the partition width, optionally the series fields (what a record is a reading of, such as a device), and whether every change of a record is kept in its history. To start, type the table's name.

## What changes

To a time series:

- **Every record gets a new id**, made from its time. Comments, files, the record history, the trash and undo move with the records. Ids kept outside DeskDB (bookmarks, ids in other systems, API scripts) stop working. Webhook deliveries and automation runs still waiting from changes made just before the conversion name the old ids: such a run may find no record and fail, and a webhook receiver gets ids that no longer exist.
- The time of a record can no longer be changed, and the time field is required.
- Counts are estimates, as in a [large table](large-tables.md). Sorting by the time is fast.
- From then on, changes of single records are not kept in their history unless you chose so. The history so far stays.
- The indexes DeskDB built for the table are built again for the new one.

Back to a standard table, the records keep their ids, and the limits above are lifted. A large table runs in large-table mode.

## How long it takes

The job copies the records in chunks of 10,000. On the machine the scale rig runs on (4 cores, shared) it copied a million records in about 22 seconds, plus a safety snapshot of the base first. A Raspberry Pi has not been measured yet: expect it to take several times longer. The dialog says how long it expects.

While it runs, the table can be read but not changed: a change is refused with the progress of the job. The dialog and Table health show the progress. You can cancel until the old table is replaced; then nothing has changed. If the server stops, the job goes on from its last chunk when it is back. If the disk fills up, the job pauses and goes on when there is room.

## Undo

Changes made before the conversion can still be undone after it: they find the records by their new ids. Undoing a change of a record's time is refused in a time series, with the reason.

## The safety snapshot

Before the copy, DeskDB takes a [snapshot](snapshots.md) of the base. Restoring it brings back the table as it was before the conversion. A restore of a snapshot taken during a conversion brings back the table unblocked and without the half-made copy.
