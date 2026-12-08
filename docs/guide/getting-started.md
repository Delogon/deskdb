# Getting started

## Sign in

Open the address your administrator gave you and enter your email address and password. If your organisation uses single sign-on, there is a button for it on the same page. If the administrator allows it, you can also create an account with **Create an account**. Otherwise you need an [invitation](sharing.md#invite-people).

The person who installs DeskDB creates the first account on the `/setup` page, with a setup token from the server. After that, the page is closed.

Setup has three steps, marked "Step 1 of 3" and so on: the administrator account (the password needs at least 12 characters), a second factor with its recovery codes, and the recovery kit. Messages such as "The authenticator app is on." disappear when setup moves to the next step.

Your account page (**Account** in the menu behind your initials in the header) shows the ways you can sign in, and lets you link or unlink a provider and set up [two-factor authentication](../TWO_FACTOR.md). Two-factor means you need a second proof, such as a code from an app, next to your password. Turn it on. Some workspaces require it.

## How things are organised

| Name | What it is |
|---|---|
| Workspace | A group of people and their bases. You see the workspaces you belong to. |
| Base | One database. For example "Project tracker". It holds tables. |
| Table | A list of records of one kind, such as "Tasks". |
| Record | One row of a table. |
| Field | One column of a table. It has a type, such as text or date. |
| View | A way to look at a table: grid, kanban, calendar and so on. |

The **Bases** page lists the bases of your workspace. Use **Filter bases** to narrow the list.

## Make a base

1. On the **Bases** page choose **New base**.
2. Give it a name. You can also choose an icon and a colour.
3. Pick a **Template**: **Blank base**, **Project tracker**, **Inventory** or **Content calendar**. You can also import a template file that someone exported.
4. Choose **Create**.

The base opens on its **Base overview**: its tables, their views, and the trash of this base. To change the name, icon or colour later, use the base's edit action on the **Bases** page.

The **Base actions** menu next to **New table** holds **Automations**, **Webhooks** and **Snapshots** (for those who may use them) and **Export as template**. A base can be exported as a template (**Export as template**) with or without its records. The file holds the structure. It leaves out members, personal views and published links. See [Templates](../TEMPLATES.md).

## Make a table

On the base overview choose **New table**, and name it. A new table has a grid view. Each table card shows the table's full name and its views. Open **Actions for** the table (the "…" button on the card) to **Move table up**, **Move table down**, **Rename table**, **Duplicate table** (with or without records), **Convert table** or **Move table to trash**. The moves work with the keyboard too.

## Add records

In the grid choose **Add record**, or press `Shift+Enter`. Type in a cell to fill it. You can also paste rows from a spreadsheet straight into the grid, up to 500 at a time. For many rows, use [import](import-and-export.md).

## Find things

- **Search records** in the toolbar searches the open table.
- `Ctrl+K` opens the command palette. It finds bases, tables, records of the open base and actions such as **Trash**, **Notifications**, **Members**, **API tokens** and the theme.
- The bar at the top shows the live state of the connection (**Live**, **Reconnecting…**). While it is **Live**, changes made by others appear on your screen at once.

## The header

On a wide screen the header shows the **Search** button (same as `Ctrl+K`), the connection state, **Notifications** and, for instance administrators, **Admin**. Everything else is in two menus:

| Menu | Entry | Opens |
|---|---|---|
| **Workspace menu** | Members | The people of the workspace, see [Sharing](sharing.md). |
| | Audit log | Who did what. Owners and admins only. See [Audit log](../AUDIT.md). |
| | Trash | Deleted items, see [History and trash](history-and-trash.md). |
| **Your initials** (account menu) | Account | Password, sign-in providers, two-factor. |
| | API tokens | Your tokens, see [API tokens](api-tokens.md). |
| | Screen reader mode | Switches the grid to a plain table, see [Accessibility](../ACCESSIBILITY.md). |
| | Theme, Language | Light, dark or system; English or German. |
| | Sign out | Ends your session. |

Both menus work with the keyboard: open with `Enter` or `Space`, move with the arrow keys, choose with `Enter`, close with `Esc`.

On a phone the header shows the logo, the workspace, a search button and one **Menu** button. **Menu** lists Notifications, Admin, and all entries of the two menus above. In a base, the bar under the header shows the full name of the base and a **Tables of this base** menu, in which the open table is ticked, to switch tables. The bar also shows who else has the table open, not you.

## Next

[Tables and fields](tables-and-fields.md).
