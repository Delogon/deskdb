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
