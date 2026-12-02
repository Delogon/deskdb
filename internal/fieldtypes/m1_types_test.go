package fieldtypes

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

func TestPhoneType(t *testing.T) {
	typ := newPhoneType()
	if typ.ID() != Phone {
		t.Fatalf("ID() = %q, want %q", typ.ID(), Phone)
	}
	if typ.IsSystem() || typ.ReadOnly() || !typ.Sortable() {
		t.Fatalf("unexpected flags: system=%v readonly=%v sortable=%v", typ.IsSystem(), typ.ReadOnly(), typ.Sortable())
	}
	if got := typ.ColumnDefinition(nil); got != "text" {
		t.Fatalf("ColumnDefinition = %q, want text", got)
	}
	if !reflect.DeepEqual(typ.Operators(), textOperators) {
		t.Fatalf("Operators = %v, want %v", typ.Operators(), textOperators)
	}
	if expr, params := typ.SortExpression(nil, `"phone"`); expr != `"phone"` || params != nil {
		t.Fatalf("SortExpression = %q, %v", expr, params)
	}

	for _, rawOpts := range []string{"", "null", "{}", `{"ignored":true}`} {
		opts, err := typ.ValidateOptions(json.RawMessage(rawOpts))
		if err != nil || string(opts) != "{}" {
			t.Fatalf("ValidateOptions(%q) = %s, %v; want {}, nil", rawOpts, opts, err)
		}
	}

	validCases := []struct {
		in   string
		want string
	}{
		{`null`, `null`},
		{`""`, `null`},
		{`"   "`, `null`},
		{"\"\\u0000  \"", `null`},
		{`"+1 (555) 123-4567"`, `"+1 (555) 123-4567"`},
		{`"  +49 30 123456 x12  "`, `"+49 30 123456 x12"`},
		{`"030.123456"`, `"030.123456"`},
		{`"*67#0"`, `"*67#0"`},
		{`"0"`, `"0"`},
		{`"555\u00001234"`, `"5551234"`},
		{`"` + strings.Repeat("1", maxPhoneRunes) + `"`, `"` + strings.Repeat("1", maxPhoneRunes) + `"`},
	}
	for _, tc := range validCases {
		got, err := typ.ValidateValue(nil, json.RawMessage(tc.in))
		if err != nil {
			t.Errorf("ValidateValue(%s) unexpected error: %v", tc.in, err)
			continue
		}
		if string(got) != tc.want {
			t.Errorf("ValidateValue(%s) = %s, want %s", tc.in, got, tc.want)
		}
	}

	invalidInputs := []string{
		`12345`,
		`true`,
		`{}`,
		`[]`,
		`"+()- .xX#*"`,
		`"---"`,
		`"abc"`,
		`"+1 555 abc"`,
		`"555@123"`,
		`"555\n123"`,
		`"` + strings.Repeat("1", maxPhoneRunes+1) + `"`,
	}
	for _, raw := range invalidInputs {
		if got, err := typ.ValidateValue(nil, json.RawMessage(raw)); err == nil {
			t.Errorf("ValidateValue(%s) = %s, want error", raw, got)
		}
	}

	// Param & Decode
	pNull, err := typ.Param(nil, nullJSON)
	if err != nil {
		t.Fatalf("Param(null): %v", err)
	}
	if sp, ok := pNull.(*string); !ok || sp != nil {
		t.Fatalf("Param(null) = %#v, want (*string)(nil)", pNull)
	}
	pVal, err := typ.Param(nil, json.RawMessage(`"+1 555-0100"`))
	if err != nil {
		t.Fatalf("Param(+1 555-0100): %v", err)
	}
	if sp, ok := pVal.(*string); !ok || sp == nil || *sp != "+1 555-0100" {
		t.Fatalf("Param(+1 555-0100) = %#v", pVal)
	}

	for _, dc := range []struct {
		in   any
		want string
	}{
		{nil, `null`},
		{"+1 555-0100", `"+1 555-0100"`},
		{[]byte("555-0199"), `"555-0199"`},
	} {
		got, err := typ.Decode(nil, dc.in)
		if err != nil || string(got) != dc.want {
			t.Errorf("Decode(%#v) = %s, %v; want %s", dc.in, got, err, dc.want)
		}
	}
	if _, err := typ.Decode(nil, 123); err == nil {
		t.Error("Decode(123) should fail")
	}

	// SortParam
	sp, err := typ.SortParam(nil, json.RawMessage(`"  555-0100  "`))
	if err != nil {
		t.Fatalf("SortParam: %v", err)
	}
	if s, ok := sp.(*string); !ok || s == nil || *s != "555-0100" {
		t.Fatalf("SortParam = %#v", sp)
	}
	if _, err := typ.SortParam(nil, json.RawMessage(`"not-a-phone"`)); err == nil {
		t.Error("SortParam accepted invalid phone")
	}

	// Filter
	for _, fc := range []struct {
		op   Operator
		val  string
		sql  string
		args []any
	}{
		{OpEq, `"+1 555"`, `("p" = $1)`, []any{"+1 555"}},
		{OpEq, `""`, `("p" IS NULL)`, nil},
		{OpNeq, `"+1 555"`, `("p" IS DISTINCT FROM $1)`, []any{"+1 555"}},
		{OpContains, `"555"`, `("p" ILIKE $1 ESCAPE '\')`, []any{"%555%"}},
		{OpNotContains, `"555"`, `(("p" ILIKE $1 ESCAPE '\') IS NOT TRUE)`, []any{"%555%"}},
		{OpIsEmpty, `null`, `("p" IS NULL)`, nil},
		{OpIsNotEmpty, `null`, `("p" IS NOT NULL)`, nil},
	} {
		b := sqlbuilder.New()
		if err := typ.Filter(b, nil, `"p"`, fc.op, json.RawMessage(fc.val)); err != nil {
			t.Errorf("Filter(%s, %s): %v", fc.op, fc.val, err)
			continue
		}
		sql, args := b.Build()
		if sql != fc.sql || !reflect.DeepEqual(args, fc.args) {
			t.Errorf("Filter(%s, %s) = (%s, %#v), want (%s, %#v)", fc.op, fc.val, sql, args, fc.sql, fc.args)
		}
	}
	if err := typ.Filter(sqlbuilder.New(), nil, `"p"`, OpGt, json.RawMessage(`"1"`)); err == nil {
		t.Error("Filter accepted unsupported operator OpGt")
	}
}

