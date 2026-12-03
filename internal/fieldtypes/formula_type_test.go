package fieldtypes

import (
	"encoding/json"
	"testing"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

func TestFormulaResultBehavior(t *testing.T) {
	typ := newFormulaType()
	if !typ.ReadOnly() || !typ.Virtual() {
		t.Fatal("formula must be read-only and virtual")
	}
	if _, err := typ.ValidateValue(nil, json.RawMessage(`1`)); err == nil {
		t.Fatal("formula accepted a write")
	}
	boolean := json.RawMessage(`{"resultType":"boolean"}`)
	value, err := typ.Decode(boolean, nil)
	if err != nil || string(value) != "null" {
		t.Fatalf("boolean null = %s, %v", value, err)
	}
	b := sqlbuilder.New()
	if err := typ.Filter(b, boolean, `"value"`, OpIsEmpty, nil); err != nil {
		t.Fatal(err)
	}
	sql, _ := b.Build()
	if sql != `("value" IS NULL)` {
		t.Fatalf("boolean empty predicate = %s", sql)
	}
	numeric := json.RawMessage(`{"resultType":"number"}`)
	p, err := typ.SortParam(numeric, json.RawMessage(`123456789012345678.123456789012`))
	if err != nil || p != "123456789012345678.123456789012" {
		t.Fatalf("numeric cursor = %v, %v", p, err)
	}
}
