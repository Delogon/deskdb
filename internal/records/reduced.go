package records

import (
	"encoding/json"
	"fmt"

	"github.com/google/uuid"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/secrets"
	"github.com/Delogon/deskdb/internal/tables"
)

// Reduced forms of personal data in the record queries (M6-A20). What a
// requester gets of a field, and in which form, is decided by tables.Access;
// this file is how the queries read it: a masked or pseudonym field is read
// through the SQL that tables.Access.ReducedSQL gives (so filters, groups and
// summaries see the same value as the grid), and what people may do with it
// is limited to what the forms allow:
//
//   - masked: is empty, is not empty, count, filled and empty summaries;
//   - pseudonym: those, plus "equals this code", "is not this code", grouping
//     by the code and counting distinct codes.
//
// Sorting and searching are refused in records.go, next to the code that
// would otherwise run them.

// decodeValue turns a scanned value of a field into canonical JSON, in the
// reduced form when the requester gets one.
func (s *Service) decodeValue(t tables.Table, f tables.Field, v any) (json.RawMessage, error) {
	switch t.Access.Handling(f.ID) {
	case "":
		return s.mustType(f.Type).Decode(f.Options, v)
	case tables.HandlingMasked:
		if v == nil {
			return json.RawMessage("null"), nil
		}
		return json.RawMessage(`{"masked":true}`), nil
	default:
		if text, ok := v.(string); ok && text != "" {
			return json.Marshal(text)
		}
		return json.RawMessage("null"), nil
	}
}

// reducedPredicate compiles a condition on a field the requester gets in a
// reduced form.
func reducedPredicate(b *sqlbuilder.Builder, t tables.Table, field tables.Field, handling string, op fieldtypes.Operator, value any) (string, error) {
	expr, ok := t.Access.ReducedSQL(field.ID, column(t, field.PhysicalName), b.Placeholder)
	if !ok {
		return "", kernel.Invalid("A condition names a field that the table does not have.")
	}
	switch op {
	case fieldtypes.OpIsEmpty:
		return expr + " IS NULL", nil
	case fieldtypes.OpIsNotEmpty:
		return expr + " IS NOT NULL", nil
	case fieldtypes.OpEq, fieldtypes.OpNeq:
		if handling != tables.HandlingPseudonym {
			break
		}
		code, ok := value.(string)
		if !ok || !secrets.IsCode(code) {
			return "", kernel.Invalid(fmt.Sprintf("Compare the field %q with a code as it shows, such as P-0123456789.", field.Name))
		}
		if op == fieldtypes.OpEq {
			return expr + " = " + b.Placeholder(code), nil
		}
		return expr + " IS DISTINCT FROM " + b.Placeholder(code), nil
	}
	if handling == tables.HandlingMasked {
		return "", kernel.Invalid(fmt.Sprintf("The field %q is masked: it can only be tested for \"is empty\" and \"is not empty\".", field.Name))
	}
	return "", kernel.Invalid(fmt.Sprintf("The field %q holds pseudonyms: it can be compared with a code, tested for \"is empty\" and \"is not empty\", and grouped.", field.Name))
}

// reducedSummary refuses the summaries a reduced form does not allow.
func reducedSummary(t tables.Table, f tables.Field, op string) error {
	switch t.Access.Handling(f.ID) {
	case "":
		return nil
	case tables.HandlingPseudonym:
		if op == "unique" {
			return nil
		}
		fallthrough
	default:
		switch op {
		case "count", "empty", "filled":
			return nil
		}
	}
	return kernel.Invalid(fmt.Sprintf("The field %q holds personal data in a reduced form: it can be counted, but not summed, averaged or ranked.", f.Name))
}

// filterFieldIDs lists the fields a filter names.
func filterFieldIDs(f *api.Filter) []uuid.UUID {
	if f == nil {
		return nil
	}
	var out []uuid.UUID
	if f.FieldID != nil {
		out = append(out, *f.FieldID)
	}
	for i := range f.Args {
		out = append(out, filterFieldIDs(&f.Args[i])...)
	}
	return out
}
