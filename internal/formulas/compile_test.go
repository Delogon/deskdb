package formulas

import (
	"strings"
	"testing"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// These tests pin the exact SQL a formula compiles to, together with its
// parameters and the fields it depends on. Whether PostgreSQL accepts and
// evaluates the statements is covered by postgres_test.go, which runs them
// against a real database.

// TestCompileShapes covers one formula per shape of the language.
func TestCompileShapes(t *testing.T) {
	cases := []struct {
		name   string
		source string
		typ    Type
		sql    string
		args   []any
	}{
		{
			name:   "a field alone",
			source: `{Name}`,
			typ:    Text,
			sql:    `"name"`,
		},
		{
			name:   "a call around a field",
			source: `UPPER({Name})`,
			typ:    Text,
			sql:    `(upper("name"))`,
		},
		{
			name:   "arithmetic keeps every digit as a parameter",
			source: `{Price} * 1.1 + 5`,
			typ:    Number,
			sql:    `(("price" * ($1::numeric)) + ($2::numeric))`,
			args:   []any{"1.1", "5"},
		},
		{
			name:   "a date literal becomes a date",
			source: `{Due} < "2026-01-31"`,
			typ:    Boolean,
			sql:    `(("due") < ((($1::text)::date)))`,
			args:   []any{"2026-01-31"},
		},
		{
			name:   "a number literal compared with a number",
			source: `{Price} = "12.50"`,
			typ:    Boolean,
			sql:    `(("price") = ((($1::text)::numeric)))`,
			args:   []any{"12.50"},
		},
		{
			name:   "a condition with two text branches",
			source: `IF({Done}, "yes", "no")`,
			typ:    Text,
			sql:    `(CASE WHEN ("done") THEN (($1::text)) ELSE (($2::text)) END)`,
			args:   []any{"yes", "no"},
		},
		{
			name:   "no arguments",
			source: `TODAY()`,
			typ:    Date,
			sql:    `(CURRENT_DATE)`,
		},
		{
			name:   "division is guarded",
			source: `{Price} / 0`,
			typ:    Number,
			sql:    `(CASE WHEN (($1::numeric)) = 0 THEN NULL ELSE ("price") / (($1::numeric)) END)`,
			args:   []any{"0"},
		},
		{
			name:   "blank",
			source: `BLANK()`,
			typ:    Text,
			sql:    `(NULL)`,
		},
		{
			name:   "concatenate turns values into text",
			source: `CONCATENATE("Total: ", {Price})`,
			typ:    Text,
			sql:    `(concat(($1::text), COALESCE(("price")::text, '')))`,
			args:   []any{"Total: "},
		},
		{
			name:   "a date and time is compared with an instant",
			source: `{Created} > NOW()`,
			typ:    Boolean,
			sql:    `(("created_at") > ((now())))`,
		},
		{
			name:   "a date and a date and time are compared as instants",
			source: `IS_AFTER({Created}, {Due})`,
			typ:    Boolean,
			sql:    `(("created_at") > ((("due")::timestamptz)))`,
		},
		{
			name:   "regular expressions carry their pattern as a parameter",
			source: `REGEX_MATCH({Name}, "^a+$")`,
			typ:    Boolean,
			sql:    `(("name") ~ ($1::text))`,
			args:   []any{"^a+$"},
		},
		{
			name:   "rounding with a fraction",
			source: `ROUND({Price}, 2)`,
			typ:    Number,
			sql:    `((round(("price"), 2)))`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := compile(t, tc.source)
			if got.Type != tc.typ {
				t.Errorf("type = %v, want %v", got.Type, tc.typ)
			}
			if got.Expr != tc.sql {
				t.Errorf("sql\n got  %s\n want %s", got.Expr, tc.sql)
			}
			if len(got.Args) != len(tc.args) {
				t.Fatalf("args = %#v, want %#v", got.Args, tc.args)
			}
			for i := range tc.args {
				if got.Args[i] != tc.args[i] {
					t.Errorf("arg %d = %#v, want %#v", i, got.Args[i], tc.args[i])
				}
			}
			if want := strings.Count(tc.source, "{"); len(got.FieldIDs) > want {
				t.Errorf("fields = %v, want at most %d", got.FieldIDs, want)
			}
		})
	}
}

// TestFieldIDs covers the dependency list: once each, in the order a field is
// first named, with every reference kept for an editor.
func TestFieldIDs(t *testing.T) {
	got := compile(t, `IF({Price} > 0, {Name}, "none") & {Name}`)
	want := []string{priceID.String(), nameID.String()}
	if len(got.FieldIDs) != len(want) {
		t.Fatalf("FieldIDs = %v, want %v", got.FieldIDs, want)
	}
	for i, id := range got.FieldIDs {
		if id.String() != want[i] {
			t.Errorf("FieldIDs[%d] = %v, want %v", i, id, want[i])
		}
	}
	if len(got.References) != 3 {
		t.Fatalf("References has %d entries, want 3", len(got.References))
	}
	first := got.References[0]
	if first.ID != priceID || first.Name != "Price" || first.Text != "Price" {
		t.Errorf("References[0] = %+v", first)
	}
	if first.Start.Line != 1 || first.Start.Column != 4 || first.End.Column != 11 {
		t.Errorf("References[0] spans %d:%d to %d:%d, want 1:4 to 1:11",
			first.Start.Line, first.Start.Column, first.End.Line, first.End.Column)
	}
	last := got.References[2]
	if last.Start.Column != 35 || last.End.Column != 41 {
		t.Errorf("References[2] spans %d:%d to %d:%d, want 1:35 to 1:41",
			last.Start.Line, last.Start.Column, last.End.Line, last.End.Column)
	}
}

