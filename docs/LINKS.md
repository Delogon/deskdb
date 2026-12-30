# Links

Linked records, the picker, lookups, and rollups are part of milestone M2.
See [`ARCHITECTURE.md`](ARCHITECTURE.md).

## 1. The data model

A link field belongs to one table and points at another table of the **same base**. A link
to its own table is a self-link.

A link keeps **no column**. Adding or removing one changes no base table, so every base
stays a plain PostgreSQL schema that any tool can read. The links live in one internal
table, one row per edge:

```
deskdb.links
├── field_id          uuid   the link field (deskdb.fields.id), cascade on delete
├── source_record_id  uuid   the record that holds the link
├── target_record_id  uuid   the linked record
├── ordinal           integer position in the list the client wrote
└── created_at        timestamptz
    PRIMARY KEY (field_id, source_record_id, target_record_id)
```

Indexes: `(field_id, source_record_id, ordinal)` reads one record's list in order,
`(field_id, target_record_id)` finds the records that link to a record, which is what a
one-to-many claim, a blocking delete and a derived field need.

Two rules hold in the database, not in a handler:

| Rule | Where it is enforced |
|---|---|
| A record cannot link to the same record twice through one field | the primary key |
| A one-to-many link keeps each linked record in one list only | the trigger `deskdb.links_one_to_many`, which reads the field's relation and refuses a second claim under an advisory lock on the field |

Because the second rule lives in the table, two clients writing at the same time cannot both
claim the same linked record: one transaction waits for the other and is then refused. The
API answers that with `409 Conflict`.

Invariant the write paths keep: **no edge names a record that is not in its table.** Deleting
a record drops its own links and settles the links that point at it (§4). Restoring a record
re-creates its links, skipping records that no longer exist.

## 2. The field options

```json
{
  "targetTableId": "0192f0d0-7a15-7f2e-9d43-1b4f8de0c6a1",
  "relation": "oneToMany",
  "deleteBehavior": "blockDelete"
}
```

`POST /api/v1/tables/{tableId}/fields` (or `PATCH /api/v1/fields/{fieldId}` with `options`)
carries them. Both ids are **stable ids**, never physical names: a table may be renamed and a
field may be renamed without touching a single edge.

| Option | Values | Default | Meaning |
|---|---|---|---|
| `targetTableId` | a table id of the same base | required | the table whose records are linked |
| `relation` | `oneToMany`, `manyToMany` | `manyToMany` | directional cardinality, see below |
| `deleteBehavior` | `clearReference`, `blockDelete` | `clearReference` | what deleting a linked record does to the records that hold the link |
| `hierarchy` | `true`, `false` | `false` | a self-link that holds at most one record (the parent) and never closes a loop; see "Hierarchies" below |

Refused with `422`: a table of another base, a table that does not exist, a table in the
trash, an unknown relation or delete behaviour, `hierarchy` on a link to another table.

### Hierarchies (M7-D05)

`"hierarchy": true` on a link of a table to itself makes the field a tree: each record has one
parent at most (a second target is refused with `422`), and a write that would make a record its
own ancestor is refused with `422`, naming the loop (`HQ > Sales > EMEA > HQ`). Writers of one
hierarchy field are serialised by the same advisory lock as one-to-many claims, so two requests
cannot close a loop between them. Turning the option on for a field that already holds links
checks them first: a record with several targets, or a loop, answers `409` naming the records, and
the option stays off.

A hierarchy walks 12 links deep (6 for other fields). Walks, the filter operators `descendant_of`,
`ancestor_of` and `within_links_of` and `POST /bases/{baseId}/traverse` are described in the
[guide](guide/hierarchies-and-networks.md). The walks read `deskdb.links` through its two existing
indexes; no index was added for them.

### Directional cardinality

The relation is **not** symmetric, and the two values name the shape from the field's side:

```
oneToMany      A ──list──▶ B          a record of A links to many records of B,
                                     and each record of B belongs to at most one record of A
                                     (A is the "one" side; it holds the list)
manyToMany     A ──list──▶ B          a record of A links to many records of B,
                                     and a record of B may be listed by many records of A
```

So `oneToMany` is Airtable's one-to-many: the parent holds the children, and no child has two
parents. The database refuses the second claim. Nothing is bounded for `manyToMany`: any
record may appear in any number of lists.

A self-link is a link whose `targetTableId` is the field's own table. Both relations work
with a self-link, and a record may link to itself.

