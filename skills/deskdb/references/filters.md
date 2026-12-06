# Filters, sorts and values

## The filter tree (MCP tools)

A node is either a group or a condition.

- Group: `{"operator":"and","args":[ ...nodes ]}` or `"or"`. Nesting is limited to 8 levels; flatten deeper trees.
- Condition: `{"operator": <op>, "field": <name or id>, "value": <value>}`. `isEmpty` and `isNotEmpty` take no value.

Operators: `eq`, `neq`, `contains`, `notContains`, `lt`, `lte`, `gt`, `gte`, `isEmpty`, `isNotEmpty`. Which of them a field supports depends on its type; `deskdb_describe_base` with `detail: "full"` lists them per field. An unsupported operator is an error that says so.

Examples:

```json
{"operator":"contains","field":"Name","value":"invoice"}
```

```json
{"operator":"or","args":[
  {"operator":"lt","field":"Due","value":"2026-12-31"},
  {"operator":"isEmpty","field":"Due"}
]}
```

```json
{"operator":"and","args":[
  {"operator":"neq","field":"Status","value":"Done"},
  {"operator":"gte","field":"Points","value":3}
]}
```

## Check first

Not sure a filter is valid? `deskdb_check_expression` returns the normal form, or the error and its position, without querying anything.

## Values

- Text: strings. Numbers: JSON numbers, not strings.
- Dates: ISO 8601 (`2026-12-24`, or with a time and zone for date-time fields).
- Single select: the option label. Multi select: a list of labels. An unknown label is an error that lists the options.
- Links: the linked record's label when it is unique in the target table, else its record id.
- Checkbox: `true` or `false`.
- Formula, lookup, rollup, count, created and modified fields are computed and cannot be written.

## Sorting and paging

`sorts` is a list, most important first. Paging is by cursor: pass `nextCursor` back unchanged with the same filter and sorts. A cursor is not a position you can compute.

## The command line

`deskdb query --filter` takes the same tree, but a condition names the field as `fieldId` (a name works too). See [cli.md](cli.md).
