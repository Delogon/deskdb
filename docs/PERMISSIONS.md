# Permissions

Every member of a workspace has one of five roles. The role decides what the
member may do with everything in the workspace, unless an owner or admin
narrows it in a base (see [Granular permissions](#granular-permissions)). This page is the reference;
`internal/authz` holds the same matrix in code, and
`TestTheRoleMatrix` pins it.

## Roles

| Role      | In short                                                        |
| --------- | --------------------------------------------------------------- |
| Owner     | Everything, including making, changing and removing owners.     |
| Admin     | Everything except touching owners.                              |
| Editor    | Changes records and the structure: bases, tables, fields, views.|
| Commenter | Reads everything and comments on records.                       |
| Viewer    | Reads everything.                                               |

Every role may also keep personal views, export what it can read, and leave
the workspace.

## The matrix

Each endpoint checks exactly one action before it reads or changes anything.
A role allows an action or it does not; nothing else is consulted.

| Action             | What it covers                                                                       | Owner | Admin | Editor | Commenter | Viewer |
| ------------------ | ------------------------------------------------------------------------------------ | :---: | :---: | :----: | :-------: | :----: |
| `workspace.read`   | See the workspace, its members, bases, tables, fields, shared views, records and their history, attachments, search, overview and trash | ✓ | ✓ | ✓ | ✓ | ✓ |
| `workspace.update` | Rename the workspace                                                                 | ✓ | ✓ |   |   |   |
| `members.manage`   | Change a member's role, remove a member; invite by email or link, resend and revoke invitations; set base roles and table and field rules | ✓ | ✓ |   |   |   |
| `schema.edit`      | Create, rename, reorder and duplicate bases, tables and fields; convert fields; manage select options; import a base template | ✓ | ✓ | ✓ |   |   |
| `schema.delete`    | Trash bases, tables and fields                                                       | ✓ | ✓ | ✓ |   |   |
| `views.edit`       | Create, change, lock, reorder, duplicate and remove views shared with the workspace, including a form's questions | ✓ | ✓ | ✓ |   |   |
| `views.personal`   | The same for one's own personal views                                                | ✓ | ✓ | ✓ | ✓ | ✓ |
| `records.write`    | Create and change records; upload and remove attachments; submit a form from inside the app | ✓ | ✓ | ✓ |   |   |
| `records.delete`   | Delete records (they go to the trash)                                                | ✓ | ✓ | ✓ |   |   |
| `comments.write`   | Comment on records, and change or delete their own comments (docs/COMMENTS.md); admins also delete anyone's | ✓ | ✓ | ✓ | ✓ |   |
| `share.manage`     | Publish and revoke read-only view links and public forms                             | ✓ | ✓ |   |   |   |
| `webhooks.manage`  | Create, change, rotate and delete a base's webhooks; read their delivery log; redeliver ([WEBHOOKS.md](WEBHOOKS.md)) | ✓ | ✓ |   |   |   |
| `data.import`      | Preview and run an import into a table                                               | ✓ | ✓ | ✓ |   |   |
| `data.export`      | Export a table or view, export a base template                                       | ✓ | ✓ | ✓ | ✓ | ✓ |
| `trash.restore`    | Restore from the trash                                                               | ✓ | ✓ | ✓ |   |   |
| `trash.purge`      | Delete from the trash for good                                                       | ✓ | ✓ |   |   |   |
| `security.manage`  | Require two-factor authentication of the workspace's members                         | ✓ |   |   |   |   |
| `automations.manage` | Create, change, turn on or off and delete a base's automations, and read their run history, start test runs and replace a webhook trigger's URL (docs/AUTOMATIONS.md) | ✓ | ✓ | ✓ |   |   |
| `audit.read`       | Read and export the workspace audit log ([`AUDIT.md`](AUDIT.md))                      | ✓ | ✓ |   |   |   |
| `snapshots.manage` | Take, list, restore, fork and delete the snapshots of a base ([`SNAPSHOTS.md`](SNAPSHOTS.md)) | ✓ | ✓ |   |   |   |
| `pgconn.own`       | Make, list, describe and revoke one's own read connections to a base, and set a new password for them ([`POSTGRES.md`](POSTGRES.md#read-connections)). Making one and a new password also need a recent sign-in, so no API token can do either | ✓ | ✓ | ✓ | ✓ | ✓ |
| `pgconn.manage`    | See, describe and revoke everyone's read connections to a base; include personal data in one's own | ✓ |   |   |   |   |
| `page.read`        | List and open the pages of a base ([PAGES.md](PAGES.md)); chosen roles and drafts narrow this | ✓ | ✓ | ✓ | ✓ | ✓ |
| `page.write`       | Create, change, reorder and trash pages; read and restore their versions             | ✓ | ✓ | ✓ |   |   |
| `page.access`      | Change who sees a page                                                               | ✓ | ✓ | ✓ |   |   |

An import that creates new fields also needs `schema.edit`, which every role
with `data.import` has.

## By object

| Object      | Owner, Admin                   | Editor                         | Commenter            | Viewer               |
| ----------- | ------------------------------ | ------------------------------ | -------------------- | -------------------- |
| Workspace   | read, rename, manage members   | read                           | read                 | read                 |
| Bases       | create, change, trash, template| create, change, trash, template| read, export template| read, export template|
| Tables      | create, change, trash          | create, change, trash          | read                 | read                 |
| Fields      | create, change, convert, trash | create, change, convert, trash | read                 | read                 |
| Views       | shared and personal            | shared and personal            | personal only        | personal only        |
| Pages       | read, create, change, trash    | read, create, change, trash    | read                 | read                 |
| Records     | read, write                    | read, write                    | read                 | read                 |
| Comments    | write                          | write                          | write                | read                 |
| Share links | publish, revoke                | —                              | —                    | —                    |
| Webhooks    | create, change, delete, log    | —                              | —                    | —                    |
| Forms       | edit, publish, revoke, submit  | edit, submit                   | —                    | —                    |
| Imports     | yes                            | yes                            | —                    | —                    |
| Exports     | yes                            | yes                            | yes                  | yes                  |
| Trash       | list, restore, purge           | list, restore                  | list                 | list                 |
| Automations | manage, read runs              | manage, read runs              | —                    | —                    |
| Audit log   | read, export                   | —                              | —                    | —                    |

Restoring or purging one's own personal view from the trash counts as
`views.personal`, so every role may do it.

An automation runs as its owner, the last member who set it up or turned it
on, with the owner's role at the time of the run. If that role no longer
allows `automations.manage`, the run fails; each action is also held to the
owner's role, so a run may write records only where the owner may.

## Members

- Owners and admins change roles and remove members (`members.manage`).
- Only an owner may make someone an owner, or change or remove an owner.
- A workspace always keeps an owner: the last owner can be neither demoted
  nor removed, and cannot leave. Concurrent requests are serialised, so two
  owners leaving at once leave one behind.
- Anyone may leave (`POST /workspaces/{id}/leave`, or removing oneself).
- Owners and admins invite people by email or with a link. Only an owner may
  invite an owner, and a link never makes anyone an owner. An invitation stops
  working when its maker may no longer give its role. See
  [`INVITATIONS.md`](INVITATIONS.md).

A change takes effect on the member's next request: every request reads the
role afresh. Realtime connections of a removed member close within the
30-second recheck. Open web app sessions learn of the change from the
workspace's realtime event and show the new controls.

## Granular permissions

Below the workspace role, an owner or admin may narrow access inside one
base. The **Permissions** screen of a base (the shield in the base header)
sets three things:

- **Base roles.** A member whose workspace role is editor, commenter or
  viewer may have another of those three roles in one base. It replaces the
  workspace role there, for every action on the base's tables, fields,
  views and records. Owners and admins keep their role in every base. A base
  role goes when the member leaves the workspace.
- **Table rules.** For each of editor, commenter and viewer, a table is
  *edit* (as the role allows) or *hide*.
- **Field rules.** For each of the three roles, a field is *edit*, *read-only*
  or *hide*. The primary field cannot be hidden, because linked records show
  it in other tables; hide the table instead.

Owners and admins are never narrowed: they see and change everything, which
is also how they manage the rules. A member is held to the rules of the role
they have in the base. Nothing is narrowed after an upgrade: the rules start
empty.

### What hiding means

A hidden table or field is treated as if it did not exist for that role. It
is not listed, not found by id (404, or "names a field that the table does
not have"), and its values never leave the server, in any of these:

- the table and field lists, the base overview, dependency previews;
- record pages and single records, filters, sorts, groups, summaries,
  colour rules and record search;
- exports, imports (a hidden or read-only field cannot be mapped), base
  template exports;
- record history: a change to a hidden field is left out, and an entry that
  changed nothing else is not listed;
- the base search, the trash (entries of a hidden table, and of a field a
  rule hides);
- realtime: a hidden table cannot be followed, and a connection that follows
  one is closed as soon as the rule changes; a connection opened with an API
  token instead loses that subscription, and receives only the values of the
  fields its owner may see (narrowed as soon as a field rule changes);
- the API with tokens, which sees what the token owner's role sees.

Hiding spreads to everything computed from what is hidden, so that no value
travels through it:

- a formula that reads a hidden field, and any formula that reads that one;
- a lookup or rollup of a hidden field, or through a hidden link;
- a link to a hidden table, or to a table whose primary field is hidden, and
  every lookup and rollup through it.

Their results and their errors are hidden with them.

### Views, forms and share links

- Saved views are shown to each member without the parts that name a hidden
  field: a filter condition, a sort, a column, a group or a form question on
  it is left out of the view's configuration, and the records show only
  visible values. A view's own filter on a hidden field is dropped for a
  member who cannot see the field, as the member may read every record of
  the table anyway.
- A personal view cannot name a hidden field.
- **Owners and admins manage share links.** Publishing and revoking view
  links and public forms needs `share.manage`, which only these two roles
  have. Editors can edit a form's questions but cannot publish or revoke it.
- A **published view link** shows what the **Viewer** role sees: a hidden
  column is not shown, and the view is not sorted by it. Its saved filter
  still applies to every field, so a link never shows more records than it
  did. A view of a table hidden from viewers is not served (404).
- A **published form** asks only fields the Viewer role may see, and refuses
  a value for any other. Read-only rules do not apply to it: a form exists so
  that people outside add records, with the questions its editor chose.
- A form inside the app asks only the fields the member may change.

### Pages

- A [page](PAGES.md) never widens what its blocks show: their data is read
  with the rights of the person who looks.
- `POST /pages/{id}/data` works out those rights once for all blocks. A block
  about a hidden table answers `not_available`, exactly like one about a table
  that is gone. Orders and columns on hidden fields are left out. Of a condition on a
  hidden field, a list says that some filters do not apply, not which. A
  number over a hidden field, or with a condition on one, is not computed.
- Personal data comes as in views: in clear, reduced or not at all. A field
  that comes reduced cannot be filtered, sorted or summed; a pseudonym can be
  grouped by and counted.
- A value of a page variable that the person could not have picked, such as a
  record of a hidden table, counts as unset.
- A page's document reaches a member without what names a hidden table, field
  or view: a block about a hidden table keeps its place and says nothing, and
  a condition, an order or a column on a hidden field is left out. A button, a
  number or a chart that names something hidden also loses its label or title,
  as that could say what is hidden.
- What is wrong with a page is told only to people who may change it. They
  see everything in the base, as a rule that narrows a member also refuses
  them `page.write` and `page.access`.
- A page is for everybody who may read the base, for chosen roles (owners,
  admins and its creator always too), or a draft
  ([PAGES.md](PAGES.md#who-sees-a-page)). To anybody else it is not found,
  also in the trash and the list of changes.
- A draft is visible to its creator only. To anybody else, owners included,
  it is not found, and its changes are announced to its creator alone.

### Read-only fields

The table and field lists mark a read-only field with `readOnly: true` and
`access: "read_only"`; the grid and the record drawer show it locked. A
change to its values is refused with 403 "Your role may only read the field
…", in record writes, attachment uploads and removals, imports and forms.
A field the member may not see is refused as one the table does not have.
Defaults of hidden and read-only fields still apply to new records, and
deleting a record keeps every value in the trash, so a restore brings the
whole record back.

### Structure of a narrowed base

While any rule narrows a role in a base, or the base holds personal data that
the member or token may not see, they cannot change the base's
structure, shared views, pages or share links: creating, changing, duplicating,
reordering or trashing tables and fields, editing shared views or pages, exporting
the base as a template or trashing the base answer 403. Each would change,
copy or name back something the member cannot see. Personal views and record
changes work as the role allows. `GET /bases/{baseId}` reports the caller's
`role` in the base and its `capabilities` there, without these actions, so the
app offers none of them; an open page says why it cannot be changed.

### Changing permissions

| Endpoint                                   | Action           |
| ------------------------------------------ | ---------------- |
| `GET /bases/{baseId}/permissions`          | `members.manage` |
| `PUT /bases/{baseId}/members/{userId}/role`| `members.manage` |
| `PUT /tables/{tableId}/permissions`        | `members.manage` |

`PUT /tables/{tableId}/permissions` replaces the rules of the table and of
all its fields; a field left out has no rule afterwards. Every change writes
an audit event (`permission.base_role`, `permission.table`; docs/AUDIT.md) and a
`permissions.changed` event on the base. Open web app sessions load the base
again when they receive it, and the realtime hub checks its connections at
once rather than at the next 30-second recheck. Every request reads the
rules afresh.

### For developers: the check functions

- Tables loaded for a member (`tables.Get`, `GetWithSchemaLock`,
  `GetForMetadataUpdate`) are already narrowed: `t.Fields` holds only the
  visible fields, and `t.Access` answers `FieldWritable`. A hidden table is a
  NotFound. Code that writes records and must keep hidden values intact uses
  `t.Unrestricted()` and never sends what it reads.
- **`tables.Service.Visibility(ctx, q, userID, tableID)`** is the check for
  anything that sends data about a table to a member outside a request:
  webhooks, notifications, the realtime API. It returns a `Visibility`:
  `Table` (may the user see the table at all; false for a non-member),
  `Field(id)`, `Writable(id)`, and `Values(map)` which drops hidden values
  from a record's values. A non-member or a missing table is an answer
  (`Table == false`), not an error.
- `tables.Service.AccessOf(ctx, q, userID, workspaceID, baseID)` returns the
  `*tables.Access` of a member in a whole base (`TableVisible`,
  `FieldVisible`, `FieldWritable`, `HiddenTables`, `HiddenFields`), and
  `PublicAccess` the access of a published view or form. A nil `*Access`
  narrows nothing.
- Notifications use it already: `permissions.NotificationVisibility` wraps
  `notifications.WorkspaceVisibility()` and is installed in
  `internal/app/app.go`. A notification about a hidden table or a record in
  it is not created, shows as unavailable in the inbox, and is left out of
  the digest (docs/NOTIFICATIONS.md).
- Webhooks send what their owner may see: `webhooks.Service.payloadFields`
  asks `Visibility`, so a hidden field (and anything computed from it) is
  left out of payloads and templates, a webhook whose owner's role hides the
  table is turned off like one whose owner left, as is a webhook whose owner
  is no longer allowed to manage webhooks (demoted below admin), and the
  table list of a
  `table.changed` payload leaves out hidden tables.
- Automations run as their owner and see the base as the owner's role does:
  their tables are loaded through `tables.Get` (validation and runs), and
  their record reads and writes go through the narrowed record service. An
  automation cannot name a table or field hidden from its owner, and a run
  that writes a field read-only for the owner fails with the 403 reason.
- `authz.Service.RequireIn` / `CheckIn` / `MembershipIn` are `Require` /
  `Check` / `Membership` for something inside a base: they apply the base
  role. `authz.Service.RulesIn` reads the stored rules of a role in a base.
- A new endpoint that reads a table through the loaders above inherits all
  of this. One that reads tables, fields or records another way must apply
  `Visibility` or `AccessOf` itself, and gets a leak test in
  `internal/integration/permissions_test.go`.

## Personal data

Fields can be marked as personal data (names, addresses, birthdays, salaries,
health notes). One mark and one permission replace hiding the same field role
by role and base by base. DeskDB does not make anything anonymous and does not
make a base compliant with any law: it keeps marked fields out of the answers
for people and tokens that have no reason to see them.

### The mark

- A field is marked on its own (`PATCH /fields/{id}` with `personalData`), or a
  table is marked as a whole (`PUT /tables/{id}/personal-data`), which covers
  all its fields, also those added later.
- A formula, lookup or rollup that reads a personal field is personal too, and
  so is a link or lookup that shows the primary field of a personal table. It
  spreads through the same dependency graph that hidden fields use.
- An owner or admin can mark a computed field `notPersonal` on purpose, for
  example an age band computed from a birthday. The field then shows its
  result to everyone, while what it reads stays hidden. Its options are left out
  of the answer for those who may not see personal data, because they would
  name the personal fields.
- Setting or removing a mark needs `schema.edit`. Before a field is marked,
  `GET /bases/{id}/personal-data/impact` says how many members will stop
  seeing personal data, and `GET /bases/{id}/personal-data` is the base page
  that lists flagged and suggested fields, the members who have the permission
  and the tokens that have the capability.
- Field and table answers carry `personalData` (own mark), `personal`
  (effective) and `personalAccess` (`clear`, `masked` or `pseudonym` for the
  requester; a hidden field is not listed). `personalHandling` says what a
  marked field gives to people without the permission. A table answer carries `hiddenPersonalFields`, the
  number of personal fields hidden from the requester.

### The permission

`sees = member permission AND token capability`.

- The member permission is `memberships.personal_data` (default off: new
  members do not have it). A base can say otherwise for one member
  (`base_roles.personal_data`, empty means the workspace setting applies).
  Owners and admins always have it, whatever is stored.
- The token capability is `personal` (see "Tokens and capabilities"). A
  session always counts as having it.
- A visitor of a published view or form never sees personal data.
- Endpoints: `PUT /workspaces/{id}/members/{userId}/personal-data` and
  `PUT /bases/{id}/members/{userId}/personal-data`, both need `members.manage`.

### What a person without the permission gets

The personal fields are hidden exactly like fields hidden by a rule: absent
from every answer, and refused in a filter, sort, group, summary or search.
This is done in one place, `tables.Access`
(`AccessForMember`, `internal/tables/access_personal.go`), so every path that
honours hidden fields honours personal data: record lists and single records,
views, search, export, record history and change sets, realtime messages, link
labels, comment and notification texts (checked again each time the inbox or
the digest is read, docs/NOTIFICATIONS.md), the trash, duplicating, field type
conversion, import previews, public views and forms, webhooks, automations,
the MCP tools and the command-line client (through the services).

A view whose filter or sort uses a hidden personal field is shown without
that part and carries `personalNotice`, so the app can explain it. Someone
who cannot see all personal data of a base that has some may not change its
structure, like a role with rules: every change to its tables and fields
(creating, renaming, describing, duplicating, adding, converting, removing and
restoring them from the trash), to its shared views and to its share links,
and the base template, are refused with 403. The answer names the cause: for
an API token whose owner has the permission, the missing capability
`personal`; for anyone else, the missing permission. Over MCP this refuses
`deskdb_create_table` and `deskdb_change_fields` in such a base.

### Reduced forms

Hiding is the default and the safest. A marked field of type text, e-mail,
phone or URL can give people without the permission one of two reduced forms
instead (`PATCH /fields/{id}` with `personalHandling`: `hidden`, `masked` or
`pseudonym`). Choosing more than hidden needs an owner or admin, because it
shows more; going back to hidden does not. The field dialog says in one
sentence what each form reveals. The reduced forms are not anonymous. They
say less than the value, no more.

- **Masked.** The answer shows that a value exists and nothing of it: the API
  returns `{"masked": true}` (an empty value stays empty), and the grid shows a
  fixed placeholder of the same length for every value. The only conditions
  are "is empty" and "is not empty", and the only summaries are count, empty
  and filled. There is no built-in partial mask. For "the last four digits",
  add a formula field and mark it as not personal data (an owner or admin
  decides that, because the formula then shows part of the value to everyone).
- **Pseudonym.** The answer shows a stable code per distinct value: `P-` and
  ten hexadecimal characters. The code is the start of an HMAC-SHA-256 of the
  value, under a key that HKDF derives from the instance key
  (`DESKDB_SECRET_KEY`) for this base and this field. The same value therefore
  has different codes in different fields and bases, a copy of a table or a
  fork of a base (new field and base ids) has new codes, and nobody without
  the instance key can recompute a code or find the value from it. People
  without the permission may group by the code, count distinct codes
  (summary `unique`, metric `distinct`) and filter with "equals this code" or
  "is not this code". They may not sort by it, search it or use "contains".
  Without an instance key a pseudonym cannot be chosen, and a field that has
  one stays hidden. Rotating the instance key gives new codes.
- **Offered for** text, e-mail, phone and URL fields. A computed field that
  reads a masked or pseudonym field stays hidden, because a formula over a
  mask means nothing and a formula over a code could rebuild the value. A link
  to a table whose primary field is personal also stays hidden.
- **Few distinct values.** A pseudonym on a field with fewer than 20 distinct
  values (a city, a department) shows how they are spread. The dialog says so
  and suggests hiding the field.
- **Aggregates.** Counting works. Sum, average, minimum and maximum over a
  personal number or date field are refused, because those fields are hidden.
  A group of fewer than five records is shown without its count
  (`countHidden`) when the grouping or any filter uses a field in a reduced
  form, and its summaries are left out too.
- **Where it applies.** The decision is made in `tables.Access` with the
  rest of personal data, and the record queries read the reduced form from
  it (`internal/tables/access_reduce.go`): record lists and single records,
  groups and summaries, exports, record history and change views, and
  realtime messages, webhook and automation payloads, which pass their values
  through `Access.Values`. The MCP tools and the command line get the same
  forms through those services.
- **Limits.** A pseudonym is still personal data. Someone who knows one
  person's record can find that person's other records in the same field by
  the code. With few records, or a field that is nearly unique, the codes
  point at people. Equality on a code is no oracle for a guessed value: the
  code cannot be recomputed without the key, and someone who gets the field
  reduced cannot write a guessed value into a record to have the server
  compute it for them (see "Writing without the permission"). A mask
  reveals that a value exists, which is itself personal when the field is
  "diagnosis". The key of a pseudonym field is a statement parameter of the
  queries that read it, so PostgreSQL statement logging that records
  parameters would expose it; see "Logging" in [SQL.md](SQL.md#logging).

When a file is imported, a sample of each column is checked for e-mail
addresses, phone numbers and IBANs, whatever the column is called, and the
preview proposes marking the new field as personal data
(`suggestedPersonal`). The proposal is only shown; the box stays unticked
until someone ticks it.

### Writing without the permission

Setting, changing or clearing a personal field needs what reading it in clear
needs: a member or token that gets the field hidden, masked or as a pseudonym
cannot write it, when a record is created or later, through the API, the web
app, an import, a bulk change or the MCP tools. The answer is 403 and says
which permission or capability is missing; a hidden field stays unnamed in it.
Otherwise the person's own record would show them a reduced form of a value
they chose, and a pseudonym, which is the same for a value whoever wrote it,
would answer whether anyone else has that value. Field defaults still apply to
records such a person creates. A published form may still ask for a personal
field: its visitor reads nothing back.

### Automations and webhooks

Creating or changing an automation or webhook that reads a personal field
(directly or through a computed one) needs the permission. Its payloads carry
personal fields only when it has `includePersonalData` on and its author has
the permission when it runs; when the author lost it, the fields are left out
and the run log says so (no values).

### Audit

`personal.flag_set`, `personal.flag_remove`, `personal.not_personal_set`,
`personal.not_personal_clear`, `personal.permission_give`,
`personal.permission_take`, `personal.export`, `personal.payload_set` and
`personal.handling_set` (the form changed; no value in it).
No entry holds a value (`TestPersonalEventsNeverCarryValues`).

### Known limits

- A unique personal field still answers "already exists" when a person without
  the permission creates a record with a value that is taken.
- A notification title is decided when the notification is made, for the
  recipient it is made for.
- Snapshots, forks and backups contain everything and stay with owners and
  admins.
- A saved view whose filter uses a field in a reduced form is shown to people
  without the permission without that condition, like for a hidden field.
- Templates do not carry the form a field gives: a field of an imported
  template starts as hidden.

## Tokens and capabilities

An API token acts for its owner, limited by its grants. A grant names one
workspace, optionally some of its bases, and the capabilities the token holds
there. Every action belongs to exactly one capability group
(`authz.GroupOf`, checked by `TestEveryActionHasACapability`):

| Capability | Shown as | Actions |
| --- | --- | --- |
| `read` | Read (always on) | `workspace.read`, `data.export`, `page.read` |
| `records` | Add and change records | `records.write`, `comments.write`, `data.import`, `views.personal` |
| `schema` | Change tables and fields | `schema.edit`, `views.edit`, `page.write` |
| `delete` | Delete and restore | `records.delete`, `schema.delete`, `trash.restore` |
| `manage` | Everything else your role allows | `workspace.update`, `members.manage`, `share.manage`, `webhooks.manage`, `automations.manage`, `audit.read`, `snapshots.manage`, `trash.purge`, `security.manage`, `page.access`, `pgconn.own`, `pgconn.manage` |

`records.delete` and `schema.delete` are split out of `records.write` and
`schema.edit`: the endpoints that delete (records, fields, tables, bases) check
them, a person keeps exactly the rights they had (each has the minimum role of
the action it came from), and a token can write records or change the schema
without being able to delete. Sharing a view needs `share.manage` and also
`views.edit`, so it takes `manage` and `schema`.

`personal` ("See personal data") is a sixth key that holds no action. It
decides whether personal fields come back in clear for the token
(`authz.PersonalData(ctx, workspaceID)`); it is off by default and only given
to a token by a person who may see personal data. The rule that reduces
personal fields comes with the personal-data work.

A request with a token may do what **all** of these allow: the owner's current
role, the capabilities of the grant for the workspace, and the grant's base
list.

- A workspace outside the grants is answered as if it did not exist (404).
- A grant with `baseIds` reaches only those bases. Everything inside another
  base answers 404. Such a grant cannot hold `manage`, and allows no
  workspace-level action beyond reading the workspace's name and listing the
  granted bases (`GET /workspaces`, `GET /workspaces/{id}`, the base list):
  the members, invitations, audit log, workspace trash and the like answer 403
  "This token is limited to some bases."
- A base id in a grant that no longer exists, or is in the trash, matches
  nothing; trashing a base leaves the token valid for the others.
- An action whose group the grant lacks: **403**, "This API token's
  capabilities do not allow this."
- A request through `/mcp` is treated as if the token did not hold `manage`
  (`authz.ForAgents`).

Managing tokens, signing out, creating workspaces, the account endpoints
(two-factor, passkeys, linked identities, reauthentication), notifications,
accepting an invitation and the workspace security settings take a session; a
token gets 403. Changing a role or removing a member is refused to a
one-factor session or token in a workspace that requires two-factor
authentication (leaving stays open). Promoting a member to admin or owner
clears their base roles, and removing a member takes the workspace out of
their tokens (a token left without a workspace is revoked). A token may ask
for a realtime ticket and follow the tables of its grants (see
[`API.md`](API.md#realtime)); a table of another base is not found, and a
token narrowed later stops receiving it at the next recheck. Creating a token
also needs a sign-in within the last 15 minutes, and a token counts as
two-factor only when the session that created it did. See [`API.md`](API.md)
and [`TWO_FACTOR.md`](TWO_FACTOR.md).

## Two-factor requirement

An owner may require two-factor authentication in a workspace
(`security.manage`). A member whose session, or API token, was not made with
two factors is then refused every action in the workspace, realtime
subscriptions included, with 403 and
problem type `urn:deskdb:problem:two-factor-required`, until they set up a
factor and sign in again. The workspace stays in their list, marked
`requireTwoFactor`, and the web app guides them to set one up. A non-member
still gets 404. See [`TWO_FACTOR.md`](TWO_FACTOR.md).

## Notifications

The inbox belongs to its user and spans workspaces, so its endpoints check no
action. Each entry is checked instead, every time the inbox is read: an entry
about something the user can no longer read (they left the workspace, or the
table is in the trash) is shown without any of its content, and an e-mail
digest leaves it out. `notifications.Visibility` is the one place this is
decided; see [`NOTIFICATIONS.md`](NOTIFICATIONS.md).

## How refusals look

- Not a member of the workspace, or the object does not exist: **404**, in
  the same words for both, so nobody learns what exists elsewhere. The same
  for a workspace, or a base, outside an API token's grants.
- A member whose role does not allow the action: **403** "Your role in this
  workspace does not allow this." The member can already see the object.
- A token whose capabilities do not allow an action the role would: **403**
  "This API token's capabilities do not allow this."
- A workspace that requires two factors, and a session or token without
  them: **403** with problem type `urn:deskdb:problem:two-factor-required`.

## For developers

- Call `authz.Service.Check(ctx, userID, workspaceID, action)` (or `Require`
  for the membership) before touching data, or pass the action to the
  table loaders (`tables.Get`, `GetWithSchemaLock`, `GetForMetadataUpdate`).
  There is no check without an action, and an action missing from the matrix
  is refused to everyone.
- `GET /auth/session` and `GET /workspaces` list each workspace's `role` and
  `capabilities`; the web app shows only the controls they allow.
- A new endpoint adds a case to `roleCases` in
  `internal/integration/roles_test.go`: it is tried as every role and as a
  stranger, and again with tokens of each capability set, for the whole
  workspace and limited to a base (`TestTokenCapabilitiesIntersectTheRoleMatrix`),
  and with a token for another base of the workspace
  (`TestBaseLimitedTokenSeesOnlyItsBases`, which expects 404 for everything
  inside a base). `TestEveryEndpointIsInTheRoleMatrix` fails until it does. A
  new action needs a capability group in `authz/grant.go`.
- `Require` and `Membership.Allow` apply a token's grant themselves: the first
  for workspace-level actions (`CheckScope`), the second inside a base
  (`CheckBaseScope`, when the membership came from `MembershipIn`). Something
  that lives in a base uses `RequireIn`, `CheckIn`, `MembershipIn` or a table
  loader, never `Require` with the workspace id, or a token limited to bases
  would be refused (403) instead of kept out (404). The few reads that show the
  workspace itself use `RequireShell`. Lists filter with `authz.BaseVisible`.
  Code that reads a role some other way calls `authz.CheckScope` too.
- Upgrading from M2 makes every existing member an owner, which is what they
  could do before.
