package fieldtypes

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

func TestPrepareFormulaPreservesReferencesAcrossRename(t *testing.T) {
	tableID, selfID, priceID := uuid.New(), uuid.New(), uuid.New()
	self := FieldRef{ID: selfID, TableID: tableID, Name: "Total", Type: Formula}
	price := FieldRef{ID: priceID, TableID: tableID, Name: "Price", Type: Number, PhysicalName: "price"}
	raw, err := PrepareFormula(json.RawMessage(`{"formula":"{Price} + {Price} + 0.1"}`), self, []FieldRef{price})
	if err != nil {
		t.Fatal(err)
	}
	var o FormulaOptions
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	want := "{" + priceID.String() + "} + {" + priceID.String() + "} + 0.1"
	if o.Formula != want || len(o.FieldIDs) != 1 || o.FieldIDs[0] != priceID || o.ResultType != "number" {
		t.Fatalf("unexpected options: %+v", o)
	}
	price.Name, price.PhysicalName = "Cost", "cost"
	if err := RevalidateFormula(raw, self, []FieldRef{price}); err != nil {
		t.Fatal(err)
	}
	price.Type = Text
	if err := RevalidateFormula(raw, self, []FieldRef{price}); err == nil {
		t.Fatal("type change should be rejected")
	}
}

func TestPrepareFormulaRejectsInvalidAndCrossTableReferences(t *testing.T) {
	tableID := uuid.New()
	self := FieldRef{ID: uuid.New(), TableID: tableID, Name: "Total", Type: Formula}
	foreign := FieldRef{ID: uuid.New(), TableID: uuid.New(), Name: "Price", Type: Number, PhysicalName: "price"}
	for _, source := range []string{`{"formula":"{Price} + 1"}`, `{"formula":"1 +"}`} {
		if _, err := PrepareFormula(json.RawMessage(source), self, []FieldRef{foreign}); err == nil {
			t.Fatalf("accepted %s", source)
		}
	}
}

func TestPrepareChainedFormula(t *testing.T) {
	tableID := uuid.New()
	first := FieldRef{ID: uuid.New(), TableID: tableID, Name: "First", Type: Formula, Options: json.RawMessage(`{"resultType":"number"}`)}
	self := FieldRef{ID: uuid.New(), TableID: tableID, Name: "Second", Type: Formula}
	raw, err := PrepareFormula(json.RawMessage(`{"formula":"{First} * 2"}`), self, []FieldRef{first})
	if err != nil {
		t.Fatal(err)
	}
	var o FormulaOptions
	if err := json.Unmarshal(raw, &o); err != nil {
		t.Fatal(err)
	}
	if len(o.FieldIDs) != 1 || o.FieldIDs[0] != first.ID || o.ResultType != "number" {
		t.Fatalf("unexpected options: %+v", o)
	}
	first.Options = json.RawMessage(`{"resultType":"text"}`)
	if err := RevalidateFormula(raw, self, []FieldRef{first}); err == nil {
		t.Fatal("incompatible chained formula should be rejected")
	}
}
