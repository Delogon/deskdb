package records

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
	"github.com/google/uuid"
)

func formulaResultType(f tables.Field) string {
	if f.Type != fieldtypes.Formula {
		return ""
	}
	var o fieldtypes.FormulaOptions
	_ = json.Unmarshal(f.Options, &o)
	return o.ResultType
}

// fieldExpression composes a field and its formula dependencies in the same
// parameter space as the surrounding statement.
func fieldExpression(b *sqlbuilder.Builder, t tables.Table, field tables.Field) (string, error) {
	refs := make([]fieldtypes.FieldRef, 0, len(t.Fields))
	for _, f := range t.Fields {
		refs = append(refs, fieldtypes.FieldRef{ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type, Options: f.Options, PhysicalName: f.PhysicalName})
	}
	var expression func(tables.Field, map[uuid.UUID]bool) (string, error)
	expression = func(f tables.Field, visiting map[uuid.UUID]bool) (string, error) {
		if f.Type != fieldtypes.Formula {
			return column(t, f.PhysicalName), nil
		}
		if visiting[f.ID] {
			return "", fmt.Errorf("records: cyclic formula %s", f.ID)
		}
		visiting[f.ID] = true
		defer delete(visiting, f.ID)
		var opts fieldtypes.FormulaOptions
		if err := json.Unmarshal(f.Options, &opts); err != nil {
			return "", err
		}
		self := fieldtypes.FieldRef{ID: f.ID, TableID: f.TableID, Name: f.Name, Type: f.Type, Options: f.Options, PhysicalName: f.PhysicalName}
		compiled, err := fieldtypes.CompileFormula(opts.Formula, self, refs)
		if err != nil {
			return "", fmt.Errorf("records: compile formula %s: %w", f.Name, err)
		}
		expr := compiled.AppendExpr(b)
		for _, id := range compiled.FieldIDs {
			dep, ok := t.Field(id)
			if !ok {
				return "", fmt.Errorf("records: formula dependency %s missing", id)
			}
			if dep.Type != fieldtypes.Formula {
				continue
			}
			child, err := expression(dep, visiting)
			if err != nil {
				return "", err
			}
			name := "formula_" + strings.ReplaceAll(id.String(), "-", "")
			expr = strings.ReplaceAll(expr, sqlbuilder.New().Ident(name).Text(), child)
		}
		return expr, nil
	}
	return expression(field, map[uuid.UUID]bool{})
}
