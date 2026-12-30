# Table health

A table that holds a few hundred records needs no care. One that holds millions does: it takes space, views on it slow down, and some things work differently once a table is big. **Table health** shows how each table of a base is doing, with the numbers behind every remark, so you can decide what to do about it.

Open it from the base's overview page, below the tables.

## What you see

One row per table:

- **Records**: an estimate from PostgreSQL's statistics, not a count. It is good to a few per cent, which is enough to see that a table has grown to five million records. For a table that is stored in several parts (partitions) the parts are added up.
- **Size**: what the table takes on disk, split into the records themselves, indexes (which make views fast) and long values stored on the side.
- **Growth**: records and bytes per day over the last 30 days. It needs two daily samples at least half a day apart, so it is empty on a new table. Samples are taken every night and kept for 400 days.
- **Updates and inserts**: how many records were added, changed and deleted since the first sample. A table that is mostly updated behaves differently from one that only grows.
- **Size class**: small, medium or large. A table is **large** from the number of records set in **storage.large_rows** (1,000,000 on the standard profile, 250,000 on the small `pi` profile; an administrator can change it). Medium starts at a tenth of that.
- **Findings**: what DeskDB noticed, each with its evidence in plain words and, where there is one, a button.

Running **heavy jobs** on a table (an index being built, for example) show with their progress. If you have the schema right on the table you can cancel one; it stops within a few seconds and leaves nothing half done.

## Findings that come with DeskDB