// TestFieldResolvedByID covers a formula that names a field by its id, which is
// what keeps a stored formula working across a rename.
func TestFieldResolvedByID(t *testing.T) {
	got := compile(t, `{`+priceID.String()+`} + 1`)
	if got.Expr != `("price" + ($1::numeric))` {
		t.Errorf("sql = %s", got.Expr)
	}
	if len(got.FieldIDs) != 1 || got.FieldIDs[0] != priceID {
		t.Errorf("FieldIDs = %v, want the price field", got.FieldIDs)
	}
}

// TestAppendExpr covers embedding a compiled formula in a statement that
// already has parameters.
func TestAppendExpr(t *testing.T) {
	compiled := compile(t, `UPPER({Name}) & "!"`)

	b := sqlbuilder.New()
	b.SQL("SELECT * FROM t WHERE id = ").Param("row-1").SQL(" AND ").SQL(compiled.AppendExpr(b))
	sql, args := b.Build()

	wantSQL := `SELECT * FROM t WHERE id = $1 AND ((((upper("name"))) || (($2::text))))`
	if sql != wantSQL {
		t.Errorf("sql\n got  %s\n want %s", sql, wantSQL)
	}
	if len(args) != 2 || args[0] != "row-1" || args[1] != "!" {
		t.Errorf("args = %#v, want the row id and the literal", args)
	}
}

// TestCompileWithoutResolver covers a formula that names no field, and one that
// names a field with no resolver to resolve it.
func TestCompileWithoutResolver(t *testing.T) {
	got, err := Compile(`"a" & "b"`, nil)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if got.Expr != `((($1::text)) || (($2::text)))` {
		t.Errorf("sql = %s", got.Expr)
	}

	_, err = Compile(`{Name}`, nil)
	if err == nil {
		t.Fatal("Compile with no resolver succeeded, want a diagnostic")
	}
	diagnostic := only(t, err.(*Error))
	if diagnostic.Code != "unknown-field" {
		t.Errorf("code = %s, want unknown-field", diagnostic.Code)
	}
}

// TestSQLType covers the type a caller creates a column with.
func TestSQLType(t *testing.T) {
	cases := map[string]string{
		`{Name}`:                    "text",
		`{Price}`:                   "numeric",
		`{Done}`:                    "boolean",
		`{Due}`:                     "date",
		`{Created}`:                 "timestamptz",
		`T({Price})`:                "text",
		`LEN({Name})`:               "numeric",
		`ISBLANK({Name})`:           "boolean",
		`DATEADD({Due}, 1, "days")`: "date",
	}
	for source, want := range cases {
		if got := compile(t, source).SQLType(); got != want {
			t.Errorf("%s has SQL type %s, want %s", source, got, want)
		}
	}
}

