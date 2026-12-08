# Hierarchies and networks

Links turn a base into a graph. Some links form a **tree**: a department has a parent department, a task has a parent task, a part belongs to an assembly. Others form a **network**: who knows whom, what depends on what. DeskDB can answer three questions about both:

- What is **below** this record, all the way down?
- What is **above** it, up to the top?
- How are these two records **connected**?

Each answer follows only the links you may see. A link field that is hidden from you, a table that is hidden from you and a link that shows personal data you may not see are not followed, and an answer that stopped for one of these reasons (or because it reached a limit) says **truncated**, without saying which.

## Make a link a hierarchy

A link from a table to itself can be marked as a **hierarchy**: set `"hierarchy": true` in the options of the link field (in the web app, tick **Hierarchy** in the field settings of a link to the same table; the API takes the same option). The field then holds at most one record, the parent, and DeskDB refuses a link that would make a record its own ancestor. The message names the loop, for example `HQ > Sales > EMEA > HQ`.

If the field already holds links, DeskDB checks them when you turn the option on. A record with several parents, or a loop, stops it, and the message names the records involved. The option stays off until you fix them.

You do not need a hierarchy to walk links, but a hierarchy gives "below" and "above" a clear meaning, and walks along it may go 12 links deep instead of 6.

## Ask for a walk

`POST /api/v1/bases/{baseId}/traverse` takes a mode and the records to start from:

| Mode | Answers |
|---|---|
| `neighbours` | the records within `maxDepth` links (2 by default), in either direction |
| `subtree` | everything below the start |
| `ancestors` | the chain above the start |
| `path` | one shortest chain of links from the start to the record `to` |

The answer lists `nodes` (id, table, label, depth) and `edges` (from, to, link field). `linkFieldIds` limits the walk to some link fields, `direction` (`out`, `in` or `both`) says which way to follow them, and `limit` caps the records (2,000 over the API). For `subtree` and `ancestors` DeskDB uses the hierarchy fields of the start table when it has any; otherwise a link field is read as "contains": below is the way it points.

An AI agent uses the tool `deskdb_traverse` for the same, with at most 200 records. Its description says to prefer it over repeated `deskdb_query_records` calls.

### Example 1: the subtree of a department

Departments has a hierarchy field **Parent**. To list **Sales** and every department under it:

```json
{ "mode": "subtree", "tableId": "<Departments>", "start": ["<Sales>"] }
```

The answer holds Sales at depth 0, its sub-departments at depth 1, theirs at depth 2, and one edge per Parent link. To see the people of all those departments, filter the People table instead of walking: the filter operator **descendant of** on Parent keeps the departments below a record, and a second condition on the link **Department** picks the people in them.

In a view or in the filter tree of the API, the same question is a condition:

```json
{ "operator": "descendant_of", "fieldId": "<Parent>", "value": "<Sales>" }
```

`ancestor_of` keeps the records above a record. A value can also be `{"record": "<id>", "depth": 2}` to stop after two levels. Both operators work only on hierarchy fields.

### Example 2: a parts list explosion

Parts has a link **Components** to Parts (many to many: a wheel is part of several bikes). It is not a hierarchy, so say which way is down: follow the link the way it points.

```json
{ "mode": "subtree", "tableId": "<Parts>", "start": ["<Bike>"], "linkFieldIds": ["<Components>"], "maxDepth": 6 }
```

Every part appears once, at the depth where it is first found, even when it is used in several places; the edges show every use. A loop in the data (a part that contains itself) ends at the part it returns to. To find where a part is used, walk the other way: `"mode": "ancestors"`.

### Example 3: the shortest connection

People has a link **Knows** to People. How does Ann know Eve?

```json
{ "mode": "path", "tableId": "<People>", "start": ["<Ann>"], "to": "<Eve>", "linkFieldIds": ["<Knows>"] }
```

The answer is `found: true` with the `path` (ordered record ids), the `nodes` along it and the `edges` between them. `found: false` means there is no connection through the links you may see within `maxDepth` (6 by default, at most 12 along hierarchy fields). Leave out `linkFieldIds` to search across every link field of the base, through any number of tables: from a project through its team to a department.

The filter operator **within links of** keeps the records at most N links from a record (2 by default, at most 6), in both directions: `{ "operator": "within_links_of", "fieldId": "<Knows>", "value": {"record": "<Ann>", "depth": 3} }`.

## Limits

| Limit | Value |
|---|---|
| Links followed | 6 deep (12 along a hierarchy field); instance settings `traverse.max_depth` and `traverse.max_nodes` |
| Records returned | 2,000 over the API, 200 over MCP |
| Links followed from one record, in one direction | 100 |
| Time | 2 seconds for one walk |
| Records a filter operator reaches | 20,000 |

