# Formulas

A formula field computes a value from other fields of the same record. This
document describes the language, the semantics it follows and the functions it
supports, and it is the reference the parser, the type checker and the SQL
compiler in `internal/formulas` are written against.

The compiler is dependency-free: standard library only, plus the package's own
SQL builder and the kernel's error types. It owns no table, no migration, no
request and no field of its own, so the formula *field* — its options, its
column, its API shape and its UI — is wired up by the modules that own tables
and records.

## 1. Entry points

```go
import "github.com/Delogon/deskdb/internal/formulas"

compiled, err := formulas.Compile(source, resolver) // parse, check, compile
if err != nil {
	var problems *formulas.Error             // every problem, in source order
	for _, d := range problems.Diagnostics { // Code, Message, Hint, Start, End
		…
	}
}
compiled.Type          // formulas.Number, Text, Boolean, Date or DateTime
compiled.SQLType()     // "numeric", "text", "boolean", "date" or "timestamptz"
compiled.Expr          // one PostgreSQL expression with $1..$n
compiled.Args          // one value per placeholder, in order
compiled.FieldIDs      // the fields it depends on, once each, first use first
compiled.References    // the same fields with the position of each reference
compiled.AppendExpr(b) // embed it in a statement that already has parameters

formulas.Functions() // the supported function names, sorted
```

A second pass over `FieldIDs` is what a caller needs to keep a dependency graph
and to refuse a formula that depends on itself:

```go
ids := compiled.FieldIDs          // dependencies of this formula
// Store one edge per (formula field, dependency) pair, then walk the graph.
```

### The resolver

`FieldResolver` is the only thing a caller must implement. It maps the text
between braces to a field of the table being compiled:

```go
type Field struct {
	ID     uuid.UUID // stable identity: dependencies and cycles use it
	Name   string    // the label the user sees
	Kind   formulas.Type // Text, Number, Boolean, Date or DateTime
	Column string    // physical column name, unquoted
}
```

The resolver must be deterministic, must only return fields of the table that
is being compiled, and must return `false` for a name it does not know. A field
whose kind is not one of the five scalar kinds (attachments, collaborators,
links, selects) is not usable in a formula; return `false` or its
own kind and the compiler reports the field. Resolving both a label and an ID
is recommended, so a stored formula can be rewritten to IDs and keeps working
after a rename.

The compiler quotes the column with `sqlbuilder.Ident` and refuses anything
that is not a plain identifier, so a resolver cannot inject SQL through
`Column`.

## 2. Syntax

```ebnf
expression     := comparison
comparison     := concatenation [ compareOp concatenation ]
concatenation  := additive { "&" additive }
additive       := multiplicative { ("+" | "-") multiplicative }
multiplicative := unary { ("*" | "/" | "%") unary }
unary          := ("-" | "+") unary | primary
primary        := number | text | field | TRUE | FALSE
                | name "(" [ expression { "," expression } ] ")" | "(" expression ")"
compareOp      := "=" | "==" | "!=" | "<>" | "<" | "<=" | ">" | ">="
```

- **Numbers** are decimal: `12`, `12.5`, `1.5e3`. They travel as text and are
  cast to `numeric`, so no digit is ever lost to a float.
- **Text** is written in double or single quotes: `"EUR"`, `'EUR'`. The escapes
  are `\\`, `\"`, `\'`, `\n`, `\t` and `\r`.
- **Field references** are written in braces: `{Price}`, `{First name}`. The
  braces may not appear in a field name.
- **Names** are case-insensitive: `upper(...)`, `Upper(...)` and `UPPER(...)` are
  the same function.
- **Whitespace and newlines** are free between tokens.
- Comparisons do not chain: write `AND(a < b, b < c)`.

A formula is at most 4000 characters, nests at most 64 levels deep and passes
at most 32 arguments to one call.

## 3. Types

| Type | Meaning | PostgreSQL |
|---|---|---|
| `Number` | exact decimal, never a float | `numeric` |
| `Text` | text | `text` |
| `Boolean` | true or false | `boolean` |
| `Date` | a calendar day, no time, no zone | `date` |
| `DateTime` | an instant | `timestamptz` |

Field kinds map as follows, and a caller implementing the resolver decides it:

