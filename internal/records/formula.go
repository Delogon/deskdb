package records

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/google/uuid"
)

// formulaResultType is the result type of a formula that a statement can
// compute, and empty for every other field, a derived formula included.
func formulaResultType(f tables.Field) string {
	if f.Type != fieldtypes.Formula || f.IsDerived() {
		return ""
	}
	var o fieldtypes.FormulaOptions
	_ = json.Unmarshal(f.Options, &o)
	return o.ResultType
}

// fieldExpression composes a field and its formula dependencies in the same
// parameter space as the surrounding statement.
func fieldExpression(b *sqlbuilder.Builder, t tables.Table, field tables.Field) (string, error) {
	expr, _, err := fieldProjection(b, t, field)
	return expr, err
}

// fieldProjection composes a field and its formula dependencies in the same
// parameter space as the surrounding statement, and returns two expressions:
// the value, and the failure.
//
// The failure is a text expression naming the evaluation error the value hit
// for a row, as "divisionByZero", and is NULL when it did not; it is
// formulas.NoFailure for a field that cannot fail on data. It shares the
// value's parameters and adds none.
//
// A formula that reads another formula inherits its failure. The compiler
// names a referenced formula by two synthetic columns, and both are put in
// place here: the referenced formula's value where the parent's value, a guard
// or a condition reads it, and its failure where the parent's failure reads
// it. A chained formula thereby reports a division by zero that happened
// fields away, and still reports nothing from a branch it did not choose.
func fieldProjection(b *sqlbuilder.Builder, t tables.Table, field tables.Field) (value, failure string, err error) {
	// A field the requester gets in a reduced form is read as that form: a
	// mask or a pseudonym, computed here and never in the server (M6-A20).
	if expr, ok := t.Access.ReducedSQL(field.ID, column(t, field.PhysicalName), b.Placeholder); ok {
		return expr, formulas.NoFailure, nil
	}
	if field.IsDerived() {
		// Whoever lets a person choose the field refuses it with a message
		// before; the page query leaves it out (dataFields).
		return "", "", fmt.Errorf("records: field %s is calculated from linked records and has no expression", field.ID)
	}
	return composeProjection(b, t, field)
}

// composeProjection is fieldProjection for any formula. The expressions of a
// derived one name the columns of fieldtypes.LinkedColumns for every lookup
// and rollup it reads, which the statement must provide (derived_formula.go).
func composeProjection(b *sqlbuilder.Builder, t tables.Table, field tables.Field) (value, failure string, err error) {
	// A formula marked "not personal data" reads a field the requester may not
	// see and shows only its result, so it composes against every field.
	t = t.Unrestricted()
	refs := make([]fieldtypes.FieldRef, 0, len(t.Fields))
	for _, f := range t.Fields {
		refs = append(refs, fieldtypes.FieldRef{ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type, Options: f.Options, PhysicalName: f.PhysicalName})
	}
	var expression func(tables.Field, map[uuid.UUID]bool) (string, string, error)
	expression = func(f tables.Field, visiting map[uuid.UUID]bool) (string, string, error) {
		if f.Type != fieldtypes.Formula {
			return column(t, f.PhysicalName), formulas.NoFailure, nil
		}
		if visiting[f.ID] {
			return "", "", fmt.Errorf("records: cyclic formula %s", f.ID)
		}
		visiting[f.ID] = true
		defer delete(visiting, f.ID)
		var opts fieldtypes.FormulaOptions
		if err := json.Unmarshal(f.Options, &opts); err != nil {
			return "", "", err
		}
		self := fieldtypes.FieldRef{ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type, Options: f.Options, PhysicalName: f.PhysicalName}
		compiled, err := fieldtypes.CompileFormula(opts.Formula, self, refs, b.Collation())
		if err != nil {
			return "", "", fmt.Errorf("records: compile formula %s: %w", f.Name, err)
		}
		expr := compiled.AppendExpr(b)
		failed := compiled.AppendFailure(b)
		for _, id := range compiled.FieldIDs {
			dep, ok := t.Field(id)
			if !ok {
				return "", "", fmt.Errorf("records: formula dependency %s missing", id)
			}
			if dep.Type != fieldtypes.Formula {
				continue
			}
			child, childFailure, err := expression(dep, visiting)
			if err != nil {
				return "", "", err
			}
			id := strings.ReplaceAll(id.String(), "-", "")
			// The value of the referenced formula goes everywhere its column
			// is read; its failure goes where the parent's failure does.
			expr = strings.ReplaceAll(expr, quoted("formula_"+id), child)
			failed = strings.ReplaceAll(failed, quoted("formula_"+id), child)
			failed = strings.ReplaceAll(failed, quoted("failure_"+id), childFailure)
		}
		return expr, failed, nil
	}
	return expression(field, map[uuid.UUID]bool{})
}

// quoted is a name as the compiler writes it into a statement.
func quoted(name string) string {
	return sqlbuilder.Ident(name)
}
