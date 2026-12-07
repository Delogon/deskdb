# Adding readings in bulk (batch ingest)

Readings of a [time series](time-series-tables.md) rarely come from someone typing. They come from a script, a logger, a gateway or a nightly file, thousands at a time. The **ingest endpoint** takes a whole file of readings in one request, checks all of it, and writes all of it or none of it.

```
POST /api/v1/bases/{baseId}/tables/{tableId}/ingest
```

It works for time series tables only, needs an API token with the **records** capability (see [API tokens](api-tokens.md)), and is not available to AI agents over MCP, which add records in small, undoable steps instead.

## The body

The content type says what the body is:

| Content type | Body |
| --- | --- |
| `application/x-ndjson` | One JSON object a line. |
| `text/csv` | A header line naming the columns, then one reading a line. `?delimiter=;` changes the delimiter. A value has no line break inside. |
| `application/json` | An array of objects. |

Name a field by its name or its id. A column or key that is not a field of the table is a problem, so a misspelt name is not lost silently. The request states how the time is written, and DeskDB never guesses it:

- `timeFormat=iso8601` (the default): `2026-01-05T10:00:00Z`;
- `timeFormat=unix`: Unix seconds, `1767607200` or `1767607200.5`;
- `timeFormat=unix_ms`: Unix milliseconds, `1767607200123`.

Values of the other fields are written as for any record. In CSV, several choices of a multiple select are separated by semicolons, and an empty cell is an empty value. Every reading needs its time. A reference field takes the id of the record or its label; each label is looked up once per request, and a label that names no record or more than one is a problem.

## Limits

One request holds at most **10,000 readings** and **8 MB** (the settings `timeseries.ingest_max_records` and `timeseries.ingest_max_bytes`; an administrator may change them). A table that keeps the history of every reading takes at most 1,000 readings a request. The body is read as a stream, so a request is checked while it arrives.

Each token has a rate limit of its own for ingest, in requests and in readings a minute, apart from the limit of ordinary requests: ingest does not use up the token's interactive requests, and interactive requests do not use up ingest. The defaults are 600 requests and 1.5 million readings a minute on the standard profile, 120 and 150,000 on a Raspberry Pi. A refused request answers 429 with `Retry-After`.

Like any write, ingest is refused while the disk is nearly full (the instance is read-only), and while a conversion rewrites the table.

## All or nothing, and what an error says

The whole request is one transaction. If any reading is wrong, nothing is written, and the answer (status 422) lists the first 20 problems by line:

```json
{
  "title": "Unprocessable Entity",
  "detail": "The batch has problems, so nothing was written. The first 20 are listed by line.",
  "errors": [
    { "message": "Enter a number or leave the field empty.", "location": "line 4 (Value)" },
    { "message": "Every reading needs its time.", "location": "line 5 (At)" }
  ]
}
```

A reading before 1970 or more than `timeseries.future_window_days` (two years) ahead is a problem of its line. Late and out-of-order readings are fine: the partitions they need are made before the write.

A successful request answers:

```json
{ "written": 5000, "updated": 0, "from": "2026-01-05T10:00:00Z", "to": "2026-01-05T11:23:19Z",
  "changeId": "…", "undo": "possible" }
```

## Safe to retry

A request that timed out may or may not have been written. Send it again in a way that cannot add the readings twice:

- **On a table with Dedupe** the same batch again changes nothing: one reading per time and series. Use Dedupe whenever a series has at most one reading per time.
- **On any other table** send an `Idempotency-Key` header, any text of up to 255 characters, new for each batch. DeskDB remembers the key for 24 hours; a repeat with the same key and the same body answers with the first result (`"replayed": true`, header `Idempotent-Replayed: true`) and writes nothing. The same key with a different body is refused. A good key is the name of the batch file, or a hash of its content.

## History and undo

With per-record history off (the default for a time series) a batch writes **one change** with its count and time range, and one `records.ingested` event. Up to 1,000 readings the change keeps their ids, so the change view can **undo** it (the readings go to the trash). A larger batch says it is *too large to undo*; delete by time range instead. A batch that replaced readings through Dedupe cannot be undone either, and says so (`undo` is `overwrote`).

With per-record history on, every reading gets its history entry as with any write, and a request holds at most 1,000 readings.

## Examples

With curl, a file of one reading a line:

```sh
curl -sS -X POST "$DESKDB_URL/api/v1/bases/$BASE/tables/$TABLE/ingest?timeFormat=unix" \
  -H "Authorization: Bearer $DESKDB_TOKEN" \
  -H "Content-Type: application/x-ndjson" \
  -H "Idempotency-Key: readings-2026-01-05" \
  --data-binary @readings.ndjson
```

With Python (the `requests` package), sending a list of readings in batches of 5,000 and waiting out a rate limit:

```python
import json, os, time, requests

url = f"{os.environ['DESKDB_URL']}/api/v1/bases/{BASE}/tables/{TABLE}/ingest"
headers = {"Authorization": f"Bearer {os.environ['DESKDB_TOKEN']}",
           "Content-Type": "application/x-ndjson"}

def send(readings, key):
    body = "\n".join(json.dumps(r) for r in readings).encode()
    for attempt in range(6):
        try:
            r = requests.post(url, data=body, headers={**headers, "Idempotency-Key": key}, timeout=60)
        except requests.ConnectionError:
            time.sleep(2 ** attempt)           # the batch may or may not have arrived: same key
            continue
        if r.status_code == 429 or r.status_code >= 500:
            time.sleep(int(r.headers.get("Retry-After", 2 ** attempt)))
            continue
        r.raise_for_status()                   # 422 lists the wrong lines
        return r.json()
    raise RuntimeError("gave up")

for i in range(0, len(all_readings), 5000):
    send(all_readings[i:i + 5000], f"run-42-{i}")
```

## The command line

```sh
deskdb ingest Plant Readings readings.csv --map ts=At --map dev=Device
tail -f /var/log/meter.ndjson | deskdb ingest Plant Readings --format ndjson
deskdb ingest Plant Readings /var/log/meter.ndjson --follow
```

The command reads CSV or NDJSON from a file or standard input, renames columns with `--map column=field`, sends batches (`--batch`, 5,000 by default), shows its progress, and tries a failed request again with growing waits (`--retries`). Every batch carries an `Idempotency-Key` made from its content, so a retry, or a second run over the same file within 24 hours, adds nothing twice. `--follow` keeps reading a file as it grows. `deskdb help ingest` has the options. Set `DESKDB_URL` and `DESKDB_TOKEN`, or run `deskdb login`.

## Speed

On the scale rig (`docs/SCALE.md`), a standard installation takes well over 20,000 readings a second, with the interface staying responsive; a Raspberry Pi 5 with an SSD is set to take 2,500 a second per token (the `pi` profile's limit; real hardware has not been measured yet). Batches of 5,000 to 10,000 readings are the best size. The table needs its series index only (it has one by default); more indexes slow ingest down.
