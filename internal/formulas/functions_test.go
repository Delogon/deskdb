package formulas

import (
	"strings"
	"testing"
)

// samples is one call for every function of the allow-list, with the SQL it
// must compile to. TestFunctionSamples checks that each of them compiles, that
// the allow-list and this table name the same functions, and that the result
// type is the one documented in docs/formulas.md.
var samples = map[string]struct {
	source string
	typ    Type
	sql    string
}{
	"ABS":            {`ABS(-3)`, Number, `(abs((-($1::numeric))))`},
	"AND":            {`AND({Done}, {Price} > 0)`, Boolean, `(("done") AND ((("price") > (($1::numeric)))))`},
	"BLANK":          {`BLANK()`, Text, `(NULL)`},
	"CEILING":        {`CEILING(1.2)`, Number, `(ceil(($1::numeric)))`},
	"CONCATENATE":    {`CONCATENATE("a", {Name})`, Text, `(concat(($1::text), COALESCE(("name")::text, '')))`},
	"DATEADD":        {`DATEADD({Due}, 1, "days")`, Date, `(("due") + make_interval(days => (($1::numeric))::int))::date`},
	"DATETIME_DIFF":  {`DATETIME_DIFF({Due}, {Due}, "days")`, Number, `(trunc(extract(epoch from (("due")::timestamptz - ("due")::timestamptz)) / 86400))`},
	"DATETIME_PARSE": {`DATETIME_PARSE("2026-01-31")`, Date, `(($1::text)::date)`},
	"DAY":            {`DAY({Due})`, Number, `((extract(day from "due"))::numeric)`},
	"FIND":           {`FIND("a", {Name})`, Number, `((position((($1::text)) in ("name")))::numeric)`},
	"FLOOR":          {`FLOOR(1.8)`, Number, `(floor(($1::numeric)))`},
	"HOUR":           {`HOUR({Created})`, Number, `((extract(hour from "created_at"))::numeric)`},
	"IF":             {`IF({Done}, 1, 2)`, Number, `(CASE WHEN ("done") THEN (($1::numeric)) ELSE (($2::numeric)) END)`},
	"INT":            {`INT(1.8)`, Number, `(trunc(($1::numeric)))`},
	"ISBLANK":        {`ISBLANK({Name})`, Boolean, `(("name") IS NULL)`},
	"IS_AFTER":       {`IS_AFTER({Due}, TODAY())`, Boolean, `(("due") > ((CURRENT_DATE)))`},
	"IS_BEFORE":      {`IS_BEFORE({Due}, TODAY())`, Boolean, `(("due") < ((CURRENT_DATE)))`},
	"IS_SAME":        {`IS_SAME({Due}, TODAY(), "months")`, Boolean, `(date_trunc('month', ("due")) = date_trunc('month', ((CURRENT_DATE))))`},
	"LEFT":           {`LEFT({Name}, 2)`, Text, `(left(("name"), (($1::numeric))::int))`},
	"LEN":            {`LEN({Name})`, Number, `((length("name"))::numeric)`},
	"LOWER":          {`LOWER({Name})`, Text, `(lower("name"))`},
	"MAX":            {`MAX({Price}, 2)`, Number, `(greatest("price", ($1::numeric)))`},
	"MID":            {`MID({Name}, 2, 3)`, Text, `(substr(("name"), (($1::numeric))::int, (($2::numeric))::int))`},
	"MIN":            {`MIN({Price}, 2)`, Number, `(least("price", ($1::numeric)))`},
	"MINUTE":         {`MINUTE({Created})`, Number, `((extract(minute from "created_at"))::numeric)`},
	"MOD":            {`MOD({Price}, 3)`, Number, `((CASE WHEN (($1::numeric)) = 0 THEN NULL ELSE mod(("price"), (($1::numeric))) END))`},
	"MONTH":          {`MONTH({Due})`, Number, `((extract(month from "due"))::numeric)`},
	"NOT":            {`NOT({Done})`, Boolean, `(NOT ("done"))`},
	"NOW":            {`NOW()`, DateTime, `(now())`},
	"OR":             {`OR({Done}, {Price} > 0)`, Boolean, `(("done") OR ((("price") > (($1::numeric)))))`},
	"POWER":          {`POWER(2, 3)`, Number, `((CASE WHEN (($1::numeric)) < 0 AND (($2::numeric)) <> trunc((($2::numeric))) THEN NULL WHEN (($1::numeric)) = 0 AND (($2::numeric)) < 0 THEN NULL WHEN abs((($2::numeric))) > 10000 THEN NULL ELSE power((($1::numeric)), (($2::numeric))) END))`},
	"REGEX_EXTRACT":  {`REGEX_EXTRACT({Name}, "(a)(b)", 1)`, Text, `((regexp_match(("name"), ($1::text)))[1])`},
	"REGEX_MATCH":    {`REGEX_MATCH({Name}, "^a")`, Boolean, `(("name") ~ ($1::text))`},
	"REGEX_REPLACE":  {`REGEX_REPLACE({Name}, "a+", "-")`, Text, `(regexp_replace(("name"), ($1::text), (($2::text)), 'g'))`},
	"REPT":           {`REPT({Name}, 2)`, Text, `(repeat(("name"), (($1::numeric))::int))`},
	"RIGHT":          {`RIGHT({Name}, 2)`, Text, `(right(("name"), (($1::numeric))::int))`},
	"ROUND":          {`ROUND(1.25, 1)`, Number, `((round((($1::numeric)), 1)))`},
	"ROUNDDOWN":      {`ROUNDDOWN(1.29, 1)`, Number, `((trunc((($1::numeric)), 1)))`},
	"ROUNDUP":        {`ROUNDUP(1.21, 1)`, Number, `((round(sign((($1::numeric))) * ceil(abs((($1::numeric))) * power(10::numeric, 1)) / power(10::numeric, 1), 1)))`},
	"SEARCH":         {`SEARCH("a", {Name})`, Number, `((position(lower(($1::text)) in lower("name")))::numeric)`},
	"SECOND":         {`SECOND({Created})`, Number, `((trunc(extract(second from "created_at")))::numeric)`},
	"SQRT":           {`SQRT({Price})`, Number, `((CASE WHEN ("price") < 0 THEN NULL ELSE sqrt("price") END))`},
	"SUBSTITUTE":     {`SUBSTITUTE({Name}, "a", "b")`, Text, `(replace(("name"), (($1::text)), (($2::text))))`},
	"SWITCH":         {`SWITCH({Name}, "a", 1, "b", 2)`, Number, `(CASE ("name") WHEN ($1::text) THEN (($2::numeric)) WHEN ($3::text) THEN (($4::numeric)) ELSE CAST(NULL AS numeric) END)`},
	"T":              {`T({Price})`, Text, `(COALESCE(("price")::text, ''))`},
	"TODAY":          {`TODAY()`, Date, `(CURRENT_DATE)`},
	"TRIM":           {`TRIM({Name})`, Text, `(btrim("name"))`},
	"UPPER":          {`UPPER({Name})`, Text, `(upper("name"))`},
	"WEEKDAY":        {`WEEKDAY({Due})`, Number, `((extract(dow from "due"))::numeric)`},
	"YEAR":           {`YEAR({Due})`, Number, `((extract(year from "due"))::numeric)`},
}

