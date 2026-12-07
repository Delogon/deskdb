# Large tables

A table with a few million records should keep working without anyone making a decision. This page explains what DeskDB does differently once a table is **large** (see [Table health](table-health.md) for the size classes and the setting **storage.large_rows**). Large-table mode is not a table type: it switches on and off by itself with the size.

## Counts

- With no filter, the count is an estimate and the grid shows it as "about 2.1 million".
- With a filter, the count is exact up to 10,000. Beyond that the grid shows "10,000+".
- The records API says which kind it returned in the field `countKind`: `exact`, `capped` or `estimate`. Small tables always return exact counts.
- Footers that summarise a column (sum, average and so on) follow the same rule. If a footer cannot be computed in time, it is left out instead of making the page wait.

## Lists

Lists page by keyset: the next page starts after the last record you saw, never at an offset, so page 5,000 is as fast as page 1. DeskDB uses the indexes the [automatic index advisor](automatic-indexes.md) builds for your views.

If a list is too slow, DeskDB stops it and answers with a message that names the sort or filter that is slow and says whether an index is being built or can be built. The message links to the table's health finding.

## Views

Grouped views, kanban, gallery and calendar load groups and cards in bounded pages. A grouped view shows at most 1,000 groups and says when more exist.

## Select all and bulk changes

"Select all" on a large table selects by filter: it does not load the record ids. A bulk edit or delete over a filter runs as a background job with a progress bar, in batches, and creates one change set that you can undo as a whole. A job over more than 1,000,000 records is refused with the reason, because undoing it would have to load the whole change at once. Split it with a narrower filter. A running job can be cancelled; the batches already done stay in the change set.

## Import and export

Export streams the records page by page straight to your download. Memory stays flat whatever the table size, and there is no silent row limit. Excel files are limited by the format to 1,048,575 data rows; DeskDB tells you and suggests CSV. Import reads the file in batches.

## Change history

In **Table health**, in the panel of the table, under "Change history", an administrator can set **Keep for (days)** for a table. It cannot be longer than the instance retention. Leave it empty to follow the instance. Undo and the record history end where the history ends, and the screen says so.

## Backups

Restore reads the dump as one script in one transaction, so `pg_restore -j` (parallel restore) is not possible today. The backup format is unchanged. The scale rig reports dump and restore times so that a parallel dump can be decided later.

## For operators: what a 10 million run should check

The nightly scale job runs with one million records; a 10 million run is started by hand (`scripts/scale/verify.sh --sizes 10000000`, or the nightly workflow with the number of records) before a release.

- Export of the 10 million row table: peak memory stays flat (no growth with row count) and the download is complete.
- Count kinds: unfiltered returns `estimate`, a selective filter returns `exact`, a broad filter returns `capped`.
- Timings of the first and a deep list page on each sort that has an index.
- A grouped view over a column with 100,000 distinct values returns a bounded first page.
- A bulk edit over a filter finishes as one change set (or is refused with the reason above).
- Dump time and restore time, recorded for the parallel-dump decision.
