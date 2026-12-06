package fieldtypes

import (
	"encoding/json"
	"slices"
	"strconv"
	"testing"
)

func TestLinkOptionsNameTheTableAndTheRules(t *testing.T) {
	// The defaults are the loosest link: many to many, and a delete clears the
	// reference instead of being refused.
	raw := options(t, Link, `{"targetTableId":"`+testTableID+`"}`)
	var got struct {
		TargetTableID  string `json:"targetTableId"`
		Relation       string `json:"relation"`
		DeleteBehavior string `json:"deleteBehavior"`
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.TargetTableID != testTableID || got.Relation != RelationManyToMany ||
		got.DeleteBehavior != DeleteClearReference {
		t.Fatalf("the default options are %s", raw)
	}

	// Every rule can be set, and validating twice changes nothing.
	explicit := options(t, Link, `{"targetTableId":"`+testTableID+
		`","relation":"oneToMany","deleteBehavior":"blockDelete"}`)
	again, err := newLinkType().ValidateOptions(explicit)
	if err != nil || string(again) != string(explicit) {
		t.Fatalf("the options are not stable: %s -> %s (%v)", explicit, again, err)
	}

	for _, bad := range []string{
		`{}`,
		`{"targetTableId":""}`,
		`{"targetTableId":"not-a-uuid"}`,
		`{"targetTableId":"00000000-0000-0000-0000-000000000000"}`,
		`{"targetTableId":"` + testTableID + `","relation":"oneToOne"}`,
		`{"targetTableId":"` + testTableID + `","deleteBehavior":"cascade"}`,
	} {
		typ, _ := registry.Get(Link)
		if _, err := typ.ValidateOptions(json.RawMessage(bad)); err == nil {
			t.Errorf("the options %s were accepted", bad)
		}
	}
}

func TestLinkValuesAreOrderedRecordIDs(t *testing.T) {
	opts := options(t, Link, `{"targetTableId":"`+testTableID+`"}`)
	first := "018f0000-0000-7000-8000-000000000001"
	second := "018f0000-0000-7000-8000-000000000002"

	// The order a client writes is the order it reads, and a lone id is a list
	// of one.
	if got := value(t, Link, opts, `["`+second+`","`+first+`"]`); got != `["`+second+`","`+first+`"]` {
		t.Errorf("the order changed: %s", got)
	}
	if got := value(t, Link, opts, `"`+first+`"`); got != `["`+first+`"]` {
		t.Errorf("a lone id became %s", got)
	}

	// Empty means empty, whatever shape it arrives in.
	for _, empty := range []string{`null`, `[]`, `["",""]`, `""`} {
		if got := value(t, Link, opts, empty); got != "null" {
			t.Errorf("%s is stored as %s, want null", empty, got)
		}
	}

	// A record cannot appear twice, and only ids are accepted.
	for _, bad := range []string{
		`["` + first + `","` + first + `"]`,
		`["nope"]`,
		`[42]`,
		`{"id":"` + first + `"}`,
	} {
		rejected(t, Link, opts, bad)
	}
}

func TestLinkValueCountIsBounded(t *testing.T) {
	opts := options(t, Link, `{"targetTableId":"`+testTableID+`"}`)
	ids := make([]string, 0, MaxLinksPerRecord+1)
	for i := 0; i <= MaxLinksPerRecord; i++ {
		ids = append(ids, "018f0000-0000-7000-8000-"+leftPad(i))
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		t.Fatal(err)
	}
	typ, _ := registry.Get(Link)
	if _, err := typ.ValidateValue(opts, raw); err == nil {
		t.Fatalf("%d links were accepted, want at most %d", len(ids), MaxLinksPerRecord)
	}
	// One fewer fits.
	raw, err = json.Marshal(ids[:MaxLinksPerRecord])
	if err != nil {
		t.Fatal(err)
	}
	if _, err := typ.ValidateValue(opts, raw); err != nil {
		t.Fatalf("%d links were refused: %v", MaxLinksPerRecord, err)
	}
}

func TestLinkTypeKeepsItsValuesElsewhere(t *testing.T) {
	typ, ok := registry.Get(Link)
	if !ok {
		t.Fatal("the link type is not registered")
	}
	if !typ.Virtual() || typ.ColumnDefinition(json.RawMessage(`{}`)) != "" {
		t.Fatal("a link must not own a column")
	}
	if typ.Sortable() || typ.ReadOnly() || typ.IsSystem() {
		t.Fatal("a link is writable, unsortable and not a system field")
	}
	want := []Operator{OpEq, OpNeq, OpIsEmpty, OpIsNotEmpty, OpDescendantOf, OpAncestorOf, OpWithinLinksOf}
	if got := typ.Operators(); !slices.Equal(got, want) {
		t.Fatalf("the link offers %v, want %v", got, want)
	}
	// A link never becomes a column value, whatever asks.
	canonical := json.RawMessage(`["018f0000-0000-7000-8000-000000000001"]`)
	if _, err := typ.Param(nil, canonical); err == nil {
		t.Fatal("a link value was turned into a column parameter")
	}
	decoded, err := typ.Decode(nil, nil)
	if err != nil || string(decoded) != "null" {
		t.Fatalf("Decode(nil) = %s, %v", decoded, err)
	}
}

// leftPad formats a small number as the last group of a uuid.

func leftPad(n int) string {
	digits := "000000000000"
	text := strconv.Itoa(n)
	if n == 0 {
		return digits
	}
	return digits[:len(digits)-len(text)] + text
}
