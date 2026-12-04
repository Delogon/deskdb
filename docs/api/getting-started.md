# API getting started

DeskDB has a JSON API under `/api/v1`. Everything the web app does goes through it, so a script can do the same. This page walks you through the first calls. The details of every endpoint are in the generated reference. [API.md](../API.md) holds the rules that apply to all of them.

## The reference

- **Interactive reference:** `/reference` on your server. You can try each call there.
- **OpenAPI 3.1 document:** `/api/openapi.json` (also `.yaml`) on your server, and `api/openapi.json` in the repository. Generate a client from it. The web app's own TypeScript client is made this way.
- **Stable from 1.0.** Inside `/api/v1` only additions happen. Ignore properties and enum values you do not know. See [Versioning](../API.md#versioning).

The examples use `https://db.example.org`. Replace it with your address.

## 1. Create a token

In the web app, open **API tokens** in the header and create a token with a name, an expiry and an access level for each workspace. Copy the `dsk_…` secret at once. It is shown once. See [API tokens](../guide/api-tokens.md) for the steps, and [Authentication](../API.md#authentication) for the rules.

```sh
export DESKDB_TOKEN=dsk_...
export BASE_URL=https://db.example.org/api/v1
```

Tokens have a scope per workspace, `read` or `write`, and never exceed your own role. They cannot manage tokens, accounts or notifications. Those need the web app.

## 2. Find your way

```sh
curl -sH "Authorization: Bearer $DESKDB_TOKEN" $BASE_URL/workspaces
curl -sH "Authorization: Bearer $DESKDB_TOKEN" $BASE_URL/workspaces/$WORKSPACE_ID/bases
curl -sH "Authorization: Bearer $DESKDB_TOKEN" $BASE_URL/bases/$BASE_ID/tables
curl -sH "Authorization: Bearer $DESKDB_TOKEN" $BASE_URL/tables/$TABLE_ID/fields
```

Each answer is a JSON list of objects with an `id`. A workspace outside the token's scope is simply not there (404). Record values are keyed by **field id**, not by name, so renaming a field breaks no script. Read the field list once and keep the ids.

## 3. Read records

Records are read with a query, so that filters and sorts can travel in the body:

```sh
curl -s -X POST $BASE_URL/tables/$TABLE_ID/records/query \
  -H "Authorization: Bearer $DESKDB_TOKEN" -H "Content-Type: application/json" \
  -d '{"limit": 100}'
```

```json
{
  "records": [
    { "id": "0193…", "createdAt": "2026-12-01T09:00:00Z", "updatedAt": "2026-12-01T09:00:00Z",
      "values": { "0194…": "Write the docs", "0195…": 3 } }
  ],
  "nextCursor": "eyJ…"
}
```

### Paging

Pass `nextCursor` back as `cursor` with the **same** filter and sorts. When there is no `nextCursor`, you have the last page. A page holds 1 to 500 records (200 by default). Add `"includeCount": true` to the first request to get the total as `total`.

```sh
-d '{"limit": 100, "cursor": "eyJ…"}'
```

### Filters, sorts and fields

A filter is a tree of `and` / `or` groups and conditions:

```json
{
  "filter": {
    "operator": "and",
    "args": [
      { "operator": "neq", "fieldId": "0194…", "value": "Done" },
      { "operator": "gte", "fieldId": "0195…", "value": 3 }
    ]
  },
  "sorts": [{ "fieldId": "0195…", "direction": "desc" }],
  "fieldIds": ["0194…", "0195…"],
  "search": "invoice"
}
```

Operators: `eq`, `neq`, `contains`, `notContains`, `lt`, `lte`, `gt`, `gte`, `isEmpty`, `isNotEmpty`, as far as the field type supports them. The field list tells you which (`filterOperators`). An operator a field does not support is a 422 that says so.

## 4. Write records

Create up to 500 records per request. Each request is one transaction: all records are written or none.

```sh
curl -s -X POST $BASE_URL/tables/$TABLE_ID/records \
  -H "Authorization: Bearer $DESKDB_TOKEN" -H "Content-Type: application/json" \
  -d '{"records": [{"values": {"0194…": "New task", "0195…": 5}}]}'
```

Update with `PATCH` on the same path and `{"records": [{"id": "…", "values": {…}}]}`. Only the values you name change. Delete with `POST /tables/{id}/records/delete` (up to 5,000 ids). Deleted records go to the trash and can be restored. A token needs the `write` scope for any of these.

## 5. Errors

Errors follow [RFC 9457](https://www.rfc-editor.org/rfc/rfc9457) and have the content type `application/problem+json`:

```json
{ "title": "Unprocessable Entity", "status": 422, "detail": "…",
  "errors": [{ "message": "…", "location": "body.records[0].values" }],
  "request_id": "6f1c…" }
```

| Status | Means |
|---|---|
| 401 | No token, or an expired, revoked or unknown one. |
| 403 | Your role or the token's scope does not allow it, or it needs the web app. |
| 404 | It does not exist, or you cannot see it. |
| 409 | Conflict with the current state, such as a name taken. |
| 422 | The request is invalid. `errors` says where. |
| 429 | Rate limit spent. Wait `Retry-After` seconds. |

Some refusals carry a `type`, such as `urn:deskdb:problem:reauthentication-required` or `urn:deskdb:problem:quota-exceeded`. Give the `request_id` to your administrator when you report a problem; it finds the request in the logs.

## 6. Rate limits

Limits are per minute and depend on the server's profile (see [Profiles](../PROFILES.md)): the default `standard` profile allows 600 requests per token, 1,200 per user and 1,200 per address. Every answer has `RateLimit-Policy` and `RateLimit` headers:

```
RateLimit-Policy: "user";q=1200;w=60, "token";q=600;w=60
RateLimit: "token";r=59;t=1
```

`r` is how many requests remain, `t` the seconds until the burst is whole again. At 429, wait for `Retry-After` and retry. For many records, use the bulk endpoints (500 per request) and not one request per record. Request bodies can be up to 2 MiB.

## 7. Realtime

To follow changes to a table, a program opens a WebSocket. The token never goes in the URL: it buys a one-time **ticket**.

1. `POST /api/v1/realtime/tickets` with the token. The answer holds `ticket` (valid 30 seconds, once).
2. Open `wss://db.example.org/api/v1/realtime` and send `{"type":"ticket","ticket":"rt_…"}`. The server answers `{"type":"ready","protocol":1}`.
3. Send `{"type":"subscribe","resource":"table","id":"<table id>"}`. Events (`records.changed`, `schema.changed`, `views.changed`) follow, each with a counting `seq`.

The protocol, the events, the re-checks of permissions and a complete JavaScript client are in [Realtime](../API.md#realtime).

## 8. Webhooks

To be told about changes without holding a connection open, create a **webhook** on a base. DeskDB then sends signed `POST` requests to your URL when records, tables, fields or views change. You verify the `Deskdb-Signature` header with a signing secret, and DeskDB retries failed deliveries and keeps a delivery log. Setup, events, payload templates, signature verification examples and retry rules are in [Webhooks](../WEBHOOKS.md). Automations can also call a URL, see [Automations](../AUTOMATIONS.md).

## Good practice

- Store field ids, not names.
- Use a token per program, with the lowest access and a short expiry.
- Handle `429` and `5xx` with a pause and a retry, and a `409`/`422` as a bug in your request.
- Ignore properties you do not know. New ones may appear in any minor release.
- Page with cursors. Do not assume how many records a table has.
