# Hierarchies and networks

Links turn a base into a graph. Some links form a **tree**: a department has a parent department, a task has a parent task, a part belongs to an assembly. Others form a **network**: who knows whom, what depends on what. DeskDB can answer three questions about both:

- What is **below** this record, all the way down?
- What is **above** it, up to the top?
- How are these two records **connected**?

Each answer follows only the links you may see. A link field that is hidden from you, a table that is hidden from you and a link that shows personal data you may not see are not followed, and an answer that stopped for one of these reasons (or because it reached a limit) says **truncated**, without saying which.

## Make a link a hierarchy

A link from a table to itself can be marked as a **hierarchy**: set `"hierarchy": true` in the options of the link field (the field editor of the web app has no checkbox for it yet; use the API or the field options of an agent with the schema capability). The field then holds at most one record, the parent, and DeskDB refuses a link that would make a record its own ancestor. The message names the loop, for example `HQ > Sales > EMEA > HQ`.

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
