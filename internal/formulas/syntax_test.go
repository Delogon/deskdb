package formulas

import (
	"strings"
	"testing"
)

// TestTokens covers what the lexer accepts and how it slices it.
func TestTokens(t *testing.T) {
	cases := map[string][]token{
		`1`:      {{kind: tokenNumber, text: "1"}},
		`1.5`:    {{kind: tokenNumber, text: "1.5"}},
		`1.5e3`:  {{kind: tokenNumber, text: "1.5e3"}},
		`1.5E-3`: {{kind: tokenNumber, text: "1.5E-3"}},
		`"a\nb"`: {{kind: tokenString, text: "a\nb"}},
		`'a"b'`:  {{kind: tokenString, text: `a"b`}},
		`{Name}`: {{kind: tokenField, text: "Name"}},
		`{ Na }`: {{kind: tokenField, text: "Na"}},
		`a <= 1`: {{kind: tokenName, text: "a"}, {kind: tokenOperator, text: "<="}, {kind: tokenNumber, text: "1"}},
		`a == 1`: {{kind: tokenName, text: "a"}, {kind: tokenOperator, text: "="}, {kind: tokenNumber, text: "1"}},
		`a <> 1`: {{kind: tokenName, text: "a"}, {kind: tokenOperator, text: "<>"}, {kind: tokenNumber, text: "1"}},
		`(1, 2)`: {{kind: tokenLParen}, {kind: tokenNumber, text: "1"}, {kind: tokenComma}, {kind: tokenNumber, text: "2"}, {kind: tokenRParen}},
	}

	for source, want := range cases {
		t.Run(source, func(t *testing.T) {
			got, problem := lex(source)
			if problem != nil {
				t.Fatalf("lex(%q): %s", source, problem.message)
			}
			if len(got) != len(want)+1 {
				t.Fatalf("lex(%q) = %d tokens, want %d plus the end", source, len(got), len(want))
			}
			for i, want := range want {
				if got[i].kind != want.kind || (want.text != "" && got[i].text != want.text) {
					t.Errorf("token %d = %v %q, want %v %q", i, got[i].kind, got[i].text, want.kind, want.text)
				}
			}
			if last := got[len(got)-1]; last.kind != tokenEOF {
				t.Errorf("last token is %v, want the end", last.kind)
			}
		})
	}
}

// TestSyntaxErrors covers the text the parser refuses and where it points.
func TestSyntaxErrors(t *testing.T) {
	cases := []struct {
		source string
		about  string
		line   int
		column int
	}{
		{`1.`, "number", 1, 1},
		{`.5`, "character", 1, 1},
		{`1.2.3`, "number", 1, 1},
		{`"abc`, "not closed", 1, 1},
		{`"a\qb"`, "escape", 1, 3},
		{`"a\`, "escapes nothing", 1, 1},
		{`{Name`, "not closed", 1, 1},
		{`{}`, "needs the name", 1, 1},
		{`{a{b}}`, "brace", 1, 1},
		{`{Name} @ 1`, "no meaning", 1, 8},
		{`{Name} =`, "ends where a value", 1, 9},
		{`(1`, "parenthesis is not closed", 1, 3},
		{`UPPER(1`, "not closed", 1, 8},
		{`UPPER(1,)`, "where a value", 1, 9},
		{`1 < 2 < 3`, "chain", 1, 7},
		{`UPPER`, "not a call", 1, 1},
		{`TRUE()`, "a value, not a function", 1, 1},
		{`!1`, "incomplete", 1, 1},
		{`1 2`, "continues after", 1, 3},
		{`{Name} * `, "ends where a value", 1, 10},
	}

	for _, tc := range cases {
		t.Run(tc.source, func(t *testing.T) {
			problems := compileError(t, tc.source)
			d := problems.Diagnostics[0]
			if d.Code != "syntax" {
				t.Errorf("code = %s, want syntax (%s)", d.Code, d.Message)
			}
			if !strings.Contains(d.Message, tc.about) && !strings.Contains(d.Hint, tc.about) {
				t.Errorf("message %q and hint %q say nothing about %q", d.Message, d.Hint, tc.about)
			}
			if d.Start.Line != tc.line || d.Start.Column != tc.column {
				t.Errorf("starts at %d:%d, want %d:%d (%s)",
					d.Start.Line, d.Start.Column, tc.line, tc.column, d.Message)
			}
		})
	}
}

// TestPrecedence covers that the operators group the way the grammar says.
func TestPrecedence(t *testing.T) {
	cases := map[string]string{
		`1 + 2 * 3`:        `(($1::numeric) + (($2::numeric) * ($3::numeric)))`,
		`(1 + 2) * 3`:      `((($1::numeric) + ($2::numeric)) * ($3::numeric))`,
		`-1 * 2`:           `((-($1::numeric)) * ($2::numeric))`,
		`1 - 2 - 3`:        `((($1::numeric) - ($2::numeric)) - ($3::numeric))`,
		`10 % 4`:           `(CASE WHEN (($2::numeric)) = 0 THEN NULL ELSE mod((($1::numeric)), (($2::numeric))) END)`,
		`"a" & "b" = "ab"`: `((((($1::text)) || (($2::text)))) = (($3::text)))`,
		`+{Price}`:         `("price")`,
		`(({Price}))`:      `"price"`,
	}
	for source, want := range cases {
		if got := compile(t, source).Expr; got != want {
			t.Errorf("%s\n got  %s\n want %s", source, got, want)
		}
	}
}

// TestKeywords covers TRUE and FALSE, which are written without parentheses.
func TestKeywords(t *testing.T) {
	if got := compile(t, `IF(true, 1, 2)`).Expr; got != `(CASE WHEN (TRUE) THEN (($1::numeric)) ELSE (($2::numeric)) END)` {
		t.Errorf("sql = %s", got)
	}
	if got := compile(t, `IF(FALSE, 1, 2)`).Type; got != Number {
		t.Errorf("type = %v", got)
	}
}

// TestMultiline covers a formula laid out over several lines, and that a
// position counts lines.
func TestMultiline(t *testing.T) {
	problems := compileError(t, "IF(\n  {Done},\n  1,\n  \"x\"\n)")
	if len(problems.Diagnostics) != 1 {
		t.Fatalf("%d diagnostics, want one: %v", len(problems.Diagnostics), problems.Messages())
	}
	d := problems.Diagnostics[0]
	if d.Start.Line != 4 || d.Start.Column != 3 {
		t.Errorf("starts at %d:%d, want 4:3 (%s)", d.Start.Line, d.Start.Column, d.Message)
	}
}

// TestColumnsCountRunes covers that a column counts characters, not bytes, so a
// diagnostic points at the right word in a formula with non-ASCII text.
func TestColumnsCountRunes(t *testing.T) {
	problems := compileError(t, `"Grüße" & {Price}`)
	d := problems.Diagnostics[0]
	if d.Start.Column != 11 {
		t.Errorf("starts at column %d, want 11 (%s)", d.Start.Column, d.Message)
	}
}
