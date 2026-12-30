# Pages

A base can have **pages** besides its tables: a page puts blocks on a grid, such as headings,
text and links. This document describes how a page is stored, checked and changed. The code is in
`internal/pages`; the kinds of block are in `internal/pages/blocks`, one file each.

## The document

What a page shows is one JSON document:

```json
{
  "version": 1,
  "variables": [ { "name": "status", "type": "select", "tableId": "…", "fieldId": "…" } ],
  "blocks": [
    { "id": "b1", "type": "heading", "x": 0, "y": 0, "w": 12, "h": 1, "props": { "text": "Open orders" } }
  ]
}
```

- The grid has 12 columns. `x` and `w` count columns, `y` and `h` count rows. Blocks do not overlap.
- A block's `id` is unique in its page. `props` depend on the `type`.
- A **variable** is a value of one visit, that some blocks set and others use. In a filter,
  `{"var": "status"}` stands in the place of a value. `me`, `today` and `now` are always there.
- Documents name tables, fields, views, automations and pages by **id**, never by name.
- At most 40 blocks and 64 KB, at most 200 pages in a base.

`GET /api/v1/page-blocks` lists the kinds of block with a summary, the JSON Schema of their props
and an example.

## Endpoints

| Request | What it does | Action |
| --- | --- | --- |
| `GET /bases/{id}/pages` | The pages you see, in order, without documents | `page.read` |
| `GET /pages/{id}` | One page with its document | `page.read` |
| `POST /pages/{id}/data` | The data of its blocks, see [below](#the-data-of-blocks) | `page.read` |
| `POST /bases/{id}/pages` | Adds a page at the end | `page.write` |
| `PATCH /pages/{id}` | Changes name, icon, document or access | `page.write`; access also `page.access` |
| `PUT /bases/{id}/pages/order` | Sets the order: the ids of all pages you see | `page.write` |
| `DELETE /pages/{id}` | Moves the page to the trash | `page.write` |
| `GET /pages/{id}/versions`, `…/versions/{version}` | The history of a page | `page.write` |
| `POST /pages/{id}/versions/{version}/restore` | Takes back an older version | `page.write` |

`PATCH` takes the whole `document`, or `operations` that change it step by step:

| `op` | Needs | Does |
| --- | --- | --- |
| `add` | `block` | Adds a block. With an empty `id` it gets the next free one. |
| `move` | `blockId` and some of `x`, `y`, `w`, `h` | Moves or resizes it |
| `remove` | `blockId` | Takes it away |
| `set` | `blockId`, `props` | Changes the props it names; others stay, and `null` removes one |
| `setVariables` | `variables` | Replaces all variables |

The steps run in order, and only the result is checked, so two blocks can trade places. With
`baseVersion` the change is refused with 409 when the page has another version by now.

## Buttons

A `button` block has a `label`, a `style` (`primary`, `normal`, `danger`), an
optional `confirm` question, an optional `tableId` with a `record` variable,
and one `action`:

| `action.type` | Settings |
| --- | --- |
| `create_record` | `values`: a list of `fieldId` and `value` |
| `update_record` | `values`, for the record of `record` |
| `open` | one of `pageId`, `viewId` or `openRecord` |
| `set_variable` | `variable` and `value` |
| `run_automation` | `automationId`, an automation with the [button trigger](AUTOMATIONS.md#the-button-trigger) |

A `value` is fixed or `{"var": name}`. Only `run_automation` is pressed on the
server; the other actions use the normal APIs with the viewer's rights.

## Checks

Every write of a document is checked against the base: the grid, the props of each block, that
every id exists, that filters and orders work on their table, that every variable is declared and
fits the field it is compared with, and that a variable's `default` is a value of its type. If anything is wrong, nothing is saved. The answer is 422 with **all** problems in
`problems`, each with a `code`, the `blockId`, the `path` and a sentence that says what to do.

`?dryRun=true` checks and saves nothing. The answer is 200 with the page as it would be stored,
and its `problems`.

A page never holds up the rest of its base. When a table, field, view, automation or page that
it uses goes away, the page stays and has problems. `GET /pages/{id}` lists them to people who
may change the page. The name, icon, access and order can be changed all the same. When the
document changes, its problems have to be fixed.

## The data of blocks

`POST /pages/{id}/data` answers all blocks that show data, in one request:

```json
{ "variables": { "status": "optOpen" }, "blocks": ["b2"], "cursors": { "b2": "…" } }
```

Every part may be left out. Without `blocks`, all of them are answered. The answer has one entry
for each block, and `ok` says whether it has data:

```json
{ "blocks": {
    "b2": { "ok": true, "tableId": "…", "fieldIds": ["…"], "records": [], "next": "…" },
    "b3": { "ok": false, "code": "not_available" } } }
```

| `code` | Means |
| --- | --- |
| `not_available` | You may not see it, or it is gone. The answer does not say which. |
| `timeout` | The block took too long. The others are answered all the same. |
| `invalid` | The block no longer fits its table. People who may edit the page also get a `message`. |
| `error` | Something went wrong; the server's log says what. |

The data is read with **your** rights, see [PERMISSIONS.md](PERMISSIONS.md#pages). A condition, an
order or a column on a field that you do not see is left out, as in a view. When a field is gone,
people who may edit the page find what was left out in `dropped`.

A block takes at most 6 seconds and a page 12. Four blocks are read at the same time, two on the
`pi` profile.

### Variables

A variable that is left out has its default. `null`, an empty text and an empty list mean
**unset**, also when there is a default. A condition on an unset variable matches everything.

| Type | A value |
| --- | --- |
| `text` | Text of at most 1000 characters |
| `number` | A number |
| `checkbox` | `true` or `false` |
| `date` | `"2026-01-31"` |
| `dateRange` | `{"from": "2026-01-01", "to": "2026-01-31"}`; one end may be absent |
| `select` | The id of an option, or a list of them |
| `person` | The id of a member |
| `record` | The id of a record |

- A value that does not fit counts as unset. So does a record that you do not see, and an option of
  a field that you do not see in clear. `ignoredVariables` names such variables, without a reason.
- `me`, `today` and `now` come from the server. A value given for them is not used.
- Days are those of the workspace's time zone. Compared with a date and time, a day is the whole
  day.
- With a range, "is" means within it and "is not" outside it. Before and after look at its start
  and its end.
- With several options, "is" matches any of them and "is not" none of them.

### The view block

`view` shows a shared view with its filter, search, order and columns. Its own `filter` narrows the
view further and may use variables. The answer has `tableId`, `viewId`, `name` and `kind`, and a
page of records. A form, a chart, a tree and a network come without records: they read their own
data.

### The totals block

`totals` adds up the lines of one record, such as a bill of materials: a product has lines, and
each line has a quantity and links to a part. The mass of the product is the sum of quantity times
the mass of each part, and so are its price and every other number of the parts. One block does
this for all of them, without a lookup or a rollup for each.

```json
{ "tableId": "Products", "record": "product",
  "linesTableId": "Bill of materials", "recordLink": "Product", "weightField": "Quantity",
  "itemsLink": "Part", "itemsTableId": "Parts",
  "divideByField": "Pieces", "unitLabel": "Per piece",
  "groups": [{ "name": "Cost", "fieldIds": ["Price", "Customs duty"] }],
  "fields": [{ "fieldId": "Mass", "unit": "kg", "reference": 2.5 }] }
```

(The names stand for ids here.)

| Property | Means |
| --- | --- |
| `record` | A `record` variable of `tableId`. For a fixed record, declare a variable with a `default`: a copy of the base then names its own record. |
| `linesLink` or `recordLink` | The link between the record and its lines. `linesLink` is a field of the record's table, `recordLink` one of the lines. |
| `weightField` | What each line counts: a number, or a formula that gives one. |
| `itemsLink` | The link from a line to its item. A line with several items counts for each of them. |
| `fieldIds` | The number fields of the items, in order. Without it, all of them in the order of the table. |
| `per` | What the numbers of an item are for: 100 for a price per 100 pieces. |
| `divideByField` | A number of the record that gives a second column, such as the amount per piece. |
| `groups` | Headings, all but the first folded. Fields in no group come last. |
| `fields` | A `unit` to show, and a `reference`: the amount that is 100 percent. With `divideByField` it is compared with the divided amount. |
| `hide` | `empty` hides fields without any value, `zero` also those whose total is 0. A button shows them. |

- Numbers are exact decimals. A result without an end, such as a third, has ten decimals.
- A line without a weight or without an item is not counted; the answer says how many, in `skipped`
  of `lines`. Records in the trash are not counted.
- A missing value is never taken for 0. `missing` says how many of the counted lines have none for
  a field, and `total` is `null` when no line has one.
- Without a value above 0 in `divideByField` there are no amounts per unit and no percentages.
- Whoever does not see one of the three tables, a link or the weight gets `not_available`. A number
  of the items that they do not see is left out. Personal data is added up only for people who see
  it in clear.
- A weight whose formula reads linked records works for up to 5000 lines.

## Who sees a page

`access` is `base` (everybody who may read the base) or `draft` (its creator only). `roles` is
reserved and refused for now. Only its creator can make a page a draft.

What a page names is narrowed for each reader, see
[PERMISSIONS.md](PERMISSIONS.md#pages).

## Versions and undo

Each change of the name, the icon or the document is a **version** with its author, time and
source. The newest 100 versions stay, and every version of the last 30 days. Access and order
have no versions.

Creating, changing, trashing and restoring a page is also a
[change set](API.md#change-sets-and-undo), with its id in the `DeskDB-Change` header. Undo puts
back only the parts the change touched. When one of those was changed again since, the undo is
refused with 409, and restoring a version is the way back. An undo and a restored version are
new versions themselves. Neither is refused because the base has changed: the page then has
problems.

## Copies

Snapshots and forks hold the pages and their versions; in a fork every id is the copy's own
([SNAPSHOTS.md](SNAPSHOTS.md)). Templates hold pages that are not drafts
([TEMPLATES.md](TEMPLATES.md)).

## Adding a kind of block

Call `pages.Define` in an `init` function in `internal/pages/blocks`. Mark ids in the props
struct with the tags `ref` and `of`, as described at `pages.WalkRefs`: checks, imports and
narrowing find them there. Then run `make gen-api`.

A block that shows data also has a `Data` function. The comment at the top of
`internal/pages/data.go` shows how to write one. `Data` gets a `DataRequest`, and that is its only
way to data: `Table`, and from there `Page`, `Count`, `Record`, `Aggregate` and `View`; and `Totals`,
which reads across two links. These apply the viewer's rights, the variables and the time limit. A
block never gets a database, a service or the person, and a test fails when the package imports
one. `view.go` is the example to follow.
