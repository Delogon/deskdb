package fieldtypes

import (
	"encoding/json"
	"github.com/google/uuid"
	"testing"
)

func TestRollupCompatibilityAndRevalidation(t *testing.T) {
	owner, linked := uuid.New(), uuid.New()
	link, target := uuid.New(), uuid.New()
	opts, _ := json.Marshal(map[string]any{"targetTableId": linked})
	fields := []FieldRef{{ID: link, TableID: owner, Type: Link, Options: opts}, {ID: target, TableID: linked, Type: Number, Options: json.RawMessage(`{"format":"decimal","precision":2}`)}}
	self := FieldRef{ID: uuid.New(), TableID: owner}
	typ := newRollupType()
	raw, _ := json.Marshal(RollupOptions{LinkFieldID: link, TargetFieldID: target, Mode: "sum"})
	validated, err := typ.ValidateOptions(raw)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := typ.Prepare(validated, self, fields)
	if err != nil {
		t.Fatal(err)
	}
	if err := typ.Revalidate(prepared, self, target, fields); err != nil {
		t.Fatal(err)
	}
	fields[1].Type = Text
	if _, err := typ.Prepare(validated, self, fields); err == nil {
		t.Fatal("accepted text sum")
	}
	if err := typ.Revalidate(prepared, self, target, fields); err == nil {
		t.Fatal("accepted changed target")
	}
}
