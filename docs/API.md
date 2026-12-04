# The DeskDB API

Everything the web app does goes through the JSON API under `/api/v1`, and
scripts and other programs can use it too. This page covers what a client
needs to know besides the endpoints themselves.

- **Interactive reference:** `/reference` on your server (Scalar). Try any
  endpoint there with a token.
- **OpenAPI 3.1 document:** `/api/openapi.json` (or `.yaml`). Generate a client
  from it; the web app's own TypeScript client is generated the same way.

## Authentication

Create a **personal access token** in the web app: the key icon in the header
opens *API tokens*. A token has

- a **name** that says what it is for,
- an **expiry** of 1 to 366 days (the app offers 7, 30 and 90 days and a year),
- one **scope** per workspace it may reach, each `read` or `write`.

The secret (`dsk_…`) is shown once, when the token is created. The server
keeps only its SHA-256 hash and its last four characters, so a lost token
cannot be shown again: revoke it and create another. The list shows when each
token was last used; revoked and expired tokens stay listed for 30 days.

Send the token in the `Authorization` header:

```sh
curl -H "Authorization: Bearer $DESKDB_TOKEN" https://db.example.org/api/v1/workspaces
```

What a token may do is what **both** its scope and your **current** role in
the workspace allow:

| Scope   | Allows                                                                 |
| ------- | ---------------------------------------------------------------------- |
| `read`  | Reading anything in the workspace, and exporting. Nothing that changes. |
| `write` | Everything your role allows.                                           |

The role is read on every request, so lowering your role or removing you from
a workspace takes effect on your tokens at once. A workspace outside the
token's scopes answers 404, as if it did not exist; `GET /workspaces` lists
only the workspaces in scope. A disabled account's tokens stop working.

A token never signs anyone in to the web app: it is read only from the
`Authorization` header, never from the session cookie. Some things need the
web app and answer a token with 403: managing tokens, signing out, realtime
connections and creating a workspace.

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

Token creation and revocation are written to the audit log, without the
secret.

The same endpoints manage tokens from a signed-in session:
`GET /api/v1/tokens`, `POST /api/v1/tokens`, `DELETE /api/v1/tokens/{tokenId}`.

## Objects

| What       | Endpoints                                                                                                 |
| ---------- | --------------------------------------------------------------------------------------------------------- |
| Workspaces | `GET /workspaces`, `GET /workspaces/{id}` (with your role and its capabilities), `…/members`              |
| Bases      | `GET /workspaces/{id}/bases`, `GET /bases/{id}`, `GET /bases/{id}/overview`                                 |
| Tables     | `GET /bases/{id}/tables`, `GET /tables/{id}` (with its fields and views)                                   |
| Fields     | `GET /tables/{id}/fields`, `GET /fields/{id}`                                                              |
| Views      | `GET /tables/{id}/views` (shared views, then your personal ones), `GET /views/{id}`                        |
| Records    | `POST /tables/{id}/records/query`, `GET /tables/{id}/records/{recordId}`, bulk create, update and delete   |
| Webhooks   | `GET`/`POST /bases/{id}/webhooks`, `GET`/`PATCH`/`DELETE /webhooks/{id}`, `…/rotate-secret`, `…/deliveries`, `…/deliveries/{deliveryId}/redeliver` (see [WEBHOOKS.md](WEBHOOKS.md)) |
| Automations | `GET`/`POST /bases/{id}/automations`, `GET`/`PATCH`/`DELETE /automations/{id}`, `GET /automations/{id}/runs` ([AUTOMATIONS.md](AUTOMATIONS.md)) |
| Audit log  | `GET /workspaces/{id}/audit` (filters, cursor paging), `GET /workspaces/{id}/audit/export` (CSV); owners and admins, see [AUDIT.md](AUDIT.md) |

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
fields or in `searchFieldIds`.

## Bulk changes

| Request                                    | At most per request |
| ------------------------------------------ | ------------------- |
| `POST /tables/{id}/records` (create)       | 500 records         |
| `PATCH /tables/{id}/records` (update)      | 500 records         |
| `POST /tables/{id}/records/delete`         | 5,000 records       |

Each request is one transaction: every record is written, or none is. An update changes only the
values it names. Deleted records go to the trash and can be restored
(`POST /tables/{id}/trash/restore-records`).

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
| 403    | Your role, or your token's scope, does not allow this; or it needs the web app.   |
| 404    | It does not exist, or it is in a workspace you cannot see.                        |
| 409    | It conflicts with the current state, such as a name already taken.                |
| 422    | The request is invalid.                                                           |
| 429    | A rate limit is spent. Wait for `Retry-After` seconds.                            |
