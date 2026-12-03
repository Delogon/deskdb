package fieldtypes

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/google/uuid"
)

// FormulaOptions stores a canonical formula with references rewritten to field
// IDs. This makes the definition independent of later field renames.
type FormulaOptions struct {
	Formula    string      `json:"formula"`
	FieldIDs   []uuid.UUID `json:"fieldIds"`
	ResultType string      `json:"resultType"`
}

// CompileFormula resolves references only within self's table. Formula
// references use a synthetic column name; query composition must replace those
// references with the referenced formula's expression before executing SQL.
func CompileFormula(source string, self FieldRef, fields []FieldRef) (*formulas.Compiled, error) {
	resolver := formulas.ResolverFunc(func(ref string) (formulas.Field, bool) {
		for _, f := range append([]FieldRef{self}, fields...) {
			if f.TableID != self.TableID || !(strings.EqualFold(f.Name, ref) || f.ID.String() == ref) {
				continue
			}
			kind := formulaKind(f)
			col := f.PhysicalName
			if f.Type == Formula {
				col = "formula_" + strings.ReplaceAll(f.ID.String(), "-", "")
			}
			return formulas.Field{ID: f.ID, Name: f.Name, Kind: kind, Column: col}, true
		}
		return formulas.Field{}, false
	})
	return formulas.Compile(source, resolver)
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
	c, err := CompileFormula(o.Formula, self, fields)
	if err != nil {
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
	c, err := CompileFormula(o.Formula, self, fields)
	if err != nil {
		return kernel.Invalid(err.Error())
	}
	if c.Type.String() != o.ResultType {
		return kernel.Invalid(fmt.Sprintf("The formula result type would change from %s to %s.", o.ResultType, c.Type.String()))
	}
	return nil
}
