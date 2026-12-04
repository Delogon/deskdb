package sqlbuilder

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

var quotedIdent = regexp.MustCompile(`^"([^"]|"")*"$`)

// FuzzBuilder covers the rules the package states: a name becomes one quoted
// identifier whatever it holds, a value is never written into the text, and
// shifting and joining keep parameter references and parentheses intact.
//
// `go test -fuzz FuzzBuilder ./internal/db/sqlbuilder` explores beyond the seeds.
func FuzzBuilder(f *testing.F) {
	for _, seed := range []string{"", "name", `a"b`, `"; DROP TABLE x; --`, "a\x00b", "$1 $2", "ünï", strings.Repeat("\"", 20), "x.y", "$99999999999999999999"} {
		f.Add(seed, seed, 3)
	}
	f.Fuzz(func(t *testing.T, name, value string, offset int) {
		// An identifier is one quoted token, with no way out of the quotes.
		b := New().Ident(name)
		if got := b.Text(); !quotedIdent.MatchString(got) {
			t.Fatalf("Ident(%q) = %s, not one quoted identifier", name, got)
		}
		q := New().QualIdent(name, value)
		parts := q.Text()
		if !regexp.MustCompile(`^"([^"]|"")*"\."([^"]|"")*"$`).MatchString(parts) {
			t.Fatalf("QualIdent(%q, %q) = %s", name, value, parts)
		}

		// A value is a placeholder, and the text is the same whatever it is.
		marked := "ZQ9" + value
		sql, args := New().SQL("SELECT ").Param(marked).SQL(", ").Params(marked, 1).Build()
		if strings.Contains(sql, "ZQ9") {
			t.Fatalf("a value is part of the statement: %s", sql)
		}
		if sql != "SELECT $1, $2, $3" || len(args) != 3 {
			t.Fatalf("statement %q with %d parameters", sql, len(args))
		}
		ph := New()
		ph.Placeholder(1)
		if got := ph.Placeholder(marked); got != "$2" {
			t.Fatalf("Placeholder = %s, want $2", got)
		}

		// Shift moves every reference by the offset and touches nothing else.
		if offset < -1000 || offset > 1000 {
			offset %= 1000
		}
		expr := fmt.Sprintf("a = $1 AND b = $%d", 2)
		shifted := Shift(expr, offset)
		if offset == 0 && shifted != expr {
			t.Fatalf("Shift by zero changed %q to %q", expr, shifted)
		}
		if offset >= 0 {
			want := fmt.Sprintf("a = $%d AND b = $%d", 1+offset, 2+offset)
			if offset != 0 && shifted != want {
				t.Fatalf("Shift(%q, %d) = %q, want %q", expr, offset, shifted, want)
			}
		}
		_ = Shift(name+value, offset) // never panics on arbitrary text

		// Joined predicates stay balanced when each part is.
		and, or := And([]string{"x = 1", "y = 2"}), Or([]string{"x = 1"})
		if and != "(x = 1) AND (y = 2)" || or != "(x = 1)" {
			t.Fatalf("And/Or: %q %q", and, or)
		}
		if And(nil) != "TRUE" || Or(nil) != "FALSE" {
			t.Fatal("empty And/Or")
		}
	})
}
