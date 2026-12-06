package fieldtypes

import "github.com/Delogon/deskdb/internal/formulas"

// FormulaKindOf is the type a field's values have inside a formula, or
// formulas.Invalid when a formula cannot use the field. It is the rule
// CompileFormula applies, for callers that need to know it up front, such as
// a prompt that lists the fields a formula may name.
func FormulaKindOf(f FieldRef) formulas.Type { return formulaKind(f) }
