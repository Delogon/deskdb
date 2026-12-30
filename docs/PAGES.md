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
- Documents name tables, fields, views, automations and pages by **id**, never by name. AI agents
  can write names, which the MCP tools turn into ids ([MCP.md](MCP.md#building-pages)).
- At most 40 blocks, 20 variables and 64 KB, at most 200 pages in a base.

`GET /api/v1/page-blocks` lists the kinds of block with a summary, the JSON Schema of their props
and an example.

## Templates

`internal/pages/templates` has five built-in pages: `task_tracker`, `crm`, `inventory`,
`time_series` and `team_directory`. Each has slots for tables and fields.

`templates.Match(list []tables.Table) []templates.Fit` says, for each template, whether the tables
fit (`Complete`), which table fills each slot (`Tables`), which field each placeholder
(`Fields`, keys such as `tasks.due`), what is missing and a `Score`. It only reads. A field fits
by its type; where the type says too little, such as a number that could be a price or a stock,
its name has to say it, in English or German.

| Request | What it does | Action |
| --- | --- | --- |
| `GET /bases/{id}/page-templates` | The templates, which tables each uses and what it would create | `page.write` |
| `POST /bases/{id}/page-templates/{templateId}` | Makes the page. With `createTables` the missing tables too; `tables` names the table of a slot | `page.write`; creating tables also `schema.edit` |

`Fit.Meant` says that a fit is complete and good enough to be proposed unasked: the task
tracker needs telling names, the small CRM one table named like contacts or deals, the inventory
and the team directory a table named like one. [Suggestions](guide/suggestions.md) then
offer the page to people with `page.write`, until a page (a draft too) has at least half of the
template's kinds of block over that table, or somebody hides the suggestion. The code is
`internal/pages/templates/suggest.go`.

Without `access` the new page is seen by everybody who may read the base; the web app asks for a
draft.

Tables and page are made in one transaction, through the same services as everywhere, so the
rights, the audit log and history apply. Undo takes the page back, not the tables. Names of pages,
blocks and created tables are English or German (`language`, else the person's own).

## Endpoints

| Request | What it does | Action |
| --- | --- | --- |
| `GET /bases/{id}/pages` | The pages you see, in order, without documents. With `?problems=true`, people who may change pages also get [what no longer fits](#checks) | `page.read` |
| `GET /pages/{id}` | One page with its document | `page.read` |
| `POST /pages/{id}/data` | The data of its blocks, see [below](#the-data-of-blocks) | `page.read` |
| `POST /bases/{id}/pages` | Adds a page at the end | `page.write` |
| `PATCH /pages/{id}` | Changes name, icon, document or access | `page.write`; access and roles also `page.access` |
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

A `danger` button always asks before it acts, with `confirm` or a question of its own. The
question of a button that writes names the record and the values that are written.

Anybody can write the address of a page, and with it the values of its variables. A button that
writes therefore also asks when its record or one of its values comes from the address and you
did not choose it yourself on the page. A button is disabled when the server did not use the
value of one of its variables.

A `value` is fixed or `{"var": name}`. A fixed value has the form the records API takes, and it
is checked against its field (or the variable of `set_variable`): a select field takes option
ids. A variable must fit the field:

| Variable | Fields |
| --- | --- |
| `text` | text, long text, email, URL, phone |
| `number` | number, rating |
| `checkbox` | checkbox |
| `date`, `today` | date |
| `now` | date and time |
| `select` | the select field the variable is about |
| `person`, `me` | collaborator |
| `record` | a link or reference to the variable's table |

Without a `value` the field is emptied.

The writes of `create_record` and `update_record` use the normal records API with the viewer's
rights. Only `run_automation` is pressed on the server.

The button is disabled, and says why, when pressing it could not work: the viewer may not change
records or one of the fields it sets, a field is hidden or gone, no record is selected, a
variable it writes is unset, or the automation is missing, not set up for the button or turned
off. A button never writes part of its values. The [data of the block](#the-data-of-blocks) says
what the server knows of this: `blocked` (`no_write`, `unavailable`, `read_only`, `invalid`,
`automation`, `automation_off`), and to people who may edit the page the `automation`'s name and
owner.

Copies keep option ids. A template names no member: a fixed person is taken out. An import
without records cannot keep a fixed record. Such a value has the problem `bad_value`, and the
button is disabled until somebody chooses again.

## Filters

A `filter` block is a control that sets one variable. It has `variable` and an optional `label`.
The variable's type decides the control:

| Type | Control |
| --- | --- |
| `select` | The options of its field |
| `person` | The members, and **Me**, which means whoever looks |
| `dateRange` | Today, last 7 or 30 days, this or last month, this year, or two dates |
| `text` | A search text |
| `checkbox` | Yes or no |
| `record` | A search for one record of its table, by the primary field |

Each choice is a step in the browser's history, so the back button undoes it. What somebody types
in a search or a date is one step, from the first value on.

Unset, a filter shows **Any**. Several blocks may set the same variable. `number` and `date`
variables have no filter, and `me`, `today` and `now` cannot be set. A date range chosen by name
is stored as its two days, so a shared link keeps those days.

## Forms

A `form` block adds a record to a table.

| Property | Meaning |
| --- | --- |
| `tableId` | The table |
| `title`, `submitLabel` | Optional texts |
| `fields` | 1 to 50 of `fieldId`, `label`, `help`, `required`, `default`, in order |
| `after` | `message` (with an optional `message`), `clear`, or `set_variable` |
| `variable` | For `set_variable`: a record variable of the table, set to the new record |

- A `default` is a fixed value or `{"var": name}`. The variable has to fit the field: a record
  variable fills a link or a reference to its table, a person a collaborator, and a select
  variable only its own field. A link takes only a variable. So a form beside a record filter
  creates records linked to the chosen one. In copies, a fixed value is treated like
  [one of a button](#buttons).
- Every field that the table requires without a default has to be in the form. Computed fields
  and file fields cannot be.
- The form is sent through the [records API](API.md) with your rights. A field that you may not
  change is not asked for. If you may not add records, the form says so. If such a field has a
  `default`, the form cannot be used: it would add something else than the page says. The data of
  the block has `defaults`, the number of fields that have one.
- `required` is asked for by the form. The table's own rules are checked by the server, as for
  every write. A form view's conditions and cover have no counterpart here
  ([FORMS.md](FORMS.md)).

## Checks

Every write of a document is checked against the base: the grid, the props of each block, that
every id exists, that filters and orders work on their table, that every variable is declared and
fits the field it is compared with, and that a variable's `default` is a value of its type. If anything is wrong, nothing is saved. The answer is 422 with **all** problems in
`problems`, each with a `code`, the `blockId`, the `path` and a sentence that says what to do.

A value that a block writes, or that a form starts with, and that is not one of its field has the
code `bad_value`.

A page can stop fitting its base later, when a field is deleted or changes its type. The page is
kept, and the block says what is wrong. A [template](TEMPLATES.md) with such a page can still be
imported. Only a document that is wrong in itself is refused, such as one with an unknown block or
two blocks in one place.

A document with more than 40 blocks is refused before anything else in it is looked at.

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

Every part may be left out. Without `blocks`, all of them are answered. People who may edit the
page can also send a `document` that is not saved: the answer is then about its blocks, which is
how the editor shows a change before it is saved. A block of it with problems is `invalid`. The answer has one entry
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

The data is read with **your** rights, see [PERMISSIONS.md](PERMISSIONS.md#pages). An order
or a column on a field that you do not see is left out, as in a view. So is a condition, but never
in silence, because the block then shows more than its filter says:

- `list`, `board`, `gallery` and `view` answer `"filterIncomplete": true`, and the page shows "Some
  filters do not apply to you." The answer does not say which condition, or whether its field is
  hidden or gone.
- `metric` and `chart` answer `not_available`: a number over other records would be wrong.

When a field is gone, people who may edit the page find what was left out in `dropped`.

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
| `person` | The id of a member, or `"me"` for whoever looks |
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
data. Their answer has `filter` instead, the block's filter with the values of the variables in
it, for those reads.

### The totals block

`totals` adds up the lines of one record, such as a bill of materials: a product has lines, and
each line has a quantity and links to a part. The mass of the product is the sum of quantity times
the mass of each part, and so are its price and every other number of the parts. One block does
this for all of them, without a lookup or a rollup for each. The block grows with the groups that
are open.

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

## Charts and numbers

`chart` and `metric` count and add up the records of a table, with the aggregations of
[chart views](guide/charts.md). Both take a `filter` with variables. Both answer with `tableId`.

A `chart` has a `title`, a `type` (`bar`, `stackedBar`, `line`, `area`, `pie`), a `groupBy`
field (date, date and time, single select, checkbox or text) and one to three `values`, each
`{"fn": "count"}` or `{"fn": "sum", "fieldId": "…"}` (`average`, `min`, `max`). `splitBy` adds a
series per value of a single select, checkbox or text field. A date axis takes `bucket` (`auto`,
`minute` to `year`) and `range` (`day`, `week`, `month`, `year`, `all`, counted back from now)
in the workspace's time zone. A pie takes one count or sum without `splitBy`. An axis without
dates shows the 100 largest groups. Everybody can show the numbers as a table.

A `metric` shows one number: a `label`, an `aggregate` as above, and optionally `format`
(`number`, `currency` with `currency`, `percent`, `duration` in seconds; left out, that of the
field). `percent` writes 12 as 12 %. Numbers from 10,000 on are abbreviated; the full one is
the title. `compare` puts a second number beside it:

- `{"period": "month", "dateFieldId": "…"}` (`day`, `week`, `month`, `quarter`, `year`): the
  number is that of the current calendar period up to now, and it is compared with the whole
  period before. Records dated later than now do not count; with a date without a time, all of
  today counts. Periods are those of the workspace's time zone, and weeks start on Monday.
- `{"filter": {…}, "label": "Open"}`: the same aggregate over the records of another filter.

A number over a field that you get in a reduced form is `not_available`, and groups that are
too small to show about [personal data](guide/personal-data.md) are left out. On a
[large table](guide/large-tables.md) a count is "about" (no filter) or "over 10,000" (with a
filter). Sums and averages there have the block's time limit.

### The blocks of records

`list`, `board`, `record` and `gallery` show the records of one table (`tableId`). All take a
`title`. `list`, `board` and `gallery` take a `filter`, a `sort`, a `pageSize` and `select`, a
record variable that a click on a row or card sets.

| Block | Its own properties |
| --- | --- |
| `list` | `fieldIds` (the columns, 1 to 30), `editable` |
| `board` | `groupFieldId` (a single select or collaborator field), `fieldIds`, `coverFieldId`, `editable` |
| `gallery` | `titleFieldId`, `imageFieldId`, `fieldIds` (at most 4), `fit` |
| `record` | `record` (a record variable; for a fixed record, one with a `default`), `fieldIds` (1 to 50, in order), `imageFieldId`, `layout` (`top`, `side`), `columns` (1, 2), `hideEmpty`, `editable` |

- The answer has `tableId`, `fieldIds` (those you see), `records` and `next`. The primary field
  is always read, because it names a record.
- `editable` only offers editing. Whether you may write is decided as everywhere else, when the
  record API is called.
- A field that you do not see is left out. A board whose `groupFieldId` you do not see is
  `not_available`.
- "Open record" shows the record drawer of the table, on the page.
- A block follows its table: changes by others arrive without a reload.

A write made on a page has the source `page` in the record history. The web app says so with the
header `DeskDB-Source: page`; it counts only for a session, so an API token stays `api` or `mcp`.

## Who sees a page

| `access` | Who sees it |
| --- | --- |
| `base` (default) | Everybody who may read the base |
| `roles` | The roles in `roles` (`editor`, `commenter`, `viewer`), and always owners, admins and the page's creator |
| `draft` | Its creator only |

- The role that counts is the person's role **in the base**. Who loses it loses the page.
- To everybody else the page is not found: not in the list, the search, the trash, the list of
  changes or realtime. A template that somebody exports has the pages of `roles` that they see,
  with their roles; drafts are never in a template.
- Changing who sees a page takes `page.access`, which an API token has with `manage`. Only the
  creator can make a page a draft, and publishes their own draft the same way. Nobody can take
  away their own sight of a page.
- The roles of a page go with snapshots, forks and templates.
- The access decides who opens a page, not what its blocks show: that is narrowed for each reader,
  see [PERMISSIONS.md](PERMISSIONS.md#pages).

In the web app the list of pages is in the header of a base ("Pages") and on its overview, where
people who may change pages also see which pages no longer fit the base, and why.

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

## The editor

"Edit page" opens the editor, for people who may edit the page; its address has `edit=1`. The
[guide](guide/pages.md) says how to use it. The code is in `web/src/pages/base/editor` and is
loaded only when it is opened.

- The editor holds the document until "Save", which writes one version with `baseVersion`. After
  a pause in typing it sends a dry run and shows each problem beside its property.
- When somebody else saves in between, a page without changes follows. With changes, the editor
  shows what the other version changed, and you take it or keep yours. Nothing is merged.
- The forms are made from the JSON Schema of the props: `x-ref` gives a picker, `x-of` says which
  table a field is from. A new kind of block therefore has a form at once. Its name, its purpose
  and the names of new properties are texts in `web/src/locales/pages`, and a test asks for them.
- `hints.ts` holds what a schema cannot say, such as which fields a chart can group by, and
  `defaults.ts` what a new block starts with. Both may be left out.
- In the editor only filters react. A button does nothing there, and nothing can be edited in a
  block.

## Copies

Snapshots and forks hold the pages and their versions; in a fork every id is the copy's own
([SNAPSHOTS.md](SNAPSHOTS.md)). Templates hold pages that are not drafts
and that the person who exports sees ([TEMPLATES.md](TEMPLATES.md)).

## Adding a kind of block

Call `pages.Define` in an `init` function in `internal/pages/blocks`. Mark ids in the props
struct with the tags `ref` and `of`, as described at `pages.WalkRefs`: checks, imports and
narrowing find them there, and so do the names that agents write. A value of a field, such as what
a button writes, has `of` with the property of the field, so that agents can give select options by
name. Then run `make gen-api`.

A block with fixed values in its props (a value for a field, typed `any`) lists them in
`Values`, so that templates can clear people and give records their new ids.

A block that shows data also has a `Data` function. The comment at the top of
`internal/pages/data.go` shows how to write one. `Data` gets a `DataRequest`, and that is its only
way to data: `Table`, and from there `Page`, `Count`, `Record`, `Aggregate` and `View`; and `Totals`,
which reads across two links. These apply the viewer's rights, the variables and the time limit. A
block never gets a database, a service or the person, and a test fails when the package imports
one. `view.go` is the example to follow.