| Field type | Formula type |
|---|---|
| single line text, long text, email, URL, phone number | `Text` |
| number, rating, auto number | `Number` |
| checkbox | `Boolean` |
| date | `Date` |
| date and time, created time, last modified time | `DateTime` |
| formula | the type of its result |
| lookup: first, last | the type of the field it reads |
| lookup: join; rollup: concat | `Text`, when the field it reads is usable itself |
| lookup: count; rollup: count, unique count, sum, average, min, max | `Number` |
| rollup: all, any | `Boolean` |
| single select, multi select, collaborator, attachment, link | not usable |

A formula that is only a text literal is `Text`; a formula that is only
`BLANK()` is offered as `Text` as well, because a blank has no type of its own
to store — in PostgreSQL it is an untyped `NULL` that takes the type of the
column it lands in. Every other formula has the type its shape gives it, and
`Compiled.Type` is that type, not the type the surrounding expression wanted.

A text literal takes the type its context needs, and is validated there:
`{Due} < "2026-01-31"` compares dates, `{Price} > "10.50"` compares numbers.
A literal that cannot be read as that type is a diagnostic at the literal, not
a query that fails later.

## 4. Null semantics

`BLANK()` is the empty value. In SQL it is `NULL`.

- **Null propagates.** Arithmetic, comparisons and the text, number and date
  functions return blank as soon as one of their arguments is blank:
  `UPPER(BLANK())` is blank, `1 + BLANK()` is blank.
- **A blank condition is false.** `NULL` in a condition is not true, so
  `IF(blank, a, b)` is `b`, and a row whose condition is blank matches neither
  `TRUE` in a filter nor the `THEN` branch. `AND`/`OR` follow SQL's three-valued
  logic: `AND(FALSE, blank)` is `FALSE`, `OR(TRUE, blank)` is `TRUE`,
  `AND(TRUE, blank)` is blank.
- **A comparison with a blank is unknown, not false.** `{Price} = 10` is blank
  when `{Price}` is blank, and so is `{Price} != 10`. Use `ISBLANK({Price})` to
  test for a blank, and `NOT({Price} = 10)` only when you mean "not equal and
  not blank".
- **Some functions keep a value.** `ISBLANK`, `AND`, `OR`, `NOT`, `IF`,
  `SWITCH`, `MIN` and `MAX` do not return blank just because one argument is:
  `MIN(blank, 3)` is 3. `CONCATENATE` skips blanks, and `T(blank)` is the empty
  string, which is what makes `T({Price}) & " EUR"` safe.
- **`&` is not `CONCATENATE`.** `{Name} & " (x)"` is blank when `{Name}` is
  blank; `CONCATENATE({Name}, " (x)")` is `" (x)"`.

## 5. Dates and times

- A `Date` is a calendar day: `2026-01-31` is the same day everywhere. A
  `DateTime` is an instant, stored as `timestamptz`.
- A date compared with a date and time is taken at midnight **in the database
  session's time zone**. A caller that wants a fixed zone for a request sets it
  on the connection or the transaction.
- `TODAY()` is the database's current date; `NOW()` is the current instant.
  Both use the session time zone.
- `YEAR`, `MONTH`, `DAY`, `WEEKDAY` read a date or a date and time; `HOUR`,
  `MINUTE` and `SECOND` need a date and time, because a date has no time of day.
- `WEEKDAY` is 0 for Sunday through 6 for Saturday.
- `IS_SAME` compares the unit a value falls in, so `IS_SAME({Due}, TODAY(),
  "quarters")` asks whether both are in the same quarter.
- `DATEADD(date, count, unit)` adds calendar units: months and years keep the
  day of the month as PostgreSQL defines it, so `DATEADD("2026-01-31", 1,
  "month")` is `2026-02-28`. `hours`, `minutes` and `seconds` need a date and
  time. A fractional count is truncated towards zero.
- `DATETIME_DIFF(a, b, unit)` is how many whole units lie between `b` and `a`,
  truncated towards zero: seconds, minutes, hours, days and weeks are elapsed
  time, while months, quarters and years count calendar months.
- `DATETIME_PARSE("2026-01-31")` is a date; `DATETIME_PARSE("2026-01-31T09:30:00Z")`
  is an instant. Only a value written in the formula is accepted, so a bad value
  is a diagnostic rather than a query that fails.
