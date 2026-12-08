package tables

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
)

func ptr[T any](v T) *T { return &v }

func TestCheckSchemaChangeListsEveryClash(t *testing.T) {
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	table := Table{ID: uuid.New(), Name: "Deals", Fields: []Field{{ID: a, Name: "Name"}, {ID: b, Name: "Stage"}, {ID: c, Name: "Owner"}}}
	others := []string{"Deals", "Companies"}

	// Two fields swap names, a third takes a freed name: no clash.
	ok := SchemaChange{
		Rename: ptr(" deals "),
		Changes: []FieldUpdate{
			{FieldID: a, FieldChanges: FieldChanges{Name: ptr("Stage")}},
			{FieldID: b, FieldChanges: FieldChanges{Name: ptr("name")}},
		},
		Adds: []NewField{{Name: " Notes "}},
	}
	rename, err := checkSchemaChange(table, others, &ok)
	if err != nil || rename != "deals" || ok.Adds[0].Name != "Notes" {
		t.Fatalf("a swap: rename %q, adds %v, err %v", rename, ok.Adds, err)
	}

	bad := SchemaChange{
		Rename: ptr("companies"),
		Changes: []FieldUpdate{
			{FieldID: c, FieldChanges: FieldChanges{Name: ptr("STAGE")}},
		},
		Adds: []NewField{{Name: "owner"}, {Name: "Notes"}, {Name: "notes"}, {Name: "Name"}},
	}
	_, err = checkSchemaChange(table, others, &bad)
	var clash *SchemaClashError
	if !errors.As(err, &clash) {
		t.Fatalf("clashes: %v", err)
	}
	// Owner was renamed, so a new field may take its old name.
	want := []SchemaClash{
		{Part: SchemaPartChange, Index: 0, Name: "STAGE", TakenBy: "Stage", TakenByAdd: -1},
		{Part: SchemaPartRename, Name: "companies", TakenBy: "Companies", TakenByAdd: -1},
		{Part: SchemaPartAdd, Index: 2, Name: "notes", TakenBy: "Notes", TakenByAdd: 1},
		{Part: SchemaPartAdd, Index: 3, Name: "Name", TakenBy: "Name", TakenByAdd: -1},
	}
	if len(clash.Clashes) != len(want) {
		t.Fatalf("clashes %+v, want %+v", clash.Clashes, want)
	}
	for i := range want {
		if clash.Clashes[i] != want[i] {
			t.Errorf("clash %d: %+v, want %+v", i, clash.Clashes[i], want[i])
		}
	}
	var conflict *kernel.ConflictError
	if !errors.As(err, &conflict) {
		t.Errorf("a clash is not a conflict: %v", err)
	}

	for name, sc := range map[string]SchemaChange{
		"unknown field": {Changes: []FieldUpdate{{FieldID: uuid.New()}}},
		"field twice":   {Changes: []FieldUpdate{{FieldID: a}, {FieldID: a}}},
		"type change":   {Changes: []FieldUpdate{{FieldID: a, FieldChanges: FieldChanges{Type: ptr(fieldtypes.Number)}}}},
		"empty name":    {Adds: []NewField{{Name: "  "}}},
	} {
		var step *SchemaStepError
		if _, err := checkSchemaChange(table, others, &sc); !errors.As(err, &step) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
