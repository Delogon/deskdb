# The DeskDB API

Everything the web app does goes through the JSON API under `/api/v1`, and
scripts and other programs can use it too. This page covers what a client
needs to know besides the endpoints themselves.

- **Interactive reference:** `/reference` on your server (Scalar). Try any
  endpoint there with a token.
- **OpenAPI 3.1 document:** `/api/openapi.json` (or `.yaml`). Generate a client
  from it; the web app's own TypeScript client is generated the same way.

## Versioning

- `/api/v1` is **stable from release 1.0**. Before 1.0 the API may still change, but the CI check below already guards it.
- Within `v1` only **additive** changes happen: new paths, new optional inputs, new response properties and new enum values. Clients must ignore properties and enum values they do not know.
- Never within `v1`: removing a path, method, response property or enum value, changing a type, or making an input required. A change like that needs `/api/v2`.
- **Deprecation.** A deprecated operation keeps working and answers with `Deprecation: true` and `Sunset: <HTTP date>` headers (RFC 9745 and RFC 8594), is marked `deprecated` in the OpenAPI document, and gets a changelog entry. It is removed no earlier than the next major version and not before its sunset date.
- **CI check.** `scripts/check-openapi-compat.sh` runs `scripts/openapicompat`, a small Go program, on every pull request. It compares `api/openapi.json` with the one of the newest release tag from 1.0 on and fails on removed paths, operations, responses, properties or enum values, changed types and newly required inputs. Before 1.0 (no tag, or only `v0.*` tags) it compares with the pull request's base branch (`origin/main`), so a change labelled in its pull request does not fail `main` afterwards. The explicit override is the pull request label `breaking-api-change`: the check then lists the breaking changes but passes. Say in the description why it is justified.

## Authentication

Create a **personal access token** in the web app: the account menu (your initials in the header)
has *API tokens*. A token has

- a **name** that says what it is for,
- an **expiry** of 1 to 366 days (the app offers 7, 30 and 90 days and a year),
- a **grant** per workspace it may reach: all of the workspace's bases or a
  list of bases, and the **capabilities** it holds there.

The secret (`dsk_…`) is shown once, when the token is created. The server
keeps only its SHA-256 hash and its last four characters, so a lost token
cannot be shown again: revoke it and create another. The list shows each
token's grants, when it was last used and through what (`api`, `mcp` or
`cli`); revoked and expired tokens stay listed for 30 days.

Send the token in the `Authorization` header:

```sh
curl -H "Authorization: Bearer $DESKDB_TOKEN" https://db.example.org/api/v1/workspaces
```

### Grants and capabilities

`POST /api/v1/tokens` takes the name, `expiresInDays` and `grants`:

```json
{
  "name": "Tidy the CRM",
  "expiresInDays": 30,
  "grants": [
    { "workspaceId": "0193…", "baseIds": ["0194…"], "capabilities": ["read", "records"] }
  ]
}
```

A token reads and, only when you tick more, changes. The capability groups:

| Capability  | Allows                                                                                       |
| ----------- | -------------------------------------------------------------------------------------------- |
| `read`      | Reading and exporting. Always present.                                                       |
| `records`   | Creating and changing records, comments, imports and your own personal views.                |
| `schema`    | Creating and changing tables, fields, shared views and pages, and trashing pages.            |
| `delete`    | Deleting records, tables, fields and bases (to the trash) and restoring from the trash.      |
| `manage`    | Everything else your role allows: members, sharing, who sees a page, webhooks, automations, the audit log, snapshots, purging the trash, the workspace name. Not with `baseIds`. |
| `personal`  | Not an action group: lets personal data come back in clear. Off unless you tick it, and only if you may see personal data yourself. |

