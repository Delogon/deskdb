package fieldtypes

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestLookupPreparationAndDependencies(t *testing.T) {
	owner, linked := uuid.New(), uuid.New()
	linkID, targetID := uuid.New(), uuid.New()
	linkOptions, _ := json.Marshal(map[string]any{"targetTableId": linked})
	fields := []FieldRef{
		{ID: linkID, TableID: owner, Type: Link, Options: linkOptions},
		{ID: targetID, TableID: linked, Type: Number, Options: json.RawMessage(`{"format":"integer"}`)},
	}
	self := FieldRef{ID: uuid.New(), TableID: owner}
	typ := newLookupType()
	raw, _ := json.Marshal(LookupOptions{LinkFieldID: linkID, TargetFieldID: targetID, Mode: "first", TargetType: Text})
	validated, err := typ.ValidateOptions(raw)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := typ.Prepare(validated, self, fields)
	if err != nil {
		t.Fatal(err)
	}
	var got LookupOptions
	if err := json.Unmarshal(prepared, &got); err != nil {
		t.Fatal(err)
	}
	if got.TargetType != Number {
		t.Fatalf("target type = %s", got.TargetType)
	}
	deps, err := typ.Dependencies(prepared)
	if err != nil || len(deps.Fields) != 2 || deps.Fields[0] != linkID || deps.Fields[1] != targetID {
		t.Fatalf("dependencies = %+v, %v", deps, err)
	}
	if err := typ.Revalidate(prepared, self, linkID, fields); err != nil {
		t.Fatal(err)
	}
	fields[1].Type = Text
	if err := typ.Revalidate(prepared, self, targetID, fields); err == nil {
		t.Fatal("accepted changed target type")
	}
	fields[1].Type, fields[1].TableID = Number, owner
	if _, err := typ.Prepare(validated, self, fields); err == nil {
		t.Fatal("accepted target from another table")
	}
}

func TestLookupRejectsInvalidModesAndWrites(t *testing.T) {
	typ := newLookupType()
	raw, _ := json.Marshal(LookupOptions{LinkFieldID: uuid.New(), TargetFieldID: uuid.New(), Mode: "sum"})
	if _, err := typ.ValidateOptions(raw); err == nil {
		t.Fatal("accepted invalid mode")
	}
	if _, err := typ.ValidateValue(nil, json.RawMessage(`"value"`)); err == nil {
		t.Fatal("accepted a write")
	}
}
