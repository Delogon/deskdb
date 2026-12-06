package fieldtypes

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

var registry = NewRegistry()

// testTableID is the table a test link points at.
const testTableID = "018f0000-0000-7000-8000-000000000000"

func options(t testing.TB, id ID, raw string) json.RawMessage {
	t.Helper()
	typ, _ := registry.Get(id)
	out, err := typ.ValidateOptions(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("%s.ValidateOptions(%s): %v", id, raw, err)
	}
	return out
}

// value runs a client value through ValidateValue and returns it as text.
func value(t testing.TB, id ID, opts json.RawMessage, raw string) string {
	t.Helper()
	typ, _ := registry.Get(id)
	out, err := typ.ValidateValue(opts, json.RawMessage(raw))
	if err != nil {
		t.Fatalf("%s.ValidateValue(%s): %v", id, raw, err)
	}
	return string(out)
}

func rejected(t testing.TB, id ID, opts json.RawMessage, raw string) {
	t.Helper()
	typ, _ := registry.Get(id)
	if _, err := typ.ValidateValue(opts, json.RawMessage(raw)); err == nil {
		t.Fatalf("%s accepted %q, which it should refuse", id, raw)
	}
}

// predicate renders one filter comparison to SQL and arguments.
func predicate(t testing.TB, id ID, opts json.RawMessage, col string, op Operator, raw string) (string, []any) {
	t.Helper()
	typ, _ := registry.Get(id)
	b := sqlbuilder.New()
	if err := typ.Filter(b, opts, col, op, json.RawMessage(raw)); err != nil {
		t.Fatalf("%s.Filter(%s, %s): %v", id, op, raw, err)
	}
	sql, args := b.Build()
	return sql, args
}

func TestRegistryCoversEveryType(t *testing.T) {
	want := []ID{
		Text, LongText, Email, URL, Phone, Number, Rating, Checkbox, SingleSelect, MultiSelect,
		Date, DateTime, Collaborator, Attachment, Link, Formula, Lookup, Rollup, AutoNumber, CreatedTime, LastModifiedTime, CreatedBy, LastModifiedBy,
		Reference, // M7-D07
	}
	var got []ID
	for _, typ := range registry.All() {
		got = append(got, typ.ID())
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("registered types = %v, want %v", got, want)
	}
	for _, id := range want {
		if _, ok := registry.Get(id); !ok {
			t.Errorf("type %s is not found by id", id)
		}
	}
}

// Every type must agree on what "empty" is, whatever else it does.
func TestEveryTypeAgreesOnEmpty(t *testing.T) {
	for _, typ := range registry.All() {
		id := typ.ID()
		t.Run(string(id), func(t *testing.T) {
			rawOptions := "{}"
			if id == Link {
				// A link needs the table it points at.
				rawOptions = `{"targetTableId":"` + testTableID + `"}`
			}
			if id == Lookup || id == Rollup {
				rawOptions = `{"linkFieldId":"` + testTableID + `","targetFieldId":"` + testTableID + `","mode":"first"}`
			}
			if id == Rollup {
				rawOptions = strings.Replace(rawOptions, `"first"`, `"count"`, 1)
			}
			if id == Reference { // M7-D07: the table it points at
				rawOptions = `{"tableId":"` + testTableID + `"}`
			}
			opts := options(t, id, rawOptions)
			if !typ.Virtual() && typ.ColumnDefinition(opts) == "" {
				t.Errorf("a type that keeps a value of its own must define a column")
			}
			if typ.Virtual() && typ.ColumnDefinition(opts) != "" {
				t.Errorf("a virtual type must not define a column")
			}

			// Options are stable: validating normal form gives the same form.
			again, err := typ.ValidateOptions(opts)
			if err != nil || string(again) != string(opts) {
				t.Fatalf("ValidateOptions is not stable: %s -> %s (%v)", opts, again, err)
			}

			decoded, err := typ.Decode(opts, nil)
			if err != nil || string(decoded) == "" {
				t.Fatalf("Decode(nil) = %s, %v", decoded, err)
			}
			if typ.ID() != Checkbox && string(decoded) != "null" {
				t.Errorf("Decode(nil) = %s, want null", decoded)
			}

			// A filter operator the type does not offer is refused.
			for _, op := range []Operator{OpEq, OpNeq, OpContains, OpNotContains, OpIsEmpty, OpIsNotEmpty, OpGt, OpGte, OpLt, OpLte} {
				offered := false
				for _, have := range typ.Operators() {
					if have == op {
						offered = true
					}
				}
				if !offered {
					err := typ.Filter(sqlbuilder.New(), opts, `"c"`, op, json.RawMessage(`1`))
					if err == nil {
						t.Errorf("Filter accepted unsupported operator %s", op)
					}
				}
			}
		})
	}
}

