package formulas

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// These tests pin the failure expression the compiler emits next to the value:
// what cannot fail on data, where a guard is, and how a conditional passes on
// only the failure of the branch it chose. Whether PostgreSQL agrees is
// covered by TestPostgresFailures at the end of this file.

func TestFailureShapes(t *testing.T) {
	cases := []struct {
		name    string
		source  string
		failure string
	}{
		{name: "a formula without a guard cannot fail", source: `{Price} * 2 + {Qty}`, failure: NoFailure},
		{name: "a call passes a failure on", source: `ABS({Price})`, failure: NoFailure},
		{name: "a division", source: `{Price} / {Qty}`,
			failure: `CASE WHEN ("price") IS NOT NULL AND ("qty") = 0 THEN 'divisionByZero' END`},
		{name: "a remainder", source: `{Price} % {Qty}`,
			failure: `CASE WHEN ("price") IS NOT NULL AND ("qty") = 0 THEN 'divisionByZero' END`},
		{name: "MOD", source: `MOD({Price}, {Qty})`,
			failure: `CASE WHEN ("price") IS NOT NULL AND ("qty") = 0 THEN 'divisionByZero' END`},
		{name: "SQRT", source: `SQRT({Price})`,
			failure: `CASE WHEN ("price") < 0 THEN 'negativeSquareRoot' END`},
		{name: "POWER", source: `POWER({Price}, {Qty})`,
			failure: `COALESCE(CASE WHEN ("price") < 0 AND ("qty") <> trunc(("qty")) THEN 'invalidPower' END, ` +
				`CASE WHEN ("price") = 0 AND ("qty") < 0 THEN 'invalidPower' END, ` +
				`CASE WHEN ("price") IS NOT NULL AND abs(("qty")) > 10000 THEN 'invalidPower' END)`},
		{name: "a literal divisor is a parameter", source: `{Price} / 0 + 1`,
			failure: `CASE WHEN ("price") IS NOT NULL AND (($1::numeric)) = 0 THEN 'divisionByZero' END`},
		{name: "a division inside a division reports the first one", source: `{Price} / 0 / {Qty}`,
			failure: `COALESCE(CASE WHEN ("price") IS NOT NULL AND (($1::numeric)) = 0 THEN 'divisionByZero' END, ` +
				`CASE WHEN ((CASE WHEN (($1::numeric)) = 0 THEN NULL ELSE ("price") / (($1::numeric)) END)) IS NOT NULL AND ("qty") = 0 THEN 'divisionByZero' END)`},
		{name: "a comparison fails where its operand does", source: `{Price} / 0 > 1`,
			failure: `CASE WHEN ("price") IS NOT NULL AND (($1::numeric)) = 0 THEN 'divisionByZero' END`},
		{name: "a conditional names the branch that was chosen", source: `IF({Qty} = 0, 0, {Price} / {Qty})`,
			failure: `CASE WHEN ((("qty") = (($1::numeric)))) THEN CAST(NULL AS text) ` +
				`ELSE CASE WHEN ("price") IS NOT NULL AND ("qty") = 0 THEN 'divisionByZero' END END`},
		{name: "a conditional whose branches cannot fail cannot fail", source: `IF({Qty} = 0, 0, {Price})`,
			failure: NoFailure},
		{name: "SWITCH names the case that matched", source: `SWITCH({Qty}, 0, 0, 3, {Price} / 0)`,
			failure: `CASE WHEN ("qty") = (($1::numeric)) THEN CAST(NULL AS text) ` +
				`WHEN ("qty") = (($3::numeric)) THEN CASE WHEN ("price") IS NOT NULL AND (($4::numeric)) = 0 THEN 'divisionByZero' END ` +
				`ELSE CAST(NULL AS text) END`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compiled, err := Compile(tc.source, postgresResolver())
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			if compiled.Failure != tc.failure {
				t.Errorf("failure\n got  %s\n want %s", compiled.Failure, tc.failure)
			}
		})
	}
}

// TestEveryFunctionHasAFailure covers that every function of the allow-list
// emits a failure expression, and that the samples, none of which guards
// anything, cannot fail.
func TestEveryFunctionHasAFailure(t *testing.T) {
	guarded := map[string]bool{"MOD": true, "SQRT": true, "POWER": true}
	for name, sample := range samples {
		got := compile(t, sample.source)
		if got.Failure == "" {
			t.Errorf("%s emits no failure expression", name)
		}
		if (got.Failure != NoFailure) != guarded[name] {
			t.Errorf("%s fails on data as %q", name, got.Failure)
		}
	}
}

