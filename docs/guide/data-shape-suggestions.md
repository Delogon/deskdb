# Suggestions about the shape of your data

DeskDB looks at what you give it and proposes the right thing, with its reasons. It never does one of these by itself: every suggestion is a proposal you accept or ignore, and a suggestion never shows a value from your data, only numbers and column names.

## When you import a file

The import dialog shows a box above the column table when the file has a shape worth a proposal.

**A time series.** DeskDB proposes a new time-series table when the file has at least 10,000 rows, a date-and-time column that is never empty and runs mostly forward, number columns that measure, optionally text columns that name the series (a device, a site), about one reading per series at a steady rhythm, and no other kind of column. The box says why, in numbers ("48,112 rows, 48 series, one reading about every 5 minutes"), names the time, series and measured columns, and lists what a time series cannot do. Ticking the box imports the file into a new table of the same base; the table you opened stays as it is. Only someone who may create tables sees the proposal. A file that merely has a date (orders, tickets, a bank statement) never gets it.

**A hierarchy.** When a column named like a parent, manager or superior ("Manager ID", "Übergeordnet") refers to values of another column of the same file, DeskDB proposes importing it as a link to the parent, marked as a hierarchy. The import resolves the references itself and lists the rows whose parent is not in the file (they are imported without a parent). If the parents run in a circle, the proposal says so and the import is refused.

**Personal data.** Columns that look like e-mail addresses, phone numbers, IBANs, postal addresses or national id numbers (by their values), or that are named like a name, a date of birth, an address or pay (in English and German), get a checkbox "mark as personal data". Nothing is marked unless you tick it.

## In table health

The health page of a table adds three kinds of advice, each of which can be dismissed:

- **A link that could be a hierarchy**: a link of a table to itself with one parent per record and no loop. One click turns the hierarchy option on.
- **A text that could be searched by meaning**: a long text on a table of at least 200 records, when pgvector and an AI provider are ready. Advice only, because it sends text to the provider and costs money.
- **A field that may hold personal data**, by its name, its type, or a sample of its values that is read on the server and never shown. Check the field and mark it in its own settings.

## When you create a table

A new table named like a log of readings ("Readings", "Messwerte") gets one line that offers the time-series type.
