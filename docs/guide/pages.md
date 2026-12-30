# Build a page by hand

A page shows blocks beside and below each other: lists, charts, single records, totals, forms,
buttons, text. It is a way to look at a base and to work with it, made for one purpose.

To have an AI agent do the work, see [Build a page with your AI agent](pages-with-ai.md).

## Make a page

Choose **New page** in the menu of pages or on the overview of the base. You see it when you may
edit pages. Start with a **Blank page**, or with a template:

| Template | Shows | Needs |
| --- | --- | --- |
| Task tracker | My open tasks, tasks by status, the number of overdue ones, **Mark done** | A table with a status, a person and a due date |
| Small CRM | A pipeline board, deals by month, a form for new contacts | Contacts with an e-mail address, and deals with a stage and a close date |
| Inventory | Items that run low, all items, **Restock** | A table with a quantity |
| Monitor | The latest values and a chart by hour | A time series table with a number |
| Team directory | People as cards, and the details of one | A table with an e-mail address |

Each template says which tables it uses. DeskDB finds them by the type and the name of their
fields. When a table is missing, the template offers to create it. Only people who may change the
structure of the base can do that. The new page is a draft that only you see. Change who sees it
when it is ready.

The inventory page counts 10 pieces or fewer as low, and **Restock** sets the quantity to 50.
Change both numbers in the page settings, under the variables `lowStock` and `restockTo`.

When your tables already fit a template well, the [Suggestions](suggestions.md) of the base
propose that page.

A base that you start from a starter (project tracker, CRM, inventory, content calendar) comes
with such a page already.

## Edit a page

Open the page and choose **Edit page**. You see the button when you may edit the page. Nothing
changes for others until you save.

1. **Add block** lists the kinds of blocks with what each is for. Choose one, then its table. The
   block starts with fields and a title that fit the table.
2. Select a block to see its properties on the right. A problem is shown beside the property
   that causes it. On a small or zoomed window the properties open over the page: press Enter
   on the block's handle, or select the block and choose **Properties** (on a phone, tap the
   handle).
3. **Save** writes everything as one version.

On a phone, undo, redo, the page settings, the version history and the AI request are under
**More actions**.

### Move and resize

Drag a block to move it, and drag its lower right corner to resize it. With a finger, drag the
handle. Other blocks make room. With the keyboard, go to the handle of a block:

| Key | Does |
| --- | --- |
| Arrow keys | Move the block |
| Shift and an arrow key | Resize it |
| Enter | Opens its properties |
| Delete | Removes it |
| Ctrl+Z, Ctrl+Shift+Z | Undo and redo |
| Ctrl+S | Save |

A screen reader says the new place after each step. On a narrow screen the blocks stand below each
other; there you change the place with the numbers under **Position**. A number there applies
when you leave the field or press Enter.

### Let people choose what they see

A **variable** holds what somebody chose on the page. Filters, lists and buttons set it, and other
blocks use it.

- When you add a **Record** or **Totals** block, the editor asks which record it shows. "The one
  that people choose" creates the variable and puts a filter above the block.
- To show only the orders of that record in a list, add a condition to the filter of the list and
  choose the variable as its value.
- To choose a record with a click in a list, set "A click sets" to the variable.

A list whose filter uses a field that is hidden from you says "Some filters do not apply to you." and
can show more records. A number or a chart with such a filter is not shown to you.

The page settings list the variables with the blocks that use them. A variable can start with a
value. Its name has letters, digits and `_` and begins with a letter.

**Who sees this page** is in the page settings too. Choose an entry, then **Change access**. This
applies at once, without saving the page.

The address of a page can carry such a choice, so that you can link a page as you see it. Before a
button changes something with a value that came from the address, it asks you and names the record.

## When somebody else saves

If the page changes while you edit it, you see who saved and which blocks changed. You can use
their version or keep yours. Both stay in the version history.

## Version history

Every save makes a version. Select one to see the page as it was, and **Restore this version** to
go back. That makes a new version, so nothing is lost.

## Keep pages in version control

The command line can write the pages of a base to files and write them back. Run
`deskdb pages pull <base>`, edit a file, check it with
`deskdb pages push <base> pages --dry-run`, then push without `--dry-run`. A push makes a new
version, so you can restore the old one. If somebody changed the page after your pull, the push
is refused. See [the command-line client](../CLI.md#page-files).
