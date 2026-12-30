# Tables and the base overview

Status: the M2 item "Multiple tables": table create, rename,
reorder, duplicate and trash, and a base overview that lists tables with their views and what of
the base is in the trash. Companion to [`ARCHITECTURE.md`](ARCHITECTURE.md). This file is the
handoff for links, formulas and anything else that copies a table's configuration.

## 1. The operations

| What | Call |
|---|---|
| Create | `POST /api/v1/bases/{baseId}/tables` |
| Rename | `PATCH /api/v1/tables/{tableId}` with `{ "name" }` |
| Reorder | `PUT /api/v1/bases/{baseId}/tables/order` with every live table id, in order |
| Trash | `DELETE /api/v1/tables/{tableId}` |
| Restore | `POST /api/v1/trash/{trashId}/restore`, with the id from the overview or the workspace trash |
| Duplicate | `POST /api/v1/tables/{tableId}/duplicate` with `{ "name"?, "includeRecords"? }`, answers `201` with the new table |
| Overview | `GET /api/v1/bases/{baseId}/overview` |

Every call needs membership of the base's workspace and answers `404` otherwise, so the existence
of a table is not revealed to strangers.

The overview is `{ base, tables, trash }`. Each table carries the views **the caller may open**:
the shared ones and the caller's own personal views, never anybody else's. The trash holds the
tables of the base and the fields, records and views inside its tables; a base in the trash is
reached from its workspace.

## 2. What a duplicate is

A duplicate lives in the same base, is appended after the last table, and is called
`"<source> copy"`, with a number when that name is taken, unless the client names it.

- **Fields** get new ids and keep their name, type, options, description, primary, required and
  unique flags and default value. Each gets a column of its own (a new random storage name; storage names
  are never derived from labels).
- **Records** come along only with `includeRecords`. Each row gets a new id and the values of its
  source. Created and last-modified time and user are kept: a copied row is not a change. An
  auto-number is handed out afresh by the copy's own sequence, in the order of the source's rows,
  so the copy lists its records in the order of its source.
- **Links** come along with the records. A link to another table of the base names the same
  records it named. A self-link names the copies of the records it named, in the order it named
  them. The rule of a one-to-many link holds per field, so the copy's claims are its own: the
  copied field is a new field, and a project that is one task's main project through the source's
  field can be the copied task's main project through the copy's. Links of **other** tables that
  name the source's records belong to those tables and are left alone.
- **Unique** indexes are created once the rows are there; the copied values are unique already.
- **Attachments** are copied to blobs of their own, with new attachment ids, thumbnails included.
  A copy never shares a file with its source, because removing a file deletes its blob.
- **Views**: the shared views and the personal views of the user who asked, with new ids, in the
  same order in their section. Nobody else's personal view is copied, so a personal view stays
  private.
- An audit entry `table.duplicate` is written, and the outbox announces `base.changed` for the
  base and `schema.changed` and `views.changed` for the copy.

## 3. Atomicity

Everything happens in one transaction: the `deskdb.tables` row, the PostgreSQL table and its
columns, the fields, the rows, the unique indexes and the views. PostgreSQL rolls DDL back, so a
failure halfway leaves no trace in the database. Attachment files live outside it; they are
copied during the transaction, and `DiscardFiles` removes the copies when the transaction fails.
A cleanup that fails itself at worst leaves unused files behind.

A file that is missing from storage makes the whole duplication fail with `422`, naming the
attachment, rather than produce a copy that points at nothing.

## 4. The remapping contract

A copied configuration must name the copy's own fields, not the source's. `tables.CopyIDs` is
the one contract for that:

```go
type CopyIDs struct {
	Fields map[uuid.UUID]uuid.UUID // source field id → copied field id
	Tables map[uuid.UUID]uuid.UUID // source table id → copied table id
}

func (ids CopyIDs) Remap(raw json.RawMessage) (json.RawMessage, error)
```

`Remap` walks a JSON document and replaces every string that parses as a UUID found in the maps,
both as a value and as a key of an object (a grid keys its column widths by field id). Everything
else is left alone, numbers are written again as they were read, and a document that names
nothing in the maps comes back byte for byte.