func TestRatingType(t *testing.T) {
	typ := newRatingType()
	if typ.ID() != Rating {
		t.Fatalf("ID() = %q, want %q", typ.ID(), Rating)
	}
	if typ.IsSystem() || typ.ReadOnly() || !typ.Sortable() {
		t.Fatalf("unexpected flags: system=%v readonly=%v sortable=%v", typ.IsSystem(), typ.ReadOnly(), typ.Sortable())
	}
	if got := typ.ColumnDefinition(nil); got != "smallint" {
		t.Fatalf("ColumnDefinition = %q, want smallint", got)
	}
	wantOps := []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	if !reflect.DeepEqual(typ.Operators(), wantOps) {
		t.Fatalf("Operators = %v, want %v", typ.Operators(), wantOps)
	}

	// ValidateOptions
	optCases := []struct {
		in   string
		want string
	}{
		{``, `{"max":5,"icon":"star"}`},
		{`null`, `{"max":5,"icon":"star"}`},
		{`{}`, `{"max":5,"icon":"star"}`},
		{`{"max":1,"icon":"heart"}`, `{"max":1,"icon":"heart"}`},
		{`{"max":10,"icon":"thumbsUp"}`, `{"max":10,"icon":"thumbsUp"}`},
		{`{"max":7,"icon":"flag"}`, `{"max":7,"icon":"flag"}`},
		{`{"max":3,"icon":"flame"}`, `{"max":3,"icon":"flame"}`},
	}
	for _, tc := range optCases {
		got, err := typ.ValidateOptions(json.RawMessage(tc.in))
		if err != nil || string(got) != tc.want {
			t.Errorf("ValidateOptions(%q) = %s, %v; want %s", tc.in, got, err, tc.want)
			continue
		}
		again, err := typ.ValidateOptions(got)
		if err != nil || string(again) != string(got) {
			t.Errorf("ValidateOptions not idempotent: %s -> %s (%v)", got, again, err)
		}
	}

	badOpts := []string{
		`{"max":0}`,
		`{"max":0,"icon":"star"}`,
		`{"max":-1}`,
		`{"max":11}`,
		`{"max":null}`,
		`{"max":3.5}`,
		`{"icon":"rocket"}`,
		`{invalid`,
	}
	for _, raw := range badOpts {
		if got, err := typ.ValidateOptions(json.RawMessage(raw)); err == nil {
			t.Errorf("ValidateOptions(%s) = %s, want error", raw, got)
		}
	}

	// ValidateValue
	defaultOpts := json.RawMessage(`{"max":5,"icon":"star"}`)
	for _, tc := range []struct {
		opts json.RawMessage
		in   string
		want string
	}{
		{defaultOpts, `null`, `null`},
		{defaultOpts, `1`, `1`},
		{defaultOpts, `3`, `3`},
		{defaultOpts, `5`, `5`},
		{json.RawMessage(`{"max":10,"icon":"star"}`), `10`, `10`},
		{json.RawMessage(`{"max":1,"icon":"star"}`), `1`, `1`},
		{nil, `5`, `5`},
	} {
		got, err := typ.ValidateValue(tc.opts, json.RawMessage(tc.in))
		if err != nil || string(got) != tc.want {
			t.Errorf("ValidateValue(%s, %s) = %s, %v; want %s", tc.opts, tc.in, got, err, tc.want)
		}
	}

	for _, bad := range []string{`0`, `-1`, `6`, `3.5`, `"3"`, `true`, `{}`, `[]`} {
		if got, err := typ.ValidateValue(defaultOpts, json.RawMessage(bad)); err == nil {
			t.Errorf("ValidateValue(default, %s) = %s, want error", bad, got)
		}
	}
	if _, err := typ.ValidateValue(json.RawMessage(`{"max":1,"icon":"star"}`), json.RawMessage(`2`)); err == nil {
		t.Error("ValidateValue(max=1, 2) should fail")
	}

	// Param & Decode
	pNull, err := typ.Param(defaultOpts, nullJSON)
	if err != nil || pNull != nil {
		t.Fatalf("Param(null) = %#v, %v; want nil", pNull, err)
	}
	pVal, err := typ.Param(defaultOpts, json.RawMessage(`4`))
	if err != nil || pVal != int16(4) {
		t.Fatalf("Param(4) = %#v, %v; want int16(4)", pVal, err)
	}

	for _, dc := range []struct {
		in   any
		want string
	}{
		{nil, `null`},
		{int16(4), `4`},
		{int32(4), `4`},
		{int64(4), `4`},
		{int(4), `4`},
		{float64(4), `4`},
		{json.Number("4"), `4`},
		{"4", `4`},
		{[]byte("4"), `4`},
	} {
		got, err := typ.Decode(defaultOpts, dc.in)
		if err != nil || string(got) != dc.want {
			t.Errorf("Decode(%#v) = %s, %v; want %s", dc.in, got, err, dc.want)
		}
	}
	for _, bad := range []any{true, "abc", []byte("abc"), math.NaN(), math.Inf(1)} {
		if _, err := typ.Decode(defaultOpts, bad); err == nil {
			t.Errorf("Decode(%#v) should fail", bad)
		}
	}

	// SortParam
	sp, err := typ.SortParam(defaultOpts, json.RawMessage(`3`))
	if err != nil || sp != int16(3) {
		t.Fatalf("SortParam(3) = %#v, %v; want int16(3)", sp, err)
	}
	if _, err := typ.SortParam(defaultOpts, json.RawMessage(`6`)); err == nil {
		t.Error("SortParam(6) with max=5 should fail")
	}

	// Filter
	for _, fc := range []struct {
		op   Operator
		val  string
		sql  string
		args []any
	}{
		{OpIsEmpty, `null`, `("r" IS NULL)`, nil},
		{OpIsNotEmpty, `null`, `("r" IS NOT NULL)`, nil},
		{OpEq, `null`, `("r" IS NULL)`, nil},
		{OpNeq, `null`, `("r" IS NOT NULL)`, nil},
		{OpEq, `3`, `("r" = $1)`, []any{int16(3)}},
		{OpNeq, `3`, `("r" IS DISTINCT FROM $1)`, []any{int16(3)}},
		{OpGt, `3`, `("r" > $1)`, []any{int16(3)}},
		{OpGte, `3`, `("r" >= $1)`, []any{int16(3)}},
		{OpLt, `3`, `("r" < $1)`, []any{int16(3)}},
		{OpLte, `8`, `("r" <= $1)`, []any{int16(8)}},
	} {
		b := sqlbuilder.New()
		if err := typ.Filter(b, defaultOpts, `"r"`, fc.op, json.RawMessage(fc.val)); err != nil {
			t.Errorf("Filter(%s, %s): %v", fc.op, fc.val, err)
			continue
		}
		sql, args := b.Build()
		if sql != fc.sql || !reflect.DeepEqual(args, fc.args) {
			t.Errorf("Filter(%s, %s) = (%s, %#v), want (%s, %#v)", fc.op, fc.val, sql, args, fc.sql, fc.args)
		}
	}
	for _, bad := range []struct {
		op  Operator
		val string
	}{
		{OpGt, `null`},
		{OpEq, `"3"`},
		{OpEq, `3.5`},
		{OpContains, `3`},
	} {
		if err := typ.Filter(sqlbuilder.New(), defaultOpts, `"r"`, bad.op, json.RawMessage(bad.val)); err == nil {
			t.Errorf("Filter(%s, %s) should fail", bad.op, bad.val)
		}
	}
}

