# Suggestions

DeskDB looks at what you give it and proposes a change, with its reasons in numbers. No model is involved. It never makes a change by itself: you apply a suggestion, hide it, or ignore it. A suggestion holds numbers and the names of tables, fields and options, never a value from a record.

## Where they are

- **The Suggestions tab** of table health, on the overview page of a base, lists every suggestion of the base, grouped by table.
- **The badge** in the header of a base shows how many are open and leads to the tab. There are no pop-ups.
- **The field menu** of a text field shows a suggested type, with a link to all suggestions.
- **The import dialog** says which columns name records of another table, with a link to the suggestions of the base.
- **AI agents** see the open suggestions of their owner in `deskdb_describe_base`.

You only see suggestions you can act on. Changing the schema needs the schema right (the editor role or above), a page needs the right to create pages (the editor role or above), an automation needs the right to manage automations, and converting a table to a time series needs the base admin role. While permission rules or hidden personal data narrow what you see in a base, you cannot change its structure, so those suggestions are not shown. A field you cannot see is never named.

The badge counts what the daily check found and what has been looked at since. A new suggestion can take until the next day to be counted. It is in the tab at once, except for links and lookups, which are worked out in the background. A suggested page is counted at once.

A suggested page needs more than the right field types, so that an ordinary table is not proposed. A task tracker needs telling names, a small CRM needs one table named like contacts or deals, and an inventory or team directory needs a table named like one.

## What is suggested

| Suggestion | When | Apply |
|---|---|---|
| Another type for a text field | Every value fits a checkbox, date, number, e-mail, URL, phone or select. See [Suggested types](../TABLES.md#suggested-types). | **Preview** shows what becomes of the values, then you confirm. |
| A link to another table | A column holds names that match the records of a table. See [Links and lookups](table-health.md#links-and-lookups-from-your-data). | **Review** counts what matches, then you confirm. |
| A lookup instead of a copy | A column repeats a field of the linked record. | **Review**, then confirm. |
| A hierarchy | A link of a table to itself has one parent per record and no loop. | **Apply** switches the hierarchy option on. |
| Personal data | A field may hold personal data, by its name, type or a sample of values that is read on the server and never shown. | **Apply** marks the field. Check it first: members without the permission to see personal data no longer get it, and can no longer change the base’s tables, fields, shared views, share links or pages. |
| Search by meaning | A long text in at least 200 records, with pgvector and an AI provider ready. | Switch it on in the field's settings. It sends text to the provider and costs money. |
| A time series | A large table of readings. See [Converting a table](converting-a-table.md). | Convert it from the table's menu. |
| A page | The tables fit a [page template](../PAGES.md) well, for example a table with a status, a date and a person for the task tracker. No page shows the table that way yet. | **Apply** opens “New page” with the template chosen. Nothing is created until you pick it. |
| An automation or default value | People keep doing something by hand. See [Suggested automations](../AUTOMATIONS.md#suggested-automations). | **Preview**, then create the automation (turned off) or set the default. |

## Not now, never

- **Not now** hides a suggestion for 30 days.
- **Never for this field** hides that kind of suggestion for that field for good. The same kind for another field stays.
- A suggested page has **Never** instead. It hides that template for that table.
- **Show hidden suggestions** lists them, and **Show again** brings one back.

Hiding takes the same right as applying, applies to everyone, and is in the audit log.

## When you import a file

The import dialog shows a box above the column table when the file has a shape worth a proposal.

**A time series.** DeskDB proposes a new time series table when the file has at least 10,000 rows, a date-and-time column that is never empty and runs mostly forward, number columns that measure, optionally text columns that name the series (a device, a site), about one reading per series at a steady rhythm, and no other kind of column. The box says why, in numbers ("48,112 rows, 48 series, one reading about every 5 minutes"), names the time, series and measured columns, and lists what a time series cannot do. Ticking the box imports the file into a new table of the same base; the table you opened stays as it is. Only someone who may create tables sees the proposal. A file that merely has a date (orders, tickets, a bank statement) never gets it.

**A hierarchy.** When a column named like a parent, manager or superior ("Manager ID", "Übergeordnet") refers to values of another column of the same file, DeskDB proposes importing it as a link to the parent, marked as a hierarchy. The import resolves the references itself and lists the rows whose parent is not in the file (they are imported without a parent). If the parents run in a circle, the proposal says so and the import is refused.

**Personal data.** Columns that look like e-mail addresses, phone numbers, IBANs, postal addresses or national id numbers (by their values), or that are named like a name, a date of birth, an address or pay (in English and German), get a checkbox "mark as personal data". Nothing is marked unless you tick it.

**Columns that name records.** A column whose values match the records of another table is listed. The import keeps it as it is; afterwards the base suggests turning it into a link.

## When you create a table

A new table named like a log of readings ("Readings", "Messwerte") gets one line that offers the time series type.

## For developers

The endpoints are `GET /api/v1/bases/{baseId}/health` (findings with `suggestion: true`), `GET /api/v1/bases/{baseId}/suggestions/count` and `POST /api/v1/bases/{baseId}/tables/{tableId}/suggestions/dismissals` with `how` set to `later`, `never` or `restore`. A new kind of suggestion is a table health source plus one line in the list in `internal/tablehealth/suggestions.go`.
