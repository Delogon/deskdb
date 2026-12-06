# Automatic indexes

When a table grows to tens or hundreds of thousands of records, sorting and filtering get slower, because PostgreSQL has to read every record to find the ones you asked for. An **index** is a ready-made order that lets it jump to them. You never need to know this: DeskDB watches which sorts and filters your views and API calls use, and builds the few indexes that matter by itself.

## What DeskDB does by itself

- It remembers, per table, which fields a list is sorted and filtered by, how often, and how long it took. It stores field names and the kind of condition ("equals", "range"), never the values you typed or the data in your records.
- It proposes an index only when the table is medium sized or larger, the sort or filter is used often (or by a saved view), and the database's own statistics say that the index would help.
- With automatic indexes on (the default), it builds one proposed index at a time, when nothing else heavy runs, without blocking reads or writes. A build uses some disk and processor for a while; DeskDB checks the free disk first, waits while a backup runs, and you can cancel it in the table health view.
- It never keeps more than six indexes per table (an instance setting), and never more index data than table data unless a person asks for it.
- It drops an index it built when nobody has used it for 30 days, and when you delete a field or change its type (it proposes a new one if it is still needed).

## How to see it

- The table health view lists each proposal ("Index for the view 'Open orders'") with the evidence: which views, how often, how slow, the estimated size and build time. A person with the right to change the schema can build it with one click, or drop an unused one.
- Every index DeskDB builds or drops is an event in the audit log (`index.managed.created`, `index.managed.dropped`) that names the table and the reason, for example the view it was built for.

## How to turn it off

- For the whole instance: the setting `storage.auto_index` in the admin settings.
- For one base: `PUT /api/v1/bases/{baseId}/auto-index` with `{"enabled": false}` (a person who may change the base's schema), and `null` to follow the instance setting again.

With automatic indexes off, proposals still appear and wait for a click.

## Good to know

- Indexes are an optimisation, never part of your data. They are not in a base backup or a snapshot; after a restore DeskDB proposes them again.
- Text sorted in the workspace's language and select fields sorted by their option order are not indexed, because a plain index cannot serve them.