func TestCollaboratorType(t *testing.T) {
	typ := newCollaboratorType()
	if typ.ID() != Collaborator {
		t.Fatalf("ID() = %q, want %q", typ.ID(), Collaborator)
	}
	if typ.IsSystem() || typ.ReadOnly() || !typ.Sortable() {
		t.Fatalf("unexpected flags: system=%v readonly=%v sortable=%v", typ.IsSystem(), typ.ReadOnly(), typ.Sortable())
	}
	if got := typ.ColumnDefinition(nil); got != "uuid" {
		t.Fatalf("ColumnDefinition = %q, want uuid", got)
	}
	wantOps := []Operator{OpEq, OpNeq, OpIsEmpty, OpIsNotEmpty}
	if !reflect.DeepEqual(typ.Operators(), wantOps) {
		t.Fatalf("Operators = %v, want %v", typ.Operators(), wantOps)
	}
	if opts, err := typ.ValidateOptions(json.RawMessage(`{"any":1}`)); err != nil || string(opts) != "{}" {
		t.Fatalf("ValidateOptions = %s, %v; want {}, nil", opts, err)
	}

	id := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	upper := `"` + strings.ToUpper(id.String()) + `"`
	wantJSON := `"` + id.String() + `"`

	for _, tc := range []struct {
		in   string
		want string
	}{
		{`null`, `null`},
		{`""`, `null`},
		{`"   "`, `null`},
		{wantJSON, wantJSON},
		{upper, wantJSON},
		{`" ` + id.String() + ` "`, wantJSON},
	} {
		got, err := typ.ValidateValue(nil, json.RawMessage(tc.in))
		if err != nil || string(got) != tc.want {
			t.Errorf("ValidateValue(%s) = %s, %v; want %s", tc.in, got, err, tc.want)
		}
	}

	for _, bad := range []string{
		`123`,
		`true`,
		`{}`,
		`"not-a-uuid"`,
		`"` + uuid.Nil.String() + `"`,
	} {
		if got, err := typ.ValidateValue(nil, json.RawMessage(bad)); err == nil {
			t.Errorf("ValidateValue(%s) = %s, want error", bad, got)
		}
	}

	// Param & Decode
	if p, err := typ.Param(nil, nullJSON); err != nil || p != nil {
		t.Fatalf("Param(null) = %#v, %v; want nil", p, err)
	}
	if p, err := typ.Param(nil, json.RawMessage(wantJSON)); err != nil || p != id {
		t.Fatalf("Param(%s) = %#v, %v; want %v", wantJSON, p, err, id)
	}
	if _, err := typ.Param(nil, json.RawMessage(`"`+uuid.Nil.String()+`"`)); err == nil {
		t.Error("Param(uuid.Nil) should fail")
	}

	var arr16 [16]byte
	copy(arr16[:], id[:])
	for _, dc := range []struct {
		in   any
		want string
	}{
		{nil, `null`},
		{id, wantJSON},
		{arr16, wantJSON},
		{pgtype.UUID{Valid: false}, `null`},
		{pgtype.UUID{Bytes: arr16, Valid: true}, wantJSON},
		{id.String(), wantJSON},
		{strings.ToUpper(id.String()), wantJSON},
		{id[:], wantJSON},
		{[]byte(id.String()), wantJSON},
	} {
		got, err := typ.Decode(nil, dc.in)
		if err != nil || string(got) != dc.want {
			t.Errorf("Decode(%#v) = %s, %v; want %s", dc.in, got, err, dc.want)
		}
	}
	for _, bad := range []any{123, "bad-uuid", []byte("bad")} {
		if _, err := typ.Decode(nil, bad); err == nil {
			t.Errorf("Decode(%#v) should fail", bad)
		}
	}

	// SortParam
	if sp, err := typ.SortParam(nil, json.RawMessage(wantJSON)); err != nil || sp != id {
		t.Fatalf("SortParam = %#v, %v; want %v", sp, err, id)
	}
	if _, err := typ.SortParam(nil, json.RawMessage(`"`+uuid.Nil.String()+`"`)); err == nil {
		t.Error("SortParam(uuid.Nil) should fail")
	}

	// Filter
	for _, fc := range []struct {
		op   Operator
		val  string
		sql  string
		args []any
	}{
		{OpIsEmpty, `null`, `("u" IS NULL)`, nil},
		{OpIsNotEmpty, `null`, `("u" IS NOT NULL)`, nil},
		{OpEq, `null`, `("u" IS NULL)`, nil},
		{OpEq, `""`, `("u" IS NULL)`, nil},
		{OpNeq, `null`, `("u" IS NOT NULL)`, nil},
		{OpNeq, `""`, `("u" IS NOT NULL)`, nil},
		{OpEq, wantJSON, `("u" = $1)`, []any{id}},
		{OpNeq, wantJSON, `("u" IS DISTINCT FROM $1)`, []any{id}},
	} {
		b := sqlbuilder.New()
		if err := typ.Filter(b, nil, `"u"`, fc.op, json.RawMessage(fc.val)); err != nil {
			t.Errorf("Filter(%s, %s): %v", fc.op, fc.val, err)
			continue
		}
		sql, args := b.Build()
		if sql != fc.sql || !reflect.DeepEqual(args, fc.args) {
			t.Errorf("Filter(%s, %s) = (%s, %#v), want (%s, %#v)", fc.op, fc.val, sql, args, fc.sql, fc.args)
		}
	}
	for _, bad := range []struct {
		op  Operator
		val string
	}{
		{OpGt, wantJSON},
		{OpContains, wantJSON},
		{OpEq, `"not-a-uuid"`},
		{OpEq, `"` + uuid.Nil.String() + `"`},
		{OpEq, `123`},
	} {
		if err := typ.Filter(sqlbuilder.New(), nil, `"u"`, bad.op, json.RawMessage(bad.val)); err == nil {
			t.Errorf("Filter(%s, %s) should fail", bad.op, bad.val)
		}
	}
}