func TestRoundDecimal(t *testing.T) {
	cases := []struct {
		in       string
		places   int
		want     string
		wantFail bool
	}{
		{"1.005", 2, "1.01", false},
		{"-1.005", 2, "-1.01", false},
		// A float would round this to 2.67.
		{"2.675", 2, "2.68", false},
		{"0.125", 2, "0.13", false},
		{"-0.125", 2, "-0.13", false},
		{"1.999", 2, "2.00", false},
		{"-0.001", 2, "0.00", false},
		{"1e3", 2, "1000.00", false},
		{"-12.5e-2", 2, "-0.13", false},
		{"123456789012345678901234.567", 2, "123456789012345678901234.57", false},
		{"7", 0, "7", false},
		{"7.4", 0, "7", false},
		{"abc", 2, "", true},
		{"1e400", 2, "", true},
	}
	for _, c := range cases {
		got, err := roundDecimal(c.in, c.places)
		if c.wantFail {
			if err == nil {
				t.Errorf("roundDecimal(%q, %d) = %q, want an error", c.in, c.places, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("roundDecimal(%q, %d) = %q, %v; want %q", c.in, c.places, got, err, c.want)
		}
	}
}

func TestNumberValues(t *testing.T) {
	whole := options(t, Number, `{"format":"integer"}`)
	if value(t, Number, whole, `null`) != "null" {
		t.Error("an empty number should stay empty")
	}
	if got := value(t, Number, whole, `-42`); got != "-42" {
		t.Errorf("whole number = %s, want -42", got)
	}
	for _, bad := range []string{`"42"`, `4.5`, `1e400`, `9223372036854775808`, `true`, `[]`} {
		rejected(t, Number, whole, bad)
	}

	decimal := options(t, Number, `{"format":"decimal","precision":2}`)
	if got := value(t, Number, decimal, `2.675`); got != "2.68" {
		t.Errorf("decimal = %s, want 2.68", got)
	}
	if got := value(t, Number, decimal, `1e3`); got != "1000.00" {
		t.Errorf("decimal = %s, want 1000.00", got)
	}
	if got := value(t, Number, decimal, `12345678901234567890.125`); got != "12345678901234567890.13" {
		t.Errorf("large decimal lost digits: %s", got)
	}
}

func TestNumberOptions(t *testing.T) {
	if got := string(options(t, Number, `{}`)); got != `{"format":"integer","precision":0}` {
		t.Errorf("default options = %s", got)
	}
	if got := string(options(t, Number, `{"format":"decimal"}`)); got != `{"format":"decimal","precision":2}` {
		t.Errorf("decimal defaults = %s", got)
	}
	if got := string(options(t, Number, `{"format":"decimal","precision":0}`)); got != `{"format":"decimal","precision":0}` {
		t.Errorf("an explicit precision of zero must survive: %s", got)
	}
	if got := string(options(t, Number, `{"format":"currency","currency":"eur"}`)); got != `{"format":"currency","precision":2,"currency":"EUR"}` {
		t.Errorf("currency options = %s", got)
	}
	for _, bad := range []string{
		`{"format":"fraction"}`,
		`{"format":"decimal","precision":11}`,
		`{"format":"decimal","precision":-1}`,
		`{"format":"currency"}`,
		`{"format":"currency","currency":"EURO"}`,
		`{"format":"integer","extra":true} and trailing`,
	} {
		typ, _ := registry.Get(Number)
		if _, err := typ.ValidateOptions(json.RawMessage(bad)); err == nil {
			t.Errorf("number options %s were accepted", bad)
		}
	}
}

func TestTextValues(t *testing.T) {
	if got := value(t, Text, nil, `""`); got != "null" {
		t.Errorf(`"" should become null, got %s`, got)
	}
	if got := value(t, Text, nil, `"a\u0000b"`); got != `"ab"` {
		t.Errorf("NUL should be stripped, got %s", got)
	}
	if got := value(t, Text, nil, `"  spaced  "`); got != `"  spaced  "` {
		t.Errorf("text should not be trimmed, got %s", got)
	}
	rejected(t, Text, nil, `42`)
	rejected(t, Text, nil, `"`+strings.Repeat("x", maxTextRunes+1)+`"`)
	value(t, LongText, nil, `"`+strings.Repeat("x", maxTextRunes+1)+`"`)

	for _, bad := range []string{`"no-at-sign"`, `"a@b@c"`, `"a b@example.org"`, `"a@"`} {
		rejected(t, Email, nil, bad)
	}

	for _, bad := range []string{`"javascript:alert(1)"`, `"example.org"`, `"ftp://example.org/x"`, `"https://ex ample.org"`} {
		rejected(t, URL, nil, bad)
	}
	value(t, URL, nil, `"https://example.org/a?b=c#d"`)
}

func TestCheckboxValues(t *testing.T) {
	if got := value(t, Checkbox, nil, `null`); got != "false" {
		t.Errorf("an untouched checkbox is false, got %s", got)
	}
	rejected(t, Checkbox, nil, `"yes"`)
	decoded, _ := registry.Get(Checkbox)
	out, err := decoded.Decode(nil, nil)
	if err != nil || string(out) != "false" {
		t.Errorf("Decode(nil) = %s, %v; want false", out, err)
	}
}

var selectOptionsJSON = `{"options":[{"name":"To do","color":"#BBBBBB"},{"name":"Doing","color":"#53B1FD"}]}`

func TestSelectOptions(t *testing.T) {
	opts := options(t, SingleSelect, selectOptionsJSON)
	var parsed selectOptions
	if err := json.Unmarshal(opts, &parsed); err != nil {
		t.Fatal(err)
	}
	if len(parsed.Options) != 2 {
		t.Fatalf("got %d options", len(parsed.Options))
	}
	for i, o := range parsed.Options {
		if !optionIDPattern.MatchString(o.ID) {
			t.Errorf("option %d has no usable id: %q", i, o.ID)
		}
	}
	if parsed.Options[0].Color != "#bbbbbb" {
		t.Errorf("colours should be normalised, got %s", parsed.Options[0].Color)
	}

	// Sending the normal form back keeps the ids, so stored values survive.
	again := options(t, SingleSelect, string(opts))
	if string(again) != string(opts) {
		t.Errorf("ids changed on a round trip:\n%s\n%s", opts, again)
	}

	for _, bad := range []string{
		`{"options":[{"name":"  "}]}`,
		`{"options":[{"name":"A"},{"name":"a"}]}`,
		`{"options":[{"name":"A","color":"red"}]}`,
		`{"options":[{"name":"A","id":"made up"}]}`,
		`{"options":[] and more}`,
	} {
		typ, _ := registry.Get(SingleSelect)
		if _, err := typ.ValidateOptions(json.RawMessage(bad)); err == nil {
			t.Errorf("select options %s were accepted", bad)
		}
	}
}

func TestSelectValues(t *testing.T) {
	opts := options(t, SingleSelect, selectOptionsJSON)
	ids := optionIDs(opts)
	first := `"` + ids[0] + `"`
	if got := value(t, SingleSelect, opts, first); got != first {
		t.Errorf("single select = %s, want %s", got, first)
	}
	rejected(t, SingleSelect, opts, `"no-such-option"`)

	if got := value(t, MultiSelect, opts, `[`+first+`,`+first+`]`); got != `[`+first+`]` {
		t.Errorf("multi select should drop duplicates, got %s", got)
	}
	if got := value(t, MultiSelect, opts, `[]`); got != "null" {
		t.Errorf("an empty selection should be null, got %s", got)
	}
	rejected(t, MultiSelect, opts, `["no-such-option"]`)
	rejected(t, MultiSelect, opts, first)

	typ, _ := registry.Get(MultiSelect)
	decoded := []struct {
		db   any
		want string
	}{
		{nil, `null`},
		{[]any{"a", "b"}, `["a","b"]`},
		{[]string{"a", "b"}, `["a","b"]`},
		{"{a,b}", `["a","b"]`},
		{"{}", `null`},
	}
	for _, c := range decoded {
		out, err := typ.Decode(nil, c.db)
		if err != nil || string(out) != c.want {
			t.Errorf("Decode(%#v) = %s, %v; want %s", c.db, out, err, c.want)
		}
	}
}

func TestDateValues(t *testing.T) {
	if got := value(t, Date, nil, `"2026-01-02"`); got != `"2026-01-02"` {
		t.Errorf("date = %s", got)
	}
	for _, bad := range []string{`"2026-02-30"`, `"2026-1-2"`, `"2026-01-02T00:00:00Z"`, `20260102`} {
		rejected(t, Date, nil, bad)
	}

	cases := map[string]string{
		`"2026-01-02T15:04:00Z"`:        `"2026-01-02T15:04:00Z"`,
		`"2026-01-02T15:04:00+02:00"`:   `"2026-01-02T13:04:00Z"`,
		`"2026-01-02T15:04:00.500Z"`:    `"2026-01-02T15:04:00.5Z"`,
		`"2026-01-02T15:04:00.123456Z"`: `"2026-01-02T15:04:00.123456Z"`,
	}
	for in, want := range cases {
		if got := value(t, DateTime, nil, in); got != want {
			t.Errorf("dateTime(%s) = %s, want %s", in, got, want)
		}
	}
	for _, bad := range []string{`"2026-01-02"`, `"2026-01-02 15:04"`, `"yesterday"`} {
		rejected(t, DateTime, nil, bad)
	}
}

// Read-only fields accept an empty value and nothing else.
func TestReadOnlyFieldsRejectValues(t *testing.T) {
	for _, id := range []ID{AutoNumber, CreatedTime, LastModifiedTime} {
		value(t, id, nil, `null`)
		rejected(t, id, nil, `1`)
	}
}

func TestPredicates(t *testing.T) {
	selects := options(t, SingleSelect, selectOptionsJSON)
	ids := optionIDs(selects)

	cases := []struct {
		name string
		id   ID
		opts json.RawMessage
		op   Operator
		raw  string
		sql  string
		args []any
	}{
		{"text equals", Text, nil, OpEq, `"Ada"`, `("c" = $1)`, []any{"Ada"}},
		{"text differs", Text, nil, OpNeq, `"Ada"`, `("c" IS DISTINCT FROM $1)`, []any{"Ada"}},
		{"text contains, wildcards are literal", Text, nil, OpContains, `"50%_done\\!"`,
			`("c" ILIKE $1 ESCAPE '\')`, []any{`%50\%\_done\\!%`}},
		// Written so that an empty value matches too; the integration tests
		// of the records API check that it does.
		{"text does not contain", Text, nil, OpNotContains, `"x"`, `(("c" ILIKE $1 ESCAPE '\') IS NOT TRUE)`, []any{"%x%"}},
		{"text is empty", Text, nil, OpIsEmpty, `null`, `("c" IS NULL)`, nil},
		{"text equals empty means is empty", Text, nil, OpEq, `""`, `("c" IS NULL)`, nil},
		{"whole number above", Number, json.RawMessage(`{"format":"integer","precision":0}`), OpGt, `3`, `("c" > $1)`, []any{int64(3)}},
		{"decimal below keeps exactness", Number, json.RawMessage(`{"format":"decimal","precision":2}`), OpLt, `3.10`, `("c" < $1::numeric)`, []any{"3.10"}},
		{"checkbox equals", Checkbox, nil, OpEq, `true`, `("c" = $1)`, []any{true}},
		{"checkbox not equal to true", Checkbox, nil, OpNeq, `true`, `("c" = $1)`, []any{false}},
		{"select equals", SingleSelect, selects, OpEq, `"` + ids[1] + `"`, `("c" = $1)`, []any{ids[1]}},
		{"multi select contains", MultiSelect, selects, OpContains, `"` + ids[0] + `"`, `("c" @> ARRAY[$1]::text[])`, []any{ids[0]}},
		{"date before", Date, nil, OpLt, `"2026-01-02"`, `("c" < $1)`, []any{mustDate("2026-01-02")}},
		{"date equals", Date, nil, OpEq, `"2026-01-02"`, `("c" = $1)`, []any{mustDate("2026-01-02")}},
		{"date is empty", Date, nil, OpIsEmpty, `null`, `("c" IS NULL)`, nil},
		{"moment after", DateTime, nil, OpGte, `"2026-01-02T15:04:00Z"`, `("c" >= $1)`, []any{mustMoment("2026-01-02T15:04:00Z")}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			sql, args := predicate(t, c.id, c.opts, `"c"`, c.op, c.raw)
			if sql != c.sql {
				t.Errorf("sql = %s, want %s", sql, c.sql)
			}
			if !reflect.DeepEqual(args, c.args) {
				t.Errorf("args = %#v, want %#v", args, c.args)
			}
		})
	}
}

func TestSelectSortsByOptionOrder(t *testing.T) {
	opts := options(t, SingleSelect, selectOptionsJSON)
	typ, _ := registry.Get(SingleSelect)
	ids := optionIDs(opts)
	expr, params := typ.SortExpression(opts, `"status"`)
	want := `array_position(ARRAY[$1,$2]::text[], "status")`
	if expr != want {
		t.Errorf("sort expression = %s, want %s", expr, want)
	}
	if len(params) != len(ids) {
		t.Errorf("got %d parameters, want %d", len(params), len(ids))
	}
	// SortParam maps an option id to its 1-based position in the option list.
	for i, id := range ids {
		pos, err := typ.SortParam(opts, json.RawMessage(`"`+id+`"`))
		if err != nil || pos != int32(i+1) {
			t.Errorf("SortParam(%s) = %#v, %v; want int32(%d)", id, pos, err, i+1)
		}
	}
	if _, err := typ.SortParam(opts, json.RawMessage(`"unknownopt"`)); err == nil {
		t.Error("SortParam accepted an unknown option id")
	}

	empty := options(t, SingleSelect, `{"options":[]}`)
	expr, params = typ.SortExpression(empty, `"status"`)
	if expr != `array_position(ARRAY[]::text[], "status")` || params != nil {
		t.Errorf("sort expression without options = %s, %v", expr, params)
	}
}

func TestReadOnlySortParams(t *testing.T) {
	auto, _ := registry.Get(AutoNumber)
	got, err := auto.SortParam(nil, json.RawMessage(`42`))
	if err != nil || got != int64(42) {
		t.Errorf("AutoNumber.SortParam(42) = %#v, %v; want int64(42)", got, err)
	}
	if _, err := auto.SortParam(nil, json.RawMessage(`"42"`)); err == nil {
		t.Error("AutoNumber.SortParam accepted a string")
	}

	for _, id := range []ID{CreatedTime, LastModifiedTime} {
		typ, _ := registry.Get(id)
		want := mustMoment("2026-01-02T15:04:00Z")
		got, err := typ.SortParam(nil, json.RawMessage(`"2026-01-02T15:04:00Z"`))
		if err != nil || !want.Equal(got.(time.Time)) {
			t.Errorf("%s.SortParam = %#v, %v; want %v", id, got, err, want)
		}
		if _, err := typ.SortParam(nil, json.RawMessage(`"not-a-time"`)); err == nil {
			t.Errorf("%s.SortParam accepted an invalid timestamp", id)
		}
	}
}

func TestNumberFilterRefusesNonNumbers(t *testing.T) {
	decimal := options(t, Number, `{"format":"decimal","precision":2}`)
	typ, _ := registry.Get(Number)
	for _, bad := range []string{`"not-a-number"`, `true`, `{}`, `[]`, `"12.34"`} {
		if err := typ.Filter(sqlbuilder.New(), decimal, `"c"`, OpGt, json.RawMessage(bad)); err == nil {
			t.Errorf("decimal Filter accepted %s", bad)
		}
	}
}

func TestIdentifiersQuoteTheirContent(t *testing.T) {
	b := sqlbuilder.New().QualIdent("b_abc", "my table").SQL(".").Ident(`we"ird`)
	sql, args := b.Build()
	if sql != `"b_abc"."my table"."we""ird"` {
		t.Errorf("qualified identifier = %s", sql)
	}
	if args != nil {
		t.Errorf("identifiers must never add parameters, got %v", args)
	}
}

func TestCanChange(t *testing.T) {
	free := []ID{Text, LongText, Email, URL}
	for _, from := range registry.All() {
		for _, to := range registry.All() {
			f, t_ := from.ID(), to.ID()
			want := f == t_
			for _, a := range free {
				for _, b := range free {
					if f == a && t_ == b {
						want = true
					}
				}
			}
			if got := CanChange(f, t_); got != want {
				t.Errorf("CanChange(%s, %s) = %v, want %v", f, t_, got, want)
			}
		}
	}
}

func mustDate(s string) time.Time {
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		panic(err)
	}
	return t
}

func mustMoment(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		panic(err)
	}
	return t.UTC()
}
