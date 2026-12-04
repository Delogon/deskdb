# Webhooks

Status: milestone M3, issue #49. A webhook sends the changes of one base to a
URL of your choosing, as signed JSON `POST` requests. This page is for both
sides: the people who set webhooks up, and the developers who receive them.

## Setting one up

Owners and admins of a workspace manage webhooks (`webhooks.manage`, see
[`PERMISSIONS.md`](PERMISSIONS.md)): in the web app from a base's menu,
**Webhooks**, or through the API (`/api/v1/bases/{baseId}/webhooks`, see the
reference). A webhook has:

| Setting | |
|---|---|
| Name | For people. |
| URL | `https://` or `http://`. No user name or password in it. The address it resolves to must be public, unless the server's administrator allowed a private network with `DESKDB_OUTBOUND_ALLOWED_NETWORKS`. |
| Events | One or more of the events below. |
| Table | Optional. Limits record, field and view events to one table. |
| Payload template | Optional. A custom JSON body, see below. |
| Enabled | Whether it sends anything. |

A base can have up to 20 webhooks. The server needs `DESKDB_SECRET_KEY`
(or `DESKDB_SECRET_KEY_FILE`) to make one, because signing secrets are stored
encrypted with it.

The **signing secret** (`whsec_…`) is shown once, when the webhook is made or
its secret is rotated. Store it with the receiver. Rotating replaces the
secret at once, but for the next 24 hours every request is signed with both
the new and the old secret (two `v1=` values in `Deskdb-Signature`, see
below), so a receiver can switch without failing in between. Afterwards only
the new secret signs.

## Events

| Event | Sent when | Ordered by |
|---|---|---|
| `record.created` | A record is created, imported, submitted through a form, or restored from the trash. | record |
| `record.updated` | A record's values change, including its links and attachments. | record |
| `record.deleted` | A record is deleted (moved to the trash). | record |
| `table.changed` | A table of the base is created, renamed, reordered, duplicated, trashed, restored or purged, or the base itself changed. Not limited by the table filter. | base |
| `field.changed` | The fields of a table change. | table |
| `view.changed` | A shared view of a table changes. Personal views send nothing. | table |

A change that touches more than 1000 records at once, such as a large import
or converting a field, sends one record event with `"bulk": true` and no
record, per table; read the table through the API to catch up.

## Requests

Every request is a `POST` with a JSON body and these headers:

| Header | |
|---|---|
| `Content-Type` | `application/json` |
| `User-Agent` | `deskdb-webhooks/1` |
| `Deskdb-Delivery` | The delivery's id. Also sent as `Idempotency-Key`. It is the same on every retry and on a manual redelivery, so a receiver can drop repeats by it. |
| `Deskdb-Event` | The event, such as `record.updated`. |
| `Deskdb-Webhook` | The webhook's id. |
| `Deskdb-Timestamp` | When this attempt was signed, in Unix seconds. |
| `Deskdb-Signature` | `v1=` and the signature, see below. |

The standard body:

```json
{
  "id": "0193b0c2-…",
  "event": "record.updated",
  "webhookId": "…",
  "workspaceId": "…",
  "baseId": "…",
  "tableId": "…",
  "occurredAt": "2026-12-04T10:43:44.223518Z",
  "record": {
    "id": "…",
    "createdAt": "…",
    "updatedAt": "…",
    "values": { "<field id>": "Ada" },
    "fields": { "Name": "Ada" }
  }
}
```

- `id` equals `Deskdb-Delivery`.
- `record` is in the record events. `values` is by field id, as in the API;
  `fields` is the same by field name. A deleted record, or one deleted before
  its event was processed, carries only its `id`.
- Values are read when the event is processed, normally within a second of
  the change, so a quick second change may already show in the first event.
- `field.changed` carries `table` with its `id`, `name` and `fields` (each
  with `id`, `name` and `type`); `view.changed` carries `table` with `id`
  and `name`; `table.changed` carries `tables`, the live tables of the base.

**Only fields the webhook's owner may see are included.** The owner is the
member who made the webhook or last changed it. If the owner leaves the
workspace, or loses the right to manage webhooks (is demoted to editor,
commenter or viewer), the webhook is turned off rather than sending on their
behalf, and its owner gets an email. An admin who turns it on again becomes
its owner.

## Verifying the signature

The signature is the hex-encoded HMAC-SHA256, keyed with the whole signing
secret (including `whsec_`), of the timestamp header, a full stop, and the raw
request body:

```
signature = hex(hmac_sha256(secret, timestamp + "." + body))
Deskdb-Signature: v1=<signature>
```

A receiver should:

1. Read the raw body before parsing it.
2. Compute the signature from `Deskdb-Timestamp` and the body, and compare it
   with every `v1=` value in `Deskdb-Signature` (it may list several,
   separated by commas) in constant time.
3. Refuse a timestamp more than five minutes from its own clock, against
   replays.