- `T(date)` is `YYYY-MM-DD`; `T(dateTime)` is `YYYY-MM-DDTHH:MM:SSZ` in UTC.

## 6. Evaluation errors

PostgreSQL evaluates formulas for the entire query. The compiler guards the
following operations in the generated SQL so the affected records can return a
diagnostic.

| Situation | Result |
|---|---|
| `x / 0`, `MOD(x, 0)` | SQL NULL with `divisionByZero` |
| `SQRT` of a negative number | SQL NULL with `negativeSquareRoot` |
| `POWER` of a negative base with a fractional exponent, `POWER(0, negative)`, `abs(exponent) > 10000` | SQL NULL with `invalidPower` |
| a date or number literal that cannot be read | diagnostic at the literal |
| a regular expression that is not valid in the formula | diagnostic at the pattern |
| a replacement that names a group the pattern does not have | diagnostic at the replacement |
| a unit that is not `years` … `seconds` | diagnostic at the unit |
| a precision that is not a whole number from 0 to 10 | diagnostic at the precision |

The session time zone determines what `TODAY()`, `HOUR`, and the date functions see.
`POWER` can still exceed PostgreSQL's `numeric` range when the base is enormous and
the exponent falls within the documented bound.

### Text comparison

`=` and `!=` compare text exactly, character by character. The ordering comparisons
`<`, `<=`, `>` and `>=` between text follow the sort order of the workspace's language (its sort
locale, `docs/OPERATIONS.md` "Sorting and collations"): in German or English `"apfel" < "Zebra"` is
true and `"Ä" < "B"` is true; in code-point order, which a server without ICU falls back to,
both are false. Text of different case is never equal, whatever the order says. A caller that
wants a fixed order passes `formulas.Options.TextCollation` to `CompileWith`; `Compile` leaves the
database's default.

## 7. Generated SQL and its safety

`Compiled.Expr` is a single expression with `$1..$n` placeholders and
`Compiled.Args` holds one value per placeholder. The three rules of
`docs/ARCHITECTURE.md` §5.4 hold:

1. Function and operator names come from the allow-list in `functions.go`.
   The name in the source text is a key into that list, never SQL text.
2. Every literal is a parameter. Numbers travel as decimal text and are cast
   with `::numeric`, so `0.1 + 0.2` is exactly `0.3`.
3. A field becomes a quoted column, `sqlbuilder.Ident`, from the caller's
   metadata, and only after it is checked to be a plain identifier.

`AppendExpr` renumbers the placeholders for a statement that already has
parameters, and returns the expression parenthesised so it can be dropped into
any expression position:

```go
b := sqlbuilder.New()
b.SQL("SELECT count(*) FROM ").QualIdent(schema, table).SQL(" WHERE ")
b.SQL(compiled.AppendExpr(b))          // adds the parameters, renumbers them
rows, err := pool.Query(ctx, b.Build())
```

The same contract serves a prepared read query and a schema-level use, such as
adding a generated column or a view: the expression is a value expression of
the declared `SQLType()`, with its parameters supplied.

## 8. Function reference