// TestFunctionSamples covers every function of the allow-list: one call, the
// SQL it compiles to, and the type it returns.
func TestFunctionSamples(t *testing.T) {
	names := Functions()
	if len(names) != len(samples) {
		t.Errorf("the allow-list has %d functions and the tests sample %d", len(names), len(samples))
	}
	for _, name := range names {
		tc, ok := samples[name]
		if !ok {
			t.Errorf("%s has no sample; add one to samples", name)
			continue
		}
		t.Run(name, func(t *testing.T) {
			got := compile(t, tc.source)
			if got.Type != tc.typ {
				t.Errorf("type = %v, want %v", got.Type, tc.typ)
			}
			if got.Expr != tc.sql {
				t.Errorf("sql\n got  %s\n want %s", got.Expr, tc.sql)
			}
		})
	}
	for name := range samples {
		if _, ok := functions[name]; !ok {
			t.Errorf("the tests sample %s, which is not in the allow-list", name)
		}
	}
}

// TestFunctionNamesAreStable covers that the allow-list is sorted and that a
// name that is not in it is refused, rather than reaching a statement.
func TestFunctionNamesAreStable(t *testing.T) {
	names := Functions()
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Fatalf("Functions() is not sorted: %q before %q", names[i-1], names[i])
		}
	}
	if got := compile(t, `len({Name})`).Expr; got != `((length("name"))::numeric)` {
		t.Errorf("a name is not case-insensitive: %s", got)
	}
	problems := compileError(t, `UPPERCASE({Name})`)
	if d := problems.Diagnostics[0]; d.Code != "unknown-function" {
		t.Errorf("code = %s", d.Code)
	}
}

// TestFunctionArguments covers the arity of the functions whose signature has
// optional or repeated parameters.
func TestFunctionArguments(t *testing.T) {
	cases := []struct{ source, about string }{
		{`CONCATENATE()`, "at least one argument"},
		{`AND()`, "at least one argument"},
		{`SWITCH({Name}, "a")`, "at least 3 arguments"},
		{`TODAY(1)`, "no arguments"},
		{`ROUND(1, 2, 3)`, "1 argument or 2 arguments"},
		{`MIN()`, "at least one argument"},
	}
	for _, tc := range cases {
		problems := compileError(t, tc.source)
		d := problems.Diagnostics[0]
		if d.Code != "arity" || !strings.Contains(d.Message, tc.about) {
			t.Errorf("%s: %s %s", tc.source, d.Code, d.Message)
		}
	}
}