4. Drop a `Deskdb-Delivery` it has already processed.

In Node.js:

```js
import { createHmac, timingSafeEqual } from 'node:crypto'

function verify(secret, headers, rawBody) {
  const ts = headers['deskdb-timestamp']
  if (Math.abs(Date.now() / 1000 - Number(ts)) > 300) return false
  const want = 'v1=' + createHmac('sha256', secret).update(`${ts}.`).update(rawBody).digest('hex')
  return headers['deskdb-signature'].split(/[, ]+/).some(
    (sig) => sig.length === want.length && timingSafeEqual(Buffer.from(sig), Buffer.from(want)),
  )
}
```

In Python:

```python
import hmac, hashlib, time

def verify(secret: str, headers, raw_body: bytes) -> bool:
    ts = headers["Deskdb-Timestamp"]
    if abs(time.time() - int(ts)) > 300:
        return False
    want = "v1=" + hmac.new(secret.encode(), ts.encode() + b"." + raw_body, hashlib.sha256).hexdigest()
    return any(hmac.compare_digest(s, want) for s in headers["Deskdb-Signature"].replace(",", " ").split())
```

`webhooks.Verify` in `internal/webhooks/sign.go` is the same in Go.

## Payload templates

A template replaces the standard body with JSON of your own, for a receiver
that expects a particular shape, such as a chat service:

```json
{
  "text": "New lead: {{fields.0193b0c2-…}} ({{event}})",
  "score": "{{fields.0193b0c3-…}}"
}
```

- A string that is exactly one placeholder becomes the value with its JSON
  type: a number stays a number, a list a list. A placeholder inside longer
  text is written as text.
- Placeholders: `id`, `event`, `webhookId`, `workspaceId`, `baseId`,
  `tableId`, `occurredAt`, `bulk`, `record` (the object of the standard
  body), `record.id`, `record.createdAt`, `record.updatedAt`, and
  `fields.<field id>`. Field placeholders need the webhook's table filter.
- A template is checked when it is saved: it must be valid JSON and name only
  known placeholders and fields of the table that the person saving it may
  see. A field removed later reads as `null`.
- The signature covers the rendered body, as always.

## Delivery, retries and the log

- Changes are turned into deliveries by a background job, in the order they
  happened, and each delivery is sent by a job of its own (see
  [`JOBS.md`](JOBS.md)), through the server's outbound guard: private and
  reserved addresses are refused on every attempt, redirects are not
  followed, and the receiver has 15 seconds (`DESKDB_OUTBOUND_TIMEOUT`).
- Any 2xx answer is success. Anything else, or no answer, is retried: ten
  attempts, waiting 30 seconds and doubling up to 2 hours, about four hours
  in all. An address the guard refuses fails at once.
- **Order:** deliveries about the same record (record events), the same
  table (field and view events) or the same base (table events) go out one
  at a time, in the order of the changes. A later one waits while an earlier
  one is retried. Different records do not wait for each other.
- **Turned off when failing:** after 5 deliveries in a row failed for good,
  the webhook is turned off, its waiting deliveries are cancelled, the change
  is written to the audit log, and its owner gets an email. Turning it on
  again clears the count.
- **The log** lists each delivery with its status (`waiting`, `pending`,
  `delivered`, `failed`, `cancelled`), and each attempt with its time,
  duration, response code, error and the first 2 KiB of the response. It
  keeps finished deliveries for 30 days.
- **Redelivery:** a finished delivery can be sent again by hand, once, with
  the same body and id, signed afresh. It does not count towards turning the
  webhook off.

## Audit

Creating, changing, deleting, rotating the secret of and redelivering a
webhook are audited (`webhook.create`, `webhook.update`, `webhook.delete`,
`webhook.secret_rotate`, `webhook.redeliver`), as is the server turning one
off (`webhook.disable`). The log keeps the URL's host, not its path or query,
which may hold a token.

## For developers

- `internal/webhooks`. The relay hands events to `Service.Collect`, which
  copies those of workspaces with an enabled webhook to
  `deskdb.webhook_events`; the `webhooks.fanout` job makes deliveries from
  them one at a time; `webhooks.deliver` sends one delivery;
  `webhooks.sweep` (every 15 minutes) fails deliveries whose job was lost and
  prunes the log in batches.
- `Collect` returns an error when it cannot record events; the relay then keeps
  them in the outbox and offers them again after a pause, so a database
  problem loses no webhook event. An event the fanout cannot process (a
  broken table configuration, say) is retried five times with a growing pause
  and then set aside (`failed_at` and `last_error` in `webhook_events`, an
  error in the log); the events behind it, in every workspace, go on. Events
  set aside are removed with old deliveries after 30 days.
- `records.changed` outbox events say what happened in `change` (`create`,
  `update`, `delete`).
- `Service.payloadFields` (`internal/webhooks/visibility.go`) is the one place
  that decides which fields a payload may carry. Field and table permissions
  plug in there.