It is applied to every copied **view configuration** (`views.DuplicateTx`, which receives the
`CopyIDs`) and to the **options of every copied field**. Field ids are assigned for all fields
before any is written, so the first field's options may name the last.

What that means for the field types that arrive in M2:

- **Links.** A link's options are `{ targetTableId, relation, deleteBehavior }`. A self-link
  names its own table, which is in `Tables`, so the copy's link points at the copy. A link to
  another table of the base is not in the map and stays what it was. A link has no column
  definition, so the copy gets no column for it and the row copy skips it. Its **edges** in
  `deskdb.links` are copied in the same transaction, once the rows are there (`copyLinksTx`):
  both ends of a self-link's edge become the copies, through `Records`, and every edge moves to
  the copy's field. An edge to a record of another table keeps its target.
- **Lookups, rollups, formulas.** Options that name sibling fields by id as whole strings are
  remapped without further change. Formula options also rewrite field tokens in the expression,
  preserving quoted text and other literals. A lookup or rollup carries the options of its
  target field inside its own (`targetOptions`); when that target is a formula of the copied
  table, as it is behind a self-link, the formula text inside is rewritten as well
  (`CopyIDs.remapOptions`), so the copy's lookup describes the copy's formula exactly as
  preparing the field afresh would.
- **Records.** `CopyIDs` has a `Records map[uuid.UUID]uuid.UUID` (source record id → new
  record id), and `Remap` rewrites record ids wherever they sit, as a link value or a filter on
  a link names them. A table duplicate fills it before it copies a row (`copyRecordsTx`): the
  ids come from `kernel.NewIDs`, in the order of the source's ids and increasing, so the copy
  reads back in the order of its source. A structure-only duplicate leaves it nil, so a view
  filter that names a record of the source keeps naming that record. A template import fills it
  too, in the template's order, because an import allocates every record's id before it
  rewrites any value. See [`TEMPLATES.md`](TEMPLATES.md).

## 5. The web app

- `/bases/$baseId` is the **overview page**. A table is `/bases/$baseId/tables/$tableId`, a view
  `/bases/$baseId/tables/$tableId/views/$viewId`. A view's address names its table, so a deep
  link opens the right table however many the base has. The address of a base is what the
  workspace page and the command palette lead to; the chip with the base's name on a table page
  leads back to the overview.
- The overview lists each table with its views as links, and offers rename, duplicate, move up
  and down, move to trash, restore and delete permanently. A table page has the same actions for
  the open table behind one button. A copy always asks whether it holds the records; a trash
  always asks for confirmation.
- `useManageTables(baseId)` is one mutation for rename, duplicate, reorder and trash. A reorder
  is shown at once and reverted when the server refuses it. `useBaseOverview` fetches the
  overview; a `base.changed` event fetches the table list and the overview again.
- A deep link to a table that is in the trash, or that belongs to another base, shows the
  server's answer and a link back to the overview. It does not redirect on its own.

## 6. Checks

- `go test ./internal/tables/` covers `CopyIDs`.
- `go test ./internal/kernel/` covers `NewIDs`, the increasing ids a copy and an import give
  their records.
- `go test ./internal/integration -run 'Duplicat|Overview|PersonalViews'` covers structure and
  view remapping, personal views staying private, row and schema fidelity, the unique and
  required rules coming along, a missing file leaving nothing behind, access refused, and the
  overview. A table with links to another table, a self-link, a one-to-many link, a formula, a
  lookup and a rollup is copied with its records: the copied links point where they should, the
  copied records link to the same records of the other table and to the copies of their own,
  in the written order, no copied option names a field of the source, a copied view filter names
  the copy of its record, the copied lookup, rollup and formula compute from the copy's own
  records, the one-to-many rule holds for the copied field, and the copied link has a dependency
  graph of its own.
- `pnpm test` in `web` covers the overview page, the table actions and the route wiring with
  deep links to a table that is not the first.
- The end-to-end smoke test opens a base through its overview and manages several tables there.

## 7. Limits

- The overview reads the views with one query per table. That is fine for tens of tables; batch
  it when a base holds hundreds.