func TestSystemUserTypes(t *testing.T) {
	id := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")
	wantJSON := `"` + id.String() + `"`
	var arr16 [16]byte
	copy(arr16[:], id[:])

	for _, typeID := range []ID{CreatedBy, LastModifiedBy} {
		t.Run(string(typeID), func(t *testing.T) {
			typ := newSystemUserType(typeID)
			if typ.ID() != typeID {
				t.Fatalf("ID() = %q, want %q", typ.ID(), typeID)
			}
			if !typ.IsSystem() || !typ.ReadOnly() || !typ.Sortable() {
				t.Fatalf("unexpected flags: system=%v readonly=%v sortable=%v", typ.IsSystem(), typ.ReadOnly(), typ.Sortable())
			}
			if got := typ.ColumnDefinition(nil); got != "" {
				t.Fatalf("ColumnDefinition = %q, want empty", got)
			}
			wantOps := []Operator{OpEq, OpNeq, OpIsEmpty, OpIsNotEmpty}
			if !reflect.DeepEqual(typ.Operators(), wantOps) {
				t.Fatalf("Operators = %v, want %v", typ.Operators(), wantOps)
			}

			if got, err := typ.ValidateValue(nil, nullJSON); err != nil || string(got) != "null" {
				t.Fatalf("ValidateValue(null) = %s, %v; want null", got, err)
			}
			if _, err := typ.ValidateValue(nil, json.RawMessage(wantJSON)); err == nil {
				t.Error("ValidateValue(uuid) should reject writes to read-only system user field")
			}

			if p, err := typ.Param(nil, json.RawMessage(wantJSON)); err != nil || p != nil {
				t.Fatalf("Param = %#v, %v; want nil, nil", p, err)
			}

			if got, err := typ.Decode(nil, arr16); err != nil || string(got) != wantJSON {
				t.Fatalf("Decode([16]byte) = %s, %v; want %s", got, err, wantJSON)
			}
			if got, err := typ.Decode(nil, nil); err != nil || string(got) != "null" {
				t.Fatalf("Decode(nil) = %s, %v; want null", got, err)
			}

			if sp, err := typ.SortParam(nil, json.RawMessage(wantJSON)); err != nil || sp != id {
				t.Fatalf("SortParam = %#v, %v; want %v", sp, err, id)
			}
			if _, err := typ.SortParam(nil, json.RawMessage(`"bad"`)); err == nil {
				t.Error("SortParam(bad) should fail")
			}

			b := sqlbuilder.New()
			if err := typ.Filter(b, nil, `"created_by"`, OpEq, json.RawMessage(wantJSON)); err != nil {
				t.Fatalf("Filter(OpEq): %v", err)
			}
			sql, args := b.Build()
			if sql != `("created_by" = $1)` || !reflect.DeepEqual(args, []any{id}) {
				t.Fatalf("Filter = (%s, %#v)", sql, args)
			}
			if err := typ.Filter(sqlbuilder.New(), nil, `"created_by"`, OpGt, json.RawMessage(wantJSON)); err == nil {
				t.Error("Filter(OpGt) should fail")
			}
		})
	}
}

