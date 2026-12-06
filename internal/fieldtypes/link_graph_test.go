package fieldtypes

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestGraphOperatorsAreParsedAndOfferedByLinksOnly(t *testing.T) {
	for _, name := range []string{"descendant_of", "ancestor_of", "within_links_of"} {
		op, err := ParseOperator(name)
		if err != nil || string(op) != name || !IsGraphOperator(op) {
			t.Errorf("%s: %q, %v", name, op, err)
		}
	}
	if _, err := ParseOperator("below"); err == nil {
		t.Error("an unknown operator was accepted")
	}
	r := NewRegistry()
	for _, typ := range r.All() {
		id := typ.ID()
		offers := false
		for _, op := range typ.Operators() {
			offers = offers || IsGraphOperator(op)
		}
		if offers != (id == Link) {
			t.Errorf("%s offers the graph operators: %v", id, offers)
		}
	}
}

func TestHierarchyLinkHoldsAtMostOneRecord(t *testing.T) {
	typ := newLinkType()
	target := uuid.New().String()
	plain, err := typ.ValidateOptions(json.RawMessage(`{"targetTableId":"` + target + `"}`))
	if err != nil || IsHierarchy(plain) {
		t.Fatalf("plain options: %s, %v", plain, err)
	}
	options, err := typ.ValidateOptions(json.RawMessage(`{"targetTableId":"` + target + `","hierarchy":true}`))
	if err != nil || !IsHierarchy(options) {
		t.Fatalf("hierarchy options: %s, %v", options, err)
	}
	a, b := uuid.New().String(), uuid.New().String()
	if _, err := typ.ValidateValue(options, json.RawMessage(`["`+a+`"]`)); err != nil {
		t.Errorf("one parent: %v", err)
	}
	if _, err := typ.ValidateValue(options, json.RawMessage(`["`+a+`","`+b+`"]`)); err == nil || !strings.Contains(err.Error(), "one record at most") {
		t.Errorf("two parents: %v", err)
	}
	if _, err := typ.ValidateValue(plain, json.RawMessage(`["`+a+`","`+b+`"]`)); err != nil {
		t.Errorf("two links without the option: %v", err)
	}
}

func TestGraphValue(t *testing.T) {
	id := uuid.New()
	for _, c := range []struct {
		raw   string
		depth int
		bad   bool
	}{
		{`"` + id.String() + `"`, 0, false},
		{`{"record":"` + id.String() + `","depth":3}`, 3, false},
		{`{"record":"` + id.String() + `"}`, 0, false},
		{`{"record":"` + id.String() + `","depth":-1}`, 0, true},
		{`"nope"`, 0, true},
		{`null`, 0, true},
		{`12`, 0, true},
	} {
		got, depth, err := GraphValue(json.RawMessage(c.raw))
		if c.bad != (err != nil) || (!c.bad && (got != id || depth != c.depth)) {
			t.Errorf("%s: %v %d %v", c.raw, got, depth, err)
		}
	}
}
