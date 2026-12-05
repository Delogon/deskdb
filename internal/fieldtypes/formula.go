package fieldtypes

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/google/uuid"
)

type formulaType struct{ base }

func newFormulaType() formulaType {
	t := formulaType{base: newBase(Formula, true)}
	t.operators = []Operator{OpEq, OpNeq, OpGt, OpGte, OpLt, OpLte, OpContains, OpNotContains, OpIsEmpty, OpIsNotEmpty}
	return t
}

func (formulaType) Virtual() bool                           { return true }
func (formulaType) ReadOnly() bool                          { return true }
func (formulaType) ColumnDefinition(json.RawMessage) string { return "" }
func (formulaType) ValidateOptions(raw json.RawMessage) (json.RawMessage, error) {
	var o FormulaOptions
	if err := decodeOptions(raw, &o); err != nil {
		return nil, err
	}
	return json.Marshal(o)
}
func (formulaType) Prepare(raw json.RawMessage, self FieldRef, fields []FieldRef) (json.RawMessage, error) {
	return PrepareFormula(raw, self, fields)
}
func (formulaType) Dependencies(raw json.RawMessage) (Dependencies, error) {
	var o FormulaOptions
	if err := json.Unmarshal(raw, &o); err != nil {
		return Dependencies{}, err
	}
	return Dependencies{Fields: o.FieldIDs}, nil
}
func (formulaType) Revalidate(raw json.RawMessage, self FieldRef, _ uuid.UUID, fields []FieldRef) error {
	return RevalidateFormula(raw, self, fields)
}
func (formulaType) ValidateValue(_ json.RawMessage, _ json.RawMessage) (json.RawMessage, error) {
	return nil, invalid("This field is calculated and cannot be set.")
}
func (formulaType) Param(json.RawMessage, json.RawMessage) (any, error) {
	return nil, invalid("This field is calculated and cannot be set.")
}

func formulaResult(raw json.RawMessage) (Type, json.RawMessage) {
	var o FormulaOptions
	_ = json.Unmarshal(raw, &o)
	switch o.ResultType {
	case "number":
		return newNumberType(), json.RawMessage(`{"format":"decimal","precision":10}`)
	case "boolean":
		return newCheckboxType(), nil
	case "date":
		return newDateType(), nil
	case "date and time":
		return newDateTimeType(), nil
	default:
		return textType{newBase(Text, true), textKindPlain}, nil
	}
}

// FormulaOperators reports the operators supported by the inferred result.
func FormulaOperators(raw json.RawMessage) []Operator {
	t, _ := formulaResult(raw)
	return t.Operators()
}
func (formulaType) Decode(raw json.RawMessage, value any) (json.RawMessage, error) {
	if value == nil {
		return nullJSON, nil
	}
	t, opts := formulaResult(raw)
	return t.Decode(opts, value)
}
func (formulaType) SortParam(raw, value json.RawMessage) (any, error) {
	t, opts := formulaResult(raw)
	if t.ID() == Number {
		if _, ok := parseJSONNumber(value); !ok {
			return nil, invalid("The cursor must contain a number.")
		}
		return t.Param(opts, value)
	}
	return t.SortParam(opts, value)
}
func (formulaType) Filter(b *sqlbuilder.Builder, raw json.RawMessage, col string, op Operator, value json.RawMessage) error {
	t, opts := formulaResult(raw)
	if t.ID() == Checkbox {
		switch op {
		case OpIsEmpty:
			b.SQL("(").SQL(col).SQL(" IS NULL)")
		case OpIsNotEmpty:
			b.SQL("(").SQL(col).SQL(" IS NOT NULL)")
		case OpEq, OpNeq:
			if string(value) != "true" && string(value) != "false" {
				return invalid("The filter value must be true or false.")
			}
			b.SQL("(").SQL(col)
			if op == OpNeq {
				b.SQL(" IS DISTINCT FROM ")
			} else {
				b.SQL(" = ")
			}
			b.Param(string(value) == "true").SQL(")")
		default:
			return errUnsupported(op)
		}
		return nil
	}
	return t.Filter(b, opts, col, op, value)
}

