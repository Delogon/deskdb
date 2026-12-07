# Personal data

Some fields hold information about people: a name, an address, a birthday, an IBAN, a salary, a health note. Mark such a field as **personal data** and only the people who may see personal data see it. Everyone else works with the rest of the table as if the field were not there.

DeskDB does not make data anonymous and does not make your base compliant with any law. It keeps marked fields out of the way of people and programs that have no reason to see them.

## Mark a field

1. Open the field's settings and tick **This field holds personal data**.
2. Before you save, DeskDB says how many members will stop seeing the field.

You can also mark a whole table (table menu, **Personal data**). That covers every field in it, also the ones you add later.

A formula, lookup or rollup that reads a personal field is personal as well. A link that shows the primary field of a personal table is too. This is automatic.

### A computed field that is not personal

Sometimes a result is fine to share even though it reads personal data, for example an age band computed from a birthday. An owner or admin can tick **This result is not personal data** on that field. A message tells you what this reveals: everyone who can open the table sees the result. The fields it reads stay hidden.

## Who may see personal data

- Owners and admins always may.
- Other members may only when an owner or admin switches **May see personal data** on for them in the members list. New members do not have it.
- In one base you can say otherwise for a member, next to their base role.
- An API token sees personal data only when its owner may **and** the token was given **See personal data**.
- People who open a public view link or a public form never see personal data. A form can still ask for a personal field.

## What it looks like without the permission

The field is hidden, like a field hidden by a role: it is not in the grid, the record, search, exports, history, notifications or the trash. You cannot filter, sort, group or search by it. A note says "3 fields with personal data are hidden from you". A view that filters or sorts by a hidden field explains why part of it is not applied.

You can still add a record and fill in a personal field when you create it, for example in a form. You do not see the value afterwards, and changing it later needs the permission.

## The Personal data page

Each base has a **Personal data** page in its settings. It lists the marked fields, the fields DeskDB suggests marking (by type such as e-mail and phone, and by name such as "address" or "Geburtsdatum"; one click marks them), the members who may see personal data, and the tokens that can. DeskDB never marks a field without you.

## Summary tables, charts and search by meaning

- A [summary table](retention-and-summaries.md) copies the marks of the fields it is made from: a column built from a personal field is personal, and a hidden one is hidden. The mark follows later changes within moments.
- A [chart](charts.md) never draws a sum, average, minimum or maximum of a personal field for someone without the permission to see personal data, and a group of fewer than five records is shown without its count.
- A personal field can be made [searchable by meaning](search-by-meaning.md#personal-data) only when the workspace allows personal data to go to the AI provider, and after one more confirmation.
- Suggestions ([Data shape suggestions](data-shape-suggestions.md)) that a field may hold personal data are advice. DeskDB marks nothing by itself.

## Automations and webhooks

An automation or webhook that reads a personal field can only be set up by someone who may see personal data. Its messages carry personal fields only when **Include personal data** is on.

## Good to know

- A unique personal field still answers "already exists" when someone without the permission adds a value that is taken.
- Snapshots, forks and backups contain everything and stay with owners and admins.

The technical rules are in [Permissions](../PERMISSIONS.md#personal-data).
