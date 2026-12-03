package formulas

import (
	"github.com/google/uuid"
	"testing"
)

func TestRemapReferencesPreservesLiterals(t *testing.T) {
	old := uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	next := uuid.MustParse("bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb")
	source := "{" + old.String() + "} & \"{" + old.String() + "}\""
	got, err := RemapReferences(source, map[uuid.UUID]uuid.UUID{old: next})
	if err != nil {
		t.Fatal(err)
	}
	want := "{" + next.String() + "} & \"{" + old.String() + "}\""
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
