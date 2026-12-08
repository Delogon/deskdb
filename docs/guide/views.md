# Views

A view is a saved way of looking at a table. The records are the same in every view. Only the layout, filters, sorts and visible fields differ. Changing a record in one view changes it everywhere.

## Create and manage views

Use the view switcher above the table. Choose **Create view**, give it a **View name** and a **View type**:

| Type | Good for | Needs |
|---|---|---|
| **Grid** | Spreadsheet-style work. The default. | |
| **Kanban** | Moving cards between stacks, like a task board. | A single select or collaborator field to **Stack cards by**. |
| **Calendar** | Things with dates. Month, week and agenda layouts. | A date or date and time field. Optionally an end date. |
| **Gallery** | Cards with a cover image. | An attachment field for the cover (**Cover attachment field**). |
| **List** | A compact list of records. | |
| **Form** | Collecting records. See [Forms](forms.md). | |
| **Chart** | Counts and totals by month, by status or by the hour. See [Charts](charts.md). | A date or date and time field, or a single select field, for the horizontal axis. |
| **Tree** | Records under their parents, such as departments or parts. See [Hierarchies and networks](hierarchies-and-networks.md#tree-view). | A link to the same table that is marked as a hierarchy. Not for [time series tables](time-series-tables.md). |
| **Network** | The records around a record and how they are linked. See [Hierarchies and networks](hierarchies-and-networks.md#network-view). | Link fields. Not for time series tables. |

Open the menu of a view (the three dots) to **Rename view**, **Duplicate view**, **Lock configuration**, move it up or down, **Copy view link** or **Move to trash**. A view in the trash can be restored. See [History and trash](history-and-trash.md#trash).

### Shared and personal views

Shared views are seen by everybody in the workspace who can open the base. Only editors, admins and owners can change them. **Personal views** are yours alone. Everyone, even a viewer, can make personal views. Use **Make this view personal** when you create a view for your own use.

### Lock a view

**Lock configuration** stops everyone from changing a view's filters, sorts and fields by accident. People can still search in a locked view, but the search is not saved. Choose **Unlock configuration** to edit again.

### Share a link to a view

**Copy view link** puts a link on your clipboard. People who can open the base see the same view, scrolled to the same place, with the same rows selected. It is not a public link. For a link that anyone can open, see [Sharing](sharing.md#public-links).

## Filter, sort, group and hide

The toolbar of a grid view is one row: the view switcher, **Add record**, then **Filters**, **Sort**, **Group**, **Fields**, **Color** and **Search records**, and **View settings**. **Undo record change** and **Redo record change** sit at the right end, next to **More toolbar actions** (the "…" button). On a narrow screen the row scrolls sideways and never wraps onto more rows. Each change is saved with the view, unless the view is locked.

- **Filters.** Add one or more conditions, such as "Status is not Done" or "Amount at least 3". Opening **Filters** on a view without a filter shows one empty condition, already set to the first field you can filter by, and the cursor is in it. Fill in a value to filter. A condition without a value (other than **Is empty** and **Is not empty**) is not applied and does not mark the view as filtered. Choose to match all conditions or any of them. **Add group** nests conditions. Conditions available depend on the field type: **Equals**, **Does not equal**, **Contains**, **Does not contain**, **Is empty**, **Is not empty**, **Greater than**, **At least**, **Less than**, **At most**.
  If AI is set up in your workspace, **Describe what you want to see** turns a sentence into conditions. You review them first and nothing changes until you choose **Apply this filter**. See [AI](../AI.md).
- **Sort.** **Add a sort field**, choose ascending or descending, and use **Increase sort priority** to put one sort ahead of another.
- **Group.** **Add a grouping field** to split the rows into collapsible groups with a count. Use **Expand all** and **Collapse all**.
- **Fields.** Show or hide fields for this view. **Find fields** searches in a long list, **Hide all** hides every field that can be hidden.
- **Search records** looks in all visible text. **Clear and close search** ends it.
- **More toolbar actions** holds **Import** (for roles that may import), **Export**, **Keyboard shortcuts** and **Screen reader mode**. Use the arrow keys to move in the menu, `Enter` to choose and `Esc` to close it.

## Look of the grid

- **Row height**: **Short**, **Medium**, **Tall** or **Extra tall**. Find it under **View settings** in the toolbar.
- **Frozen columns**: keep the first columns in place while you scroll sideways. Also under **View settings**.
- **Color**: colour rows from a select option, or colour them by rules. Choose the **Color target**, for example the **Whole row**.
- **Column summaries**: choose a summary under a column, such as **Count**, **Empty**, **Filled**, **Unique**, **Sum**, **Average**, **Minimum**, **Maximum**. Date fields offer **Earliest** and **Latest**, checkboxes offer **Checked**.
- Drag a column border to resize it. Move a column with its header menu or with the keyboard, see [the grid keyboard guide](grid-keyboard.md).

## Kanban

Drag a card to another stack to change its value. Without a mouse, use the **Move to…** button on the card (its label names the card) and choose the stack from the list. Cards show their fields the way the grid does: stars for a rating, a checkbox, numbers with separators, coloured chips for choices, formatted dates and people. They are read-only; open the record to edit. Fields with no value are left out of the card. **Add card** in a stack creates a record that already belongs to it. Cards without a value sit under **Uncategorized**, a stack that appears only when it holds a card (or while you drag one).

## Calendar

Choose the **Start date field** and optionally an **End date field** for events that last several days. Switch between **Month**, **Week** and **Agenda**. **Today**, **Previous period** and **Next period** move around. Choose **Add record on** a day to create a record there.

A new calendar opens on the current month. If that month has no records and you have not moved to another one, the calendar jumps to the nearest month that has records (the next one with records, otherwise the latest earlier one) and says, for example, "No records in December 2026; showing January 2027". **Back to today** returns to the current month. On a phone-width screen (under 640 px) the month and week layouts show an agenda: only the days that have records, each with its records, instead of the seven-column grid.

## Gallery

Each record is a card that shows its fields the way the grid does and leaves out empty ones. The list view shows records the same way, one line each. Choose how the cover image fits: **Fill card** or **Show full image**.

## Large tables

Views load records in pages and fetch more as you scroll. If the end of the list is not reached yet, use **Load more records**. Filters and sorts always apply to the whole table, not just the loaded rows.