A walk that reaches a limit returns what it has, with `truncated` set and a hint on what to narrow: lower `maxDepth`, name fewer link fields, or start nearer.

For the technical details see [Links](../LINKS.md).

<!-- M7-D11 -->
## Tree view

A **tree** view shows a table with a hierarchy field as an outline: records without a parent at the top, each with a triangle that opens the records below it. Create a view and choose the type **Tree** (see [Views](views.md)); it picks the table's hierarchy field, and a table with several offers a choice. A table without one says so and tells you where to mark it.

- **Only what you open is loaded.** A table of 100,000 records opens as fast as one of 100: the view reads the top level, 100 records at a time (**Show more** reads the next), and a branch when you open it.
- **Counts.** A closed branch shows how many records lie below it. A number with a plus sign (for example `1000+`) is at least that many: counting stops at a limit.
- **Columns.** The columns of the view stand beside the outline, with values formatted as in the grid (for example a created time reads "Dec 8, 2026, 9:48 PM", not an ISO timestamp). The view's **filter** applies on every level: a record that does not match is not shown, and neither is anything below it. The view's **sort** orders the records among their siblings.
- **Find a record.** The search box above the tree names a record by its primary value and opens every branch above it.
- **Move a record.** Drag it onto its new parent, or press **M** on it (or use the move button at the end of its row) and choose the parent by name; the same dialog can make it a top-level record. A move that would make a record its own ancestor is refused with the message of the link field, for example `HQ > Sales > EMEA > HQ`. You need permission to edit records, and a locked view cannot be changed by a drag.
- **Keyboard.** The tree follows the ARIA tree grid pattern. **Up** and **Down** move between rows, **Right** opens a branch (or steps into it), **Left** closes it (or steps to the parent), **Home** and **End** go to the first and last row, **Page Up** and **Page Down** jump ten, **Enter** opens the record, **Space** opens or closes the branch, **\*** opens all branches at the level of the row, **M** moves the record.

### Example 4: an organisation chart

Departments has a hierarchy field **Parent**. Create a tree view and open **HQ**: Sales and Ops appear with the number of departments under each. Press **M** on Berlin, choose **Sales** and Berlin sits directly under Sales. Try to move HQ under Berlin and DeskDB refuses: it would close a loop.

## Network view

A **network** view draws the records around a record, over the links between them: who knows whom, what depends on what. It **never starts from everything**: choose up to 20 start records (type a name in **Add a start record**), or leave them out. Without start records the view starts from the records its filter finds (the first 20), and without a filter from the first 5 records of the view, so a new network shows a picture at once; add a start record to choose where it starts. The drawing zooms to fit the canvas once the layout has settled; panning or zooming yourself stops it from refitting.

- **How far.** **Links away** is 1 to 3. **All link fields** lets you follow only some of them, from any table of the base; with none ticked, every link field you may see is followed.
- **Colour.** Nodes take the colour of their table, or, for records of the view's table, the colour of the option of a single select field you choose in **Colour by** (read for the first 100 records of the picture).
- **Open and expand.** A click opens the record (a record of another table opens in its table). A double click, or **E** with the keyboard, brings in the records linked to that node.
- **Path between two.** Pick two nodes with Shift+click, or the Space key, or the checkboxes of the list, and press **Path between two**: the shortest chain of links is drawn in the accent colour and written out as text. If there is none, the view says so.
- **At most 500 records.** A larger network is cut at 500, with a note on how to narrow it: start nearer to what you look for, follow fewer link fields, or take fewer links away. A note also appears when a limit of the walk or a hidden link or table left out records.
- **Without a pointer.** The drawing answers the arrow keys (next and previous record), Enter (open), E (bring in neighbours), Space (pick for a path), plus and minus (zoom). **Show as list** replaces it with the same records grouped by distance from the start, each with the records it is linked to written out and buttons to open it, bring in its neighbours or pick it for a path. A screen reader should use the list.

The drawing is loaded when you first open a network view, and uses a 2D canvas, so 500 records are drawn smoothly on a small computer. With reduced motion set in the system, the layout is settled before it is shown.

### What you see

Both views read only through the records and the traversal API, so they show what the same call would show you: a hidden table or link field ends a branch (the network says that some links are not shown), a hidden field is not a column, and a record whose name is personal data you may not see is named by its id in the network and shown as untitled in the tree. A hidden hierarchy field leaves the tree view empty of its setting. A view made for other people shows each of them their own part.

### Share links

A published link of a tree or network view is the read-only list of the records the view's filter selects, with the columns the viewer role sees, like every other view. The outline and the drawing need the app. A filter with the operators **is below**, **is above** or **is within links of** works on the link as in the app, with the same limits (20,000 records). The visitor sees no more than a link to a grid would show.

