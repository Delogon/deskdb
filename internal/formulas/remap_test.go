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

func TestReferencesListsFieldReferencesOnly(t *testing.T) {
	a := "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	got, err := References("{" + a + "} * 2 + {Priority} & \"{" + a + "}\"")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{a, "Priority"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	if _, err := References("{unterminated"); err == nil {
		t.Fatal("a formula that cannot be read was accepted")
	}
}
