# Templates

Status: the M2 item "Base templates" (issue #37): bases made
from the four built-in starters, and a base exported as a template document and imported
again, anywhere. Companion to [`TABLES.md`](TABLES.md), whose §4 defines the remapping
contract this builds on.

## 1. The operations

| What | Call |
|---|---|
| Create from a starter | `POST /api/v1/workspaces/{workspaceId}/bases` with `{ "name", "template": "project-tracker" \| "crm" \| "inventory" \| "content-calendar" }` |
| Export | `GET /api/v1/bases/{baseId}/template`, and `?includeRecords=true` for the records |
| Import | `POST /api/v1/workspaces/{workspaceId}/bases/import` with `{ "template": <document>, "name"?, "icon"?, "color"?, "includeRecords"? }`, answers `201` with the new base |

Export needs membership of the base's workspace and import membership of the target
workspace; anyone else gets `404`, as everywhere. The export answers with a
`Content-Disposition` header, so a browser stores it as `<name>.deskdb-template.json`.

The web app has the starters in the create-base dialog, an *Import a template file* field
in the same dialog (`useImportBase`), and an *Export as template* item (two, in fact) in the *More* menu of the base
overview (`useExportTemplate`) that offers the structure alone or
with the records.

## 2. The starters

The four starters are fixed schemas in `internal/tables/templates.go`, installed by
`bases.Service.CreateFromTemplate` in the same transaction and under the same
authorization as a blank base. They create empty tables with a primary field, their
columns, a link between the tables where the starter has two, and the default grid view.
They carry no records: a starter is a structure to fill, not a demo.

Each starter also gets a [page](PAGES.md#templates) in the same transaction, with names in the
language of the person. Status and stage are single selects, the assignee is a collaborator and
the contact's address an email field, so that the pages can use them.

| Starter | Tables | Link | Page |
|---|---|---|---|
| Project tracker | Projects, Tasks | Tasks → Projects | Task tracker |
| CRM | Companies, Contacts, Deals | Contacts → Companies, Deals → Companies | Small CRM |
| Inventory | Suppliers, Items | Items → Suppliers | Inventory |
| Content calendar | Campaigns, Content | Content → Campaigns | Content overview |

## 3. The document

A template is JSON, `api.Template` in `internal/api/template.go`:

```json
{
  "version": 1,
  "name": "Projects", "icon": "", "color": "#2457e6",
  "includesRecords": true,
  "tables": [
    {
      "id": "…", "name": "Tasks",
      "fields": [
        { "id": "…", "name": "Name", "type": "text", "isPrimary": true },
        { "id": "…", "name": "Project", "type": "link",
          "options": { "targetTableId": "…", "relation": "manyToMany", "deleteBehavior": "clearReference" } },
        { "id": "…", "name": "Score", "type": "formula",
          "options": { "formula": "{…} * 2 + 1", "fieldIds": ["…"], "resultType": "number" } }
      ],
      "views": [ { "id": "…", "name": "Grid", "kind": "grid", "config": { "sorts": […] } } ],
      "records": [ { "id": "…", "values": { "<field id>": <value>, "<link field id>": ["<record id>"] } } ]
    }
  ],
  "pages": [ { "id": "…", "name": "Overview", "icon": "📋", "document": { "version": 1, "blocks": […] } } ]
}
```

- **Version.** `version` is `1`. A document of another version is refused with `422`,
  before anything else is looked at, so a newer document is never read as if it meant
  what this version means.
- **Identifiers.** Tables, fields, views and records carry the identifiers of the source.
  They are there so that references have something to name; an import gives everything
  a fresh identifier and rewrites table and field references through `tables.CopyIDs`.
  Record references use the mapping for the linked field's target table.
  The identifiers of an import never collide with the source's,
  and the same document can be imported any number of times.
- **Fields** hold the stored, validated form of their type's options, with references as
  the stored form has them: a link's `targetTableId`, the `linkFieldId` and
  `targetFieldId` of a lookup or rollup, and a formula's `{field id}` tokens and
  `fieldIds`. The options of a lookup or rollup also carry the derived `targetType` and
  `targetOptions`, and those of a formula `resultType` and `derived`; the import recomputes
  them when it prepares the field.
- **Views** are the shared views of the table, in order, with `name`, `kind`, `locked` and
  the stored `config`: columns, sorts, groups, filters, summaries, colour rules, the
  kanban, calendar and gallery settings, and the form configuration with its fields,
  labels, conditions and appearance.
- **Pages** are the pages of the base that are not drafts, in order, with their
  [document](PAGES.md). A page for chosen roles is included when the person who exports
  sees it, and keeps them in `roles`. It names tables, fields, views and pages by the identifiers of the
  template. The key is left out when there are none. Versions of a page are not exported.
- **Records** are the values users set, keyed by field id, exactly as stored. A link names
  the records it points at by the record ids *of the document*. A record identifier is
  unique within its table and may be reused in another table.

## 4. What a document never holds

A template describes what a base is made of, never who uses it or what opens it.

- **Credentials.** Sessions, passwords, setup tokens and API tickets are not part of a
  base and are never read for an export.
- **Publication links.** A published form's link (`deskdb.form_links`: the token hash,
  the sign-in requirement, the response cap and count) is a credential to a view, not a
  part of it. The *form configuration* is exported; the publication is not. An imported
  form is a form view that nobody can reach until it is published again.
- **Workspace identities.** Nothing that names a user of the workspace is exported:
  - personal views (`owner_user_id`); only shared views are in a document;
  - the default value of a collaborator field, and any value of a collaborator field or
    of the `createdBy`/`lastModifiedBy` system columns in records;
  - filter clauses and colour rules of a view that compare a collaborator field with a
    user. Those clauses are removed; the rest of the filter stays. A rule whose filter
    would be left empty is removed with it;
  - drafts, and in the other pages the conditions that compare a field about people with a
    chosen user, and the default of a person variable. A condition on "the person who
    looks" names nobody and stays.
- **Files.** Attachment values point at blobs in storage outside the database; they are
  never in a document, in the field's default or in a record.
- **Trash.** Nothing in the trash is exported, and a base in the trash cannot be
  exported.

An import does not trust the document on any of this either: a record that carries a
value for a collaborator, attachment or computed field is refused, and a collaborator
field's default is dropped rather than read.

## 5. The sample-data policy

Sample data is **optional on both sides**, and says so in the document.

- **Export.** Without `includeRecords` the document has `includesRecords: false` and no
  `records` at all: it is a structure to fill. With `?includeRecords=true` every table
  carries its records, reduced to what §4 allows: values users set, links to records of
  the same document, and nothing computed (formulas, lookups and rollups are recomputed
  on import), no files, no members. Auto-numbers are handed out afresh by the new
  tables' own sequences, and created/changed times and users stay behind.
- **Import.** Records are stored only when the request says `includeRecords: true`; a
  document with records imported without it gives the same structure and no records.
  The imported rows keep their values, not their identifiers: every record gets a fresh
  id and every link is rewritten to name the imported records.
- **Consequence.** A base whose records *require* a value from a non-portable field (a
  required collaborator field, a required attachment) cannot carry its records into
  another base; the import says which field is required and nothing is created. Export
  the structure without the records instead. A required collaborator field that relied
  on its default stays required in the import and has no default there; give it one, or
  make it optional, in the new base.
- **Built-in starters never include records** (§2).

## 6. Import: validation, order, atomicity

`tables.Service.ImportTemplateTx` runs inside the transaction `bases.Service.createBase`
opens for the base row and the schema, exactly where the starters run. Everything is
checked before anything is written, and what the checks cannot see the database and the
field types check as the fields are stored; any refusal rolls back the base row, the
schema, the tables, the columns, the fields, the views and the records together.
PostgreSQL rolls DDL back, so nothing of a refused import remains (the integration test
counts bases, tables, fields, views and schemas before and after).

1. **The document as a whole** (`planTemplate`): the version; one to 200 tables; table and
   field identifiers present and unique across the document, and no identifier shared
   between a table and a field; names valid and unique within a table; every field type
   registered and its options valid for that type; one to `maxFields` fields per table;
   at most 50 000 records.
2. **Every reference a field makes** (`templateReads`): a link's target table is in the
   document; a lookup's or rollup's link is a link field of the same table and its target
   is a field of the table that link points at; a formula's references, read from the
   `{…}` tokens rather than from the stored `fieldIds`, name fields of its own table and
   never itself. Fields that read each other in a loop are refused here too.
3. **Records** (`planRecords`): each record has an identifier unique within its table.
   Every value is keyed by a field of the record's table that a template may carry.
   Each link names a record in its target table. Import rewrites the field keys and
   link values and preserves ordinary values, including text that matches a source ID.
4. **Creation order.** Every identifier is allocated first. Then the tables are created
   with the fields that read nothing; then the fields that read others follow in a
   topological order (`orderTemplate`), each once everything it reads is stored, so a
   lookup meets its link, a formula meets the fields it computes from, and a rollup in
   one table can read a formula in another. The template's field order is restored
   afterwards, as the display order. The views come next, each remapped to the new field
   ids and checked by `views.ImportTx` as a saved view is: sorts, filters, groups,
   kanban, calendar, gallery, summaries and colour rules are refused when they name a
   field the table does not have, and so is a form that hides what the table requires.
   One difference to saving a view: a column order or hidden list that names a missing
   field is refused rather than dropped, because a broken template should not quietly
   become a different view. A table whose template has no views gets the default grid.
   Then the pages (`pages.ImportTx`): every reference gets its new id, and records named by
   a filter or a variable too when they are imported. What the template does not have, such
   as an automation or a page that was a draft, gets an identifier nothing has, so the page
   shows a problem there and never names something else. The same holds for a
   page that no longer fitted its tables when it was exported, such as a chart over a field
   that became a text. A document that is wrong in itself, such as one with an unknown
   block, is refused.
5. **Records** (`records.CreateBatchesTx`): the first pass validates required values
   including links and inserts every table's rows. The second pass checks link target
   membership and writes the edges. A link can name a row in a later table, and two
   tables can link to each other.
6. **Audit.** The base's `base.create` entry records `imported: true`, the number of
   tables and the number of records; a starter's records its `template` id.

An import creates a **new** base. Adding a document's tables to an existing base is not
part of this version (§9).

## 7. Checks

- `go test ./internal/tables/` covers `CopyIDs` with record ids, the removal of member
  clauses from a view configuration, and the creation order, including a refused loop.
- `go test ./internal/formulas/` covers reading a formula's references.
- `go test ./internal/integration -run 'TestStarterBases|TestTemplate'` covers, against
  PostgreSQL: the four starters, a refused unknown starter and a stranger's refused
  request; a round trip of a base with two linked tables, a lookup, a rollup, two chained
  formulas, select options and their defaults, a unique field, a collaborator field, a
  grid with sorts, groups, a filter and a column order, a locked kanban, a published
  form with a condition and a personal view, and records with links between the tables.
  It checks that nothing of the source's identifiers, of the member, or of the
  publication reaches the copy, that computed fields compute the same from the copy's
  own records, that the copy re-exports to the same document, and that the same document
  imports again with and without the records. It then breaks the document in nineteen
  ways and checks that each is refused with `422`, and that no base, table, field, view
  or schema is left behind. Export and import by a stranger are `404`, anonymously `401`.
- `pnpm test` in `web` covers reading a template file (`templates.test.ts`), the import
  field in the create-base dialog (`WorkspacePage.test.tsx`) and the export menu on the
  overview (`BaseOverviewPage.test.tsx`).

## 8. Limits

- A document is capped at 200 tables, 300 fields per table and 50 000 records; a larger
  one is refused, not truncated.
- An uploaded document is at most 25 MiB, as an imported file is; a larger one is refused
  with `413`.
- The import is one transaction. A very large document holds its locks for as long as it
  runs; the caps keep that bounded.
- The export reads records page by page in one repeatable-read snapshot, so a base being
  edited while it is exported gives the state of one moment.

## 9. Not in this version

- Importing into an existing base (merging tables) and choosing a subset of tables.
- Exporting a starter as a document from the server; the starters are schemas in code.
- Column widths and other per-user view state are exported when they are part of a
  shared view's configuration, as the grid's column sizes are; nothing else is
  per-user in a shared view.