// TestAppendFailure covers embedding the failure next to the value in a
// statement that already has parameters: the failure shares them, renumbered
// like the value.
func TestAppendFailure(t *testing.T) {
	compiled := compile(t, `{Price} / 0`)

	b := sqlbuilder.New()
	b.SQL("SELECT CASE WHEN ").SQL(compiled.AppendExpr(b)).SQL(" IS NULL THEN ").SQL(compiled.AppendFailure(b))
	b.SQL(" END FROM t WHERE id = ")
	b.Param("row-1")
	sql, args := b.Build()
	want := `SELECT CASE WHEN ((CASE WHEN (($1::numeric)) = 0 THEN NULL ELSE ("price") / (($1::numeric)) END)) IS NULL THEN ` +
		`(CASE WHEN ("price") IS NOT NULL AND (($1::numeric)) = 0 THEN 'divisionByZero' END) END FROM t WHERE id = $2`
	if sql != want {
		t.Errorf("sql\n got  %s\n want %s", sql, want)
	}
	if len(args) != 2 || args[0] != "0" || args[1] != "row-1" {
		t.Errorf("args = %#v, want the literal once and the row id", args)
	}
}

// failureCase is one formula and, per row of the scratch table, the failure it
// must report: "" for none, and a code. The value must be blank whenever the
// failure is reported, and the rows are the ones a true blank must keep.
type failureCase struct {
	formula  string
	failures []string
	// values are optional: what the formula must evaluate to, per row, as
	// evaluateFormula renders it.
	values []string
}

// evaluateFailure runs a compiled formula over the scratch table and returns,
// for each row, the failure the record service would show: the code when the
// value is blank and the formula failed, and "" otherwise.
func evaluateFailure(t *testing.T, pool *pgxpool.Pool, compiled *Compiled) []string {
	t.Helper()
	ctx := context.Background()
	table := sqlbuilder.New().QualIdent("formula_scratch", "rows").Text()
	query := `SELECT COALESCE(CASE WHEN (` + compiled.Expr + `) IS NULL THEN (` + compiled.Failure + `) END, '')` +
		` FROM ` + table + ` ORDER BY id`
	rows, err := pool.Query(ctx, query, compiled.Args...)
	if err != nil {
		t.Fatalf("run %s: %v", query, err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, code)
	}
	return out
}

