package formulas

import (
	"os"
	"strings"
	"testing"
)

// TestDocumentedFunctions covers that docs/formulas.md documents every function
// of the allow-list, so the reference a user reads cannot fall behind the code.
func TestDocumentedFunctions(t *testing.T) {
	doc, err := os.ReadFile("../../docs/formulas.md")
	if err != nil {
		t.Fatalf("read the function reference: %v", err)
	}
	text := string(doc)
	for _, name := range Functions() {
		if !strings.Contains(text, "`"+name+"(") && !strings.Contains(text, "`"+name+"`") {
			t.Errorf("%s is not documented in docs/formulas.md", name)
		}
	}
}

// TestDocumentedDiagnostics covers that every diagnostic code the compiler uses
// appears in the reference.
func TestDocumentedDiagnostics(t *testing.T) {
	doc, err := os.ReadFile("../../docs/formulas.md")
	if err != nil {
		t.Fatalf("read the reference: %v", err)
	}
	text := string(doc)
	sources := []string{
		`{Name} +`, `NOPE(1)`, `UPPER()`, `{Name} + 1`, `{Missing}`,
		`"x" = 1`, `IF({Done}, 1, "x")`, `{Files}`,
		strings.Repeat("(", MaxDepth+2) + "1" + strings.Repeat(")", MaxDepth+2),
		strings.Repeat(`{Name} `, MaxSourceRunes),
	}
	seen := map[string]bool{}
	for _, source := range sources {
		problems := compileError(t, source)
		for _, d := range problems.Diagnostics {
			seen[d.Code] = true
			if !strings.Contains(text, "`"+d.Code+"`") {
				t.Errorf("the diagnostic code %q is not documented in docs/formulas.md", d.Code)
			}
		}
	}
	for _, code := range []string{"syntax", "unknown-function", "arity", "type", "unknown-field", "invalid-value", "unsupported", "limit"} {
		if !seen[code] {
			t.Errorf("no test produces the diagnostic %q", code)
		}
	}
}

// TestDocumentedTypes covers that the type table in the reference matches the
// PostgreSQL types the compiler reports.
func TestDocumentedTypes(t *testing.T) {
	doc, err := os.ReadFile("../../docs/formulas.md")
	if err != nil {
		t.Fatalf("read the reference: %v", err)
	}
	text := string(doc)
	for _, typ := range []Type{Text, Number, Boolean, Date, DateTime} {
		if !strings.Contains(text, "`"+typ.SQLName()+"`") {
			t.Errorf("%s maps to %q, which the reference does not mention", typ, typ.SQLName())
		}
	}
}
