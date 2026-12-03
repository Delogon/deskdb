package fieldtypes

import (
	"encoding/json"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// integerOptions is the option set of a whole-number field, as produced by
// ValidateOptions. The auto-number type reuses the number comparisons.
var integerOptions = json.RawMessage(`{"format":"integer","precision":0}`)

// autoNumberType gives each new record the next number. The database assigns
// it, so it stays unique however many clients write at once.
type autoNumberType struct{ base }

func newAutoNumberType() autoNumberType {
	t := autoNumberType{base: newBase(AutoNumber, true)}
	// An auto-number is never empty, so the empty operators simply never or
	// always match. They are listed because the shared filter supports them.
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (autoNumberType) ColumnDefinition(json.RawMessage) string {
	return "bigint GENERATED ALWAYS AS IDENTITY UNIQUE"
}

func (autoNumberType) ReadOnly() bool { return true }

func (autoNumberType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	return nil, invalid("This field is filled in automatically and cannot be set.")
}

func (autoNumberType) Param(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }

func (autoNumberType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	return numberType{}.Decode(nil, value)
}

func (autoNumberType) SortParam(_ json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(numberType{}, integerOptions, value)
}

func (autoNumberType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	return numberType{}.Filter(b, integerOptions, col, op, value)
}

// systemTimeType is a field backed by a column that every table already has:
// created_at or updated_at. It owns no column of its own; the table module
// stores which system column it shows.
type systemTimeType struct{ base }

func newSystemTimeType(id ID) systemTimeType {
	t := systemTimeType{base: newBase(id, true)}
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (systemTimeType) IsSystem() bool                          { return true }
func (systemTimeType) Virtual() bool                           { return true }
func (systemTimeType) ColumnDefinition(json.RawMessage) string { return "" }
func (systemTimeType) ReadOnly() bool                          { return true }

func (systemTimeType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return nullJSON, nil
	}
	return nil, invalid("This field is filled in automatically and cannot be set.")
}

func (systemTimeType) Param(json.RawMessage, json.RawMessage) (any, error) { return nil, nil }

func (systemTimeType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	return dateTimeType{}.Decode(nil, value)
}

func (systemTimeType) SortParam(_ json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(dateTimeType{}, nil, value)
}

func (systemTimeType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	return dateTimeType{}.Filter(b, nil, col, op, value)
}
