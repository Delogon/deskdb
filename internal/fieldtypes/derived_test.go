package fieldtypes

import (
	"encoding/json"
	"testing"

	"github.com/google/uuid"
)

// An order line reads the price of its product through a link.
func orderLineFields(t *testing.T) (self FieldRef, fields []FieldRef, price uuid.UUID) {
	t.Helper()
	lines, products := uuid.New(), uuid.New()
	link := FieldRef{ID: uuid.New(), TableID: lines, Name: "Product", Type: Link, Options: json.RawMessage(`{"targetTableId":"` + products.String() + `"}`)}
	source := FieldRef{ID: uuid.New(), TableID: products, Name: "Price", Type: Number, PhysicalName: "f_price"}
	quantity := FieldRef{ID: uuid.New(), TableID: lines, Name: "Quantity", Type: Number, PhysicalName: "f_quantity"}
	lookup := FieldRef{ID: uuid.New(), TableID: lines, Name: "Unit price", Type: Lookup, Options: mustOptions(t, LookupOptions{
		LinkFieldID: link.ID, TargetFieldID: source.ID, Mode: "first", TargetType: Number,
	})}
	return FieldRef{ID: uuid.New(), TableID: lines, Name: "Amount", Type: Formula}, []FieldRef{link, source, quantity, lookup}, lookup.ID
}

func mustOptions(t *testing.T, v any) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func prepareFormula(t *testing.T, source string, self FieldRef, fields []FieldRef) json.RawMessage {
	t.Helper()
	typ := newFormulaType()
	raw, err := typ.ValidateOptions(mustOptions(t, map[string]any{"formula": source, "derived": true}))
	if err != nil {
		t.Fatal(err)
	}
	out, err := typ.Prepare(raw, self, fields)
	if err != nil {
		t.Fatalf("%s: %v", source, err)
	}
	return out
}

func TestAFormulaIsDerivedWhenItReadsLinkedRecords(t *testing.T) {
	self, fields, _ := orderLineFields(t)
	typ := newFormulaType()

	// The client's word does not count, only what the formula reads.
	plain := prepareFormula(t, "{Quantity} * 2", self, fields)
	if IsDerived(Formula, plain) || !SortableWith(typ, plain) || len(OperatorsOf(typ, plain)) == 0 {
		t.Errorf("a plain formula: %s", plain)
	}
	amount := prepareFormula(t, "{Quantity} * {Unit price}", self, fields)
	if !IsDerived(Formula, amount) || SortableWith(typ, amount) || OperatorsOf(typ, amount) != nil {
		t.Errorf("a formula over a lookup: %s", amount)
	}
	self.Options = amount
	reader := FieldRef{ID: uuid.New(), TableID: self.TableID, Name: "Double", Type: Formula}
	if double := prepareFormula(t, "{Amount} * 2", reader, append(fields, self)); !IsDerived(Formula, double) {
		t.Errorf("a formula over a derived formula: %s", double)
	}

	// A plain formula does not become a derived one by itself.
	if err := RevalidateFormula(plain, self, fields); err != nil {
		t.Errorf("the plain formula no longer computes: %v", err)
	}
	double := prepareFormula(t, "{Total} * 2", reader, append(fields, FieldRef{ID: self.ID, TableID: self.TableID, Name: "Total", Type: Formula, Options: plain}))
	if err := RevalidateFormula(double, reader, append(fields, self)); err == nil {
		t.Error("a plain formula was turned into a derived one")
	}
}

func TestTheKindOfALinkedValue(t *testing.T) {
	text, date, choice := mustOptions(t, struct{}{}), mustOptions(t, struct{}{}), mustOptions(t, struct{}{})
	for _, c := range []struct {
		typ, target ID
		options     json.RawMessage
		mode, want  string
	}{
		{Lookup, Date, date, "first", "date"},
		{Lookup, Date, date, "last", "date"},
		{Lookup, Date, date, "count", "number"},
		{Lookup, Date, date, "join", "text"},
		{Lookup, Text, text, "first", "text"},
		{Lookup, SingleSelect, choice, "first", ""},
		{Lookup, SingleSelect, choice, "join", ""},
		{Lookup, SingleSelect, choice, "count", "number"},
		{Lookup, Link, choice, "first", ""},
		{Rollup, Number, text, "sum", "number"},
		{Rollup, Checkbox, text, "any", "boolean"},
		{Rollup, Text, text, "concat", "text"},
		{Rollup, SingleSelect, text, "uniqueCount", "number"},
	} {
		kind := FormulaKindOf(FieldRef{Type: c.typ, Options: mustOptions(t, LookupOptions{Mode: c.mode, TargetType: c.target, TargetOptions: c.options})})
		got := kind.String()
		if c.want == "" {
			if FormulaKindOf(FieldRef{Type: Link}) != kind {
				t.Errorf("%s %s of %s = %s, want unusable", c.typ, c.mode, c.target, got)
			}
		} else if got != c.want {
			t.Errorf("%s %s of %s = %s, want %s", c.typ, c.mode, c.target, got, c.want)
		}
	}
}

func TestARollupReadsAFormulaByItsResult(t *testing.T) {
	line, fields, _ := orderLineFields(t)
	line.Options = prepareFormula(t, "{Quantity} * {Unit price}", line, fields)
	orders := uuid.New()
	link := FieldRef{ID: uuid.New(), TableID: orders, Type: Link, Options: mustOptions(t, map[string]any{"targetTableId": line.TableID})}
	self := FieldRef{ID: uuid.New(), TableID: orders, Type: Rollup}
	typ := newRollupType()
	raw := mustOptions(t, LookupOptions{LinkFieldID: link.ID, TargetFieldID: line.ID, Mode: "sum"})
	total, err := typ.Prepare(raw, self, []FieldRef{link, line})
	if err != nil {
		t.Fatalf("the sum of a numeric formula: %v", err)
	}
	// The formula may be rewritten, as long as it stays a number.
	line.Options = prepareFormula(t, "{Unit price}", line, fields)
	if err := typ.Revalidate(total, self, line.ID, []FieldRef{link, line}); err != nil {
		t.Errorf("a rewritten formula: %v", err)
	}
	line.Options = prepareFormula(t, "T({Unit price})", line, fields)
	if err := typ.Revalidate(total, self, line.ID, []FieldRef{link, line}); err == nil {
		t.Error("the sum accepts a formula that became text")
	}
}