func TestLongTextRichTextOptionsAndSanitization(t *testing.T) {
	typ, ok := registry.Get(LongText)
	if !ok {
		t.Fatal("LongText not registered")
	}

	for _, tc := range []struct {
		in   string
		want string
	}{
		{``, `{}`},
		{`null`, `{}`},
		{`{}`, `{}`},
		{`{"richText":false}`, `{}`},
		{`{"richText":true}`, `{"richText":true}`},
	} {
		got, err := typ.ValidateOptions(json.RawMessage(tc.in))
		if err != nil || string(got) != tc.want {
			t.Errorf("ValidateOptions(%q) = %s, %v; want %s", tc.in, got, err, tc.want)
			continue
		}
		again, err := typ.ValidateOptions(got)
		if err != nil || string(again) != string(got) {
			t.Errorf("ValidateOptions not idempotent: %s -> %s (%v)", got, again, err)
		}
	}
	if _, err := typ.ValidateOptions(json.RawMessage(`{"richText":"yes"}`)); err == nil {
		t.Error("ValidateOptions accepted non-boolean richText")
	}

	plainOpts := json.RawMessage(`{}`)
	richOpts := json.RawMessage(`{"richText":true}`)

	// Plain longText keeps raw text untouched (no HTML stripping).
	rawHTML := `<script>alert(1)</script><p>Hi</p>`
	gotPlain, err := typ.ValidateValue(plainOpts, mustJSONString(rawHTML))
	if err != nil {
		t.Fatalf("plain ValidateValue: %v", err)
	}
	if s, ok := rawString(gotPlain); !ok || s != rawHTML {
		t.Fatalf("plain ValidateValue = %s, want %q", gotPlain, rawHTML)
	}

	// Rich longText sanitizes HTML and collapses empty sanitized result to null.
	gotRich, err := typ.ValidateValue(richOpts, mustJSONString(rawHTML))
	if err != nil {
		t.Fatalf("rich ValidateValue: %v", err)
	}
	if s, ok := rawString(gotRich); !ok || s != "<p>Hi</p>" {
		t.Fatalf("rich ValidateValue = %s (decoded %q), want \"<p>Hi</p>\"", gotRich, s)
	}
	gotEmptyRich, err := typ.ValidateValue(richOpts, mustJSONString(`<script>alert(1)</script>`))
	if err != nil || string(gotEmptyRich) != `null` {
		t.Fatalf("rich ValidateValue(<script>) = %s, %v; want null", gotEmptyRich, err)
	}

	// SanitizeRichHTML direct cases: XSS stripping, safe tag preservation, href rules.
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "whitespace only",
			in:   "   \n\t  ",
			want: "",
		},
		{
			name: "strips script style iframe svg math template noscript with inner text",
			in:   `<script>evil()</script><style>body{}</style><iframe src="x">inner</iframe><svg onload="x"><circle/></svg><math><mi>x</mi></math><template>t</template><noscript>n</noscript><object>o</object><embed src="x"><p>Safe</p>`,
			want: `<p>Safe</p>`,
		},
		{
			name: "strips event handlers and inline styles",
			in:   `<p class="x" style="color:red" onclick="alert(1)">Hello <strong onmouseover="x()">world</strong></p>`,
			want: `<p>Hello <strong>world</strong></p>`,
		},
		{
			name: "unwraps benign div and span containers",
			in:   `<div><span>Hello</span> <b>bold</b></div>`,
			want: `Hello <b>bold</b>`,
		},
		{
			name: "preserves allowed formatting tags",
			in:   `<h1>Title</h1><h2>Sub</h2><h3>H3</h3><p>a<br>b</p><hr><ul><li><em>em</em> <i>i</i> <u>u</u> <s>s</s></li></ul><ol><li><code>c</code></li></ol><pre>pre</pre><blockquote>q</blockquote>`,
			want: `<h1>Title</h1><h2>Sub</h2><h3>H3</h3><p>a<br>b</p><hr><ul><li><em>em</em> <i>i</i> <u>u</u> <s>s</s></li></ul><ol><li><code>c</code></li></ol><pre>pre</pre><blockquote>q</blockquote>`,
		},
		{
			name: "preserves safe https http and mailto links with rel and target",
			in:   `<a href="https://example.com/a?x=1" onclick="evil()">HTTPS</a> <a href="http://example.org">HTTP</a> <a href="mailto:ada@example.com">Mail</a>`,
			want: `<a href="https://example.com/a?x=1" rel="noopener noreferrer" target="_blank">HTTPS</a> <a href="http://example.org" rel="noopener noreferrer" target="_blank">HTTP</a> <a href="mailto:ada@example.com" rel="noopener noreferrer" target="_blank">Mail</a>`,
		},
		{
			name: "strips javascript data vbscript and relative hrefs",
			in:   `<a href="javascript:alert(1)">JS</a> <a href="  JaVaScRiPt:alert(1)">JS2</a> <a href="data:text/html,<script>1</script>">Data</a> <a href="vbscript:msgbox(1)">VB</a> <a href="/local">Rel</a> <a href="mailto:bad address">BadMail</a>`,
			want: `<a>JS</a> <a>JS2</a> <a>Data</a> <a>VB</a> <a>Rel</a> <a>BadMail</a>`,
		},
		{
			name: "escapes text nodes",
			in:   `<p>1 < 2 & 3 > 1</p>`,
			want: `<p>1 &lt; 2 &amp; 3 &gt; 1</p>`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := SanitizeRichHTML(tc.in); got != tc.want {
				t.Errorf("SanitizeRichHTML(%q)\n got: %q\nwant: %q", tc.in, got, tc.want)
			}
		})
	}
}

func mustJSONString(s string) json.RawMessage {
	b, err := json.Marshal(s)
	if err != nil {
		panic(err)
	}
	return b
}