- The S3 copy path (`CopyObject`) has no test; the local storage path has.
- Only the links that start at the copied records come along. Links of other tables that name
  the source's records stay where they are, naming the source; the copy's records are new
  records, and nothing links to them from outside the copy.
- A one-to-many link to another table is copied as a field of its own, so through the copy's
  field a record of that other table may now be the one record of both a source record and its
  copy. That is what the rule says (per field, §4) and what the database enforces, but a user
  who thinks of the rule as holding for the pair of tables can clear the copied field after
  duplicating.

## 8. Safe schema changes: expand, backfill, contract

Status: milestone M4, issue #79. Companion to [`ARCHITECTURE.md`](ARCHITECTURE.md) section 5.3.

A type change that rewrites values (`POST /fields/{fieldId}/conversion`, after a preview) takes one
of two paths, chosen when the person previews and again when they confirm:

- **Inline**, for a table with at most `DESKDB_BACKFILL_THRESHOLD` rows (default 10,000): the
  original single transaction under the table lock. A change that rewrites no value (a number
  field gaining decimals, a select gaining an option) never goes through conversion and stays
  instant at any size.
- **In the background**, above the threshold. The preview answers `background: true`, and its
  token covers the field, the target and the readers but not every value. Confirming answers `200`
  with the field, which still has its old type and carries `conversion` (progress).

A preview reads one read-only snapshot and holds no lock on either path, so everybody can go on
writing.

### Text to another type

A text, long text, e-mail, URL or phone field also converts to a checkbox and to a single or
multiple select, and reads numbers and dates in other written forms when asked. Both paths above
apply, with the same preview: a value that does not convert is counted as lost and shown.

- **Checkbox**: yes/no, true/false, ja/nein, wahr/falsch, `x`, `✓`, 1/0. An empty value is off.
- **Single or multiple select**: the options are the ones in the request. Without any, they are the
  field's own values (split at commas for a multiple select), at most 500, matched without regard
  to case, each in its most common spelling. They are read from a snapshot before anything is locked. Reading stops at the
  first value too many, and after 15 seconds with the advice to name the options. A multiple select keeps a record's list only if every part is an option.
- **Numbers and dates** are read in their canonical form (`1234.5`, `2026-03-31`). With the option
  `readAs: {dateOrder: "dmy"|"mdy", decimalSeparator: "."|","}` they are read as the import reads
  them: `31.03.2026`, `1.234,50 €`. A date and time without a zone is in the workspace's time zone.

### Suggested types

Table health looks at the text and long text fields of a table (not the primary field) and reports
`field.type_candidate` when every filled value, in up to 5,000 records, fits one type:

| Suggested | When |
|---|---|
| Checkbox | at least 5 yes/no words (English or German), or `x`/`✓` next to empty values |
| Date, date and time | at least 5 values that all are dates. With slashes, some value must show whether the day or the month comes first; otherwise nothing is suggested |
| Number | at least 5 values that all are numbers without a leading zero, with one currency or all percent or neither. Where `1.234` could be read two ways, the workspace's sort locale decides; without one, nothing is suggested |
| E-mail, URL, phone | at least 5 values that all have that shape |
| Single or multiple select | at least 20 records, 2 to 30 different values (or comma list entries), each used at least twice, none over 40 characters |

A finding holds the type, the numbers and the conversion options, never a value. People who may
change the schema see it in the field's menu ("Suggested: Single select, 6 values") and on the
[Suggestions](guide/suggestions.md) tab; choosing it opens the preview. Nothing changes without the confirmation.

### The three steps

1. **Expand** (short transaction under the table lock): add the new, empty column, a trigger on
   the old column, a `deskdb.field_conversions` row and the job `tables.convert_field`.
2. **Backfill** (the job, [`JOBS.md`](JOBS.md)): walk the records by id, 500 at a time, one short
   transaction per batch, no lock held between batches, `updated_at` untouched. The cursor, the
   counters and the state are saved with every batch, so a retry or a reclaimed job continues
   where it stopped. A failed batch retries with the queue's backoff (10 attempts, 10 s doubling).