// TestTypeErrors covers the shapes the checker refuses and where it points.
func TestTypeErrors(t *testing.T) {
	cases := []struct {
		source string
		code   string
		line   int
		column int
		about  string
	}{
		{`{Name} + 1`, "type", 1, 1, "arithmetic"},
		{`{Price} * TRUE`, "type", 1, 11, "arithmetic"},
		{`{Due} < 5`, "type", 1, 9, "together"},
		{`{Name} = {Price}`, "type", 1, 10, "together"},
		{`IF({Price}, 1, 2)`, "type", 1, 4, "condition"},
		{`AND({Name}, TRUE)`, "type", 1, 5, "condition"},
		{`NOT("x")`, "type", 1, 5, "boolean"},
		{`UPPER({Price})`, "type", 1, 7, "text"},
		{`SQRT({Name})`, "type", 1, 6, "number"},
		{`YEAR({Name})`, "type", 1, 6, "date"},
		{`HOUR({Due})`, "type", 1, 6, "time of day"},
		{`{Name} & {Price}`, "type", 1, 10, "text"},
		{`IF({Done}, 1, "x")`, "invalid-value", 1, 15, "not a number"},
		{`{Due} < "2026-13-01"`, "invalid-value", 1, 9, "not a date"},
		{`"12,50" + 1`, "invalid-value", 1, 1, "not a number"},
		{`{Price} > "1.2.3"`, "invalid-value", 1, 11, "not a number"},
		{`{Created} > "2026-01-31T09:30:00"`, "invalid-value", 1, 13, "not a date and time"},
		{`NOPE(1)`, "unknown-function", 1, 1, "NOPE"},
		{`upper()`, "arity", 1, 1, "UPPER"},
		{`IF(TRUE, 1)`, "arity", 1, 1, "IF"},
		{`{Missing}`, "unknown-field", 1, 1, "Missing"},
		{`{Files}`, "unsupported", 1, 1, "Files"},
		{`{Broken}`, "unsupported", 1, 1, "column"},
		{`ROUND({Price}, {Price})`, "unsupported", 1, 16, "precision"},
		{`ROUND({Price}, -1)`, "invalid-value", 1, 16, "precision"},
		{`ROUND({Price}, 11)`, "invalid-value", 1, 16, "precision"},
		{`REGEX_MATCH({Name}, {Name})`, "unsupported", 1, 21, "regular expression"},
		{`REGEX_MATCH({Name}, "[")`, "invalid-value", 1, 21, "regular expression"},
		{`REGEX_EXTRACT({Name}, "(a)", 2)`, "invalid-value", 1, 30, "group"},
		{`REGEX_REPLACE({Name}, "(a)", "\\2")`, "invalid-value", 1, 30, "\\2"},
		{`DATEADD({Due}, 1, "fortnights")`, "invalid-value", 1, 19, "unit"},
		{`DATEADD({Due}, 1, {Name})`, "unsupported", 1, 19, "unit"},
		{`DATEADD({Due}, 1, "hours")`, "type", 1, 19, "time of day"},
		{`DATETIME_PARSE({Name})`, "unsupported", 1, 16, "written in the formula"},
	}

	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			problems := compileError(t, tc.source)
			if len(problems.Diagnostics) != 1 {
				t.Fatalf("%d diagnostics, want one: %v", len(problems.Diagnostics), problems.Messages())
			}
			d := problems.Diagnostics[0]
			if d.Code != tc.code {
				t.Errorf("code = %s, want %s (%s)", d.Code, tc.code, d.Message)
			}
			if d.Start.Line != tc.line || d.Start.Column != tc.column {
				t.Errorf("starts at %d:%d, want %d:%d (%s)",
					d.Start.Line, d.Start.Column, tc.line, tc.column, d.Message)
			}
			if !strings.Contains(d.Message, tc.about) && !strings.Contains(d.Hint, tc.about) {
				t.Errorf("message %q and hint %q say nothing about %q", d.Message, d.Hint, tc.about)
			}
			if d.End.Offset < d.Start.Offset {
				t.Errorf("end %v is before start %v", d.End, d.Start)
			}
		})
	}
}

// TestEveryProblemIsReported covers that one Compile call reports every problem
// a user has to fix, not just the first.
func TestEveryProblemIsReported(t *testing.T) {
	problems := compileError(t, `{Name} + 1 + {Due}`)
	if len(problems.Diagnostics) != 2 {
		t.Fatalf("%d diagnostics, want two: %v", len(problems.Diagnostics), problems.Messages())
	}
	if problems.Diagnostics[0].Start.Column > problems.Diagnostics[1].Start.Column {
		t.Errorf("diagnostics are not in source order: %v", problems.Messages())
	}
	if got := problems.Error(); !strings.Contains(got, "and 1 more problem") {
		t.Errorf("Error() = %q, want it to mention the second problem", got)
	}
	if len(problems.Codes()) != 2 || problems.Codes()[0] != "type" {
		t.Errorf("Codes() = %v", problems.Codes())
	}
}

// TestNestedAndLong covers the limits that keep one request bounded.
func TestNestedAndLong(t *testing.T) {
	deep := strings.Repeat("(", MaxDepth+2) + "1" + strings.Repeat(")", MaxDepth+2)
	problems := compileError(t, deep)
	if problems.Diagnostics[0].Code != "syntax" || !strings.Contains(problems.Diagnostics[0].Message, "deeply") {
		t.Errorf("nesting: %v", problems.Messages())
	}

	long := strings.Repeat(`{Name} `, MaxSourceRunes)
	problems = compileError(t, long)
	if problems.Diagnostics[0].Code != "limit" {
		t.Errorf("length: %v", problems.Messages())
	}

	// Exactly at the limit is fine.
	ok := `"` + strings.Repeat("a", MaxSourceRunes-2) + `"`
	if _, err := Compile(ok, nil); err != nil {
		t.Errorf("a formula of %d characters: %v", MaxSourceRunes, err)
	}
}

// TestPrecision covers that numbers never pass through a float: a literal
// travels as the digits of the formula, and the arithmetic is PostgreSQL's.
func TestPrecision(t *testing.T) {
	for _, source := range []string{"0.1", "9007199254740993", "1.5e3", "123456789012345678901"} {
		got := compile(t, source)
		if got.Type != Number {
			t.Errorf("%s has type %v, want a number", source, got.Type)
			continue
		}
		if len(got.Args) != 1 || got.Args[0] != source {
			t.Errorf("%s sends %#v, want the digits as written", source, got.Args)
		}
	}

	got := compile(t, `0.1 + 0.2`)
	if got.Expr != `(($1::numeric) + ($2::numeric))` {
		t.Errorf("sql = %s", got.Expr)
	}
	if len(got.Args) != 2 || got.Args[0] != "0.1" || got.Args[1] != "0.2" {
		t.Errorf("args = %#v, want both operands as written", got.Args)
	}
}
