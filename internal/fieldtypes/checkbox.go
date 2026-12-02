package fieldtypes

import (
	"encoding/json"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
)

// checkboxType is a yes/no field. An unticked box is stored as FALSE, never as
// NULL, so that sorting and counting never have to deal with an unknown.
type checkboxType struct{ base }

func newCheckboxType() checkboxType {
	t := checkboxType{base: newBase(Checkbox, true)}
	t.operators = []Operator{OpEq, OpNeq, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (checkboxType) ColumnDefinition(json.RawMessage) string {
	return "boolean NOT NULL DEFAULT FALSE"
}

func (checkboxType) ValidateValue(_ json.RawMessage, value json.RawMessage) (json.RawMessage, error) {
	if IsNull(value) {
		return json.RawMessage("false"), nil
	}
	switch string(value) {
	case "true":
		return json.RawMessage("true"), nil
	case "false":
		return json.RawMessage("false"), nil
	default:
		return nil, invalid("Tick or clear the checkbox.")
	}
}

func (checkboxType) Param(_ json.RawMessage, value json.RawMessage) (any, error) {
	return string(value) == "true", nil
}

func (checkboxType) Decode(_ json.RawMessage, value any) (json.RawMessage, error) {
	// A row written before the column existed has NULL there. It means "off".
	if value == nil {
		return json.RawMessage("false"), nil
	}
	b, ok := value.(bool)
	if !ok {
		return nil, errUnexpected("boolean", value)
	}
	if b {
		return json.RawMessage("true"), nil
	}
	return json.RawMessage("false"), nil
}

func (t checkboxType) SortParam(options json.RawMessage, value json.RawMessage) (any, error) {
	return defaultSortParam(t, options, value)
}

func (checkboxType) Filter(b *sqlbuilder.Builder, _ json.RawMessage, col string, op Operator, value json.RawMessage) error {
	switch op {
	case OpIsEmpty:
		b.SQL("(").SQL(col).SQL(" IS NOT TRUE)")
	case OpIsNotEmpty:
		b.SQL("(").SQL(col).SQL(" IS TRUE)")
	case OpEq, OpNeq:
		wanted := string(value) == "true"
		if op == OpNeq {
			wanted = !wanted
		}
		b.SQL("(").SQL(col).SQL(" = ").Param(wanted).SQL(")")
	default:
		return errUnsupported(op)
	}
	return nil
}
