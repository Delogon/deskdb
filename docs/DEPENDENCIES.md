# Dependencies

Status: backend of milestone M2 "Dependency safety". Companion to [`LINKS.md`](LINKS.md),
[`formulas.md`](formulas.md) and [`ARCHITECTURE.md`](ARCHITECTURE.md). This file is the
handoff for the formula, lookup and rollup field types, and for the web client that shows
what a change will touch.

## 1. The model

Every computed field reads something else: a link reads the records of a table, a lookup or
rollup reads a link field (and through it a field of another table), a formula reads fields of
its own record, lookups and rollups included. The base keeps a **dependency graph** of these reads. Its nodes are the live
fields and tables of one base; its edges are **stable ids**, never names:

```
lookup "Price"  ──reads──▶  link "Items"  ──reads──▶  table "Items"
rollup "Total"  ──reads──▶  link "Items"
formula "Total" ──reads──▶  number "Price", number "Qty"
formula "Gross" ──reads──▶  rollup "Total"
```

An edge says "the field on the left cannot be computed if the thing on the right changes type
or goes away". A rename touches no edge. A self-link (a link whose target is its own table)
is a normal edge from a field to a table, and it is always allowed.

**Edges are derived, not stored.** The options of a field are the single source of truth, and
the graph is rebuilt from them whenever a schema change is checked. There is no second copy
that can drift. Building it is one query over the live fields of the base.

### How a field type registers dependencies

A computed field type implements up to three optional interfaces next to `Type`. All live in
`internal/fieldtypes/dependent.go`; `internal/tables` finds them by type assertion, so a type
that is not computed (a text field, a select) implements none and has no outgoing edges.

```go
// Dependencies names what a computed field reads, by stable id.
type Dependencies struct {
    Fields []uuid.UUID // fields it computes from
    Tables []uuid.UUID // tables whose records it reads
}

// Dependent: what the field reads. This is what makes it a node of the graph.
type Dependent interface {
    Dependencies(options json.RawMessage) (Dependencies, error)
}

// Preparer: checks the options against the live fields of the base when the
// field is created or changed, and returns the options to store.
type Preparer interface {
    Prepare(options json.RawMessage, self FieldRef, fields []FieldRef) (json.RawMessage, error)
}

// Revalidator: whether the field still computes after a field it reads
// changed (§3).
type Revalidator interface {
    Revalidate(options json.RawMessage, self FieldRef, changed uuid.UUID, fields []FieldRef) error
}
```

`FieldRef` is a field as the graph sees it: stable id, table, name, type, options and the
physical column. `fields` holds every live field of the base, so a lookup can name a field of
the table its link points at; a formula keeps the ones whose `TableID` is its own.

The contract for the four computed types:

| Type | `Fields` | `Tables` | Stored in options as | Implements |
|---|---|---|---|---|
| `link` | — | the target table | `targetTableId` | `Dependent` |
| `lookup` | the link field it reads, and the field of the target table it shows | — | `linkFieldId`, `targetFieldId` | `Dependent`, `Preparer`, `Revalidator` |
| `rollup` | the link field it reads, and the field of the target table it aggregates | — | `linkFieldId`, `targetFieldId` | `Dependent`, `Preparer`, `Revalidator` |
| `formula` | every field it references: exactly `Compiled.FieldIDs` | — | `fieldIds` | `Dependent`, `Preparer`, `Revalidator` |

`ValidateOptions` cannot see the table, which is why resolving references is `Prepare`'s job:
it runs inside the transaction that writes the field, after `ValidateOptions`, with the
graph already loaded. The formula type compiles its source there with a resolver built from
the fields of its own table, stores `Compiled.FieldIDs` in the options
(`docs/formulas.md` §10, step 3), and returns the same list from `Dependencies`, so the
graph never reparses a formula. A reference to a field of another table does not resolve,
because the resolver only offers the formula's own table. `Dependencies` must be
deterministic and must only name ids `Prepare` accepted; the graph deduplicates them and
drops a zero id.

The integration tests in `internal/integration/dependencies_test.go` show the whole
contract with the real compiler: a `Preparer` that compiles, the edges that come out of
`Compiled.FieldIDs`, the cycle the graph refuses, and a `Revalidator` that compiles again.

A cycle is a path of **field-to-field** edges that comes back to where it started: a formula
that references itself, two formulas that reference each other, or a lookup chain that
crosses tables and returns. Cycles are refused when the field that closes one is created or
changed (`422`), before anything is written. A self-link is not a cycle: a table node has no
outgoing edges, so the walk ends there.

## 2. The lock

Schema changes are serialised **per base**, because a dependency can cross tables: a link on
table A reads table B, a lookup on A reads a field of B. Every change to a field or table
takes the base schema lock (`pg_advisory_xact_lock` on `base:<id>`) **before** it locks the
table row, loads the graph, checks the policy below and writes. Restore and purge hooks take
it in the same position, after the trash entry and before the table row.

The consequence the computed types can rely on: **inside the transaction that writes a
schema change, the graph is complete and current.** A dependent added by somebody else is
either visible to the check or waits for the lock; a preview is never trusted, and the
policy is evaluated again at write time. The conversion token covers the dependent set for
the same reason (§4).

Record reads and writes keep their shared lock on the table row and never take the base lock.

## 3. The policy

A change is **supported** when every dependent keeps computing exactly as before, and
**invalidating** when a dependent would read something else, read nothing, or compute with a
type it was not checked against. The policy is deterministic and lives in one place
(`internal/tables/dependencies.go`); clients show it and the server enforces it.

