# Keeping time series small: retention and summaries

Nobody needs every reading of every second from three years ago, but many people want the hourly average from three years ago. Two tools do that:

- **Retention** removes old raw readings, cheaply, by dropping whole partitions.
- **Summary tables** keep one record per time bucket and series (an hour, a day), maintained by DeskDB, and can outlive the raw readings.

Together they decide whether a small server with a 64 GB card runs for years or fills up in spring.

## Retention

Open the table's menu and choose **Retention**. Switch off "Keep records forever", enter a number of days, and type the table's name to confirm.

What you should know before you confirm:

- Removed records are **gone for good**: they do not go to the trash, and nothing can undo it. They stay in backups and snapshots until those expire.
- A time series is stored in partitions of a day, a week, a month or a year (its width). A partition is removed when the whole of it lies before the cutoff, so records go **in whole months** (or whatever the table's width is), not one by one. The dialog shows what the first run removes: the estimated number of records and the time range.
- A daily job (about 04:27 UTC) does the work, in the heavy lane, one table at a time. It writes one audit event per run (`table.retention.dropped`, with the count and the range) in the same transaction that drops the partitions, before the drop.
- Lowering the number takes effect at the next run. Raising it brings nothing back.
- A table that is being converted or backfilled is left alone that day. So is a table whose summaries still have to compute the range that would go: the run waits for the refresh.
- Setting retention needs the base admin role (the level of permanently deleting); an API token needs the schema, delete and manage capabilities. Like any change to a table's structure, it is refused while rules or the personal data handling hide something of the base from you. It is not available to agents over MCP.

## Summary tables

Open the menu of a time series and choose **New summary**. Pick:

- a **bucket**: minute, hour, day, week (starting Monday) or month, in UTC;
- which **series fields** to keep;
- per number field, which of **minimum, maximum, average, sum, count, first and last** to keep. An average also keeps the sum and the count, so that it can be combined into coarser buckets.

The result is a table of its own in the same base, of kind *summary*. It is read-only for everyone, and you can use it in views, charts and filters, through the API and by agents like any table. Its records have one row per bucket and series (and a count of the readings in it).

DeskDB keeps it current: new readings, edits and deletes mark the affected buckets, and a job (`summary.refresh`, in the heavy lane) computes them again, late data included. The first fill is the same job over everything. The summary dialog shows "current up to …".

**After retention.** A range whose raw readings were removed is never computed again: the summary keeps what it had. A bucket that a dropped partition cut through is kept as it was too.

**Flags follow the source.** A summary column built from a hidden field is hidden for the same people, one built from a personal field is personal, and later changes of the source field follow within moments. Rules only get stricter this way: a rule set on the summary itself stays, and when a field of the source is no longer hidden, its summary column stays hidden until you change the summary's own permissions. Deleting a source field deletes its summary columns. A time series that summaries are made from cannot be moved to the trash until they are deleted.

### Charts and aggregates use a summary by themselves

When the aggregate API or a chart asks for numbers that a summary can give **exactly**, it reads the summary, and the answer says `"source": "summary"`. That is what makes a one-year chart over millions of readings fast: on the scale rig a year of 10 million readings answers in about 30 milliseconds from a summary, against about 3 seconds from the raw readings. The summary is used when:

- the request groups by a time bucket that is a multiple of the summary's (an hourly summary serves hours, days, weeks, months, quarters and years; a weekly summary only weeks), with at most one series field next to it;
- the time zone is UTC, or, for hourly (minute) summaries, a zone whose offsets are whole hours (minutes);
- it filters only on the time (from and before a whole bucket boundary) and on series fields the summary kept;
- it asks only for what the summary can make: record count, sum, minimum, maximum, and average from the sum and count;
- the summary is current (nothing waits to be computed), and no personal data is involved.

Otherwise the raw table answers, as before. There is no error either way.

## Example: raw for 30 days, hourly forever

1. Create a summary of the readings table: bucket **hour**, keep the series field "Device", and for "Value" keep minimum, maximum and average.
2. Wait until the summary shows "current up to …".
3. Set retention to **30** days and type the table's name.

From then on the table holds the last month or two of raw readings (partitions go whole), the summary holds one record per device and hour for as long as you keep it, and a chart of the last three years runs on the summary.

Table health tells you about it: `summary.behind` when a summary lags, `retention.next_run` for what the next run removes, and `disk.timeseries_growth` for the size a table settles at (or that it never does, without retention).

## Limits

- A summary is defined once; to change it, delete it and make a new one.
- Summaries are made from time series, not from ordinary tables, and not from other summaries.
- Only number fields are summarised.
