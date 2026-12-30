package records

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/db"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/formulas"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Derived formulas: formulas that read a lookup or a rollup, directly or
// through another such formula (fieldtypes.IsDerived). Their inputs exist only
// after the linked records were read, so they are evaluated then, by the same
// compiler and by PostgreSQL. One statement evaluates all of a table's derived
// formulas for a whole page: it joins the records' rows, which hold the plain
// inputs, with the lookup and rollup values sent as arrays, and a derived
// formula that reads another is composed into one expression, as plain
// formulas are.

// derivedFormulas lists the derived formulas of the table to evaluate: all of
// them, or only the wanted field.
func derivedFormulas(t tables.Table, wanted uuid.UUID) []tables.Field {
	var out []tables.Field
	for _, f := range t.Fields {
		if f.Type == fieldtypes.Formula && f.IsDerived() && (wanted == uuid.Nil || wanted == f.ID) {
			out = append(out, f)
		}
	}
	return out
}

// linkedInputs lists the lookups and rollups the formulas read, directly or
// through other derived formulas, once each in the table's order. t must hold
// every field of the table.
func linkedInputs(t tables.Table, list []tables.Field) ([]tables.Field, error) {
	seen := map[uuid.UUID]bool{}
	var walk func(f tables.Field) error
	walk = func(f tables.Field) error {
		if seen[f.ID] || !f.IsDerived() {
			return nil
		}
		seen[f.ID] = true
		if f.Type != fieldtypes.Formula {
			return nil
		}
		var opts fieldtypes.FormulaOptions
		if err := json.Unmarshal(f.Options, &opts); err != nil {
			return err
		}
		for _, id := range opts.FieldIDs {
			input, ok := t.Field(id)
			if !ok {
				return fmt.Errorf("records: formula dependency %s missing", id)
			}
			if err := walk(input); err != nil {
				return err
			}
		}
		return nil
	}
	for _, f := range list {
		if err := walk(f); err != nil {
			return nil, err
		}
	}
	var out []tables.Field
	for _, f := range t.Fields {
		if seen[f.ID] && f.Type != fieldtypes.Formula {
			out = append(out, f)
		}
	}
	return out, nil
}

// attachDerivedFormulas evaluates the formulas for the records, whose visible
// lookups and rollups are attached already.
//
// An input the requester sees is taken as they see it, so a formula never
// tells more than the lookup next to it. An input they do not see is read
// here and never leaves this function: it only occurs below a formula that
// somebody marked "not personal data", which shows its result and not what it
// reads, as a plain formula with that mark does.
func (s *Service) attachDerivedFormulas(ctx context.Context, q db.Querier, t tables.Table, records []api.Record, list []tables.Field) error {
	if len(list) == 0 || len(records) == 0 {
		return nil
	}
	every := t.Unrestricted()
	inputs, err := linkedInputs(every, list)
	if err != nil {
		return err
	}
	var unseen []tables.Field
	for _, f := range inputs {
		if _, visible := t.Field(f.ID); !visible {
			unseen = append(unseen, f)
		}
	}
	var private []api.Record
	if len(unseen) > 0 {
		private = make([]api.Record, len(records))
		for i, r := range records {
			private[i] = api.Record{ID: r.ID, Values: map[string]any{}}
		}
		if err := s.attachLinks(ctx, q, every, private); err != nil {
			return err
		}
		if err := s.attachLinked(ctx, q, every, private, unseen); err != nil {
			return err
		}
	}

	collation, err := s.collationFor(ctx, t)
	if err != nil {
		return err
	}
	b := sqlbuilder.New().WithCollation(collation)
	b.SQL("SELECT ").SQL(column(t, colID))
	for _, f := range list {
		value, failure, err := composeProjection(b, t, f)
		if err != nil {
			return err
		}
		b.SQL(", ").SQL(value).SQL(", CASE WHEN (" + value + ") IS NULL THEN " + failure + " END")
	}
	b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)
	ids := make([]uuid.UUID, len(records))
	for i, r := range records {
		ids[i] = r.ID
	}
	if len(inputs) > 0 {
		arrays := []string{b.Placeholder(ids) + "::uuid[]"}
		names := []string{quoted("linked_record")}
		for _, f := range inputs {
			from := records
			if slices.ContainsFunc(unseen, func(u tables.Field) bool { return u.ID == f.ID }) {
				from = private
			}
			values, failures, err := linkedColumns(b, f, from)
			if err != nil {
				return err
			}
			value, failure := fieldtypes.LinkedColumns(f.ID)
			arrays = append(arrays, values, failures)
			names = append(names, quoted(value), quoted(failure))
		}
		b.SQL(" JOIN unnest(" + strings.Join(arrays, ", ") + ") AS linked(" + strings.Join(names, ", ") + ")").
			SQL(" ON linked.linked_record = ").SQL(column(t, colID))
	}
	b.SQL(" WHERE ").SQL(column(t, colID)).SQL(" = ANY(").Param(ids).SQL(")")
	return s.readDerivedFormulas(ctx, q, t, b, records, list)
}

