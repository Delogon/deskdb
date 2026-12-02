package formulas

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/testutil"
)

// These tests run compiled formulas against a real PostgreSQL, because the
// generated SQL is only right when PostgreSQL agrees: precision, null handling,
// dates and regular expressions are all decided by the database.
//
// The tests are skipped unless DESKDB_TEST_DATABASE_URL is set.

// postgresFields are the columns of the scratch table, as formulas see them.
var postgresFields = map[string]Field{
	"Name":    {ID: uuid.MustParse("00000000-0000-7000-8000-000000000101"), Name: "Name", Kind: Text, Column: "name"},
	"Price":   {ID: uuid.MustParse("00000000-0000-7000-8000-000000000102"), Name: "Price", Kind: Number, Column: "price"},
	"Qty":     {ID: uuid.MustParse("00000000-0000-7000-8000-000000000103"), Name: "Qty", Kind: Number, Column: "qty"},
	"Done":    {ID: uuid.MustParse("00000000-0000-7000-8000-000000000104"), Name: "Done", Kind: Boolean, Column: "done"},
	"Due":     {ID: uuid.MustParse("00000000-0000-7000-8000-000000000105"), Name: "Due", Kind: Date, Column: "due"},
	"Created": {ID: uuid.MustParse("00000000-0000-7000-8000-000000000106"), Name: "Created", Kind: DateTime, Column: "created_at"},
	"Note":    {ID: uuid.MustParse("00000000-0000-7000-8000-000000000107"), Name: "Note", Kind: Text, Column: "note"},
	"Code":    {ID: uuid.MustParse("00000000-0000-7000-8000-000000000108"), Name: "Code", Kind: Text, Column: "code"},
}

// postgresResolver resolves the columns of the scratch table.
func postgresResolver() ResolverFunc {
	return func(reference string) (Field, bool) {
		f, ok := postgresFields[reference]
		return f, ok
	}
}

// formulaCase is one formula and what it must evaluate to, one entry per row of
// the scratch table.
type formulaCase struct {
	formula string
	want    []string
}

// scratch creates the table the cases read and fills it with two rows, the
// second one mostly empty.
func scratch(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool := testutil.DB(t)
	ctx := context.Background()

	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS formula_scratch CASCADE`); err != nil {
		t.Fatalf("drop the scratch schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA IF EXISTS formula_scratch CASCADE`)
	})

	_, err := pool.Exec(ctx, `
		CREATE SCHEMA formula_scratch;
		CREATE TABLE formula_scratch.rows (
			id         int PRIMARY KEY,
			name       text,
			price      numeric,
			qty        bigint,
			done       boolean,
			due        date,
			created_at timestamptz,
			note       text,
			code       text
		);
		INSERT INTO formula_scratch.rows VALUES
			(1, 'Ada', 12.50, 3, TRUE,  '2026-01-31', '2026-01-31 09:30:00+00', 'Grüße aus Köln', 'A-1'),
			(2, NULL,  NULL,  0, FALSE, NULL,         NULL,                    NULL,             'b2')`)
	if err != nil {
		t.Fatalf("create the scratch table: %v", err)
	}
	return pool
}