| Finding | When | What it means |
|---|---|---|
| **Dead rows** (`table.bloat`) | More than a fifth of the stored rows are dead (deleted or replaced versions not yet cleaned up), there are at least 1,000 of them, and PostgreSQL's automatic cleanup has not finished within the last hour. Above half, it needs attention. | The table is bigger and slower than its records need. Usually the cleanup catches up by itself; if it does not, a long-running transaction or a switched-off autovacuum is the cause. |
| **Out-of-date statistics** (`table.stale_statistics`) | The table has at least 1,000 records and was never analysed, or half of it changed since an analyse more than a week ago. | PostgreSQL plans queries from statistics. Wrong ones make filters and sorts slow for no visible reason. |
| **Large table** (`table.large`) | The table reached the large size. | Information, not a problem. The table now runs in large-table mode: record counts are capped (shown as "more than ..."), the indexes its views need are built in the background, and search matches whole words and word beginnings through a full-text index. |
| **Disk growth** (`disk.growth`) | At this table's own growth rate, the disk of the database reaches the disk guard's critical line within 90 days; within 14 days it needs attention. | The instance turns read-only when the disk guard trips (see [Operations](../OPERATIONS.md#disk-full)). Free space, move the database to a bigger disk, or reduce what the table keeps. |

Other parts of DeskDB add findings of their own. Each has a page that explains it:

| Finding | When | Where it is explained |
|---|---|---|
| **Index missing or unused** (`index.missing`, `index.unused`) | A sort or filter that views use often would be faster with an index, or an index DeskDB built has not been used for a while. | [Automatic indexes](automatic-indexes.md) |
| **Search is slow** (`search.slow`) | A large table has text fields without a ready search index. | [Search in large tables](search-in-large-tables.md) |
| **Could be a time series** (`table.timeseries_candidate`), **Is being converted** (`table.converting`) | A large table of readings, or a conversion in progress. | [Converting a table](converting-a-table.md) |
| **Retention: next run** (`retention.next_run`), **Retention is not deleting** (`retention.skipped`: the daily run skipped the table for more than a day, because a summary waits or a conversion runs), **Summary behind** (`summary.behind`), **Size a time series settles at** (`disk.timeseries_growth`) | On time series tables and summary tables. | [Retention and summary tables](retention-and-summaries.md) |
| **Partitions and the lock budget** (`partitions.lock_budget`) | A backup would lock more relations than PostgreSQL has room for. | [Operations](../OPERATIONS.md#the-lock-budget) |
| **Vectors behind, paused, or searched without an index** (`embedding.behind`, `embedding.paused`, `embedding.index`) | On a field that is searchable by meaning. | [Search by meaning](search-by-meaning.md) |
| **Suggested automations** (`automation.candidate.*`): something people keep doing by hand. Shown to people who may manage automations. | From the daily look at the record history. | [Automations](../AUTOMATIONS.md#suggested-automations) |
| **A link that could be a hierarchy**, **A text that could be searched by meaning**, **A field that may hold personal data** (`links.hierarchy_candidate`, `embedding.candidate`, `personal.candidate`) | Advice from looking at the shape of a table. | [Suggestions](suggestions.md) |
| **A text field that could have another type** (`field.type_candidate`) | Every value of a text field fits a checkbox, date, number, e-mail, URL, phone or select. Choose the suggestion in the field’s menu to preview the change. | [Suggested types](../TABLES.md#suggested-types) |
| **A page that fits these tables** (`page.*`). Shown to people who may create pages. | The tables fit a page template and no page shows them that way yet. | [Suggestions](suggestions.md) |
| **A column that looks like a link**, **A column that looks like a copy** (`links.reference_candidate`, `links.lookup_candidate`) | Advice from comparing the values of tables. | [Links and lookups from your data](#links-and-lookups-from-your-data) |

Findings that propose a change are [suggestions](suggestions.md). They have a tab of their own, only people who can act on them get them, and they are hidden per field with "Not now" or "Never for this field".

Each finding names the fields it is about. A field you cannot see (hidden by a rule, or personal data you may not see) leaves the finding out for you entirely: you get neither its name nor its numbers.

## Links and lookups from your data

A pasted spreadsheet often has a column such as "Customer" with names typed by hand, while the base has a Customers table. DeskDB compares the values and offers to turn the column into a link. No model is involved.

**A link** is suggested for a text, e-mail or number field when at least 90 % of its different values (at least 5) match the primary field or a unique field of another table of the base. Case and extra spaces do not matter. A value that two records share counts as no match. Lists separated by commas or semicolons are matched item by item. A number field is only suggested when its name points at the other table or field, because numbers match by chance.

**A lookup** is suggested when a field holds the same value as a field of the linked record in at least 95 % of the linked records, for records that link to exactly one.

**Review** counts what would happen. For a link it lists the values without a record: create them in the other table, or leave them empty. Cancel changes nothing. Records can be created when you may add records there and no other field of that table is required. The change is a [field conversion](../TABLES.md#8-safe-schema-changes-expand-backfill-contract): the old values stay as a field in the trash, named "... (before conversion)". Records created in the other table stay there if you restore it, or if you cancel a conversion that runs in the background.

The suggestions are worked out by the daily job, and in the background after someone opens table health, so they can be missing on the first look. Tables with more than 1,000,000 records are left out (100,000 on the `pi` and `mini` profiles), and at most 50,000 records of a table are compared. You only see a suggestion when you can see both sides, and values of personal data are compared but never shown.

The import preview names the columns of a file that match another table. It looks into tables with up to 50,000 records.

## Dismiss and apply

- **Dismiss** hides a kind of finding for one table. DeskDB remembers who did it and when. The finding comes back when it gets worse (for example from advice to attention), never when it stays the same.
- **Apply** (the button of a finding that has one) does what the finding proposes. It is available to people with the schema right, and every use is in the audit log.

Both need the schema right on the table: the editor role or above, and for an API token the **schema** capability. Reading health needs only the read right.

## For administrators

Under **Admin, Table health** an administrator sees the largest tables of the instance, the tables with findings that need attention, and every running heavy job, which can be cancelled from there. The setup checklist has one line, "n tables need attention", that links to this page. It counts the tables whose last nightly sample held an attention finding that nobody dismissed.

## What it never does

Table health reads counts, sizes and the planner's per-column numbers (the share of empty values, the number of distinct values, the average width, the order of the stored rows). It never reads a value from a table, and not PostgreSQL's lists of most common values or histograms, which contain values. Findings and evidence are numbers, durations and names.

Technical reference: the REST endpoints are `GET /api/v1/bases/{baseId}/health`, `GET …/tables/{tableId}/health`, `POST …/tables/{tableId}/health/actions` and `POST …/tables/{tableId}/health/dismissals`.