Arguments are checked against the signature, `[]` marks a parameter that may be
omitted and `…` a parameter that may repeat. "Blank in, blank out" is implied
for every function that is not listed under [null semantics](#4-null-semantics).

### Text

| Function | Returns | Notes |
|---|---|---|
| `CONCATENATE(value…)` | `Text` | the text of each argument, blanks skipped |
| `FIND(needle, haystack)` | `Number` | position of the first match, 1-based, 0 when absent, case-sensitive |
| `LEFT(text, count)` | `Text` | the first `count` characters |
| `LEN(text)` | `Number` | characters, not bytes |
| `LOWER(text)` | `Text` | lower case |
| `MID(text, start, count)` | `Text` | `count` characters from `start`, 1-based |
| `REGEX_EXTRACT(text, pattern [, group])` | `Text` | the first match, or capturing group `group` (0 is the whole match); blank when there is none |
| `REGEX_MATCH(text, pattern)` | `Boolean` | whether the pattern matches anywhere |
| `REGEX_REPLACE(text, pattern, replacement)` | `Text` | every match replaced; `\1`…`\9` refer to groups |
| `REPT(text, count)` | `Text` | `text` repeated `count` times |
| `RIGHT(text, count)` | `Text` | the last `count` characters |
| `SEARCH(needle, haystack)` | `Number` | like `FIND`, ignoring case |
| `SUBSTITUTE(text, old, new)` | `Text` | every `old` replaced by `new` |
| `T(value)` | `Text` | the text of any value; empty string for a blank |
| `TRIM(text)` | `Text` | leading and trailing spaces removed |
| `UPPER(text)` | `Text` | upper case |

The `pattern` and `replacement` of the regular-expression functions must be
written in the formula: a pattern from a field could make one row fail the
query for every row. Patterns use PostgreSQL's syntax minus lookahead and
backreferences, and are checked when the formula is compiled.

### Logic

| Function | Returns | Notes |
|---|---|---|
| `AND(condition…)` | `Boolean` | true when every condition is true |
| `BLANK()` | blank | the empty value |
| `IF(condition, then, otherwise)` | any | `otherwise` when the condition is false or blank |
| `ISBLANK(value)` | `Boolean` | whether the value is blank |
| `NOT(condition)` | `Boolean` | negation, blank stays blank |
| `OR(condition…)` | `Boolean` | true when any condition is true |
| `SWITCH(value, case, result… [, otherwise])` | any | the first result whose case equals the value |
| `TRUE` / `FALSE` | `Boolean` | written without parentheses |

### Number

| Function | Returns | Notes |
|---|---|---|
| `ABS(number)` | `Number` | absolute value |
| `CEILING(number)` | `Number` | the smallest integer that is not smaller |
| `FLOOR(number)` | `Number` | the largest integer that is not larger |
| `INT(number)` | `Number` | digits past the decimal point dropped |
| `MAX(number…)` | `Number` | the largest argument, blanks ignored |
| `MIN(number…)` | `Number` | the smallest argument, blanks ignored |
| `MOD(number, divisor)` | `Number` | remainder; blank when the divisor is 0 |
| `POWER(base, exponent)` | `Number` | blank where PostgreSQL could not represent the result |
| `ROUND(number [, precision])` | `Number` | rounded half away from zero; `precision` is 0 to 10, written as a number |
| `ROUNDDOWN(number [, precision])` | `Number` | digits past `precision` dropped |
| `ROUNDUP(number [, precision])` | `Number` | rounded away from zero at `precision` digits |
| `SQRT(number)` | `Number` | square root; blank for a negative number |

`+`, `-`, `*`, `/` and `%` work on numbers. `10 / 4` is `2.5`: all numbers are
`numeric`, so nothing is rounded until it is written down or `ROUND`ed.

A computed number carries the scale PostgreSQL gives it: `SQRT(9)` is
`3.000000000000000`, and `POWER(2, 10)` is `1024.0000000000000`. The value is
exact; a number field formats its own display, so the trailing zeros do not
reach a cell. `T(number)` keeps the scale the value has, which is why a value
that came from a field keeps the precision of that field.

### Date and time

| Function | Returns | Notes |
|---|---|---|
| `DATEADD(date, count, unit)` | same as `date` | `unit` is `years`, `quarters`, `months`, `weeks`, `days`, `hours`, `minutes` or `seconds` |
| `DATETIME_DIFF(a, b, unit)` | `Number` | whole units between `b` and `a` |
| `DATETIME_PARSE(text)` | `Date` or `DateTime` | a `YYYY-MM-DD` value is a date, an ISO 8601 instant is a date and time |
| `DAY(date)` | `Number` | day of the month |
| `HOUR(dateTime)` | `Number` | hour of the day |
| `IS_AFTER(a, b)` | `Boolean` | `a` is later than `b` |
| `IS_BEFORE(a, b)` | `Boolean` | `a` is earlier than `b` |
| `IS_SAME(a, b [, unit])` | `Boolean` | both fall in the same unit, `days` when omitted |
| `MINUTE(dateTime)` | `Number` | minute of the hour |
| `MONTH(date)` | `Number` | month, 1 to 12 |
| `NOW()` | `DateTime` | the current instant |
| `SECOND(dateTime)` | `Number` | second of the minute, fractions of a second dropped |
| `TODAY()` | `Date` | the current date |
| `WEEKDAY(date)` | `Number` | 0 for Sunday through 6 for Saturday |
| `YEAR(date)` | `Number` | the calendar year |

## 9. Diagnostics

`Compile` returns an `*Error` with every problem it found, in source order.
Each `Diagnostic` has a stable `Code`, a sentence for the user, an optional
hint, and the `Start` and `End` position of the offending text:

| Code | What it reports |
|---|---|
| `syntax` | text the parser cannot read: an unclosed string, brace or parenthesis, a stray character, a chained comparison |
| `unknown-function` | a name that is not in the allow-list |
| `arity` | a call with the wrong number of arguments |
| `type` | a value used where its type does not fit |
| `unknown-field` | a reference the resolver does not know |
| `invalid-value` | a literal that cannot be read as the type its context needs |
| `unsupported` | a value or argument the language does not handle, such as an attachment field, a pattern taken from a field, or a precision that is not a literal |
| `limit` | a formula over the length limit |

A position is a byte `Offset`, a 1-based `Line` and a 1-based `Column` counted
in runes.

## 10. Formula fields in DeskDB

Formula fields are read-only and computed on demand in PostgreSQL. The table service
validates and stores the formula source with stable field ids. Its dependency graph
rejects cycles and revalidates the formula when an input changes. The editor displays
line and column diagnostics for invalid formulas.

The record service embeds the compiled expression of a plain formula in row reads, filters, sorts, groups,
summaries, and exports. The result retains its type, including exact decimal precision.
The grid and record drawer show a diagnostic for guarded failures such as division by
zero. A genuine blank has no diagnostic. The record API supplies these details as
`errors`, keyed by field id, alongside `values`. Filters, sorting, grouping, summaries,
and exports continue to treat the failed value as SQL NULL. A conditional only reports
failures from conditions and branches it evaluated.

When AI is set up in the workspace, the formula editor offers **Describe the calculation**: a
sentence becomes formula text in the editor, checked with `Compile` against the fields the person
may see. The model is given the function list of this reference (`formulas.Catalogue`, read from
the allow-list) and the field names, never record values unless an admin allows samples. Saving
stays the person's step. See [`AI.md`](AI.md).

### Formulas that read lookups and rollups

A formula may read the lookup and rollup fields of its own record. An order line looks up the
price of its product, and `{Quantity} * {Unit price}` is the amount of the line. The order adds
up the amounts in a rollup, and a formula of the order can read that rollup again.

Such a formula is a **derived formula**. So is a formula that reads another derived formula. The
server marks it with `derived: true` in the options, next to `resultType`; what a client sends
there is ignored. `fieldtypes.IsDerived` is the one place that decides it.

- **When it is calculated.** Lookups and rollups are read after the page query, from the linked
  records. Derived formulas follow in one more query per table and page, however many formulas
  and records there are (`internal/records/derived_formula.go`). That query joins the records'
  own rows with the lookup and rollup values, sent as typed arrays. PostgreSQL evaluates the same
  compiled expressions, so blanks, failures and exact decimals behave as in any formula.
- **What it cannot do.** It has no SQL expression in the page query. It cannot be sorted,
  filtered, grouped or summarised, except for counting records, and it cannot be the field of a
  chart or an index. The API reports `sortable: false` and no `filterOperators`, and refuses such
  a query with a sentence that says why. Search does not look into it.
- **Failures.** A lookup or rollup that is blank because of a failure passes the failure on. A
  rollup leaves failed values out, as it leaves out blanks, and reports the failure only when no
  value is left.
- **Permissions.** The formula takes its inputs as the requester sees them. A person who may not
  see an input does not see the formula. A formula marked as not personal data shows its result
  and nothing of what it reads.
- **Views made before.** A plain formula can become a derived one while a view sorts or filters
  by it. The view keeps its stored settings. The app, exports and agents leave those parts out,
  and an agent is told so. A template or a copy of the base is imported without them. A public
  shared link drops the sort, but does not open while its filter uses the field: it would
  otherwise show more records than were meant to be public. An automation with a condition on the
  field fails with a message.

See [`DEPENDENCIES.md`](DEPENDENCIES.md) for the field lifecycle and the dependency graph.
