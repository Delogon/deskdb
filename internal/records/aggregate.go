package records

import (
	"context"
	"fmt"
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

// Bounds of an aggregation.
const (
	maxAggregateGroupFields = 2
	maxAggregateMetrics     = 10
	maxAggregateGroups      = 1000
)

// Metric operators of an aggregation.
const (
	MetricCount   = "count"
	MetricSum     = "sum"
	MetricAverage = "average"
	MetricMin     = "min"
	MetricMax     = "max"
	// MetricDistinct counts the distinct values of a field (M6-A20): the
	// way to count people in a field that holds pseudonyms.
	MetricDistinct = "distinct"
)

// AggregateMetric is one number computed for every group. Count needs no
// field and counts records; the others read one field. Minimum and maximum
// also work on date fields.
type AggregateMetric struct {
	Operator string
	FieldID  uuid.UUID
}

// AggregateSpec asks for records to be counted or summed in groups of up to
// two fields. Without group fields the whole matching set is one group.
type AggregateSpec struct {
	GroupFields []uuid.UUID
	Metrics     []AggregateMetric
	Filter      *api.Filter
	Search      string
	// Limit is the number of groups to return, at most maxAggregateGroups.
	Limit int
}

// AggregateGroup is one group: the values of the group fields, how many
// records it holds, and the metrics in the order they were asked for. A
// metric over no value is nil.
type AggregateGroup struct {
	Values  []any
	Count   int64
	Metrics []any
	// CountHidden is set, with no count and no metrics, for a group below
	// MinGroupSize when a personal field in a reduced form is used (M6-A20).
	CountHidden bool
}

// AggregateResult holds the biggest groups first. Truncated says that more
// groups matched than Limit allowed.
type AggregateResult struct {
	Groups    []AggregateGroup
	Truncated bool
}

// Aggregate groups the matching records by up to two fields and computes
// counts, sums, averages, minima and maxima over the whole matching set. It
// reads only fields the caller can see, like Query.
func (s *Service) Aggregate(ctx context.Context, actor auth.Actor, tableID uuid.UUID, spec AggregateSpec) (AggregateResult, error) {
	var out AggregateResult
	limit := spec.Limit
	if limit <= 0 || limit > maxAggregateGroups {
		limit = maxAggregateGroups
	}
	if len(spec.GroupFields) > maxAggregateGroupFields || len(spec.Metrics) > maxAggregateMetrics {
		return out, kernel.Invalid(fmt.Sprintf("Group by at most %d fields and ask for at most %d metrics.", maxAggregateGroupFields, maxAggregateMetrics))
	}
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
		if uniqueIDs(spec.GroupFields) != len(groups) {
			return kernel.Invalid("Choose distinct grouping fields.")
		}
		metrics := make([]summary, len(spec.Metrics))
		for i, m := range spec.Metrics {
			if metrics[i], err = s.metricSummary(t, m); err != nil {
				return err
			}
		}

		collation, err := s.collationFor(ctx, t)
		if err != nil {
			return err
		}
		b := sqlbuilder.New().WithCollation(collation)
		groupColumns := make([]string, len(groups))
		for i, field := range groups {
			if groupColumns[i], err = fieldExpression(b, t, field); err != nil {
				return err
			}
		}
		b.SQL("SELECT ")
		for _, col := range groupColumns {
			b.SQL(col).SQL(", ")
		}
		b.SQL("count(*)")
		for _, m := range metrics {
			b.SQL(", ")
			if err := s.summaryExpression(b, t, m); err != nil {
				return err
			}
		}
		b.SQL(" FROM ").QualIdent(t.SchemaName, t.PhysicalName)
		predicates, err := s.viewPredicates(b, t, Query{Filter: spec.Filter, Search: spec.Search, collation: collation})
		if err != nil {
			return err
		}
		if len(predicates) > 0 {
			b.SQL(" WHERE ").SQL(sqlbuilder.And(predicates))
		}
		if len(groupColumns) > 0 {
			cols := strings.Join(groupColumns, ", ")
			b.SQL(" GROUP BY ").SQL(cols).SQL(" ORDER BY count(*) DESC, ").SQL(cols)
			b.SQL(fmt.Sprintf(" LIMIT %d", limit+1))
		}
		sql, args := b.Build()
		rows, err := tx.Query(ctx, sql, append([]any{pgx.QueryExecModeDescribeExec}, args...)...)
		if err != nil {
			return fmt.Errorf("records: aggregate: %w", err)
		}
		defer rows.Close()
		small := smallGroupsHidden(t, groups, spec.Filter)
		for rows.Next() {
			group, err := s.readAggregate(rows, t, groups, metrics)
			if err != nil {
				return err
			}
			if small && group.Count < MinGroupSize {
				group = AggregateGroup{Values: group.Values, CountHidden: true, Metrics: make([]any, len(metrics))}
			}
			if len(out.Groups) == limit {
				out.Truncated = true
				break
			}
			out.Groups = append(out.Groups, group)
		}
		return rows.Err()
	})
	return out, err
}