// readDerivedFormulas runs the statement and puts the values and failures into
// the records.
func (s *Service) readDerivedFormulas(ctx context.Context, q db.Querier, t tables.Table, b *sqlbuilder.Builder, records []api.Record, list []tables.Field) error {
	byID := make(map[uuid.UUID]*api.Record, len(records))
	for i := range records {
		byID[records[i].ID] = &records[i]
	}
	sql, args := b.Build()
	rows, err := q.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
	if err != nil {
		return fmt.Errorf("records: derived formulas: %w", err)
	}
	defer rows.Close()
	var id uuid.UUID
	values, codes := make([]any, len(list)), make([]*string, len(list))
	targets := []any{&id}
	for i := range list {
		targets = append(targets, &values[i], &codes[i])
	}
	for rows.Next() {
		if err := rows.Scan(targets...); err != nil {
			return fmt.Errorf("records: read derived formulas: %w", err)
		}
		record, ok := byID[id]
		if !ok {
			continue
		}
		for i, f := range list {
			if codes[i] != nil {
				setFailure(record, f.ID, *codes[i])
			}
			raw, err := s.decodeValue(t, f, values[i])
			if err != nil {
				return fmt.Errorf("records: decode %s: %w", f.Name, err)
			}
			if values[i] == nil || fieldtypes.IsNull(raw) {
				continue
			}
			var value any
			if err := kernel.Unmarshal(raw, &value); err != nil {
				return fmt.Errorf("records: decode %s: %w", f.Name, err)
			}
			record.Values[f.ID.String()] = value
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("records: derived formulas: %w", err)
	}
	return nil
}

// linkedColumns adds a lookup's or a rollup's values and failures for the
// records to the statement, as two arrays, and returns their expressions.
// Numbers travel as decimal text, so no digit is lost.
func linkedColumns(b *sqlbuilder.Builder, f tables.Field, records []api.Record) (values, failures string, err error) {
	key := f.ID.String()
	codes := make([]*string, len(records))
	for i, r := range records {
		if failure, failed := r.Errors[key]; failed && r.Values[key] == nil {
			code := failure.Code
			codes[i] = &code
		}
	}
	kind := fieldtypes.FormulaKindOf(fieldtypes.FieldRef{Type: f.Type, Options: f.Options})
	switch kind {
	case formulas.Boolean:
		values, err = linkedArray(b, key, records, "::boolean[]", func(v any) (*bool, bool) {
			on, ok := v.(bool)
			return &on, ok
		})
	case formulas.Number:
		values, err = linkedArray(b, key, records, "::text[]::numeric[]", func(v any) (*string, bool) {
			switch n := v.(type) {
			case json.Number:
				text := n.String()
				return &text, true
			case int:
				text := strconv.Itoa(n)
				return &text, true
			}
			return nil, false
		})
	case formulas.Date:
		values, err = linkedArray(b, key, records, "::date[]", linkedTime(time.DateOnly))
	case formulas.DateTime:
		values, err = linkedArray(b, key, records, "::timestamptz[]", linkedTime(time.RFC3339))
	case formulas.Text:
		values, err = linkedArray(b, key, records, "::text[]", func(v any) (*string, bool) {
			text, ok := v.(string)
			return &text, ok
		})
	default:
		err = fmt.Errorf("records: the field %s has no kind a formula can read", f.ID)
	}
	if err != nil {
		return "", "", err
	}
	return values, b.Placeholder(codes) + "::text[]", nil
}

// linkedTime reads a date or an instant as the record API writes it. One
// outside the years 0 to 9999, which only a formula can produce, has no such
// form and is blank.
func linkedTime(layout string) func(any) (*time.Time, bool) {
	return func(v any) (*time.Time, bool) {
		text, ok := v.(string)
		if !ok {
			return nil, false
		}
		at, err := time.Parse(layout, text)
		if err != nil {
			return nil, true
		}
		return &at, true
	}
}

// linkedArray adds the records' values of one field as an array parameter,
// with NULL for a blank one.
func linkedArray[T any](b *sqlbuilder.Builder, key string, records []api.Record, cast string, convert func(any) (*T, bool)) (string, error) {
	out := make([]*T, len(records))
	for i, r := range records {
		v, present := r.Values[key]
		if !present || v == nil {
			continue
		}
		converted, ok := convert(v)
		if !ok {
			return "", fmt.Errorf("records: a linked value of the field %s is a %T, which does not fit its type", key, v)
		}
		out[i] = converted
	}
	return b.Placeholder(out) + cast, nil
}
