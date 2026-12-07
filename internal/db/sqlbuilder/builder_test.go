package sqlbuilder

import "testing"

func TestCollate(t *testing.T) {
	if got := New().Collate("x"); got != "x" {
		t.Errorf("no collation set: %s", got)
	}
	b := New().WithCollation("de-x-icu")
	if got, want := b.Collate(`"t"."name"`), `("t"."name") COLLATE "de-x-icu"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
	// A name never leaves its quotes, whatever it holds.
	if got, want := Collate("x", `a"; DROP TABLE t; --`), `(x) COLLATE "a""; DROP TABLE t; --"`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestIdentAndLiteral(t *testing.T) {
	if got := Ident("b_abc", `we"ird`); got != `"b_abc"."we""ird"` {
		t.Errorf("Ident: %s", got)
	}
	if got := Ident("a\x00b"); got != `"ab"` {
		t.Errorf("Ident NUL: %s", got)
	}
	if got := Literal("it's\x00 \\"); got != `'it''s \'` {
		t.Errorf("Literal: %s", got)
	}
}