## 3. The API payload

`api.Field` for a `link` field:

```json
{
  "id": "0192f0d0-...",
  "tableId": "0192f0d0-...",
  "name": "Owners",
  "type": "link",
  "options": { "targetTableId": "...", "relation": "oneToMany", "deleteBehavior": "blockDelete" },
  "link":     { "targetTableId": "...", "relation": "oneToMany", "deleteBehavior": "blockDelete", "selfLink": false },
  "virtual": true,
  "sortable": false,
  "readOnly": false,
  "filterOperators": ["eq", "neq", "isEmpty", "isNotEmpty"]
}
```

`link` is the same object as `options`, typed for clients. `virtual: true` says the value is
not a column of the record's own row. A link cannot be sorted, converted into another type,
or duplicated with a default. Spreadsheet export writes linked record ids. The field has no
`defaultValue`.

### Reading

`Record.values["<link field id>"]` is an array of record ids as strings, in the order the
client wrote them:

```json
{ "id": "...", "values": { "0192f0d0-...": ["0192a...", "0192b..."] } }
```

An empty link is absent from `values`, like every other empty value; `[]` is accepted and
means the same. Order semantics: **the order written is the order stored, and that is the
order every read returns** — a page, a single record, and a lookup's first, last or join.
Reordering the list is a normal write of the same values in a new order.

The picker needs no new endpoint: the target table is `field.link.targetTableId`, and its
records come from the existing `POST /api/v1/tables/{tableId}/records/query`, with `search`
and `fieldIds` limiting the answer. The display value of a linked record is the primary
field of the target table, from `GET /api/v1/tables/{tableId}`.

### Writing

Send the whole list; a link write replaces the list, it does not append:

```json
{ "records": [ { "id": "0192...", "values": { "0192f0d0-...": ["0192a...", "0192b..."] } } ] }
```

- `[]`, `null` and `""` clear the field.
- A single id string is a list of one.
- The same record twice is `422` ("cannot name the same record twice"), never merged.
- A target that does not exist is `422`; a target claimed by another record under
  `oneToMany` is `409`.
- At most 1000 records per field per record.

A link write is part of the record's transaction: the record, its links and its outbox event
commit together, so a rejected target leaves the record and its earlier links untouched, and
a reader never sees a record without the links it was written with. `PATCH` with only a link
value still moves `updatedAt` and `updatedBy`, because the record did change.

### Deleting, the trash and restoring

| Situation | `clearReference` | `blockDelete` |
|---|---|---|
| Deleting a linked record (one or many) | the links to it are removed from every record that held it, and those records are announced as changed | the delete is refused with `409`, naming the field, and nothing changes |
| Deleting the record that holds links | its links go to the trash with it and come back on restore | same |
| Restoring a record | its links come back, skipping records that were deleted or purged meanwhile | same |

A table that another table links to cannot be moved to the trash while the link field exists
(`409`), so a link never points at records nobody can see. Removing the link field frees the
table again.

A table duplicated with its records brings its links along: a link to another table names the
same records, and a self-link names the copies, in the written order ([`TABLES.md`](TABLES.md)
§2 and §4).

## 4. What the other modules read

- **Picker**: `field.link` gives the target table, the relation (whether to offer one or many
  choices, and whether a search must be limited to records nobody claims) and the delete
  behaviour (whether to warn that the linked record cannot be deleted).
- **Dependencies** (which fields depend on which): a link field reads the table
  `field.link.targetTableId` names (and belongs to its own table); a lookup or rollup reads
  the link field it is configured with. The graph, the lock and the policy that refuses a
  change while something reads it are in [`DEPENDENCIES.md`](DEPENDENCIES.md); a table that
  live links of other tables point at cannot be trashed until they are removed (`409`).
- **Lookups and rollups**: read `deskdb.links` for the field, ordered by `ordinal`, and join
  the target table on `target_record_id`:

  ```sql
  SELECT l.ordinal, r.*
  FROM deskdb.links l
  JOIN "<base schema>"."<target table>" r ON r.id = l.target_record_id
  WHERE l.field_id = $1 AND l.source_record_id = $2
  ORDER BY l.ordinal
  ```

  `first` is the lowest `ordinal`, `last` the highest, `count` the number of edges, `join`
  concatenates in that order. The reverse direction — the records that link to *this* record —
  is `WHERE field_id = $1 AND target_record_id = $2` on the target index.
