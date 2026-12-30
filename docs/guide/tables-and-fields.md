# Tables and fields

A table is a list of records. A field is one column, and every field has a type that decides what it can hold and how it looks.

## Add a field

In the grid choose **Add field**. Give it a name, choose the **Field type** and, if you like, add a description. The type list can be searched.

| Type | Holds |
|---|---|
| Single line text, Long text | Text. Long text can have rich text formatting (turn on **Enable rich text formatting**). |
| Number | A number, whole or with decimals. You choose the format and the decimal places. |
| Checkbox | Yes or no. |
| Single select, Multiple select | One or several options from a list that you manage under **Options**. Each option can have a colour. |
| Date, Date & time | A day, or a day and a time. |
| Email, URL, Phone number | Text that is checked for the right shape. |
| Rating | A number of stars, up to a maximum you choose. |
| Collaborator | A member of the workspace. |
| Attachment | Files. Upload with **Upload files**; you can preview, download and remove them. |
| Linked records | Records of another table. See [Links, lookups and formulas](links-and-lookups.md). |
| Lookup, Rollup | Values read from linked records. Same page. |
| Formula | A value calculated from other fields. Same page. |
| Auto number | A number that counts up by itself. |
| Created time, Last modified time, Created by, Last modified by | Filled by DeskDB. You cannot edit them. |

Every table has one **primary** field. It names the record when it is shown elsewhere, for example in a link or a notification. The primary field cannot be hidden.

## Change a field

Open the field's header menu. You can **Edit field**, **Duplicate field**, move it **left** or **right**, **Hide in view**, or **Move to trash**.

Options you can set while editing include a description, whether the field is required or unique, and a default value for new records.

### Change the type of a field

Choose **Change type** while editing a field. DeskDB never changes the data until you confirm:

1. Choose the new type.
2. Choose **Preview conversion**. It shows how many values will convert, how many are already empty, and how many **will be cleared** because they do not fit. It also shows example values before and after.
3. Choose **Confirm type change**.

In a big table the change runs in the background and shows **Converting, 40%**. You can **Cancel conversion** while it runs. Values that are cleared cannot be brought back by changing the type again, so read the preview. If you are unsure, take a [snapshot](snapshots.md) first.

### Before you trash a field

Other fields may depend on it, for example a formula or a lookup. DeskDB lists them first (**One field depends on this field**). You have to change or remove those fields before the field can go to the trash. A trashed field can be restored from the [trash](history-and-trash.md#trash).

## Hide, find and arrange

Hiding a field only hides it in the current view. It stays in the table, and other views still show it. Hiding a field also hides every formula, lookup and rollup that reads it. To hide or show several fields, use **Fields** in the toolbar. **Find fields** helps in a wide table. See [Views](views.md).

## Select options

For a single or multiple select field, open **Options**. Add an option with **Add option…**, rename it, choose its colour, move it up or down, or remove it. Two options cannot have the same name. You can also merge several options into one: records that used the others then use the target option.

## Rows and records

- Expand a record (the expand button of a row, or `Space` on a selected cell) to see all its fields in a panel, including the hidden ones. There you also find its comments and its history. Use **Previous record** and **Next record** to move on.
- Select rows with the row checkboxes. The bar **Selected record actions** lets you **Duplicate**, **Copy rows**, **Set field value** for all selected rows, and delete them. Deleted records go to the [trash](history-and-trash.md#trash).
- A single edit or paste changes up to 500 records at once.
- **Undo record change** and **Redo** (`Ctrl+Z`, `Ctrl+Shift+Z`) work on your latest edits.

## Typing and pasting numbers

You write numbers the way your language in DeskDB writes them. This holds in the grid, the record panel, forms, filters, **Set field value**, paste, and default values. In German `0,5` is a half and `1.234` is one thousand two hundred and thirty-four. In English `1,234` is that number.

The rules:

- The decimal sign of your language wins: `0,5` in German, `0.5` in English.
- A grouping sign counts only where it cuts the digits into groups of three, and the first group does not start with 0. So `1.234` and `1.234.567` are grouped in German, but `0.5`, `1.5`, `0.234` and `1234.567` are not.
- A dot decimal that is not valid grouping is also read in German: `0.5` is a half.
- A pasted column that holds a value such as `0.5`, and none with a decimal comma or several groups, is data from a program. All of it is read with a dot as the decimal sign, so its `1.125` stays a little more than one.
- A copy made in DeskDB pastes back unchanged. A copy always holds plain numbers with a dot (`1234.5`). Another spreadsheet set to German may read `1.234` from it as one thousand two hundred and thirty-four, so check the numbers there. A copy pasted as plain text in another DeskDB tab is read like any other text.
- A percent field takes `12,5 %`, and a currency field takes its own currency, such as `1.234,50 €`. A minus sign goes in front. Other signs and words are refused.
- Every digit you type is kept. Nothing is rounded.

After you save, look at the value: the panel and the cell show what DeskDB read. A field with no decimal places shows a rounded number.

Numbers from formulas and rollups are shown in your language, with every digit. They are grouped only from 10,000 up (`2026` and `9999` stay as they are, `10,000` is grouped), because such a number can be a year. For importing a file, you choose the **Locale** in the [import](import-and-export.md) dialog instead.

## Unique and required

A **required** field cannot be left empty. A **unique** field cannot repeat a value. When a value does not fit, DeskDB shows what is wrong and does not save it.