What a token may do is what **all three** allow: your **current** role in the
workspace, the token's capabilities, and its base list. The role is read on
every request, so lowering your role or removing you from a workspace takes
effect on your tokens at once. `docs/PERMISSIONS.md` ("Tokens and
capabilities") lists the actions of each group.

- `baseIds` absent means every base of the workspace, also bases made later.
  With `baseIds`, everything in another base (its tables, views, fields,
  records, comments, search, export, realtime) answers 404, as if it did not
  exist. A token limited to bases may read the workspace's name and list its
  bases, nothing else of the workspace: the member list, the audit log and
  the like answer 403.
- A workspace outside the token's grants answers 404; `GET /workspaces` lists
  only the workspaces in the grants.
- Names must be clean as elsewhere; at most 50 workspaces per token and 50
  bases per grant. `read` is required, unknown capabilities and `manage` with
  `baseIds` are refused, and so is a base of another workspace (404) or one
  you may not read.
- Trashing or purging a base leaves the token valid for its other bases. When
  a member is removed from a workspace or leaves it, that workspace is taken
  out of their tokens; a token without any workspace left is revoked, so it
  does not work again if the person returns.
- Over `/mcp` a token is treated as if it did not hold `manage`.

A token never signs anyone in to the web app: it is read only from the
`Authorization` header, never from the session cookie. Some things need the
web app and answer a token with 403: managing tokens, signing out,
creating a workspace, the account endpoints (two-factor, passkeys, linked
sign-in identities, reauthentication), notifications, accepting an invitation
and a workspace's security settings. A token can follow table changes over a WebSocket; see
[Realtime](#realtime).

Granular permissions apply to tokens as to the web app: a table or field
hidden from your role in a base is not in any answer to a token, and a
read-only field refuses changes (see
[`PERMISSIONS.md`](PERMISSIONS.md#granular-permissions)).

Requests with a token need no `Origin` header. Cross-site protection still
refuses a state-changing request that a browser sends from another site.

Creating a token needs a sign-in within the last 15 minutes; otherwise the
server answers 403 with problem type
`urn:deskdb:problem:reauthentication-required`, and the web app asks you to
confirm who you are. A token made from a session signed in with two factors
counts as two-factor, so it works in workspaces that require two-factor
authentication; others are refused there with problem type
`urn:deskdb:problem:two-factor-required`. See [`TWO_FACTOR.md`](TWO_FACTOR.md).

Token creation and revocation are written to the audit log with the grants,
without the secret. A write made with a token carries the token's id in its
audit and history entries.

The same endpoints manage tokens from a signed-in session:
`GET /api/v1/tokens`, `POST /api/v1/tokens`, `DELETE /api/v1/tokens/{tokenId}`.

## Objects

| What       | Endpoints                                                                                                 |
| ---------- | --------------------------------------------------------------------------------------------------------- |
| Workspaces | `GET /workspaces`, `GET /workspaces/{id}` (with your role and its capabilities), `…/members`              |
| Bases      | `GET /workspaces/{id}/bases`, `GET /bases/{id}`, `GET /bases/{id}/overview`                                 |
| Tables     | `GET /bases/{id}/tables`, `GET /tables/{id}` (with its fields and views)                                   |
| Fields     | `GET /tables/{id}/fields`, `GET /fields/{id}`; `POST /tables/{id}/schema-changes` renames the table, changes fields (not their type) and adds fields in one transaction, all or nothing, and names every name clash before writing (`schema`) |
| Views      | `GET /tables/{id}/views` (shared views, then your personal ones), `GET /views/{id}`                        |
| Pages      | `GET`/`POST /bases/{id}/pages`, `PUT /bases/{id}/pages/order`, `GET`/`PATCH`/`DELETE /pages/{id}`, `POST /pages/{id}/data` for the data of its blocks, `GET /pages/{id}/versions`, `GET /pages/{id}/versions/{version}`, `POST /pages/{id}/versions/{version}/restore`, `POST /pages/{id}/blocks/{blockId}/press` and `GET …/press/{runId}` for [buttons](AUTOMATIONS.md#the-button-trigger), `GET /page-blocks` for the kinds of block, and `GET`/`POST /bases/{id}/page-templates…` for the built-in [templates](PAGES.md#templates) ([PAGES.md](PAGES.md)) |
| Records    | `POST /tables/{id}/records/query`, `GET /tables/{id}/records/{recordId}`, bulk create, update and delete; `POST /tables/{id}/records/aggregate` counts and totals in groups, a date field by `bucket` (`minute` to `year`) in a `timeZone`, with `fill`, at most 2,000 groups ([charts](guide/charts.md)) |
| Webhooks   | `GET`/`POST /bases/{id}/webhooks`, `GET`/`PATCH`/`DELETE /webhooks/{id}`, `…/rotate-secret`, `…/deliveries`, `…/deliveries/{deliveryId}/redeliver` (see [WEBHOOKS.md](WEBHOOKS.md)) |
| Automations | `GET`/`POST /bases/{id}/automations`, `GET`/`PATCH`/`DELETE /automations/{id}`, `GET /automations/{id}/runs`, `POST /automations/{id}/test`, `POST /automations/{id}/webhook/rotate`, and the public `POST /hooks/{token}` of a webhook trigger ([AUTOMATIONS.md](AUTOMATIONS.md)) |
| Audit log  | `GET /workspaces/{id}/audit` (filters, cursor paging), `GET /workspaces/{id}/audit/export` (CSV); owners and admins, see [AUDIT.md](AUDIT.md) |
| Table health | `GET /bases/{id}/health`, `GET /bases/{id}/tables/{tableId}/health` (`read`); `POST …/health/actions`, `POST …/health/dismissals`, `POST /bases/{id}/health/jobs/{jobId}/cancel` (`schema`); see [the guide](guide/table-health.md) |
| Suggestions | They are the findings of table health with `suggestion: true`; `GET /bases/{id}/suggestions/count`, `POST /bases/{id}/tables/{tableId}/suggestions/dismissals`, and `GET`/`POST …/tables/{tableId}/automation-suggestions/{key}…` to preview, accept and undo a suggested automation ([guide](guide/suggestions.md)) |
| Database logins | `GET`/`POST /bases/{id}/pg-connections`, `DELETE /pg-connections/{id}`, `…/rotate`, `…/describe`, `GET /postgres/ca`, and for instance admins `/admin/app-databases…`; making a login and a new password need a recent sign-in, so no token can do either ([POSTGRES.md](POSTGRES.md)) |

Record values are keyed by **field id**, never by name, so renaming a field
breaks no script.

## Notifications

The inbox of the signed-in user is under `/notifications`: list it, count the
unread entries, mark one or all read, and choose per kind whether it arrives
in the app, also by e-mail, or not at all. These endpoints need a session; a
token gets 403. See [`NOTIFICATIONS.md`](NOTIFICATIONS.md).

## Pagination

Record queries and base search are paginated with an opaque cursor:

```json
POST /api/v1/tables/{tableId}/records/query
{ "limit": 100 }

→ { "records": [ … ], "nextCursor": "eyJ…" }

POST /api/v1/tables/{tableId}/records/query
{ "limit": 100, "cursor": "eyJ…" }
```

Pass the `nextCursor` back as `cursor` with the **same** filter, sorts and
search; a missing `nextCursor` means the last page. A page holds 1 to 500
records, 200 by default. Add `"includeCount": true` to the first request to
learn how many records match.

## Filters and sorts

A filter is a tree. A group has the operator `and` or `or` and its `args`; a
condition names a field, one of that field's operators and a value:

```json
{
  "filter": {
    "operator": "and",
    "args": [
      { "operator": "neq", "fieldId": "0193…", "value": "Done" },
      { "operator": "gte", "fieldId": "0194…", "value": 3 }
    ]
  },
  "sorts": [{ "fieldId": "0194…", "direction": "desc" }],
  "fieldIds": ["0193…", "0194…"]
}
```

The condition operators are `eq`, `neq`, `contains`, `notContains`, `lt`,
`lte`, `gt`, `gte`, `isEmpty` and `isNotEmpty`, as far as the field's type
supports them; an unsupported one is a 422 that says so. `fieldIds` limits the values returned; `search` matches text in all
fields or in `searchFieldIds`. In a large table whose text fields all have a
search index, `search` matches whole words and word beginnings instead of any
part of a word, and the page says `"matching": "words"`; the base search
(`GET /bases/{id}/search`) also lists the large tables it could not search in
`notSearched`. See [Search in large tables](guide/search-in-large-tables.md).

## Bulk changes

| Request                                    | At most per request |
| ------------------------------------------ | ------------------- |
| `POST /tables/{id}/records` (create)       | 500 records         |
| `PATCH /tables/{id}/records` (update)      | 500 records         |
| `POST /tables/{id}/records/delete`         | 5,000 records       |

Each request is one transaction: every record is written, or none is. An update changes only the
values it names. Deleted records go to the trash and can be restored
(`POST /tables/{id}/trash/restore-records`).

### Change sets and undo

Every request that writes records is one **change**: it has an id (a UUID) that the answer carries
in the `DeskDB-Change` header, and that the history entries of all its records share. A bulk
create, update or delete, an import and an undo are each one change. Writes that other code makes
through the same paths (an automation, a form) are changes too.

A change to a [page](PAGES.md) is one as well: creating, changing, trashing and restoring it. Such a
change has a `pageId` and a `pageName` and no `tableId`, no records and no diffs. Its undo either
happens or answers 409, because the page was changed again since.

| Request                          | What it does                                                          |
| -------------------------------- | --------------------------------------------------------------------- |
| `GET /bases/{id}/changes`        | The changes of a base, newest first. `mine=true` lists the caller's own (with a token: its own). Paged with `limit` and `cursor`. |
| `GET /changes/{id}`              | One change with a page of per-record diffs (`limit` 1 to 200, `cursor`), the old and the new value of each field. Whoever may read the table may read the change. |
| `POST /changes/{id}/undo`        | Puts back what the change wrote. Body `{"partial": false}`.           |

**Dry run.** `POST`, `PATCH` and `POST .../records/delete` accept `?dryRun=true`. The request is
checked exactly as for real (permissions, field rules, limits, unique values, links, formulas) and
answers `{"wouldChange": n, "sample": [...], "problems": [...]}` with up to 20 sample diffs. Nothing is
written, and nothing leaves the transaction: no history, no outbox event, no webhook, no automation, no
notification, no job, no file. A dry run needs the permission of the real request.

**Undo** works on what the change did to each record, not on a copy of the table. A created record
goes to the trash; a deleted record comes back from the trash with its links; an updated field
gets its old value back, but only if it still holds the value the change wrote. A record is a
**conflict** and is left as it is when the field was changed by someone else since, when a created or
deleted record was touched since, when its trash entry is gone, when its table is gone, or when
the field is hidden or read-only for the caller, changed its type, or holds files. Without
`partial`, a single conflict makes the undo write nothing and answer **409** with `conflicts`
(record, field and reason). With `"partial": true`, the records without a conflict are undone and
the others are listed in the answer. An undo is a change of its own, so undoing it redoes the
first change; a change is undone once at a time.

Who may undo: a person undoes their own changes; an admin or owner undoes any change in their
workspace, including what an automation wrote; a token undoes only the changes made with that token. Undoing a create moves the records it made to the trash; a token may do that without the capability to delete, since the records exist only because of its own change.
Everyone needs the permission to write (or delete) those records now. A change whose history
was removed by the retention (`DESKDB_HISTORY_RETENTION`), or whose records were purged from the
trash, cannot be undone as a whole: **409** says how many records are gone, and `partial` undoes the rest.

An undo of up to 5,000 records is done in the request. A larger one answers **202** with
`"state": "running"` and runs as a job; read `GET /changes/{id}` of the `changeId` it answers with
until its `state` is `done` (or `failed`). The records written so far stay if it fails; undo again
to finish.

**Safety snapshot.** Before the first write a token makes to a base with no snapshot younger than
24 hours, and before a single change of more than 1,000 records made with a token (at most once a
minute), DeskDB takes a snapshot of kind `safety` of the base and holds the write until the snapshot's
read point is fixed, so the snapshot never contains the write. Each base keeps its three newest safety snapshots.
If the snapshot cannot be taken (no room in the workspace's storage, for instance), a REST write goes on
and the answer carries a `DeskDB-Warning` header; a write made through `/mcp` is refused with **409** and
nothing is written. Sessions of people take no safety snapshot, and a dry run never does.

## Limits

| Limit                       | `pi` | `mini` | `standard` |
| --------------------------- | ---: | -----: | ---------: |
| Requests per client address |  240 |    600 |      1,200 |
| Requests per user           |  240 |    600 |      1,200 |
| Requests per token          |  120 |    300 |        600 |

All per minute, with short bursts of a tenth of that. The profile is
`DESKDB_PROFILE`. A request with a token counts against the token and its
owner; the web app counts against the owner only.

Every signed-in answer describes the limits in the
[IETF RateLimit headers](https://datatracker.ietf.org/doc/draft-ietf-httpapi-ratelimit-headers/):

```
RateLimit-Policy: "user";q=1200;w=60, "token";q=600;w=60
RateLimit: "token";r=59;t=1
```

`RateLimit` names the policy closest to its end, how many requests remain
right now (`r`) and in how many seconds the burst is whole again (`t`). A
spent limit answers **429** with `Retry-After`.

Request bodies are at most 2 MiB, except uploads and imports, and a request
times out after 30 seconds.

## Realtime

A token can follow changes to tables over a WebSocket. The token itself never
travels in a URL: it buys a **ticket**, and the ticket opens the connection.

1. `POST /api/v1/realtime/tickets` with the token in the `Authorization`
   header. The answer is `{"ticket": "rt_…", "expiresIn": 30}`. A ticket
   works once, within 30 seconds.
2. Open a WebSocket to `/api/v1/realtime` (`wss://` behind TLS) and send
   the ticket as the first message: `{"type":"ticket","ticket":"rt_…"}`. The
   server answers `{"type":"ready","protocol":1}`.
3. Subscribe to a table, optionally to some of its fields:

```json
{ "type": "subscribe", "resource": "table", "id": "0193…", "fields": ["0194…", "0195…"] }
```

The server confirms with the fields the subscription delivers:

```json
{ "type": "subscribed", "resource": "table", "id": "0193…", "fields": ["0194…", "0195…"] }
```

Without `fields`, a subscription delivers every field you may see, including
fields added later. A table outside the token's grants or hidden from your
role is `{"type":"error","code":"notFound",…}`; a field that is not in the
table or is hidden from you is `"code":"invalid"`. In a workspace that
requires two-factor authentication, a token made from a session without two
factors is `"code":"forbidden"`, as its requests are refused with
`urn:deskdb:problem:two-factor-required`. Only tables can be followed
with a token. `{"type":"unsubscribe","resource":"table","id":"0193…"}` stops.

**Events.** Each change arrives as an `event` with a `seq` that counts the
events of that subscription from 1:

```json
{
  "type": "event", "name": "records.changed", "resource": "table", "id": "0193…", "seq": 7,
  "payload": {
    "tableId": "0193…",
    "change": "update",
    "ids": ["0196…"],
    "records": [{ "id": "0196…", "values": { "0194…": "Shipped" } }]
  }
}
```

- `change` is `create` (also for a restored record), `update` or `delete`.
- `ids` lists the records. It is empty when too many changed at once to list
  them (more than 1,000): fetch the table again.
- `records` holds each record's **current** values for the subscription's
  fields, read just after the change, so a later change may already show (its
  own event follows). A deleted record has no entry; neither has one that is
  gone by the time it is read.
- `schema.changed` (fields were added, changed or removed) and
  `views.changed` carry no payload: fetch the table's fields or views again.
- `page.changed` comes to a subscription of a **base** when a page is created,
  changed, trashed or restored, or when who sees it changes. Its payload is
  `{"pageId":"…"}`: fetch the page again, and the list of pages. Without a
  `pageId` the order changed, or a snapshot replaced all pages. A change to a
  draft comes only to its creator, on the subscription of the user, with the
  `baseId` as well.

Events are never skipped on a live connection: a client that does not keep
up is disconnected instead. A gap in `seq` therefore cannot happen; treat one
as a bug and start over.

**Permissions are checked again**, with the token, the membership and your
role in the base, whenever permissions or members change and at least every
30 seconds:

- a revoked or expired token, or a disabled account, closes the connection
  with code 1008 and the reason "The API token was revoked or has expired.";
- a table that becomes hidden from you ends its subscription with
  `{"type":"unsubscribed","code":"revoked",…}`; the connection stays open;
- a field that becomes hidden narrows the subscription: a new `subscribed`
  message lists the fields it now delivers, before any event that leaves the
  field out;
- leaving the workspace ends its subscriptions in the same way, or closes the
  connection with code 1008 and the reason "Access was revoked.";
- a workspace that starts to require two-factor authentication ends the
  subscriptions of a token that was made without it (`unsubscribed`, code
  `revoked`), and closes the connections of sessions signed in without it
  (code 1008, "This workspace requires two-factor authentication.");
- a schema change in any table of the workspace re-checks every feed of that
  workspace at once, since it can hide a lookup, formula or rollup of another
  table.

Other closes with code 1008 (too many messages, a client that does not keep
up) are worth a reconnect; these two are not.

**Limits.** Each token holds at most **5** open connections (a sixth ticket is
answered 429), each connection follows at most 50 tables, and a client may
send 10 messages a second, each at most 4 KiB. Ticket requests count against
the token's request limit. Connections made with a token do not appear in
the web app's list of who is viewing a table.

**Reconnecting.** The server keeps nothing for a client that is away: events
sent while it was disconnected are gone. After any disconnect (a deploy, a
network change, close code 1001 or 1013), wait a moment with backoff, then:

1. fetch fresh data for the tables you follow (`POST /tables/{id}/records/query`),
2. get a new ticket, connect and subscribe again,
3. apply events from `seq` 1 on.

Subscribing before fetching works too, if you apply events that arrive during
the fetch afterwards; an event is about the record as it is when sent.

**Example.** A small client for Node 22 or later (its built-in `WebSocket`),
with no dependencies:

```js
// follow.mjs: DESKDB_URL=https://db.example.org DESKDB_TOKEN=dsk_… node follow.mjs <tableId>
const base = process.env.DESKDB_URL;
const token = process.env.DESKDB_TOKEN;
const tableId = process.argv[2];

async function fetchAll() {
  const res = await fetch(`${base}/api/v1/tables/${tableId}/records/query`, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}`, "Content-Type": "application/json" },
    body: JSON.stringify({ limit: 500 }),
  });
  const page = await res.json();
  console.log(`loaded ${page.records.length} records`);
}

async function connect(attempt = 0) {
  await fetchAll(); // what happened while away is not replayed
  const res = await fetch(`${base}/api/v1/realtime/tickets`, {
    method: "POST",
    headers: { Authorization: `Bearer ${token}` },
  });
  if (!res.ok) throw new Error(`ticket: ${res.status}`);
  const { ticket } = await res.json();

  const ws = new WebSocket(`${base.replace(/^http/, "ws")}/api/v1/realtime`);
  ws.onopen = () => ws.send(JSON.stringify({ type: "ticket", ticket }));
  ws.onmessage = ({ data }) => {
    const msg = JSON.parse(data);
    if (msg.type === "ready") {
      attempt = 0;
      ws.send(JSON.stringify({ type: "subscribe", resource: "table", id: tableId }));
    } else if (msg.type === "event" && msg.name === "records.changed") {
      const { change, ids, records = [] } = msg.payload;
      if (ids.length === 0) fetchAll();
      for (const r of records) console.log(msg.seq, change, r.id, r.values);
      if (change === "delete") console.log(msg.seq, "deleted", ids);
    } else if (msg.type === "unsubscribed" && msg.code === "revoked") {
      console.log("access to the table was revoked");
    } else if (msg.type === "error") {
      console.error(msg.code, msg.message);
    }
  };
  ws.onclose = ({ code, reason }) => {
    // A revoked token or lost access is final; anything else is worth a retry.
    if (code === 1008 && /revoked/.test(reason)) return console.error(`closed: ${reason}`);
    const wait = Math.min(30_000, 1000 * 2 ** attempt);
    setTimeout(() => connect(attempt + 1).catch(console.error), wait);
  };
}

connect().catch(console.error);
```

## Errors

Errors are [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) problem details
with `Content-Type: application/problem+json`:

```json
{
  "title": "Forbidden",
  "status": 403,
  "detail": "Your role in this workspace does not allow this.",
  "request_id": "6f1c…"
}
```

Validation errors (422) add `errors`, each with a `message` and the
`location` of the value it is about. A refusal a client can act on carries a
`type`:

| Type | Means |
| --- | --- |
| `urn:deskdb:problem:reauthentication-required` | Confirm who you are (`POST /auth/reauthenticate`), then retry. |
| `urn:deskdb:problem:two-factor-required` | The workspace requires two factors; set one up and sign in again. |
 The status codes:

| Status | Means                                                                             |
| ------ | --------------------------------------------------------------------------------- |
| 401    | No credential, or an expired, revoked or unknown one.                             |
| 403    | Your role, or your token's capabilities, does not allow this; or it needs the web app.   |
| 404    | It does not exist, or it is in a workspace you cannot see.                        |
| 409    | It conflicts with the current state, such as a name already taken.                |
| 422    | The request is invalid.                                                           |
| 429    | A rate limit is spent. Wait for `Retry-After` seconds.                            |