// TestPostgresFailures runs the failure expression against a real PostgreSQL:
// a guarded operation fails only when its operands are present, a true blank
// stays a blank, and a conditional reports nothing from a branch it did not
// choose.
//
// The scratch table's first row is full and its second is mostly empty.
func TestPostgresFailures(t *testing.T) {
	pool := scratch(t)

	cases := []failureCase{
		// A guard on operands that are there is a failure; on a blank
		// operand the result is a blank, as before.
		{formula: `{Price} / {Qty}`, failures: []string{"", ""}, values: []string{"4.1666666666666667", "null"}},
		{formula: `{Price} / 0`, failures: []string{FailureDivisionByZero, ""}, values: []string{"null", "null"}},
		{formula: `{Qty} / 0`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `MOD({Qty}, 0)`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `{Qty} % 0`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `SQRT({Price} - 20)`, failures: []string{FailureNegativeSquareRoot, ""}, values: []string{"null", "null"}},
		{formula: `SQRT({Price})`, failures: []string{"", ""}},
		{formula: `POWER(0, -{Qty})`, failures: []string{FailureInvalidPower, ""}},
		{formula: `POWER(-{Qty}, 0.5)`, failures: []string{FailureInvalidPower, ""}},
		{formula: `POWER(2, 20000)`, failures: []string{FailureInvalidPower, FailureInvalidPower}},
		{formula: `POWER({Price}, 20000)`, failures: []string{FailureInvalidPower, ""}},

		// A failure travels up through arithmetic, comparisons, text and
		// calls, and names the first one on the path.
		{formula: `ABS({Qty} / 0) + 1`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `T({Qty} / 0) & "x"`, failures: []string{"", ""}, values: []string{"x", "x"}},
		{formula: `{Qty} / 0 > 1`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `NOT({Qty} / 0 > 1)`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `YEAR(DATEADD({Due}, {Qty} / 0, "days"))`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `SQRT({Qty}) / 0`, failures: []string{FailureDivisionByZero, FailureDivisionByZero}},
		{formula: `{Price} / 0 + SQRT(-1)`, failures: []string{FailureDivisionByZero, FailureNegativeSquareRoot}},

		// A function that keeps a value keeps it: the result is not blank,
		// so nothing is reported.
		{formula: `MIN({Qty} / 0, 5)`, failures: []string{"", ""}, values: []string{"5", "5"}},
		{formula: `T({Qty} / 0)`, failures: []string{"", ""}, values: []string{"", ""}},
		{formula: `CONCATENATE({Qty} / 0, "x")`, failures: []string{"", ""}, values: []string{"x", "x"}},
		{formula: `ISBLANK({Qty} / 0)`, failures: []string{"", ""}, values: []string{"true", "true"}},
		{formula: `AND({Done}, {Qty} / 0 > 1)`, failures: []string{FailureDivisionByZero, ""}, values: []string{"null", "false"}},
		{formula: `OR({Done}, {Qty} / 0 > 1)`, failures: []string{"", FailureDivisionByZero}, values: []string{"true", "null"}},
		{formula: `MIN({Qty} / 0, {Price})`, failures: []string{"", FailureDivisionByZero}, values: []string{"12.50", "null"}},

		// A conditional reports only what it evaluated.
		{formula: `SWITCH({Qty}, 3, BLANK(), 1 / 0, 1, BLANK())`, failures: []string{"", FailureDivisionByZero}},
		{formula: `IF({Done}, {Qty} / 0, -1)`, failures: []string{FailureDivisionByZero, ""}, values: []string{"null", "-1"}},
		{formula: `IF(NOT({Done}), {Qty} / 0, -1)`, failures: []string{"", FailureDivisionByZero}, values: []string{"-1", "null"}},
		{formula: `IF({Qty} = 0, 0, {Price} / {Qty})`, failures: []string{"", ""}, values: []string{"4.1666666666666667", "0"}},
		{formula: `IF({Qty} = 3, {Qty} / 0, 0)`, failures: []string{FailureDivisionByZero, ""}, values: []string{"null", "0"}},
		{formula: `IF({Price} / 0 > 1, 1, 2)`, failures: []string{"", ""}, values: []string{"2", "2"}},
		{formula: `SWITCH({Qty}, 0, 0, 3, {Price} / 0)`, failures: []string{FailureDivisionByZero, ""}, values: []string{"null", "0"}},
		{formula: `SWITCH({Qty}, 0, {Qty} / 0, 3, 1)`, failures: []string{"", FailureDivisionByZero}, values: []string{"1", "null"}},
		{formula: `SWITCH({Qty}, 3, {Qty} / 0)`, failures: []string{FailureDivisionByZero, ""}, values: []string{"null", "null"}},
		{formula: `SWITCH({Qty}, 0, {Qty} / 0)`, failures: []string{"", FailureDivisionByZero}, values: []string{"null", "null"}},

		// A formula without a guard never fails.
		{formula: `{Price} + {Qty}`, failures: []string{"", ""}, values: []string{"15.50", "null"}},
		{formula: `UPPER({Name})`, failures: []string{"", ""}, values: []string{"ADA", "null"}},
		{formula: `BLANK()`, failures: []string{"", ""}, values: []string{"null", "null"}},
	}
	for _, tc := range cases {
		t.Run(tc.formula, func(t *testing.T) {
			compiled, err := Compile(tc.formula, postgresResolver())
			if err != nil {
				t.Fatalf("Compile: %v", err)
			}
			failures := evaluateFailure(t, pool, compiled)
			if len(failures) != len(tc.failures) {
				t.Fatalf("%d failures, want %d: %v", len(failures), len(tc.failures), failures)
			}
			for i := range tc.failures {
				if failures[i] != tc.failures[i] {
					t.Errorf("row %d fails with %q, want %q", i+1, failures[i], tc.failures[i])
				}
			}
			if tc.values != nil {
				values := evaluateFormula(t, pool, compiled)
				for i := range tc.values {
					if values[i] != tc.values[i] {
						t.Errorf("row %d = %s, want %s", i+1, values[i], tc.values[i])
					}
				}
			}
			// A failure is only ever reported for a blank value, which is
			// what makes it safe to show one in place of the value.
			for i, code := range failures {
				if code == "" {
					continue
				}
				if tc.values != nil && tc.values[i] != "null" {
					t.Errorf("row %d fails and has the value %s", i+1, tc.values[i])
				}
			}
		})
	}
}

// TestFailureMessages covers that every code has a sentence, and that an
// unknown one still reads as a sentence.
func TestFailureMessages(t *testing.T) {
	for _, code := range []string{FailureDivisionByZero, FailureNegativeSquareRoot, FailureInvalidPower, "something else"} {
		if message := FailureMessage(code); !strings.HasSuffix(message, ".") {
			t.Errorf("%q has no sentence: %q", code, message)
		}
	}
}
