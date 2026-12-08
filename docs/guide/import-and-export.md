# Import and export

## Import a spreadsheet

You need a role that may import: owners, admins and editors.

1. Open the table that should receive the data and open **More toolbar actions** ("…") in the toolbar and choose **Import**.
2. Choose the source:
   - **Upload CSV / XLSX**: a `.csv`, `.tsv`, `.txt` or Excel `.xlsx` file. For Excel, pick the **Sheet**.
   - **Paste rows**: copy cells in Excel, Google Sheets or a CSV and paste them in.
3. Check the options. DeskDB detects most of them (**Auto**): the **Delimiter**, whether **First row has headers**, the **Locale**, and the date order (**Dates**). Change them if the preview looks wrong. The locale decides how numbers and dates are read: **English** uses a dot for decimals, **German / Excel EU** uses a comma.
4. Choose **Preview mapping**. For each column of your file, choose the **Action**:
   - **Map field**: put the values into an existing field.
   - **New field**: create a field from the column.
   - **Skip**: ignore the column.
   The preview shows sample values (**Samples**) so you can see what goes where.
5. Choose the **Mode**:

   | Mode | What happens |
   |---|---|
   | **Append** | New records are added. The default. |
   | **Upsert** | Records that match on the **Match field** are updated. The others are added. |
   | **Replace all** | The existing records move to the trash first, then the file is imported. The screen warns you: **Existing rows move to Trash before importing.** |

6. Choose **Import records**.

When the data has rows that do not fit a field, for example text in a number column, you have two choices. Without **Skip invalid rows**, the import stops and lists the problem rows (**Row 12 (Amount): …**), and nothing is imported. With it, DeskDB imports the valid rows and lists the ones it skipped. The result reads like "120 created, 5 updated, 3 skipped".

Limits: a file of up to 25 MiB, 50,000 rows and 200 columns. Big imports run in batches. Records made by an import show **via an import** in their [history](history-and-trash.md#history-of-a-record). The records of **Replace all** can be restored from the [trash](history-and-trash.md#trash).

Tip: before a large import, take a [snapshot](snapshots.md). Then going back is one click.

## Export

Open **More toolbar actions** in the toolbar of a view and choose **Export**. Pick the **Format**: **CSV**, **Excel (.xlsx)** or **JSON**. For CSV and Excel, pick the **Locale**, so that Excel on a German computer opens the file correctly.

The export respects what you see: the active filters, search, sorts and visible fields of the view. To export everything, use a view without filters. Everyone who can read a table may export it, including viewers. Fields hidden from your role are not in the file.

An export is written to the [audit log](../AUDIT.md), so owners and admins can see who exported what.

## Export a base as a template

On the base overview, **Base actions** > **Export as template** downloads a file with the structure of the base: tables, fields and views, optionally with the records. Use it to start a new base with **Import a template file** on the Bases page. Members, personal views, shared links and comments are not in a template. See [Templates](../TEMPLATES.md).

## A copy of a base with everything

For an exact copy at a point in time, including links between records and attachment files, use a [snapshot](snapshots.md) and **Fork** it into a new base.