// metricSummary checks a metric against the table's fields and turns it into
// the summary the column footers use, which already knows how to compute it.
func (s *Service) metricSummary(t tables.Table, m AggregateMetric) (summary, error) {
	if m.Operator == MetricCount {
		return summary{op: "count"}, nil
	}
	if m.Operator == MetricDistinct {
		field, ok := t.Field(m.FieldID)
		if !ok {
			return summary{}, kernel.Invalid("A metric names a field that the table does not have.")
		}
		items, err := s.summaries(t, []api.ColumnSummary{{FieldID: field.ID, Operator: "unique"}})
		if err != nil {
			return summary{}, err
		}
		return items[0], nil
	}
	field, ok := t.Field(m.FieldID)
	if !ok {
		return summary{}, kernel.Invalid("A metric names a field that the table does not have.")
	}
	op := m.Operator
	switch op {
	case MetricSum, MetricAverage, MetricMin, MetricMax:
	default:
		return summary{}, kernel.Invalid("Choose count, sum, average, min or max.")
	}
	if (op == MetricMin || op == MetricMax) && isDateField(field) {
		op = map[string]string{MetricMin: "earliest", MetricMax: "latest"}[op]
	}
	items, err := s.summaries(t, []api.ColumnSummary{{FieldID: field.ID, Operator: op}})
	if err != nil {
		return summary{}, err
	}
	return items[0], nil
}

func isDateField(f tables.Field) bool {
	switch f.Type {
	case fieldtypes.Date, fieldtypes.DateTime, fieldtypes.CreatedTime, fieldtypes.LastModifiedTime:
		return true
	}
	r := formulaResultType(f)
	return r == "date" || r == "date and time"
}

func (s *Service) readAggregate(row pgx.Rows, t tables.Table, fields []tables.Field, metrics []summary) (AggregateGroup, error) {
	var group AggregateGroup
	raw := make([]any, len(fields))
	values := make([]any, len(metrics))
	targets := make([]any, 0, len(raw)+1+len(values))
	for i := range raw {
		targets = append(targets, &raw[i])
	}
	targets = append(targets, &group.Count)
	for i := range values {
		targets = append(targets, &values[i])
	}
	if err := row.Scan(targets...); err != nil {
		return group, fmt.Errorf("records: scan aggregate: %w", err)
	}
	group.Values = make([]any, len(fields))
	for i, field := range fields {
		canonical, err := s.decodeValue(t, field, raw[i])
		if err != nil {
			return group, fmt.Errorf("records: decode group value: %w", err)
		}
		if err := kernel.Unmarshal(canonical, &group.Values[i]); err != nil {
			return group, fmt.Errorf("records: read group value: %w", err)
		}
	}
	group.Metrics = make([]any, len(metrics))
	for i, m := range metrics {
		if values[i] == nil {
			continue
		}
		var encoded []byte
		switch m.op {
		case "earliest", "latest":
			canonical, err := s.mustType(m.field.Type).Decode(m.field.Options, values[i])
			if err != nil {
				return group, fmt.Errorf("records: decode date metric: %w", err)
			}
			encoded = canonical
		default:
			text, ok := values[i].(string)
			if !ok {
				return group, fmt.Errorf("records: metric expected decimal text, got %T", values[i])
			}
			encoded = []byte(text)
		}
		if err := kernel.Unmarshal(encoded, &group.Metrics[i]); err != nil {
			return group, fmt.Errorf("records: decode metric: %w", err)
		}
	}
	return group, nil
}