// evaluateFormula runs a compiled formula over the scratch table and returns
// its value for each row as text, with "null" for a blank. The session's time
// zone is UTC, so a date and time reads the same everywhere.
func evaluateFormula(t *testing.T, pool *pgxpool.Pool, compiled *Compiled) []string {
	t.Helper()
	ctx := context.Background()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire a connection: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SET TIME ZONE 'UTC'`); err != nil {
		t.Fatalf("set the time zone: %v", err)
	}

	table := sqlbuilder.New().QualIdent("formula_scratch", "rows").Text()
	query := `SELECT CASE WHEN (` + compiled.Expr + `) IS NULL THEN 'null' ELSE (` +
		compiled.Expr + `)::text END FROM ` + table + ` ORDER BY id`

	rows, err := conn.Query(ctx, query, compiled.Args...)
	if err != nil {
		t.Fatalf("run %s with %#v: %v", compiled.Expr, compiled.Args, err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read the rows: %v", err)
	}
	return out
}

// TestPostgresSemantics covers what PostgreSQL decides: how numbers carry their
// digits, how a blank travels through a formula, what the date functions do and
// how a regular expression matches.
func TestPostgresSemantics(t *testing.T) {
	pool := scratch(t)

	cases := []formulaCase{
		// Text.
		{`UPPER({Name})`, []string{"ADA", "null"}},
		{`LOWER({Note})`, []string{"grüße aus köln", "null"}},
		{`LEN({Note})`, []string{"14", "null"}},
		{`LEFT({Code}, 1)`, []string{"A", "b"}},
		{`RIGHT({Code}, 1)`, []string{"1", "2"}},
		{`MID({Code}, 2, 1)`, []string{"-", "2"}},
		{`SUBSTITUTE({Code}, "-", "_")`, []string{"A_1", "b2"}},
		{`TRIM("  x  ")`, []string{"x", "x"}},
		{`REPT("ab", 2)`, []string{"abab", "abab"}},
		{`FIND("aus", {Note})`, []string{"7", "null"}},
		{`SEARCH("KÖLN", {Note})`, []string{"11", "null"}},
		{`FIND("nichts", {Note})`, []string{"0", "null"}},
		{`{Name} & "!"`, []string{"Ada!", "null"}},
		{`CONCATENATE({Name}, "!")`, []string{"Ada!", "!"}},
		{`T({Price})`, []string{"12.50", ""}},

		// Numbers, exact and guarded.
		{`0.1 + 0.2`, []string{"0.3", "0.3"}},
		{`9007199254740993 + 1`, []string{"9007199254740994", "9007199254740994"}},
		{`123456789012345678901 * 2`, []string{"246913578024691357802", "246913578024691357802"}},
		{`ROUND(1 / 3, 4)`, []string{"0.3333", "0.3333"}},
		{`{Price} / {Qty}`, []string{"4.1666666666666667", "null"}},
		{`{Price} / 0`, []string{"null", "null"}},
		{`{Price} % 5`, []string{"2.50", "null"}},
		{`MOD(5, 0)`, []string{"null", "null"}},
		{`SQRT(-1)`, []string{"null", "null"}},
		{`SQRT(9)`, []string{"3.000000000000000", "3.000000000000000"}},
		{`POWER(-8, 0.5)`, []string{"null", "null"}},
		{`POWER(0, -1)`, []string{"null", "null"}},
		{`POWER(2, 10)`, []string{"1024.0000000000000", "1024.0000000000000"}},
		{`ABS(-3)`, []string{"3", "3"}},
		{`CEILING(1.2)`, []string{"2", "2"}},
		{`FLOOR(-1.2)`, []string{"-2", "-2"}},
		{`INT(-1.8)`, []string{"-1", "-1"}},
		{`ROUND(2.5)`, []string{"3", "3"}},
		{`ROUND(-2.5)`, []string{"-3", "-3"}},
		{`ROUNDUP(1.21, 1)`, []string{"1.3", "1.3"}},
		{`ROUNDUP(-1.21, 1)`, []string{"-1.3", "-1.3"}},
		{`ROUNDDOWN(-1.29, 1)`, []string{"-1.2", "-1.2"}},
		{`MIN({Price}, 5)`, []string{"5", "5"}},
		{`MAX({Price}, 5)`, []string{"12.50", "5"}},

		// Logic and blanks.
		{`IF({Price} > 10, "high", "low")`, []string{"high", "low"}},
		{`IF(ISBLANK({Price}), 0, {Price})`, []string{"12.50", "0"}},
		{`ISBLANK({Name})`, []string{"false", "true"}},
		{`ISBLANK("")`, []string{"false", "false"}},
		{`AND({Done}, {Price} > 10)`, []string{"true", "false"}},
		{`OR({Done}, {Price} > 10)`, []string{"true", "null"}},
		{`NOT({Done})`, []string{"false", "true"}},
		{`{Name} = "Ada"`, []string{"true", "null"}},
		{`SWITCH({Qty}, 3, "three", 0, "zero")`, []string{"three", "zero"}},
		{`SWITCH({Qty}, 3, "three")`, []string{"three", "null"}},

		// Regular expressions.
		{`REGEX_MATCH({Code}, "^[A-Z]-[0-9]$")`, []string{"true", "false"}},
		{`REGEX_MATCH({Code}, "^B")`, []string{"false", "false"}},
		{`REGEX_EXTRACT({Code}, "([A-Z])-([0-9])", 2)`, []string{"1", "null"}},
		{`REGEX_EXTRACT({Code}, "([A-Z])-([0-9])", 0)`, []string{"A-1", "null"}},
		{`REGEX_EXTRACT({Code}, "[0-9]")`, []string{"1", "2"}},
		{`REGEX_REPLACE({Code}, "[^0-9]", "")`, []string{"1", "2"}},

		// Dates and times.
		{`YEAR({Due})`, []string{"2026", "null"}},
		{`MONTH({Due})`, []string{"1", "null"}},
		{`DAY({Due})`, []string{"31", "null"}},
		{`WEEKDAY({Due})`, []string{"6", "null"}},
		{`HOUR({Created})`, []string{"9", "null"}},
		{`MINUTE({Created})`, []string{"30", "null"}},
		{`SECOND({Created})`, []string{"0", "null"}},
		{`DATEADD({Due}, 1, "month")`, []string{"2026-02-28", "null"}},
		{`DATEADD({Due}, -1, "day")`, []string{"2026-01-30", "null"}},
		{`DATEADD({Due}, 1, "year")`, []string{"2027-01-31", "null"}},
		{`DATEADD({Created}, 90, "minutes")`, []string{"2026-01-31 11:00:00+00", "null"}},
		{`DATETIME_DIFF({Due}, DATETIME_PARSE("2026-01-01"), "days")`, []string{"30", "null"}},
		{`DATETIME_DIFF({Due}, DATETIME_PARSE("2026-01-01"), "months")`, []string{"0", "null"}},
		{`DATETIME_DIFF({Created}, DATETIME_PARSE("2026-01-30T09:30:00Z"), "hours")`, []string{"24", "null"}},
		{`DATETIME_DIFF({Created}, DATETIME_PARSE("2026-01-30T09:30:00Z"), "weeks")`, []string{"0", "null"}},
		{`IS_SAME({Due}, DATETIME_PARSE("2026-01-15"), "months")`, []string{"true", "null"}},
		{`IS_SAME({Due}, DATETIME_PARSE("2026-01-01"), "quarters")`, []string{"true", "null"}},
		{`IS_SAME({Due}, DATETIME_PARSE("2025-01-01"), "years")`, []string{"false", "null"}},
		{`IS_SAME({Due}, DATETIME_PARSE("2026-01-29"), "weeks")`, []string{"true", "null"}},
		{`DATEADD({Due}, 1, "quarter")`, []string{"2026-04-30", "null"}},
		{`DATEADD({Due}, 1, "week")`, []string{"2026-02-07", "null"}},
		{`DATEADD({Created}, 1, "hours")`, []string{"2026-01-31 10:30:00+00", "null"}},
		{`DATEADD({Created}, 1, "seconds")`, []string{"2026-01-31 09:30:01+00", "null"}},
		{`DATEADD({Created}, 1, "days")`, []string{"2026-02-01 09:30:00+00", "null"}},
		{`DATETIME_DIFF({Due}, DATETIME_PARSE("2025-10-01"), "quarters")`, []string{"1", "null"}},
		{`DATETIME_DIFF({Due}, DATETIME_PARSE("2025-01-01"), "years")`, []string{"1", "null"}},
		{`DATETIME_DIFF({Created}, DATETIME_PARSE("2026-01-31T09:29:00Z"), "minutes")`, []string{"1", "null"}},
		{`DATETIME_DIFF({Created}, DATETIME_PARSE("2026-01-31T09:29:30Z"), "seconds")`, []string{"30", "null"}},
		{`IS_SAME({Due}, DATETIME_PARSE("2026-02-15"), "months")`, []string{"false", "null"}},
		{`IS_BEFORE({Due}, DATETIME_PARSE("2026-02-01"))`, []string{"true", "null"}},
		{`IS_AFTER({Due}, DATETIME_PARSE("2026-01-01"))`, []string{"true", "null"}},
		{`{Due} < "2026-02-01"`, []string{"true", "null"}},
		{`{Created} > DATETIME_PARSE("2026-01-01T00:00:00Z")`, []string{"true", "null"}},
		{`DATEADD(BLANK(), 1, "days")`, []string{"null", "null"}},
		{`IS_BEFORE(BLANK(), NOW())`, []string{"null", "null"}},
		{`DATETIME_DIFF(BLANK(), BLANK(), "days")`, []string{"null", "null"}},
		{`IF({Done}, BLANK(), {Price})`, []string{"null", "null"}},
		{`T({Due})`, []string{"2026-01-31", ""}},
		{`T({Created})`, []string{"2026-01-31T09:30:00Z", ""}},
		{`T({Done})`, []string{"true", "false"}},
	}

	for _, tc := range cases {
		t.Run(tc.formula, func(t *testing.T) {
			compiled, err := Compile(tc.formula, postgresResolver())
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			got := evaluateFormula(t, pool, compiled)
			if len(got) != len(tc.want) {
				t.Fatalf("%d values, want %d: %v", len(got), len(tc.want), got)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("row %d = %s, want %s", i+1, got[i], tc.want[i])
				}
			}
		})
	}
}

// postgresTypeNames is how PostgreSQL spells the types the compiler names.
var postgresTypeNames = map[string]string{
	"text":        "text",
	"numeric":     "numeric",
	"boolean":     "boolean",
	"date":        "date",
	"timestamptz": "timestamp with time zone",
}

// TestPostgresTypeMatchesSQL covers that the type the compiler reports is the
// type PostgreSQL gives the expression, which is what a caller relies on when
// it creates a column or decodes a value.
func TestPostgresTypeMatchesSQL(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()

	formulas := []string{
		`{Name}`, `UPPER({Name})`, `{Price}`, `{Price} * 2.5`, `{Price} / {Qty}`,
		`ROUND({Price}, 2)`, `ROUNDUP({Price}, 1)`, `ABS({Price})`, `MIN({Price}, 1)`,
		`LEN({Name})`, `FIND("a", {Name})`, `{Done}`, `NOT({Done})`, `{Price} > 1`,
		`IF({Done}, "a", "b")`, `IF({Done}, 1, 2)`, `SWITCH({Qty}, 1, "a")`,
		`{Due}`, `TODAY()`, `DATEADD({Due}, 1, "days")`, `{Created}`, `NOW()`,
		`DATEADD({Created}, 1, "hours")`, `DATETIME_DIFF({Created}, {Created}, "days")`,
		`YEAR({Due})`, `IS_SAME({Due}, TODAY())`, `T({Price})`,
		`REGEX_MATCH({Name}, "a")`, `REGEX_EXTRACT({Name}, "(a)")`,
		`CONCATENATE({Name}, {Price})`, `ISBLANK({Name})`, `DATETIME_PARSE("2026-01-31")`,
		`DATETIME_PARSE("2026-01-31T09:30:00Z")`, `BLANK()`,
	}

	for _, source := range formulas {
		t.Run(source, func(t *testing.T) {
			compiled, err := Compile(source, postgresResolver())
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			var got string
			table := sqlbuilder.New().QualIdent("formula_scratch", "rows").Text()
			query := `SELECT pg_typeof(` + compiled.Expr + `)::text FROM ` + table + ` LIMIT 1`
			if err := pool.QueryRow(ctx, query, compiled.Args...).Scan(&got); err != nil {
				t.Fatalf("pg_typeof(%s): %v", compiled.Expr, err)
			}
			// PostgreSQL spells the types out when asked by name.
			want := postgresTypeNames[compiled.SQLType()]
			if source == `BLANK()` {
				// A blank on its own is an untyped NULL: it takes the type of
				// the column it is stored in, so the compiler offers text.
				want = "unknown"
			}
			if got != want {
				t.Errorf("PostgreSQL types %s as %s, and the compiler says %s", compiled.Expr, got, want)
			}
		})
	}
}

// TestPostgresEmbeddedPredicate covers the composition contract: a compiled
// formula embedded in a statement that already has parameters, used as a
// filter.
func TestPostgresEmbeddedPredicate(t *testing.T) {
	pool := scratch(t)
	ctx := context.Background()
	table := sqlbuilder.New().QualIdent("formula_scratch", "rows").Text()

	cases := []struct {
		formula string
		want    int
	}{
		{`{Price} > 10`, 1},
		{`{Price} > 100`, 0},
		{`ISBLANK({Name})`, 1},
		{`OR(ISBLANK({Name}), {Price} > 10)`, 2},
		{`AND({Name} = "Ada", {Price} < 20)`, 1},
		{`LEN({Code}) > 1`, 2},
	}

	for _, tc := range cases {
		t.Run(tc.formula, func(t *testing.T) {
			compiled, err := Compile(tc.formula, postgresResolver())
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			if compiled.Type != Boolean {
				t.Fatalf("type = %v, want a condition", compiled.Type)
			}
			b := sqlbuilder.New()
			b.SQL("SELECT count(*) FROM ").SQL(table).SQL(" WHERE id > ").Param(int32(0)).SQL(" AND ")
			b.SQL(compiled.AppendExpr(b))
			query, args := b.Build()

			var count int
			if err := pool.QueryRow(ctx, query, args...).Scan(&count); err != nil {
				t.Fatalf("run %s with %#v: %v", query, args, err)
			}
			if count != tc.want {
				t.Errorf("%s matched %d rows, want %d", tc.formula, count, tc.want)
			}
		})
	}
}
