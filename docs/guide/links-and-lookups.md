# Links, lookups and formulas

Real data is spread over several tables: customers and orders, projects and tasks. A **linked records** field connects a record in one table to records in another. **Lookups** and **rollups** then bring values across the link, and **formulas** calculate.

## Link two tables

1. Add a field of the type **Linked records** and choose the table to link to. Both tables must be in the same base.
2. In a cell of the new field, choose **Link records**. A search box opens (**Search by name…**). Pick the records to link.
3. To link to a record that does not exist yet, type its name and choose **Create "name"**. DeskDB makes the record in the other table and links it.

In the record panel every choice is shown and saved at once. You can keep choosing while a save runs. If a save is refused, the list goes back to what is stored and a message says why.

To remove a link, choose **Unlink** next to a name, or **Unlink all**. Unlinking never deletes a record.

A field can link to at most 1000 records in one cell. In a one-to-many link, a record can be linked from only one place. Records already linked elsewhere show **Already linked in another record**.

What happens when you delete a linked record is decided when the link field is made: either the links to it are cleared, or the deletion is refused while links exist. The details are in [Links](../LINKS.md).

## Lookup: show a value from a linked record

A **Lookup** field reads one field of the linked records. For example, a Tasks table links to Projects, and a lookup shows the **Deadline** of each task's project.

1. Add a field of type **Lookup**.
2. Choose the link field that connects the tables, and then the field to read from the other table.
3. Choose which value to show when there are several, such as the first or the last.

A lookup is read-only. It updates by itself when the source changes.

## Rollup: calculate across links

A **Rollup** works like a lookup but combines the values into one: **count**, **sum**, **average**, **min**, **max**, **unique count**, and for text or checkboxes **concat**, **all** and **any**. For example a Projects table can roll up the **Hours** of its tasks into a total.

Numbers are exact: sums do not lose cents to rounding. A rollup cannot be sorted or filtered. It can also combine the results of a formula in the linked records. A value that could not be calculated, for example after a division by zero, is left out like an empty one.

## Formula: calculate within a record

A **Formula** field computes a value from the other fields of the same record. Write field names in braces:

```
{Price} * {Quantity}
IF({Paid}, "Finished", "Open")
DATEADD({Start}, 14, "days")
{First name} & " " & {Last name}
```

- Text is in quotes. `&` joins text. The usual `+ - * /` work on numbers.
- Functions have capital names, for example `IF`, `ROUND`, `UPPER`, `TODAY`, `DATETIME_DIFF`. The full list, with rules for blanks and dates, is in [Formulas](../formulas.md).
- If a formula has a mistake, DeskDB marks where and says what is wrong before you can save it.
- A formula that reads a field depends on it. If you rename that field, the formula keeps working. DeskDB refuses to trash a field that other fields read, and tells you which ones. See [Tables and fields](tables-and-fields.md#before-you-trash-a-field).

Formulas can use text, number, checkbox and date fields of the same record, and other formulas, lookups and rollups. They cannot use attachments, collaborators, links or select fields.

### Calculate with values from linked records

A formula can read a lookup or a rollup. This is how an order adds up its lines:

1. **Products** has a **Price**.
2. **Order lines** links to Products, and has a **Quantity** and a lookup **Unit price** that shows the price of the product.
3. A formula **Amount** in Order lines calculates `{Quantity} * {Unit price}`.
4. **Orders** links to Order lines, and a rollup **Total** adds up the **Amount** of the lines.
5. A formula in Orders can go on from there, for example `{Total} * 1.19`.

When a price changes, every amount and total follows by itself.

A formula that reads a lookup or a rollup has the same limits as they do: you can show it, export it and roll it up, but you cannot sort, filter, group or summarise by it. If a view already sorts or filters by a formula and you change it to read a lookup, the view stops doing so and shows all its records. A shared link of a view that filters by it stops working until you change the filter.

## Hidden and read-only

A formula, lookup, rollup, auto number and the created and modified fields are read-only: you see them but cannot type into them. If a role does not allow a field (see [Sharing](sharing.md#narrow-what-a-role-may-do-in-one-base)), its values are hidden from that person in lookups and rollups too.