// FormulaOptions stores a canonical formula with references rewritten to field
// IDs. This makes the definition independent of later field renames.
type FormulaOptions struct {
	Formula    string      `json:"formula"`
	FieldIDs   []uuid.UUID `json:"fieldIds"`
	ResultType string      `json:"resultType"`
}

// CompileFormula resolves references only within self's table. Formula
// references use a synthetic column name; query composition must replace those
// references with the referenced formula's expression before executing SQL. A
// reference to a formula also gets a synthetic failure column, for the
// referenced formula's failure expression. collation, when not empty, is the
// collation that text comparisons with <, <=, > and >= use (see
// formulas.Options).
func CompileFormula(source string, self FieldRef, fields []FieldRef, collation string) (*formulas.Compiled, error) {
	resolver := formulas.ResolverFunc(func(ref string) (formulas.Field, bool) {
		for _, f := range append([]FieldRef{self}, fields...) {
			if f.TableID != self.TableID || (!strings.EqualFold(f.Name, ref) && f.ID.String() != ref) {
				continue
			}
			kind := formulaKind(f)
			col := f.PhysicalName
			failure := ""
			if f.Type == Formula {
				id := strings.ReplaceAll(f.ID.String(), "-", "")
				col = "formula_" + id
				failure = "failure_" + id
			}
			return formulas.Field{ID: f.ID, Name: f.Name, Kind: kind, Column: col, FailureColumn: failure}, true
		}
		return formulas.Field{}, false
	})
	return formulas.CompileWith(source, resolver, formulas.Options{TextCollation: collation})
}

func formulaKind(f FieldRef) formulas.Type {
	switch f.Type {
	case Text, LongText, URL, Email, Phone:
		return formulas.Text
	case Number, Rating, AutoNumber:
		return formulas.Number
	case Checkbox:
		return formulas.Boolean
	case Date:
		return formulas.Date
	case DateTime, CreatedTime, LastModifiedTime:
		return formulas.DateTime
	case Formula:
		var o FormulaOptions
		if json.Unmarshal(f.Options, &o) == nil {
			switch o.ResultType {
			case "text":
				return formulas.Text
			case "number":
				return formulas.Number
			case "boolean":
				return formulas.Boolean
			case "date":
				return formulas.Date
			case "date and time":
				return formulas.DateTime
			}
		}
	}
	return formulas.Invalid
}

// PrepareFormula compiles and canonicalizes a definition. Only the compiler's
// own field IDs are persisted; clients cannot supply dependency metadata.
func PrepareFormula(raw json.RawMessage, self FieldRef, fields []FieldRef) (json.RawMessage, error) {
	var o FormulaOptions
	if err := decodeOptions(raw, &o); err != nil {
		return nil, err
	}
	c, err := CompileFormula(o.Formula, self, fields, "")
	if err != nil {
		if diagnostics, ok := err.(*formulas.Error); ok {
			return nil, kernel.Invalid("formula " + strings.Join(diagnostics.Messages(), "; "))
		}
		return nil, kernel.Invalid(err.Error())
	}
	source := o.Formula
	for i := len(c.References) - 1; i >= 0; i-- {
		ref := c.References[i]
		source = source[:ref.Start.Offset] + "{" + ref.ID.String() + "}" + source[ref.End.Offset:]
	}
	return json.Marshal(FormulaOptions{Formula: source, FieldIDs: c.FieldIDs, ResultType: c.Type.String()})
}

// RevalidateFormula verifies that a dependent retains its original result type.
func RevalidateFormula(raw json.RawMessage, self FieldRef, fields []FieldRef) error {
	var o FormulaOptions
	if err := json.Unmarshal(raw, &o); err != nil {
		return kernel.Invalid("The formula options are not valid.")
	}
	c, err := CompileFormula(o.Formula, self, fields, "")
	if err != nil {
		return kernel.Invalid(err.Error())
	}
	if c.Type.String() != o.ResultType {
		return kernel.Invalid(fmt.Sprintf("The formula result type would change from %s to %s.", o.ResultType, c.Type.String()))
	}
	return nil
}