| Change to field X | Policy | With dependents |
|---|---|---|
| rename, description, required, unique, default value, order | supported | allowed; nothing to show |
| select options: add, rename, recolour, reorder, merge, remove a choice | supported | allowed (a removed choice clears its values, as before) |
| link: `deleteBehavior` | supported | allowed |
| link: `relation` (one-to-many ↔ many-to-many) | supported | allowed; the existing claim check still applies |
| **type change** through `PATCH` (`fieldtypes.CanChange`) | invalidating | `409`, naming the direct dependents |
| **type conversion** (preview and confirm) | invalidating | preview reports `blockedReason` and `impact`; confirm is `409` |
| **link: `targetTableId`** | invalidating | `409`, naming the direct dependents |
| **trash the field** | invalidating | `409`, naming the direct dependents and counting the rest |
| **trash a table** that live link fields of other tables point at, or whose fields they read | invalidating | `409`, naming the links and readers |
| edit a computed field's own definition (its formula, its link field) | revalidated | its own reads must be live and must not close a cycle (`422`), **and** its readers must keep computing, which without a `Revalidator` they do not (`409`) |
| rewrite a formula that a lookup or rollup reads | revalidated | allowed while its result keeps its type, `409` otherwise |
| let a plain formula read a lookup or rollup | revalidated | `409` when another plain formula reads it, see below |
| restore a computed field | revalidated | every dependency must be live: `422` "restore X first"; a formula must still compile and keep its type |
| restore a table whose fields read a table still in the trash | revalidated | `422` "restore X first" |

An invalidating change with dependents is **refused, never cascaded**: the server does not
remove a field the user did not ask to remove. The client asks for the impact first
(§4), shows the list, and the user removes or changes the dependents. A table in the trash
whose only inbound links are its own self-links can be trashed; the self-links go with it.
The check happens in the order a user fixes things: a request that is not valid on its own
(an unknown read, a cycle) is refused as `422` naming that; only a valid request is then
measured against its readers.

Whether a dependent survives is asked of the dependent's type, not assumed. Every direct
reader is asked once, through `fieldtypes.Revalidator`, with its own options, the id of the
field that changed and the live fields with the change applied:

```go
type Revalidator interface {
    // Revalidate reports whether the field still computes after a field it
    // reads changed. A nil error must mean it computes exactly as before,
    // including its own result type: nothing rechecks the fields that read
    // it in turn.
    Revalidate(options json.RawMessage, self FieldRef, changed uuid.UUID, fields []FieldRef) error
}
```

A type that does not implement it gets the default: a **type change of something it reads
invalidates it**, and so does a **new definition of a computed field it reads**; an
options-only change of a plain field or a link's rules do not. A `nil` error keeps the
change supported, any error refuses it with that error's sentence. The formula type is
expected to implement it by compiling its source again against the changed field, which is
what makes `T({Name})` survive `text → email` and `{Price} * 2` refuse `number → text`.

A formula that reads a lookup or a rollup, directly or through another formula, is a derived
formula ([`formulas.md`](formulas.md) §10): it can be shown and rolled up, but not sorted or
filtered. A change must not turn a formula into one behind its owner's back. So a plain formula
that another plain formula reads cannot start to read a lookup or rollup: take it out of the other
formula first, and put it back afterwards. The other direction is allowed. A formula that reads
one which stopped being derived stays derived until it is saved again.

## 4. The API

`GET /api/v1/fields/{fieldId}/impact` and `GET /api/v1/tables/{tableId}/impact` return the
same shape:

```json
{
  "direct": [
    { "fieldId": "…", "name": "Total", "type": "formula", "tableId": "…", "tableName": "Orders",
      "path": ["…Total"], "via": "…Price" }
  ],
  "transitive": [
    { "fieldId": "…", "name": "Margin", "type": "formula", "tableId": "…", "tableName": "Orders",
      "path": ["…Total", "…Margin"], "via": "…Total" }
  ],
  "total": 2
}
```

`direct` lists the fields that reference the field or table itself. `transitive` lists the
fields that depend on it through another dependent field, breadth first. `path` is the chain
of field ids from the direct dependent to the field itself, and `via` is what the field reads
directly: the changed field or table for a direct reader, the previous id of `path` for a
transitive one. For a table, a reader of one of its fields names that field in `via`, which
is how the table trash is explained. Both lists are ordered by table order, then field order,
so the same schema always produces the same answer. The ids are stable ids and are what a
link to the dependent in the UI should use.

The field conversion preview carries the same `impact` object and, when a reader cannot
compute with the new type, `blockedReason`. The preview token covers the dependent set, so a
dependent added between preview and confirm makes the confirm answer `409` ("preview again")
instead of silently invalidating it.

The field editor shows the dependency list before saving edits. The field and table
trash confirmations show the same list and enable trashing only when there are no
dependents. The server checks again under the base lock before applying either change.

## 5. What the other modules may rely on

- **Records**: every live computed field's dependencies are live and keep the type they
  were checked against. A page query never meets a formula whose column is gone.
- **Lookups and rollups**: a link field that is read by a lookup or a rollup cannot be
  pointed at another table or trashed until that field is changed or removed.
- **The formula editor**: `impact` of a referenced field is what a "X fields use this field"
  hint shows; the `422` of a cycle names the chain that closes it.
- **The trash**: restoring a computed field re-checks its dependencies under the base lock
  and refuses, naming what has to come back first.

## 6. Current limits

- Removing a field or table with dependents requires resolving those dependencies first.
- The impact endpoints list the fields that read the given field or table. To see the fields
  a computed field reads, consult its options.
- Purging a table while one of its fields is being restored can deadlock if purge tries to
  delete the child trash entry held by restore.
