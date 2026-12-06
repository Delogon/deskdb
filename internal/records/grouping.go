package records

import (
	"context"
	"fmt"
	"math/bits"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/Delogon/deskdb/internal/api"
	"github.com/Delogon/deskdb/internal/auth"
	"github.com/Delogon/deskdb/internal/authz"
	"github.com/Delogon/deskdb/internal/db/sqlbuilder"
	"github.com/Delogon/deskdb/internal/fieldtypes"
	"github.com/Delogon/deskdb/internal/kernel"
	"github.com/Delogon/deskdb/internal/tables"
)

// Groups counts and sums the entire matching result set for each configured
// grouping prefix. Those totals do not depend on the grid's loaded pages.
func (s *Service) Groups(ctx context.Context, actor auth.Actor, tableID uuid.UUID, spec api.RecordGroupsQuery) ([]api.RecordGroup, error) {
	out := []api.RecordGroup{}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.tables.GetWithSchemaLock(ctx, tx, actor, tableID, authz.ActionRead)
		if err != nil {
			return err
		}
		t = t.WithReduced()
		groups := make([]tables.Field, 0, len(spec.GroupFields))
		for _, id := range spec.GroupFields {
			field, ok := t.Field(id)
			if !ok || !s.groupable(t, field) {
				return kernel.Invalid("Choose fields that can be grouped.")
			}
			groups = append(groups, field)
		}
		if len(groups) < 1 || len(groups) > 3 || uniqueIDs(spec.GroupFields) != len(groups) {
			return kernel.Invalid("Choose between one and three distinct grouping fields.")
		}
		summaryFields := make([]tables.Field, 0, len(spec.SummaryFields))
		for _, id := range spec.SummaryFields {
			field, ok := t.Field(id)
			if ok && (field.Type == fieldtypes.Number || field.Type == fieldtypes.Checkbox || formulaResultType(field) == "number" || formulaResultType(field) == "boolean") {
				summaryFields = append(summaryFields, field)
			}
		}

		collation, err := s.collationFor(ctx, t)
		if err != nil {
			return err
		}
		b := sqlbuilder.New().WithCollation(collation)
		groupColumns := make([]string, len(groups))
		for i, field := range groups {
			groupColumns[i], err = fieldExpression(b, t, field)
			if err != nil {
				return err
			}
		}
		cols := strings.Join(groupColumns, ", ")
		b.SQL("SELECT GROUPING(").SQL(cols).SQL("), ").SQL(cols).SQL(", count(*)")
		for _, field := range summaryFields {
			col, err := fieldExpression(b, t, field)
			if err != nil {
				return err
			}
			if field.Type == fieldtypes.Checkbox || formulaResultType(field) == "boolean" {
				b.SQL(", (count(*) FILTER (WHERE ").SQL(col).SQL("))::text")
			} else {
				b.SQL(", sum(").SQL(col).SQL(")::text")
			}
		}
		b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)
		predicates, err := s.viewPredicates(b, t, Query{
			Filter: spec.Filter, Search: spec.Search, SearchFieldIDs: spec.SearchFieldIDs, collation: collation,
		})
		if err != nil {
			return err
		}
		if len(predicates) > 0 {
			b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
		}
		b.SQL(" GROUP BY GROUPING SETS (")
		for i := range groups {
			if i > 0 {
				b.SQL(", ")
			}
			b.SQL("(").SQL(strings.Join(groupColumns[:i+1], ", ")).SQL(")")
		}
		b.SQL(")")
		sql, args := b.Build()
		rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
		if err != nil {
			return fmt.Errorf("records: query group summaries: %w", err)
		}
		defer rows.Close()

		small := smallGroupsHidden(t, groups, spec.Filter)
		for rows.Next() {
			group, err := s.readGroup(rows, t, groups, summaryFields)
			if err != nil {
				return err
			}
			if small && group.Count < MinGroupSize {
				group.Count, group.CountHidden, group.Summaries = 0, true, map[string]any{}
			}
			out = append(out, group)
		}
		return rows.Err()
	})
	return out, err
}

func uniqueIDs(ids []uuid.UUID) int {
	set := make(map[uuid.UUID]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return len(set)
}

func (s *Service) readGroup(row pgx.Rows, t tables.Table, fields, summaries []tables.Field) (api.RecordGroup, error) {
	group := api.RecordGroup{Summaries: make(map[string]any)}
	var mask int32
	raw := make([]any, len(fields))
	values := make([]*string, len(summaries))
	targets := make([]any, 0, 2+len(raw)+len(values))
	targets = append(targets, &mask)
	for i := range raw {
		targets = append(targets, &raw[i])
	}
	targets = append(targets, &group.Count)
	for i := range values {
		targets = append(targets, &values[i])
	}
	if err := row.Scan(targets...); err != nil {
		return group, fmt.Errorf("records: scan group summary: %w", err)
	}
	depth := len(fields) - bits.OnesCount32(uint32(mask)) // #nosec G115 -- GROUPING returns a non-negative bit mask
	group.Values = make([]any, depth)
	for i := range depth {
		canonical, err := s.decodeValue(t, fields[i], raw[i])
		if err != nil {
			return group, fmt.Errorf("records: decode group value: %w", err)
		}
		if err := kernel.Unmarshal(canonical, &group.Values[i]); err != nil {
			return group, fmt.Errorf("records: read group value: %w", err)
		}
	}
	for i, value := range values {
		if value == nil {
			continue
		}
		var number any
		if err := kernel.Unmarshal([]byte(*value), &number); err != nil {
			return group, fmt.Errorf("records: decode group summary: %w", err)
		}
		group.Summaries[summaries[i].ID.String()] = number
	}
	return group, nil
}

// M6-A20: grouping rules for personal data in a reduced form.

// MinGroupSize is the size below which a group is shown without its count
// when the grouping or the filter uses a field that holds personal data in
// a reduced form: a group of one or two records points at a person.
const MinGroupSize = 5

// groupable reports whether the field may be grouped by: a sortable type, and
// for personal data only the pseudonym (a mask is the same for every value).
func (s *Service) groupable(t tables.Table, f tables.Field) bool {
	switch t.Access.Handling(f.ID) {
	case "":
		return s.mustType(f.Type).Sortable()
	case tables.HandlingPseudonym:
		return true
	}
	return false
}

// smallGroupsHidden reports whether groups below MinGroupSize lose their
// count: the grouping, or any field of the filter, is personal data in a
// reduced form.
func smallGroupsHidden(t tables.Table, groups []tables.Field, filter *api.Filter) bool {
	for _, f := range groups {
		if t.Access.Handling(f.ID) != "" {
			return true
		}
	}
	for _, id := range filterFieldIDs(filter) {
		if t.Access.Handling(id) != "" {
			return true
		}
	}
	return false
}
