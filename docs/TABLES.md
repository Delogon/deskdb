# Tables and the base overview

Status: the M2 item "Multiple tables" of [`BACKLOG.md`](../BACKLOG.md): table create, rename,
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
  unique flags and default value. They also keep their column name, which is unique inside the
  new table and makes the two tables easy to compare in PostgreSQL.
- **Records** come along only with `includeRecords`. Each row gets a new id and the values of its
  source. Created and last-modified time and user are kept: a copied row is not a change. An
  auto-number is handed out afresh by the copy's own sequence.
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
  definition, so the copy gets no column for it and the row copy skips it. **Still to add when
  links land:** the edges in `deskdb.links` of the copied records. They need a
  `Records map[uuid.UUID]uuid.UUID` on `CopyIDs` (source row id → copied row id); the row copy
  currently lets PostgreSQL choose the ids with `uuidv7()`, so there is no such map for a
  duplicate yet. The map itself exists, see below.
- **Lookups, rollups, formulas.** Options that name sibling fields by id as whole strings are
  remapped without further change. Formula options also rewrite field tokens in the expression,
  preserving quoted text and other literals.
- **Records.** `CopyIDs` has a `Records map[uuid.UUID]uuid.UUID` (source record id → new
  record id), and `Remap` rewrites record ids wherever they sit, as a link value lists them.
  A table duplicate leaves it nil; a template import fills it, because an import allocates
  every record's id before it rewrites any value. See [`TEMPLATES.md`](TEMPLATES.md).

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
- `go test ./internal/integration -run 'Duplicat|Overview|PersonalViews'` covers structure and
  view remapping, personal views staying private, row and schema fidelity, the unique and
  required rules coming along, a missing file leaving nothing behind, access refused, and the
  overview.
- `pnpm test` in `web` covers the overview page, the table actions and the route wiring with
  deep links to a table that is not the first.
- The end-to-end smoke test opens a base through its overview and manages several tables there.

## 7. Limits

- The overview reads the views with one query per table. That is fine for tens of tables; batch
  it when a base holds hundreds.
- The S3 copy path (`CopyObject`) has no test; the local storage path has.
- Link edges are not copied yet, see §4.

## Starter bases and templates

The create-base dialog offers project tracker, CRM, inventory, and content calendar starters.
Each creates empty tables and links; sample records are not included. Creation uses the same
workspace authorization and transaction as a blank base.

The same dialog imports a base from a template document, and the base overview exports one.
The document, what it carries and what it never does, the sample-data policy and the import
checks are documented in [`TEMPLATES.md`](TEMPLATES.md).
