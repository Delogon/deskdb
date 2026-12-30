# DeskDB user guide

This guide is for people who use DeskDB: they keep data in tables, build views, share work and sometimes automate it. You do not need technical knowledge. Each page answers one question, such as "How do I import a spreadsheet?".

If you run the server, read the [admin guide](../admin/README.md) instead.

## Start here

1. [Getting started](getting-started.md): sign in, and find your way around workspaces, bases and tables.
2. [Tables and fields](tables-and-fields.md): what a field is, the field types, and how to change them safely.
3. [Views](views.md): grid, kanban, calendar, gallery, list, form, chart, tree and network. Filters, sorts and groups.

## Everyday work

- [Using the grid with the keyboard](grid-keyboard.md): move, edit, copy and fill cells without a mouse.
- [Links, lookups and formulas](links-and-lookups.md): connect tables and calculate.
- [Hierarchies and networks](hierarchies-and-networks.md): everything below a record, the chain above it, and how two records are connected.
- [Build a page by hand](pages.md): put lists, charts, totals and forms together on one page.
- [Build a page with your AI agent](pages-with-ai.md): describe the page you want.
- [Charts](charts.md): draw counts and totals by month, by status or by the hour.
- [Search by meaning](search-by-meaning.md): find records that are about what you type, not only those with the same words.
- [Forms](forms.md): collect records from other people, inside or outside your workspace.
- [Comments and notifications](comments-and-notifications.md): talk about a record, mention people, and control the mail you get.
- [History and trash](history-and-trash.md): see who changed what, undo, and bring things back.
- [Import and export](import-and-export.md): move data in from a spreadsheet and out again.

## Big tables and readings

- [What DeskDB does by itself](automatic.md): the list of what runs without being asked, where to see it, how to turn it off, and what always needs a click.
- [Table health](table-health.md): how big your tables are, how fast they grow, and what to do about it.
- [Large tables](large-tables.md): what changes when a table has millions of records.
- [Search in large tables](search-in-large-tables.md): why search finds whole words and word beginnings in a big table, and when the index is built.
- [Automatic indexes](automatic-indexes.md): how DeskDB keeps big tables fast by itself, and how to turn it off.
- [Time series tables](time-series-tables.md): store readings from sensors, meters or logs and read them by time.
- [Adding readings in bulk](ingest.md): send thousands of readings in one request or with the command line, safely.
- [Retention and summary tables](retention-and-summaries.md): remove old readings for good, and keep hourly or daily values that outlive them.
- [Converting a table](converting-a-table.md): turn a large table of readings into a time series table, and back.
- [Suggestions](suggestions.md): the changes DeskDB proposes from your data, where to find them and how to apply or hide them.

## Working with others

- [Sharing](sharing.md): members, roles, invitations, public links.
- [Snapshots](snapshots.md): save a base as it is now, and go back to it.
- [Automations](automations.md): do something when a record changes, or on a schedule.
- [API tokens](api-tokens.md): let a script or another program use your data.
- [Use DeskDB's PostgreSQL from another app](postgres-from-another-app.md): show a base in a dashboard, or give a program a database of its own.
- [Personal data](personal-data.md): mark fields that hold information about people, and decide who sees them.
- [AI agents](agents.md): let an AI assistant work with your data, safely.

## Good to know

- Most buttons you see depend on your role. If a button is missing, your role probably does not allow it. Ask a workspace owner or admin. [Sharing](sharing.md#roles) lists what each role can do.
- Press `Ctrl+K` to open the command palette. Type to jump to a base, a table or an action.
- The theme (light, dark or system) and the language (English or German) are set in the menu behind your initials in the header (on a phone, in **Menu**).
- Names in **bold** on a guide page are the labels you see on screen.

For the technical details behind a page, the guide links the reference documents, such as [Permissions](../PERMISSIONS.md).
