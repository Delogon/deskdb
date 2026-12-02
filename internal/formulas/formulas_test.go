package formulas

import (
	"testing"

	"github.com/google/uuid"
)

// The fields these tests compile against. Each one stands for a field of a
// table; the ids are the stable identity a dependency graph is built on.
var (
	nameID    = uuid.MustParse("00000000-0000-7000-8000-000000000010")
	priceID   = uuid.MustParse("00000000-0000-7000-8000-000000000011")
	doneID    = uuid.MustParse("00000000-0000-7000-8000-000000000012")
	dueID     = uuid.MustParse("00000000-0000-7000-8000-000000000013")
	createdID = uuid.MustParse("00000000-0000-7000-8000-000000000014")
	filesID   = uuid.MustParse("00000000-0000-7000-8000-000000000015")
	brokenID  = uuid.MustParse("00000000-0000-7000-8000-000000000016")
)

// testFields are the fields the resolver knows.
var testFields = map[string]Field{
	"Name":    {ID: nameID, Name: "Name", Kind: Text, Column: "name"},
	"Price":   {ID: priceID, Name: "Price", Kind: Number, Column: "price"},
	"Done":    {ID: doneID, Name: "Done", Kind: Boolean, Column: "done"},
	"Due":     {ID: dueID, Name: "Due", Kind: Date, Column: "due"},
	"Created": {ID: createdID, Name: "Created", Kind: DateTime, Column: "created_at"},
	"Files":   {ID: filesID, Name: "Files", Kind: Invalid, Column: "files"},
	"Broken":  {ID: brokenID, Name: "Broken", Kind: Text, Column: "bad\"column"},
}

// testResolver resolves the test fields by label and by id.
func testResolver() ResolverFunc {
	byID := make(map[string]Field, len(testFields))
	for _, f := range testFields {
		byID[f.ID.String()] = f
	}
	return func(reference string) (Field, bool) {
		if f, ok := testFields[reference]; ok {
			return f, true
		}
		f, ok := byID[reference]
		return f, ok
	}
}

// compile compiles a formula with the test fields and fails the test when it
// does not compile.
func compile(t *testing.T, source string) *Compiled {
	t.Helper()
	got, err := Compile(source, testResolver())
	if err != nil {
		t.Fatalf("Compile(%q): %v", source, err)
	}
	return got
}

// compileError compiles a formula that must not compile.
func compileError(t *testing.T, source string) *Error {
	t.Helper()
	got, err := Compile(source, testResolver())
	if err == nil {
		t.Fatalf("Compile(%q) = %+v, want an error", source, got)
	}
	problems, ok := err.(*Error)
	if !ok {
		t.Fatalf("Compile(%q) returned %T, want *Error", source, err)
	}
	return problems
}

// only returns the single diagnostic of a formula that must have exactly one.
func only(t *testing.T, problems *Error) Diagnostic {
	t.Helper()
	if len(problems.Diagnostics) != 1 {
		t.Fatalf("got %d diagnostics, want one: %v", len(problems.Diagnostics), problems.Messages())
	}
	return problems.Diagnostics[0]
}