- **Lookup results**: `first` and `last` return the target value with its original type;
  if the selected record's value is null, or there are no linked records, the lookup is
  absent. `count` counts linked records including those with null target values and returns
  zero for no links. `join` skips null values and joins the remaining values with `, `;
  strings are used as-is and other values use their JSON representation. If no non-null
  values remain, the lookup is absent. Empty strings are values, not nulls. Ordering is the
  persisted link order, including after reordering and deletion. Lookups are read only and
  are neither sortable nor filterable.
- **Rollup handoff**: `records.projectLinkedValues` resolves target metadata under the schema lock
  and uses `loadDerived` together with the ordered `attachLinks` query to read target values
  through the normal decoders, including system fields, links and chained lookups. A rollup
  can reuse this projection path and replace only the reduction. Restrict recursive reads to
  the target field so a chain terminates according to the dependency graph.
- **Rollup results**: rollups use `linkFieldId`, `targetFieldId`, and `mode` (`count`,
  `sum`, `average`, `min`, `max`, `all`, `any`, `concat`, or `uniqueCount`). Numeric
  operations require a number, rating, auto-number, or a derived field producing a number;
  boolean operations require a checkbox or a derived boolean. Other modes accept any target.
  Count includes nulls and returns zero for no links. Unique count ignores nulls, compares
  JSON values (numbers by numeric value), and returns zero when none remain. All other
  modes skip nulls and return no value when none remain; empty strings count as values.
  Concatenation uses link order and `, `, writing non-strings as JSON. Sum, min, and max
  preserve decimal digits exactly; average rounds half away from zero to ten fractional
  places. Values are computed on reads, so source updates and link changes appear immediately.
  Rollups are read only, unsortable, and unfilterable, and use the same permission checks
  and dependency safeguards as lookups.
- **Realtime**: a link change is announced as a `records.changed` event with kind `upsert`
  for the records that changed, including the records whose link was cleared by a delete.
- **Permissions**: unchanged. Every link read and write goes through the record API, which
  checks membership of the record's workspace, and through the field API, which checks the
  same before a field is added or changed. The linked table must belong to the same base,
  which is the same workspace.

## 5. What the web client does with this

`packages/grid/src/link.tsx` renders a link cell as chips, one per linked record, named by
the primary value of the target table; a blank primary value always reads "Untitled record",
and a record the page has not named yet is shown by the start of its id. The cell editor is a
combobox over a listbox: Arrow keys move, Enter toggles the active record or creates one,
Escape leaves, Tab reaches the chips and Done. The record drawer (`web/src/components/
LinkField.tsx`) uses the same picker and saves every link or unlink at once, through the
normal record write, so undo, the realtime refresh and the Retry/Revert recovery apply.
One save runs at a time. Choices made meanwhile are shown at once and go out together when it
ends, as links to add and to remove on top of the stored list. Records have no version, so a
write by someone else is not detected: the next save starts from the list the page then
knows. A refused save shows the stored list and the server's message.

The app hands the picker two functions through the grid, `searchLinkRecords` and
`createLinkRecord` (`web/src/lib/api/queries.ts`): a search is
`POST /api/v1/tables/{targetTableId}/records/query` with `search` and `searchFieldIds` on the
target's primary field, limited to 50 records; inline creation is a normal record create in
the target table and is offered only to owners, admins and editors. The labels of linked
records and the claims of a one-to-many field live in the query cache under
`['links', tableId, …]` and are refetched with the table's records. A one-to-many picker
marks records that another record already holds, from what the page has loaded, and does
not offer them; the server's `409` still covers a claim the page has not seen.
Labels initially load from the first twenty target record pages. Selecting a record in
the picker also loads its label.

When a table's records or field definitions change, the base receives an invalidation
containing the affected table id. An open table with lookups or rollups reloads its records,
record drawer, groups, and summaries. This also covers chains where an edit changes a lookup
in an intermediate table.

Current limits:

- A link is not filterable from the grid's filter builder yet, not sortable, and not
  summarisable beyond `count`, although the API accepts `eq`, `neq`, `isEmpty` and
  `isNotEmpty`.
- A form cannot offer a link field. Copying a link cell and pasting it into another link
  cell carries record ids, as does the spreadsheet export; list, gallery and kanban cards
  name linked records by label.
- Only links inside one base. A cross-base link needs a decision about permissions first.
- Two-sided link fields (the reverse field created on the target table) are not paired; a
  lookup or rollup names the link field it reads instead.
