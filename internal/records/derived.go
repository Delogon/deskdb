package records

import (
	"context"
	"encoding/json"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/tables"
)

// attachDerived projects values through links. Loading only the requested
// target derived field allows chains across tables without recursively reading
// unrelated lookups; the dependency graph prevents cycles. The formulas that
// read a lookup or a rollup are evaluated last (derived_formula.go), so a
// lookup of such a formula, a rollup over it and a formula over that rollup
// work through the same path.
//
// A failure travels with the value it left blank: a lookup or a rollup whose
// result is blank because a linked record's value failed reports that
// failure, and one that kept a value despite it, as a count or a join does,
// reports nothing.
func (s *Service) attachDerived(ctx context.Context, q db.Querier, t tables.Table, records []api.Record, wanted uuid.UUID) error {
	if len(records) == 0 {
		return nil
	}
	if wanted == uuid.Nil {
		if err := s.attachReferences(ctx, q, t, records); err != nil { // M7-D07
			return err
		}
	}
	formulas := derivedFormulas(t, wanted)
	var linked []tables.Field
	if wanted == uuid.Nil {
		linked = linkedFields(t)
	} else if field, ok := t.Field(wanted); ok && len(formulas) > 0 {
		// Only what the wanted formula reads, as far as the requester sees it.
		inputs, err := linkedInputs(t.Unrestricted(), formulas)
		if err != nil {
			return err
		}
		for _, input := range inputs {
			if _, visible := t.Field(input.ID); visible {
				linked = append(linked, input)
			}
		}
	} else if ok && field.IsDerived() {
		linked = []tables.Field{field}
	}
	if err := s.attachLinked(ctx, q, t, records, linked); err != nil {
		return err
	}
	return s.attachDerivedFormulas(ctx, q, t, records, formulas)
}

// linkedFields lists the lookups and rollups of a table.
func linkedFields(t tables.Table) []tables.Field {
	var out []tables.Field
	for _, f := range t.Fields {
		if f.Type == fieldtypes.Lookup || f.Type == fieldtypes.Rollup {
			out = append(out, f)
		}
	}
	return out
}

// attachLinked reads the linked records of the records and puts the values of
// the given lookups and rollups of the table into them.
func (s *Service) attachLinked(ctx context.Context, q db.Querier, t tables.Table, records []api.Record, fields []tables.Field) error {
	for _, field := range fields {
		var cfg fieldtypes.LookupOptions
		if err := json.Unmarshal(field.Options, &cfg); err != nil {
			return err
		}
		projected, err := s.projectLinkedValues(ctx, q, t, records, cfg.LinkFieldID, cfg.TargetFieldID)
		if err != nil {
			return err
		}
		for i := range records {
			record := &records[i]
			values := projected[record.ID]
			var result any
			if field.Type == fieldtypes.Rollup {
				result, err = reduceRollup(cfg.Mode, plainValues(values))
				if err != nil {
					return err
				}
			} else {
				switch cfg.Mode {
				case "count":
					result = len(values)
				case "first":
					if len(values) > 0 {
						result = values[0].value
					}
				case "last":
					if len(values) > 0 {
						result = values[len(values)-1].value
					}
				case "join":
					parts := make([]string, 0, len(values))
					for _, value := range values {
						if value.value == nil {
							continue
						}
						if str, ok := value.value.(string); ok {
							parts = append(parts, str)
						} else {
							raw, err := json.Marshal(value.value)
							if err != nil {
								return err
							}
							parts = append(parts, string(raw))
						}
					}
					if len(parts) > 0 {
						result = strings.Join(parts, ", ")
					}
				}
			}
			if result != nil {
				record.Values[field.ID.String()] = result
				continue
			}
			var failure *api.EvaluationError
			switch {
			case field.Type == fieldtypes.Rollup || cfg.Mode == "join":
				failure = firstFailure(values)
			case cfg.Mode == "first" && len(values) > 0:
				failure = values[0].failure
			case cfg.Mode == "last" && len(values) > 0:
				failure = values[len(values)-1].failure
			}
			if failure != nil {
				setFailure(record, field.ID, failure.Code)
			}
		}
	}
	return nil
}

// linkedValue is one linked record's value of a target field, with the
// failure that left it blank when one did.
type linkedValue struct {
	value   any
	failure *api.EvaluationError
}

// plainValues lists the values of linked values, for a rollup.
func plainValues(values []linkedValue) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value.value
	}
	return out
}

// firstFailure is the first failure among linked values, in link order.
func firstFailure(values []linkedValue) *api.EvaluationError {
	for _, value := range values {
		if value.failure != nil {
			return value.failure
		}
	}
	return nil
}

