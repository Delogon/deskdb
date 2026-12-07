# Time series tables

A **time series table** (a **time series** for short) is a table for readings that arrive with a time: meter readings, sensor values, prices, visits, log lines. Each record is one reading of one series (a device, a site, a product) at one time. A time series stays fast with millions of readings: adding them, reading the newest, and reading one series over a week.

## When to use one

Use a time series when:

- records arrive in large numbers, by script or import, and are rarely changed afterwards;
- you mostly look at the newest readings, or at one series over a span of time;
- each record has one time that says when it happened.

Use an ordinary table for things you work on: tasks, customers, orders, documents. A time series can point at them with a reference field (see below).

## Creating one

In the base overview, choose **New table**, then **Time series**. Give:

- the **Time field**, the date and time of each reading (called "Time" if you leave it empty). It is the table's primary field and is required;
- the **Series** fields: what a reading is a reading of, such as "Device" or "Site". A series field is text, a single select or a whole number. Readings of one series are found quickly, because DeskDB builds an index on each series field.

A field called "Value" (a decimal number) is added for the reading itself. Add more fields as you need them.

Through the API, create the table with a `storage` object:

```json
{
  "name": "Readings",
  "storage": {
    "kind": "time_series",
    "timeFieldName": "At",
    "seriesFields": [{ "name": "Device", "type": "text" }],
    "partitionWidth": "month",
    "historyPerRecord": false,
    "dedupe": false
  }
}
```

Everything but `kind` has a default. The table then carries `storage` with the ids of its time field and series fields. The kind, the time field and the series fields are fixed once the table exists.

## What is different

- **Newest first.** A view or a query without a sort shows the newest readings first.
- **The time cannot change.** A reading's id is made from its time, and readings are stored by month (or the width you chose), so the time of a reading cannot be edited. Delete the reading and add a new one.
- **A reading without a time is one of now.** A form that does not ask for the time, an API call without it, or "add row" in the grid stores the current time. An import is stricter: see below.
- **Times from 1970 to two years ahead.** A time outside that span is refused. The limit ahead is an instance setting (`timeseries.future_window_days`).
- **Milliseconds.** The time is kept as you sent it, but the order and the uniqueness of readings go by the millisecond. Two readings in the same millisecond are both kept (unless deduplication is on) and their order between themselves is not defined.
- **No history per record, by default.** Changes to readings are not recorded one by one and cannot be undone from the history; the record history says "History is off for this table". Turn on `historyPerRecord` when you create the table if you need it. Writes by an AI agent always keep their history and can always be undone.
- **Bulk adding.** Scripts and loggers add readings with the [ingest endpoint](ingest.md), thousands in a request, safe to retry.
- **One event per batch.** Adding many readings in one request sends one `records.ingested` event (a webhook gets one `record.created` delivery marked `bulk`), not one per reading. Automations that run on "record created" run for single readings only, not for each reading of a batch.

## What a time series cannot have

- **Links**, and so no lookups or rollups. Other tables cannot link to a time series either. To point at a record of another table, add a **Reference** field: it holds the id of one record of an ordinary table in the same base, shows that record's name, and filters by "is" or "is any of". A deleted or hidden record shows as such; the reading keeps the reference.
- **Auto numbers** and **unique** fields.
- **Tree and network views** (there are no links to follow). A **Kanban** board stacks by a series field that is a single select. Grid, calendar, gallery, list, form and chart views work as usual.

## Deduplication

With `"dedupe": true`, a reading of a series at a time that already has one replaces it: one reading per time and series, by the millisecond. This makes re-sending a batch harmless. Without it, every reading is kept.

## Importing, exporting and copying

- A CSV import into a time series works like any import. A row without a time is refused with its line number, and nothing is written.
- Exports, templates, duplicating a table or a base, snapshots, forks, backups and restores keep a time series a time series, with its readings and their ids.

## Good to know

- Readings are kept in one storage partition per month (or per day, week or year). DeskDB makes the partitions it needs before a write, including for late readings far in the past; a query for a span of time reads only the partitions of that span.
- The time is a date and time in UTC. Views show it in your time zone.