3. **Contract** (short transaction under the table lock): drain the last writes, check the readers
   (formulas, lookups and rollups) and the required and unique rules again, point the field at the
   new column, drop the trigger, and keep the old column as a **field in the trash**, named
   `<name> (before conversion)`. Restoring it from the trash brings the old values back as a field
   of its own until the trash is purged (ARCHITECTURE.md 5.3). The old column's unique index is
   not carried over.

### Writes during the backfill

The record write path is untouched. A trigger on the old column appends the id of every
inserted or updated record to `deskdb.field_conversion_dirty`, in the writer's own transaction.
The job converts the records it walks past, then drains that log (taking entries and converting
their records in one transaction) until a drain finds fewer than a batch, and drains it once more
inside the contract transaction. Record writes hold the table's metadata row `FOR SHARE`, the
contract takes it `FOR UPDATE`, so by then every write in flight has committed and no new one
runs: nothing can write the old column between the last drain and the swap. The long comment in
`internal/tables/conversion_background.go` has the argument in full, and
`TestBackgroundConversionKeepsUpWithWrites` and `TestBackgroundConversionUnderConcurrentWriters`
test it.

### Progress, cancel and failure

- `GET /fields/{fieldId}/conversion` returns the latest conversion of the field:
  `{ state: running | done | cancelled | failed, phase: backfill | sync | swap, rowsDone,
  rowsTotal, error, startedAt, finishedAt }`. While it runs, `Field.conversion` carries the same
  object in every table and field response, so the grid header and the field menu show it, and
  the `field.conversion` realtime event on the table (at most about every 750 ms, and at every
  change of state) pushes it.
- `POST /fields/{fieldId}/conversion/cancel` stops it before the swap: the new column, the trigger
  and the log are dropped and the field is as it was. After the swap it answers `409`.
- A converting field refuses edits, renames, option changes, copies of its definition into the
  trash and a second conversion with `409`; its records stay readable and writable.
- A conversion that cannot swap (a reader that cannot compute with the new type, duplicates
  under the unique rule, empty values under the required rule, the table or field gone) or whose
  job dead-letters rolls back cleanly: the column, trigger and log are dropped, the field is
  untouched, and `state` is `failed` with the reason in `error`. A watcher job
  (`tables.convert_watch`, every minute) rolls back a conversion whose job disappeared.
- Audit: `field.convert_start`, `field.convert_cancel`, `field.convert_fail` (with `reason`), and
  `field.convert` when it finishes ([`AUDIT.md`](AUDIT.md)).

### Conversion into a link or a lookup

A text, e-mail or number field can also become a link or a lookup, through the same two endpoints. The primary field, and a required or unique field, cannot.

- `type: "link"`, `options: { targetTableId, keyFieldId?, separated?, unmatched? }`. Every value is looked up in the key field (the primary field by default, or a unique one) of another table. `separated` reads a cell as a list. `unmatched` is `create` (add the missing records, in the confirming transaction, at most 5,000) or `empty`. The preview answers `link` with the counts and up to 50 unmatched values, none for personal data.
- `type: "lookup"`, `options: { linkFieldId, targetFieldId }`, for a field of the same type as the target. It writes nothing and is instant.

The field keeps its id and name, and the old column becomes a field in the trash. Above the backfill threshold a link is written batch by batch by the same job; a record added to the target during the backfill is found when a written record is converted again.

A record holds at most 1,000 links. When a cell names more, the preview counts the row as one that loses something.

The confirmation reads the values of both tables from a snapshot, before it locks them. Under the locks it reads only the records of the target written since, and the values of a small table that it converts at once. If a record that matters changed in between, it answers `409` and asks for a new preview.

### What stays instant, and what is not here

Formulas, lookups and rollups are virtual: they are worked out when records are read, nothing is stored
per record, so adding one to a large table or changing a formula's expression writes no value and
has no backfill. They are instant at any size, and only a type conversion needs the background
path. Materialising computed values would be a separate design.

## Starter bases and templates

The create-base dialog offers project tracker, CRM, inventory, and content calendar starters.
Each creates empty tables and links; sample records are not included. Creation uses the same
workspace authorization and transaction as a blank base.

The same dialog imports a base from a template document, and the base overview exports one.
The document, what it carries and what it never does, the sample-data policy and the import
checks are documented in [`TEMPLATES.md`](TEMPLATES.md).
