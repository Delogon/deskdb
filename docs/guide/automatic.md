# What DeskDB does by itself

DeskDB looks after big tables without being asked. This page lists everything it does on its own, where you see it, how to turn it off, and, at the end, the things it never does without a click from a person. Nothing here needs knowledge of databases.

Everything in the first list is also in the audit log or in [Table health](table-health.md), so none of it happens unseen.

## The list

| What DeskDB does | Where you see it | How to turn it off |
| --- | --- | --- |
| **Builds indexes** for the sorts, filters and searches your views use, and drops the ones nobody uses for 30 days. | Table health, and the audit events `index.managed.created` and `index.managed.dropped`. | `storage.auto_index` for the instance, or `PUT /api/v1/bases/{baseId}/auto-index` for one base. Proposals then wait for a click. |
| **Switches a large table to large-table mode**: counts become estimates ("about 2.1 million"), lists page by keyset, groups are bounded, and search matches whole words and word beginnings through a full-text index. | The finding **Large table** in Table health, and the word "about" in front of a count. | The mode follows the size and has no switch. Raise **storage.large_rows** to move the line. The full-text indexes are built only while automatic indexes are on. |
| **Partitions its history.** The record history is split into one partition per month, and a time series table into one per day, week, month or year. New partitions are made ahead of the data. | [Operations](../OPERATIONS.md#partitions) and the finding `partitions.lock_budget` in Table health. | It cannot be switched off. `history.partition_width` sets the width of the history, and `storage.max_partitions` caps one table. |
| **Keeps summaries current.** A summary table is recomputed for every range that new, changed or deleted readings touched, and checked every 5 minutes. | The summary dialog ("current up to ..."), and the finding `summary.behind` in Table health. | Delete the summary table. There is no switch to freeze it. |
| **Keeps vectors current** once a field is searchable by meaning: a changed text is sent again, and a missing vector is made. It pauses itself when the month's AI budget is used up, when the provider keeps failing, or when pgvector is gone. | The field's settings ("Making vectors: 640 of 2,000 records"), and the findings `embedding.behind` and `embedding.paused`. | **Pause** or **Switch off and drop the vectors** in the field's settings. |
| **Builds an index for vectors** when a field holds more vectors than `embeddings.exact_rows`, through the same indexes as above. | Table health says when a field searches without an index. | `storage.auto_index`, as for any index. Search stays exact and slower. |
| **Creates pgvector** in the database when the server has it and an administrator allows it. | The **Extensions** page of the admin panel. | The setting `extensions.vector` set to `off`. |
| **Proposes** a time series table (when you import a file, when you create a table named like a log, and in Table health), a hierarchy (in an import, and for a link of a table to itself), and personal data flags (in an import, and in Table health). It also advises search by meaning for a long text. | A box in the import dialog, a line in the dialog for a new table, and advice in Table health. | Ignore it, or **Dismiss** the finding in Table health. There is no instance switch: a suggestion changes nothing until a person accepts it. |
| **Takes samples** of every table once a night (size, records, inserts, updates and deletes), to show growth. They are kept 400 days. | The growth column of Table health. | Not switchable. A sample holds numbers only. |
| **Prunes the change history** of a table that has its own **Keep change history for n days**. | The table settings. | Empty the field of the table to follow the instance's history retention again. |

Work that reads or writes a whole table (an index build, filling vectors, a summary refresh, moving partitions) runs one job at a time, in the **heavy lane**. It checks the free disk first and stops cleanly when the disk guard trips, waits while a backup, a snapshot or a restore drill runs, shows its progress in Table health and can be cancelled there. See [Jobs](../JOBS.md#the-heavy-lane).

## What it never does without a click

These need a person, every time. Table health and the dialogs may propose them. None of them can be started by an AI agent over MCP.

- **Convert a table.** Standard to time series table or back, with a new id for every record, is a dialog that asks you to type the table's name ([Converting a table](converting-a-table.md)). DeskDB only says that a table could be one.
- **Delete by retention.** Retention removes old readings for good. It runs only on a time series table whose **Retention** a person set (a number of days, and the table's name typed to confirm), and only after that. Raising the number brings nothing back, so the value is never changed by DeskDB ([Retention and summary tables](retention-and-summaries.md)).
- **Send text to a provider.** A field becomes searchable by meaning only after a person read what will be sent and chose **Send and make searchable** (for a personal data field, confirmed once more, and only where the workspace allows it). A search by meaning sends the text typed into the search box, and only when someone chooses **By meaning** or **Both** ([Search by meaning](search-by-meaning.md)). A suggestion to do so is advice, because it costs money.
- **Create a time series table from an import.** The box in the import dialog is unticked until you tick it.
- **Mark personal data.** A field that looks personal is listed and advised. It is not marked until a person marks it ([Personal data](personal-data.md)).
- **Make a link a hierarchy.** DeskDB checks and offers it; the option stays off until someone turns it on ([Hierarchies and networks](hierarchies-and-networks.md)).
- **Create a summary table, or change one.** A summary is defined once by a person.

## On a schedule

For an administrator who wants to know what runs when. Times are UTC; a job that finds nothing to do ends at once.

| Job | When | What it does |
| --- | --- | --- |
| `tablehealth-sample-daily` | 03:10 | The nightly sample. |
| `history-keep-tables` | 03:20 | Prunes the history of tables with their own history setting. |
| `detect-automations-daily` | 03:40 | Looks through the record history for [suggested automations](../AUTOMATIONS.md#suggested-automations). |
| `partition-maintenance` | 04:17 | Makes partitions ahead and analyses partitioned tables. |
| `retention-daily` | 04:27 | Drops the whole partitions that lie before a table's cutoff, where a person set retention. |
| `advisor-flush`, `advisor-maintain` | every 5 minutes, and at minute 17 of every hour | Records which sorts and filters are used, and builds or drops indexes. |
| `search-fulltext` | every 5 minutes | Asks for the full-text indexes of large tables. |
| `summaries-sweep` | every 5 minutes | Recomputes the ranges of summary tables that are behind. |
| `embedding-check` | every hour | Drops vectors a field may no longer keep, and resumes what a new month's budget allows. |
| `pgext-ensure` | every 10 minutes | Looks at pgvector and creates it where allowed. |

None of these runs inside a request. While the instance is read-only because its disk is nearly full, the jobs that write wait in the queue.