// projectLinkedValues is the shared derived-field read seam: it supplies each
// source record's ordered target values, preserving nulls for the reducer,
// each with the failure that left it blank.
// SQL reads and normal type decoders are shared with ordinary record reads.
func (s *Service) projectLinkedValues(ctx context.Context, q db.Querier, t tables.Table, records []api.Record, linkID, targetFieldID uuid.UUID) (map[uuid.UUID][]linkedValue, error) {
	link, ok := t.Field(linkID)
	if !ok {
		return nil, fmt.Errorf("records: derived field link is missing")
	}
	linkCfg, err := tables.LinkConfig(link)
	if err != nil {
		return nil, err
	}
	tx, ok := q.(pgx.Tx)
	if !ok {
		return nil, fmt.Errorf("records: derived projection requires a transaction")
	}
	target, err := s.tables.LoadWithSchemaLock(ctx, tx, linkCfg.TargetTableID)
	if err != nil {
		return nil, err
	}
	var ids []uuid.UUID
	seen := make(map[uuid.UUID]bool)
	for _, record := range records {
		for _, id := range recordLinkIDs(record, linkID) {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	linked, err := s.loadDerived(ctx, q, target, ids, targetFieldID)
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]api.Record, len(linked))
	for _, record := range linked {
		byID[record.ID] = record
	}
	result := make(map[uuid.UUID][]linkedValue, len(records))
	for _, record := range records {
		for _, id := range recordLinkIDs(record, linkID) {
			if row, ok := byID[id]; ok {
				value := linkedValue{value: row.Values[targetFieldID.String()]}
				if failure, failed := row.Errors[targetFieldID.String()]; failed && value.value == nil {
					f := failure
					value.failure = &f
				}
				result[record.ID] = append(result[record.ID], value)
			}
		}
	}
	return result, nil
}

func recordLinkIDs(record api.Record, fieldID uuid.UUID) []uuid.UUID {
	var ids []uuid.UUID
	if values, ok := record.Values[fieldID.String()].([]string); ok {
		for _, value := range values {
			if id, err := uuid.Parse(value); err == nil {
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// reduceRollup skips nulls except count, which counts linked records. Decimal
// averages are rounded half away from zero to ten fractional places; other
// numeric reductions retain every fractional digit present in their inputs.
func reduceRollup(mode string, values []any) (any, error) {
	if mode == "count" {
		return len(values), nil
	}
	var parts []string
	seen := map[string]bool{}
	var total, extreme *big.Rat
	scale, n := 0, 0
	var boolean bool
	for _, value := range values {
		if value == nil {
			continue
		}
		n++
		switch mode {
		case "concat":
			if v, ok := value.(string); ok {
				parts = append(parts, v)
			} else {
				raw, err := json.Marshal(value)
				if err != nil {
					return nil, err
				}
				parts = append(parts, string(raw))
			}
		case "uniqueCount":
			raw, err := json.Marshal(value)
			if err != nil {
				return nil, err
			}
			key := string(raw)
			if v, ok := value.(json.Number); ok {
				if r, ok := new(big.Rat).SetString(v.String()); ok {
					key = "number:" + r.RatString()
				}
			}
			seen[key] = true
		case "all", "any":
			v, ok := value.(bool)
			if !ok {
				return nil, fmt.Errorf("records: rollup expected boolean, got %T", value)
			}
			if n == 1 {
				boolean = v
			} else if mode == "all" {
				boolean = boolean && v
			} else {
				boolean = boolean || v
			}
		case "sum", "average", "min", "max":
			number, ok := value.(json.Number)
			if i, isInt := value.(int); isInt {
				number, ok = json.Number(strconv.Itoa(i)), true
			}
			if !ok {
				return nil, fmt.Errorf("records: rollup expected number, got %T", value)
			}
			r, ok := new(big.Rat).SetString(number.String())
			if !ok {
				return nil, fmt.Errorf("records: invalid rollup number %s", number)
			}
			if dot := strings.IndexByte(number.String(), '.'); dot >= 0 {
				if digits := len(number.String()) - dot - 1; digits > scale {
					scale = digits
				}
			}
			if total == nil {
				total = new(big.Rat)
				extreme = new(big.Rat).Set(r)
			}
			total.Add(total, r)
			if (mode == "min" && r.Cmp(extreme) < 0) || (mode == "max" && r.Cmp(extreme) > 0) {
				extreme.Set(r)
			}
		}
	}
	if mode == "uniqueCount" {
		return len(seen), nil
	}
	if n == 0 {
		return nil, nil
	}
	switch mode {
	case "concat":
		return strings.Join(parts, ", "), nil
	case "all", "any":
		return boolean, nil
	case "average":
		total.Quo(total, new(big.Rat).SetInt64(int64(n)))
		return json.Number(total.FloatString(10)), nil
	case "sum":
		return json.Number(total.FloatString(scale)), nil
	case "min", "max":
		return json.Number(extreme.FloatString(scale)), nil
	}
	return nil, fmt.Errorf("records: unknown rollup mode %s", strconv.Quote(mode))
}
