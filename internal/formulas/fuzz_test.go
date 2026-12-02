package formulas

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// FuzzCompile covers that no source can make Compile panic, that a diagnosis is
// always usable by an editor, and that a compiled formula only ever refers to
// the parameters it carries.
//
// `go test -fuzz FuzzCompile` explores beyond the seeds below.
func FuzzCompile(f *testing.F) {
	for _, seed := range []string{
		``,
		`{Name}`,
		`1 + 2`,
		`UPPER({Name}) & "x"`,
		`IF({Done}, 1, 2)`,
		`SWITCH({Name}, "a", 1, 0)`,
		`REGEX_MATCH({Name}, "a+")`,
		`REGEX_REPLACE({Name}, "(a)", "\\1")`,
		`DATEADD({Due}, 1, "days")`,
		`DATETIME_DIFF({Created}, TODAY(), "hours")`,
		`"unclosed`,
		`{unclosed`,
		`(((1`,
		`1.2.3`,
		`1e`,
		`!`,
		`{Name} =`,
		strings.Repeat("(", 100),
		`"` + strings.Repeat("a", 10) + `" & {Name}`,
	} {
		f.Add(seed)
	}

	placeholders := regexp.MustCompile(`\$(\d+)`)

	f.Fuzz(func(t *testing.T, source string) {
		compiled, err := Compile(source, testResolver())
		if err != nil {
			var problems *Error
			if !errors.As(err, &problems) {
				t.Fatalf("Compile(%q) = %v, want an *Error", source, err)
			}
			if len(problems.Diagnostics) == 0 {
				t.Fatalf("Compile(%q) failed with no diagnostic", source)
			}
			for _, d := range problems.Diagnostics {
				switch {
				case d.Code == "":
					t.Errorf("%q: a diagnostic has no code", source)
				case d.Message == "":
					t.Errorf("%q: a diagnostic has no message", source)
				case d.Start.Offset < 0 || d.Start.Offset > len(source):
					t.Errorf("%q: a diagnostic starts outside the source: %v", source, d.Start)
				case d.End.Offset < d.Start.Offset || d.End.Offset > len(source):
					t.Errorf("%q: a diagnostic ends outside the source: %v", source, d.End)
				case d.Start.Line < 1 || d.Start.Column < 1:
					t.Errorf("%q: a position is not one-based: %v", source, d.Start)
				}
			}
			return
		}

		switch compiled.Type {
		case Text, Number, Boolean, Date, DateTime:
		default:
			t.Fatalf("Compile(%q) returned the type %v", source, compiled.Type)
		}

		// Every placeholder of the statement is one the caller supplies, and
		// every parameter the caller supplies is used: PostgreSQL refuses a
		// statement that leaves one out.
		used := map[int]bool{}
		for _, match := range placeholders.FindAllStringSubmatch(compiled.Expr, -1) {
			n, err := strconv.Atoi(match[1])
			if err != nil {
				t.Fatalf("Compile(%q) wrote a placeholder %q", source, match[0])
			}
			if n < 1 || n > len(compiled.Args) {
				t.Fatalf("Compile(%q) refers to %s and carries %d parameters", source, match[0], len(compiled.Args))
			}
			used[n] = true
		}
		for i := range compiled.Args {
			if !used[i+1] {
				t.Fatalf("Compile(%q) carries the unused parameter $%d", source, i+1)
			}
		}

		// A dependency is reported once, and every reference has a position.
		seen := map[string]bool{}
		for _, id := range compiled.FieldIDs {
			if seen[id.String()] {
				t.Fatalf("Compile(%q) reports the field %v twice", source, id)
			}
			seen[id.String()] = true
		}
		for _, ref := range compiled.References {
			if !seen[ref.ID.String()] {
				t.Fatalf("Compile(%q) references %v, which is not a dependency", source, ref.ID)
			}
			if ref.Start.Offset < 0 || ref.End.Offset > len(source) || ref.End.Offset < ref.Start.Offset {
				t.Fatalf("Compile(%q) placed a reference outside the source: %v", source, ref)
			}
		}
	})
}
